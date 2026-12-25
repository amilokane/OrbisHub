package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestPortalNodeQuotasPrivacyExhaustedAndMultiplier(t *testing.T) {
	f := setupWhitebox(t)
	now := time.Now().UTC()
	expSoon := now.Add(15 * 24 * time.Hour).Unix()
	expLater := now.Add(45 * 24 * time.Hour).Unix()

	n1, err := f.store.CreateNode(model.Node{
		Name:              "🇺🇸 Los Angeles · PPFlight",
		Host:              "198.51.100.11",
		Enabled:           true,
		TrafficLimit:      500 << 30,
		TrafficUsed:       120 << 30,
		TrafficMultiplier: 1.5,
		ResetDay:          1,
		Remark:            "secret-admin-node-remark-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := f.store.CreateNode(model.Node{
		Name:              "🇩🇪 Frankfurt · Hetzner",
		Host:              "198.51.100.22",
		Enabled:           true,
		TrafficLimit:      1000 << 30,
		TrafficUsed:       300 << 30,
		TrafficMultiplier: 1,
		ResetDay:          15,
		Remark:            "secret-admin-node-remark-2",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateInbound(model.Inbound{
		NodeID: n1.ID, KernelType: "singbox", Name: "LA Reality", Protocol: "vless", Port: 443, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.CreateInbound(model.Inbound{
		NodeID: n2.ID, KernelType: "singbox", Name: "DE Reality", Protocol: "vless", Port: 443, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	u, err := f.store.CreateUser(model.User{
		Username:               "carpool_rider",
		Enabled:                true,
		PersonalAccessDisabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	remark1 := "secret-quota-remark-la"
	remark2 := "secret-quota-remark-de"
	enabledTrue := true
	if _, err := f.store.UpsertUserNodeQuota(u.ID, n1.ID, db.NodeQuotaInput{
		NodeID:       n1.ID,
		Enabled:      &enabledTrue,
		TrafficLimit: 100 << 30,
		ResetDay:     1,
		ExpireAt:     expSoon,
		Remark:       &remark1,
	}, model.UserActivityLog{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.UpsertUserNodeQuota(u.ID, n2.ID, db.NodeQuotaInput{
		NodeID:       n2.ID,
		Enabled:      &enabledTrue,
		TrafficLimit: 100 << 30,
		ResetDay:     15,
		ExpireAt:     expLater,
		Remark:       &remark2,
	}, model.UserActivityLog{}); err != nil {
		t.Fatal(err)
	}

	// Exhaust n1 quota and record partial usage on n2.
	if _, err := f.store.DB.Exec(`UPDATE user_node_quotas SET traffic_used=?, upload_used=?, download_used=? WHERE user_id=? AND node_id=?`,
		int64(100<<30), int64(15<<30), int64(85<<30), u.ID, n1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DB.Exec(`UPDATE user_node_quotas SET traffic_used=?, upload_used=?, download_used=? WHERE user_id=? AND node_id=?`,
		int64(25<<30), int64(5<<30), int64(20<<30), u.ID, n2.ID); err != nil {
		t.Fatal(err)
	}

	// Mark n2 online in WS hub.
	f.srv.WS.mu.Lock()
	f.srv.WS.peers[n2.ID] = &peer{}
	f.srv.WS.mu.Unlock()
	defer func() {
		f.srv.WS.mu.Lock()
		delete(f.srv.WS.peers, n2.ID)
		f.srv.WS.mu.Unlock()
	}()

	if err := f.srv.ConfirmRuntimeForTest(n1.ID, "singbox"); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.ConfirmRuntimeForTest(n2.ID, "singbox"); err != nil {
		t.Fatal(err)
	}

	// 1. Check /api/public/sub/{token} JSON
	res, err := f.client.Get(f.ts.URL + "/api/public/sub/" + u.SubToken)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d", res.StatusCode)
	}
	var rawBody map[string]any
	if err := json.NewDecoder(res.Body).Decode(&rawBody); err != nil {
		t.Fatal(err)
	}
	encodedBytes, _ := json.Marshal(rawBody)
	encoded := string(encodedBytes)

	// Privacy redlines: exhausted host IP, admin remarks, and whole-node traffic must NEVER appear.
	for _, forbidden := range []string{"198.51.100.11", "secret-admin-node-remark", "secret-quota-remark", "536870912000", "1073741824000"} {
		if strings.Contains(encoded, forbidden) {
			t.Fatalf("portal response leaked sensitive value %q: %s", forbidden, encoded)
		}
	}

	// Both enabled node quotas must be returned, including the exhausted one.
	quotasRaw, ok := rawBody["node_quotas"].([]any)
	if !ok || len(quotasRaw) != 2 {
		t.Fatalf("expected 2 node_quotas, got %#v", rawBody["node_quotas"])
	}
	byName := make(map[string]map[string]any, 2)
	for _, item := range quotasRaw {
		m := item.(map[string]any)
		byName[m["node_name"].(string)] = m
	}
	q1 := byName[n1.Name]
	if q1 == nil || q1["status"] != "exhausted" || q1["traffic_multiplier"].(float64) != 1.5 || q1["online"].(bool) != false {
		t.Fatalf("unexpected exhausted node quota: %#v", q1)
	}
	q2 := byName[n2.Name]
	if q2 == nil || q2["status"] != "active" || q2["traffic_multiplier"].(float64) != 1 || q2["online"].(bool) != true {
		t.Fatalf("unexpected active node quota: %#v", q2)
	}

	// Exhausted host n1 must NOT appear in endpoints, while active n2 appears with traffic_multiplier.
	epsRaw, ok := rawBody["endpoints"].([]any)
	if !ok || len(epsRaw) != 1 {
		t.Fatalf("expected only 1 active endpoint (n2), got %#v", rawBody["endpoints"])
	}
	ep0 := epsRaw[0].(map[string]any)
	if ep0["node_name"] != n2.Name || ep0["traffic_multiplier"].(float64) != 1 {
		t.Fatalf("unexpected endpoint payload: %#v", ep0)
	}

	// 2. Verify client Subscription-Userinfo header stays compatible (uses usable n2 quota only).
	subRes, err := f.client.Get(f.ts.URL + "/sub/" + u.SubToken + "?format=uri")
	if err != nil {
		t.Fatal(err)
	}
	defer subRes.Body.Close()
	userinfo := subRes.Header.Get("Subscription-Userinfo")
	if !strings.Contains(userinfo, "total=107374182400") || !strings.Contains(userinfo, "upload=5368709120") {
		t.Fatalf("unexpected Subscription-Userinfo header: %s", userinfo)
	}
}

func TestPortalSharedPoolNodeUsageAndPartialWindow(t *testing.T) {
	f := setupWhitebox(t)
	now := time.Now().UTC()

	n1, err := f.store.CreateNode(model.Node{Name: "香港 BGP", Host: "203.0.113.10", Enabled: true, TrafficMultiplier: 1.5, Remark: "internal-hk"})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := f.store.CreateNode(model.Node{Name: "东京 IIJ", Host: "203.0.113.20", Enabled: true, TrafficMultiplier: 1, Remark: "internal-jp"})
	if err != nil {
		t.Fatal(err)
	}
	in1, err := f.store.CreateInbound(model.Inbound{NodeID: n1.ID, KernelType: "singbox", Name: "HK", Protocol: "vless", Port: 443, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	in2, err := f.store.CreateInbound(model.Inbound{NodeID: n2.ID, KernelType: "singbox", Name: "JP", Protocol: "vless", Port: 443, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	u, err := f.store.CreateUser(model.User{
		Username:     "pooled_rider",
		Enabled:      true,
		TrafficLimit: 200 << 30,
		ResetDay:     1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.srv.ConfirmRuntimeForTest(n1.ID, "singbox"); err != nil {
		t.Fatal(err)
	}
	if err := f.srv.ConfirmRuntimeForTest(n2.ID, "singbox"); err != nil {
		t.Fatal(err)
	}

	// Book traffic on both nodes so traffic_hourly and user counters are populated.
	if _, err := f.store.BookTraffic(n1.ID, []p.TrafficReportPayload{
		{UserID: u.ID, UserIdentifier: u.Username, InboundTag: "in-1", Upload: 1000, Download: 5000, CollectedAt: now.UnixNano()},
	}, now); err != nil {
		t.Fatal(err)
	}
	_ = in1
	_ = in2
	if _, err := f.store.BookTraffic(n2.ID, []p.TrafficReportPayload{
		{UserID: u.ID, UserIdentifier: u.Username, InboundTag: "in-2", Upload: 500, Download: 1500, CollectedAt: now.UnixNano()},
	}, now); err != nil {
		t.Fatal(err)
	}

	// Set traffic_retention_days smaller than current month window (or 1 day) to verify partial-window flag when cycle > 1d.
	settings, err := f.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	settings.TrafficRetentionDays = 1
	// Force user's LastResetAt to 10 days ago so retention_days=1 is strictly narrower than cycle.
	tenDaysAgo := now.AddDate(0, 0, -10)
	if _, err := f.store.DB.Exec(`UPDATE users SET reset_day=0, last_reset_at=? WHERE id=?`, tenDaysAgo, u.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetManyWithProbeChanges(settings, nil); err != nil {
		t.Fatal(err)
	}
	f.srv.setSettingsCache(settings)

	var portal struct {
		NodeUsage portalNodeUsage `json:"node_usage"`
		Endpoints []struct {
			NodeName          string  `json:"node_name"`
			TrafficMultiplier float64 `json:"traffic_multiplier"`
		} `json:"endpoints"`
	}
	f.do("GET", "/api/public/sub/"+u.SubToken, "", nil, 200, &portal)

	if !portal.NodeUsage.IsPartialWindow || portal.NodeUsage.RetentionDays != 1 {
		t.Fatalf("expected is_partial_window=true retention_days=1, got %+v", portal.NodeUsage)
	}
	if len(portal.NodeUsage.Items) != 2 {
		t.Fatalf("expected 2 node_usage items, got %+v", portal.NodeUsage.Items)
	}
	// n1: (1000 + 5000) * 1.5 = 9000 > n2: 2000
	if portal.NodeUsage.Items[0].NodeName != "香港 BGP" || portal.NodeUsage.Items[0].TrafficUsed != 9000 || portal.NodeUsage.Items[0].TrafficMultiplier != 1.5 {
		t.Fatalf("unexpected top node usage: %+v", portal.NodeUsage.Items[0])
	}
	if portal.NodeUsage.Items[1].NodeName != "东京 IIJ" || portal.NodeUsage.Items[1].TrafficUsed != 2000 {
		t.Fatalf("unexpected second node usage: %+v", portal.NodeUsage.Items[1])
	}
	foundHKMult := false
	for _, ep := range portal.Endpoints {
		if ep.NodeName == "香港 BGP" && ep.TrafficMultiplier == 1.5 {
			foundHKMult = true
		}
	}
	if !foundHKMult {
		t.Fatalf("expected 香港 BGP endpoint to carry traffic_multiplier=1.5, got %+v", portal.Endpoints)
	}

	// Verify rider /me also displays shared-pool per-host consumption breakdown.
	if _, err := f.store.UpsertRiderBinding(model.RiderBinding{
		UserID: u.ID, Channel: "telegram", ExternalID: "889900", ExternalHandle: "@pooled_tg",
	}); err != nil {
		t.Fatal(err)
	}
	settings.FeatureTGRiderBind = true
	meReply, handled := f.srv.handleRiderTelegramCommand(settings, "889900", "@pooled_tg", "/me", "")
	if !handled {
		t.Fatal("expected pooled /me to be handled")
	}
	for _, want := range []string{"近 1 天主机消耗", "香港 BGP (1.5x)", "东京 IIJ"} {
		if !strings.Contains(meReply, want) {
			t.Fatalf("pooled /me missing %q:\n%s", want, meReply)
		}
	}
}

func TestTelegramMeAndAdminUserIncludeNodeQuotas(t *testing.T) {
	f := setupWhitebox(t)
	now := time.Now().UTC()

	n1, err := f.store.CreateNode(model.Node{Name: "香港 BGP-01", Host: "198.51.100.31", Enabled: true, ResetDay: 1})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := f.store.CreateNode(model.Node{Name: "东京 IIJ-02", Host: "198.51.100.32", Enabled: true, ResetDay: 15})
	if err != nil {
		t.Fatal(err)
	}
	u, err := f.store.CreateUser(model.User{Username: "tg_split_rider", Enabled: true, PersonalAccessDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	en := true
	exp := now.Add(20 * 24 * time.Hour).Unix()
	if _, err := f.store.UpsertUserNodeQuota(u.ID, n1.ID, db.NodeQuotaInput{
		NodeID: n1.ID, Enabled: &en, TrafficLimit: 100 << 30, ResetDay: 1, ExpireAt: exp,
	}, model.UserActivityLog{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.UpsertUserNodeQuota(u.ID, n2.ID, db.NodeQuotaInput{
		NodeID: n2.ID, Enabled: &en, TrafficLimit: 100 << 30, ResetDay: 15, ExpireAt: exp,
	}, model.UserActivityLog{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DB.Exec(`UPDATE user_node_quotas SET traffic_used=? WHERE user_id=? AND node_id=?`, int64(100<<30), u.ID, n1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DB.Exec(`UPDATE user_node_quotas SET traffic_used=? WHERE user_id=? AND node_id=?`, int64(25<<30), u.ID, n2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.UpsertRiderBinding(model.RiderBinding{
		UserID: u.ID, Channel: "telegram", ExternalID: "556677", ExternalHandle: "@split_tg",
	}); err != nil {
		t.Fatal(err)
	}

	settings, err := f.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	settings.FeatureTGRiderBind = true
	settings.Telegram.Enabled = true
	settings.Telegram.BotToken = "123:ABC"

	meReply, handled := f.srv.handleRiderTelegramCommand(settings, "556677", "@split_tg", "/me", "")
	if !handled {
		t.Fatal("expected /me to be handled")
	}
	for _, want := range []string{"分机配额", "香港 BGP-01", "已用尽", "东京 IIJ-02", "15日重置"} {
		if !strings.Contains(meReply, want) {
			t.Fatalf("/me missing %q:\n%s", want, meReply)
		}
	}

	admin := &telegramAdmin{id: "1", bot: settings.Telegram, epoch: f.srv.restoreEpoch.Load()}
	userReply, ok := f.srv.handleTelegramCommand(context.Background(), "/user", u.Username, admin)
	if !ok {
		t.Fatal("expected /user to succeed")
	}
	for _, want := range []string{"分机配额", "香港 BGP-01", "已用尽", "东京 IIJ-02"} {
		if !strings.Contains(userReply, want) {
			t.Fatalf("/user missing %q:\n%s", want, userReply)
		}
	}
}
