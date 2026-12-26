package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/protocol"
)

func TestNodeAlertMuteAPI(t *testing.T) {
	fixture := setupWhitebox(t)
	const nodes = "/api/nodes"
	until := time.Now().Unix() + 3600
	var created model.Node
	fixture.do("POST", nodes, fmt.Sprintf(`{"name":"edge","alert_mute":{"mode":" NOISE ","until":%d}}`, until), nil, 201, &created)
	path := fmt.Sprintf("%s/%d", nodes, created.ID)
	assertMute := func(node model.Node, mode string, expiry int64) {
		t.Helper()
		if mode == "" {
			if node.AlertMute != nil {
				t.Fatalf("unexpected mute: %+v", node.AlertMute)
			}
		} else if node.AlertMute == nil || node.AlertMute.Mode != mode || node.AlertMute.Until != expiry {
			t.Fatalf("mute = %+v, want %s until %d", node.AlertMute, mode, expiry)
		}
	}
	update := func(body string) model.Node {
		t.Helper()
		var result model.Node
		fixture.do("PUT", path, body, nil, 200, &result)
		return result
	}
	assertMute(created, "noise", until)
	for _, bad := range []string{
		`"all"`, `[]`, `false`, `{"mode":42}`, `{"mode":"none"}`, `{"mode":"noise","until":-1}`,
		`{"mode":"all","until":"60"}`, `{"mode":"all","until":0.5}`, `{"mode":`,
	} {
		body := `{"name":"edge","alert_mute":` + bad + `}`
		fixture.do("POST", nodes, body, nil, 400, nil)
		fixture.do("PUT", path, body, nil, 400, nil)
	}
	assertMute(update(`{"remark":"unchanged mute"}`), "noise", until)
	assertMute(update(`{"alert_mute":null}`), "", 0)
	assertMute(update(`{"alert_mute":{"mode":" All "}}`), "all", 0)
	assertMute(update(`{"alert_mute":{"mode":" "}}`), "", 0)
	assertMute(update(`{"alert_mute":{"mode":"noise","until":1}}`), "", 0)
	stored, err := fixture.store.GetNodeConfig(created.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertMute(stored, "noise", 1)
	for _, endpoint := range []string{path, nodes, "/api/dashboard"} {
		raw := fixture.do("GET", endpoint, "", nil, 200, nil)
		if strings.Contains(string(raw), `"alert_mute"`) {
			t.Errorf("expired mute exposed at %s", endpoint)
		}
	}
	for _, value := range []string{`null`, `{"mode":""}`, `{"mode":"all","until":1}`} {
		var node model.Node
		fixture.do("POST", nodes, `{"name":"other","alert_mute":`+value+`}`, nil, 201, &node)
		assertMute(node, "", 0)
	}
}

func TestNodeAlertMuteBackupRestore(t *testing.T) {
	fixture := setupWhitebox(t)
	mute := model.NodeAlertMute{Mode: "all", Until: time.Now().Unix() + 3600}
	node, err := fixture.store.CreateNode(model.Node{Name: "edge", AlertMute: &mute})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := fixture.store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	node.AlertMute = nil
	if err := fixture.store.UpdateNode(node); err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.RestoreBackup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	restored, err := fixture.store.GetNodeConfig(node.ID)
	if err != nil || restored.AlertMute == nil || *restored.AlertMute != mute {
		t.Fatalf("restored mute = %+v, err = %v", restored.AlertMute, err)
	}
}

func TestNodeAlertMuteOnlyCancelsGraceWithoutOperationalChange(t *testing.T) {
	fixture := setupWhitebox(t)
	server := fixture.srv
	node, err := fixture.store.CreateNode(model.Node{Name: "offline", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.store.UpdateLastSeenAndMeta(node.ID, "linux", "amd64", "test"); err != nil {
		t.Fatal(err)
	}
	server.offlineGrace = time.Hour
	server.WS.mu.Lock()
	server.scheduleOfflineLocked(node.ID)
	timer := server.offline[node.ID].timer
	server.WS.mu.Unlock()
	path := fmt.Sprintf("/api/nodes/%d", node.ID)
	fixture.do("PUT", path, `{"alert_mute":{"mode":"noise"}}`, nil, 200, nil)
	server.WS.mu.Lock()
	pending := server.offline[node.ID]
	server.WS.mu.Unlock()
	if pending != nil || timer.Stop() {
		t.Fatal("mute did not stop and remove the offline grace timer")
	}
	node.Enabled = false
	if err := fixture.store.UpdateNode(node); err != nil {
		t.Fatal(err)
	}
	var result model.Node
	fixture.do("PUT", path, `{"alert_mute":{"mode":"all"}}`, nil, 200, &result)
	if result.Enabled || result.PendingAction != "" || result.StopConfirmed || result.Token != node.Token || result.AlertMute == nil {
		t.Fatal("mute-only update initiated a stop or changed agent state")
	}
}

func TestNodeAlertMuteChannels(t *testing.T) {
	for _, test := range []struct {
		name        string
		mute        *model.NodeAlertMute
		maintenance bool
		network     bool
		billing     bool
	}{
		{"noise", &model.NodeAlertMute{Mode: "noise"}, false, false, true},
		{"all", &model.NodeAlertMute{Mode: "all"}, false, false, false},
		{"expired", &model.NodeAlertMute{Mode: "all", Until: 1}, false, true, true},
		{"maintenance", nil, true, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			server := notificationServer(t, func(writer http.ResponseWriter, request *http.Request) {
				calls.Add(1)
				fmt.Fprint(writer, `{"ok":true}`)
			})
			settings, err := server.cachedSettings()
			if err != nil {
				t.Fatal(err)
			}
			settings.Webhook = model.WebhookConfig{Enabled: true, URL: settings.Telegram.APIBase + "/webhook"}
			settings.Bark = model.BarkConfig{Enabled: true, URL: settings.Telegram.APIBase, DeviceKey: "test"}
			settings.LatencyTargets = []model.LatencyTarget{{Name: "probe", Host: "192.0.2.3", Port: 443, Enabled: true}}
			settings.UnlockProbeScheduleHours = 1
			server.setSettingsCache(settings)
			now := time.Now()
			expires := now.Add(6 * time.Hour)
			node, err := server.store.CreateNode(model.Node{
				Name: "edge", Enabled: true, AlertMute: test.mute,
				TrafficLimit: 100, TrafficUsed: 95, ExpireAt: &expires,
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := server.store.UpdateLastSeenAndMeta(node.ID, "linux", "amd64", "test"); err != nil {
				t.Fatal(err)
			}
			if test.maintenance {
				_, err = server.store.UpsertNodeMaintenance(model.MaintenanceWindow{
					NodeID: node.ID, StartsAt: now.Unix() - 1, PauseAlerts: true,
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			server.offlineGrace = time.Millisecond
			server.WS.mu.Lock()
			server.scheduleOfflineLocked(node.ID)
			server.WS.mu.Unlock()
			awaitNotification(t, func() bool {
				server.WS.mu.Lock()
				defer server.WS.mu.Unlock()
				alert := server.offline[node.ID]
				return alert == nil || alert.timer == nil
			})
			server.bgWG.Wait()
			sent := make(chan bool, 1)
			sent <- true
			server.WS.mu.Lock()
			server.offline[node.ID] = &offlineAlert{offlineAt: now, sent: sent, nodeName: node.Name}
			server.hostHelloLocked(node.ID)
			server.WS.mu.Unlock()
			latency := model.NodeLatency{UpdatedAt: now.Unix(), Points: []model.LatencyPointResult{{Name: "probe", OK: true, LossPct: 50}}}
			if _, err := server.saveLatencyIfCurrent(node.ID, resolveNodeTargets(settings.LatencyTargets, node), latency, server.restoreEpoch.Load()); err != nil {
				t.Fatal(err)
			}
			server.WS.merge(&node)
			if node.Latency == nil || len(node.Latency.Points) != 1 || node.Latency.Points[0].LossPct != 50 {
				t.Fatal("mute changed latency telemetry")
			}
			for event, done := range map[string]<-chan bool{
				"ddns_change": server.notifyDDNSChange(node, "", "", "192.0.2.1", ""),
				"ddns_error":  server.notifyDDNSError(node, "failed"),
			} {
				if delivered, open := <-done; delivered != test.network || open != test.network {
					t.Errorf("%s: delivered=%t open=%t, want %t", event, delivered, open, test.network)
				}
			}
			if err := server.checkScheduledAlerts(now, []model.Node{node}); err != nil {
				t.Fatal(err)
			}
			server.bgWG.Wait()
			settings.LatencyTargets = nil
			server.setSettingsCache(settings)
			server.offlineGrace = time.Hour
			probeMuteTestUnlock(t, server, node, now)
			server.bgWG.Wait()
			logs, err := server.store.NotificationLogs(50)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{}
			if test.network {
				for _, event := range []string{"host_offline", "host_online", "latency_alert", "ddns_change", "ddns_error", "unlock_alert"} {
					want[event] = true
				}
			}
			if test.billing {
				want["quota_alert"], want["expiry_alert"] = true, true
			}
			if int(calls.Load()) != len(want)*3 {
				t.Errorf("got %d requests across Telegram, Webhook, Bark; want %d", calls.Load(), len(want)*3)
			}
			for _, entry := range logs {
				if !want[entry.EventType] || entry.Status != "sent" {
					t.Errorf("unexpected notification log: %+v", entry)
				}
				delete(want, entry.EventType)
			}
			if len(want) != 0 {
				t.Errorf("missing alerts: %v", want)
			}
		})
	}
}

func probeMuteTestUnlock(t *testing.T, server *Server, node model.Node, now time.Time) {
	t.Helper()
	hub := httptest.NewServer(server)
	t.Cleanup(hub.Close)
	connection, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(hub.URL, "http")+"/ws/agent", http.Header{"Authorization": {"Bearer " + node.Token}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { connection.Close() })
	hello, err := protocol.NewEnvelope(protocol.Hello, "", protocol.HelloPayload{AgentVersion: "test", SupportsUnlockProbe: true})
	if err != nil || connection.WriteJSON(hello) != nil {
		t.Fatal("agent hello failed", err)
	}
	awaitNotification(t, func() bool {
		_, supported := server.WS.unlockProbeSupport(node.ID)
		return supported
	})
	previous := model.NodeUnlockProbe{CheckedAt: now.Unix() - 7200, Services: []model.UnlockServiceResult{{Key: "media", Name: "Media", Status: "unlocked"}}}
	server.WS.setUnlockProbe(node.ID, previous)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- server.runScheduledUnlockProbes(ctx, now) }()
	_ = connection.SetReadDeadline(time.Now().Add(5 * time.Second))
	var request protocol.Envelope
	if err := connection.ReadJSON(&request); err != nil || request.Type != protocol.ProbeUnlock {
		t.Fatalf("expected unlock probe, got %s: %v", request.Type, err)
	}
	result := model.NodeUnlockProbe{CheckedAt: now.Unix(), Services: []model.UnlockServiceResult{{Key: "media", Status: "blocked"}}}
	ack, err := protocol.NewEnvelope(protocol.ProbeUnlockAck, request.RequestID, protocol.ProbeUnlockAckPayload{
		CommandAckPayload: protocol.CommandAckPayload{OK: true}, Result: result,
	})
	if err != nil || connection.WriteJSON(ack) != nil {
		t.Fatal("unlock probe ack failed", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	saved, err := server.store.GetNodeUnlockProbe(node.ID)
	if err != nil || saved.CheckedAt != now.Unix() || len(saved.Services) != 1 || saved.Services[0].Status != "blocked" {
		t.Fatalf("unlock result not saved: %+v, %v", saved, err)
	}
}

func TestNodeAlertMuteLeavesOtherScheduledAlertsAlone(t *testing.T) {
	server := notificationServer(t, func(writer http.ResponseWriter, request *http.Request) {
		fmt.Fprint(writer, `{"ok":true}`)
	})
	now := time.Now()
	expiry := now.Add(time.Hour)
	user, err := server.store.CreateUser(model.User{Enabled: true, Username: "alice", TrafficLimit: 100, ExpireAt: expiry.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.store.DB.Exec(`UPDATE users SET traffic_used=90 WHERE id=?`, user.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := server.store.CreateCertificate(model.Certificate{Name: "soon", Provider: "manual", NotAfter: expiry.Unix()}); err != nil {
		t.Fatal(err)
	}
	source, err := server.store.CreateExternalSubscription(model.ExternalSubscription{Name: "source", URL: "https://example.org/sub", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.store.DB.Exec(`UPDATE external_subscriptions SET expire_at=? WHERE id=?`, expiry.Unix(), source.ID); err != nil {
		t.Fatal(err)
	}
	nodes := []model.Node{
		{ID: 1, Enabled: true, ExpireAt: &expiry, TrafficLimit: 100, TrafficUsed: 90, AlertMute: &model.NodeAlertMute{Mode: "all"}},
		{ID: 2, Enabled: true, ExpireAt: &expiry, TrafficLimit: 100, TrafficUsed: 90},
	}
	if err := server.checkScheduledAlerts(now, nodes); err != nil {
		t.Fatal(err)
	}
	server.bgWG.Wait()
	logs, err := server.store.NotificationLogs(20)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"quota_alert/user": true, "expiry_alert/user": true, "expiry_alert/cert": true, "subscription_alert/airport": true, "quota_alert/node": true, "expiry_alert/node": true}
	for _, entry := range logs {
		kind, _, _ := strings.Cut(entry.TargetKey, ":")
		key := entry.EventType + "/" + kind
		if !want[key] || strings.HasPrefix(entry.TargetKey, "node:1") || entry.Status != "sent" {
			t.Errorf("unexpected notification: %+v", entry)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Errorf("missing alerts: %v", want)
	}
}

func TestTelegramNodeAlertMute(t *testing.T) {
	server := notificationServer(t, func(writer http.ResponseWriter, request *http.Request) {
		fmt.Fprint(writer, `{"ok":true}`)
	})
	settings, err := server.cachedSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.Telegram.BotCommandsEnabled = true
	settings.Telegram.AdminUserIDs = []string{"42"}
	server.setSettingsCache(settings)
	admin := &telegramAdmin{id: "42", bot: settings.Telegram, epoch: server.restoreEpoch.Load()}
	node, err := server.store.CreateNode(model.Node{Name: "HK Node", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprint(node.ID)
	command := func(raw string, success bool, parts ...string) {
		t.Helper()
		cmd, arg := telegramCommand(raw)
		reply, accepted := server.handleTelegramCommand(t.Context(), cmd, arg, admin)
		if success != accepted {
			t.Fatalf("%q success=%t, reply %q", raw, accepted, reply)
		}
		for _, part := range parts {
			if !strings.Contains(reply, part) {
				t.Errorf("%q reply %q missing %q", raw, reply, part)
			}
		}
	}
	readMute := func() *model.NodeAlertMute {
		t.Helper()
		current, err := server.store.GetNodeConfig(node.ID)
		if err != nil {
			t.Fatal(err)
		}
		return current.AlertMute
	}
	command("/help", true, "/mute", "/unmute", "noise", "all")
	server.WS.mu.Lock()
	server.scheduleOfflineLocked(node.ID)
	server.WS.mu.Unlock()
	for _, test := range []struct {
		arg      string
		mode     string
		duration time.Duration
	}{
		{id, "noise", 0},
		{"#" + id + " 30m", "noise", 30 * time.Minute},
		{id + " all", "all", 0},
		{id + " 24h all", "all", 24 * time.Hour},
		{id + " ALL 24h", "all", 24 * time.Hour},
		{"HK Node 6h all", "all", 6 * time.Hour},
		{"hk node 7d 波动", "noise", 7 * 24 * time.Hour},
		{"HK Node 全部 永久", "all", 0},
		{"HK Node forever noise", "noise", 0},
		{id + " 1m", "noise", time.Minute},
		{id + " 365d", "noise", 365 * 24 * time.Hour},
	} {
		label := "静音波动"
		if test.mode == "all" {
			label = "全部静音"
		}
		period := "永久"
		if test.duration > 0 {
			period = "至 "
		}
		before := time.Now().Add(test.duration).Unix()
		command("/mute "+test.arg, true, node.Name, "#"+id, label, period, "/unmute "+id)
		mute := readMute()
		if mute == nil || mute.Mode != test.mode || (test.duration == 0 && mute.Until != 0) ||
			(test.duration > 0 && (mute.Until < before || mute.Until > time.Now().Add(test.duration).Unix())) {
			t.Fatalf("/mute %s saved %+v", test.arg, mute)
		}
		command("/nodes", true, "#"+id, node.Name, "🔕", label, period)
	}
	server.WS.mu.Lock()
	pending := server.offline[node.ID]
	server.WS.mu.Unlock()
	if pending != nil {
		t.Fatal("Telegram mute did not cancel offline grace")
	}
	command("/unmute #"+id, true, "已取消静音", "#"+id)
	command("/unmute HK Node", true, "未静音")
	command("/mute", false, "用法")
	command("/unmute", false, "用法")
	command("/mute missing", false, "未找到")
	command("/unmute 999999", false, "未找到")
	for _, bad := range []string{"0m", "-1h", "1.5h", "90s", "366d", "999999999999999999999h", "invalid", "1h 2h", "noise all", "永久 1m"} {
		command("/mute "+id+" "+bad, false)
	}
	if readMute() != nil {
		t.Fatal("invalid command modified mute")
	}
	if _, err := server.store.CreateNode(model.Node{Name: "hk node"}); err != nil {
		t.Fatal(err)
	}
	command("/mute HK NODE", false, "同名")
	command("/mute HK Node all", true, "#"+id)
	command("/unmute HK Node", true, "已取消静音")
	if _, err := server.store.CreateNode(model.Node{Name: node.Name}); err != nil {
		t.Fatal(err)
	}
	command("/mute HK Node", false, "同名")
	node.AlertMute = &model.NodeAlertMute{Mode: "all", Until: 1}
	if err := server.store.UpdateNode(node); err != nil {
		t.Fatal(err)
	}
	if reply, ok := server.handleTelegramCommand(t.Context(), "/nodes", "", admin); !ok || strings.Contains(reply, "🔕") {
		t.Errorf("expired mute in /nodes: %s", reply)
	}
	command("/unmute "+id, true, "未静音")
	admin.epoch++
	command("/mute "+id, false, "重新查询")
	admin.epoch--
	settings.Telegram.AdminUserIDs = nil
	server.setSettingsCache(settings)
	command("/mute "+id, false)
	if readMute() != nil {
		t.Fatal("stale or revoked admin changed mute")
	}
}

func TestTelegramNodeAlertMuteAudit(t *testing.T) {
	server := notificationServer(t, func(writer http.ResponseWriter, request *http.Request) {
		fmt.Fprint(writer, `{"ok":true}`)
	})
	settings, err := server.cachedSettings()
	if err != nil {
		t.Fatal(err)
	}
	settings.Telegram.BotCommandsEnabled = true
	settings.Telegram.AdminUserIDs = []string{"42"}
	server.setSettingsCache(settings)
	if _, err := server.store.CreateNode(model.Node{Name: "HK Node"}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ command, arg, status string }{
		{"mute", "HK Node 1h all", "ok"},
		{"unmute", "HK Node", "ok"},
		{"mute", "HK Node 0m", "failed"},
		{"unmute", "missing", "failed"},
	} {
		var update tgUpdate
		raw := fmt.Sprintf(`{"message":{"chat":{"type":"private","id":42},"from":{"id":42},"text":"/%s %s"}}`, test.command, test.arg)
		if err := json.Unmarshal([]byte(raw), &update); err != nil {
			t.Fatal(err)
		}
		server.processTelegramUpdate(t.Context(), settings.Telegram, update)
		var count int
		err := server.store.Reader().QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE actor='telegram:42' AND action=? AND target=? AND status=?`, "telegram_"+test.command, test.arg, test.status).Scan(&count)
		if err != nil || count != 1 {
			t.Fatalf("unexpected audit for %+v: %d, %v", test, count, err)
		}
	}
}
