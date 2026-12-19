package db

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestDelayedBatchAcrossMonthlyReset(t *testing.T) {
	s := proxyStore(t)
	reset := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	n, err := s.CreateNode(model.Node{Name: "meter", ResetDay: 1, TrafficLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(model.User{Username: "alice", ResetDay: 1, TrafficLimit: 100, Policy: model.AccessPolicy{Mode: "all"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"nodes", "users"} {
		if _, err := s.DB.Exec("UPDATE "+table+" SET created_at=?", reset.AddDate(0, 0, -7)); err != nil {
			t.Fatal(err)
		}
	}
	if changed, err := s.ResetMonthlyTraffic(reset.Add(45 * time.Minute)); !changed || err != nil {
		t.Fatal(changed, err)
	}
	// A stale edit and a backup round trip must preserve the reset markers.
	if err := s.UpdateNode(n); err != nil {
		t.Fatal(err)
	}
	b, err := s.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RestoreBackup(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	arrival := reset.Add(4 * time.Hour)
	previous := reset.Truncate(time.Hour).Add(-time.Second)
	batch := p.TrafficBatchPayload{Stream: uuid.NewString(), Sequence: 1, Entries: []p.TrafficReportPayload{
		{UserID: u.ID, CollectedAt: previous.UnixNano(), Upload: 101},
		{UserID: u.ID, CollectedAt: reset.Add(-time.Nanosecond).UnixNano(), Upload: 102},
		{UserID: u.ID, CollectedAt: reset.UnixNano(), Download: 11},
		{UserIdentifier: u.Username, Upload: 7},
	}}
	for range 2 {
		cross, err := s.BookBatch(n.ID, batch, arrival)
		if err != nil || cross.Node || len(cross.Users) != 0 {
			t.Fatal(cross, err)
		}
	}
	n, err = s.GetNode(n.ID)
	if err != nil || n.TrafficUsed != 18 || n.UploadUsed != 7 || n.DownloadUsed != 11 {
		t.Fatal(n, err)
	}
	u, err = s.GetUser(u.ID)
	if err != nil || u.TrafficUsed != 18 || u.UploadUsed != 7 || u.DownloadUsed != 11 {
		t.Fatal(u, err)
	}
	rows, err := s.DB.Query(`SELECT bucket_hour,upload,download FROM traffic_hourly WHERE node_id=? AND user_id=? ORDER BY bucket_hour`, n.ID, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got [][3]int64
	for rows.Next() {
		var v [3]int64
		if err := rows.Scan(&v[0], &v[1], &v[2]); err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
	}
	want := [][3]int64{{previous.Truncate(time.Hour).Unix(), 203, 0}, {reset.Unix(), 0, 11}, {arrival.Truncate(time.Hour).Unix(), 7, 0}}
	if err = rows.Err(); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
}

func TestMissedMonthlyResetAfterShortMonth(t *testing.T) {
	s := proxyStore(t)
	n, err := s.CreateNode(model.Node{Name: "edge", ResetDay: 31, TrafficUsed: 153, UploadUsed: 153})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(model.User{Username: "alice", ResetDay: 31})
	if err != nil {
		t.Fatal(err)
	}
	boundary := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	tick := boundary.AddDate(0, 0, 2)
	if _, err := s.DB.Exec("UPDATE nodes SET created_at='2026-05-01'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.Exec("UPDATE users SET created_at='2026-05-01',traffic_used=153,upload_used=153"); err != nil {
		t.Fatal(err)
	}
	// A legacy Hub had booked 120 bytes in the old period and 33 in the
	// new one before maintenance stopped. Both buckets survive the upgrade.
	for hour, size := range map[int64]int{boundary.Add(-time.Hour).Unix(): 120, boundary.Unix(): 33} {
		if _, err := s.DB.Exec("INSERT INTO traffic_hourly VALUES(?,?,?,0,?,0)", hour, n.ID, u.ID, size); err != nil {
			t.Fatal(err)
		}
	}
	// Two successive restores must carry the new cycle exactly once, with no hourly chart data.
	for range 2 {
		backup, err := s.ExportBackup(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err = s.RestoreBackup(t.Context(), backup); err != nil {
			t.Fatal(err)
		}
	}
	if changed, err := s.ResetMonthlyTraffic(tick); err != nil || !changed {
		t.Fatal(changed, err)
	}
	n, err = s.GetNode(n.ID)
	if err != nil || n.TrafficUsed != 33 || n.LastResetMonth != "2026-06" || n.LastResetAt == nil || !n.LastResetAt.Equal(boundary) {
		t.Fatal(n, err)
	}
	u, err = s.GetUser(u.ID)
	if err != nil || u.TrafficUsed != 33 || u.LastResetAt == nil || !u.LastResetAt.Equal(boundary) {
		t.Fatal(u, err)
	}
	if changed, err := s.ResetMonthlyTraffic(tick.Add(time.Hour)); err != nil || changed {
		t.Fatal(changed, err)
	}
}

func TestFirstNewCycleBatchRollsQuotaBeforeScheduler(t *testing.T) {
	s := proxyStore(t)
	n, err := s.CreateNode(model.Node{Name: "edge", TrafficLimit: 100, ResetDay: 1})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(model.User{Username: "alice", TrafficLimit: 100, ResetDay: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"nodes", "users"} {
		if _, err := s.DB.Exec("UPDATE " + table + " SET created_at='2026-05-01'"); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	records := func(at time.Time, bytes int64) []p.TrafficReportPayload {
		return []p.TrafficReportPayload{{CollectedAt: at.UnixNano(), UserID: u.ID, Download: bytes}}
	}
	if _, err := s.BookTraffic(n.ID, records(start.Add(-time.Hour), 101), start.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	now := start.Add(12 * time.Minute)
	cross, err := s.BookTraffic(n.ID, records(now, 42), now)
	if err != nil || !cross.QuotaRestored || cross.Node || len(cross.Users) > 0 {
		t.Fatal(cross, err)
	}
	// Quotas must not rely on runtime history still being available when
	// the scheduler runs, e.g. after restoring a configuration backup.
	b, err := s.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RestoreBackup(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	if changed, err := s.ResetMonthlyTraffic(start.Add(45 * time.Minute)); err != nil || changed {
		t.Fatal(changed, err)
	}
	if _, err := s.BookTraffic(n.ID, records(start.Add(-time.Minute), 9), start.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	n, err = s.GetNode(n.ID)
	if err != nil || n.TrafficUsed != 42 || n.DownloadUsed != 42 {
		t.Fatal(n, err)
	}
	u, err = s.GetUser(u.ID)
	if err != nil || u.TrafficUsed != 42 || u.DownloadUsed != 42 {
		t.Fatal(u, err)
	}
}

func TestManualUserResetIndependentOfNode(t *testing.T) {
	s := proxyStore(t)
	n, err := s.CreateNode(model.Node{Name: "meter"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(model.User{Username: "alice", ResetDay: 25})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ResetUserTraffic(u.ID); err != nil {
		t.Fatal(err)
	}
	u, err = s.GetUser(u.ID)
	if err != nil || u.LastResetAt == nil {
		t.Fatal("manual reset cutoff", u.LastResetAt, err)
	}
	entries := []p.TrafficReportPayload{
		{UserID: u.ID, Upload: 50, CollectedAt: u.LastResetAt.Add(-time.Nanosecond).UnixNano()},
		{UserID: u.ID, Download: 15, CollectedAt: u.LastResetAt.UnixNano()},
	}
	if _, err := s.BookTraffic(n.ID, entries, u.LastResetAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	n, err = s.GetNode(n.ID)
	if err != nil || n.TrafficUsed != 65 {
		t.Fatal(n.TrafficUsed, err)
	}
	u, err = s.GetUser(u.ID)
	if err != nil || u.TrafficUsed != 15 {
		t.Fatal(u.TrafficUsed, err)
	}
}

func TestDelayedTrafficAfterRenameAndNameReuse(t *testing.T) {
	s := proxyStore(t)
	n, err := s.CreateNode(model.Node{Name: "meter"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.CreateUser(model.User{Username: "old", TrafficLimit: 100})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	pending := p.TrafficReportPayload{UserID: u.ID, UserIdentifier: "old", Upload: 105, CollectedAt: now.UnixNano()}
	u.Username = "renamed"
	if _, err = s.PatchUser(u.ID, UserPatch{Username: &u.Username}); err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateUser(model.User{Username: "old"})
	if err != nil {
		t.Fatal(err)
	}
	deleted, err := s.CreateUser(model.User{Username: "removed"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteUser(deleted.ID); err != nil {
		t.Fatal(err)
	}
	batch := p.TrafficBatchPayload{Stream: uuid.NewString(), Sequence: 1, Entries: []p.TrafficReportPayload{
		pending, {UserIdentifier: "old", Download: 9}, {UserID: deleted.ID, UserIdentifier: "old", Upload: 25},
	}}
	cross, err := s.BookBatch(n.ID, batch, now.Add(time.Hour))
	if err != nil || !reflect.DeepEqual(cross.Users, []string{u.Username}) || !reflect.DeepEqual(cross.UserIDs, []int64{u.ID}) {
		t.Fatal(cross, err)
	}
	for id, want := range map[int64]int64{u.ID: 105, other.ID: 9} {
		user, err := s.GetUser(id)
		if err != nil || user.TrafficUsed != want {
			t.Fatal(id, user.TrafficUsed, err)
		}
		var history int64
		if err = s.DB.QueryRow("SELECT SUM(upload+download) FROM traffic_hourly WHERE user_id=?", id).Scan(&history); err != nil || history != want {
			t.Fatal(id, history, err)
		}
	}
	var orphanHistory int64
	if err = s.DB.QueryRow("SELECT upload FROM traffic_hourly WHERE user_id=?", deleted.ID).Scan(&orphanHistory); err != nil || orphanHistory != 25 {
		t.Fatal("deleted account history", orphanHistory, err)
	}
}

func TestBookBatchOnceAcrossRestore(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "meter.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	node, err := store.CreateNode(model.Node{Name: "test", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateUser(model.User{Username: "alice", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	in, err := store.CreateInbound(model.Inbound{NodeID: node.ID, Name: "meter", Protocol: "vmess", KernelType: "xray", Enabled: true, Port: 8080, ConfigJSON: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	tag := fmt.Sprintf("in-%d", in.ID)
	batch := p.TrafficBatchPayload{Stream: uuid.NewString(), Sequence: 1, Entries: []p.TrafficReportPayload{{UserIdentifier: "alice", InboundTag: tag, Upload: 12}, {InboundTag: tag, Download: 8}}}
	book := func() {
		t.Helper()
		if _, err := store.BookBatch(node.ID, batch, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	book()
	book()
	backup, err := store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.RestoreBackup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	book()
	got, err := store.GetNode(node.ID)
	if err != nil || got.TrafficUsed != 20 {
		t.Fatal(got.TrafficUsed, err)
	}
	u, err := store.GetUser(user.ID)
	if err != nil || u.TrafficUsed != 12 {
		t.Fatal(u.TrafficUsed, err)
	}
	batch.Sequence++
	batch.Entries[1].Download = -1
	if _, err = store.BookBatch(node.ID, batch, time.Now()); err == nil {
		t.Fatal("invalid report committed")
	}
	batch.Entries[1].Download = 8
	book()
	var protocolBytes int64
	err = store.DB.QueryRow("SELECT coalesce(sum(upload+download),0) FROM traffic_hourly WHERE inbound_id=?", in.ID).Scan(&protocolBytes)
	if err != nil || protocolBytes != 20 {
		t.Fatal(protocolBytes, err)
	}
}

func TestDefaultCredentialAndPersonalDefaultAccounting(t *testing.T) {
	s := proxyStore(t)
	node, err := s.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	user, err := s.CreateUser(model.User{Username: "default", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	entries := []p.TrafficReportPayload{
		{UserIdentifier: "default", Upload: 11}, // pre-upgrade, ambiguous
		{UserIdentifier: "@orbishub-relay:default", Upload: 17},
		{UserIdentifier: model.KernelStatsName(user.ID, user.Username), Upload: 5}, // old agent with new config
		{UserID: user.ID, Upload: 7},
	}
	if _, err = s.BookTraffic(node.ID, entries, time.Now()); err != nil {
		t.Fatal(err)
	}
	node, err = s.GetNode(node.ID)
	if err != nil || node.TrafficUsed != 40 {
		t.Fatal(node.TrafficUsed, err)
	}
	user, err = s.GetUser(user.ID)
	if err != nil || user.TrafficUsed != 12 {
		t.Fatal(user.TrafficUsed, err)
	}
}

func TestMigrateSharedShadowsocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meter.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.CreateNode(model.Node{Name: "test"})
	if err != nil {
		t.Fatal(err)
	}
	in, err := store.CreateInbound(model.Inbound{NodeID: n.ID, Name: "legacy", Protocol: "shadowsocks", KernelType: "singbox", Port: 8088, Enabled: true, ConfigJSON: `{"ss_method":"aes-128-gcm","server_password":"legacy","transport":"tcp"}`})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	check := func() {
		t.Helper()
		var method, pass, transport string
		if err := store.DB.QueryRow(`SELECT json_extract(config_json,'$.ss_method'),json_extract(config_json,'$.server_password'), json_extract(config_json,'$.transport') FROM inbounds WHERE id=?`, in.ID).Scan(&method, &pass, &transport); err != nil || method != "2022-blake3-aes-256-gcm" || len(pass) != 44 || transport != "tcp" {
			t.Fatal(method, len(pass), transport, err)
		}
	}
	check()
	if err = store.RestoreBackup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	check()
}
