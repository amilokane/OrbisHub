package db

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestReaderPoolAndTrafficIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	if s.Reader() == s.DB {
		t.Fatal("expected dedicated read pool for WAL file database")
	}

	var idxCount int
	err = s.Reader().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_traffic_node_hour','idx_traffic_user_hour')`).Scan(&idxCount)
	if err != nil || idxCount != 2 {
		t.Fatalf("expected 2 composite traffic indexes, got %d (err=%v)", idxCount, err)
	}

	// Verify concurrent reads on Reader() succeed cleanly alongside writes on DB.
	if _, err := s.CreateNode(model.Node{Name: "concurrent-node", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for range 10 {
				if _, err := s.ListNodes(); err != nil {
					errCh <- err
					return
				}
			}
			_ = i
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent read failed: %v", err)
	}
}

func TestAdminCacheInvalidation(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	a, err := s.CreateAdmin("root", "hash-v1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.AdminByID(a.ID)
	if err != nil || got.PasswordHash != "hash-v1" {
		t.Fatalf("initial AdminByID = %+v, err=%v", got, err)
	}
	if err := s.UpdatePassword(a.ID, "hash-v1", "hash-v2"); err != nil {
		t.Fatal(err)
	}
	got, err = s.AdminByID(a.ID)
	if err != nil || got.PasswordHash != "hash-v2" {
		t.Fatalf("expected invalidated password hash-v2, got %+v (err=%v)", got, err)
	}
	if err := s.EnableAdminTOTP(a.ID, "SECRET", []string{"r1", "r2"}, 10); err != nil {
		t.Fatal(err)
	}
	got, err = s.AdminByID(a.ID)
	if err != nil || !got.TOTPEnabled || got.RecoveryCodesRemaining != 2 {
		t.Fatalf("expected enabled TOTP after cache invalidation, got %+v (err=%v)", got, err)
	}
	if err := s.DisableAdminTOTP(a.ID); err != nil {
		t.Fatal(err)
	}
	got, err = s.AdminByID(a.ID)
	if err != nil || got.TOTPEnabled {
		t.Fatalf("expected disabled TOTP after cache invalidation, got %+v (err=%v)", got, err)
	}
}

func TestBookTrafficBatchAggregationAndCrossingOnce(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "traffic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	n, err := s.CreateNode(model.Node{Name: "n1", Enabled: true, TrafficMultiplier: 1})
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.CreateInbound(model.Inbound{NodeID: n.ID, KernelType: "singbox", Name: "in1", Protocol: "vless", Port: 443, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(model.User{Username: "alice", Enabled: true, TrafficLimit: 100})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 6, 10, 12, 15, 0, 0, time.UTC)
	tag := "in-" + string(rune('0'+in.ID))
	if in.ID >= 10 {
		t.Fatalf("unexpected inbound id %d", in.ID)
	}
	cross, err := s.BookTraffic(n.ID, []p.TrafficReportPayload{
		{InboundTag: tag, UserID: u.ID, Upload: 30, Download: 30, CollectedAt: now.UnixNano()},
		{InboundTag: tag, UserID: u.ID, Upload: 25, Download: 25, CollectedAt: now.UnixNano()},
		{InboundTag: tag, UserID: u.ID, Upload: 10, Download: 10, CollectedAt: now.UnixNano()},
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(cross.UserIDs) != 1 || cross.UserIDs[0] != u.ID {
		t.Fatalf("expected user crossing once, got %+v", cross)
	}
	updated, err := s.GetUser(u.ID)
	if err != nil || updated.UploadUsed != 65 || updated.DownloadUsed != 65 || updated.TrafficUsed != 130 {
		t.Fatalf("unexpected user usage: %+v err=%v", updated, err)
	}
	checkEvents := func(want int) {
		t.Helper()
		var events int
		if err := s.Reader().QueryRow(`SELECT count(*) FROM user_activity_logs WHERE user_id=? AND action='quota_exhausted'`, u.ID).Scan(&events); err != nil || events != want {
			t.Fatalf("exhaustion records=%d want %d: %v", events, want, err)
		}
	}
	checkEvents(1)
	batch := p.TrafficBatchPayload{Stream: "5f5a42b9-99ca-48c1-b277-61780c5b2178", Sequence: 1, Entries: []p.TrafficReportPayload{{InboundTag: tag, UserID: u.ID, Upload: 101, CollectedAt: now.UnixNano()}}}
	for range 2 {
		if next, err := s.BookBatch(n.ID, batch, now); err != nil || len(next.UserIDs) > 0 {
			t.Fatalf("repeated exhaustion: %+v %v", next, err)
		}
	}
	checkEvents(1)
	if err = s.ResetUserTraffic(u.ID); err != nil {
		t.Fatal(err)
	}
	now = time.Now().UTC().Add(time.Second)
	batch.Sequence++
	batch.Entries[0].CollectedAt = now.UnixNano()
	if next, err := s.BookBatch(n.ID, batch, now); err != nil || len(next.UserIDs) != 1 {
		t.Fatalf("missing second crossing: %+v %v", next, err)
	}
	checkEvents(2)
}

func TestCreateInboundsRollsBackWholeNode(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "blueprint.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	n, err := s.CreateNode(model.Node{Name: "target", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	plan := []model.Inbound{
		{NodeID: n.ID, KernelType: "singbox", Name: "first", Protocol: "vless", Port: 1443, Enabled: true, ConfigJSON: "{}"},
		{NodeID: n.ID, KernelType: "xray", Name: "second", Protocol: "vless", Port: 2443, Enabled: true, ConfigJSON: "{}"},
	}
	if _, err := s.DB.Exec(`CREATE TRIGGER abort_second BEFORE INSERT ON inbounds WHEN NEW.port=2443 BEGIN SELECT RAISE(ABORT,'second write failed'); END`); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.CreateInbounds(plan); err == nil || len(rows) != 0 {
		t.Fatal("partial batch accepted")
	}
	if rows, err := s.ListInboundsByNode(n.ID); err != nil || len(rows) != 0 {
		t.Fatalf("partial rows persisted: %+v, %v", rows, err)
	}
	if _, err := s.DB.Exec("DROP TRIGGER abort_second"); err != nil {
		t.Fatal(err)
	}
	rows, err := s.CreateInbounds(plan)
	if err != nil || len(rows) != 2 || rows[0].ID == rows[1].ID || rows[0].Port != 1443 || rows[1].Port != 2443 {
		t.Fatalf("retry failed: %+v, %v", rows, err)
	}
}

func TestAccessLogCursorSkipsAggregateAndDashboardAlerts(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	n, err := s.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	uExpiring, err := s.CreateUser(model.User{Username: "expiring", Enabled: true, ExpireAt: now + 3*86400})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateUser(model.User{Username: "healthy", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCertificate(model.Certificate{Name: "broken-cert", Domain: "a.example", NotAfter: now + 90*86400, LastError: "dns failed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateCertificate(model.Certificate{Name: "ok-cert", Domain: "b.example", NotAfter: now + 90*86400}); err != nil {
		t.Fatal(err)
	}

	dash, err := s.DashboardCounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(dash.AlertUsers) != 1 || dash.AlertUsers[0].ID != uExpiring.ID {
		t.Fatalf("unexpected AlertUsers: %+v", dash.AlertUsers)
	}
	if len(dash.AlertCerts) != 1 || dash.AlertCerts[0].Name != "broken-cert" {
		t.Fatalf("unexpected AlertCerts: %+v", dash.AlertCerts)
	}

	err = s.RecordUserAccessLogs(n.ID, []AccessLogInsert{
		{KernelType: "singbox", UserID: uExpiring.ID, TargetHost: "a.example", TargetPort: 443, SourceIP: "1.1.1.1", HitCount: 2, OccurredAt: now - 2},
		{KernelType: "singbox", UserID: uExpiring.ID, TargetHost: "b.example", TargetPort: 443, SourceIP: "2.2.2.2", HitCount: 3, OccurredAt: now - 1},
		{KernelType: "singbox", UserID: uExpiring.ID, TargetHost: "a.example", TargetPort: 443, SourceIP: "1.1.1.1", HitCount: 1, OccurredAt: now},
	})
	if err != nil {
		t.Fatal(err)
	}
	page1, err := s.QueryUserAccessLogs(UserAccessLogFilter{Limit: 2}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if page1.TotalConnections != 6 || page1.UniqueTargets != 2 || page1.UniqueSourceIPs != 2 || !page1.HasMore {
		t.Fatalf("unexpected page1 stats: %+v", page1)
	}
	page2, err := s.QueryUserAccessLogs(UserAccessLogFilter{BeforeID: page1.Items[1].ID, Limit: 2}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Items) != 1 || page2.HasMore || page2.TotalConnections != 0 {
		t.Fatalf("expected cursor page2 to skip aggregate stats and return 1 item, got %+v", page2)
	}
}

func TestAccessLogReceiptCommitsWithRows(t *testing.T) {
	s := proxyStore(t)
	n, err := s.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	entries := []AccessLogInsert{{UserIdentifier: "reader", TargetHost: "example.org"}}
	if _, err := s.DB.Exec(`CREATE TRIGGER reject_access BEFORE INSERT ON user_access_logs BEGIN SELECT RAISE(ABORT,'failed insert'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAccessBatch(n.ID, "first", entries); err == nil || errors.Is(err, ErrAccessBatchReplay) {
		t.Fatalf("expected insert failure: %v", err)
	}
	if _, err := s.DB.Exec("DROP TRIGGER reject_access"); err != nil {
		t.Fatal(err)
	}
	// Retrying the same ID must succeed because the receipt rolled back too.
	if err := s.RecordAccessBatch(n.ID, "first", entries); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordAccessBatch(n.ID, "first", entries); !errors.Is(err, ErrAccessBatchReplay) {
		t.Fatalf("unexpected replay result: %v", err)
	}
	if err := s.RecordAccessBatch(n.ID, "second", entries); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM user_access_logs").Scan(&count); err != nil || count != 2 {
		t.Fatalf("recorded %d rows: %v", count, err)
	}
}
