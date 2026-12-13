package hub_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestOfflineDeleteRequiresConfirmedShutdown(t *testing.T) {
	for _, modern := range []bool{true, false} {
		t.Run(fmt.Sprintf("modern=%t", modern), func(t *testing.T) {
			f := setup(t)
			f.login("first-password", 200)
			var node model.Node
			f.request("POST", "/api/nodes", `{"name":"installed"}`, 201, &node)
			if err := f.store.UpdateLastSeenAndMeta(node.ID, "linux", "amd64", "test"); err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("/api/nodes/%d", node.ID)
			var pending model.Node
			f.request("DELETE", path, "", 202, &pending)
			if pending.PendingAction != "delete" || pending.Enabled {
				t.Fatalf("unexpected pending node %+v", pending)
			}
			f.request("POST", path+"/reset-token", "", http.StatusConflict, nil)
			socket, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": []string{"Bearer " + node.Token}})
			if err != nil {
				t.Fatal(err)
			}
			defer socket.Close()
			msg, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{SupportsStop: modern, Kernels: map[string]p.KernelRuntimeInfo{"xray": {Installed: true, Running: true}}})
			if err = socket.WriteJSON(msg); err != nil {
				t.Fatal(err)
			}
			socket.SetReadDeadline(time.Now().Add(3 * time.Second))
			var cmd p.Envelope
			if err = socket.ReadJSON(&cmd); err != nil {
				t.Fatal(err)
			}
			ack := p.CommandAckPayload{OK: true}
			if modern {
				if cmd.Type != p.StopNode {
					t.Fatal(cmd.Type)
				}
				msg, _ = p.NewEnvelope(p.CommandAck, cmd.RequestID, ack)
			} else {
				var cfg p.PushKernelConfigPayload
				if cmd.Type != p.PushKernelConfig || json.Unmarshal(cmd.Payload, &cfg) != nil || cfg.ConfigHash == "" {
					t.Fatal(cmd)
				}
				var v struct{ Inbounds []json.RawMessage }
				if err = json.Unmarshal(cfg.Config, &v); err != nil || len(v.Inbounds) != 0 {
					t.Fatal("old data plane still reachable", err)
				}
				msg, _ = p.NewEnvelope(p.ConfigAck, cmd.RequestID, p.ConfigAckPayload{CommandAckPayload: ack, ConfigHash: cfg.ConfigHash})
			}
			f.request("GET", path, "", 200, nil)
			if err = socket.WriteJSON(msg); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(time.Second)
			for {
				_, err = f.store.GetNode(node.ID)
				if errors.Is(err, sql.ErrNoRows) {
					break
				}
				if err != nil || time.Now().After(deadline) {
					t.Fatal("node deletion not confirmed", err)
				}
				time.Sleep(time.Millisecond * 5)
			}
		})
	}
}

func TestTagEditsPushLocalKernel(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "edge", Host: "edge.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	in, err := f.store.CreateInbound(model.Inbound{NodeID: n.ID, KernelType: "xray", Protocol: "vless", Port: 8443, ConfigJSON: "{}", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	u, err := f.store.CreateUser(model.User{Username: "tag-user", Enabled: true, Policy: model.AccessPolicy{Mode: "filtered", Tags: []string{"granted"}}})
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": []string{"Bearer " + n.Token}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, grant := range []bool{true, false} {
		body := `{"tags":[]}`
		if grant {
			body = `{"tags":["granted"]}`
		}
		f.request("PUT", fmt.Sprintf("/api/nodes/%d", n.ID), body, 200, nil)
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var push p.Envelope
		if err := conn.ReadJSON(&push); err != nil {
			t.Fatal(err)
		}
		var cfg p.PushKernelConfigPayload
		if push.Type != p.PushKernelConfig || json.Unmarshal(push.Payload, &cfg) != nil || !strings.Contains(string(cfg.Config), fmt.Sprintf("in-%d", in.ID)) || strings.Contains(string(cfg.Config), u.UUID) != grant {
			t.Fatal("unexpected config after tag edit", grant)
		}
		ack, _ := p.NewEnvelope(p.ConfigAck, push.RequestID, p.ConfigAckPayload{CommandAckPayload: p.CommandAckPayload{OK: true}, ConfigHash: cfg.ConfigHash})
		if err := conn.WriteJSON(ack); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStopAcknowledgementMarksKernelsStopped(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "active", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": []string{"Bearer " + n.Token}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{SupportsStop: true, Kernels: map[string]p.KernelRuntimeInfo{"xray": {Installed: true, Running: true}}})
	if err := conn.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/nodes/%d", n.ID)
	f.request("PUT", path, `{"enabled":false}`, 200, nil)
	var stop p.Envelope
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := conn.ReadJSON(&stop); err != nil || stop.Type != p.StopNode {
		t.Fatal(err, stop.Type)
	}
	ack, _ := p.NewEnvelope(p.CommandAck, stop.RequestID, p.CommandAckPayload{OK: true})
	if err := conn.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		n, err = f.store.GetNode(n.ID)
		if err != nil {
			t.Fatal(err)
		}
		if n.StopConfirmed {
			if n.Enabled || n.PendingAction != "" || len(n.Kernels) != 1 || n.Kernels[0].Running || !n.Kernels[0].Installed {
				t.Fatal(n)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing shutdown confirmation")
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.request("DELETE", path, "", 200, nil)
}

func TestForceDeleteOfflinePendingNodeAndLaterReconnectStop(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"retired-vps","host":"old.example.com"}`, 201, &node)
	if err := f.store.UpdateLastSeenAndMeta(node.ID, "linux", "amd64", "1.3.5"); err != nil {
		t.Fatal(err)
	}
	var user model.User
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"bob","policy":{"mode":"filtered","node_ids":[%d]}}`, node.ID), 201, &user)

	path := fmt.Sprintf("/api/nodes/%d", node.ID)
	// Default delete places offline node into pending_action="delete".
	var pending model.Node
	f.request("DELETE", path, "", http.StatusAccepted, &pending)
	if pending.PendingAction != "delete" {
		t.Fatalf("expected pending_action=delete, got %+v", pending)
	}

	// Force delete removes node immediately, prunes user policy, and keeps token in pending_stop_tokens.
	f.request("DELETE", path+"?force=1", "", http.StatusOK, nil)
	if _, err := f.store.GetNode(node.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected node deleted, got err=%v", err)
	}
	uAfter, err := f.store.GetUser(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(uAfter.Policy.NodeIDs) != 0 {
		t.Fatalf("expected deleted node pruned from user policy, got %+v", uAfter.Policy.NodeIDs)
	}
	if queued, err := f.store.IsPendingStopToken(node.Token); err != nil || !queued {
		t.Fatalf("expected retired stop token queued: queued=%v err=%v", queued, err)
	}

	// If the old server unexpectedly boots back up and reconnects, Hub stops it and clears pending_stop_tokens.
	wsURL := "ws" + strings.TrimPrefix(f.url, "http") + "/ws/agent"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": []string{"Bearer " + node.Token}})
	if err != nil {
		t.Fatalf("retired agent reconnect failed: %v", err)
	}
	defer conn.Close()
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{SupportsStop: true})
	if err := conn.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	var stop p.Envelope
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := conn.ReadJSON(&stop); err != nil || stop.Type != p.StopNode {
		t.Fatalf("expected StopNode for retired token, got err=%v type=%s", err, stop.Type)
	}
	ack, _ := p.NewEnvelope(p.CommandAck, stop.RequestID, p.CommandAckPayload{OK: true})
	if err := conn.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		queued, err := f.store.IsPendingStopToken(node.Token)
		if err != nil {
			t.Fatal(err)
		}
		if !queued {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pending stop token was not cleared after retired stop ack")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestForceDeleteOnlineNodeRetiresAndStopsAgent(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"online-vps","host":"live.example.com"}`, 201, &node)

	wsURL := "ws" + strings.TrimPrefix(f.url, "http") + "/ws/agent"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": []string{"Bearer " + node.Token}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{SupportsStop: true})
	if err := conn.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var cur model.Node
		f.request("GET", fmt.Sprintf("/api/nodes/%d", node.ID), "", 200, &cur)
		if cur.Online {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Force delete removes DB row immediately while asynchronously sending StopNode to the retired peer.
	f.request("DELETE", fmt.Sprintf("/api/nodes/%d?force=1", node.ID), "", http.StatusOK, nil)
	if _, err := f.store.GetNode(node.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected immediate deletion, got err=%v", err)
	}
	var stop p.Envelope
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := conn.ReadJSON(&stop); err != nil || stop.Type != p.StopNode {
		t.Fatalf("expected background StopNode, got err=%v type=%s", err, stop.Type)
	}
	ack, _ := p.NewEnvelope(p.CommandAck, stop.RequestID, p.CommandAckPayload{OK: true})
	if err := conn.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		queued, err := f.store.IsPendingStopToken(node.Token)
		if err != nil {
			t.Fatal(err)
		}
		if !queued {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pending stop token not cleared after online retired stop ack")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
