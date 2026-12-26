package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/config"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/updater"
	"github.com/orbishub/orbishub/internal/version"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type CommandHandler func(context.Context, p.Envelope) (p.Envelope, error)
type Client struct {
	Config          config.AgentConfig
	Supervisor      *MultiKernelSupervisor
	Handler         CommandHandler
	RuntimeStatus   func() map[string]p.KernelRuntimeInfo
	AllowLocalProbe bool
	OnRestart       func()
	accessReceipts  bool
	accessDelivery  accessDelivery
}

func (c *Client) Run(ctx context.Context) (runErr error) {
	u, e := url.Parse(c.Config.HubURL)
	if e != nil {
		return e
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		u.Scheme = "ws"
	default:
		return errors.New("invalid hub scheme")
	}
	if u.Host == "" || u.User != nil || c.Config.HeartbeatInterval <= 0 {
		return errors.New("invalid agent configuration")
	}
	u.Path = u.JoinPath("ws/agent").Path
	u.RawQuery = ""
	u.Fragment = ""
	startupID := uuid.NewString()
	normHub := normalizeHubURL(c.Config.HubURL)
	codeHash := ""
	if strings.TrimSpace(c.Config.EnrollCode) != "" {
		codeHash = hashCode(c.Config.EnrollCode)
	}
	pending := codeHash != ""
	usingCandidate := false
	register := pending || strings.TrimSpace(c.Config.NodeToken) == ""
	if pending {
		if id, ok := loadConfirmedIdentity(c.Config.DataDir, normHub); ok && id.EnrollCodeHash == codeHash {
			// This enrollment code was already promoted on a previous run.
			c.Config.NodeToken = id.NodeToken
			clearCandidateIdentity(c.Config.DataDir)
			pending = false
			usingCandidate = false
			register = false
		} else if cand, ok := loadCandidateIdentity(c.Config.DataDir, normHub); ok && cand.EnrollCodeHash == codeHash {
			// Saved candidate from an earlier attempt whose HTTP response may have been lost.
			c.Config.NodeToken = cand.NodeToken
			usingCandidate = true
			register = false
		}
	} else if strings.TrimSpace(c.Config.NodeToken) == "" {
		if id, ok := loadConfirmedIdentity(c.Config.DataDir, normHub); ok {
			c.Config.NodeToken = id.NodeToken
			register = false
		} else if cand, ok := loadCandidateIdentity(c.Config.DataDir, normHub); ok {
			c.Config.NodeToken = cand.NodeToken
			usingCandidate = true
			pending = true
			register = false
		}
	}
	start := time.Now()
	delay := time.Second
	uncertain := pending && !register
	var outbox *trafficOutbox
	var bindOutbox func(string) error
	if c.Supervisor != nil {
		outbox, e = openOutbox(c.Config.DataDir)
		if e != nil {
			c.Supervisor.Close()
			return e
		}
		defer outbox.db.Close()
		worker, stop := context.WithCancel(ctx)
		var workers sync.WaitGroup
		started := false
		bindOutbox = func(token string) error {
			if err := outbox.bind(normHub, token, c.nodeID(token)); err != nil {
				return err
			}
			if !started {
				started = true
				interval := c.Config.TrafficInterval
				if interval <= 0 {
					interval = 10 * time.Second
				}
				workers.Go(func() { outbox.run(worker, c.Supervisor, interval) })
			}
			return nil
		}
		defer func() {
			stop()
			c.Supervisor.Close()
			workers.Wait()
			if !started {
				var pending p.TrafficOutboxStats
				for _, kernel := range c.Supervisor.kernels {
					kernel.collector.addOutboxMetrics(&pending)
				}
				if pending.PendingSamples == 0 {
					return
				}
				if err := outbox.bind(normHub, startupID, 0); err != nil {
					runErr = errors.Join(runErr, fmt.Errorf("isolate unconfirmed traffic: %w", err))
					return
				}
			}
			if err := outbox.collect(c.Supervisor); err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("persist final traffic counters: %w", err))
			}
		}()
		if !register {
			if err := bindOutbox(c.Config.NodeToken); err != nil {
				return err
			}
		}
	}
	for ctx.Err() == nil {
		if register {
			token, cand, err := c.resolveEnrollmentDetail(ctx, nil)
			if ctx.Err() != nil {
				return nil
			}
			if token == "" {
				return err
			}
			uncertain = err != nil
			usingCandidate = cand
			pending = cand
			c.Config.NodeToken = token
			if bindOutbox != nil {
				if err := bindOutbox(token); err != nil {
					return err
				}
			}
			register = false
		}
		conn, resp, e := websocket.DefaultDialer.DialContext(ctx, u.String(), http.Header{"Authorization": []string{"Bearer " + c.Config.NodeToken}})
		if e == nil {
			log.Printf("agent connected to %s", u.Redacted())
			connected := time.Now()
			c.accessReceipts = resp != nil && resp.Header.Get(p.AccessLogReceiptHeader) == "1"
			confirmed, healthy := c.sessionWithIdentity(ctx, conn, start, startupID, codeHash, usingCandidate, outbox)
			if confirmed {
				usingCandidate = false
				pending = false
				uncertain = false
			}
			delay = sessionBackoff(delay, healthy, time.Since(connected))
		} else {
			status := 0
			if resp != nil {
				status = resp.StatusCode
				resp.Body.Close()
			}
			if (pending || usingCandidate) && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
				if !uncertain {
					// Candidate was rejected by Hub before promotion; remove only candidate
					// and preserve any previously confirmed agent-identity.json.
					clearCandidateIdentity(c.Config.DataDir)
					return errors.New("enrollment candidate expired, revoked or already used")
				}
				register = true
			}
			if ctx.Err() == nil {
				if status != 0 {
					log.Printf("agent dial %s failed (HTTP %d): %v", u.Redacted(), status, e)
				} else {
					log.Printf("agent dial %s failed: %v", u.Redacted(), e)
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay + time.Duration(rand.Int64N(int64(delay/4)))):
		}
		delay = min(30*time.Second, delay*2)
	}
	return nil
}

func (c *Client) nodeID(token string) int64 {
	for _, load := range []func(string, string) (persistedAgentIdentity, bool){loadConfirmedIdentity, loadCandidateIdentity} {
		if id, ok := load(c.Config.DataDir, c.Config.HubURL); ok && id.NodeToken == token {
			return id.NodeID
		}
	}
	return 0
}

func sessionBackoff(delay time.Duration, healthy bool, uptime time.Duration) time.Duration {
	if healthy || uptime >= time.Minute {
		return time.Second
	}
	return delay
}

func hubControl(kind string) bool {
	switch kind {
	case p.Ping, p.StopNode, p.PushKernelConfig, p.RestartKernel, p.InstallKernel, p.UpgradeAgent, p.FetchLogs,
		p.KickUser, p.ProbeLatency, p.ProbeRealitySNI, p.TraceRoute, p.DetectPublicIP, p.ProbeUnlock, p.LinkTest, p.PortHopping:
		return true
	}
	return false
}

type sessionReadiness struct {
	modern, stopped, written bool
}

func (ready *sessionReadiness) legacy(kind string) bool {
	switch kind {
	case p.IdentityConfirm:
		ready.modern = true
	case p.StopNode:
		ready.stopped = true
	}
	return !ready.modern && !ready.stopped && !ready.written && hubControl(kind)
}

func (c *Client) session(parent context.Context, conn *websocket.Conn, start time.Time, outbox *trafficOutbox) {
	_, _ = c.sessionWithIdentity(parent, conn, start, "", "", false, outbox)
}

func (c *Client) sessionWithIdentity(parent context.Context, conn *websocket.Conn, start time.Time, startupID, codeHash string, usingCandidate bool, outbox *trafficOutbox) (identityConfirmed bool, sawHubMessage bool) {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	var confirmedAtomic atomic.Bool
	var sawMsgAtomic atomic.Bool
	if !usingCandidate {
		confirmedAtomic.Store(true)
	}
	defer func() {
		cancel()
		conn.Close()
		wg.Wait()
		identityConfirmed = confirmedAtomic.Load()
		sawHubMessage = sawMsgAtomic.Load()
	}()
	const wsReadTimeout = 45 * time.Second
	conn.SetReadLimit(p.MaxConfigMessageBytes)
	_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
	conn.SetPingHandler(func(appData string) error {
		_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(5*time.Second))
	})
	var writeMu sync.Mutex
	send := func(env p.Envelope) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return conn.WriteJSON(env)
	}
	host, _ := os.Hostname()
	status := c.RuntimeStatus
	if status == nil {
		status = func() map[string]p.KernelRuntimeInfo { return map[string]p.KernelRuntimeInfo{} }
	}
	canUpgrade, _ := updater.CanSelfUpgrade()
	managed := managedUpgrade()
	canUpgrade = canUpgrade || managed
	linuxNode := c.Supervisor != nil && runtime.GOOS == "linux"
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{
		MaxConfigMessageBytes: p.MaxConfigMessageBytes, SupportsTrace: true,
		SupportsStop: c.Supervisor != nil, SupportsPortHopping: linuxNode,
		SupportsLinkTest: linuxNode, LegacyHostService: linuxNode && legacyHostService(), SupportsUpgrade: canUpgrade,
		SupportsRealityProbe: true, SupportsUnlockProbe: true, SupportsIPDetect: true,
		SupportsIdentityConfirm: true, StartupID: startupID,
		Distro: detectLinuxDistro(), CPUCores: runtime.NumCPU(),
		SupportsAccessLog: c.Supervisor != nil, AgentVersion: version.Version,
		OS: runtime.GOOS, Arch: runtime.GOARCH, Hostname: host, Kernels: status(),
	})
	if err := send(hello); err != nil {
		log.Printf("agent hello failed: %v", err)
		return
	}
	// Buffered command queue keeps the WS reader free to handle Ping control
	// frames and fast commands (ping/trace/probe) even during a long kernel install.
	if !c.accessDelivery.sent.IsZero() {
		c.accessDelivery.failed()
	}
	var links linkService
	type work struct {
		ctx context.Context
		env p.Envelope
	}
	commands := make(chan work, 16)
	stops := make(chan work, 1)
	drain := make(chan chan struct{})
	var wake <-chan struct{}
	if outbox != nil {
		wake = outbox.wake
	}
	var trafficReady atomic.Bool
	committed := make(chan string, 1)
	accessReplies := make(chan p.Envelope, 1)
	probes := make(chan p.Envelope, 1)
	heartbeatNow := make(chan struct{}, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		var commandCtx context.Context
		var interrupt context.CancelFunc
		beginCommands := func() {
			if interrupt != nil {
				interrupt()
			}
			commandCtx, interrupt = context.WithCancel(ctx)
		}
		beginCommands()
		defer func() { interrupt() }()
		var ready sessionReadiness
		var confirmedNode int64
		authorize := func(nodeID int64) bool {
			if nodeID > 0 && confirmedNode > 0 && confirmedNode != nodeID {
				return false
			}
			if outbox != nil && nodeID > 0 && confirmedNode == 0 {
				if err := outbox.bind(c.Config.HubURL, c.Config.NodeToken, nodeID); err != nil {
					log.Printf("cannot bind traffic stream: %v", err)
					return false
				}
				confirmedNode = nodeID
			}
			if !trafficReady.Swap(true) && outbox != nil {
				select {
				case outbox.wake <- struct{}{}:
				default:
				}
			}
			return true
		}
		for {
			_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
			var m p.Envelope
			if err := conn.ReadJSON(&m); err != nil {
				if ctx.Err() == nil {
					log.Printf("agent session closed: %v", err)
				}
				return
			}
			legacy := ready.legacy(m.Type)
			if m.Type == p.IdentityConfirm {
				var ic p.IdentityConfirmPayload
				if json.Unmarshal(m.Payload, &ic) == nil {
					// Discard stale confirmations from a previous startup or session.
					if ic.StartupID != "" && startupID != "" && ic.StartupID != startupID {
						continue
					}
					if ic.TokenFingerprint != "" && ic.TokenFingerprint != hashCode(c.Config.NodeToken) {
						continue
					}
					if ic.NodeID <= 0 || (ic.Stage != "hello_confirmed" && ic.Stage != "agent_ready") {
						continue
					}
					if !authorize(ic.NodeID) {
						return
					}
					sawMsgAtomic.Store(true)
					if !confirmedAtomic.Load() {
						if err := promoteCandidateIdentity(c.Config.DataDir, c.Config.HubURL, c.Config.NodeToken, codeHash, ic.NodeID, ic.EnrollmentID); err != nil {
							log.Printf("agent failed to promote confirmed identity: %v", err)
						} else {
							confirmedAtomic.Store(true)
						}
					}
					if ic.Stage == "hello_confirmed" {
						select {
						case heartbeatNow <- struct{}{}:
						default:
						}
					}
					if ic.Stage == "agent_ready" && !ready.written && !ready.stopped && confirmedAtomic.Load() {
						ready.written = writeAgentReadyMarkers(c.Config.DataDir, managed, startupID, ic)
					}
				}
				continue
			}
			// Legacy Hub compatibility: an older Hub without IdentityConfirm confirms
			// the session by sending normal control frames after Hello.
			if hubControl(m.Type) {
				sawMsgAtomic.Store(true)
				if !ready.modern && !authorize(0) {
					return
				}
			}
			if legacy && managed {
				ready.written = writeLegacyConnectedMarker()
			}
			if legacy && usingCandidate && !confirmedAtomic.Load() {
				// Fallback promotion only when talking to a legacy Hub that sent a
				// post-Hello control message without supporting IdentityConfirm.
				if err := promoteCandidateIdentity(c.Config.DataDir, c.Config.HubURL, c.Config.NodeToken, codeHash, 0, 0); err == nil {
					confirmedAtomic.Store(true)
				}
			}
			switch m.Type {
			case p.StopNode:
				beginCommands()
				select {
				case stops <- work{ctx, m}:
				default:
					busy, _ := p.NewEnvelope(p.CommandAck, m.RequestID, p.CommandAckPayload{Error: "stop already pending"})
					if send(busy) != nil {
						return
					}
				}
			case p.LinkTest:
				if !linuxNode {
					continue
				}
				var req p.LinkRound
				if json.Unmarshal(m.Payload, &req) != nil {
					return
				}
				// Register the round before dispatch so a subsequent stop cannot overtake it.
				run := links.prepare(ctx, req)
				wg.Add(1)
				go func(id string) {
					defer wg.Done()
					res := run()
					ack, err := p.NewEnvelope(p.LinkTestAck, id, res)
					if err != nil || send(ack) != nil {
						cancel()
					}
				}(m.RequestID)
			case p.AccessLogCommitted:
				select {
				case accessReplies <- m:
				case <-ctx.Done():
					return
				}
			case p.TrafficCommitted:
				select {
				case committed <- m.RequestID:
				case <-ctx.Done():
					return
				}
			case p.Ping:
				env, e := p.NewEnvelope(p.Pong, m.RequestID, p.PongPayload{})
				if e == nil {
					env.RequestID = m.RequestID
					if send(env) != nil {
						return
					}
				}
			case p.TraceRoute:
				select {
				case traceSlots <- struct{}{}:
					wg.Add(1)
					go func(m p.Envelope) {
						defer wg.Done()
						defer func() { <-traceSlots }()
						ack := handleTrace(ctx, m.Payload)
						env, err := p.NewEnvelope(p.TraceRouteAck, m.RequestID, ack)
						if err != nil || send(env) != nil {
							cancel()
						}
					}(m)
				default:
					busy := p.TraceRouteAckPayload{CommandAckPayload: p.CommandAckPayload{Error: "trace busy (limit is 4 concurrent traces)"}}
					if env, err := p.NewEnvelope(p.TraceRouteAck, m.RequestID, busy); err == nil && send(env) != nil {
						return
					}
				}
			case p.ProbeLatency:
				select {
				case probes <- m:
				default:
					busy := p.ProbeLatencyAckPayload{CommandAckPayload: p.CommandAckPayload{Error: "probe busy"}}
					if env, err := p.NewEnvelope(p.ProbeLatencyAck, m.RequestID, busy); err == nil && send(env) != nil {
						return
					}
				}
			case p.ProbeRealitySNI:
				select {
				case realityProbeSlots <- struct{}{}:
					wg.Add(1)
					go func(m p.Envelope) {
						defer wg.Done()
						defer func() { <-realityProbeSlots }()
						ack := handleRealitySNIProbe(ctx, m.Payload, c.AllowLocalProbe)
						env, err := p.NewEnvelope(p.ProbeRealitySNIAck, m.RequestID, ack)
						if err != nil || send(env) != nil {
							cancel()
						}
					}(m)
				default:
					busy := p.ProbeRealitySNIAckPayload{CommandAckPayload: p.CommandAckPayload{Error: "reality SNI probe busy"}}
					if env, err := p.NewEnvelope(p.ProbeRealitySNIAck, m.RequestID, busy); err == nil && send(env) != nil {
						return
					}
				}
			case p.ProbeUnlock:
				select {
				case unlockProbeSlots <- struct{}{}:
					wg.Add(1)
					go func(m p.Envelope) {
						defer wg.Done()
						defer func() { <-unlockProbeSlots }()
						ack := handleUnlockProbe(ctx, m.Payload)
						env, err := p.NewEnvelope(p.ProbeUnlockAck, m.RequestID, ack)
						if err != nil || send(env) != nil {
							cancel()
						}
					}(m)
				default:
					busy := p.ProbeUnlockAckPayload{CommandAckPayload: p.CommandAckPayload{Error: "unlock probe busy"}}
					if env, err := p.NewEnvelope(p.ProbeUnlockAck, m.RequestID, busy); err == nil && send(env) != nil {
						return
					}
				}
			case p.DetectPublicIP:
				select {
				case ipDetectSlots <- struct{}{}:
					wg.Add(1)
					go func(m p.Envelope) {
						defer wg.Done()
						defer func() { <-ipDetectSlots }()
						ack := handleDetectPublicIP(ctx, m.Payload)
						env, err := p.NewEnvelope(p.DetectPublicIPAck, m.RequestID, ack)
						if err != nil || send(env) != nil {
							cancel()
						}
					}(m)
				default:
					busy := p.DetectPublicIPAckPayload{CommandAckPayload: p.CommandAckPayload{Error: "IP detect busy"}}
					if env, err := p.NewEnvelope(p.DetectPublicIPAck, m.RequestID, busy); err == nil && send(env) != nil {
						return
					}
				}
			default:
				select {
				case commands <- work{commandCtx, m}:
				default:
					if env, err := p.NewEnvelope(p.CommandAck, m.RequestID, p.CommandAckPayload{Error: "agent command queue full"}); err == nil && send(env) != nil {
						return
					}
				}
			}
		}
	}()
	tick := time.NewTicker(c.Config.HeartbeatInterval)
	defer tick.Stop()
	interval := c.Config.TrafficInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	report := time.NewTicker(interval)
	defer report.Stop()
	s := sampler{}
	s.cpu()
	// Keep kernel commands and ping responsive during a multi-target probe.
	// One worker per session also bounds concurrency across overlapping requests.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-ctx.Done():
				return
			case m := <-probes:
				ack := handleProbe(ctx, m.Payload, c.AllowLocalProbe)
				env, err := p.NewEnvelope(p.ProbeLatencyAck, m.RequestID, ack)
				if err != nil || send(env) != nil {
					cancel()
					return
				}
			}
		}
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			var job work
			select {
			case <-ctx.Done():
				return
			case job = <-stops:
			default:
				select {
				case <-ctx.Done():
					return
				case job = <-stops:
				case job = <-commands:
				}
			}
			m := job.env
			env, e := c.executeCommand(job.ctx, m, &wg, outbox, drain)
			if e != nil {
				env, _ = p.NewEnvelope(p.CommandAck, m.RequestID, p.CommandAckPayload{Error: e.Error()})
			}
			env.RequestID = m.RequestID
			sendErr := send(env)
			if m.Type == p.PushKernelConfig && e == nil && sendErr == nil {
				// Immediately follow a successful ConfigAck with a live Heartbeat so
				// Hub can confirm the running kernel hash without waiting HeartbeatInterval.
				select {
				case heartbeatNow <- struct{}{}:
				default:
				}
			}
			if m.Type == p.UpgradeAgent && e == nil && !managed {
				updater.RequestRestart()
				if c.OnRestart != nil {
					time.AfterFunc(400*time.Millisecond, c.OnRestart)
				}
				if sendErr != nil {
					cancel()
				}
				return
			}
			if sendErr != nil {
				cancel()
				return
			}
		}
	}()
	inFlight := ""
	lastSend := time.Time{}
	var draining chan struct{}
	sendNext := func() error {
		if inFlight != "" && time.Since(lastSend) < 30*time.Second {
			return nil
		}
		if outbox == nil || !trafficReady.Load() {
			return nil
		}
		env, err := outbox.next()
		if err != nil || env == nil {
			if err == nil && draining != nil {
				close(draining)
				draining = nil
			}
			return err
		}
		inFlight = env.RequestID
		lastSend = time.Now()
		return send(*env)
	}
	accessBudget := 0
	sendAccess := func() error {
		if c.Supervisor == nil || accessBudget == 0 {
			return nil
		}
		accessBudget--
		return c.accessDelivery.send(c.Supervisor, c.accessReceipts, send)
	}
	sendHeartbeat := func() error {
		h := s.sample(c.Config.DataDir)
		h.UptimeSec = int64(time.Since(start).Seconds())
		h.Kernels = status()
		if c.Supervisor != nil {
			m := c.Supervisor.trafficMetrics()
			h.AccessLogs = m.AccessLogs
			c.accessDelivery.report(h.AccessLogs)
			h.ConnectionsUnavailable = h.Kernels["xray"].Running
			h.UpRate, h.DownRate, h.ActiveConnections = m.UpRate, m.DownRate, m.ActiveConnections
			if outbox != nil {
				h.TrafficOutbox = outbox.stats(c.Supervisor)
			}
		}
		env, _ := p.NewEnvelope(p.Heartbeat, "", h)
		return send(env)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeatNow:
			if sendHeartbeat() != nil {
				return
			}
		case <-wake:
			if sendNext() != nil {
				return
			}
		case draining = <-drain:
			if sendNext() != nil {
				return
			}
		case reply := <-accessReplies:
			if c.accessDelivery.accept(reply) && sendAccess() != nil {
				return
			}
		case id := <-committed:
			if id != inFlight {
				continue
			}
			inFlight = ""
			if outbox != nil {
				if err := outbox.acknowledge(id); err != nil {
					return
				}
				if sendNext() != nil {
					return
				}
			}
		case <-report.C:
			if sendNext() != nil {
				return
			}
			accessBudget = maxAccessBatchesPerCycle
			if sendAccess() != nil {
				return
			}
		case <-tick.C:
			if sendHeartbeat() != nil {
				return
			}
		}
	}
}

func (c *Client) executeCommand(ctx context.Context, command p.Envelope, workers *sync.WaitGroup, box *trafficOutbox, drain chan<- chan struct{}) (p.Envelope, error) {
	if err := ctx.Err(); err != nil {
		return p.Envelope{}, err
	}
	if command.Type == p.UpgradeAgent {
		return c.handleUpgradeAgent(ctx, command)
	}
	if c.Handler == nil {
		return p.Envelope{}, errors.New("unsupported command")
	}
	switch command.Type {
	case p.InstallKernel:
		done := make(chan struct{})
		var reply p.Envelope
		var err error
		workers.Go(func() {
			defer close(done)
			reply, err = c.Handler(ctx, command)
		})
		select {
		case <-done:
		case <-ctx.Done():
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				return p.Envelope{}, ctx.Err()
			}
		}
		return reply, err
	case p.StopNode:
		stopCtx, cancel := context.WithTimeout(ctx, 19*time.Second)
		defer cancel()
		reply, err := c.Handler(stopCtx, command)
		if box == nil || c.Supervisor == nil {
			return reply, err
		}
		if persistErr := box.collect(c.Supervisor); persistErr != nil {
			return p.Envelope{}, errors.Join(err, fmt.Errorf("persist final traffic: %w", persistErr))
		}
		delivery, finish := context.WithTimeout(ctx, 3*time.Second)
		defer finish()
		done := make(chan struct{})
		select {
		case drain <- done:
			select {
			case <-done:
			case <-delivery.Done():
			}
		case <-delivery.Done():
		}
		return reply, err
	default:
		return c.Handler(ctx, command)
	}
}

func managedUpgrade() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	exe = strings.TrimSuffix(exe, " (deleted)")
	if exe == "/usr/local/libexec/orbishub-agent-managed" {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		resolved = strings.TrimSuffix(resolved, " (deleted)")
		return resolved == "/usr/local/libexec/orbishub-agent-managed"
	}
	return false
}

func detectLinuxDistro() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	b, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			v := strings.TrimSpace(strings.TrimPrefix(line, "PRETTY_NAME="))
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

func writeLegacyConnectedMarker() bool {
	ver := strings.TrimPrefix(version.Version, "v")
	return writeFileAtomic("/run/orbishub-agent/connected", []byte(ver), 0600) == nil
}

func writeAgentReadyMarkers(dataDir string, managed bool, startupID string, ic p.IdentityConfirmPayload) bool {
	ver := strings.TrimPrefix(version.Version, "v")
	meta, _ := json.Marshal(map[string]any{
		"version":       ver,
		"startup_id":    startupID,
		"session_id":    ic.SessionID,
		"node_id":       ic.NodeID,
		"enrollment_id": ic.EnrollmentID,
		"ready_at":      time.Now().Unix(),
	})
	ok := false
	if dataDir != "" {
		if writeFileAtomic(filepath.Join(dataDir, "agent-ready.json"), meta, 0600) == nil {
			ok = true
		}
	}
	if managed {
		if writeFileAtomic("/run/orbishub-agent/connected", []byte(ver), 0600) == nil {
			ok = true
		}
		_ = writeFileAtomic("/run/orbishub-agent/ready.json", meta, 0600)
	} else if st, err := os.Stat("/run/orbishub-agent"); err == nil && st.IsDir() {
		if writeFileAtomic("/run/orbishub-agent/connected", []byte(ver), 0600) == nil {
			ok = true
		}
		_ = writeFileAtomic("/run/orbishub-agent/ready.json", meta, 0600)
	}
	return ok
}

func writeFileAtomic(dest string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".tmp-ready-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, dest)
}

func (c *Client) handleUpgradeAgent(ctx context.Context, m p.Envelope) (p.Envelope, error) {
	var req p.UpgradeAgentPayload
	if err := json.Unmarshal(m.Payload, &req); err != nil {
		return p.Envelope{}, errors.New("invalid upgrade payload")
	}
	if managedUpgrade() {
		ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		release := strings.TrimSpace(req.Version)
		if release == "" || release == "latest" {
			rel, err := updater.FetchLatestRelease(ctx, nil, req.GitHubProxy, true)
			if err != nil {
				return p.Envelope{}, err
			}
			release = rel.TagName
		}
		result := requestHostUpgrade(ctx, "v"+strings.TrimPrefix(release, "v"))
		if !result.OK {
			return p.Envelope{}, errors.New(result.Error)
		}
		return p.NewEnvelope(p.CommandAck, m.RequestID, p.CommandAckPayload{OK: true})
	}
	can, mode := updater.CanSelfUpgrade()
	if !can {
		return p.Envelope{}, errors.New("agent self-upgrade is unavailable in " + mode + " mode")
	}
	jobCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	target, err := updater.DownloadAndReplaceSelf(jobCtx, nil, req.Version, req.GitHubProxy)
	if err != nil {
		return p.Envelope{}, err
	}
	log.Printf("agent upgraded binary to %s; scheduling restart", target)
	return p.NewEnvelope(p.CommandAck, m.RequestID, p.CommandAckPayload{OK: true})
}
