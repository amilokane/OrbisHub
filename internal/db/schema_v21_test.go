package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

func TestSchemaV21FreshMigrationAndBackupRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(filepath.Join(dir, "fresh.db"))
	if err != nil {
		t.Fatalf("open fresh db: %v", err)
	}
	defer store.Close()

	// Verify Schema 21 recorded.
	var ver int
	if err := store.DB.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&ver); err != nil {
		t.Fatalf("query schema_migrations: %v", err)
	}
	if ver != SchemaVersion {
		t.Fatalf("expected schema version %d, got %d", SchemaVersion, ver)
	}

	// Create node with MonitorOnly + initialization + published & pending inbounds + host template v2.
	node, deduped, err := store.CreateNodeIdempotent(1, "idem-v21-1", "hash-1", model.Node{
		Name:              "HK-Edge",
		TrafficOutbox:     &model.TrafficOutboxStats{QueuedBatches: 5},
		Host:              "hk.example.com",
		Enabled:           true,
		TrafficMultiplier: 1,
		ResetDay:          1,
	}, &model.NodeInitializationSpec{
		Mode:      "kernels",
		Kernels:   []string{"singbox"},
		AutoStart: true,
	})
	if err != nil || deduped {
		t.Fatalf("CreateNodeIdempotent: deduped=%v err=%v", deduped, err)
	}

	// Same key + same hash => deduped true, same ID.
	dup, deduped, err := store.CreateNodeIdempotent(1, "idem-v21-1", "hash-1", model.Node{Name: "HK-Edge"}, nil)
	if err != nil || !deduped || dup.ID != node.ID {
		t.Fatalf("expected idempotent hit id=%d, got id=%d deduped=%v err=%v", node.ID, dup.ID, deduped, err)
	}
	if dup.TrafficOutbox != nil {
		t.Fatal("heartbeat-only counters persisted in node configuration")
	}

	// Same key + different hash => conflict.
	if _, _, err := store.CreateNodeIdempotent(1, "idem-v21-1", "hash-DIFFERENT", model.Node{Name: "Other"}, nil); err != ErrNodeIdempotencyConflict {
		t.Fatalf("expected ErrNodeIdempotencyConflict, got %v", err)
	}

	in1, err := store.CreateInbound(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "PubLine", Protocol: "vmess", Listen: "0.0.0.0", Port: 10001, Enabled: true, ConfigJSON: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	in2, err := store.CreateInbound(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "PendingLine", Protocol: "vmess", Listen: "0.0.0.0", Port: 10002, Enabled: true, ConfigJSON: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertInboundPublishState(model.InboundPublishState{
		InboundID: in1.ID, NodeID: node.ID, KernelType: "singbox", PublishStatus: model.PublishStatusPublished, ConfirmedHash: "abc123",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertInboundPublishState(model.InboundPublishState{
		InboundID: in2.ID, NodeID: node.ID, KernelType: "singbox", PublishStatus: model.PublishStatusPending, ExpectedHash: "def456",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateHostTemplate(model.HostTemplate{
		Name: "Edge-TPL-v2", SchemaVersion: 2, Revision: "rev1234567890abc", ProfileJSON: `{"node_role":"direct"}`, InboundsJSON: "[]",
	}); err != nil {
		t.Fatal(err)
	}
	enroll, err := store.IssueAgentEnrollment(node.ID, "systemd", 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordInstallEvent(model.InstallEvent{
		EnrollmentID: enroll.ID, NodeID: node.ID, Seq: 1, Stage: "preflight", Result: "done",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.ConfirmKernelRuntimeSnapshot(model.RuntimeAuthSnapshot{
		NodeID: node.ID, KernelType: "singbox", ConfirmedHash: "abc123", SessionID: "s1",
		InboundIDs: []int64{in1.ID}, Grants: map[int64]map[int64]string{in1.ID: {0: "fp1"}},
	}); err != nil {
		t.Fatal(err)
	}

	// Export Schema 21 JSON backup.
	backup, err := store.ExportBackup(context.Background())
	if err != nil {
		t.Fatalf("ExportBackup: %v", err)
	}
	if backup.SchemaVersion != SchemaVersion {
		t.Fatalf("expected backup schema_version=%d, got %d", SchemaVersion, backup.SchemaVersion)
	}
	if len(backup.Data.InboundPublishStates) != 2 {
		t.Fatalf("expected 2 inbound_publish_states in backup, got %d", len(backup.Data.InboundPublishStates))
	}

	// Restore into a second DB and verify:
	// - all inbounds require a fresh runtime confirmation after restore
	// - the runtime snapshot and pending workflow state are cleared
	// - transient tables (enrollments, install events, runtime_auth_snapshots, initializations, idempotency keys) cleared
	// - host_templates schema_version/revision/profile_json preserved
	store2, err := Open(filepath.Join(dir, "restored.db"))
	if err != nil {
		t.Fatalf("open restored db: %v", err)
	}
	defer store2.Close()

	raw, err := json.Marshal(backup)
	if err != nil {
		t.Fatal(err)
	}
	var parsed Backup
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		t.Fatal(err)
	}
	if err := store2.RestoreBackup(context.Background(), &parsed); err != nil {
		t.Fatalf("RestoreBackup: %v", err)
	}

	st1, err := store2.GetInboundPublishState(in1.ID)
	if err != nil || st1 == nil || st1.PublishStatus != model.PublishStatusUnverified {
		t.Fatalf("expected in1 unverified after restore, got %+v err=%v", st1, err)
	}
	st2, err := store2.GetInboundPublishState(in2.ID)
	if err != nil || st2 == nil || st2.PublishStatus != model.PublishStatusUnverified {
		t.Fatalf("expected pending in2 to transition to unverified on restore, got %+v err=%v", st2, err)
	}
	if snap, err := store2.GetRuntimeAuthSnapshot(node.ID, "singbox"); err != nil || snap != nil {
		t.Fatalf("expected runtime_auth_snapshots cleared on restore, got %+v err=%v", snap, err)
	}
	if initAfter, err := store2.GetNodeInitialization(node.ID); err != nil || initAfter != nil {
		t.Fatalf("expected transient node_initializations cleared on restore, got %+v err=%v", initAfter, err)
	}
	if activeEID, err := store2.GetNodeActiveEnrollmentID(node.ID); err != nil || activeEID != 0 {
		t.Fatalf("expected active_enrollment_id reset to 0 on restore, got %d err=%v", activeEID, err)
	}
	tpls, err := store2.ListHostTemplates()
	if err != nil || len(tpls) != 1 || tpls[0].SchemaVersion != 2 || tpls[0].Revision != "rev1234567890abc" {
		t.Fatalf("host_templates not preserved cleanly on restore: %+v err=%v", tpls, err)
	}

	// Simulate restoring a legacy Schema 20 JSON backup (without inbound_publish_states or v21 host_template columns).
	legacy := parsed
	legacy.SchemaVersion = 20
	legacy.Data.InboundPublishStates = nil
	if len(legacy.Data.HostTemplates) == 1 {
		delete(legacy.Data.HostTemplates[0], "schema_version")
		delete(legacy.Data.HostTemplates[0], "revision")
		delete(legacy.Data.HostTemplates[0], "profile_json")
	}
	if err := store2.RestoreBackup(context.Background(), &legacy); err != nil {
		t.Fatalf("RestoreBackup legacy v20 failed: %v", err)
	}
	if tplAfter, err := store2.ListHostTemplates(); err != nil || len(tplAfter) != 1 || tplAfter[0].Name != "Edge-TPL-v2" {
		t.Fatalf("legacy v20 restore lost host template: %+v err=%v", tplAfter, err)
	}
}

func TestInboundAndPendingPublishStateCommitTogether(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "publish-state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	node, err := store.CreateNode(model.Node{Name: "PublishGate", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := store.DB.Exec(`CREATE TRIGGER reject_publish_state BEFORE INSERT ON inbound_publish_states BEGIN SELECT RAISE(ABORT, "forced"); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "AtomicCreate", Protocol: "vmess", Port: 12001, Enabled: true, ConfigJSON: "{}",
	}); err == nil {
		t.Fatal("expected publication-state failure")
	}
	rows, err := store.ListInboundsByNode(node.ID)
	if err != nil || len(rows) != 0 {
		t.Fatalf("inbound insert survived failed publication-state write: rows=%+v err=%v", rows, err)
	}
	if _, err := store.DB.Exec(`DROP TRIGGER reject_publish_state`); err != nil {
		t.Fatal(err)
	}
	inbound, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "AtomicCreate", Protocol: "vmess", Port: 12001, Enabled: true, ConfigJSON: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.GetInboundPublishState(inbound.ID)
	if err != nil || state == nil || state.PublishStatus != model.PublishStatusPending {
		t.Fatalf("expected pending state with new inbound, got %+v err=%v", state, err)
	}

	if _, err := store.DB.Exec(`CREATE TRIGGER reject_publish_state_update BEFORE UPDATE ON inbound_publish_states BEGIN SELECT RAISE(ABORT, "forced"); END`); err != nil {
		t.Fatal(err)
	}
	inbound.Name = "AtomicEdit"
	if err := store.UpdateInboundWithPendingPublishState(inbound, "new-cert-fingerprint"); err == nil {
		t.Fatal("expected publication-state update failure")
	}
	stored, err := store.GetInbound(inbound.ID)
	if err != nil || stored.Name != "AtomicCreate" {
		t.Fatalf("inbound edit survived failed publication-state update: got %+v err=%v", stored, err)
	}
}

func TestSchema20To25UpgradeMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "upgrade20.db")

	// Start with a fresh DB, then drop schema 21 version marker & v21 tables/columns simulation
	// by verifying re-opening at version 20 cleanly upgrades to 21 idempotently.
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.CreateNode(model.Node{Name: "LegacyNode", Host: "legacy.example.com", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	legacyInbound, err := store.CreateInbound(model.Inbound{NodeID: n.ID, KernelType: "singbox", Name: "Legacy", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`DELETE FROM schema_migrations WHERE version >= 21`); err != nil {
		t.Fatal(err)
	}
	// Drop v21 tables so migrateSchemaV21 recreates them cleanly while existing v20 data stays intact.
	for _, tbl := range []string{"node_idempotency_keys", "inbound_idempotency_keys", "inbound_publish_states", "runtime_auth_snapshots", "inbound_deployments", "inbound_deployment_items", "node_initializations", "agent_install_events"} {
		if _, err := store.DB.Exec(`DROP TABLE IF EXISTS ` + tbl); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()

	// Re-open: must migrate from schema 20, preserving LegacyNode and gating legacy inbounds.
	upgraded, err := Open(path)
	if err != nil {
		t.Fatalf("re-open upgrade 20->21 failed: %v", err)
	}
	defer upgraded.Close()

	var ver int
	if err := upgraded.DB.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&ver); err != nil || ver != SchemaVersion {
		t.Fatalf("expected schema version %d after upgrade, got %d (%v)", SchemaVersion, ver, err)
	}
	got, err := upgraded.GetNode(n.ID)
	if err != nil || got.Name != "LegacyNode" || got.Host != "legacy.example.com" {
		t.Fatalf("existing node corrupted across migration: %+v (%v)", got, err)
	}
	legacyState, err := upgraded.GetInboundPublishState(legacyInbound.ID)
	if err != nil || legacyState == nil || legacyState.PublishStatus != model.PublishStatusUnverified {
		t.Fatalf("legacy inbound was not gated for runtime confirmation: %+v (%v)", legacyState, err)
	}

	// Verify deleting original host returns ErrNodeIdempotencyDeleted on idempotency replay.
	n2, _, err := upgraded.CreateNodeIdempotent(1, "del-key", "del-hash", model.Node{Name: "Temp", Enabled: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := upgraded.DeleteNodeWithPendingStop(n2.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, _, err = upgraded.CreateNodeIdempotent(1, "del-key", "del-hash", model.Node{Name: "Temp", Enabled: true}, nil)
	if err != ErrNodeIdempotencyDeleted {
		t.Fatalf("expected ErrNodeIdempotencyDeleted, got %v", err)
	}
	var unused sql.NullInt64
	_ = unused
}

func TestIsolatePlanInboundsScopedToRevisionAndPlan(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "iso-scope.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	node, err := store.CreateNode(model.Node{Name: "edge", Host: "e.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	inA, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "A", Protocol: "vless", Port: 10001, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	inB, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "B", Protocol: "vless", Port: 10002, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	inEdited, err := store.CreateInboundWithPendingPublishState(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "C", Protocol: "vless", Port: 10003, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Simulate concurrent edit on inEdited bumping desired_revision to 2.
	inEdited.Port = 10004
	if err := store.UpdateInboundWithPendingPublishState(inEdited, ""); err != nil {
		t.Fatal(err)
	}

	// Isolate only plan targets {inA: rev 1, inEdited: stale rev 1}; inB is not in plan.
	isolated, err := store.IsolatePlanInbounds(node.ID, "singbox", map[int64]int64{
		inA.ID:      1,
		inEdited.ID: 1,
	}, "hash-a", "bad config A")
	if err != nil {
		t.Fatal(err)
	}
	if len(isolated) != 1 || isolated[0] != inA.ID {
		t.Fatalf("expected only inA (%d) isolated, got %v", inA.ID, isolated)
	}
	stA, _ := store.GetInboundPublishState(inA.ID)
	stB, _ := store.GetInboundPublishState(inB.ID)
	stC, _ := store.GetInboundPublishState(inEdited.ID)
	if !stA.Isolated || stA.PublishStatus != model.PublishStatusFailed {
		t.Fatalf("expected inA isolated failed, got %+v", stA)
	}
	if stB.Isolated || stB.PublishStatus != model.PublishStatusPending {
		t.Fatalf("expected unrelated inB untouched pending, got %+v", stB)
	}
	if stC.Isolated || stC.PublishStatus != model.PublishStatusPending || stC.DesiredRevision != 2 {
		t.Fatalf("expected newer-revision inEdited untouched pending, got %+v", stC)
	}
}
