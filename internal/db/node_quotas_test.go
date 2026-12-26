package db

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestNodeQuotaEditsAdvanceUserRevisionWhenClockLags(t *testing.T) {
	s := proxyStore(t)
	n, err := s.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(model.User{Username: "alice", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	previous := time.Now().UTC().Add(time.Hour)
	if _, err := s.DB.Exec(`UPDATE users SET updated_at=? WHERE id=?`, previous, u.ID); err != nil {
		t.Fatal(err)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		current, err := s.GetUser(u.ID)
		if err != nil || !current.UpdatedAt.After(previous) {
			t.Fatalf("updated_at %v did not advance past %v: %v", current.UpdatedAt, previous, err)
		}
		previous = current.UpdatedAt
	}
	_, err = s.UpsertUserNodeQuota(u.ID, n.ID, NodeQuotaInput{TrafficLimit: 100}, model.UserActivityLog{})
	check(err)
	_, err = s.RenewUserNodeQuotas(u.ID, []int64{n.ID}, "plus30", nil, time.Now().Unix(), model.UserActivityLog{})
	check(err)
	check(s.DeleteUserNodeQuota(u.ID, n.ID, model.UserActivityLog{}))
	remark := "updated"
	check(s.WriteUserPatch(u.ID, UserPatch{Remark: &remark}))
}

func TestBatchSwitchesBetweenNodeAndGroupQuotas(t *testing.T) {
	for _, priority := range []int{10, 100} {
		t.Run(fmt.Sprintf("group_priority_%d", priority), func(t *testing.T) {
			s := proxyStore(t)
			node, err := s.CreateNode(model.Node{Name: "edge", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			in, err := s.CreateInbound(model.Inbound{NodeID: node.ID, KernelType: "singbox", Protocol: "vless", Port: 443, ConfigJSON: "{}", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			user, err := s.CreateUser(model.User{Username: "shared", Enabled: true, PersonalAccessDisabled: true})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.UpsertUserNodeQuota(user.ID, node.ID, NodeQuotaInput{TrafficLimit: 100}, model.UserActivityLog{}); err != nil {
				t.Fatal(err)
			}
			group, err := s.CreatePolicyGroup(model.PolicyGroup{Name: "pool", TrafficLimit: 100, Policy: model.AccessPolicy{Mode: "all"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := s.AddGroupMember(AddGroupMemberInput{UserID: user.ID, GroupID: group.ID, Priority: &priority, PersonalAccessAction: "keep"}); err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			tag := fmt.Sprintf("in-%d", in.ID)
			// A queued batch from an older Agent can arrive in map iteration order.
			_, err = s.BookTraffic(node.ID, []p.TrafficReportPayload{
				{UserID: user.ID, InboundTag: tag, Download: 7, CollectedAt: now.Add(time.Second).UnixNano()},
				{UserID: user.ID, InboundTag: tag, Upload: 100, CollectedAt: now.UnixNano()},
			}, now.Add(2*time.Second))
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.GetUser(user.ID)
			if err != nil {
				t.Fatal(err)
			}
			wantNode, wantGroup := int64(100), int64(7)
			if priority == 10 {
				wantNode, wantGroup = 7, 100
			}
			if len(got.NodeQuotas) != 1 || len(got.Memberships) != 1 {
				t.Fatal("expected a node quota and a group membership")
			}
			if got.NodeQuotas[0].TrafficUsed != wantNode || got.Memberships[0].TrafficUsed != wantGroup || got.TrafficUsed != 107 {
				t.Fatalf("node=%d group=%d total=%d, want %d/%d/107", got.NodeQuotas[0].TrafficUsed, got.Memberships[0].TrafficUsed, got.TrafficUsed, wantNode, wantGroup)
			}
			var switched int
			if err := s.DB.QueryRow(`SELECT count(*) FROM traffic_ledger WHERE entry_index=0 AND switch_reason='prior_source_exhausted' AND billed_download=7`).Scan(&switched); err != nil || switched != 1 {
				t.Fatalf("fallback ledger entries=%d, err=%v", switched, err)
			}
		})
	}
}

func TestOfflineBatchesSwitchAtCollectionTime(t *testing.T) {
	for _, tc := range []struct {
		name         string
		priority     int
		lateFallback bool
	}{
		{"group_first", 10, false},
		{"node_first", 100, false},
		{"node_added_during_outage", 10, true},
		{"group_added_during_outage", 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := proxyStore(t)
			node, err := s.CreateNode(model.Node{Name: "edge", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			in, err := s.CreateInbound(model.Inbound{NodeID: node.ID, KernelType: "singbox", Protocol: "vless", Port: 443, ConfigJSON: "{}", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			user, err := s.CreateUserWithNodeQuotas(model.User{Username: "offline", Enabled: true, PersonalAccessDisabled: true}, []NodeQuotaInput{{NodeID: node.ID, TrafficLimit: 100}})
			if err != nil {
				t.Fatal(err)
			}
			group, err := s.CreatePolicyGroup(model.PolicyGroup{Name: "pool", TrafficLimit: 100, Policy: model.AccessPolicy{Mode: "all"}})
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = s.AddGroupMember(AddGroupMemberInput{UserID: user.ID, GroupID: group.ID, Priority: &tc.priority, PersonalAccessAction: "keep"}); err != nil {
				t.Fatal(err)
			}
			collected := time.Now().UTC().Truncate(24 * time.Hour).Add(36 * time.Hour)
			arrival := collected.Add(30 * time.Minute)
			if tc.lateFallback {
				// The second sample predates creation of the fallback grant.
				created := collected.Add(1500 * time.Millisecond)
				if tc.priority == 10 {
					_, err = s.DB.Exec(`UPDATE user_node_quotas SET created_at=? WHERE user_id=?`, created, user.ID)
				} else {
					_, err = s.DB.Exec(`UPDATE group_memberships SET created_at=? WHERE user_id=?`, created, user.ID)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			for i, amount := range []int64{100, 7, 8} {
				batch := p.TrafficBatchPayload{Stream: "18e1b195-eb4a-45d1-83d9-4f1ffa0631ce", Sequence: int64(i + 1), Entries: []p.TrafficReportPayload{{
					UserID: user.ID, InboundTag: fmt.Sprintf("in-%d", in.ID), Upload: amount,
					CollectedAt: collected.Add(time.Duration(i) * time.Second).UnixNano(),
				}}}
				for range 2 {
					if _, err := s.BookBatch(node.ID, batch, arrival); err != nil {
						t.Fatal(err)
					}
				}
			}
			got, err := s.GetUser(user.ID)
			if err != nil {
				t.Fatal(err)
			}
			first, fallback := got.NodeQuotas[0].TrafficUsed, got.Memberships[0].TrafficUsed
			if tc.priority == 10 {
				first, fallback = fallback, first
			}
			wantFirst := int64(100)
			if tc.lateFallback {
				wantFirst += 7
			}
			if first != wantFirst || fallback != 115-wantFirst || got.TrafficUsed != 115 {
				t.Fatalf("first=%d fallback=%d total=%d", first, fallback, got.TrafficUsed)
			}
		})
	}
}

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

func TestRestoreSchema25ZeroNodeQuotaID(t *testing.T) {
	source := proxyStore(t)
	user, err := source.CreateUser(model.User{Username: "legacy", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.DB.Exec(`INSERT INTO entitlement_intervals(user_id,effective_from,effective_to,created_at) VALUES(?,1,2,?)`, user.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	backup, err := source.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(backup.Data.EntitlementIntervals) != 1 {
		t.Fatalf("expected one historical interval, got %d", len(backup.Data.EntitlementIntervals))
	}
	row := backup.Data.EntitlementIntervals[0]
	row["node_quota_id"] = json.Number("0")
	destination := proxyStore(t)
	backup.SchemaVersion = 26
	if err := destination.RestoreBackup(t.Context(), backup); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("schema 26 accepted node_quota_id=0: %v", err)
	}
	backup.SchemaVersion = 25
	if err := destination.RestoreBackup(t.Context(), backup); err != nil {
		t.Fatalf("schema 25 restore failed: %v", err)
	}
	var quotaID sql.NullInt64
	if err := destination.DB.QueryRow(`SELECT node_quota_id FROM entitlement_intervals WHERE user_id=? AND effective_to=2`, user.ID).Scan(&quotaID); err != nil || quotaID.Valid {
		t.Fatalf("expected a restored historical interval with NULL quota ID, got %+v (%v)", quotaID, err)
	}
}

func TestBackupRoundTripWithActiveNodeQuotaIntervals(t *testing.T) {
	source, err := Open(filepath.Join(t.TempDir(), "source.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	node, err := source.CreateNode(model.Node{Name: "quota-node", Host: "q.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	in, err := source.CreateInbound(model.Inbound{
		NodeID: node.ID, Name: "vless", KernelType: "singbox", Protocol: "vless", Port: 443, ConfigJSON: "{}", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	user, err := source.CreateUserWithNodeQuotas(
		model.User{Username: "alice", Enabled: true, PersonalAccessDisabled: true},
		[]NodeQuotaInput{{NodeID: node.ID, TrafficLimit: 100 << 20}},
	)
	if err != nil {
		t.Fatal(err)
	}
	var quotaID sql.NullInt64
	if err := source.DB.QueryRow(`SELECT node_quota_id FROM entitlement_intervals WHERE user_id=? AND inbound_id=? AND effective_to=0`, user.ID, in.ID).Scan(&quotaID); err != nil || !quotaID.Valid || quotaID.Int64 <= 0 {
		t.Fatalf("expected active node_quota_id interval, got %+v (%v)", quotaID, err)
	}

	exported, err := source.ExportBackup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(exported)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	var parsed Backup
	if err := dec.Decode(&parsed); err != nil {
		t.Fatal(err)
	}
	if err := parsed.Validate(); err != nil {
		t.Fatalf("exported backup with active node_quota_id failed Validate(): %v", err)
	}

	dest, err := Open(filepath.Join(t.TempDir(), "dest.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	if err := dest.RestoreBackup(context.Background(), &parsed); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	var restoredQuotaID sql.NullInt64
	if err := dest.DB.QueryRow(`SELECT node_quota_id FROM entitlement_intervals WHERE user_id=? AND inbound_id=? AND effective_to=0`, user.ID, in.ID).Scan(&restoredQuotaID); err != nil || !restoredQuotaID.Valid || restoredQuotaID.Int64 != quotaID.Int64 {
		t.Fatalf("expected restored node_quota_id=%d, got %+v (%v)", quotaID.Int64, restoredQuotaID, err)
	}

	// Non-positive node_quota_id must still be rejected.
	parsed.Data.EntitlementIntervals[0]["node_quota_id"] = json.Number("0")
	if err := parsed.Validate(); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("expected ErrInvalidBackup for node_quota_id=0, got %v", err)
	}
}

func TestMonthlyResetRecomputesEntitlementIntervalsForDelayedTraffic(t *testing.T) {
	for _, tc := range []struct {
		name              string
		runScheduledReset bool
		personalResetDay  int
		wantPersonalUsed  int64
		wantNodeQuotaUsed int64
	}{
		{
			name:              "scheduled_reset_different_reset_days",
			runScheduledReset: true,
			personalResetDay:  15,
			wantPersonalUsed:  17,
			wantNodeQuotaUsed: 29,
		},
		{
			name:              "delayed_reset_different_reset_days",
			runScheduledReset: false,
			personalResetDay:  15,
			wantPersonalUsed:  17,
			wantNodeQuotaUsed: 29,
		},
		{
			name:              "scheduled_reset_same_reset_day",
			runScheduledReset: true,
			personalResetDay:  1,
			wantPersonalUsed:  0,
			wantNodeQuotaUsed: 29,
		},
		{
			name:              "delayed_reset_same_reset_day",
			runScheduledReset: false,
			personalResetDay:  1,
			wantPersonalUsed:  0,
			wantNodeQuotaUsed: 29,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, err := Open(filepath.Join(t.TempDir(), "reset-intervals.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()

			createdAt := time.Date(2025, time.May, 10, 0, 0, 0, 0, time.UTC)
			exhaustAt := time.Date(2025, time.May, 20, 12, 0, 0, 0, time.UTC)
			boundary := time.Date(2025, time.June, 1, 0, 0, 0, 0, time.UTC)
			nowAfterReset := boundary.Add(15 * time.Minute)

			node, err := store.CreateNode(model.Node{Name: "edge", Host: "edge.example", Enabled: true, ResetDay: 1})
			if err != nil {
				t.Fatal(err)
			}
			in, err := store.CreateInbound(model.Inbound{
				NodeID: node.ID, Name: "vless", KernelType: "singbox", Protocol: "vless", Port: 443, ConfigJSON: "{}", Enabled: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			user, err := store.CreateUser(model.User{
				Username:               "hybrid",
				Enabled:                true,
				TrafficLimit:           1000,
				ResetDay:               tc.personalResetDay,
				PersonalAccessDisabled: false,
				Policy:                 model.AccessPolicy{Mode: "all"},
			})
			if err != nil {
				t.Fatal(err)
			}
			quota, err := store.UpsertUserNodeQuota(user.ID, node.ID, NodeQuotaInput{
				TrafficLimit: 100,
				ResetDay:     1,
			}, model.UserActivityLog{})
			if err != nil {
				t.Fatal(err)
			}

			// Backdate creation and initial entitlement interval to May 10.
			if _, err := store.DB.Exec(`UPDATE nodes SET created_at=? WHERE id=?`, createdAt, node.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB.Exec(`UPDATE users SET created_at=? WHERE id=?`, createdAt, user.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB.Exec(`UPDATE user_node_quotas SET created_at=? WHERE id=?`, createdAt, quota.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB.Exec(`UPDATE entitlement_intervals SET effective_from=?, created_at=? WHERE user_id=?`, createdAt.UnixNano(), createdAt, user.ID); err != nil {
				t.Fatal(err)
			}

			// Exhaust node quota on May 20 so entitlement switches to personal fallback.
			if _, err := store.BookTraffic(node.ID, []p.TrafficReportPayload{{
				UserID:      user.ID,
				InboundTag:  fmt.Sprintf("in-%d", in.ID),
				CollectedAt: exhaustAt.UnixNano(),
				Upload:      40,
				Download:    60,
			}}, exhaustAt); err != nil {
				t.Fatal(err)
			}
			var openQuotaAfterExhaust sql.NullInt64
			if err := store.DB.QueryRow(`SELECT node_quota_id FROM entitlement_intervals WHERE user_id=? AND inbound_id=? AND effective_to=0`, user.ID, in.ID).Scan(&openQuotaAfterExhaust); err != nil || openQuotaAfterExhaust.Valid {
				t.Fatalf("expected personal fallback open interval after exhaustion, got %+v (%v)", openQuotaAfterExhaust, err)
			}

			if tc.runScheduledReset {
				changed, err := store.ResetMonthlyTraffic(nowAfterReset)
				if err != nil || !changed {
					t.Fatalf("expected monthly reset to run, changed=%v err=%v", changed, err)
				}
				// Verify open interval was immediately restored to node_quota starting at exact boundary.
				var openQuotaAfterReset sql.NullInt64
				var effFrom int64
				if err := store.DB.QueryRow(`SELECT node_quota_id, effective_from FROM entitlement_intervals WHERE user_id=? AND inbound_id=? AND effective_to=0`, user.ID, in.ID).Scan(&openQuotaAfterReset, &effFrom); err != nil || !openQuotaAfterReset.Valid || openQuotaAfterReset.Int64 != quota.ID || effFrom != boundary.UnixNano() {
					t.Fatalf("expected node_quota interval from %d, got quota=%+v from=%d err=%v", boundary.UnixNano(), openQuotaAfterReset, effFrom, err)
				}
			}

			// Delayed reports straddling the June 1 00:00 UTC boundary arrive at 00:15 UTC.
			if _, err := store.BookTraffic(node.ID, []p.TrafficReportPayload{
				{
					UserID:      user.ID,
					InboundTag:  fmt.Sprintf("in-%d", in.ID),
					CollectedAt: boundary.Add(-30 * time.Second).UnixNano(),
					Upload:      7,
					Download:    10,
				},
				{
					UserID:      user.ID,
					InboundTag:  fmt.Sprintf("in-%d", in.ID),
					CollectedAt: boundary.Add(2 * time.Minute).UnixNano(),
					Upload:      13,
					Download:    16,
				},
			}, nowAfterReset); err != nil {
				t.Fatal(err)
			}

			afterUser, err := store.GetUser(user.ID)
			if err != nil {
				t.Fatal(err)
			}
			if afterUser.TrafficUsed != tc.wantPersonalUsed {
				t.Fatalf("personal traffic_used=%d, want %d", afterUser.TrafficUsed, tc.wantPersonalUsed)
			}
			if len(afterUser.NodeQuotas) != 1 || afterUser.NodeQuotas[0].TrafficUsed != tc.wantNodeQuotaUsed {
				t.Fatalf("node quota traffic_used=%+v, want %d", afterUser.NodeQuotas, tc.wantNodeQuotaUsed)
			}
		})
	}
}
