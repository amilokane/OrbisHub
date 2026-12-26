package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

type peer struct {
	sessionID               string
	connectedAt             time.Time
	helloAt                 time.Time
	lastHeartbeatAt         time.Time
	heartbeatCount          int64
	agentVersion            string
	os                      string
	arch                    string
	distro                  string
	cpuCores                int
	startupID               string
	supportsIdentityConfirm bool
	activeEnrollmentID      int64
	confirmedReady          bool
	candidateEnrollmentID   int64 // non-zero until promoted on Hello
	linkIP                  string
	supportsLinkTest        bool
	legacyHops              bool
	legacyHostService       bool
	linkBusy                bool
	upgradeUntil            time.Time
	upgradeAccepted         bool
	tcpAlgorithm            string
	tcpSampledAt            int64
	hopMu                   sync.Mutex // serialize edits and reconnect reconciliation
	hopAttempt              uint64     // guarded by WSManager.mu
	hopResult               model.SyncResult
	hopRecheck              time.Time // slow retry on heartbeat after transient failures
	token                   string    // immutable authenticated identity
	epoch                   uint64    // restoreEpoch when this session was registered
	c                       *websocket.Conn
	write                   sync.Mutex
	done                    chan struct{}
	doneOnce                sync.Once
	pending                 map[string]chan p.Envelope
	stopRequestID           string          // guarded by WSManager.mu
	requestedInstalls       map[string]bool // installs this session may have started
	metrics                 p.HeartbeatPayload
	hello                   bool
	stopOnly                atomic.Bool                    // transitions under write to keep shutdown the final command
	reported                map[string]p.KernelRuntimeInfo // guarded by WSManager.mu
	persistedKernels        map[string]p.KernelRuntimeInfo // last kernel state written to SQLite, guarded by WSManager.mu
	lastSeenAt              time.Time                      // latest heartbeat time in memory, guarded by WSManager.mu
	lastSeenSavedAt         time.Time                      // last time last_seen_at was persisted to SQLite, guarded by WSManager.mu
	configs                 map[string]kernelSyncState     // desired state for this session, guarded by WSManager.mu
	pendingRuntimes         map[string]*model.RuntimeAuthSnapshot
	checkingConfigs         bool
	nextDiscovery           time.Time
	supportsStop            bool
	supportsPortHopping     bool // guarded by WSManager.mu
	supportsTrace           bool // guarded by WSManager.mu
	supportsUpgrade         bool // guarded by WSManager.mu
	supportsRealityProbe    bool // guarded by WSManager.mu
	supportsUnlockProbe     bool // guarded by WSManager.mu
	supportsIPDetect        bool // guarded by WSManager.mu
	maxConfigBytes          int  // advertised by Hello, guarded by WSManager.mu
	stopping                bool
}

const (
	rateBucketSec         = 5
	maxRateSamples        = 60
	lastSeenPersistWindow = 60 * time.Second
)

type WSManager struct {
	mu           sync.Mutex
	peers        map[int64]*peer
	retired      map[string]*peer // stop-only sessions, never addressable by node ID
	latency      map[int64]model.NodeLatency
	routes       map[int64]model.NodeRoute
	unlockProbes map[int64]model.NodeUnlockProbe
	rates        []model.RateSample
	onDisconnect func(int64) // called with mu held
}

func (m *WSManager) recordRatesLocked(nowUnix int64) {
	if nowUnix <= 0 {
		return
	}
	bucket := (nowUnix / rateBucketSec) * rateBucketSec
	var up, down int64
	var conn int
	var unavailable bool
	for _, q := range m.peers {
		if q == nil || q.stopOnly.Load() || q.stopping {
			continue
		}
		up += q.metrics.UpRate
		down += q.metrics.DownRate
		conn += q.metrics.ActiveConnections
		unavailable = unavailable || q.metrics.ConnectionsUnavailable
	}
	minTs := bucket - (maxRateSamples-1)*rateBucketSec
	keep := 0
	for keep < len(m.rates) && m.rates[keep].Ts < minTs {
		keep++
	}
	if keep > 0 {
		m.rates = slices.Delete(m.rates, 0, keep)
	}
	sample := model.RateSample{Ts: bucket, UpRate: up, DownRate: down, ActiveConnections: conn, ConnectionsUnavailable: unavailable}
	if n := len(m.rates); n > 0 && m.rates[n-1].Ts == bucket {
		m.rates[n-1] = sample
		return
	}
	if len(m.rates) > 0 && m.rates[len(m.rates)-1].Ts > bucket {
		return
	}
	if len(m.rates) >= maxRateSamples {
		m.rates = slices.Delete(m.rates, 0, len(m.rates)-maxRateSamples+1)
	}
	m.rates = append(m.rates, sample)
}

func (m *WSManager) RecordRates(nowUnix int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recordRatesLocked(nowUnix)
}

func (m *WSManager) rateSnapshot(nowUnix int64) []model.RateSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recordRatesLocked(nowUnix)
	if len(m.rates) == 0 {
		return []model.RateSample{}
	}
	return slices.Clone(m.rates)
}

func (m *WSManager) online(id int64) bool {
	return m.currentPeer(id) != nil
}

func (m *WSManager) currentPeer(id int64) *peer {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.peers[id]
}

func (m *WSManager) realityProbeSupport(id int64) (online bool, supported bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.peers[id]
	if q == nil || q.stopping || q.stopOnly.Load() {
		return false, false
	}
	return true, q.supportsRealityProbe
}

func (m *WSManager) setLatency(id int64, res model.NodeLatency) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(res.Points) == 0 {
		delete(m.latency, id)
		return
	}
	res.Points = slices.Clone(res.Points)
	m.latency[id] = res
}

func (q *peer) closeDone() {
	if q != nil {
		q.doneOnce.Do(func() { close(q.done) })
	}
}

func (m *WSManager) drop(id int64, q *peer) {
	if q != nil && m.peers[id] == q {
		delete(m.peers, id)
		q.closeDone()
		if q.c != nil {
			q.c.Close()
		}
	}
}
func (m *WSManager) dropRetired(q *peer) {
	if q != nil && m.retired[q.token] == q {
		delete(m.retired, q.token)
		q.closeDone()
		if q.c != nil {
			q.c.Close()
		}
	}
}
func (m *WSManager) disconnect(id int64, q *peer) {
	if q != nil && m.peers[id] == q {
		m.drop(id, q)
		m.recordRatesLocked(time.Now().Unix())
		if m.onDisconnect != nil {
			m.onDisconnect(id)
		}
	}
}

func (m *WSManager) Disconnect(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.disconnect(id, m.peers[id])
}
func (m *WSManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, q := range m.peers {
		m.drop(id, q)
	}
	for _, q := range m.retired {
		m.dropRetired(q)
	}
}
func (m *WSManager) SendCommand(ctx context.Context, id int64, t string, v any) (p.Envelope, error) {
	return m.sendToPeer(ctx, m.currentPeer(id), t, v)
}

// Bind a command to the session for which its configuration was prepared.
// A reconnect after restore may belong to another node with the same ID.
func (m *WSManager) sendToPeer(ctx context.Context, q *peer, t string, v any) (p.Envelope, error) {
	if t != p.UpgradeAgent || q == nil {
		return m.request(ctx, q, t, v, false)
	}
	// Reserve both sides of a link test against single, fleet and scheduled
	// upgrades. A successful upgrade replaces this session. A failed managed
	// download can leave it connected until the systemd job times out.
	m.mu.Lock()
	if q.linkBusy || time.Now().Before(q.upgradeUntil) {
		m.mu.Unlock()
		return p.Envelope{}, errors.New("link test or upgrade in progress")
	}
	q.upgradeAccepted = false
	q.upgradeUntil = time.Now().Add(8 * time.Minute)
	m.mu.Unlock()
	ack, err := m.request(ctx, q, t, v, false)
	var result p.CommandAckPayload
	accepted := err == nil && ack.Type == p.CommandAck && json.Unmarshal(ack.Payload, &result) == nil && result.OK
	m.mu.Lock()
	q.upgradeAccepted = accepted
	if !accepted {
		q.upgradeUntil = time.Time{}
	} else if q.supportsPortHopping {
		// Recheck the local request on the next heartbeat. A failed download
		// leaves the same Agent running and should allow a retry immediately.
		q.hopRecheck = time.Now()
	}
	m.mu.Unlock()
	return ack, err
}

var errConfigMessageSize = errors.New("kernel configuration exceeds Agent message limit")

func (m *WSManager) request(ctx context.Context, q *peer, t string, v any, stopping bool) (p.Envelope, error) {
	if err := ctx.Err(); err != nil {
		return p.Envelope{}, err
	}
	if q == nil {
		return p.Envelope{}, errors.New("offline")
	}
	// A queued command must never target a different database generation.
	if epoch, ok := ctx.Value(restoreEpochKey{}).(uint64); ok && epoch != q.epoch {
		return p.Envelope{}, errors.New("database restored during command")
	}
	rid := uuid.NewString()
	if kick, ok := v.(p.KickUserPayload); t == p.KickUser && ok {
		for i, name := range kick.Identifiers {
			if name == "default" && i < len(kick.UserIDs) {
				kick.Identifiers = append(slices.Clone(kick.Identifiers), model.KernelStatsName(kick.UserIDs[i], name))
				break
			}
		}
		v = kick
	}
	env, e := p.NewEnvelope(t, rid, v)
	if e != nil {
		return p.Envelope{}, e
	}
	ch := make(chan p.Envelope, 1)
	m.mu.Lock()
	limit := q.maxConfigBytes
	if stopping {
		q.stopRequestID = rid
	}
	if install, ok := v.(p.InstallKernelPayload); t == p.InstallKernel && ok {
		if q.requestedInstalls == nil {
			q.requestedInstalls = make(map[string]bool)
		}
		q.requestedInstalls[install.KernelType] = true
	}
	q.pending[rid] = ch
	m.mu.Unlock()
	defer func() { m.mu.Lock(); delete(q.pending, rid); m.mu.Unlock() }()
	var configMessage []byte
	if t == p.PushKernelConfig {
		configMessage, e = json.Marshal(env)
		if e != nil {
			return p.Envelope{}, e
		}
		if limit <= 0 {
			limit = p.LegacyConfigMessageBytes
		}
		limit = min(limit, p.MaxConfigMessageBytes)
		if len(configMessage) > limit {
			hint := "reduce the number of users, inbounds or certificates on this node"
			if limit < p.MaxConfigMessageBytes && len(configMessage) <= p.MaxConfigMessageBytes {
				hint = "upgrade the Agent to enable larger configuration messages"
			}
			return p.Envelope{}, fmt.Errorf("%w (%d bytes, limit %d): %s", errConfigMessageSize, len(configMessage), limit, hint)
		}
	}
	q.write.Lock()
	if err := ctx.Err(); err != nil {
		q.write.Unlock()
		return p.Envelope{}, err
	}
	if q.stopOnly.Load() != stopping {
		q.write.Unlock()
		return p.Envelope{}, errors.New("node is stopping")
	}
	deadline := time.Now().Add(5 * time.Second)
	if len(configMessage) > p.LegacyConfigMessageBytes {
		deadline = time.Now().Add(20 * time.Second)
	}
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	q.c.SetWriteDeadline(deadline)
	if configMessage != nil {
		e = q.c.WriteMessage(websocket.TextMessage, configMessage)
	} else {
		e = q.c.WriteJSON(env)
	}
	q.write.Unlock()
	if e != nil {
		return p.Envelope{}, e
	}
	select {
	case r := <-ch:
		return r, nil
	case <-ctx.Done():
		return p.Envelope{}, ctx.Err()
	case <-q.done:
		return p.Envelope{}, errors.New("disconnected")
	}
}
func (m *WSManager) merge(n *model.Node) {
	m.mu.Lock()
	defer m.mu.Unlock()
	route, hasRoute := m.getRoute(n.ID)
	n.Route = nil
	if hasRoute {
		n.Route = &route
	}
	n.UnlockProbe = nil
	if up, ok := m.getUnlockProbe(n.ID); ok {
		n.UnlockProbe = &up
	}
	n.Latency = nil
	if latest, ok := m.latency[n.ID]; ok {
		latest.Points = slices.Clone(latest.Points)
		mergeRouteLabels(latest.Points, route)
		n.Latency = &latest
	}
	n.AccessLogs, n.SyncResults, n.TrafficOutbox = nil, nil, nil
	if q := m.peers[n.ID]; q != nil {
		n.AccessLogs = q.metrics.AccessLogs
		n.TrafficOutbox = q.metrics.TrafficOutbox
		n.SyncResults = make(map[string]model.SyncResult, len(q.configs)+1)
		for kind, state := range q.configs {
			n.SyncResults[kind] = state.result
		}
		if q.hopResult.AttemptedAt > 0 {
			n.SyncResults["port_hopping"] = q.hopResult
		}
		for i := range n.Kernels {
			if reason := q.configs[n.Kernels[i].KernelType].sizeError; reason != "" {
				n.Kernels[i].LastError = reason
			}
		}
		h := q.metrics
		n.Online = true
		n.SupportsLinkTest = q.supportsLinkTest
		n.LegacyHostService = q.legacyHostService
		n.TCPAlgorithm, n.TCPSampledAt = q.tcpAlgorithm, q.tcpSampledAt
		if !q.lastSeenAt.IsZero() && (n.LastSeenAt == nil || q.lastSeenAt.After(*n.LastSeenAt)) {
			ts := q.lastSeenAt
			n.LastSeenAt = &ts
		}
		n.CPUPercent = h.CPUPercent
		n.MemTotal = h.MemTotal
		n.MemUsed = h.MemUsed
		n.DiskUsed = h.DiskUsed
		n.DiskTotal = h.DiskTotal
		n.ActiveConnections = h.ActiveConnections
		n.ConnectionsUnavailable = h.ConnectionsUnavailable
		n.UpRate = h.UpRate
		n.DownRate = h.DownRate
		n.UptimeSec = h.UptimeSec
	}
}
func (s *Server) gateway(w http.ResponseWriter, r *http.Request) {
	if s.wsLimiter != nil {
		if ok, retry := s.wsLimiter.allow(s.subscriptionClientIP(r), time.Now()); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	// Pre-authenticate under gate, release gate during the network Upgrade I/O,
	// then re-verify credentials and register under gate in the same restore generation.
	token := bearer(r)
	authenticate := func() (model.Node, int64, bool, bool) {
		n, e := s.store.GetByToken(token)
		if e == nil {
			if !canConnect(n) {
				return model.Node{}, 0, false, false
			}
			return n, 0, false, true
		}
		if errors.Is(e, sql.ErrNoRows) && token != "" {
			if candNode, enrollID, cerr := s.store.NodeByCandidateToken(token); cerr == nil && canConnect(candNode) {
				return candNode, enrollID, false, true
			}
			retired, rerr := s.store.IsPendingStopToken(token)
			if rerr == nil && retired {
				return model.Node{}, 0, true, true
			}
		}
		return model.Node{}, 0, false, false
	}
	s.gate.Lock()
	epoch := s.restoreEpoch.Load()
	_, _, _, valid := authenticate()
	s.gate.Unlock()
	if !valid {
		fail(w, 401, "invalid node credentials")
		return
	}
	up := websocket.Upgrader{HandshakeTimeout: 5 * time.Second, Error: func(w http.ResponseWriter, r *http.Request, status int, e error) {
		fail(w, status, "websocket upgrade failed")
	}}
	c, e := up.Upgrade(w, r, http.Header{p.AccessLogReceiptHeader: {"1"}})
	if e != nil {
		return
	}
	s.gate.Lock()
	n, candidateEnrollID, retired, valid := authenticate()
	if epoch != s.restoreEpoch.Load() || !valid {
		s.gate.Unlock()
		c.Close()
		return
	}
	q := &peer{
		sessionID:             uuid.NewString(),
		connectedAt:           time.Now().UTC(),
		activeEnrollmentID:    n.ActiveEnrollmentID,
		candidateEnrollmentID: candidateEnrollID,
		linkIP:                s.subscriptionClientIP(r),
		token:                 token,
		epoch:                 s.restoreEpoch.Load(),
		c:                     c,
		done:                  make(chan struct{}),
		pending:               map[string]chan p.Envelope{},
	}
	q.stopOnly.Store(retired || !n.Enabled)
	q.metrics.ConnectionsUnavailable = true // waiting for the first heartbeat
	m := s.WS
	m.mu.Lock()
	if retired {
		m.dropRetired(m.retired[token])
		m.retired[token] = q
	} else if candidateEnrollID == 0 {
		m.drop(n.ID, m.peers[n.ID])
		m.peers[n.ID] = q
	}
	m.mu.Unlock()
	s.gate.Unlock()
	defer func() {
		var flushLastSeen bool
		var syncRelays bool
		m.mu.Lock()
		wasActive := m.peers[n.ID] == q
		if wasActive && !q.stopOnly.Load() && q.hello {
			syncRelays = true
			if q.lastSeenAt.After(q.lastSeenSavedAt) {
				flushLastSeen = true
			}
		}
		m.disconnect(n.ID, q)
		m.dropRetired(q)
		// Always close unpromoted candidate sessions too so ping goroutines & sockets never leak.
		q.closeDone()
		if q.c != nil {
			q.c.Close()
		}
		m.mu.Unlock()
		if flushLastSeen {
			s.restoreMu.RLock()
			if s.restoreEpoch.Load() == q.epoch {
				_ = s.store.UpdateLastSeenAndMeta(n.ID, "", "", "")
			}
			s.restoreMu.RUnlock()
		}
		if syncRelays {
			s.syncDependentRelaysAsync(n.ID, q.epoch)
		}
	}()
	c.SetReadLimit(p.MaxAgentMessageBytes)
	// WS control frames keep the connection alive independently of the
	// configurable metrics interval, including with older Agents.
	c.SetPongHandler(func(string) error { return c.SetReadDeadline(time.Now().Add(45 * time.Second)) })
	go func() {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-q.done:
				return
			case <-tick.C:
				if c.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
					c.Close()
					return
				}
			}
		}
	}()
	for {
		var env p.Envelope
		if e = c.SetReadDeadline(time.Now().Add(45 * time.Second)); e != nil {
			return
		}
		if e = c.ReadJSON(&env); e != nil {
			return
		}
		if !s.receive(n.ID, q, env) {
			return
		}
	}
}
func (s *Server) receive(id int64, q *peer, env p.Envelope) bool {
	// A restore can reuse a node ID with different credentials. Hold a shared
	// restore read lock so concurrent Agent telemetry does not serialize on
	// s.gate while restoreBackup still gets an exclusive stop-the-world barrier.
	switch env.Type {
	case p.Hello:
		s.gate.Lock()
		defer s.gate.Unlock()
	case p.Heartbeat, p.TrafficReport:
		s.restoreMu.RLock()
		defer s.restoreMu.RUnlock()
	}
	m := s.WS
	var kernels map[string]p.KernelRuntimeInfo
	var os, arch, version, distro, startupID string
	var cpuCores int
	var metrics *p.HeartbeatPayload
	var firstHello bool
	var maxConfigBytes int
	var legacyHops, legacyHostService, supportsLinkTest bool
	var supportsStop, supportsPortHopping, supportsTrace, supportsUpgrade, supportsRealityProbe, supportsUnlockProbe, supportsIPDetect, supportsIdentityConfirm bool
	switch env.Type {
	case p.Hello:
		var h p.HelloPayload
		if json.Unmarshal(env.Payload, &h) != nil {
			return false
		}
		os, arch, version, kernels = h.OS, h.Arch, h.AgentVersion, h.Kernels
		distro, cpuCores, startupID = h.Distro, h.CPUCores, h.StartupID
		supportsIdentityConfirm = h.SupportsIdentityConfirm
		supportsStop = h.SupportsStop
		legacyHops = h.LegacyTuning && !h.SupportsPortHopping && h.OS == "linux"
		legacyHostService = h.LegacyHostService
		supportsPortHopping = h.SupportsPortHopping || legacyHops
		supportsLinkTest = h.SupportsLinkTest
		supportsTrace = h.SupportsTrace
		supportsUpgrade = h.SupportsUpgrade
		supportsRealityProbe = h.SupportsRealityProbe
		supportsUnlockProbe = h.SupportsUnlockProbe
		supportsIPDetect = h.SupportsIPDetect
		maxConfigBytes = h.MaxConfigMessageBytes
	case p.Heartbeat:
		var h p.HeartbeatPayload
		if json.Unmarshal(env.Payload, &h) != nil {
			return false
		}
		// Older agents sent raw database errors, which can contain local paths.
		if st := h.TrafficOutbox; st != nil {
			switch st.LastPersistError {
			case "", "full", "readonly", "busy", "io":
			default:
				st.LastPersistError = "write"
			}
		}
		metrics = &h
		kernels = h.Kernels
	}
	m.mu.Lock()
	retired := m.retired[q.token] == q
	if !retired && m.peers[id] != q {
		// Permit an unpromoted candidate session to promote itself on Hello.
		if !(env.Type == p.Hello && q.epoch == s.restoreEpoch.Load() && q.candidateEnrollmentID > 0) {
			m.mu.Unlock()
			return false
		}
		candEnrollID := q.candidateEnrollmentID
		m.mu.Unlock()
		if err := s.store.PromoteCandidateToken(id, candEnrollID, q.token, q.sessionID, version); err != nil {
			return false
		}
		m.mu.Lock()
		q.candidateEnrollmentID = 0
		q.activeEnrollmentID = candEnrollID
		if old := m.peers[id]; old != nil && old != q {
			m.drop(id, old)
		}
		m.peers[id] = q
	}
	stopAck := (env.Type == p.CommandAck || env.Type == p.ConfigAck) && env.RequestID != "" && env.RequestID == q.stopRequestID
	if retired && env.Type != p.Hello && !stopAck {
		m.mu.Unlock()
		return true
	}
	var becomeReady bool
	var activeEnrollID int64
	var peerSupportsConfirm bool
	var peerStartupID string
	var peerSessionID string
	var peerAgentVer string
	var readySnapshots []*model.RuntimeAuthSnapshot
	switch env.Type {
	case p.Heartbeat:
		q.metrics = *metrics
		q.lastHeartbeatAt = time.Now().UTC()
		q.tcpAlgorithm, q.tcpSampledAt = "", 0
		if cc := metrics.TCPAlgorithm; cc != "" && len(cc) <= 32 {
			q.tcpAlgorithm, q.tcpSampledAt = cc, q.lastHeartbeatAt.Unix()
		}
		q.heartbeatCount++
		if kernels != nil {
			q.reported = kernels
			// Confirm any ACKed kernel config whose subsequent Heartbeat now reports
			// the kernel actually running with the exact expected ConfigHash (R7 / Batch J).
			for kind, rt := range kernels {
				if !rt.Running || rt.ConfigHash == "" {
					continue
				}
				if snap := q.pendingRuntimes[kind]; snap != nil && snap.ConfirmedHash == rt.ConfigHash {
					readySnapshots = append(readySnapshots, snap)
				}
			}
		}
		// Older Agents do not flag partial counts when Xray is running.
		q.metrics.ConnectionsUnavailable = metrics.ConnectionsUnavailable || q.reported["xray"].Running
		if q.hello && !retired && !q.stopOnly.Load() && !q.confirmedReady {
			q.confirmedReady = true
			becomeReady = true
			activeEnrollID = q.activeEnrollmentID
			peerSupportsConfirm = q.supportsIdentityConfirm
			peerStartupID = q.startupID
			peerSessionID = q.sessionID
			peerAgentVer = q.agentVersion
		}
	case p.Hello:
		firstHello = !q.hello
		q.hello = true
		q.helloAt = time.Now().UTC()
		q.agentVersion = version
		q.os = os
		q.arch = arch
		q.distro = distro
		q.cpuCores = cpuCores
		q.startupID = startupID
		q.supportsIdentityConfirm = supportsIdentityConfirm
		q.reported = kernels
		q.supportsStop = supportsStop
		q.supportsPortHopping = supportsPortHopping
		q.supportsLinkTest = supportsLinkTest
		q.legacyHops = legacyHops
		q.legacyHostService = legacyHostService
		q.supportsTrace = supportsTrace
		q.supportsUpgrade = supportsUpgrade
		q.supportsRealityProbe = supportsRealityProbe
		q.supportsUnlockProbe = supportsUnlockProbe
		q.supportsIPDetect = supportsIPDetect
		q.maxConfigBytes = maxConfigBytes
		activeEnrollID = q.activeEnrollmentID
		peerSupportsConfirm = q.supportsIdentityConfirm
		peerStartupID = q.startupID
		peerSessionID = q.sessionID
		peerAgentVer = q.agentVersion
		if firstHello && !retired {
			s.hostHelloLocked(id)
		}
	case p.TrafficBatch:
		m.mu.Unlock()
		return s.bookBatch(id, q, env)
	case p.TrafficReport:
		m.mu.Unlock()
		return s.traffic(id, env.Payload)
	case p.AccessLogBatch:
		m.mu.Unlock()
		return s.recordAccessLogs(id, q, env)
	case p.CommandAck, p.ConfigAck, p.LogsAck, p.ProbeLatencyAck, p.ProbeRealitySNIAck, p.ProbeUnlockAck, p.DetectPublicIPAck, p.TraceRouteAck, p.PortHoppingAck, p.LegacyHostAck, p.LinkTestAck, p.Pong:
		if ch := q.pending[env.RequestID]; ch != nil {
			select {
			case ch <- env:
			default:
			}
		}
		m.mu.Unlock()
		return true
	default:
		m.mu.Unlock()
		return true
	}
	now := time.Now().UTC()
	var persistLastSeen bool
	var changedKernels map[string]p.KernelRuntimeInfo
	if !retired {
		q.lastSeenAt = now
		if env.Type == p.Hello || os != "" || arch != "" || version != "" || now.Sub(q.lastSeenSavedAt) >= lastSeenPersistWindow {
			persistLastSeen = true
		}
		for t, k := range kernels {
			prev, known := q.persistedKernels[t]
			if !known || prev != k {
				if changedKernels == nil {
					changedKernels = make(map[string]p.KernelRuntimeInfo, len(kernels))
				}
				changedKernels[t] = k
			}
		}
	}
	m.mu.Unlock()
	if retired {
		s.beginNodeStop(model.Node{}, q)
		return true
	}
	isRetiredNow := func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.retired[q.token] == q
	}
	if persistLastSeen {
		if s.store.UpdateLastSeenAndMeta(id, os, arch, version) != nil {
			return isRetiredNow()
		}
		if firstHello {

			_ = s.store.RecordNodeEvent(model.NodeEvent{
				NodeID:   id,
				Type:     "online",
				Severity: "info",
				Summary:  "Agent connected",
				Detail:   fmt.Sprintf("version=%s session=%s", version, q.sessionID),
			})
		}
	}
	if env.Type == p.Hello || env.Type == p.Heartbeat {
		s.reconcileUpgradeTasks(id, q.sessionID, q.agentVersion, env.Type == p.Heartbeat)
	}
	for t, k := range changedKernels {
		if s.store.UpsertKernel(id, model.NodeKernel{KernelType: t, Installed: k.Installed, Running: k.Running, Version: k.Version, ConfigHash: k.ConfigHash, Status: k.Status, LastError: k.LastError}) != nil {
			return isRetiredNow()
		}
	}
	if persistLastSeen || len(changedKernels) > 0 {
		m.mu.Lock()
		if persistLastSeen {
			q.lastSeenSavedAt = now
		}
		if len(changedKernels) > 0 {
			if q.persistedKernels == nil {
				q.persistedKernels = make(map[string]p.KernelRuntimeInfo, len(changedKernels))
			}
			for t, k := range changedKernels {
				q.persistedKernels[t] = k
			}
		}
		m.mu.Unlock()
	}
	if env.Type == p.Hello {
		n, err := s.store.GetNode(id)
		if err != nil {
			return false
		}
		if !n.Enabled {
			if n.PendingAction == "" {
				n.PendingAction = "disable"
				if s.store.UpdateNode(n) != nil {
					return false
				}
			}
			s.beginNodeStop(n, q)
			return true
		}
		if peerSupportsConfirm {
			s.sendIdentityConfirmAsync(q, p.IdentityConfirmPayload{
				Stage:            "hello_confirmed",
				NodeID:           id,
				EnrollmentID:     activeEnrollID,
				SessionID:        peerSessionID,
				StartupID:        peerStartupID,
				AgentVersion:     peerAgentVer,
				TokenFingerprint: db.HashScopedToken(q.token),
			})
		}
	}
	for _, snap := range readySnapshots {
		if err := s.confirmRuntime(q, *snap); err != nil {
			// Retain the snapshot for retry on the next matching heartbeat.
			continue
		}
		m.mu.Lock()
		if q.pendingRuntimes[snap.KernelType] == snap {
			delete(q.pendingRuntimes, snap.KernelType)
		}
		m.mu.Unlock()
	}
	if becomeReady {
		_ = s.store.RecordEnrollmentHeartbeatReady(id, activeEnrollID, peerSessionID, peerAgentVer)
		if peerSupportsConfirm {
			s.sendIdentityConfirmAsync(q, p.IdentityConfirmPayload{
				Stage:            "agent_ready",
				NodeID:           id,
				EnrollmentID:     activeEnrollID,
				SessionID:        peerSessionID,
				StartupID:        peerStartupID,
				AgentVersion:     peerAgentVer,
				TokenFingerprint: db.HashScopedToken(q.token),
			})
		}
		s.onAgentSessionReady(id, peerSessionID, activeEnrollID, q.epoch)
	}
	s.scheduleConfigCheck(id, q)
	if firstHello {
		s.scheduleAutomaticProbes(id)
		s.syncDependentRelaysAsync(id, q.epoch)
		if supportsPortHopping && s.WS.currentPeer(id) == q {
			s.syncNodePortHoppingAsync(id)
		}
	}
	return true
}
