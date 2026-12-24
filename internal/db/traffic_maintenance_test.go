package db

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

func TestStreamBackupChecksLedgerSizeAndLateInvalidRows(t *testing.T) {
	store := proxyStore(t)
	_, err := store.DB.Exec(`WITH RECURSIVE samples(i) AS (
		VALUES(1) UNION ALL SELECT i+1 FROM samples WHERE i<500
	) INSERT INTO traffic_ledger(node_id,user_id,collected_at_ns,raw_upload,created_at)
	SELECT 1,1,i,100,CURRENT_TIMESTAMP FROM samples`)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := store.StreamExportBackup(t.Context(), &buf, 64<<10); !errors.Is(err, ErrBackupTooLarge) || buf.Len() >= 32<<10 {
		t.Fatalf("oversized ledger wrote %d bytes before rejection: %v", buf.Len(), err)
	}
	buf.Reset()
	stats, err := store.StreamExportBackup(t.Context(), &buf, 0)
	if err != nil || stats.Counts["traffic_ledger"] != 500 {
		t.Fatal("unlimited export lost ledger rows", err)
	}
	if _, err := store.DB.Exec("UPDATE traffic_ledger SET raw_upload=-1 WHERE id=(SELECT max(id) FROM traffic_ledger)"); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	if _, err := store.StreamExportBackup(t.Context(), &buf, 1<<20); !errors.Is(err, ErrInvalidBackup) {
		t.Fatal("accepted an invalid final ledger row", err)
	}
}

func TestCompactAndPruneTrafficLedgerPreservesMonthlyResetAndPendingReview(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "ledger-maint.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	node, err := store.CreateNode(model.Node{Name: "edge", Host: "e.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateUser(model.User{Username: "alice", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	quota, err := store.UpsertUserNodeQuota(user.ID, node.ID, NodeQuotaInput{TrafficLimit: 1000}, model.UserActivityLog{})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2025, time.July, 20, 12, 0, 0, 0, time.UTC)
	insertRow := func(ts time.Time, seq int64, status string, up, down int64) {
		t.Helper()
		if _, err := store.DB.Exec(`INSERT INTO traffic_ledger(
			node_id, stream, sequence, entry_index, bucket_kind, user_id, inbound_id,
			collected_at_ns, multiplier, raw_upload, raw_download, billed_upload, billed_download,
			switch_reason, reconcile_status, created_at
		) VALUES(?, 'stream-1', ?, 0, 'node_quota', ?, 1, ?, 1, ?, ?, ?, ?, '', ?, ?)`,
			node.ID, seq, user.ID, ts.UnixNano(), up, down, up, down, status, ts); err != nil {
			t.Fatal(err)
		}
	}

	// 1) Old attributed rows (90 days ago): should be pruned when retentionDays=30 (safe floor=62).
	oldDay := now.AddDate(0, 0, -90).Truncate(24 * time.Hour)
	insertRow(oldDay.Add(1*time.Hour), 1, "attributed", 10, 20)
	insertRow(oldDay.Add(2*time.Hour), 2, "attributed", 30, 40)

	// 2) Old pending_review row (90 days ago): must NEVER be rolled up or pruned.
	insertRow(oldDay.Add(3*time.Hour), 3, "pending_review", 5, 6)

	// 3) Settled rows within current billing cycle (10 days ago, >48h old):
	//    5 separate samples on the same UTC day -> must roll up into 1 UTC-midnight row
	//    with exact summed bytes so monthly reset totals stay identical.
	midDay := time.Date(2025, time.July, 10, 0, 0, 0, 0, time.UTC)
	for i := int64(0); i < 5; i++ {
		insertRow(midDay.Add(time.Duration(i+1)*time.Hour), 10+i, "attributed", 100, 200)
	}

	// 4) Recent rows within 48h grace window: must stay untouched at per-sample granularity.
	recent := now.Add(-6 * time.Hour)
	insertRow(recent, 20, "attributed", 7, 8)
	insertRow(recent.Add(time.Second), 21, "attributed", 9, 10)

	// Also seed one old closed entitlement interval (90 days ago) and one open interval.
	if _, err := store.DB.Exec(`INSERT INTO entitlement_intervals(user_id,node_id,inbound_id,priority,effective_from,effective_to,reason,created_at)
		VALUES(?,?,1,50,?,?, 'old', ?)`,
		user.ID, node.ID, oldDay.Add(-time.Hour).UnixNano(), oldDay.UnixNano(), oldDay); err != nil {
		t.Fatal(err)
	}

	stats, err := store.CompactAndPruneTrafficLedger(now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if stats.RolledUpGroups < 1 || stats.RolledUpRows < 5 || stats.PrunedLedgerRows == 0 || stats.PrunedIntervals != 1 {
		t.Fatalf("unexpected maintenance stats: %+v", stats)
	}

	// Verify pending_review row survived.
	var pendingCnt int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM traffic_ledger WHERE reconcile_status='pending_review'`).Scan(&pendingCnt); err != nil || pendingCnt != 1 {
		t.Fatalf("pending_review row should survive pruning, got %d (%v)", pendingCnt, err)
	}
	// Verify midDay's 5 rows compacted into 1 row with exact totals.
	var midCnt int
	var midUp, midDown int64
	if err := store.DB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(billed_upload),0), COALESCE(SUM(billed_download),0) FROM traffic_ledger WHERE collected_at_ns>=? AND collected_at_ns<? AND reconcile_status='attributed'`,
		midDay.UnixNano(), midDay.Add(24*time.Hour).UnixNano()).Scan(&midCnt, &midUp, &midDown); err != nil {
		t.Fatal(err)
	}
	if midCnt != 1 || midUp != 500 || midDown != 1000 {
		t.Fatalf("midDay rollup wrong: cnt=%d up=%d down=%d", midCnt, midUp, midDown)
	}
	// Verify recent rows inside 48h stayed separate.
	var recentCnt int
	if err := store.DB.QueryRow(`SELECT COUNT(*) FROM traffic_ledger WHERE collected_at_ns>=?`, recent.UnixNano()).Scan(&recentCnt); err != nil || recentCnt != 2 {
		t.Fatalf("recent rows should not be rolled up: got %d (%v)", recentCnt, err)
	}

	// A retention window extending past the Unix epoch must not wrap the
	// nanosecond cutoff into the future and delete the current cycle.
	longRetention, err := store.CompactAndPruneTrafficLedger(now, 130000)
	if err != nil || longRetention.PrunedLedgerRows != 0 || longRetention.PrunedIntervals != 0 {
		t.Fatalf("unexpected pruning with long retention: %+v, err=%v", longRetention, err)
	}

	// The July 1 reset must include the rolled-up day and recent samples.
	tx, err := store.DB.Begin()
	if err != nil {
		t.Fatal(err)
	}
	usage, err := resetMonthlyNodeQuota(tx, quota.ID, time.Date(2025, time.July, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	_ = tx.Commit()
	if usage.up != 516 || usage.down != 1018 {
		t.Fatalf("monthly reset total mismatch after rollup: got up=%d down=%d, want 516/1018", usage.up, usage.down)
	}

	// Rolled-up ledger rows must still pass backup export & restore validation.
	var buf bytes.Buffer
	exportStats, err := store.StreamExportBackup(context.Background(), &buf, 1<<20)
	if err != nil {
		t.Fatalf("StreamExportBackup failed: %v", err)
	}
	if exportStats.TotalBytes != int64(buf.Len()) || exportStats.TableBytes["traffic_ledger"] <= 0 {
		t.Fatalf("unexpected export stats: %+v", exportStats)
	}
	dec := json.NewDecoder(bytes.NewReader(buf.Bytes()))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	var parsed Backup
	if err := dec.Decode(&parsed); err != nil {
		t.Fatalf("streamed backup decode failed: %v", err)
	}
	if err := parsed.Validate(); err != nil {
		t.Fatalf("streamed backup failed Validate(): %v", err)
	}

	// Size limit check: streaming fails fast with ErrBackupTooLarge when cap is tiny.
	var tiny bytes.Buffer
	if _, err := store.StreamExportBackup(context.Background(), &tiny, 128); !errors.Is(err, ErrBackupTooLarge) {
		t.Fatalf("expected ErrBackupTooLarge for 128-byte limit, got %v", err)
	}
}
