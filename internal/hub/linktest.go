package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func linkBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, 400, "invalid link test parameters")
		return false
	}
	return true
}

func (s *Server) linkNode(w http.ResponseWriter, r *http.Request) (model.Node, bool) {
	w.Header().Set("Cache-Control", "no-store")
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "invalid node id")
		return model.Node{}, false
	}
	node, err := s.store.GetNode(id)
	if err != nil {
		result(w, nil, err)
		return node, false
	}
	return node, true
}

func (s *Server) linkPeer(n model.Node) (*peer, string) {
	if !n.Enabled {
		return nil, "node_disabled"
	}
	s.WS.mu.Lock()
	defer s.WS.mu.Unlock()
	q := s.WS.peers[n.ID]
	if q == nil {
		return nil, "node_offline"
	}
	if q.stopping || n.PendingAction != "" {
		return nil, "agent_unavailable"
	}
	if !q.hello || !q.supportsLinkTest {
		return nil, "agent_upgrade_required"
	}
	return q, ""
}

type linkSample struct {
	p.LinkResult
	Rate    int     `json:"rate"`
	Streams int     `json:"streams"`
	Mbps    float64 `json:"mbps"`
	Loss    float64 `json:"loss"`
}
type linkReport struct {
	ID         string       `json:"id"`
	Source     int64        `json:"source"`
	Peer       int64        `json:"peer"`
	Start      int64        `json:"start"`
	Congestion string       `json:"congestion"`
	Budget     int64        `json:"budget"`
	Bytes      int64        `json:"bytes"`
	State      string       `json:"state"`
	Error      string       `json:"error,omitempty"`
	Samples    []linkSample `json:"samples"`
	Suggested  int          `json:"suggested,omitempty"`
}
type linkJob struct {
	epoch     uint64
	cancel    context.CancelFunc
	report    linkReport
	previous  *linkReport
	discarded bool
}

func (s *Server) discardLinkTests(id int64) {
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	for source, job := range s.linkResults {
		if id == 0 || source == id || job.report.Peer == id {
			delete(s.linkResults, source)
		}
	}
	for _, job := range s.linkJobs {
		if id == 0 || job.report.Source == id || job.report.Peer == id {
			job.discarded = true
			job.cancel()
		}
	}
}

func (s *Server) linkStatus(w http.ResponseWriter, r *http.Request) {
	n, ok := s.linkNode(w, r)
	if !ok {
		return
	}
	s.linkMu.Lock()
	job := s.linkJobs[n.ID]
	if job == nil {
		job = s.linkResults[n.ID]
	}
	if job == nil || job.discarded || job.epoch != s.restoreEpoch.Load() {
		s.linkMu.Unlock()
		reply(w, 200, struct{}{})
		return
	}
	current, previous := job.report, job.previous
	s.linkMu.Unlock()
	reply(w, 200, map[string]any{"current": current, "previous": previous})
}

func (s *Server) linkCancel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !linkBody(w, r, &in) {
		return
	}
	n, ok := s.linkNode(w, r)
	if !ok {
		return
	}
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	job := s.linkJobs[n.ID]
	if job == nil || job.epoch != r.Context().Value(restoreEpochKey{}).(uint64) || job.report.ID != in.ID {
		fail(w, 409, "test ended")
		return
	}
	job.cancel()
	reply(w, 202, struct{}{})
}

func (s *Server) linkStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Peer   int64 `json:"peer"`
		Budget int64 `json:"budget_mib"`
	}
	if !linkBody(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	n, ok := s.linkNode(w, r)
	if !ok {
		return
	}
	if in.Peer <= 0 || in.Peer == n.ID || in.Budget < 32 || in.Budget > p.MaxLinkBudget>>20 {
		fail(w, 400, "invalid link test")
		return
	}
	remote, err := s.store.GetNode(in.Peer)
	if err != nil {
		result(w, nil, err)
		return
	}
	a, reason := s.linkPeer(n)
	if a == nil {
		fail(w, 409, reason)
		return
	}
	b, reason := s.linkPeer(remote)
	if b == nil {
		fail(w, 409, reason)
		return
	}
	epoch := s.restoreEpoch.Load()
	from, _ := netip.ParseAddr(a.linkIP)
	to, _ := netip.ParseAddr(b.linkIP)
	if model.IsBlockedPublicAddr(from) || model.IsBlockedPublicAddr(to) || from == to || from.Is4() != to.Is4() {
		fail(w, 409, "public_address_required")
		return
	}
	s.linkMu.Lock()
	defer s.linkMu.Unlock()
	if s.linkJobs == nil {
		s.linkJobs = map[int64]*linkJob{}
		s.linkResults = map[int64]*linkJob{}
	}
	if s.linkJobs[n.ID] != nil || s.linkJobs[remote.ID] != nil || len(s.linkJobs) >= 8 {
		fail(w, 409, "link test busy")
		return
	}
	s.WS.mu.Lock()
	current := s.WS.peers[n.ID] == a && s.WS.peers[remote.ID] == b && a.epoch == epoch && b.epoch == epoch
	if !current || a.stopping || b.stopping || time.Now().Before(a.upgradeUntil) || time.Now().Before(b.upgradeUntil) {
		s.WS.mu.Unlock()
		fail(w, 409, "agent_unavailable")
		return
	}
	a.linkBusy, b.linkBusy = true, true
	cc := a.tcpAlgorithm
	s.WS.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	report := linkReport{Congestion: cc, ID: uuid.NewString(), Source: n.ID, Peer: remote.ID, Start: time.Now().Unix(), Budget: in.Budget << 20, State: "running"}
	job := &linkJob{epoch: epoch, cancel: cancel, report: report}
	if old := s.linkResults[n.ID]; old != nil && old.epoch == epoch && old.report.Peer == in.Peer && old.report.Budget == report.Budget {
		if len(old.report.Samples) >= 2 && !old.report.Samples[1].Limited && (old.report.State == "verified" || old.report.State == "no_knee" || old.report.State == "peer_limited" || old.report.State == "budget") {
			prev := old.report
			job.previous = &prev
		} else {
			job.previous = old.previous
		}
	}
	s.linkJobs[n.ID], s.linkJobs[remote.ID] = job, job
	s.goBackground(func() { s.runLink(ctx, job, a, b, report) })
	reply(w, 202, report)
}

func (s *Server) linkCommand(ctx context.Context, q *peer, r p.LinkRound) (p.LinkResult, error) {
	env, err := s.WS.sendToPeer(ctx, q, p.LinkTest, r)
	var res p.LinkResult
	if err != nil {
		return res, err
	}
	if env.Type != p.LinkTestAck || json.Unmarshal(env.Payload, &res) != nil {
		return res, errors.New("invalid measurement acknowledgment")
	}
	if res.Error != "" {
		return res, errors.New(res.Error)
	}
	return res, nil
}

func (s *Server) runLink(parent context.Context, job *linkJob, a, b *peer, report linkReport) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// Losing the listener must also interrupt a pending send on the other peer.
	go func() {
		select {
		case <-a.done:
		case <-b.done:
		case <-ctx.Done():
		}
		cancel()
	}()
	defer func() {
		s.linkMu.Lock()
		defer s.linkMu.Unlock()
		if parent.Err() == context.Canceled {
			report.State = "cancelled"
			report.Suggested = 0
			report.Error = ""
		} else if ctx.Err() != nil || report.State == "running" {
			if ctx.Err() == context.Canceled {
				report.Error = "session changed"
			}
			report.State = "failed"
			report.Suggested = 0
		}
		job.cancel()
		job.report = report
		s.WS.mu.Lock()
		a.linkBusy, b.linkBusy = false, false
		s.WS.mu.Unlock()
		delete(s.linkJobs, report.Source)
		delete(s.linkJobs, report.Peer)
		if !job.discarded && job.epoch == s.restoreEpoch.Load() {
			s.linkResults[report.Source] = job
		}
	}()
	take := func(streams, rate int) (linkSample, bool) {
		if report.Budget-report.Bytes < 1<<20 {
			report.State = "budget"
			return linkSample{}, false
		}
		if s.WS.currentPeer(report.Source) != a || s.WS.currentPeer(report.Peer) != b || s.restoreEpoch.Load() != job.epoch || ctx.Err() != nil {
			report.Error = "session changed"
			return linkSample{}, false
		}
		sample, err := s.testRound(ctx, a, b, streams, rate, report.Budget-report.Bytes)
		if sample.Bytes >= 0 && sample.Bytes <= report.Budget-report.Bytes {
			report.Bytes += sample.Bytes
		}
		if err != nil {
			report.Error = err.Error()
			return sample, false
		}
		report.Samples = append(report.Samples, sample)
		s.linkMu.Lock()
		job.report = report
		job.report.Samples = slices.Clone(report.Samples)
		s.linkMu.Unlock()
		if sample.Limited {
			report.State = "budget"
			return sample, false
		}
		if sample.Seconds < 1.5 || sample.Seconds > 4 || sample.Segments < 100 || sample.LoadedRTT <= 0 || sample.IdleRTT <= 0 {
			report.State = "insufficient"
			return sample, false
		}
		return sample, true
	}
	if _, ok := take(1, 0); !ok {
		return
	}
	baseline, ok := take(4, 0)
	if !ok {
		return
	}
	suggested, state := scanRates(int(baseline.Mbps), take)
	if state != "" {
		report.Suggested, report.State = suggested, state
	}
}

func (s *Server) testRound(parent context.Context, a, b *peer, streams, rate int, budget int64) (linkSample, error) {
	ctx, cancel := context.WithTimeout(parent, 13*time.Second)
	defer cancel()
	key := make([]byte, 32)
	rand.Read(key)
	r := p.LinkRound{ID: uuid.NewString(), Role: "listen", Key: hex.EncodeToString(key), Address: a.linkIP, Streams: streams, Rate: rate, Bytes: budget, Expires: time.Now().Add(15 * time.Second).Unix()}
	defer func() {
		stop, done := context.WithTimeout(context.Background(), 2*time.Second)
		defer done()
		if ctx.Err() != nil {
			s.linkCommand(stop, a, p.LinkRound{ID: r.ID, Role: "stop"})
		}
		s.linkCommand(stop, b, p.LinkRound{ID: r.ID, Role: "stop"})
	}()
	listener, err := s.linkCommand(ctx, b, r)
	if err != nil {
		return linkSample{}, err
	}
	if listener.Port < 1024 || listener.Port > 65535 {
		return linkSample{}, errors.New("invalid test port")
	}
	r.Role = "send"
	r.Port = listener.Port
	r.Address = b.linkIP
	res, err := s.linkCommand(ctx, a, r)
	sample := linkSample{LinkResult: res, Rate: rate, Streams: streams}
	if err != nil {
		return sample, err
	}
	if res.Bytes <= 0 || res.Bytes > budget || res.Seconds <= 0 || res.Seconds > 14 || res.Segments < 0 || res.Retrans < 0 {
		return sample, errors.New("invalid measurement")
	}
	sample.Mbps = float64(res.Bytes) * 8 / 1e6 / res.Seconds
	sample.Loss = 100 * float64(res.Retrans) / float64(max(res.Segments, 1))
	return sample, nil
}

// Confirm both sides of a retransmission knee before recommending any limit.
func scanRates(base int, take func(int, int) (linkSample, bool)) (int, string) {
	if base < 10 || base > 100000 {
		return 0, "insufficient"
	}
	stable := 0
	for _, percent := range []int{50, 75, 90, 100} {
		rate := base * percent / 100
		sample, ok := take(4, rate)
		if !ok {
			return 0, ""
		}
		if sample.Loss < 0.2 && sample.Mbps >= float64(rate)*0.9 {
			stable = rate
			continue
		}
		if sample.Loss < 1 && sample.Mbps >= float64(rate)*0.9 {
			return 0, "insufficient"
		}
		if sample.Loss < 1 {
			return 0, "peer_limited"
		}
		repeat, ok := take(4, rate)
		if !ok {
			return 0, ""
		}
		if repeat.Loss < 1 || stable == 0 {
			return 0, "insufficient"
		}
		mid := (rate + stable) / 2
		if mid > stable {
			fine, ok := take(4, mid)
			if !ok {
				return 0, ""
			}
			if fine.Loss < 0.2 && fine.Mbps >= float64(mid)*0.9 {
				stable = mid
			}
		}
		check, ok := take(4, stable)
		if !ok {
			return 0, ""
		}
		if check.Loss >= 0.2 || check.Mbps < float64(stable)*0.9 {
			return 0, "insufficient"
		}
		return stable * 95 / 100, "verified"
	}
	return 0, "no_knee"
}
