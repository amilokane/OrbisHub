package hub

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func notificationServer(t *testing.T, handler http.HandlerFunc) *Server {
	t.Helper()
	mock := httptest.NewServer(handler)
	t.Cleanup(mock.Close)
	store, err := db.Open(filepath.Join(t.TempDir(), "notify.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	m, err := store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	m.Telegram.Enabled = true
	m.Telegram.BotToken, m.Telegram.ChatID, m.Telegram.APIBase = "123:secret", "1234", mock.URL
	if err := store.SetManyWithProbeChanges(m, nil); err != nil {
		t.Fatal(err)
	}
	s := NewServer(config.HubConfig{}, store, nil)
	s.SetNotificationClient(mock.Client())
	t.Cleanup(func() { s.Close() })
	return s
}

func awaitNotification(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for notification state")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestNotificationCooldownAndRetry(t *testing.T) {
	var requests atomic.Int32
	release := make(chan struct{})
	s := notificationServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		switch n {
		case 1:
			<-release
			fmt.Fprint(w, `{"ok":false,"description":"temporary failure"}`)
		default:
			fmt.Fprint(w, `{"ok":true}`)
		}
	})
	var once sync.Once
	defer once.Do(func() { close(release) })
	send := func() <-chan bool { return s.notifyEvent("latency_alert", "node:12", "probe", "slow", time.Hour) }
	first := send()
	awaitNotification(t, func() bool { return requests.Load() == 1 })
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if <-send() {
				t.Error("duplicate sent during in-flight request")
			}
		}()
	}
	wg.Wait()
	once.Do(func() { close(release) })
	if <-first || !<-send() || <-send() {
		t.Fatal("failed attempt should retry, successful attempt should cool down")
	}
	if requests.Load() != 2 {
		t.Fatal("unexpected requests", requests.Load())
	}
	logs, err := s.store.NotificationLogs(10)
	if err != nil || len(logs) != 2 || logs[0].Status != "sent" || logs[1].Status != "failed" {
		t.Fatal(logs, err)
	}
	m, err := s.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	m.Telegram.Events.LatencyAlert = false
	if err := s.store.SetManyWithProbeChanges(m, nil); err != nil {
		t.Fatal(err)
	}
	if <-s.notifyEvent("latency_alert", "node:13", "probe", "slow", time.Hour) {
		t.Fatal("disabled event sent")
	}
	m.Telegram.Enabled = false
	if err := s.store.SetManyWithProbeChanges(m, nil); err != nil {
		t.Fatal(err)
	}
	if <-s.notifyEvent("quota_alert", "user:1:warn", "quota", "warning", time.Hour) {
		t.Fatal("disabled notifications sent")
	}
}

func TestOfflineGraceAndRecovery(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	s := notificationServer(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			<-release
		}
		fmt.Fprint(w, `{"ok":true}`)
	})
	var once sync.Once
	defer once.Do(func() { close(release) })
	s.offlineGrace = 100 * time.Millisecond
	hub := httptest.NewServer(s)
	defer hub.Close()
	n, err := s.store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	connect := func() *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(hub.URL, "http")+"/ws/agent", http.Header{"Authorization": []string{"Bearer " + n.Token}})
		if err != nil {
			t.Fatal(err)
		}
		hello, err := p.NewEnvelope(p.Hello, "", p.HelloPayload{AgentVersion: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.WriteJSON(hello); err != nil {
			t.Fatal(err)
		}
		awaitNotification(t, func() bool { s.WS.mu.Lock(); defer s.WS.mu.Unlock(); q := s.WS.peers[n.ID]; return q != nil && q.hello })
		return ws
	}
	first := connect()
	first.Close()
	awaitNotification(t, func() bool { return !s.WS.online(n.ID) })
	second := connect()
	time.Sleep(s.offlineGrace * 2)
	if calls.Load() != 0 {
		t.Fatal("short outage sent a notification")
	}
	second.Close()
	awaitNotification(t, func() bool { return calls.Load() == 1 })
	third := connect() // Recovery happens before Telegram completes the offline send.
	defer third.Close()
	once.Do(func() { close(release) })
	var logs []model.NotificationLog
	awaitNotification(t, func() bool {
		logs, err = s.store.NotificationLogs(10)
		if err != nil {
			t.Fatal(err)
		}
		return len(logs) >= 2
	})
	wantKey := fmt.Sprintf("node:%d", n.ID)
	if len(logs) != 2 || logs[1].EventType != "host_offline" || logs[0].EventType != "host_online" ||
		logs[0].TargetKey != wantKey || logs[1].TargetKey != wantKey || calls.Load() != 2 {
		t.Fatal(logs)
	}
	n.Enabled = false
	if err := s.store.UpdateNode(n); err != nil {
		t.Fatal(err)
	}
	third.Close()
	awaitNotification(t, func() bool { return !s.WS.online(n.ID) })
	time.Sleep(s.offlineGrace * 2)
	if calls.Load() != 2 {
		t.Fatal("disabled host generated an alert")
	}
}

func TestScheduledAndLatencyAlerts(t *testing.T) {
	s := notificationServer(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"ok":true}`) })
	now := time.Now().UTC().Truncate(time.Second)
	expires := now.Add(7 * 24 * time.Hour)
	n, err := s.store.CreateNode(model.Node{Name: "edge", Enabled: true, TrafficLimit: 100, TrafficUsed: 80, ExpireAt: &expires})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.store.CreateUser(model.User{Enabled: true, Username: "alice", TrafficLimit: 100, ExpireAt: expires.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.DB.Exec(`UPDATE users SET traffic_used=80 WHERE id=?`, u.ID); err != nil {
		t.Fatal(err)
	}
	cert, err := s.store.CreateCertificate(model.Certificate{Name: "soon", Provider: "manual", NotAfter: expires.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.checkScheduledAlerts(now, []model.Node{n}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.store.DB.Exec(`UPDATE users SET traffic_used=100 WHERE id=?`, u.ID); err != nil {
		t.Fatal(err)
	}
	n.TrafficUsed = 100
	if err := s.checkScheduledAlerts(now, []model.Node{n}); err != nil {
		t.Fatal(err)
	}
	settings, err := s.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	settings.LatencyTargets = []model.LatencyTarget{{Name: "probe", Host: "192.0.2.3", Port: 443, Enabled: true}}
	if err := s.store.SetManyWithProbeChanges(settings, nil); err != nil {
		t.Fatal(err)
	}
	points := model.NodeLatency{UpdatedAt: now.Unix(), Points: []model.LatencyPointResult{{Name: "probe", OK: true, LatencyMs: 299, LossPct: 29}}}
	targets := resolveNodeTargets(settings.LatencyTargets, n)
	if _, err := s.saveLatencyIfCurrent(n.ID, targets, points, s.restoreEpoch.Load()); err != nil {
		t.Fatal(err)
	}
	points.Points[0].LossPct = 30
	if _, err := s.saveLatencyIfCurrent(n.ID, targets, points, s.restoreEpoch.Load()); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		fmt.Sprintf("latency_alert/node:%d", n.ID): true, fmt.Sprintf("expiry_alert/node:%d", n.ID): true,
		fmt.Sprintf("quota_alert/node:%d:warn", n.ID): true, fmt.Sprintf("quota_alert/node:%d:full", n.ID): true,
		fmt.Sprintf("quota_alert/user:%d:warn", u.ID): true, fmt.Sprintf("quota_alert/user:%d:full", u.ID): true,
		fmt.Sprintf("expiry_alert/user:%d", u.ID): true, fmt.Sprintf("expiry_alert/cert:%d", cert.ID): true,
	}
	awaitNotification(t, func() bool {
		rows, err := s.store.NotificationLogs(20)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) < len(want) {
			return false
		}
		for _, r := range rows {
			k := r.EventType + "/" + r.TargetKey
			if !want[k] || r.Status != "sent" || r.EventType == "latency_alert" && !strings.Contains(r.Message, "30.0%") {
				t.Fatalf("unexpected alert %+v", r)
			}
			delete(want, k)
		}
		return len(want) == 0
	})
	if err := s.pruneHistory(now.AddDate(0, 0, 31)); err != nil {
		t.Fatal(err)
	}
	logs, err := s.store.NotificationLogs(1)
	if err != nil || len(logs) != 0 {
		t.Fatal(logs, err)
	}
}

func TestScheduledAlertsDoNotDedupeAcrossMultipleQuotaSources(t *testing.T) {
	s := notificationServer(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"ok":true}`) })
	settings, err := s.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	settings.FeatureTGRiderBind = true
	if err := s.store.SetManyWithProbeChanges(settings, nil); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	expires := now.Add(3 * 24 * time.Hour).Unix()

	nodeA, err := s.store.CreateNode(model.Node{Name: "HK-Edge", Host: "hk.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	nodeB, err := s.store.CreateNode(model.Node{Name: "JP-Edge", Host: "jp.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.store.CreateUser(model.User{Username: "multi-quota", Enabled: true, PersonalAccessDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	qA, err := s.store.UpsertUserNodeQuota(u.ID, nodeA.ID, db.NodeQuotaInput{TrafficLimit: 100, ExpireAt: expires}, model.UserActivityLog{})
	if err != nil {
		t.Fatal(err)
	}
	qB, err := s.store.UpsertUserNodeQuota(u.ID, nodeB.ID, db.NodeQuotaInput{TrafficLimit: 100, ExpireAt: expires}, model.UserActivityLog{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.DB.Exec(`UPDATE user_node_quotas SET traffic_used=85 WHERE id IN (?,?)`, qA.ID, qB.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.UpsertRiderBinding(model.RiderBinding{
		UserID: u.ID, Channel: "telegram", ExternalID: "998877", NotifyQuota: true, NotifyExpiry: true,
	}); err != nil {
		t.Fatal(err)
	}

	if err := s.checkScheduledAlerts(now, []model.Node{nodeA, nodeB}); err != nil {
		t.Fatal(err)
	}

	want := map[string]bool{
		fmt.Sprintf("quota_alert/user:%d:node_quota:%d:warn", u.ID, qA.ID):        true,
		fmt.Sprintf("quota_alert/user:%d:node_quota:%d:warn", u.ID, qB.ID):        true,
		fmt.Sprintf("expiry_alert/user:%d:node_quota:%d", u.ID, qA.ID):            true,
		fmt.Sprintf("expiry_alert/user:%d:node_quota:%d", u.ID, qB.ID):            true,
		fmt.Sprintf("rider_quota_alert/rider:%d:node_quota:%d:warn", u.ID, qA.ID): true,
		fmt.Sprintf("rider_quota_alert/rider:%d:node_quota:%d:warn", u.ID, qB.ID): true,
		fmt.Sprintf("rider_expiry_alert/rider:%d:node_quota:%d", u.ID, qA.ID):     true,
		fmt.Sprintf("rider_expiry_alert/rider:%d:node_quota:%d", u.ID, qB.ID):     true,
	}
	awaitNotification(t, func() bool {
		rows, err := s.store.NotificationLogs(30)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) < len(want) {
			return false
		}
		seen := make(map[string]bool, len(rows))
		for _, r := range rows {
			if r.Status != "sent" {
				return false
			}
			seen[r.EventType+"/"+r.TargetKey] = true
		}
		for k := range want {
			if !seen[k] {
				return false
			}
		}
		return true
	})

	// Running a second check immediately must deduplicate each source independently (no duplicate rows).
	if err := s.checkScheduledAlerts(now.Add(time.Minute), []model.Node{nodeA, nodeB}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	rows, err := s.store.NotificationLogs(30)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(want) {
		t.Fatalf("expected %d deduplicated alerts, got %d: %+v", len(want), len(rows), rows)
	}
}

func (s *Server) notifyEvent(eventType, targetKey, title, message string, cooldown time.Duration) <-chan bool {
	return s.notifyRendered(eventType, targetKey, func(settings model.SystemSettings, now time.Time) notify.Message {
		return notify.BuildGeneric(eventType, title, message, settings.HubPublicURL, now)
	}, cooldown)
}

func (s *Server) SetNotificationClient(c *http.Client) {
	s.notificationClient = c
}

func (s *Server) SetExternalSubClient(c *http.Client) {
	s.externalSubClient = c
}

func (s *Server) SetDDNSClient(c *http.Client) {
	s.ddnsClient = c
}
