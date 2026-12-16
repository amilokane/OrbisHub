package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/orbishub/orbishub/internal/agent"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/sub"
)

type whiteboxFixture struct {
	t      *testing.T
	dir    string
	store  *db.Store
	srv    *Server
	ts     *httptest.Server
	token  string
	client *http.Client
}

func setupWhitebox(t *testing.T) *whiteboxFixture {
	t.Helper()
	dir := t.TempDir()
	store, err := db.Open(filepath.Join(dir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.HubConfig{
		DataDir:   dir,
		AdminUser: "admin",
		AdminPass: "super-secret-pass",
		JWTSecret: "whitebox-jwt-secret",
	}
	if _, err := BootstrapAdmin(cfg, store); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(cfg, store, fstest.MapFS{"index.html": {Data: []byte("SPA")}})
	ts := httptest.NewServer(srv)
	t.Cleanup(func() {
		ts.Close()
		srv.Close()
		store.Close()
	})
	f := &whiteboxFixture{
		t:      t,
		dir:    dir,
		store:  store,
		srv:    srv,
		ts:     ts,
		client: ts.Client(),
	}
	f.client.Timeout = 10 * time.Second
	var loginRes struct {
		Token string `json:"token"`
	}
	f.do("POST", "/api/auth/login", `{"username":"admin","password":"super-secret-pass"}`, nil, 200, &loginRes)
	f.token = loginRes.Token
	return f
}

func (f *whiteboxFixture) do(method, path, body string, headers map[string]string, wantStatus int, out any) []byte {
	f.t.Helper()
	req, err := http.NewRequest(method, f.ts.URL+path, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	if f.token != "" {
		req.Header.Set("Authorization", "Bearer "+f.token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	if resp.StatusCode != wantStatus {
		f.t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, resp.StatusCode, wantStatus, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			f.t.Fatalf("%s %s: decode %s: %v", method, path, raw, err)
		}
	}
	return raw
}

func TestKernelPreviewRedactAndSyncStatus(t *testing.T) {
	f := setupWhitebox(t)
	node, err := f.store.CreateNode(model.Node{Name: "jp-tokyo", Host: "203.0.113.10", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.store.CreateInbound(model.Inbound{
		NodeID: node.ID, Name: "vless-main", KernelType: "xray", Protocol: "vless",
		Port: 443, Listen: "0.0.0.0", Enabled: true,
		ConfigJSON: `{"default_uuid":"c74b1764-84dc-4ed6-9cf1-7b51fd010e01"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	user, err := f.store.CreateUser(model.User{Username: "alice", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	var redacted map[string]string
	f.do("GET", fmt.Sprintf("/api/nodes/%d/kernels/xray/preview?redact=1", node.ID), "", nil, 200, &redacted)
	if redacted["redacted"] != "1" || redacted["sync_status"] != "not_synced" {
		t.Fatalf("unexpected redacted meta: %+v", redacted)
	}
	if strings.Contains(redacted["config"], user.UUID) {
		t.Fatalf("expected user UUID to be redacted in preview config")
	}
	if !strings.Contains(redacted["config"], "***redacted***") {
		t.Fatalf("expected ***redacted*** placeholder in config: %s", redacted["config"])
	}

	var rawPreview map[string]string
	f.do("GET", fmt.Sprintf("/api/nodes/%d/kernels/xray/preview?redact=0", node.ID), "", nil, 200, &rawPreview)
	if rawPreview["redacted"] != "0" || !strings.Contains(rawPreview["config"], user.UUID) {
		t.Fatalf("expected unredacted preview to contain user UUID: %+v", rawPreview)
	}
}

func TestTemplatePreviewAndSubFormats(t *testing.T) {
	f := setupWhitebox(t)
	n1, _ := f.store.CreateNode(model.Node{Name: "🇭🇰 HK-01", Host: "198.51.100.1", Enabled: true})
	n2, _ := f.store.CreateNode(model.Node{Name: "🇯🇵 JP-Tokyo", Host: "198.51.100.2", Enabled: true})
	_, _ = f.store.CreateInbound(model.Inbound{
		NodeID: n1.ID, Name: "HK-VMess", KernelType: "singbox", Protocol: "vmess", Port: 8388, Enabled: true, ConfigJSON: `{}`,
	})
	_, _ = f.store.CreateInbound(model.Inbound{
		NodeID: n2.ID, Name: "JP-VMess", KernelType: "singbox", Protocol: "vmess", Port: 8389, Enabled: true, ConfigJSON: `{}`,
	})
	u, _ := f.store.CreateUser(model.User{Username: "bob", Enabled: true})

	// Enable auto-region groups and test template preview across all 5 structured formats.
	f.do("PUT", "/api/settings", `{"sub_auto_region_groups":true}`, nil, 200, nil)

	for _, tc := range []struct {
		format   string
		content  string
		contains string
	}{
		{"mihomo", "", "香港"},
		{"singbox", "", "🇯🇵 日本"},
		{"egern", "mode: rule\n", "HK-VMess"},
		{"surge", "[Proxy]\n{{PROXIES}}\n[Proxy Group]\nProxy = select, {{PROXY_NAMES}}\n", "JP-VMess"},
		{"loon", "[Proxy]\n{{PROXIES}}\n[Proxy Group]\nProxy = select, {{PROXY_NAMES}}\n", "HK-VMess"},
	} {
		payload, _ := json.Marshal(map[string]any{
			"format":  tc.format,
			"content": tc.content,
			"user_id": u.ID,
		})
		var res struct {
			Format        string `json:"format"`
			EndpointCount int    `json:"endpoint_count"`
			Rendered      string `json:"rendered"`
		}
		f.do("POST", "/api/templates/preview", string(payload), nil, 200, &res)
		if res.EndpointCount != 2 || !strings.Contains(res.Rendered, tc.contains) || strings.Contains(res.Rendered, "[Proxy]\n[Proxy]") {
			t.Fatalf("format %s preview failed (count=%d, want %q):\n%s", tc.format, res.EndpointCount, tc.contains, res.Rendered)
		}
	}

	// Create a Surge custom template and bind it to user's policy.template_ids.
	var tpl model.SubTemplate
	f.do("POST", "/api/templates", `{"name":"Custom Surge","format":"surge","content":"# CUSTOM-SURGE\n[Proxy]\n{{PROXIES}}\n","is_default":false}`, nil, 201, &tpl)
	f.do("PUT", fmt.Sprintf("/api/users/%d", u.ID), fmt.Sprintf(`{"policy":{"mode":"all","template_ids":{"surge":%d}}}`, tpl.ID), nil, 200, nil)

	rawSub := string(f.do("GET", "/sub/"+u.SubToken+"?format=surge", "", nil, 200, nil))
	if !strings.Contains(rawSub, "# CUSTOM-SURGE") {
		t.Fatalf("expected user-bound Surge template in output:\n%s", rawSub)
	}
}

func TestEncryptedBackupAndScheduledDelivery(t *testing.T) {
	f := setupWhitebox(t)
	_, _ = f.store.CreateNode(model.Node{Name: "backup-node", Host: "203.0.113.50", Enabled: true})

	// 1. Export encrypted backup via header.
	encBytes := f.do("GET", "/api/backup/export", "", map[string]string{"X-Backup-Passphrase": "vault-pass-123"}, 200, nil)
	if !strings.Contains(string(encBytes), "orbishub-backup-encrypted") {
		t.Fatalf("expected encrypted envelope, got: %s", encBytes[:min(len(encBytes), 200)])
	}

	// 2. Restore with wrong passphrase fails with 400.
	f.do("POST", "/api/backup/restore", string(encBytes), map[string]string{"X-Backup-Passphrase": "wrong-pass"}, 400, nil)

	// 3. Restore with correct passphrase succeeds.
	f.do("POST", "/api/backup/restore", string(encBytes), map[string]string{"X-Backup-Passphrase": "vault-pass-123"}, 200, nil)

	// 4. Mock Telegram sendDocument and WebDAV PUT endpoints for scheduled backup delivery.
	var mu sync.Mutex
	var tgDocs int
	var davPuts []string
	mockRemote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/sendDocument"):
			tgDocs++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/dav/"):
			davPuts = append(davPuts, r.URL.Path)
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockRemote.Close()
	f.srv.SetNotificationClient(mockRemote.Client())

	cfgPayload, _ := json.Marshal(map[string]any{
		"telegram": map[string]any{
			"enabled":   true,
			"bot_token": "12345:fake-token",
			"chat_id":   "999999",
			"api_base":  mockRemote.URL,
		},
		"backup_schedule": map[string]any{
			"enabled":         true,
			"interval":        "daily",
			"retention":       2,
			"passphrase":      "auto-vault-pass",
			"target_local":    true,
			"target_telegram": true,
			"target_webdav":   true,
			"webdav_url":      mockRemote.URL + "/dav/",
			"webdav_username": "davuser",
			"webdav_password": "davpassword",
		},
	})
	f.do("PUT", "/api/settings", string(cfgPayload), nil, 200, nil)

	var runRes struct {
		Status    string   `json:"status"`
		Filename  string   `json:"filename"`
		Encrypted bool     `json:"encrypted"`
		Delivered []string `json:"delivered"`
	}
	f.do("POST", "/api/backup/run", "", nil, 200, &runRes)
	if runRes.Status != "ok" || !runRes.Encrypted || len(runRes.Delivered) != 3 {
		t.Fatalf("unexpected run result: %+v", runRes)
	}

	mu.Lock()
	gotTG, gotDAV := tgDocs, len(davPuts)
	mu.Unlock()
	if gotTG != 1 || gotDAV != 1 {
		t.Fatalf("expected 1 TG doc and 1 WebDAV PUT, got tg=%d dav=%d", gotTG, gotDAV)
	}

	// Verify snapshots list + download + retention pruning.
	// Seed 2 older dummy files to confirm retention=2 prunes down to 2 files.
	bdir := f.srv.backupsDir()
	_ = os.WriteFile(filepath.Join(bdir, "orbishub-backup-20200101-000001.json"), []byte("{}"), 0600)
	_ = os.WriteFile(filepath.Join(bdir, "orbishub-backup-20200101-000002.json"), []byte("{}"), 0600)
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(filepath.Join(bdir, "orbishub-backup-20200101-000001.json"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(bdir, "orbishub-backup-20200101-000002.json"), oldTime.Add(time.Hour), oldTime.Add(time.Hour))
	f.srv.pruneLocalBackups(bdir, 2)

	var snaps []model.BackupSnapshot
	f.do("GET", "/api/backup/snapshots", "", nil, 200, &snaps)
	if len(snaps) != 2 {
		t.Fatalf("expected 2 retained snapshots, got %d: %+v", len(snaps), snaps)
	}
	dl := f.do("GET", "/api/backup/snapshots/"+runRes.Filename, "", nil, 200, nil)
	if !bytes.Contains(dl, []byte("orbishub-backup-encrypted")) {
		t.Fatal("downloaded snapshot should be encrypted")
	}
}

func TestConcurrentIPGuardAndUnsuspend(t *testing.T) {
	// Unit-test IP normalization (IPv4, IPv6 /64 collapse, private exclusion).
	if got := NormalizeSourceIP("198.51.100.7"); got != "198.51.100.7" {
		t.Fatalf("ipv4 normalize = %q", got)
	}
	if got := NormalizeSourceIP("2001:db8:abcd:0012::1"); got != NormalizeSourceIP("2001:db8:abcd:0012:ffff::99") {
		t.Fatalf("ipv6 /64 should collapse to same prefix: %q", got)
	}
	if got := NormalizeSourceIP("127.0.0.1"); got != "" {
		t.Fatalf("private IP should be excluded, got %q", got)
	}
	if got := NormalizeSourceIP("10.0.0.5"); got != "" {
		t.Fatalf("RFC1918 IP should be excluded, got %q", got)
	}

	f := setupWhitebox(t)
	node, _ := f.store.CreateNode(model.Node{Name: "guard-node", Host: "203.0.113.88", Enabled: true})
	u, err := f.store.CreateUser(model.User{
		Username: "guarded",
		Enabled:  true,
		Policy: model.AccessPolicy{
			Mode:           "all",
			MaxOnlineIPs:   2,
			IPBurstAction:  "temp_suspend",
			IPBurstMinutes: 30,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().Unix()
	// Send 2 distinct public IPs + managed host IP (should be excluded) + 2 IPv6 in same /64 -> total = 3 > limit 2.
	f.srv.processIPGuardBatch(node.ID, []db.AccessLogInsert{
		{UserID: u.ID, SourceIP: "198.51.100.1", OccurredAt: now},
		{UserID: u.ID, SourceIP: "198.51.100.2", OccurredAt: now},
		{UserID: u.ID, SourceIP: "203.0.113.88", OccurredAt: now}, // managed host IP -> excluded
		{UserID: u.ID, SourceIP: "2001:db8:1:2::11", OccurredAt: now},
		{UserID: u.ID, SourceIP: "2001:db8:1:2::22", OccurredAt: now}, // same /64 -> 1 entry
	})

	updated, err := f.store.GetUser(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Status(now) != "suspended" || updated.SuspendedUntil <= now {
		t.Fatalf("expected user to be temp_suspended, got status=%s until=%d", updated.Status(now), updated.SuspendedUntil)
	}
	// Verify sub_token was NOT rotated during temp_suspend.
	if updated.SubToken != u.SubToken {
		t.Fatal("temp_suspend must not rotate sub_token")
	}

	// Verify /online-ips reports 3 normalized active entries.
	var ipsResp struct {
		OnlineIPs []model.OnlineIPEntry `json:"online_ips"`
	}
	f.do("GET", fmt.Sprintf("/api/users/%d/online-ips", u.ID), "", nil, 200, &ipsResp)
	if len(ipsResp.OnlineIPs) != 3 {
		t.Fatalf("expected 3 normalized online IPs, got %d: %+v", len(ipsResp.OnlineIPs), ipsResp.OnlineIPs)
	}

	// Lift suspension via API.
	var unsuspended model.User
	f.do("POST", fmt.Sprintf("/api/users/%d/unsuspend", u.ID), "", nil, 200, &unsuspended)
	if unsuspended.Status(now) != "active" || unsuspended.SuspendedUntil != 0 {
		t.Fatalf("expected active after unsuspend: %+v", unsuspended)
	}

	// Also verify ClearExpiredSuspensions clears past suspensions.
	_ = f.store.SetUserSuspendedUntil(u.ID, now-10)
	cleared, err := f.store.ClearExpiredSuspensions(now)
	if err != nil || len(cleared) != 1 || cleared[0] != u.ID {
		t.Fatalf("ClearExpiredSuspensions = %v, %v", cleared, err)
	}
}

func TestPortForwardRelayFailoverAndProbe(t *testing.T) {
	f := setupWhitebox(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	exitPort := ln.Addr().(*net.TCPAddr).Port

	entryNode, _ := f.store.CreateNode(model.Node{Name: "cn-entry", Host: "198.51.100.20", Enabled: true})
	exitNode, _ := f.store.CreateNode(model.Node{Name: "jp-exit", Host: "127.0.0.1", Enabled: true})
	entryIn, _ := f.store.CreateInbound(model.Inbound{
		NodeID: entryNode.ID, Name: "entry-sb", KernelType: "singbox", Protocol: "vless", Port: 443, Enabled: true, ConfigJSON: `{}`,
	})
	entryXray, _ := f.store.CreateInbound(model.Inbound{
		NodeID: entryNode.ID, Name: "entry-xr", KernelType: "xray", Protocol: "vless", Port: 8443, Enabled: true, ConfigJSON: `{}`,
	})
	exitIn, _ := f.store.CreateInbound(model.Inbound{
		NodeID: exitNode.ID, Name: "exit-main", KernelType: "singbox", Protocol: "vless", Port: exitPort, Enabled: true, ConfigJSON: `{}`,
	})
	u, _ := f.store.CreateUser(model.User{Username: "relayuser", Enabled: true})

	// Create sing-box and xray port_forward relays.
	var rSB, rXR model.Relay
	f.do("POST", "/api/relays", fmt.Sprintf(`{"name":"L4-SB","mode":"port_forward","entry_inbound_id":%d,"listen_port":10080,"exit_type":"inbound","exit_inbound_id":%d,"enabled":true}`, entryIn.ID, exitIn.ID), nil, 201, &rSB)
	f.do("POST", "/api/relays", fmt.Sprintf(`{"name":"L4-XR","mode":"port_forward","entry_inbound_id":%d,"listen_port":10081,"exit_type":"inbound","exit_inbound_id":%d,"enabled":true}`, entryXray.ID, exitIn.ID), nil, 201, &rXR)

	// Verify rendered sing-box config has direct inbound on 10080.
	var sbPrev map[string]string
	f.do("GET", fmt.Sprintf("/api/nodes/%d/kernels/singbox/preview?redact=0", entryNode.ID), "", nil, 200, &sbPrev)
	if !strings.Contains(sbPrev["config"], `"type": "direct"`) || !strings.Contains(sbPrev["config"], `"listen_port": 10080`) {
		t.Fatalf("expected sing-box direct port_forward inbound in:\n%s", sbPrev["config"])
	}

	// Verify rendered xray config has dokodemo-door inbound on 10081.
	var xrPrev map[string]string
	f.do("GET", fmt.Sprintf("/api/nodes/%d/kernels/xray/preview?redact=0", entryNode.ID), "", nil, 200, &xrPrev)
	if !strings.Contains(xrPrev["config"], `"protocol": "dokodemo-door"`) || !strings.Contains(xrPrev["config"], `"port": 10081`) {
		t.Fatalf("expected xray dokodemo-door port_forward inbound in:\n%s", xrPrev["config"])
	}

	// Verify subscription export rewrites port_forward endpoint to entry host + listen_port (standalone, no dialer_proxy).
	eps, err := f.srv.endpoints(u, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	foundPF := false
	for _, ep := range eps {
		if ep.Name == "L4-SB" && ep.Host == entryNode.Host && ep.Port == 10080 && ep.DialerProxy == "" {
			foundPF = true
		}
	}
	if !foundPF {
		t.Fatalf("port_forward endpoint missing or misconfigured in subscription: %+v", eps)
	}
	// Check sub.RenderWithOptions produces valid URI line for port_forward.
	uriOut, count, err := sub.RenderWithOptions("uri", eps, "", sub.RenderOptions{})
	if err != nil || count == 0 || !strings.Contains(string(uriOut), "198.51.100.20:10080") {
		t.Fatalf("URI output missing port_forward endpoint: err=%v count=%d out=%s", err, count, uriOut)
	}

	// Connect a mock Agent for entryNode and verify POST /api/relays/{id}/probe against local TCP listener.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	ag := agent.Client{
		AllowLocalProbe: true,
		Config:          config.AgentConfig{HubURL: f.ts.URL, NodeToken: entryNode.Token, HeartbeatInterval: 200 * time.Millisecond},
		Handler: func(ctx context.Context, env p.Envelope) (p.Envelope, error) {
			return p.NewEnvelope(p.CommandAck, env.RequestID, p.CommandAckPayload{OK: true})
		},
	}
	go func() { defer close(done); _ = ag.Run(ctx) }()
	defer func() { cancel(); <-done }()

	agentReady := func() bool {
		f.srv.WS.mu.Lock()
		defer f.srv.WS.mu.Unlock()
		q := f.srv.WS.peers[entryNode.ID]
		return q != nil && q.hello && !q.stopping
	}
	deadline := time.Now().Add(4 * time.Second)
	for !agentReady() && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if !agentReady() {
		t.Fatal("mock agent failed to complete hello handshake")
	}
	var probeRes struct {
		OK         bool    `json:"ok"`
		LatencyMs  int64   `json:"latency_ms"`
		LossPct    float64 `json:"loss_pct"`
		TargetPort int     `json:"target_port"`
	}
	f.do("POST", fmt.Sprintf("/api/relays/%d/probe", rSB.ID), "", nil, 200, &probeRes)
	if !probeRes.OK || probeRes.LossPct != 0 || probeRes.TargetPort != exitPort {
		t.Fatalf("unexpected relay probe result: %+v", probeRes)
	}
}

func TestPolicyGroupsCRUDAndApply(t *testing.T) {
	f := setupWhitebox(t)
	var pg model.PolicyGroup
	f.do("POST", "/api/policy-groups", `{"name":"VIP Plan","description":"Fast lane","traffic_limit":107374182400,"reset_day":5,"policy":{"mode":"all","max_online_ips":3,"ip_burst_action":"alert_only"}}`, nil, 201, &pg)
	if pg.ID == 0 || pg.Name != "VIP Plan" {
		t.Fatalf("unexpected group: %+v", pg)
	}

	// Create user referencing policy group without explicit limit -> inherits defaults.
	var member model.User
	f.do("POST", "/api/users", fmt.Sprintf(`{"username":"vip1","enabled":true,"policy_group_id":%d}`, pg.ID), nil, 201, &member)
	if member.TrafficLimit != 107374182400 || member.ResetDay != 5 || member.Policy.MaxOnlineIPs != 3 {
		t.Fatalf("user did not inherit policy group defaults: %+v", member)
	}

	// Update group quota and apply policy only first, then include_quota=true.
	f.do("PUT", fmt.Sprintf("/api/policy-groups/%d", pg.ID), `{"name":"VIP Plan","description":"Upgraded","traffic_limit":214748364800,"reset_day":10,"policy":{"mode":"all","max_online_ips":5,"ip_burst_action":"temp_suspend","ip_burst_minutes":30}}`, nil, 200, &pg)
	var applyRes struct {
		Updated int `json:"updated"`
	}
	f.do("POST", fmt.Sprintf("/api/policy-groups/%d/apply", pg.ID), `{"include_quota":false}`, nil, 200, &applyRes)
	if applyRes.Updated != 1 {
		t.Fatalf("expected 1 updated member, got %d", applyRes.Updated)
	}
	refreshed, _ := f.store.GetUser(member.ID)
	if refreshed.Policy.MaxOnlineIPs != 5 || refreshed.TrafficLimit != 107374182400 {
		t.Fatalf("policy-only apply mismatch: %+v", refreshed)
	}
	f.do("POST", fmt.Sprintf("/api/policy-groups/%d/apply", pg.ID), `{"include_quota":true}`, nil, 200, &applyRes)
	refreshed, _ = f.store.GetUser(member.ID)
	if refreshed.TrafficLimit != 214748364800 || refreshed.ResetDay != 10 || refreshed.Policy.MaxOnlineIPs != 5 {
		t.Fatalf("member was not updated by include_quota apply: %+v", refreshed)
	}
}

func TestAdminRevokeSessions(t *testing.T) {
	f := setupWhitebox(t)
	oldToken := f.token
	var res struct {
		Status         string `json:"status"`
		Token          string `json:"token"`
		SessionVersion int64  `json:"session_version"`
	}
	f.do("POST", "/api/auth/revoke-sessions", "", nil, 200, &res)
	if res.Token == "" || res.Token == oldToken || res.SessionVersion < 1 {
		t.Fatalf("unexpected revoke response: %+v", res)
	}

	// Old token must now be rejected with 401.
	f.token = oldToken
	f.do("GET", "/api/auth/me", "", nil, 401, nil)

	// New token must remain accepted.
	f.token = res.Token
	f.do("GET", "/api/auth/me", "", nil, 200, nil)
}

func TestTelegramBotCommands(t *testing.T) {
	f := setupWhitebox(t)
	_, _ = f.store.CreateNode(model.Node{Name: "bot-node", Host: "198.51.100.3", Enabled: true})
	u, _ := f.store.CreateUser(model.User{Username: "charlie", Enabled: true})
	_ = f.store.SetUserSuspendedUntil(u.ID, time.Now().Add(time.Hour).Unix())
	settings, _ := f.store.GetAll()

	if out := f.srv.handleTelegramCommand(context.Background(), settings, "/help"); !strings.Contains(out, "/status") {
		t.Fatalf("unexpected /help reply: %s", out)
	}
	if out := f.srv.handleTelegramCommand(context.Background(), settings, "/status"); !strings.Contains(out, "主机在线") {
		t.Fatalf("unexpected /status reply: %s", out)
	}
	if out := f.srv.handleTelegramCommand(context.Background(), settings, "/nodes"); !strings.Contains(out, "bot-node") {
		t.Fatalf("unexpected /nodes reply: %s", out)
	}
	if out := f.srv.handleTelegramCommand(context.Background(), settings, "/user charlie"); !strings.Contains(out, "charlie") {
		t.Fatalf("unexpected /user reply: %s", out)
	}
	if out := f.srv.handleTelegramCommand(context.Background(), settings, "/reset charlie"); !strings.Contains(out, "已重置") {
		t.Fatalf("unexpected /reset reply: %s", out)
	}
	after, _ := f.store.GetUser(u.ID)
	if after.SuspendedUntil != 0 {
		t.Fatal("/reset should also lift temp suspension")
	}
	if out := f.srv.handleTelegramCommand(context.Background(), settings, "/backup"); !strings.Contains(out, "备份已完成") {
		t.Fatalf("unexpected /backup reply: %s", out)
	}
}

func TestPorkbunAndDESECDDNS(t *testing.T) {
	var gotPBPath, gotDESECPath, gotDESECAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/pb/"):
			gotPBPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"SUCCESS"}`))
		case strings.HasPrefix(r.URL.Path, "/desec/"):
			gotDESECPath = r.URL.Path
			gotDESECAuth = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := upsertPorkbunRecord(context.Background(), srv.Client(), srv.URL+"/pb", "pk_1", "sk_1", "home.example.com", "A", "203.0.113.9"); err != nil {
		t.Fatalf("porkbun upsert failed: %v", err)
	}
	if gotPBPath != "/pb/editByNameType/example.com/A/home" {
		t.Fatalf("unexpected porkbun path: %s", gotPBPath)
	}

	if err := upsertDESECRecord(context.Background(), srv.Client(), srv.URL+"/desec", "desec-secret", "home.example.com", "AAAA", "2001:db8::9"); err != nil {
		t.Fatalf("desec upsert failed: %v", err)
	}
	if gotDESECPath != "/desec/example.com/rrsets/" || gotDESECAuth != "Token desec-secret" {
		t.Fatalf("unexpected desec request: path=%s auth=%s", gotDESECPath, gotDESECAuth)
	}
}

func TestPortalEnhancementsAndSelfTokenReset(t *testing.T) {
	f := setupWhitebox(t)
	u, _ := f.store.CreateUser(model.User{Username: "portaluser", Enabled: true})

	f.do("PUT", "/api/settings", `{"portal_announcement":"Maintenance Sunday 03:00 UTC","portal_allow_token_reset":true}`, nil, 200, nil)

	var portal struct {
		Announcement    string               `json:"announcement"`
		AllowTokenReset bool                 `json:"allow_token_reset"`
		DailyTraffic    []portalDailyTraffic `json:"daily_traffic"`
	}
	f.do("GET", "/api/public/sub/"+u.SubToken, "", nil, 200, &portal)
	if portal.Announcement != "Maintenance Sunday 03:00 UTC" || !portal.AllowTokenReset || len(portal.DailyTraffic) != 7 {
		t.Fatalf("unexpected portal payload: %+v", portal)
	}

	var rotated struct {
		SubToken  string `json:"sub_token"`
		PortalURL string `json:"portal_url"`
	}
	f.do("POST", "/api/public/sub/"+u.SubToken+"/reset-token", "", nil, 200, &rotated)
	if rotated.SubToken == "" || rotated.SubToken == u.SubToken {
		t.Fatalf("expected rotated token, got: %+v", rotated)
	}

	// Old token 404, new token 200.
	f.do("GET", "/api/public/sub/"+u.SubToken, "", nil, 404, nil)
	f.do("GET", "/api/public/sub/"+rotated.SubToken, "", nil, 200, nil)
}
