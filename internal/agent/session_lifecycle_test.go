package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/config"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func sessionHub(t *testing.T, client *Client, box *trafficOutbox) (*websocket.Conn, <-chan [2]bool) {
	t.Helper()
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		upgrader := websocket.Upgrader{}
		if socket, err := upgrader.Upgrade(writer, request, nil); err == nil {
			accepted <- socket
		}
	}))
	t.Cleanup(server.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan [2]bool, 1)
	go func() {
		confirmed, healthy := client.sessionWithIdentity(t.Context(), conn, time.Now(), "startup", "", false, box)
		result <- [2]bool{confirmed, healthy}
		close(result)
	}()
	hub := <-accepted
	t.Cleanup(func() { hub.Close(); <-result })
	hub.SetReadDeadline(time.Now().Add(8 * time.Second))
	var hello p.Envelope
	if err := hub.ReadJSON(&hello); err != nil || hello.Type != p.Hello {
		t.Fatal(hello, err)
	}
	return hub, result
}

func TestSessionHealthIsIndependentOfEnrollment(t *testing.T) {
	for _, valid := range []bool{false, true} {
		client := &Client{Config: config.AgentConfig{HeartbeatInterval: time.Hour}}
		hub, result := sessionHub(t, client, nil)
		confirm, _ := p.NewEnvelope(p.IdentityConfirm, "", p.IdentityConfirmPayload{Stage: "hello_confirmed", StartupID: "stale", NodeID: 3})
		if err := hub.WriteJSON(confirm); err != nil {
			t.Fatal(err)
		}
		if valid {
			if err := hub.WriteJSON(p.Envelope{Type: p.Ping, RequestID: "ok"}); err != nil {
				t.Fatal(err)
			}
			var pong p.Envelope
			if err := hub.ReadJSON(&pong); err != nil || pong.Type != p.Pong {
				t.Fatal(pong, err)
			}
		}
		hub.Close()
		state := <-result
		if !state[0] || state[1] != valid {
			t.Fatal("identity/health conflated", state)
		}
		want := 16 * time.Second
		if valid {
			want = time.Second
		}
		if sessionBackoff(16*time.Second, state[1], time.Second) != want || sessionBackoff(16*time.Second, state[1], time.Minute) != time.Second {
			t.Fatal("wrong retry delay")
		}
	}
}

func TestLegacyReadinessRequiresNormalControl(t *testing.T) {
	for _, first := range []string{p.IdentityConfirm, p.StopNode} {
		var ready sessionReadiness
		if ready.legacy(first) || ready.legacy(p.Ping) || ready.legacy(p.PushKernelConfig) {
			t.Fatal("early connected after", first)
		}
	}
	var ready sessionReadiness
	if ready.legacy("unknown") || !ready.legacy(p.Ping) {
		t.Fatal("legacy compatibility")
	}
}

func TestStopPreemptsInstallAndDiscardsQueuedConfig(t *testing.T) {
	started, cleaned := make(chan struct{}), make(chan struct{})
	client := &Client{Config: config.AgentConfig{HeartbeatInterval: time.Hour}}
	client.Handler = func(ctx context.Context, message p.Envelope) (p.Envelope, error) {
		switch message.Type {
		case p.InstallKernel:
			close(started)
			<-ctx.Done()
			time.Sleep(25 * time.Millisecond)
			close(cleaned)
			return p.Envelope{}, ctx.Err()
		case p.StopNode:
			select {
			case <-cleaned:
			default:
				return p.Envelope{}, errors.New("rollback not complete")
			}
		default:
			t.Error("stale command executed", message.Type)
		}
		return p.NewEnvelope(p.CommandAck, message.RequestID, p.CommandAckPayload{OK: true})
	}
	hub, _ := sessionHub(t, client, nil)
	for _, kind := range []string{p.InstallKernel, p.PushKernelConfig, p.StopNode} {
		if err := hub.WriteJSON(p.Envelope{Type: kind, RequestID: kind}); err != nil {
			t.Fatal(err)
		}
		if kind == p.InstallKernel {
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("install did not start")
			}
		}
	}
	hub.SetReadDeadline(time.Now().Add(3 * time.Second))
	for {
		var message p.Envelope
		if err := hub.ReadJSON(&message); err != nil {
			t.Fatal(err)
		}
		if message.RequestID == p.StopNode {
			var ack p.CommandAckPayload
			if json.Unmarshal(message.Payload, &ack) != nil || !ack.OK {
				t.Fatal(string(message.Payload))
			}
			break
		}
	}
}

func TestStopPersistsAndDrainsBeforeAck(t *testing.T) {
	t.Setenv("ORBISHUB_CHILD", "1")
	for _, receipt := range []bool{true, false} {
		box := testOutbox(t)
		supervisor := NewMultiKernelSupervisor(t.TempDir(), map[string]KernelDriver{"fake": fakeDriver{}})
		t.Cleanup(supervisor.Close)
		supervisor.clearPortHops = nil
		supervisor.Observe = 40 * time.Millisecond
		kernel := supervisor.kernels["fake"]
		kernel.bin, _ = os.Executable()
		if err := supervisor.ApplyConfig(t.Context(), p.PushKernelConfigPayload{KernelType: "fake", Config: json.RawMessage(`"good"`)}); err != nil {
			t.Fatal(err)
		}
		poll := make(chan chan struct{})
		kernel.collector.mu.Lock()
		kernel.collector.finalPoll = poll
		kernel.collector.mu.Unlock()
		go func() {
			select {
			case done := <-poll:
				kernel.collector.mu.Lock()
				kernel.collector.addAt(123, key{tag: "in-7", userID: 9}, 98, 77)
				kernel.collector.mu.Unlock()
				close(done)
			case <-t.Context().Done():
			}
		}()
		client := &Client{Config: config.AgentConfig{HeartbeatInterval: time.Hour, TrafficInterval: time.Hour}, Supervisor: supervisor, Handler: supervisor.Handle}
		hub, _ := sessionHub(t, client, box)
		if err := hub.WriteJSON(p.Envelope{Type: p.StopNode, RequestID: "stop"}); err != nil {
			t.Fatal(err)
		}
		var batch, reply p.Envelope
		if err := hub.ReadJSON(&batch); err != nil || batch.Type != p.TrafficBatch {
			t.Fatal("expected final batch", err, batch)
		}
		pending, err := box.next()
		if err != nil || pending == nil || pending.RequestID != batch.RequestID || !strings.Contains(string(batch.Payload), `"upload":98`) {
			t.Fatal("not durable", err, pending)
		}
		if receipt {
			if err := hub.WriteJSON(p.Envelope{Type: p.TrafficCommitted, RequestID: batch.RequestID}); err != nil {
				t.Fatal(err)
			}
		}
		if err := hub.ReadJSON(&reply); err != nil || reply.Type != p.CommandAck || reply.RequestID != "stop" || !strings.Contains(string(reply.Payload), `"ok":true`) {
			t.Fatal(reply, err)
		}
		if next, err := box.next(); err != nil || (next == nil) != receipt {
			t.Fatal("incorrect commit handling", err, next)
		}
		hub.Close()
	}
}

func TestAccessAckDrainsWithoutWaitingForTick(t *testing.T) {
	supervisor := &MultiKernelSupervisor{kernels: map[string]*managed{"xray": {}, "singbox": {}}}
	for kind, kernel := range supervisor.kernels {
		for index := range maxAccessBatchItems {
			kernel.access.recordLocked(accessAggKey{kernelType: kind, targetHost: "example.com", targetPort: index + 1}, 1)
		}
	}
	client := &Client{Config: config.AgentConfig{HeartbeatInterval: time.Hour, TrafficInterval: time.Second}, Supervisor: supervisor, accessReceipts: true}
	hub, _ := sessionHub(t, client, nil)
	var first, second p.Envelope
	if err := hub.ReadJSON(&first); err != nil || first.Type != p.AccessLogBatch {
		t.Fatal(first.Type, err)
	}
	receipt, _ := p.NewEnvelope(p.AccessLogCommitted, first.RequestID, p.CommandAckPayload{OK: true})
	if err := hub.WriteJSON(receipt); err != nil {
		t.Fatal(err)
	}
	hub.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
	if err := hub.ReadJSON(&second); err != nil || second.Type != p.AccessLogBatch || second.RequestID == first.RequestID {
		t.Fatal(second.Type, err)
	}
}

func TestRecoverOnlyPublishedGeneration(t *testing.T) {
	t.Setenv("ORBISHUB_CHILD", "1")
	root := t.TempDir()
	drivers := map[string]KernelDriver{"fake": fakeDriver{}}
	supervisor := NewMultiKernelSupervisor(root, drivers)
	t.Cleanup(supervisor.Close)
	supervisor.Observe = 50 * time.Millisecond
	kernel := supervisor.kernels["fake"]
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(kernel.bin), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(exe, kernel.bin); err != nil {
		t.Fatal(err)
	}
	kernel.state.Version = "fake"
	configFor := func(value string) p.PushKernelConfigPayload {
		raw, _ := json.Marshal(value)
		return p.PushKernelConfigPayload{KernelType: "fake", Config: raw, ConfigHash: value, Certificates: []p.CertificateFiles{{ID: 1, CertPEM: value, KeyPEM: value}}}
	}
	if err := supervisor.ApplyConfig(t.Context(), configFor("old")); err != nil {
		t.Fatal(err)
	}
	supervisor.Close()
	if _, err := kernel.stageGeneration(t.Context(), configFor("next"), "fake"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"old", "next"} {
		current := NewMultiKernelSupervisor(root, drivers)
		t.Cleanup(current.Close)
		kernel = current.kernels["fake"]
		cfg, _ := os.ReadFile(kernel.config())
		cert, _ := os.ReadFile(filepath.Join(kernel.dir, "certs", "1.crt"))
		keyPEM, _ := os.ReadFile(filepath.Join(kernel.dir, "certs", "1.key"))
		state := current.Status()["fake"]
		if !state.Running || state.ConfigHash != want || string(cfg) != `"`+want+`"` || string(cert) != want || string(keyPEM) != want {
			t.Fatal("torn generation", state, string(cfg), string(cert))
		}
		if want == "old" {
			current.Observe = 40 * time.Millisecond
			if err := current.ApplyConfig(t.Context(), configFor("next")); err != nil {
				t.Fatal(err)
			}
		} else {
			current.clearPortHops = nil
			if _, err := current.Handle(t.Context(), p.Envelope{Type: p.StopNode}); err != nil {
				t.Fatal(err)
			}
		}
		current.Close()
	}
	stopped := NewMultiKernelSupervisor(root, drivers)
	defer stopped.Close()
	if stopped.Status()["fake"].Running {
		t.Fatal("disabled generation recovered")
	}
}
