package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"runtime"
	"strings"
	"sync"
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
	var outbox *trafficOutbox
	if c.Supervisor != nil {
		outbox, e = openOutbox(c.Config.DataDir)
		if e != nil {
			return e
		}
		defer outbox.db.Close()
		interval := c.Config.TrafficInterval
		if interval <= 0 {
			interval = 10 * time.Second
		}
		worker, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() { defer close(done); outbox.run(worker, c.Supervisor, interval) }()
		defer func() {
			// The worker may already be committing a periodic batch when the
			// last kernel exits. Drain again after both it and the producers stop.
			stop()
			c.Supervisor.Close()
			<-done
			if err := outbox.collect(c.Supervisor); err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("persist final traffic counters: %w", err))
			}
		}()
	}
	if ctx.Err() != nil {
		return nil
	}
	pending := c.Config.EnrollCode != ""
	register := pending || c.Config.NodeToken == ""
	if id, ok := loadPersistedIdentity(c.Config.DataDir); pending && ok && id.EnrollCodeHash == hashCode(strings.TrimSpace(c.Config.EnrollCode)) && id.HubURL == c.Config.HubURL {
		c.Config.NodeToken = id.NodeToken
		register = false
	}
	start := time.Now()
	delay := time.Second
	uncertain := pending && !register
	for ctx.Err() == nil {
		if register {
			token, err := c.ResolveEnrollment(ctx, nil)
			if ctx.Err() != nil {
				return nil
			}
			if token == "" {
				return err
			}
			uncertain = err != nil
			c.Config.NodeToken = token
			register = false
		}
		conn, resp, e := websocket.DefaultDialer.DialContext(ctx, u.String(), http.Header{"Authorization": []string{"Bearer " + c.Config.NodeToken}})
		if e == nil {
			pending = false
			log.Printf("agent connected to %s", u.Redacted())
			connected := time.Now()
			c.accessReceipts = resp != nil && resp.Header.Get(p.AccessLogReceiptHeader) == "1"
			c.session(ctx, conn, start, outbox)
			if time.Since(connected) > time.Minute {
				delay = time.Second
			}
		} else {
			status := 0
			if resp != nil {
				status = resp.StatusCode
				resp.Body.Close()
			}
			if pending && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
				if !uncertain {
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
func (c *Client) session(parent context.Context, conn *websocket.Conn, start time.Time, outbox *trafficOutbox) {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	defer func() { cancel(); conn.Close(); wg.Wait() }()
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
		SupportsStop: c.Supervisor != nil, SupportsTuning: c.Supervisor != nil,
		SupportsLinkTest: linuxNode, SupportsTuningPlans: linuxNode, SupportsUpgrade: canUpgrade,
		SupportsRealityProbe: true, SupportsUnlockProbe: true, SupportsIPDetect: true,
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
	commands := make(chan p.Envelope, 16)
	committed := make(chan string, 1)
	accessReplies := make(chan p.Envelope, 1)
	probes := make(chan p.Envelope, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		awaitingHello := managed
		for {
			_ = conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
			var m p.Envelope
			if err := conn.ReadJSON(&m); err != nil {
				if ctx.Err() == nil {
					log.Printf("agent session closed: %v", err)
				}
				return
			}
			if awaitingHello {
				if os.WriteFile("/run/orbishub-agent/connected", []byte(strings.TrimPrefix(version.Version, "v")), 0600) == nil {
					awaitingHello = false
				}
			}
			switch m.Type {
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
				case commands <- m:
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
			select {
			case <-ctx.Done():
				return
			case m := <-commands:
				var env p.Envelope
				var e error
				if m.Type == p.UpgradeAgent {
					env, e = c.handleUpgradeAgent(ctx, m)
				} else if c.Handler != nil {
					env, e = c.Handler(ctx, m)
				} else {
					e = errors.New("unsupported command")
				}
				if e != nil {
					env, _ = p.NewEnvelope(p.CommandAck, m.RequestID, p.CommandAckPayload{Error: e.Error()})
				}
				env.RequestID = m.RequestID
				sendErr := send(env)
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
		}
	}()
	inFlight := ""
	lastSend := time.Time{}
	sendNext := func() error {
		if inFlight != "" && time.Since(lastSend) < 30*time.Second {
			return nil
		}
		if outbox == nil {
			return nil
		}
		env, err := outbox.next()
		if err != nil || env == nil {
			return err
		}
		inFlight = env.RequestID
		lastSend = time.Now()
		return send(*env)
	}
	if sendNext() != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case reply := <-accessReplies:
			c.accessDelivery.accept(reply)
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
			if c.Supervisor != nil {
				if err := c.accessDelivery.send(c.Supervisor, c.accessReceipts, send); err != nil {
					return
				}
			}
		case <-tick.C:
			h := s.sample(c.Config.DataDir)
			h.UptimeSec = int64(time.Since(start).Seconds())
			h.Kernels = status()
			if c.Supervisor != nil {
				m := c.Supervisor.trafficMetrics()
				h.AccessLogs = m.AccessLogs
				c.accessDelivery.report(h.AccessLogs)
				h.ConnectionsUnavailable = h.Kernels["xray"].Running
				h.UpRate, h.DownRate, h.ActiveConnections = m.UpRate, m.DownRate, m.ActiveConnections
			}
			env, _ := p.NewEnvelope(p.Heartbeat, "", h)
			if send(env) != nil {
				return
			}
		}
	}
}

func managedUpgrade() bool {
	exe, err := os.Executable()
	return err == nil && exe == "/usr/local/libexec/orbishub-agent-managed"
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
		raw, _ := json.Marshal(p.TuningRequest{Action: "upgrade", Release: "v" + strings.TrimPrefix(release, "v")})
		result := handleHostTuning(ctx, raw, tuningSocket)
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
