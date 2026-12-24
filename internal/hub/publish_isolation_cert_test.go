package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/agent"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func setupPublishTestServer(t *testing.T) (*Server, *db.Store, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := NewServer(config.HubConfig{DataDir: dir, JWTSecret: "test-secret"}, store, nil)
	ts := httptest.NewServer(srv)
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
	})
	return srv, store, ts.URL
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

// P1-3: A in flight -> edit creates B -> A's ConfigAck & Heartbeat arrive ->
// B must NOT be marked published by A's stale confirmation.
func TestStaleKernelAckDoesNotMarkNewerEditPublished(t *testing.T) {
	t.Run("heartbeat_first", func(t *testing.T) { testStaleKernelAck(t, false) })
	t.Run("ack_first", func(t *testing.T) { testStaleKernelAck(t, true) })
}

func testStaleKernelAck(t *testing.T, ackFirst bool) {
	srv, store, hubURL := setupPublishTestServer(t)

	node, err := store.CreateNode(model.Node{Name: "edge-ack", Host: "ack.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	inA, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "line-a", Protocol: "vless", Port: 10443,
		ConfigJSON: `{"default_uuid":"8e5d4b96-0162-4ce3-80dd-f7ebbbe8e523"}`, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var runningHash string
	var pushCount int
	holdFirstPush := make(chan struct{})
	firstPushEntered := make(chan struct{})
	var firstHash string

	a := agent.Client{
		Config: config.AgentConfig{
			HubURL:            hubURL,
			NodeToken:         node.Token,
			HeartbeatInterval: 80 * time.Millisecond,
		},
		RuntimeStatus: func() map[string]p.KernelRuntimeInfo {
			mu.Lock()
			h := runningHash
			mu.Unlock()
			return map[string]p.KernelRuntimeInfo{
				"singbox": {Installed: true, Running: h != "", Status: "running", ConfigHash: h},
			}
		},
		Handler: func(ctx context.Context, env p.Envelope) (p.Envelope, error) {
			if env.Type != p.PushKernelConfig {
				return p.NewEnvelope(p.CommandAck, env.RequestID, p.CommandAckPayload{OK: true})
			}
			var cfg p.PushKernelConfigPayload
			if err := json.Unmarshal(env.Payload, &cfg); err != nil {
				return p.Envelope{}, err
			}
			mu.Lock()
			pushCount++
			n := pushCount
			if n == 1 {
				firstHash = cfg.ConfigHash
			}
			if n > 1 || !ackFirst {
				runningHash = cfg.ConfigHash
			}
			mu.Unlock()
			if n == 1 {
				close(firstPushEntered)
				if !ackFirst {
					select {
					case <-holdFirstPush:
					case <-ctx.Done():
						return p.Envelope{}, ctx.Err()
					}
				}
			}
			return p.NewEnvelope(p.ConfigAck, env.RequestID, p.ConfigAckPayload{
				CommandAckPayload: p.CommandAckPayload{OK: true},
				ConfigHash:        cfg.ConfigHash,
			})
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = a.Run(ctx) }()
	defer func() { cancel(); <-done }()

	// Wait until push for version A is in flight on the agent.
	select {
	case <-firstPushEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("first push for version A never started")
	}

	// Observe one half of the confirmation before editing, keeping the other
	// half blocked until after the new revision commits.
	waitUntil(t, 3*time.Second, "first runtime signal", func() bool {
		srv.WS.mu.Lock()
		defer srv.WS.mu.Unlock()
		q := srv.WS.peers[node.ID]
		if q == nil {
			return false
		}
		if ackFirst {
			return q.pendingRuntimes["singbox"] != nil
		}
		return q.reported["singbox"].Running
	})
	inputs := &nodeRenderInputs{}
	if _, _, err := srv.renderDesiredWithPlan(node.ID, "singbox", inputs); err != nil {
		t.Fatal(err)
	}

	inB := inA
	inB.Port = 10444
	if err := store.UpdateInboundWithPendingPublishState(inB, ""); err != nil {
		t.Fatal(err)
	}
	stAfterEdit, err := store.GetInboundPublishState(inA.ID)
	if err != nil || stAfterEdit == nil || stAfterEdit.DesiredRevision != 2 || stAfterEdit.PublishStatus != model.PublishStatusPending {
		t.Fatalf("expected revision 2 pending after edit, got %+v (%v)", stAfterEdit, err)
	}

	// A multi-kernel render may reuse inputs read before the edit.
	_, cachedPlan, err := srv.renderDesiredWithPlan(node.ID, "singbox", inputs)
	if err != nil || cachedPlan.inboundRevisions[inA.ID] != 1 {
		t.Fatalf("cached config picked up a newer revision: %v, err=%v", cachedPlan.inboundRevisions, err)
	}

	mu.Lock()
	hashA := firstHash
	mu.Unlock()
	if err := store.ConfirmKernelRuntimeSnapshot(model.RuntimeAuthSnapshot{
		NodeID:           node.ID,
		KernelType:       "singbox",
		ConfirmedHash:    hashA,
		SessionID:        "stale-session",
		ConfirmedAt:      time.Now().Unix(),
		InboundIDs:       []int64{inA.ID},
		InboundRevisions: map[int64]int64{inA.ID: 1},
		Grants:           map[int64]map[int64]string{},
	}); err != nil {
		t.Fatal(err)
	}
	stAfterStaleConfirm, err := store.GetInboundPublishState(inA.ID)
	if err != nil || stAfterStaleConfirm.PublishStatus != model.PublishStatusPending {
		t.Fatalf("stale confirmation for rev 1 must NOT publish rev 2, got %+v", stAfterStaleConfirm)
	}

	if ackFirst {
		mu.Lock()
		runningHash = hashA
		mu.Unlock()
	} else {
		close(holdFirstPush)
	}

	desiredB, _, err := srv.renderDesiredWithPlan(node.ID, "singbox", &nodeRenderInputs{})
	if err != nil {
		t.Fatal(err)
	}
	if desiredB.ConfigHash == hashA {
		t.Fatalf("expected version B hash to differ from version A hash")
	}

	waitUntil(t, 5*time.Second, "inbound published with version B hash", func() bool {
		st, err := store.GetInboundPublishState(inA.ID)
		return err == nil && st != nil && st.PublishStatus == model.PublishStatusPublished && st.ConfirmedHash == desiredB.ConfigHash
	})
}

// P1-4: Bad inbound A and valid inbound B coexist in the same batch sync ->
// only A is isolated as failed; B is preserved and published.
func TestSingleBadInboundDoesNotIsolateValidPeerInbound(t *testing.T) {
	srv, store, hubURL := setupPublishTestServer(t)

	node, err := store.CreateNode(model.Node{Name: "edge-iso", Host: "iso.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	badIn, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "bad-A", Protocol: "vless", Port: 20001,
		ConfigJSON: `{"default_uuid":"8e5d4b96-0162-4ce3-80dd-f7ebbbe8e523"}`, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	goodIn, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "good-B", Protocol: "vless", Port: 20002,
		ConfigJSON: `{"default_uuid":"8e5d4b96-0162-4ce3-80dd-f7ebbbe8e523"}`, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	badTag := fmt.Sprintf(`"in-%d"`, badIn.ID)
	var mu sync.Mutex
	var runningHash string

	a := agent.Client{
		Config: config.AgentConfig{
			HubURL:            hubURL,
			NodeToken:         node.Token,
			HeartbeatInterval: 80 * time.Millisecond,
		},
		RuntimeStatus: func() map[string]p.KernelRuntimeInfo {
			mu.Lock()
			h := runningHash
			mu.Unlock()
			return map[string]p.KernelRuntimeInfo{
				"singbox": {Installed: true, Running: h != "", Status: "running", ConfigHash: h},
			}
		},
		Handler: func(ctx context.Context, env p.Envelope) (p.Envelope, error) {
			if env.Type != p.PushKernelConfig {
				return p.NewEnvelope(p.CommandAck, env.RequestID, p.CommandAckPayload{OK: true})
			}
			var cfg p.PushKernelConfigPayload
			if err := json.Unmarshal(env.Payload, &cfg); err != nil {
				return p.Envelope{}, err
			}
			if strings.Contains(string(cfg.Config), badTag) {
				return p.NewEnvelope(p.ConfigAck, env.RequestID, p.ConfigAckPayload{
					CommandAckPayload: p.CommandAckPayload{OK: false, Error: "invalid listener on port 20001"},
					ConfigHash:        cfg.ConfigHash,
				})
			}
			mu.Lock()
			runningHash = cfg.ConfigHash
			mu.Unlock()
			return p.NewEnvelope(p.ConfigAck, env.RequestID, p.ConfigAckPayload{
				CommandAckPayload: p.CommandAckPayload{OK: true},
				ConfigHash:        cfg.ConfigHash,
			})
		},
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = a.Run(ctx) }()
	defer func() { cancel(); <-done }()

	waitUntil(t, 6*time.Second, "bad A isolated and good B published", func() bool {
		stA, errA := store.GetInboundPublishState(badIn.ID)
		stB, errB := store.GetInboundPublishState(goodIn.ID)
		return errA == nil && errB == nil && stA != nil && stB != nil &&
			stA.Isolated && stA.PublishStatus == model.PublishStatusFailed &&
			!stB.Isolated && stB.PublishStatus == model.PublishStatusPublished
	})

	// Also verify srv.renderDesiredWithPlan excludes isolated A and includes published B.
	_, plan, err := srv.renderDesiredWithPlan(node.ID, "singbox", &nodeRenderInputs{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.inboundIDs) != 1 || plan.inboundIDs[0] != goodIn.ID {
		t.Fatalf("expected only good inbound %d in desired plan, got %v", goodIn.ID, plan.inboundIDs)
	}
}

// P2-12: Offline node fails cert push during renewal -> node reconnects and
// confirms runtime snapshot through regular config sync -> certificate sync_status
// automatically converges from failed/partial to applied.
func TestCertificateSyncStatusConvergesAfterNodeReconnect(t *testing.T) {
	srv, store, hubURL := setupPublishTestServer(t)

	certPEM1, keyPEM1 := generateTestCertPEM(t, "cert.example", time.Now().Add(-time.Hour), time.Now().Add(48*time.Hour))
	cert, err := store.CreateCertificate(model.Certificate{
		Name: "edge-cert", Domain: "cert.example", Provider: "self_signed",
		CertPEM: certPEM1, KeyPEM: keyPEM1, NotAfter: time.Now().Add(48 * time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	node1, err := store.CreateNode(model.Node{Name: "node-1", Host: "cert.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	node2, err := store.CreateNode(model.Node{Name: "node-2", Host: "cert.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node1.ID, KernelType: "singbox", Name: "tls-1", Protocol: "tuic", Port: 443, CertID: &cert.ID, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node2.ID, KernelType: "singbox", Name: "tls-2", Protocol: "tuic", Port: 443, CertID: &cert.ID, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Simulate renewal while both nodes are offline -> sync_status becomes "failed".
	certPEM2, keyPEM2 := generateTestCertPEM(t, "cert.example", time.Now().Add(-time.Minute), time.Now().Add(72*time.Hour))
	cert.CertPEM, cert.KeyPEM = certPEM2, keyPEM2
	if err := store.UpdateCertificate(cert); err != nil {
		t.Fatal(err)
	}
	refs, err := store.ListActiveNodesUsingCertificate(cert.ID)
	if err != nil || len(refs) != 2 {
		t.Fatalf("expected 2 active cert refs, got %+v (%v)", refs, err)
	}
	srv.pushRefs(cert.ID, refs, srv.restoreEpoch.Load())
	cAfterFail, err := store.GetCertificate(cert.ID)
	if err != nil || cAfterFail.SyncStatus != "failed" || cAfterFail.SyncError == "" {
		t.Fatalf("expected failed cert sync state while nodes offline, got %+v (%v)", cAfterFail, err)
	}

	startAgent := func(n model.Node) func() {
		var mu sync.Mutex
		var hash string
		cli := agent.Client{
			Config: config.AgentConfig{HubURL: hubURL, NodeToken: n.Token, HeartbeatInterval: 80 * time.Millisecond},
			RuntimeStatus: func() map[string]p.KernelRuntimeInfo {
				mu.Lock()
				h := hash
				mu.Unlock()
				return map[string]p.KernelRuntimeInfo{
					"singbox": {Installed: true, Running: h != "", Status: "running", ConfigHash: h},
				}
			},
			Handler: func(ctx context.Context, env p.Envelope) (p.Envelope, error) {
				if env.Type != p.PushKernelConfig {
					return p.NewEnvelope(p.CommandAck, env.RequestID, p.CommandAckPayload{OK: true})
				}
				var cfg p.PushKernelConfigPayload
				if err := json.Unmarshal(env.Payload, &cfg); err != nil {
					return p.Envelope{}, err
				}
				mu.Lock()
				hash = cfg.ConfigHash
				mu.Unlock()
				return p.NewEnvelope(p.ConfigAck, env.RequestID, p.ConfigAckPayload{
					CommandAckPayload: p.CommandAckPayload{OK: true},
					ConfigHash:        cfg.ConfigHash,
				})
			},
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); _ = cli.Run(ctx) }()
		return func() { cancel(); <-done }
	}

	// Node 1 reconnects -> cert sync_status should transition from failed -> partial,
	// dropping node 1 from sync_error while preserving node 2's error.
	stop1 := startAgent(node1)
	defer stop1()
	waitUntil(t, 5*time.Second, "cert sync status partial after node 1 reconnect", func() bool {
		c, err := store.GetCertificate(cert.ID)
		return err == nil && c.SyncStatus == "partial" && !strings.Contains(c.SyncError, fmt.Sprintf("node %d:", node1.ID))
	})

	// Node 2 reconnects -> cert sync_status should converge to applied with empty sync_error.
	stop2 := startAgent(node2)
	defer stop2()
	waitUntil(t, 5*time.Second, "cert sync status applied after node 2 reconnect", func() bool {
		c, err := store.GetCertificate(cert.ID)
		return err == nil && c.SyncStatus == "applied" && c.SyncError == ""
	})
}

// P1-1: Scheduled backup must refuse to publish or prune existing local backups
// if the newly exported backup fails restore validation.
func TestScheduledBackupValidationFailurePreservesOlderSnapshots(t *testing.T) {
	srv, store, _ := setupPublishTestServer(t)

	// Seed an existing valid backup snapshot on disk.
	bdir := srv.backupsDir()
	if err := os.MkdirAll(bdir, 0700); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(bdir, "orbishub-backup-20250101-000000.json")
	if err := os.WriteFile(existing, []byte(`{"valid":"old"}`), 0600); err != nil {
		t.Fatal(err)
	}
	// Configure local backup schedule with retention=1.
	m, err := store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	m.BackupSchedule.Enabled = true
	m.BackupSchedule.TargetLocal = true
	m.BackupSchedule.Retention = 1
	if err := store.SetManyWithProbeChanges(m, nil); err != nil {
		t.Fatal(err)
	}
	// Introduce an invalid row that will fail backup.Validate().
	if _, err := store.DB.Exec(`INSERT INTO users(username,sub_token,uuid,password,enabled,traffic_limit,traffic_used,upload_used,download_used,reset_day,expire_at,policy_json,remark,created_at,updated_at)
		VALUES('broken','tok','not-a-valid-uuid','pw',1,0,0,0,0,1,0,'{"mode":"all"}','',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}

	if _, err := srv.executeScheduledBackup(t.Context(), true, nil); err == nil {
		t.Fatal("expected scheduled backup to fail validation on invalid DB row")
	}
	if _, err := os.Stat(existing); err != nil {
		t.Fatalf("existing backup snapshot was pruned despite failed validation: %v", err)
	}
	entries, err := os.ReadDir(bdir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != filepath.Base(existing) {
		t.Fatalf("unexpected files in backup dir after failed validation: %v", entries)
	}
}
