package hub_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestNotificationPreviewAndHTMLDelivery(t *testing.T) {
	f := setup(t)
	f.request("GET", "/api/notifications/preview", "", 401, nil)
	f.login("first-password", 200)

	var previews []notify.PreviewItem
	f.request("GET", "/api/notifications/preview?quota_threshold_pct=90&latency_threshold_ms=250", "", 200, &previews)
	if len(previews) != 9 {
		t.Fatalf("expected 9 previews, got %d", len(previews))
	}
	foundQuota := false
	for _, item := range previews {
		if item.EventType == "quota_alert" {
			foundQuota = true
			if !strings.Contains(item.HTML, "90.0%") || !strings.Contains(item.HTML, "▸") || strings.Contains(item.HTML, "<blockquote>") {
				t.Fatalf("unexpected quota preview: %+v", item)
			}
		}
	}
	if !foundQuota {
		t.Fatal("missing quota_alert preview")
	}

	var sent struct {
		ParseMode string `json:"parse_mode"`
		Text      string `json:"text"`
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&sent)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer mock.Close()
	f.s.SetNotificationClient(mock.Client())
	f.request("POST", "/api/notifications/test", fmt.Sprintf(`{"bot_token":"123:tok","chat_id":"42","api_base":%q}`, mock.URL), 200, nil)
	if sent.ParseMode != "HTML" || !strings.Contains(sent.Text, "▸") || strings.Contains(sent.Text, "<blockquote>") || !strings.Contains(sent.Text, "OrbisHub") {
		t.Fatalf("expected HTML card delivery, got: %+v", sent)
	}
}

func TestUserActivityAndAccessLogsAPI(t *testing.T) {
	f := setup(t)
	f.request("GET", "/api/users/logs/activity", "", 401, nil)
	f.request("GET", "/api/users/logs/access", "", 401, nil)
	f.login("first-password", 200)

	// Create, update, toggle, batch renew, reset token, and pull subscription.
	var created model.User
	f.request("POST", "/api/users", `{"username":"alice","enabled":true,"expire_at":1,"traffic_limit":10737418240}`, 201, &created)
	f.request("PUT", fmt.Sprintf("/api/users/%d", created.ID), `{"enabled":false}`, 200, nil)
	f.request("PUT", fmt.Sprintf("/api/users/%d", created.ID), `{"enabled":true,"remark":"vip"}`, 200, nil)
	f.request("POST", "/api/users/batch", fmt.Sprintf(`{"ids":[%d],"action":"renew","term":"plus30"}`, created.ID), 200, nil)
	f.request("POST", fmt.Sprintf("/api/users/%d/reset-token", created.ID), "", 200, &created)

	// Pull subscription to produce a sub_pull_logs entry.
	req, _ := http.NewRequest("GET", f.url+"/sub/"+created.SubToken+"?format=uri", nil)
	req.Header.Set("User-Agent", "FlClash/0.8.0")
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("subscription pull returned %d", resp.StatusCode)
	}

	var actRes db.UserActivityLogResult
	f.request("GET", fmt.Sprintf("/api/users/logs/activity?user_id=%d&range=24h", created.ID), "", 200, &actRes)
	if actRes.Total < 6 || len(actRes.Items) < 6 {
		t.Fatalf("expected at least 6 activity items (admin+sub), got %+v", actRes)
	}
	seenActions := map[string]bool{}
	for _, item := range actRes.Items {
		seenActions[item.Category+":"+item.Action] = true
	}
	for _, want := range []string{"admin:create", "admin:disable", "admin:update", "admin:renew", "admin:reset_token", "sub:pull"} {
		if !seenActions[want] {
			t.Fatalf("missing activity %q in %+v", want, seenActions)
		}
	}

	// Category filter + summary + risk filter + CSV/JSON exports.
	if actRes.Summary == nil || actRes.Summary.Admin < 5 || actRes.Summary.Sub != 1 || actRes.Summary.Risk < 1 || len(actRes.Summary.Buckets) != 7 {
		t.Fatalf("unexpected activity summary: %+v", actRes.Summary)
	}
	var riskOnly db.UserActivityLogResult
	f.request("GET", fmt.Sprintf("/api/users/logs/activity?user_id=%d&category=risk", created.ID), "", 200, &riskOnly)
	if riskOnly.Total < 1 || len(riskOnly.Items) < 1 || riskOnly.Items[0].Action != "disable" {
		t.Fatalf("unexpected risk-only result: %+v", riskOnly)
	}
	var subOnly db.UserActivityLogResult
	f.request("GET", fmt.Sprintf("/api/users/logs/activity?user_id=%d&category=sub", created.ID), "", 200, &subOnly)
	if subOnly.Total != 1 || len(subOnly.Items) != 1 || subOnly.Items[0].Action != "pull" {
		t.Fatalf("unexpected sub-only result: %+v", subOnly)
	}
	actCSV := f.request("GET", "/api/users/logs/activity/export?format=csv", "", 200, nil)
	if !strings.Contains(actCSV, "time_utc,user_id,username,category,action") || !strings.Contains(actCSV, "alice") {
		t.Fatalf("unexpected activity CSV: %s", actCSV)
	}

	// Simulate an Agent sending an AccessLogBatch over WebSocket.
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"HK-01","host":"hk.example.com","enabled":true}`, 201, &node)
	var inbound model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		`{"kernel_type":"singbox","name":"VLESS-443","protocol":"vless","port":443,"enabled":true,"config_json":"{\"security\":\"none\"}"}`,
		201, &inbound)

	wsURL := "ws" + strings.TrimPrefix(f.url, "http") + "/ws/agent"
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": []string{"Bearer " + node.Token}})
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer ws.Close()
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{AgentVersion: "1.3.2", SupportsAccessLog: true})
	if err := ws.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	batch, _ := p.NewEnvelope(p.AccessLogBatch, "", p.AccessLogBatchPayload{
		Entries: []p.AccessLogEntry{
			{
				KernelType: "singbox",
				InboundTag: fmt.Sprintf("in-%d", inbound.ID),
				UserID:     created.ID,
				Protocol:   "vless",
				Network:    "tcp",
				SourceIP:   "198.51.100.77",
				TargetHost: "github.com",
				TargetPort: 443,
				Outbound:   "direct",
				HitCount:   3,
				OccurredAt: time.Now().Unix(),
			},
			{
				KernelType: "singbox",
				InboundTag: fmt.Sprintf("in-%d", inbound.ID),
				UserID:     created.ID,
				Protocol:   "vless",
				Network:    "udp",
				SourceIP:   "198.51.100.77",
				TargetHost: "dns.google",
				TargetPort: 53,
				Outbound:   "unlock-0",
				HitCount:   2,
				OccurredAt: time.Now().Unix(),
			},
		},
	})
	if err := ws.WriteJSON(batch); err != nil {
		t.Fatal(err)
	}

	var accRes db.UserAccessLogResult
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		f.request("GET", fmt.Sprintf("/api/users/logs/access?user_id=%d&range=1h", created.ID), "", 200, &accRes)
		if len(accRes.Items) == 2 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(accRes.Items) != 2 || accRes.TotalConnections != 5 || accRes.TCPConnections != 3 || accRes.UniqueTargets != 2 || accRes.UniqueSourceIPs != 1 || accRes.TopTarget != "github.com" {
		t.Fatalf("unexpected access logs result: %+v", accRes)
	}
	if accRes.OutboundSummary == nil || accRes.OutboundSummary.DirectRows != 1 || accRes.OutboundSummary.UnlockRows != 1 || accRes.OutboundSummary.DirectHits != 3 || accRes.OutboundSummary.UnlockHits != 2 {
		t.Fatalf("unexpected outbound summary: %+v", accRes.OutboundSummary)
	}
	var unlockOnly db.UserAccessLogResult
	f.request("GET", fmt.Sprintf("/api/users/logs/access?user_id=%d&outbound_group=unlock", created.ID), "", 200, &unlockOnly)
	if len(unlockOnly.Items) != 1 || unlockOnly.Items[0].Outbound != "unlock-0" {
		t.Fatalf("unexpected outbound_group filter result: %+v", unlockOnly)
	}
	if accRes.Items[0].NodeName != "HK-01" || accRes.Items[0].InboundName != "VLESS-443" || accRes.Items[0].Username != "alice" {
		t.Fatalf("expected resolved names in access log: %+v", accRes.Items[0])
	}

	// Network filter + cursor pagination + CSV/JSON exports.
	var udpOnly db.UserAccessLogResult
	f.request("GET", fmt.Sprintf("/api/users/logs/access?user_id=%d&network=udp", created.ID), "", 200, &udpOnly)
	if len(udpOnly.Items) != 1 || udpOnly.Items[0].TargetHost != "dns.google" {
		t.Fatalf("unexpected udp filter result: %+v", udpOnly)
	}
	var page1 db.UserAccessLogResult
	f.request("GET", fmt.Sprintf("/api/users/logs/access?user_id=%d&limit=1", created.ID), "", 200, &page1)
	if len(page1.Items) != 1 || !page1.HasMore {
		t.Fatalf("expected has_more on page 1: %+v", page1)
	}
	var page2 db.UserAccessLogResult
	f.request("GET", fmt.Sprintf("/api/users/logs/access?user_id=%d&limit=1&before_id=%d", created.ID, page1.Items[0].ID), "", 200, &page2)
	if len(page2.Items) != 1 || page2.Items[0].ID >= page1.Items[0].ID {
		t.Fatalf("unexpected page 2: %+v", page2)
	}
	accCSV := f.request("GET", "/api/users/logs/access/export?format=csv", "", 200, nil)
	if !strings.Contains(accCSV, "target_host,target_port,outbound,hit_count") || !strings.Contains(accCSV, "github.com") {
		t.Fatalf("unexpected access CSV: %s", accCSV)
	}
	var accJSON []model.UserAccessLog
	f.request("GET", "/api/users/logs/access/export?format=json", "", 200, &accJSON)
	if len(accJSON) != 2 {
		t.Fatalf("expected 2 JSON exported access rows, got %d", len(accJSON))
	}
}

func TestSubscriptionActivityCursorAndCompleteExport(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	u := saveOpsUser(t, f, model.User{Username: "reader", Enabled: true})
	if _, err := f.store.DB.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<2100)
 INSERT INTO user_activity_logs(user_id,category,action,created_at) SELECT ?,'sub','self_reset_token',100 FROM n`, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.DB.Exec(`INSERT INTO sub_pull_logs(user_id,client_ip,format,pulled_at) VALUES(?,'','uri',100)`, u.ID); err != nil {
		t.Fatal(err)
	}
	const path = "/api/users/logs/activity"
	const query = "?category=sub&range=all"
	seen := map[string]bool{}
	cursor := ""
	for {
		var page db.UserActivityLogResult
		f.request("GET", path+query+"&limit=197"+cursor, "", 200, &page)
		if len(page.Items) == 0 {
			t.Fatal("empty activity page")
		}
		for _, item := range page.Items {
			if seen[item.UID] {
				t.Fatalf("duplicate activity %s", item.UID)
			}
			seen[item.UID] = true
		}
		if !page.HasMore {
			break
		}
		last := page.Items[len(page.Items)-1]
		cursor = fmt.Sprintf("&before_uid=%s&before_time=%d", last.UID, last.CreatedAt)
	}
	if len(seen) != 2101 {
		t.Fatalf("missing activity: %d", len(seen))
	}
	var exported []model.UserActivityLog
	f.request("GET", path+"/export"+query+"&format=json&all=1", "", 200, &exported)
	if len(exported) != len(seen) {
		t.Fatalf("truncated export: %d", len(exported))
	}
}

func TestAccessBatchAcknowledgedAfterCommit(t *testing.T) {
	f := setup(t)
	n, err := f.store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	ws, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": {"Bearer " + n.Token}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if resp.Header.Get(p.AccessLogReceiptHeader) != "1" {
		t.Fatal("missing receipt capability")
	}
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{AgentVersion: "1.5.1", SupportsAccessLog: true})
	if err := ws.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	batch, err := p.NewEnvelope(p.AccessLogBatch, "retry", p.AccessLogBatchPayload{Entries: []p.AccessLogEntry{{UserIdentifier: "reader", TargetHost: "edge.example", KernelType: "singbox"}}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := ws.WriteJSON(batch); err != nil {
			t.Fatal(err)
		}
		if err := ws.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var reply p.Envelope
		for reply.Type != p.AccessLogCommitted {
			if err := ws.ReadJSON(&reply); err != nil {
				t.Fatal(err)
			}
		}
		var ack p.CommandAckPayload
		if reply.RequestID != batch.RequestID || json.Unmarshal(reply.Payload, &ack) != nil || !ack.OK {
			t.Fatalf("invalid receipt: %+v", reply)
		}
		var count int
		if err := f.store.DB.QueryRow("SELECT COUNT(*) FROM user_access_logs").Scan(&count); err != nil || count != 1 {
			t.Fatalf("receipt before commit or duplicate rows: %d %v", count, err)
		}
	}
}
