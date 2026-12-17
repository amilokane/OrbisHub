package hub_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func tuningSocket(t *testing.T, f *fixture, n model.Node, existing ...p.PortHopRule) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": {"Bearer " + n.Token}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{OS: "linux", SupportsTuning: true})
	if err = conn.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	// The Hub also checks for rules retained while the node was offline.
	last, err := f.store.LatestTuning(n.ID)
	if err != nil || (last.State != "unconfirmed" && last.State != "queued" && last.State != "running" && last.State != "awaiting_confirm") {
		env, _ := tuningRequest(t, conn, "status")
		ack, _ := p.NewEnvelope(p.HostTuningAck, env.RequestID, p.TuningReply{OK: true, Status: p.TuningStatus{Writable: true, PortHops: existing}})
		if err = conn.WriteJSON(ack); err != nil {
			t.Fatal(err)
		}
	}
	heartbeat, _ := p.NewEnvelope(p.Heartbeat, "", p.HeartbeatPayload{UptimeSec: 73})
	if err = conn.WriteJSON(heartbeat); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/nodes/%d", n.ID)
	for deadline := time.Now().Add(3 * time.Second); ; {
		var info model.Node
		f.request("GET", path, "", 200, &info)
		if info.Online && info.UptimeSec == 73 {
			return conn
		}
		if time.Now().After(deadline) {
			t.Fatal("hello not processed")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func tuningRequest(t *testing.T, conn *websocket.Conn, action string) (p.Envelope, p.TuningRequest) {
	t.Helper()
	return tuningRequestWithin(t, conn, action, 3*time.Second)
}

func tuningRequestWithin(t *testing.T, conn *websocket.Conn, action string, timeout time.Duration) (p.Envelope, p.TuningRequest) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(timeout))
	var env p.Envelope
	if err := conn.ReadJSON(&env); err != nil {
		t.Fatal(err)
	}
	var req p.TuningRequest
	if env.Type != p.HostTuning || json.Unmarshal(env.Payload, &req) != nil || req.Action != action {
		t.Fatalf("wanted %s, got %+v", action, env)
	}
	return env, req
}

func tuningRespond(t *testing.T, c *websocket.Conn, request p.Envelope, op p.TuningOperation) {
	t.Helper()
	ack, _ := p.NewEnvelope(p.HostTuningAck, request.RequestID, p.TuningReply{OK: true, Status: p.TuningStatus{Supported: true, Writable: true, Current: &op}})
	if err := c.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
}

func waitTuningRecord(t *testing.T, f *fixture, node int64, state string) db.TuningRecord {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; {
		got, err := f.store.LatestTuning(node)
		if err == nil && got.State == state {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected %s, got %+v %v", state, got, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestReconnectClearsStalePortHopping(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "stale-hops", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	c := tuningSocket(t, f, n, p.PortHopRule{ListenPort: 443, PortRanges: []string{"2000-2010"}})
	env, req := tuningRequest(t, c, "sync_port_hopping")
	if len(req.PortHops) != 0 {
		t.Fatal("expected empty rule set", req)
	}
	ack, _ := p.NewEnvelope(p.HostTuningAck, env.RequestID, p.TuningReply{OK: false, Error: "private agent details"})
	if err = c.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(2 * time.Second); ; {
		var info model.Node
		f.request("GET", fmt.Sprintf("/api/nodes/%d", n.ID), "", 200, &info)
		status := info.SyncResults["port_hopping"]
		if status.Error == "rejected" && !status.Pending && status.RetryAt > status.AttemptedAt {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing rejection or retry: %+v", status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The retry first re-reads the retained rules from this same session.
	env, _ = tuningRequestWithin(t, c, "status", 8*time.Second)
	stale := p.TuningStatus{Writable: true, PortHops: []p.PortHopRule{{ListenPort: 443, PortRanges: []string{"2000-2010"}}}}
	ack, _ = p.NewEnvelope(p.HostTuningAck, env.RequestID, p.TuningReply{OK: true, Status: stale})
	if err := c.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	env, req = tuningRequest(t, c, "sync_port_hopping")
	if len(req.PortHops) != 0 {
		t.Fatal("retry did not remove stale rules")
	}
	ack, _ = p.NewEnvelope(p.HostTuningAck, env.RequestID, p.TuningReply{OK: true, Status: p.TuningStatus{Writable: true}})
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

func TestTuningAdminOnly(t *testing.T) {
	f := setup(t)
	u, err := f.store.CreateUser(model.User{Username: "member", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{"", u.SubToken} {
		f.token = token
		f.request("GET", "/api/nodes/1/tuning", "", 401, nil)
		f.request("GET", "/api/nodes/1/tuning/history", "", 401, nil)
		for _, suffix := range []string{"", "/rollback", "/cancel", "/preview", "/apply-plan", "/archives", "/test", "/test/cancel"} {
			f.request("POST", "/api/nodes/1/tuning"+suffix, "{}", 401, nil)
		}
	}
}

func TestTuningZeroInputApplyAndRollback(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/nodes/%d/tuning", n.ID)
	f.request("POST", path, `{"arbitrary":"setting"}`, 400, nil)
	socket := tuningSocket(t, f, n)
	f.request("POST", path+"/preview", `{"mode":"queue","queue":"htb","rate_mbps":-1}`, 400, nil)
	f.request("POST", path+"/preview", `{"mode":"smart","command":"invalid"}`, 400, nil)
	f.request("POST", path+"/preview", `{"mode":"congestion","algorithm":"bbr"}`, 409, nil)
	f.request("POST", path+"/test", `{"peer":1,"budget_mib":128,"host":"invalid"}`, 400, nil)
	for _, action := range []string{"apply", "rollback"} {
		url := path
		if action == "rollback" {
			url += "/rollback"
		}
		key := uuid.NewString()
		post := func(want int) p.TuningOperation {
			t.Helper()
			request, _ := http.NewRequest("POST", f.url+url, strings.NewReader("{}"))
			request.Header.Set("Authorization", "Bearer "+f.token)
			request.Header.Set("Idempotency-Key", key)
			resp, err := f.client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			var op p.TuningOperation
			if resp.StatusCode != want || json.NewDecoder(resp.Body).Decode(&op) != nil {
				t.Fatalf("bad POST %s: %s", action, resp.Status)
			}
			return op
		}
		first := post(202)
		conflict := path
		if action == "apply" {
			conflict += "/rollback"
		}
		f.request("POST", conflict, "{}", 409, nil)
		var duplicate p.TuningOperation
		f.request("POST", url, "{}", 202, &duplicate)
		if duplicate.ID != first.ID || first.ID != key {
			t.Fatal("duplicate mutation")
		}
		env, req := tuningRequest(t, socket, action)
		if req.OperationID != first.ID {
			t.Fatal(req)
		}
		op := p.TuningOperation{ID: req.OperationID, Action: action, State: "awaiting_confirm", Changes: []p.TuningChange{{Key: "congestion", Before: "cubic", After: "bbr"}}}
		tuningRespond(t, socket, env, op)
		env, _ = tuningRequest(t, socket, "status")
		tuningRespond(t, socket, env, op)
		env, req = tuningRequest(t, socket, "confirm")
		if req.OperationID != first.ID {
			t.Fatal(req)
		}
		op.State = "applied"
		if action == "rollback" {
			op.State = "rolled_back"
		}
		tuningRespond(t, socket, env, op)
		got := waitTuningRecord(t, f, n.ID, op.State)
		if got.Admin != "root" || got.StartedAt <= 0 || got.FinishedAt < got.StartedAt || len(got.Changes) != 1 {
			t.Fatal(got)
		}
		if again := post(200); again.ID != first.ID || again.State != op.State {
			t.Fatal(again)
		}
	}
	var history []db.TuningRecord
	f.request("GET", path+"/history", "", 200, &history)
	if len(history) != 2 || history[0].Action != "rollback" {
		t.Fatal(history)
	}
}

func TestTuningSessionLossReadsLocalRollback(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	c := tuningSocket(t, f, n)
	var submitted p.TuningOperation
	f.request("POST", fmt.Sprintf("/api/nodes/%d/tuning", n.ID), "{}", 202, &submitted)
	env, req := tuningRequest(t, c, "apply")
	op := p.TuningOperation{ID: req.OperationID, Action: "apply", State: "awaiting_confirm"}
	tuningRespond(t, c, env, op)
	tuningRequest(t, c, "status")
	c.Close()
	waitTuningRecord(t, f, n.ID, "unconfirmed")
	c = tuningSocket(t, f, n)
	// Reconnection may only read the helper's durable result; it cannot
	// confirm the application from the previous session.
	env, _ = tuningRequest(t, c, "status")
	op.State = "rolled_back"
	op.Message = "local deadline expired"
	tuningRespond(t, c, env, op)
	got := waitTuningRecord(t, f, n.ID, "rolled_back")
	if got.ID != submitted.ID || got.Message != op.Message {
		t.Fatal(got)
	}
}

func TestTuningReconcilesWatchdogAfterHelperReadbackError(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "recovery", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	c := tuningSocket(t, f, n)
	var op p.TuningOperation
	f.request("POST", fmt.Sprintf("/api/nodes/%d/tuning", n.ID), "{}", 202, &op)
	env, _ := tuningRequest(t, c, "apply")
	op.State = "running"
	op.Changes = []p.TuningChange{{Key: "net.core.default_qdisc", Before: "pfifo_fast", After: "fq"}}
	ack, err := p.NewEnvelope(p.HostTuningAck, env.RequestID, p.TuningReply{
		Error:  "readback failed; recovery pending",
		Status: p.TuningStatus{Current: &op},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = c.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	env, _ = tuningRequest(t, c, "status")
	op.State = "rolled_back"
	op.Message = "watchdog recovered saved host settings"
	tuningRespond(t, c, env, op)
	got := waitTuningRecord(t, f, n.ID, "rolled_back")
	if got.Admin != "root" || len(got.Changes) != 1 {
		t.Fatal(got)
	}
}

func TestTuningCancelRestoresProvisionalApply(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	c := tuningSocket(t, f, n)
	path := fmt.Sprintf("/api/nodes/%d/tuning", n.ID)
	var op p.TuningOperation
	f.request("POST", path, "", 202, &op)
	env, _ := tuningRequest(t, c, "apply")
	f.request("POST", path+"/cancel", "", 202, nil)
	op.State = "awaiting_confirm"
	tuningRespond(t, c, env, op)
	env, _ = tuningRequest(t, c, "status")
	tuningRespond(t, c, env, op)
	env, req := tuningRequest(t, c, "cancel")
	if req.OperationID != op.ID {
		t.Fatal(req)
	}
	op.State = "cancelled"
	tuningRespond(t, c, env, op)
	waitTuningRecord(t, f, n.ID, "cancelled")
}
