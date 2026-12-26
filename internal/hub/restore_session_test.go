package hub

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestRestoreWithConcurrentPortalUsageSingleReader(t *testing.T) {
	fixture := setupWhitebox(t)
	store, server := fixture.store, fixture.srv
	reader := store.Reader()
	if reader == store.DB {
		t.Fatal("expected a separate WAL reader pool")
	}
	reader.SetMaxOpenConns(1)
	node, err := store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	user := model.User{ID: 1, TrafficUsed: 42}
	now := time.Now().UTC()
	if _, err := store.DB.Exec(`INSERT INTO traffic_hourly(bucket_hour,node_id,user_id,upload) VALUES(?,?,?,?)`, now.Truncate(time.Hour).Unix(), node.ID, user.ID, user.TrafficUsed); err != nil {
		t.Fatal(err)
	}
	backup, err := store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	waitUntil := func(description string, ready func() bool) {
		t.Helper()
		for !ready() {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", description)
			case <-time.After(time.Millisecond):
			}
		}
	}
	writer, err := store.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	writeWaits := store.DB.Stats().WaitCount
	restored := make(chan error, 1)
	go func() { restored <- server.installBackup(ctx, backup) }()
	waitUntil("restore to reach the writer", func() bool { return store.DB.Stats().WaitCount > writeWaits })

	conn, err := reader.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	readWaits := reader.Stats().WaitCount
	results := make(chan portalNodeUsage, 2)
	for range cap(results) {
		go func() { results <- server.portalUserNodeUsage(user, model.SystemSettings{}, now) }()
	}
	waitUntil("both portal queries to queue", func() bool { return reader.Stats().WaitCount >= readWaits+2 })
	conn.Close()
	waitUntil("portal cursors to release the reader before checking online status", func() bool { return reader.Stats().InUse == 0 })

	blocked, err := reader.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer blocked.Close()
	writer.Close()
	for range cap(results) {
		select {
		case usage := <-results:
			if len(usage.Items) != 1 || usage.Items[0].TrafficUsed != user.TrafficUsed {
				t.Fatalf("unexpected portal usage: %+v", usage)
			}
		case <-ctx.Done():
			t.Fatal("restore held WS.mu while reloading from the reader pool")
		}
	}
	blocked.Close()
	select {
	case err := <-restored:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("restore did not finish")
	}
}

func TestRestoreDiscardsPendingLatencyAndPeerReports(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "restore.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := NewServer(config.HubConfig{}, store, nil)
	n, err := store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	settings.LatencyTargets = []model.LatencyTarget{{Name: "same", Host: "example.test", Port: 443, Enabled: true}}
	if err := store.SetManyWithProbeChanges(settings, nil); err != nil {
		t.Fatal(err)
	}
	targets := resolveNodeTargets(settings.LatencyTargets, n)
	ctx := context.Background()
	b, err := store.ExportBackup(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an ACK already delivered to a probe, waiting to save while a
	// restore commits. IDs, tokens, and probe targets match across the restore.
	epoch := s.restoreEpoch.Load()
	res := model.NodeLatency{UpdatedAt: time.Now().Unix(), Points: []model.LatencyPointResult{{Name: "same", OK: true}}}
	if _, err := s.saveLatencyIfCurrent(n.ID, targets, res, epoch); err != nil {
		t.Fatal(err)
	}
	if err := s.installBackup(ctx, b); err != nil {
		t.Fatal(err)
	}
	if _, err := s.saveLatencyIfCurrent(n.ID, targets, res, epoch); !errors.Is(err, errProbeAgent) {
		t.Fatalf("stale latency ACK returned %v", err)
	}
	heartbeat, err := p.NewEnvelope(p.Heartbeat, "", p.HeartbeatPayload{})
	if err != nil {
		t.Fatal(err)
	}
	if s.receive(n.ID, &peer{}, heartbeat) {
		t.Fatal("accepted an old session's heartbeat")
	}
	node, err := store.GetNode(n.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.WS.merge(&node)
	history, err := store.QueryLatencyHistory(n.ID, 0)
	if err != nil || node.Latency != nil || len(history) != 0 || node.LastSeenAt != nil {
		t.Fatalf("stale node state after restore: latency=%v history=%v lastSeen=%v err=%v", node.Latency, history, node.LastSeenAt, err)
	}
}
