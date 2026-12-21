package hub_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/hub"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func hopSocket(t *testing.T, f *fixture, n model.Node, legacy bool, existing ...p.PortHopRule) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": {"Bearer " + n.Token}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{OS: "linux", LegacyTuning: legacy, SupportsPortHopping: !legacy})
	if err = conn.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	// The Hub also checks for rules retained while the node was offline.
	env, _ := hopRequest(t, conn, "status")
	ackType := p.PortHoppingAck
	requestType := p.PortHopping
	if legacy {
		requestType, ackType = p.LegacyHostRequest, p.LegacyHostAck
	}
	if env.Type != requestType {
		t.Fatalf("unexpected protocol: %s", env.Type)
	}
	ack, _ := p.NewEnvelope(ackType, env.RequestID, p.PortHopReply{OK: true, Status: p.PortHopStatus{HelperVersion: "test", Writable: true, PortHops: existing}})
	if err = conn.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	heartbeat, _ := p.NewEnvelope(p.Heartbeat, "", p.HeartbeatPayload{UptimeSec: 73, TCPAlgorithm: "bbr"})
	if err = conn.WriteJSON(heartbeat); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/nodes/%d", n.ID)
	for deadline := time.Now().Add(3 * time.Second); ; {
		var info model.Node
		f.request("GET", path, "", 200, &info)
		if info.Online && info.UptimeSec == 73 {
			if info.TCPAlgorithm != "bbr" || info.TCPSampledAt == 0 {
				t.Fatal("missing TCP sample")
			}
			return conn
		}
		if time.Now().After(deadline) {
			t.Fatal("hello not processed")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func hopRequest(t *testing.T, conn *websocket.Conn, action string) (p.Envelope, p.PortHopRequest) {
	t.Helper()
	return hopRequestWithin(t, conn, action, 3*time.Second)
}

func hopRequestWithin(t *testing.T, conn *websocket.Conn, action string, timeout time.Duration) (p.Envelope, p.PortHopRequest) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(timeout))
	var env p.Envelope
	if err := conn.ReadJSON(&env); err != nil {
		t.Fatal(err)
	}
	var req p.PortHopRequest
	if env.Type != p.LegacyHostRequest && env.Type != p.PortHopping || json.Unmarshal(env.Payload, &req) != nil || req.Action != action {
		t.Fatalf("wanted %s, got %+v", action, env)
	}
	return env, req
}

func TestReconnectClearsStalePortHopping(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "stale-hops", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	c := hopSocket(t, f, n, true, p.PortHopRule{ListenPort: 443, PortRanges: []string{"2000-2010"}})
	env, req := hopRequest(t, c, "sync_port_hopping")
	if len(req.PortHops) != 0 {
		t.Fatal("expected empty rule set", req)
	}
	ack, _ := p.NewEnvelope(p.LegacyHostAck, env.RequestID, p.PortHopReply{OK: false, Error: "private agent details"})
	if err = c.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); ; {
		var info model.Node
		f.request("GET", fmt.Sprintf("/api/nodes/%d", n.ID), "", 200, &info)
		status := info.SyncResults["port_hopping"]
		if info.LegacyHostService && status.Error == "rejected" && !status.Pending && status.RetryAt > status.AttemptedAt {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing rejection or retry: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The retry first re-reads the retained rules from this same session.
	env, _ = hopRequestWithin(t, c, "status", 8*time.Second)
	stale := p.PortHopStatus{Writable: true, PortHops: []p.PortHopRule{{ListenPort: 443, PortRanges: []string{"2000-2010"}}}}
	ack, _ = p.NewEnvelope(p.LegacyHostAck, env.RequestID, p.PortHopReply{OK: true, Status: stale})
	if err := c.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	env, req = hopRequest(t, c, "sync_port_hopping")
	if len(req.PortHops) != 0 {
		t.Fatal("retry did not remove stale rules")
	}
	ack, _ = p.NewEnvelope(p.LegacyHostAck, env.RequestID, p.PortHopReply{OK: true, Status: p.PortHopStatus{Writable: true}})
	if err := c.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); ; {
		var info model.Node
		f.request("GET", fmt.Sprintf("/api/nodes/%d", n.ID), "", 200, &info)
		status := info.SyncResults["port_hopping"]
		if status.AttemptedAt > 0 && !status.Pending && status.Error == "" && status.RetryAt == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("error persisted after successful retry: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLinkTestRoutesAndRetiredTuning(t *testing.T) {
	f := setup(t)
	f.request("GET", "/api/nodes/1/link-test", "", 401, nil)
	f.request("POST", "/api/nodes/1/link-test", "{}", 401, nil)
	f.request("POST", "/api/nodes/1/link-test/cancel", "{}", 401, nil)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "link", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/nodes/%d", n.ID)
	f.request("GET", path+"/link-test", "", 200, nil)
	f.request("POST", path+"/link-test", "{}", 400, nil)
	f.request("POST", path+"/link-test/cancel", "{}", 409, nil)
	for _, suffix := range []string{"", "/preview", "/apply-plan", "/rollback", "/archives", "/sync-port-hopping", "/test"} {
		f.request("GET", path+"/tuning"+suffix, "", 404, nil)
		f.request("POST", path+"/tuning"+suffix, "{}", 404, nil)
	}
}

func TestPortHoppingRejectsStaleAcknowledgment(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "new-host", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	old := p.PortHopRule{ListenPort: 443, PortRanges: []string{"2000-2010"}}
	c := hopSocket(t, f, n, false, old)
	env, req := hopRequest(t, c, "sync_port_hopping")
	if env.Type != p.PortHopping || len(req.PortHops) != 0 {
		t.Fatal("expected new protocol and empty rules")
	}
	ack, _ := p.NewEnvelope(p.PortHoppingAck, env.RequestID, p.PortHopReply{OK: true, Status: p.PortHopStatus{HelperVersion: "test", PortHops: []p.PortHopRule{old}}})
	if err = c.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); ; {
		var node model.Node
		f.request("GET", fmt.Sprintf("/api/nodes/%d", n.ID), "", 200, &node)
		if node.SyncResults["port_hopping"].Error == "rejected" && !node.LegacyHostService {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(node.SyncResults)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLinkTestWithoutHostService(t *testing.T) {
	f := setup(t)
	// Only WebSocket messages travel over loopback. Documentation addresses
	// stand in for the two endpoints and the peers return synthetic results.
	f.s = hub.NewServer(config.HubConfig{TrustProxy: true, JWTSecret: "test-key"}, f.store, nil)
	srv := httptest.NewServer(f.s)
	t.Cleanup(func() { srv.Close(); f.s.WS.Close() })
	f.url = srv.URL
	f.login("first-password", 200)
	connect := func(ip string) (int64, *websocket.Conn) {
		n, err := f.store.CreateNode(model.Node{Name: ip, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": {"Bearer " + n.Token}, "X-Forwarded-For": {ip}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{OS: "linux", SupportsLinkTest: true})
		if err = c.WriteJSON(hello); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(2 * time.Second); ; {
			var node model.Node
			f.request("GET", fmt.Sprintf("/api/nodes/%d", n.ID), "", 200, &node)
			if node.SupportsLinkTest {
				return n.ID, c
			}
			if time.Now().After(deadline) {
				t.Fatal("node not ready")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	id, source := connect("192.0.2.1")
	other, receiver := connect("192.0.2.2")
	path := fmt.Sprintf("/api/nodes/%d/link-test", id)
	start := fmt.Sprintf(`{"peer":%d,"budget_mib":32}`, other)
	receive := func(c *websocket.Conn, role string) func(p.LinkResult) {
		var env p.Envelope
		var round p.LinkRound
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if err := c.ReadJSON(&env); err != nil {
			t.Fatal(err)
		}
		if env.Type != p.LinkTest || json.Unmarshal(env.Payload, &round) != nil || round.Role != role {
			t.Fatalf("wanted %s, got %s %s", role, env.Type, round.Role)
		}
		if role == "send" && round.Bytes != 32<<20 {
			t.Fatal("unexpected budget", round.Bytes)
		}
		return func(result p.LinkResult) {
			ack, _ := p.NewEnvelope(p.LinkTestAck, env.RequestID, result)
			if err := c.WriteJSON(ack); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, want := range []string{"cancelled", "budget", "failed"} {
		var job struct{ ID, State string }
		f.request("POST", path, start, 202, &job)
		if job.State != "running" || job.ID == "" {
			t.Fatal(job)
		}
		receive(receiver, "listen")(p.LinkResult{Port: 22345})
		sent := receive(source, "send")
		switch want {
		case "cancelled":
			f.request("POST", path, start, 409, nil)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if _, err := f.s.WS.SendCommand(ctx, other, p.UpgradeAgent, p.UpgradeAgentPayload{}); err == nil || ctx.Err() != nil {
				t.Fatal("upgrade was not rejected during measurement")
			}
			f.request("POST", path+"/cancel", fmt.Sprintf(`{"id":%q}`, job.ID), 202, nil)
			receive(source, "stop")(p.LinkResult{})
			receive(receiver, "stop")(p.LinkResult{})
		case "budget":
			sent(p.LinkResult{Bytes: 32 << 20, Seconds: 2, Limited: true})
			receive(receiver, "stop")(p.LinkResult{})
		case "failed":
			receiver.Close()
			receive(source, "stop")(p.LinkResult{})
		}
		for deadline := time.Now().Add(3 * time.Second); ; {
			var status struct{ Current struct{ ID, State string } }
			f.request("GET", path, "", 200, &status)
			if status.Current.ID == job.ID && status.Current.State == want {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal(status, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestHeartbeatRefreshesAlgorithmAndManagedUpgradeState(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "managed", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	c := hopSocket(t, f, n, false)
	path := fmt.Sprintf("/api/nodes/%d", n.ID)
	for _, cc := range []string{"cubic", ""} {
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		finished := make(chan error, 1)
		go func() {
			_, err := f.s.WS.SendCommand(ctx, n.ID, p.UpgradeAgent, p.UpgradeAgentPayload{Version: "v1.6.9"})
			finished <- err
		}()
		var command p.Envelope
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if err := c.ReadJSON(&command); err != nil || command.Type != p.UpgradeAgent {
			t.Fatal("upgrade did not become available", err, command.Type)
		}
		ack, _ := p.NewEnvelope(p.CommandAck, command.RequestID, p.CommandAckPayload{OK: true})
		if err := c.WriteJSON(ack); err != nil {
			t.Fatal(err)
		}
		if err := <-finished; err != nil {
			t.Fatal(err)
		}
		hb, _ := p.NewEnvelope(p.Heartbeat, "", p.HeartbeatPayload{TCPAlgorithm: cc})
		if err := c.WriteJSON(hb); err != nil {
			t.Fatal(err)
		}
		status, _ := hopRequest(t, c, "status")
		ack, _ = p.NewEnvelope(p.PortHoppingAck, status.RequestID, p.PortHopReply{OK: true, Status: p.PortHopStatus{HelperVersion: "test", Writable: true}})
		if err := c.WriteJSON(ack); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(time.Second); ; {
			var node model.Node
			f.request("GET", path, "", 200, &node)
			if !node.SyncResults["port_hopping"].Pending && node.TCPAlgorithm == cc && (node.TCPSampledAt > 0) == (cc != "") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("unexpected sample or pending update", node.TCPAlgorithm, node.TCPSampledAt)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
