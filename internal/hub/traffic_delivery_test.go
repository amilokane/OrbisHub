package hub_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestNodeOutboxFollowsHeartbeatAndSession(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "meter", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	conn := dialAgentWS(t, f, n.Token)
	sendEnv(t, conn, p.Hello, "", p.HelloPayload{})
	wait := func(rate int64, online bool) *model.TrafficOutboxStats {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			var got model.Node
			raw := f.request("GET", fmt.Sprintf("/api/nodes/%d", n.ID), "", 200, &got)
			if strings.Contains(raw, "private-path") {
				t.Fatal("raw Agent database error exposed")
			}
			if got.Online == online && got.UpRate == rate {
				return got.TrafficOutbox
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for node metrics")
		return nil
	}
	st := p.TrafficOutboxStats{PendingSamples: 3, LastPersistError: "failed at /private-path", QueuedBatches: 8, OverflowBatches: 1}
	sendEnv(t, conn, p.Heartbeat, "", p.HeartbeatPayload{UpRate: 1, TrafficOutbox: &st})
	st.LastPersistError = "write"
	if got := wait(1, true); got == nil || *got != st {
		t.Fatalf("missing or incorrect outbox status: %+v", got)
	}
	sendEnv(t, conn, p.Heartbeat, "", p.HeartbeatPayload{UpRate: 2})
	if got := wait(2, true); got != nil {
		t.Fatal("stale outbox status", got)
	}
	sendEnv(t, conn, p.Heartbeat, "", p.HeartbeatPayload{UpRate: 3, TrafficOutbox: &st})
	wait(3, true)
	conn.Close()
	if got := wait(0, false); got != nil {
		t.Fatal("offline node exposed old status", got)
	}
}

func TestTrafficCommitReplayOverNewSession(t *testing.T) {
	f := setup(t)
	node, err := f.store.CreateNode(model.Node{Name: "meter", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	dial := func() *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": []string{"Bearer " + node.Token}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	b := p.TrafficBatchPayload{Stream: uuid.NewString(), Sequence: 1, Entries: []p.TrafficReportPayload{{Upload: 210}}}
	env, err := p.NewEnvelope(p.TrafficBatch, fmt.Sprintf("%s/%d", b.Stream, b.Sequence), b)
	if err != nil {
		t.Fatal(err)
	}
	first := dial()
	if err = first.WriteJSON(env); err != nil {
		t.Fatal(err)
	}
	// Drop the first ACK after its database transaction completed.
	deadline := time.Now().Add(3 * time.Second)
	for {
		n, err := f.store.GetNode(node.ID)
		if err != nil {
			t.Fatal(err)
		}
		if n.TrafficUsed == 210 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Hub never committed first batch")
		}
		time.Sleep(5 * time.Millisecond)
	}
	first.Close()
	second := dial()
	defer second.Close()
	if err = second.WriteJSON(env); err != nil {
		t.Fatal(err)
	}
	second.SetReadDeadline(time.Now().Add(3 * time.Second))
	var ack p.Envelope
	if err = second.ReadJSON(&ack); err != nil || ack.Type != p.TrafficCommitted || ack.RequestID != env.RequestID {
		t.Fatal("replay ACK", ack.Type, err)
	}
	n, err := f.store.GetNode(node.ID)
	if err != nil || n.TrafficUsed != 210 {
		t.Fatal(n.TrafficUsed, err)
	}
}
