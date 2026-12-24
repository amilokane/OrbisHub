//go:build soak

package agent

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/hub"
	"github.com/orbishub/orbishub/internal/model"
)

var soakInterval = flag.Duration("soak-interval", time.Hour, "wall time between the 72 samples")

// TestHubAgentSoak uses isolated stores and a loopback WebSocket. Shorter
// intervals exercise the same operations without changing the scheduler clock.
func TestHubAgentSoak(t *testing.T) {
	if *soakInterval < 4*time.Millisecond {
		t.Fatal("-soak-interval must be at least 4ms")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "orbishub.db"))
	check(err)
	defer store.Close()
	settings, err := store.GetAll()
	check(err)
	settings.BackupSchedule.Enabled = true
	check(store.SetManyWithProbeChanges(settings, nil))
	node, err := store.CreateNode(model.Node{Name: "loopback", Enabled: true})
	check(err)
	_, err = store.UpsertNodeMaintenance(model.MaintenanceWindow{NodeID: node.ID, PauseProbes: true, Reason: "local test"})
	check(err)
	in, err := store.CreateInbound(model.Inbound{NodeID: node.ID, KernelType: "singbox", Name: "meter", Protocol: "vless", Port: 443, Enabled: true, ConfigJSON: "{}"})
	check(err)
	var keys []key
	for _, name := range []string{"first", "second"} {
		user, err := store.CreateUser(model.User{Username: name, Enabled: true, PersonalAccessDisabled: true})
		check(err)
		_, err = store.UpsertUserNodeQuota(user.ID, node.ID, db.NodeQuotaInput{TrafficLimit: 1 << 30, ExpireAt: time.Now().Add(7 * 24 * time.Hour).Unix()}, model.UserActivityLog{})
		check(err)
		keys = append(keys, key{userID: user.ID, tag: fmt.Sprintf("in-%d", in.ID)})
	}
	server := hub.NewServer(config.HubConfig{DataDir: dir, JWTSecret: "loopback"}, store, nil)
	defer server.Close()
	stop := server.StartScheduler(t.Context())
	defer stop()
	web := httptest.NewServer(server)
	defer web.Close()
	agentDir := t.TempDir()
	supervisor := NewMultiKernelSupervisor(agentDir)
	interval := min(10*time.Second, *soakInterval/4)
	client := Client{Supervisor: supervisor, Config: config.AgentConfig{
		HubURL: web.URL, NodeToken: node.Token, DataDir: agentDir,
		HeartbeatInterval: interval, TrafficInterval: interval,
	}}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()
	defer func() { cancel(); check(<-done) }()
	queuePath := filepath.Join(agentDir, "traffic.db")
	queue, err := sql.Open("sqlite", queuePath+"?_pragma=busy_timeout(3000)")
	check(err)
	defer queue.Close()
	databaseSize := func(path string) int64 {
		t.Helper()
		var size int64
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			info, err := os.Stat(path + suffix)
			if suffix != "" && os.IsNotExist(err) {
				continue
			}
			check(err)
			size += info.Size()
		}
		return size
	}
	collector := &supervisor.kernels["singbox"].collector
	var sent int64
	traffic := time.NewTicker(interval)
	defer traffic.Stop()
	sample := time.NewTicker(*soakInterval)
	defer sample.Stop()
	for cycle := 1; cycle <= 72; {
		select {
		case now := <-traffic.C:
			collector.mu.Lock()
			for _, k := range keys {
				collector.addAt(now.UnixNano(), k, 100, 400)
			}
			collector.mu.Unlock()
			sent += 500
		case <-sample.C:
			if cycle%8 == 2 {
				server.WS.Disconnect(node.ID)
			}
			if cycle%24 == 6 {
				_, err := store.RenewUserNodeQuotas(keys[0].userID, nil, "plus30", nil, time.Now().Unix(), model.UserActivityLog{})
				check(err)
			}
			var queued, logs int
			check(queue.QueryRow("SELECT count(*) FROM batches").Scan(&queued))
			check(store.DB.QueryRow("SELECT count(*) FROM user_activity_logs").Scan(&logs))
			total := databaseSize(filepath.Join(dir, "orbishub.db"))
			queueSize := databaseSize(queuePath)
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			fds := -1
			if runtime.GOOS == "linux" {
				entries, err := os.ReadDir("/proc/self/fd")
				check(err)
				fds = len(entries)
			}
			t.Logf("cycle=%d heap=%d goroutines=%d fds=%d db_connections=%d database_bytes=%d activity_logs=%d queued=%d queue_bytes=%d",
				cycle, mem.HeapAlloc, runtime.NumGoroutine(), fds, store.DB.Stats().OpenConnections+store.Reader().Stats().OpenConnections, total, logs, queued, queueSize)
			cycle++
		}
	}
	// Compare against ledger sums so the test also works across a UTC reset.
	for deadline := time.Now().Add(90 * time.Second); ; {
		var queued int
		check(queue.QueryRow("SELECT count(*) FROM batches").Scan(&queued))
		var total int64
		check(store.DB.QueryRow("SELECT COALESCE(SUM(billed_upload+billed_download),0) FROM traffic_ledger").Scan(&total))
		if queued == 0 && total == sent*int64(len(keys)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("drain failed: queued=%d total=%d expected=%d", queued, total, sent*int64(len(keys)))
		}
		time.Sleep(250 * time.Millisecond)
	}
	for _, k := range keys {
		var got int64
		check(store.DB.QueryRow("SELECT SUM(billed_upload+billed_download) FROM traffic_ledger WHERE user_id=? AND bucket_kind='node_quota'", k.userID).Scan(&got))
		if got != sent {
			t.Fatalf("user %d billed %d, expected %d", k.userID, got, sent)
		}
	}
	settings, err = store.GetAll()
	check(err)
	if settings.BackupSchedule.LastStatus != "ok" {
		t.Fatal("scheduled backup failed", settings.BackupSchedule.LastError)
	}
	t.Logf("queue drained, per-user bytes=%d, last backup=%d", sent, settings.BackupSchedule.LastSuccessAt)
}
