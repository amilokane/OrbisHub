package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

func TestTelegramRiderBindFlowAndReminders(t *testing.T) {
	f := setupWhitebox(t)

	var mu sync.Mutex
	var sentMessages []struct {
		ChatID string
		Text   string
	}
	tgMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/getMe"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":999,"is_bot":true,"username":"orbis_test_bot"}}`))
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			var payload struct {
				ChatID string `json:"chat_id"`
				Text   string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			mu.Lock()
			sentMessages = append(sentMessages, struct {
				ChatID string
				Text   string
			}{ChatID: payload.ChatID, Text: payload.Text})
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer tgMock.Close()
	f.srv.notificationClient = tgMock.Client()

	// Enable Telegram + rider binding
	settings, err := f.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	settings.FeaturePortal = true
	settings.FeatureTGRiderBind = true
	settings.Telegram.Enabled = true
	settings.Telegram.BotToken = "123456:TESTTOKEN"
	settings.Telegram.APIBase = tgMock.URL
	settings.Telegram.QuotaThresholdPct = 80
	if err := f.store.SetManyWithProbeChanges(settings, nil); err != nil {
		t.Fatal(err)
	}
	f.srv.setSettingsCache(settings)

	// Create a carpool rider nearing quota & expiry
	expSoon := time.Now().Add(48 * time.Hour).Unix()
	u, err := f.store.CreateUser(model.User{
		Username:     "carpool_alice",
		Enabled:      true,
		TrafficLimit: 1000000000,
		ExpireAt:     expSoon,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Portal returns tg_bind_enabled=true and tg_binding=nil
	var portal map[string]any
	f.do("GET", "/api/public/sub/"+u.SubToken, "", nil, 200, &portal)
	if enabled, _ := portal["tg_bind_enabled"].(bool); !enabled {
		t.Fatalf("expected tg_bind_enabled=true, got %#v", portal["tg_bind_enabled"])
	}
	if portal["tg_binding"] != nil {
		t.Fatalf("expected nil tg_binding before bind, got %#v", portal["tg_binding"])
	}

	// 2. Portal issues a bind code + deep link
	var bindResp struct {
		Code        string `json:"code"`
		BotUsername string `json:"bot_username"`
		DeepLink    string `json:"deep_link"`
	}
	f.do("POST", "/api/public/sub/"+u.SubToken+"/tg-bind-code", "", nil, 200, &bindResp)
	if !strings.HasPrefix(bindResp.Code, "PAIR-") {
		t.Fatalf("unexpected code: %q", bindResp.Code)
	}
	if bindResp.BotUsername != "orbis_test_bot" || !strings.Contains(bindResp.DeepLink, "start=bind_"+bindResp.Code) {
		t.Fatalf("unexpected bot link response: %+v", bindResp)
	}

	// 3. Simulate non-admin rider tapping /start bind_<CODE> in Telegram
	upd := tgUpdate{UpdateID: 1}
	upd.Message = &struct {
		From struct {
			ID        int64  `json:"id"`
			IsBot     bool   `json:"is_bot"`
			Username  string `json:"username"`
			FirstName string `json:"first_name"`
		} `json:"from"`
		Chat struct {
			Type string `json:"type"`
			ID   int64  `json:"id"`
		} `json:"chat"`
		Text string `json:"text"`
	}{}
	upd.Message.From.ID = 778899
	upd.Message.From.Username = "alice_tg"
	upd.Message.Chat.Type = "private"
	upd.Message.Chat.ID = 778899
	upd.Message.Text = "/start bind_" + bindResp.Code
	f.srv.processTelegramUpdate(context.Background(), settings.Telegram, upd)

	// Verify binding persisted and portal reflects it
	f.do("GET", "/api/public/sub/"+u.SubToken, "", nil, 200, &portal)
	tb, _ := portal["tg_binding"].(map[string]any)
	if tb == nil || tb["external_handle"] != "@alice_tg" {
		t.Fatalf("expected tg_binding @alice_tg, got %#v", portal["tg_binding"])
	}

	// 4. Rider sends /me command
	upd.UpdateID = 2
	upd.Message.Text = "/me"
	f.srv.processTelegramUpdate(context.Background(), settings.Telegram, upd)

	// 5. Simulate 85% traffic usage and trigger scheduled alerts -> rider gets both quota & expiry TG reminders
	if _, err := f.store.DB.Exec(`UPDATE users SET traffic_used=850000000, download_used=850000000 WHERE id=?`, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.checkScheduledAlerts(time.Now(), nil); err != nil {
		t.Fatal(err)
	}
	// Wait for background notification goroutines until all 4 expected rider messages arrive
	// (sentMessages also receives admin alerts, so checking len(sentMessages) >= 4 races).
	var gotBind, gotMe, gotQuota, gotExpiry bool
	var totalSent int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		gotBind, gotMe, gotQuota, gotExpiry = false, false, false, false
		totalSent = len(sentMessages)
		for _, m := range sentMessages {
			if m.ChatID != "778899" {
				continue
			}
			if strings.Contains(m.Text, "绑定成功") {
				gotBind = true
			}
			if strings.Contains(m.Text, "carpool_alice") && strings.Contains(m.Text, "剩余") {
				gotMe = true
			}
			if strings.Contains(m.Text, "流量使用提醒") {
				gotQuota = true
			}
			if strings.Contains(m.Text, "即将到期提醒") {
				gotExpiry = true
			}
		}
		mu.Unlock()
		if gotBind && gotMe && gotQuota && gotExpiry {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !gotBind || !gotMe || !gotQuota || !gotExpiry {
		t.Fatalf("missing expected rider TG messages: bind=%v me=%v quota=%v expiry=%v (total=%d)", gotBind, gotMe, gotQuota, gotExpiry, totalSent)
	}

	// 6. Rider updates preferences via portal and unbinds via /unbind
	f.do("PUT", "/api/public/sub/"+u.SubToken+"/tg-binding", `{"notify_quota":false}`, nil, 200, nil)
	upd.UpdateID = 3
	upd.Message.Text = "/unbind"
	f.srv.processTelegramUpdate(context.Background(), settings.Telegram, upd)

	f.do("GET", "/api/public/sub/"+u.SubToken, "", nil, 200, &portal)
	if portal["tg_binding"] != nil {
		t.Fatalf("expected nil tg_binding after /unbind, got %#v", portal["tg_binding"])
	}
}
