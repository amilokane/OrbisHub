package hub_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/agent"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/version"
)

func TestConfigMessageLimitAcrossAgentUpgrade(t *testing.T) {
	f := setup(t)
	node, err := f.store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	large := map[string]string{"config": strings.Repeat("a", p.LegacyConfigMessageBytes)}
	legacy, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent",
		http.Header{"Authorization": []string{"Bearer " + node.Token}})
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	waitHello := func(version string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			n, err := f.store.GetNode(node.ID)
			if err == nil && n.AgentVersion == version {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("missing hello with version %s", version)
	}
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{AgentVersion: "legacy"})
	if err := legacy.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	waitHello("legacy")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if _, err = f.s.WS.SendCommand(ctx, node.ID, p.PushKernelConfig, large); err == nil || !strings.Contains(err.Error(), "upgrade the Agent") {
		t.Fatal("legacy size limit", err)
	}
	// The same legacy connection can still deliver heartbeats and commands.
	hello, _ = p.NewEnvelope(p.Hello, "", p.HelloPayload{AgentVersion: "still-connected"})
	if err := legacy.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	waitHello("still-connected")
	legacy.Close()
	newClient := agent.Client{
		Config: config.AgentConfig{HubURL: f.url, NodeToken: node.Token, HeartbeatInterval: time.Hour},
		Handler: func(ctx context.Context, env p.Envelope) (p.Envelope, error) {
			return p.NewEnvelope(p.ConfigAck, env.RequestID, p.ConfigAckPayload{CommandAckPayload: p.CommandAckPayload{OK: true}})
		},
	}
	done := make(chan struct{})
	go func() { defer close(done); newClient.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitHello(version.Version)
	reply, err := f.s.WS.SendCommand(ctx, node.ID, p.PushKernelConfig, large)
	if err != nil || reply.Type != p.ConfigAck {
		t.Fatal("negotiated size limit", reply.Type, err)
	}
}

func TestHeartbeatRetriesFailedRevocation(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	node, err := f.store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.store.CreateInbound(model.Inbound{NodeID: node.ID, KernelType: "xray", Protocol: "vless",
		Port: 443, Listen: "0.0.0.0", Enabled: true, ConfigJSON: `{"default_uuid":"c74b1764-84dc-4ed6-9cf1-7b51fd010e01"}`})
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.store.CreateUser(model.User{Username: "metered", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	previewURL := fmt.Sprintf("/api/nodes/%d/kernels/xray/preview", node.ID)
	var preview map[string]string
	f.request("GET", previewURL, "", 200, &preview)
	if !strings.Contains(preview["config"], user.UUID) {
		t.Fatal("initial config missing the user's credential")
	}

	initialHash := preview["config_hash"]
	first := true
	var runningHash atomic.Value
	runningHash.Store(initialHash)
	pushes := make(chan p.PushKernelConfigPayload, 4)
	client := agent.Client{
		Config: config.AgentConfig{HubURL: f.url, NodeToken: node.Token, HeartbeatInterval: 100 * time.Millisecond},
		RuntimeStatus: func() map[string]p.KernelRuntimeInfo {
			return map[string]p.KernelRuntimeInfo{"xray": {ConfigHash: runningHash.Load().(string), Running: true, Installed: true}}
		},
		Handler: func(ctx context.Context, env p.Envelope) (p.Envelope, error) {
			var cfg p.PushKernelConfigPayload
			if env.Type != p.PushKernelConfig {
				return p.NewEnvelope(p.CommandAck, env.RequestID, p.CommandAckPayload{OK: true})
			}
			if err := json.Unmarshal(env.Payload, &cfg); err != nil {
				return p.Envelope{}, err
			}
			ack := p.ConfigAckPayload{ConfigHash: cfg.ConfigHash}
			if cfg.ConfigHash == initialHash {
				ack.OK = true
				return p.NewEnvelope(p.ConfigAck, env.RequestID, ack)
			}
			if first {
				first = false
				ack.Error = "temporary apply failure"
			} else {
				ack.OK = true
				runningHash.Store(cfg.ConfigHash)
			}
			select {
			case pushes <- cfg:
			case <-ctx.Done():
				return p.Envelope{}, ctx.Err()
			}
			return p.NewEnvelope(p.ConfigAck, env.RequestID, ack)
		},
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); client.Run(ctx) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		ks, err := f.store.ListKernels(node.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(ks) == 1 && ks[0].ConfigHash == preview["config_hash"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("initial runtime was never reported")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Wait for the initial config on this session before changing the policy.
	f.request("POST", fmt.Sprintf("/api/nodes/%d/kernels/xray/sync", node.ID), "", 200, nil)
	f.request("PUT", fmt.Sprintf("/api/users/%d", user.ID), `{"enabled":false}`, 200, nil)
	f.request("GET", previewURL, "", 200, &preview)
	if strings.Contains(preview["config"], user.UUID) {
		t.Fatal("disabled user's credential persisted in desired config")
	}
	for attempt := 1; attempt <= 2; attempt++ {
		select {
		case cfg := <-pushes:
			if cfg.ConfigHash != preview["config_hash"] || strings.Contains(string(cfg.Config), user.UUID) {
				t.Fatalf("attempt %d pushed stale authorization", attempt)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("missing revocation push on attempt %d", attempt)
		}
		for until := time.Now().Add(2 * time.Second); ; {
			var info model.Node
			f.request("GET", fmt.Sprintf("/api/nodes/%d", node.ID), "", 200, &info)
			status := info.SyncResults["xray"]
			rejected := status.Error == "rejected" && status.RetryAt > status.AttemptedAt
			recovered := status.Error == "" && status.RetryAt == 0
			if status.AttemptedAt > 0 && !status.Pending && (attempt == 1 && rejected || attempt == 2 && recovered) {
				break
			}
			if time.Now().After(until) {
				t.Fatalf("unexpected sync result for attempt %d: %+v", attempt, status)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if attempt == 1 {
			select {
			case <-pushes:
				t.Fatal("push retried during backoff")
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	if runningHash.Load().(string) != preview["config_hash"] {
		t.Fatal("kernel never converged to the revoked configuration")
	}
}
