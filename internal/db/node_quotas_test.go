package db

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

func TestResetMonthlyNodeQuotaUsesAttributedLedgerRows(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "node-quota.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	node, err := store.CreateNode(model.Node{Name: "quota-host", Host: "quota.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateUser(model.User{Username: "quota-user", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	quota, err := store.UpsertUserNodeQuota(user.ID, node.ID, NodeQuotaInput{TrafficLimit: 100}, model.UserActivityLog{})
	if err != nil {
		t.Fatal(err)
	}

	cutoff := time.Date(2025, time.June, 15, 0, 0, 0, 0, time.UTC)
	for _, item := range []struct {
		kind string
		up   int64
		down int64
	}{
		{kind: "node_quota", up: 5, down: 7},
		{kind: "fixed", up: 100, down: 200},
	} {
		if _, err := store.DB.Exec(`INSERT INTO traffic_ledger(
			node_id,stream,sequence,entry_index,bucket_kind,user_id,collected_at_ns,multiplier,
			raw_upload,raw_download,billed_upload,billed_download,reconcile_status,created_at
		) VALUES(?,"test",1,0,?,?,?,1,?,?,?,?,"attributed",?)`,
			node.ID, item.kind, user.ID, cutoff.Add(time.Hour).UnixNano(), item.up, item.down, item.up, item.down, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}

	tx, err := store.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	usage, err := resetMonthlyNodeQuota(tx, quota.ID, cutoff)
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if usage.up != 5 || usage.down != 7 {
		t.Fatalf("node quota reset included another entitlement source: %+v", usage)
	}
}

func TestRestoreSchema23BackupWithoutNodeQuotaData(t *testing.T) {
	source, err := Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if _, err := source.CreateNode(model.Node{Name: "legacy", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	backup, err := source.ExportBackup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	backup.SchemaVersion = 23
	backup.Data.UserNodeQuotas = nil
	delete(backup.Counts, "user_node_quotas")
	for _, row := range backup.Data.EntitlementIntervals {
		delete(row, "node_quota_id")
	}
	if err := backup.Validate(); err != nil {
		t.Fatalf("schema 23 backup should validate: %v", err)
	}

	destination, err := Open(filepath.Join(t.TempDir(), "destination.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if err := destination.RestoreBackup(context.Background(), backup); err != nil {
		t.Fatalf("schema 23 backup restore failed: %v", err)
	}
	if nodes, err := destination.ListNodes(); err != nil || len(nodes) != 1 || nodes[0].Name != "legacy" {
		t.Fatalf("legacy node was not restored: %+v (%v)", nodes, err)
	}
}
