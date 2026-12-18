package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/tuning"
)

type tuningJob struct {
	id              string
	cancelRequested bool // guarded by tuningMu
	confirming      bool // point after which cancel cannot overtake confirm
}

func (s *Server) tuningRoutes(a chi.Router) {
	const base = "/api/nodes/{id}/tuning"
	a.Get(base, s.tuningStatus)
	a.Get(base+"/history", s.tuningHistory)
	a.Post(base, s.tuningStart)
	a.Post(base+"/preview", s.tuningPreview)
	a.Get(base+"/test", s.linkStatus)
	a.Post(base+"/test", s.linkStart)
	a.Post(base+"/test/cancel", s.linkCancel)
	a.Post(base+"/archives", s.tuningArchive)
	a.Post(base+"/apply-plan", s.tuningStart)
	a.Post(base+"/rollback", s.tuningStart)
	a.Post(base+"/cancel", s.tuningCancel)
	a.Post(base+"/sync-port-hopping", s.tuningSyncPortHopping)
}

func (s *Server) nodePortHopRules(nodeID int64) ([]p.PortHopRule, error) {
	ins, err := s.store.ListInboundsByNode(nodeID)
	if err != nil {
		return nil, err
	}
	ports, err := s.portForwardPortsByNode(nodeID)
	if err != nil {
		return nil, err
	}
	return checkedPortHops(ins, ports)
}

func inboundHopRanges(in model.Inbound) ([]spec.PortHopRange, string, error) {
	if !in.Enabled || in.KernelType != spec.TypeSingbox || in.Protocol != "hysteria2" {
		return nil, "", nil
	}
	var cfg spec.InboundConfig
	if err := json.Unmarshal([]byte(in.ConfigJSON), &cfg); err != nil {
		return nil, "", errors.New("invalid port hopping configuration")
	}
	return spec.ParsePortHopRanges(cfg.Hy2HopPorts)
}

// Use the helper's validation on the proposed snapshot, including any saved
// forward listeners and ordinary UDP sockets the helper cannot see.
func checkedPortHops(ins []model.Inbound, forwardPorts map[int]bool) ([]p.PortHopRule, error) {
	rules := []p.PortHopRule{}
	udp := map[int]string{}
	for port := range forwardPorts {
		udp[port] = "port_forward"
	}
	for _, in := range ins {
		if !in.Enabled {
			continue
		}
		if adapter, ok := kernel.Default.Get(in.KernelType); ok && slices.Contains(adapter.PortNetworks(in), "udp") {
			udp[in.Port] = in.Name
		}
	}
	for _, in := range ins {
		ranges, norm, err := inboundHopRanges(in)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", in.Name, err)
		}
		if len(ranges) == 0 {
			continue
		}
		for port, name := range udp {
			if port == in.Port {
				continue
			}
			for _, r := range ranges {
				if port >= r.Start && port <= r.End {
					return nil, fmt.Errorf("%s: hopping range %s overlaps UDP port %d (%s)", in.Name, r.String(), port, name)
				}
			}
		}
		rules = append(rules, p.PortHopRule{
			ListenPort: in.Port,
			PortRanges: strings.Split(norm, ","),
		})
	}
	return tuning.ValidatePortHopRules(rules)
}

func (s *Server) applyPortHops(ctx context.Context, nodeID int64, q *peer, attempt uint64, discover bool, retryDelay time.Duration) (response p.TuningReply, err error) {
	q.hopMu.Lock()
	defer q.hopMu.Unlock()
	m := s.WS
	m.mu.Lock()
	if m.peers[nodeID] != q || q.hopAttempt != attempt || q.stopping {
		m.mu.Unlock()
		return response, errors.New("superseded port hopping request")
	}
	q.hopRecheck = time.Time{}
	q.hopResult = model.SyncResult{AttemptedAt: time.Now().Unix(), Pending: true}
	m.mu.Unlock()
	failure := "render"
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.peers[nodeID] != q || q.hopAttempt != attempt {
			return
		}
		q.hopResult.Pending = false
		if err != nil {
			q.hopResult.Error = failure
			if errors.Is(err, context.DeadlineExceeded) {
				q.hopResult.Error = "timeout"
			}
			if retryDelay == 0 {
				q.hopRecheck = time.Now().Add(5 * time.Minute)
				q.hopResult.RetryAt = q.hopRecheck.Unix()
			} else {
				q.hopResult.RetryAt = time.Now().Add(retryDelay).Unix()
			}
		} else if discover && !response.Status.Writable && len(response.Status.PortHops) == 0 {
			// The optional helper can start later than the Agent. An unavailable
			// helper cannot confirm that its persistent rules are empty.
			if response.Status.Supported && response.Status.HelperVersion == "" {
				q.hopRecheck = time.Now().Add(5 * time.Minute)
			}
			q.hopResult = model.SyncResult{}
		}
	}()
	rules, err := s.nodePortHopRules(nodeID)
	if err != nil {
		return response, err
	}
	failure = "delivery"
	if discover && len(rules) == 0 {
		// Older agents also expose the helper's persistent rules through status.
		response, err = s.tuningCommand(ctx, q, "status", "")
		if err != nil {
			return response, err
		}
		if !response.OK {
			failure = "rejected"
			return response, errors.New("port hopping status rejected")
		}
		if len(response.Status.PortHops) == 0 {
			return response, nil
		}
	}
	discover = false
	response, err = s.sendTuning(ctx, q, p.TuningRequest{
		Action:   "sync_port_hopping",
		PortHops: rules,
	})
	if err != nil {
		return response, err
	}
	if !response.OK {
		failure = "rejected"
		return response, errors.New("port hopping rejected by agent")
	}
	return response, nil
}

func (s *Server) beginPortHops(nodeID int64) (*peer, uint64) {
	s.WS.mu.Lock()
	defer s.WS.mu.Unlock()
	q := s.WS.peers[nodeID]
	if q == nil || !q.supportsTuning || q.stopping {
		return nil, 0
	}
	q.hopRecheck = time.Time{}
	q.hopAttempt++
	return q, q.hopAttempt
}

func (s *Server) syncNodePortHoppingAsync(nodeID int64, discover bool) {
	q, attempt := s.beginPortHops(nodeID)
	if q == nil {
		return
	}
	s.schedulePortHops(nodeID, q, attempt, discover)
}

func (s *Server) schedulePortHops(nodeID int64, q *peer, attempt uint64, discover bool) {
	s.goBackground(func() {
		for _, delay := range []time.Duration{5 * time.Second, 20 * time.Second, 0} {
			_, err := s.applyPortHops(context.Background(), nodeID, q, attempt, discover, delay)
			if err == nil {
				return
			}
			s.WS.mu.Lock()
			current := s.WS.peers[nodeID] == q && q.hopAttempt == attempt
			s.WS.mu.Unlock()
			if !current {
				return
			}
			log.Printf("sync port hopping for node %d: %v", nodeID, err)
			if delay == 0 {
				return
			}
			select {
			case <-q.done:
				return
			case <-time.After(delay):
			}
		}
	})
}

func (s *Server) tuningSyncPortHopping(w http.ResponseWriter, r *http.Request) {
	n, ok := s.tuningNode(w, r)
	if !ok {
		return
	}
	if !n.Enabled {
		fail(w, 502, "node_disabled")
		return
	}
	q, attempt := s.beginPortHops(n.ID)
	if q == nil {
		fail(w, 502, "agent_unavailable")
		return
	}
	resp, err := s.applyPortHops(r.Context(), n.ID, q, attempt, false, 0)
	if err != nil {
		if resp.Error != "" {
			fail(w, 502, resp.Error)
		} else {
			fail(w, 502, err.Error())
		}
		return
	}
	reply(w, http.StatusOK, resp.Status)
}

func (s *Server) tuningNode(w http.ResponseWriter, r *http.Request) (model.Node, bool) {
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

func (s *Server) tuningHistory(w http.ResponseWriter, r *http.Request) {
	node, ok := s.tuningNode(w, r)
	if !ok {
		return
	}
	ops, err := s.store.TuningHistory(node.ID)
	result(w, ops, err)
}

func (s *Server) tuningPeer(n model.Node) (*peer, string) {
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
	if !q.hello || !q.supportsTuning {
		return nil, "agent_upgrade_required"
	}
	return q, ""
}

// Legacy endpoints accept only zero-input operations.
func emptyTuningInput(w http.ResponseWriter, r *http.Request) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	var params map[string]json.RawMessage
	valid := err == nil && (len(strings.TrimSpace(string(data))) == 0 || json.Unmarshal(data, &params) == nil && params != nil && len(params) == 0)
	if !valid {
		fail(w, 400, "tuning takes no parameters")
		return false
	}
	return true
}

func (s *Server) tuningStatus(w http.ResponseWriter, r *http.Request) {
	epoch := s.restoreEpoch.Load()
	n, ok := s.tuningNode(w, r)
	if !ok {
		return
	}
	q, reason := s.tuningPeer(n)
	state := p.TuningStatus{Reason: reason}
	if q != nil {
		reply, err := s.tuningCommand(r.Context(), q, "status", "")
		if err != nil {
			state.Reason = "agent_unavailable"
		} else if !reply.OK {
			state.Reason = reply.Error
		} else {
			state = reply.Status
		}
	}
	recent, err := s.store.LatestTuning(n.ID)
	if err == nil {
		if state.Current != nil && state.Current.ID == recent.ID && tuningFinished(state.Current.State) {
			s.recordTuning(epoch, n.ID, recent.TuningOperation, *state.Current)
		}
		// A queued request may not yet exist on the Agent. Keep it visible
		// until that operation appears or the Hub records its outcome.
		if state.Current == nil || state.Current.ID != recent.ID && tuningPending(recent.State) {
			state.Current = &recent.TuningOperation
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		result(w, nil, err)
		return
	}
	reply(w, 200, state)
}

func (s *Server) tuningStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PlanID string `json:"plan_id"`
	}
	if strings.HasSuffix(r.URL.Path, "/apply-plan") {
		if !tuningBody(w, r, &in) {
			return
		}
		if uuid.Validate(in.PlanID) != nil {
			fail(w, 400, "invalid plan ID")
			return
		}
	} else if !emptyTuningInput(w, r) {
		return
	}
	// A restore may reuse a node ID. Bind both the audit entry and the
	// selected peer to the same generation of the node.
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	n, ok := s.tuningNode(w, r)
	if !ok {
		return
	}
	action := "apply"
	if strings.HasSuffix(r.URL.Path, "/rollback") {
		action = "rollback"
	}
	id := r.Header.Get("Idempotency-Key")
	if id == "" && in.PlanID != "" {
		id = in.PlanID
	}
	if id == "" {
		id = uuid.NewString()
	} else {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil {
			fail(w, 400, "invalid idempotency key")
			return
		}
		id = parsed.String()
	}
	// Serialize admission with inserting a worker. Do not hold this mutex
	// over a WebSocket round trip.
	s.tuningMu.Lock()
	defer s.tuningMu.Unlock()
	actor := r.Context().Value(adminKey{}).(model.Admin)
	if r.Header.Get("Idempotency-Key") != "" || in.PlanID != "" {
		previous, err := s.store.TuningByID(n.ID, id)
		if err == nil {
			if previous.Action != action || previous.PlanID != in.PlanID || (in.PlanID != "" && previous.Admin != actor.Username) {
				fail(w, 409, db.ErrTuningIDConflict.Error())
				return
			}
			replyTuningJob(w, previous)
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			result(w, nil, err)
			return
		}
	}
	if in.PlanID != "" {
		previous, err := s.store.TuningByPlan(n.ID, in.PlanID)
		if err == nil && previous.Admin == actor.Username {
			replyTuningJob(w, previous)
			return
		}
		if !errors.Is(err, sql.ErrNoRows) {
			fail(w, 409, "plan unavailable")
			return
		}
	}
	q, reason := s.tuningPeer(n)
	if q == nil {
		fail(w, 409, reason)
		return
	}
	if test := s.linkJobs[n.ID]; test != nil {
		if action == "apply" {
			fail(w, 409, "link test in progress")
			return
		}
		test.cancel()
	}
	var mode string
	if in.PlanID != "" {
		entry, exists := q.plans[in.PlanID]
		if !exists || entry.actor != actor.ID || !time.Now().Before(entry.expires) || q.epoch != s.restoreEpoch.Load() {
			fail(w, 409, "preview expired")
			return
		}
		mode = entry.mode
	}
	op, created, err := s.store.CreateTuning(n.ID, p.TuningOperation{ID: id, PlanID: in.PlanID, Mode: mode, Action: action, State: "queued", StartedAt: time.Now().Unix()}, actor.Username)
	if errors.Is(err, db.ErrTuningIDConflict) || errors.Is(err, db.ErrTuningBusy) {
		fail(w, 409, err.Error())
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	if created {
		delete(q.plans, in.PlanID)
		job := &tuningJob{id: op.ID}
		s.tuningJobs[n.ID] = job
		epoch := s.restoreEpoch.Load()
		nodeID := n.ID
		opCopy := op.TuningOperation
		s.goBackground(func() { s.runTuning(epoch, nodeID, q, opCopy, job) })
	}
	replyTuningJob(w, op)
}

func replyTuningJob(w http.ResponseWriter, op db.TuningRecord) {
	code := http.StatusAccepted
	if !tuningPending(op.State) {
		code = http.StatusOK
	}
	reply(w, code, op)
}

func (s *Server) tuningCancel(w http.ResponseWriter, r *http.Request) {
	if !emptyTuningInput(w, r) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	n, ok := s.tuningNode(w, r)
	if !ok {
		return
	}
	s.tuningMu.Lock()
	defer s.tuningMu.Unlock()
	last, err := s.store.LatestTuning(n.ID)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, 409, "no active operation")
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	job := s.tuningJobs[n.ID]
	if job == nil || job.id != last.ID || job.confirming || last.Action != "apply" || !tuningPending(last.State) {
		fail(w, 409, "operation is no longer cancellable")
		return
	}
	job.cancelRequested = true
	reply(w, 202, last)
}

func (s *Server) tuningCommand(ctx context.Context, q *peer, action, id string) (p.TuningReply, error) {
	return s.sendTuning(ctx, q, p.TuningRequest{Action: action, OperationID: id})
}

func (s *Server) sendTuning(ctx context.Context, q *peer, req p.TuningRequest) (p.TuningReply, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	env, err := s.WS.sendToPeer(ctx, q, p.HostTuning, req)
	var response p.TuningReply
	if err != nil {
		return response, err
	}
	if env.Type != p.HostTuningAck || json.Unmarshal(env.Payload, &response) != nil {
		return response, errors.New("invalid tuning acknowledgment")
	}
	s.WS.mu.Lock()
	if !q.supportsTuningPlans {
		response.Status.Plans = false
	}
	if snapshot := response.Status.Snapshot; snapshot != nil && snapshot.Congestion != "" {
		q.tcpAlgorithm = snapshot.Congestion
		q.tcpSampledAt = time.Now().Unix()
	}
	s.WS.mu.Unlock()
	return response, nil
}
func tuningPending(state string) bool {
	return state == "queued" || state == "running" || state == "awaiting_confirm"
}
func tuningFinished(state string) bool {
	switch state {
	case "applied", "rolled_back", "unchanged", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func (s *Server) recordTuning(epoch uint64, node int64, original, update p.TuningOperation) {
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		return
	}
	if original.ID != update.ID || original.Action != update.Action || original.PlanID != update.PlanID {
		return
	}
	update.StartedAt = original.StartedAt
	update.Mode, update.PlanID = original.Mode, original.PlanID
	if !tuningPending(update.State) {
		update.FinishedAt = time.Now().Unix()
	}
	if err := s.store.UpdateTuning(node, update); err != nil {
		log.Printf("record tuning %s: %v", original.ID, err)
	}
}

func (s *Server) runTuning(epoch uint64, node int64, q *peer, op p.TuningOperation, job *tuningJob) {
	defer func() {
		s.tuningMu.Lock()
		if s.tuningJobs[node] == job {
			delete(s.tuningJobs, node)
		}
		s.tuningMu.Unlock()
		if replacement := s.WS.currentPeer(node); replacement != nil {
			s.reconcileTuning(node, replacement)
		}
	}()
	state := func(status, msg string) { op.State = status; op.Message = msg; s.recordTuning(epoch, node, op, op) }
	s.tuningMu.Lock()
	cancelled := job.cancelRequested
	s.tuningMu.Unlock()
	if cancelled {
		state("cancelled", "cancelled before application")
		return
	}
	state("running", "")
	request := p.TuningRequest{Action: op.Action, OperationID: op.ID, PlanID: op.PlanID}
	if op.PlanID != "" {
		request.Action = "apply_plan"
	}
	response, err := s.sendTuning(context.Background(), q, request)
	if err != nil {
		state("unconfirmed", err.Error())
		return
	}
	if !response.OK {
		if current := response.Status.Current; current != nil && current.ID == op.ID {
			if current.Action != op.Action || current.PlanID != op.PlanID {
				state("unconfirmed", "operation identity mismatch")
				return
			}
			if tuningFinished(current.State) {
				s.recordTuning(epoch, node, op, *current)
			} else {
				op.Changes = current.Changes
				state("unconfirmed", response.Error)
			}
		} else {
			state("failed", response.Error)
		}
		return
	}
	report := response.Status.Current
	if report == nil || report.ID != op.ID || report.Action != op.Action || report.PlanID != op.PlanID {
		state("unconfirmed", "operation ID or action mismatch")
		return
	}
	if tuningFinished(report.State) {
		s.recordTuning(epoch, node, op, *report)
		return
	}
	if report.State != "awaiting_confirm" {
		state("unconfirmed", "unexpected operation state")
		return
	}
	op.Changes = report.Changes
	state("awaiting_confirm", report.Message)

	// A new request/response after provisional application verifies connectivity
	// over the same authenticated peer. Reconnects must never confirm an old lease.
	response, err = s.tuningCommand(context.Background(), q, "status", "")
	if err != nil || !response.OK || s.WS.currentPeer(node) != q {
		state("unconfirmed", "could not verify the original session; local rollback pending")
		return
	}
	report = response.Status.Current
	if report == nil || report.ID != op.ID || report.Action != op.Action || report.PlanID != op.PlanID {
		state("unconfirmed", "verification returned a different operation")
		return
	}
	if tuningFinished(report.State) {
		s.recordTuning(epoch, node, op, *report)
		return
	}
	if report.State != "awaiting_confirm" {
		state("unconfirmed", "host did not verify provisional settings")
		return
	}
	s.tuningMu.Lock()
	action := "confirm"
	if job.cancelRequested {
		action = "cancel"
	}
	job.confirming = true
	s.tuningMu.Unlock()
	response, err = s.tuningCommand(context.Background(), q, action, op.ID)
	if err != nil || !response.OK {
		if err == nil && response.Status.Current != nil && response.Status.Current.ID == op.ID && response.Status.Current.Action == op.Action && response.Status.Current.PlanID == op.PlanID && tuningFinished(response.Status.Current.State) {
			s.recordTuning(epoch, node, op, *response.Status.Current)
			return
		}
		state("unconfirmed", "final host confirmation unavailable")
		return
	}
	report = response.Status.Current
	if report == nil || report.ID != op.ID || report.Action != op.Action || report.PlanID != op.PlanID || !tuningFinished(report.State) {
		state("unconfirmed", "unexpected final host status")
		return
	}
	s.recordTuning(epoch, node, op, *report)
}

// On restart/reconnect read the durable result; never replay an interrupted
// mutation or send confirm on a replacement session.
func (s *Server) reconcileTuning(node int64, q *peer) {
	epoch := s.restoreEpoch.Load()
	s.tuningMu.Lock()
	last, err := s.store.LatestTuning(node)
	running := s.tuningJobs[node] != nil
	s.tuningMu.Unlock()
	if running || err != nil || (!tuningPending(last.State) && last.State != "unconfirmed" && !last.RecoveryPending) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for {
		res, err := s.tuningCommand(ctx, q, "status", "")
		if s.WS.currentPeer(node) != q {
			return
		}
		report := res.Status.Current
		matches := err == nil && res.OK && report != nil && report.ID == last.ID && report.Action == last.Action && report.PlanID == last.PlanID
		if matches && tuningFinished(report.State) {
			s.recordTuning(epoch, node, last.TuningOperation, *report)
			if !report.RecoveryPending {
				return
			}
		}
		last.State = "unconfirmed"
		last.Message = "waiting for a verified local result after reconnection"
		s.recordTuning(epoch, node, last.TuningOperation, last.TuningOperation)
		if !matches || (!tuningPending(report.State) && !report.RecoveryPending) {
			return
		}
		// A reconnected node can still be waiting for its watchdog. Observe
		// the local rollback even when no administrator has the panel open.
		select {
		case <-ctx.Done():
			return
		case <-q.done:
			return
		case <-time.After(5 * time.Second):
		}
	}
}
