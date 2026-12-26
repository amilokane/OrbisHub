package hub_test

import (
	"fmt"
	"io"
	"math"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestTrafficPackExpiryValidationAndBackup(t *testing.T) {
	fixture := setup(t)
	fixture.login("first-password", 200)
	var group model.PolicyGroup
	fixture.request("POST", "/api/policy-groups", `{"name":"pack-group","traffic_limit":100,"policy":{"mode":"all"}}`, 201, &group)
	var user model.User
	fixture.request("POST", "/api/users", `{"username":"pack-user","enabled":true}`, 201, &user)
	var member model.GroupMembership
	fixture.request("POST", fmt.Sprintf("/api/policy-groups/%d/members", group.ID), fmt.Sprintf(`{"user_id":%d,"personal_access_action":"transfer"}`, user.ID), 201, &member)
	path := fmt.Sprintf("/api/memberships/%d/packs", member.ID)
	fixture.request("POST", "/api/memberships/999999/packs", `{"total_bytes":10,"expire_at":-1}`, 400, nil)
	fixture.request("POST", path, `{"total_bytes":10,"expire_at":-1}`, 400, nil)
	if _, err := fixture.store.CreateTrafficPack(model.TrafficPack{MembershipID: member.ID, TotalBytes: 10, ExpireAt: -1}); err == nil {
		t.Fatal("store accepted a negative pack expiry")
	}
	expiries := []int64{0, time.Now().Add(time.Hour).Unix()}
	for _, expiry := range expiries {
		fixture.request("POST", path, fmt.Sprintf(`{"total_bytes":10,"expire_at":%d}`, expiry), 201, nil)
	}
	backup, err := fixture.store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := backup.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(backup.Data.TrafficPacks) != len(expiries) {
		t.Fatalf("unexpected packs in backup: %+v", backup.Data.TrafficPacks)
	}
	for index, expiry := range expiries {
		if got := backup.Data.TrafficPacks[index]["expire_at"]; got != expiry {
			t.Fatalf("pack expiry = %v, want %d", got, expiry)
		}
	}
	if _, err := fixture.store.StreamExportBackup(t.Context(), io.Discard, 0); err != nil {
		t.Fatalf("stream export failed: %v", err)
	}
}

func TestFixedQuotaPackAndBackupReplay(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"pool-node","host":"198.51.100.51","enabled":true,"traffic_multiplier":1}`, 201, &node)
	var inb model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		`{"name":"vmess-pool","kernel_type":"singbox","protocol":"vmess","listen":"::","port":10443,"enabled":true,"config_json":"{}"}`, 201, &inb)

	var group model.PolicyGroup
	f.request("POST", "/api/policy-groups", `{"name":"fixed","traffic_limit":100,"policy":{"mode":"all"}}`, 201, &group)
	var u model.User
	f.request("POST", "/api/users", `{"username":"fixed-user","enabled":true}`, 201, &u)
	var m model.GroupMembership
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/members", group.ID), fmt.Sprintf(`{"user_id":%d,"personal_access_action":"transfer"}`, u.ID), 201, &m)
	f.request("POST", fmt.Sprintf("/api/memberships/%d/packs", m.ID), `{"total_bytes":10}`, 201, nil)
	batch := p.TrafficBatchPayload{Stream: "a06cfc67-1851-41d2-87d7-c579cc0a905d", Sequence: 1, Entries: []p.TrafficReportPayload{{UserID: u.ID, InboundTag: fmt.Sprintf("in-%d", inb.ID), Upload: 105}}}
	for range 2 {
		if _, err := f.store.BookBatch(node.ID, batch, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	got, err := f.store.GetUser(u.ID)
	if err != nil || got.TrafficUsed != 105 || got.Memberships[0].PackRemaining != 5 || got.EffectiveStatus != "active" {
		t.Fatalf("pack accounting: %+v %v", got, err)
	}
	backup, err := f.store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = f.store.RestoreBackup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.BookBatch(node.ID, batch, time.Now()); err != nil {
		t.Fatal(err)
	}
	var report model.GroupUsageReport
	f.request("GET", fmt.Sprintf("/api/policy-groups/%d/usage", group.ID), "", 200, &report)
	if report.TotalCycleUsed != 105 || len(backup.Data.TrafficLedger) != 1 {
		t.Fatal(report)
	}
}
func TestHostMetricsSLA(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"metric-node","host":"198.51.100.51","enabled":true}`, 201, &node)
	// --- Host Metrics, SLA (raw vs maintenance-adjusted + zero denominator) & Events ---
	// Before any samples: HasData must be false (zero denominator).
	var emptyMetrics model.NodeMetricsReport
	f.request("GET", fmt.Sprintf("/api/nodes/%d/metrics?range=1h", node.ID), "", 200, &emptyMetrics)
	if emptyMetrics.SLA.HasData {
		t.Fatalf("expected HasData=false when no samples exist")
	}

	// Insert 10 samples at 60s intervals: 7 online, 3 offline during maintenance window!
	baseTS := time.Now().UTC().Unix() - 600
	for i := 0; i < 10; i++ {
		online := i < 7
		_ = f.store.RecordNodeMetricSample(node.ID, model.NodeMetricSample{
			TS:         baseTS + int64(i*60),
			Online:     online,
			CPUPercent: 25.0 + float64(i),
			MemPct:     40.0,
			DiskPct:    20.0,
		})
	}
	// Create maintenance covering the last 3 offline minutes.
	_, _ = f.store.UpsertNodeMaintenance(model.MaintenanceWindow{
		NodeID:      node.ID,
		Reason:      "planned kernel upgrade",
		StartsAt:    baseTS + 7*60,
		EndsAt:      baseTS + 10*60,
		PauseAlerts: true,
		Status:      "ended",
		EndedAt:     baseTS + 10*60,
	})
	_ = f.store.RecordNodeEvent(model.NodeEvent{
		NodeID: node.ID, Type: "maintenance_start", Severity: "info", Summary: "Maintenance started",
	})

	var metrics model.NodeMetricsReport
	f.request("GET", fmt.Sprintf("/api/nodes/%d/metrics?range=1h", node.ID), "", 200, &metrics)
	if !metrics.SLA.HasData {
		t.Fatalf("expected SLA HasData=true")
	}
	if math.Abs(metrics.SLA.RawUptimePct-70.0) > 1.0 {
		t.Fatalf("expected ~70%% raw uptime, got %.2f%%", metrics.SLA.RawUptimePct)
	}
	if math.Abs(metrics.SLA.AdjustedUptimePct-100.0) > 1.0 {
		t.Fatalf("expected ~100%% maintenance-adjusted uptime, got %.2f%%", metrics.SLA.AdjustedUptimePct)
	}
	var events []model.NodeEvent
	f.request("GET", fmt.Sprintf("/api/nodes/%d/events", node.ID), "", 200, &events)
	if len(events) == 0 || events[0].Type != "maintenance_start" {
		t.Fatalf("expected host event timeline, got %+v", events)
	}
}
