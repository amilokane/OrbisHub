package hub

import (
	"bytes"
	"context"
	"encoding/base64"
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
	"github.com/orbishub/orbishub/internal/crypto"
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
		DataDir:     dir,
		AdminUser:   "admin",
		CORSOrigins: []string{"https://admin.test"},
		AdminPass:   "super-secret-pass",
		JWTSecret:   "whitebox-jwt-secret",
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
	var settings model.SystemSettings
	f.do("PUT", "/api/settings", `{"backup_schedule":{"retention":2,"last_capacity":{"json_bytes":1}}}`, nil, 200, &settings)
	last := settings.BackupSchedule.LastCapacity
	if last.JSONBytes <= 1 || last.LargestTable == "" || last.LargestTableBytes <= 0 || !settings.BackupSchedule.TargetWebDAV {
		t.Fatalf("schedule edit lost target or overwrote measured capacity: %+v", last)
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
	unrelated := filepath.Join(bdir, "settings.json")
	if err := os.WriteFile(unrelated, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	f.srv.pruneLocalBackups(bdir, 2)

	if _, err := os.Stat(unrelated); err != nil {
		t.Fatal("unrelated file pruned", err)
	}
	var snaps []model.BackupSnapshot
	f.do("GET", "/api/backup/snapshots", "", nil, 200, &snaps)
	if len(snaps) != 2 {
		t.Fatalf("expected 2 retained snapshots, got %d: %+v", len(snaps), snaps)
	}
	dl := f.do("GET", "/api/backup/snapshots/"+runRes.Filename, "", nil, 200, nil)
	plain, _, err := crypto.DecryptBackup(dl, "auto-vault-pass")
	if err != nil || int64(len(plain)) != last.JSONBytes {
		t.Fatal("scheduled backup capacity must measure plaintext JSON", len(plain), last.JSONBytes, err)
	}
	if !bytes.Contains(dl, []byte("orbishub-backup-encrypted")) {
		t.Fatal("downloaded snapshot should be encrypted")
	}
	// A legacy schedule with no passphrase must still deliver the other targets.
	f.do("PUT", "/api/settings", `{"backup_schedule":{"clear_passphrase":true}}`, nil, 200, nil)
	failed := f.do("POST", "/api/backup/run", "", nil, 502, nil)
	mu.Lock()
	gotTG, gotDAV = tgDocs, len(davPuts)
	mu.Unlock()
	if gotTG != 1 || gotDAV != 2 || !bytes.Contains(failed, []byte("telegram: encrypted backup required")) || !bytes.Contains(failed, []byte("delivered to local, webdav")) {
		t.Fatalf("unsafe or missing delivery: telegram=%d, webdav=%d, %s", gotTG, gotDAV, failed)
	}
}

func TestScheduledBackupRetriesOnlyMissingTargets(t *testing.T) {
	f := setupWhitebox(t)
	f.do("PUT", "/api/settings", `{"backup_schedule":{"enabled":true,"interval":"weekly","target_local":true,"target_telegram":true}}`, nil, 200, nil)
	if _, err := f.srv.executeScheduledBackup(t.Context(), false, nil); err == nil {
		t.Fatal("expected Telegram failure")
	}
	settings, err := f.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	cfg := settings.BackupSchedule
	if cfg.LastRunAt == 0 || cfg.LastSuccessAt != 0 || cfg.NextRetryAt <= cfg.LastRunAt || cfg.RetryTargets != "telegram" {
		t.Fatalf("invalid retry state: %+v", cfg.BackupRunState)
	}
	if got, _ := backupTargets(cfg, false, cfg.NextRetryAt-1); len(got) != 0 {
		t.Fatal("retry started early", got)
	}
	if got, retry := backupTargets(cfg, false, cfg.NextRetryAt); !retry || strings.Join(got, ",") != "telegram" {
		t.Fatal("retry targets", got)
	}
	if got, retry := backupTargets(cfg, true, cfg.LastRunAt); retry || len(got) != 2 {
		t.Fatal("manual targets", got)
	}
	if got, retry := backupTargets(cfg, false, cfg.LastRunAt+7*86400); retry || len(got) != 2 {
		t.Fatal("next cycle", got)
	}
	f.srv.recordBackupRunStatus(f.srv.restoreEpoch.Load(), cfg, true, nil, "", cfg.LastCapacity)
	settings, err = f.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	recovered := settings.BackupSchedule
	if recovered.LastStatus != "ok" || recovered.LastSuccessAt == 0 || recovered.NextRetryAt != 0 || recovered.RetryTargets != "" || recovered.LastFullAttemptAt != cfg.LastFullAttemptAt {
		t.Fatalf("state after successful retry: %+v", recovered.BackupRunState)
	}
	if got, _ := backupTargets(recovered, false, cfg.NextRetryAt+1); len(got) != 0 {
		t.Fatalf("retried after recovery: %v", got)
	}
}

func TestBackupFileLimits(t *testing.T) {
	f := setupWhitebox(t)
	const pass = "边界测试🌟"
	plain := f.do("GET", "/api/backup/export", "", nil, 200, nil)
	small, err := crypto.EncryptBackup(plain, pass)
	if err != nil {
		t.Fatal(err)
	}
	overhead := len(small) - base64.StdEncoding.EncodedLen(len(plain)+16)
	for _, size := range []int{48 << 20, 50 << 20, 64 << 20} {
		outer := overhead + base64.StdEncoding.EncodedLen(size+16)
		if outer <= maxBackupBytes || outer > maxBackupFileBytes {
			t.Fatalf("%d bytes became %d", size, outer)
		}
	}
	oversize := httptest.NewRequest("POST", "/api/backup/restore", nil)
	oversize.ContentLength = maxBackupFileBytes + 1
	response := httptest.NewRecorder()
	f.srv.restoreBackup(response, oversize)
	if response.Code != 413 {
		t.Fatal(response.Code)
	}
	if testing.Short() {
		return
	}
	// Exercise actual encryption, chunked uploads and the restore handler using
	// insignificant JSON padding so the database stays small.
	for _, mib := range []int{48, 50, 64} {
		t.Run(fmt.Sprintf("%dMiB", mib), func(t *testing.T) {
			padded := bytes.Repeat([]byte(" "), mib<<20)
			copy(padded, plain)
			encrypted, err := crypto.EncryptBackup(padded, pass)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/api/backup/restore", bytes.NewReader(encrypted))
			req.ContentLength = -1
			req.Header.Set("X-Backup-Passphrase-Base64", base64.StdEncoding.EncodeToString([]byte(pass)))
			response := httptest.NewRecorder()
			f.srv.restoreBackup(response, req)
			if response.Code != 200 {
				t.Fatalf("restore failed: %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestLegacyBackupAndPolicyGroupRoundTrip(t *testing.T) {
	f := setupWhitebox(t)
	var group model.PolicyGroup
	f.do("POST", "/api/policy-groups", `{"name":"Large IDs","policy":{"mode":"all"}}`, nil, 201, &group)
	const largeID int64 = 1<<54 + 1
	if _, err := f.store.DB.Exec("UPDATE policy_groups SET id=? WHERE id=?", largeID, group.ID); err != nil {
		t.Fatal(err)
	}
	group.ID = largeID
	u, err := f.store.CreateUser(model.User{Username: "legacy", Enabled: true, PolicyGroupID: &group.ID})
	if err != nil {
		t.Fatal(err)
	}
	const export = "/api/backup/export"
	const restore = "/api/backup/restore"
	raw := f.do("GET", export, "", nil, 200, nil)
	if err := f.store.DeletePolicyGroup(largeID); err != nil {
		t.Fatal(err)
	}
	f.do("POST", restore, string(raw), nil, 200, nil)
	got, err := f.store.GetUser(u.ID)
	if err != nil || got.PolicyGroupID == nil || *got.PolicyGroupID != largeID {
		t.Fatal("group relationship lost precision", err)
	}
	var legacy db.Backup
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&legacy); err != nil {
		t.Fatal(err)
	}
	legacy.Format = "nodahub-backup"
	legacy.FormatRevision = 0
	legacy.SchemaVersion = 5
	legacy.Data.GroupMemberships = nil
	legacy.Data.EntitlementIntervals = nil
	delete(legacy.Counts, "group_memberships")
	delete(legacy.Counts, "entitlement_intervals")
	legacy.Data.NodeRoutes, legacy.Data.PolicyGroups = nil, nil
	delete(legacy.Counts, "node_routes")
	delete(legacy.Counts, "policy_groups")
	delete(legacy.Data.Sequences, "policy_groups")
	delete(legacy.Data.Users[0], "policy_group_id")
	delete(legacy.Data.Users[0], "suspended_until")
	payload, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	f.do("POST", restore, string(payload), nil, 200, nil)
	got, err = f.store.GetUser(u.ID)
	if err != nil || got.PolicyGroupID != nil || got.SuspendedUntil != 0 || got.UUID != u.UUID {
		t.Fatal("legacy user was not restored", err)
	}
}

func TestBackupUnicodeAndMountChange(t *testing.T) {
	f := setupWhitebox(t)
	chinese := strings.Repeat("中", 1999) + "🌟"
	f.do("PUT", "/api/settings", fmt.Sprintf(`{"hub_public_url":"https://example.org/panel/","portal_announcement":%q}`, chinese), nil, 200, nil)
	f.do("PUT", "/api/settings", fmt.Sprintf(`{"portal_announcement":%q}`, chinese+"x"), nil, 400, nil)
	const header = "X-Backup-Passphrase-Base64"
	preflight := httptest.NewRequest("OPTIONS", "/api/backup/export", nil)
	preflight.Header.Set("Origin", "https://admin.test")
	cors := httptest.NewRecorder()
	f.srv.ServeHTTP(cors, preflight)
	if cors.Code != 204 || !strings.Contains(cors.Header().Get("Access-Control-Allow-Headers"), header) || !strings.Contains(cors.Header().Get("Access-Control-Expose-Headers"), "X-Backup-Encrypted") {
		t.Fatal("backup CORS headers missing")
	}
	encoded := base64.StdEncoding.EncodeToString([]byte("测试口令🌟"))
	headers := map[string]string{header: encoded}
	f.do("GET", "/api/backup/export?encrypted=1", "", nil, 400, nil)
	f.do("GET", "/api/backup/export", "", map[string]string{header: "%%%"}, 400, nil)
	f.do("GET", "/api/backup/export", "", map[string]string{header: encoded, "X-Backup-Passphrase": "legacy"}, 400, nil)
	raw := f.do("GET", "/api/backup/export?encrypted=1", "", headers, 200, nil)
	if !bytes.Contains(raw, []byte("orbishub-backup-encrypted")) {
		t.Fatal("unencrypted backup")
	}
	f.do("PUT", "/api/settings", `{"hub_public_url":"https://example.org/admin/"}`, nil, 200, nil)
	var restored struct {
		URL string `json:"hub_public_url"`
	}
	f.do("POST", "/admin/api/backup/restore", string(raw), headers, 200, &restored)
	var settings model.SystemSettings
	f.do("GET", "/panel/api/settings", "", nil, 200, &settings)
	if settings.PortalAnnouncement != chinese || restored.URL != settings.HubPublicURL || !strings.Contains(restored.URL, "/panel") {
		t.Fatal("inconsistent restored settings")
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
	f.srv.processIPGuardBatch(node.ID, f.srv.restoreEpoch.Load(), []db.AccessLogInsert{
		{UserID: u.ID, SourceIP: "198.51.100.55", OccurredAt: now - 600},
		{UserID: u.ID, SourceIP: "198.51.100.1", OccurredAt: now},
		{UserID: u.ID, SourceIP: "198.51.100.1", OccurredAt: now - 10},
	})
	if ips := f.srv.ipGuard.listForUser(u.ID, now); len(ips) != 1 || ips[0].Key != "198.51.100.1" || ips[0].LastSeen != now {
		t.Fatal("expired IP or out-of-order update", ips)
	}
	// Send 2 distinct public IPs + managed host IP (should be excluded) + 2 IPv6 in same /64 -> total = 3 > limit 2.
	f.srv.processIPGuardBatch(node.ID, f.srv.restoreEpoch.Load(), []db.AccessLogInsert{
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

func relayTestPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestPortForwardRelayFailoverAndProbe(t *testing.T) {
	f := setupWhitebox(t)
	exitPort := relayTestPort(t)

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
	var entryMu sync.Mutex
	appliedPort := -1
	apply := func(entry bool) agent.CommandHandler {
		return func(ctx context.Context, env p.Envelope) (p.Envelope, error) {
			if env.Type != p.PushKernelConfig {
				return p.NewEnvelope(p.CommandAck, env.RequestID, p.CommandAckPayload{OK: true})
			}
			var push p.PushKernelConfigPayload
			if err := json.Unmarshal(env.Payload, &push); err != nil {
				return p.Envelope{}, err
			}
			if entry && push.KernelType == "singbox" {
				var config struct {
					Inbounds []struct {
						Listen int `json:"listen_port"`
						Target int `json:"override_port"`
					} `json:"inbounds"`
				}
				if err := json.Unmarshal(push.Config, &config); err != nil {
					return p.Envelope{}, err
				}
				port := 0
				for _, in := range config.Inbounds {
					if in.Listen == 10080 {
						port = in.Target
					}
				}
				entryMu.Lock()
				appliedPort = port
				entryMu.Unlock()
			}
			return p.NewEnvelope(p.ConfigAck, env.RequestID, p.ConfigAckPayload{CommandAckPayload: p.CommandAckPayload{OK: true}, ConfigHash: push.ConfigHash})
		}
	}
	ag := agent.Client{
		AllowLocalProbe: true,
		Config:          config.AgentConfig{HubURL: f.ts.URL, NodeToken: entryNode.Token, HeartbeatInterval: 200 * time.Millisecond},
		Handler:         apply(true),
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
	backupNode, err := f.store.CreateNode(model.Node{Name: "backup", Host: "127.0.0.1", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	backupIn, err := f.store.CreateInbound(model.Inbound{NodeID: backupNode.ID, Name: "exit-backup", KernelType: "singbox", Protocol: "vless", Port: relayTestPort(t), Enabled: true, ConfigJSON: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	startExit := func(node model.Node) func() {
		t.Helper()
		job, stop := context.WithCancel(t.Context())
		client := agent.Client{Config: config.AgentConfig{HubURL: f.ts.URL, NodeToken: node.Token, HeartbeatInterval: 200 * time.Millisecond}, Handler: apply(false)}
		exited := make(chan struct{})
		go func() { defer close(exited); _ = client.Run(job) }()
		wait := func(online bool) {
			t.Helper()
			for deadline := time.Now().Add(4 * time.Second); ; {
				f.srv.WS.mu.Lock()
				q := f.srv.WS.peers[node.ID]
				ready := q != nil && q.hello && !q.stopping
				f.srv.WS.mu.Unlock()
				if ready == online {
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("node %d online, want %t", node.ID, online)
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		t.Cleanup(stop)
		wait(true)
		return func() { stop(); <-exited; wait(false) }
	}
	stopPrimary := startExit(exitNode)
	stopBackup := startExit(backupNode)
	path := fmt.Sprintf("/api/relays/%d", rSB.ID)
	patch := fmt.Sprintf(`{"backup_exits":[{"exit_type":"inbound","exit_inbound_id":%d}]}`, backupIn.ID)
	f.do("PUT", path, patch, nil, 200, &rSB)
	check := func(want model.Inbound) {
		t.Helper()
		for deadline := time.Now().Add(4 * time.Second); ; {
			entryMu.Lock()
			got := appliedPort
			entryMu.Unlock()
			if got == want.Port {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("entry received target port %d, want %d", got, want.Port)
			}
			time.Sleep(10 * time.Millisecond)
		}
		forwards, err := f.srv.relayPortForwards(entryNode.ID, "singbox")
		if err != nil {
			t.Fatal(err)
		}
		eps, err := f.srv.endpoints(u, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var active sub.Endpoint
		for _, ep := range eps {
			if ep.Name == rSB.Name {
				active = ep
			}
		}
		if want.ID == 0 {
			if len(forwards) != 0 || active.Port != 0 {
				t.Fatal("unavailable relay published")
			}
			f.do("POST", path+"/probe", "", nil, 400, nil)
			return
		}
		if len(forwards) != 1 || forwards[0].TargetPort != want.Port || active.Node.ID != want.NodeID || active.Port != 10080 || active.UUID != u.UUID {
			t.Fatalf("runtime and subscription disagree for exit %d: %+v, node %d", want.ID, forwards, active.Node.ID)
		}
		f.do("POST", path+"/probe", "", nil, 200, &probeRes)
		if !probeRes.OK || probeRes.TargetPort != want.Port {
			t.Fatalf("wrong probe target: %+v", probeRes)
		}
	}
	check(exitIn)
	stopPrimary()
	check(backupIn)
	restricted := u
	restricted.Policy.DenyInbounds = []int64{backupIn.ID}
	restrictedEndpoints, err := f.srv.endpoints(restricted, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, ep := range restrictedEndpoints {
		if ep.Name == rSB.Name {
			t.Fatal("relay bypassed exit policy")
		}
	}
	stopPrimary = startExit(exitNode)
	check(exitIn)
	entryPath := fmt.Sprintf("/api/inbounds/%d", entryIn.ID)
	f.do("PATCH", entryPath, `{"enabled":false}`, nil, 200, nil)
	check(model.Inbound{})
	var occupied model.Inbound
	f.do("POST", fmt.Sprintf("/api/nodes/%d/inbounds", entryNode.ID), `{"kernel_type":"xray","name":"temporary","protocol":"vless","port":10080}`, nil, 201, &occupied)
	f.do("PATCH", entryPath, `{"enabled":true}`, nil, 409, nil)
	f.do("DELETE", fmt.Sprintf("/api/inbounds/%d", occupied.ID), "", nil, 200, nil)
	f.do("PATCH", entryPath, `{"enabled":true}`, nil, 200, nil)
	confirmNodeInboundsForTest(t, f.srv, entryNode.ID, "singbox")
	check(exitIn)
	exitPath := fmt.Sprintf("/api/inbounds/%d", exitIn.ID)
	f.do("PATCH", exitPath, `{"enabled":false}`, nil, 200, nil)
	check(backupIn)
	f.do("PATCH", exitPath, `{"enabled":true}`, nil, 200, nil)
	confirmNodeInboundsForTest(t, f.srv, exitNode.ID, "singbox")
	check(exitIn)
	stopPrimary()
	stopBackup()
	check(model.Inbound{})
	backupIn.Protocol = "vmess"
	if err = f.store.UpdateInbound(backupIn); err != nil {
		t.Fatal(err)
	}
	f.do("PUT", path, patch, nil, 400, nil)
	choice, err := f.srv.relayLookup().selectForward(rSB)
	if err != nil || !choice.incompatible {
		t.Fatal("legacy incompatible backup was not flagged", err)
	}
}

func TestPolicyGroupsCRUDAndApply(t *testing.T) {
	f := setupWhitebox(t)
	var groups []model.PolicyGroup
	f.do("GET", "/api/policy-groups", "", nil, 200, &groups)
	if groups == nil || len(groups) != 0 {
		t.Fatalf("empty list: %+v", groups)
	}
	var pg model.PolicyGroup
	f.do("POST", "/api/policy-groups", `{"name":"VIP Plan","description":"Fast lane","traffic_limit":107374182400,"reset_day":5,"policy":{"mode":"all","max_online_ips":3,"ip_burst_action":"alert_only"}}`, nil, 201, &pg)
	if pg.ID == 0 || pg.Name != "VIP Plan" {
		t.Fatalf("unexpected group: %+v", pg)
	}

	f.do("GET", "/api/policy-groups", "", nil, 200, &groups)
	if len(groups) != 1 || groups[0].UserCount != 0 {
		t.Fatalf("empty group: %+v", groups)
	}
	// Create user referencing policy group without explicit limit -> inherits defaults.
	var member model.User
	f.do("POST", "/api/users", fmt.Sprintf(`{"username":"vip1","enabled":true,"policy_group_id":%d}`, pg.ID), nil, 201, &member)
	if member.TrafficLimit != 107374182400 || member.ResetDay != 5 || member.Policy.MaxOnlineIPs != 3 {
		t.Fatalf("user did not inherit policy group defaults: %+v", member)
	}

	f.do("GET", "/api/policy-groups", "", nil, 200, &groups)
	if len(groups) != 1 || groups[0].UserCount != 1 || groups[0].ID != pg.ID {
		t.Fatalf("member count: %+v", groups)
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
	if refreshed.Policy.MaxOnlineIPs != 5 || refreshed.TrafficLimit != 107374182400 || refreshed.ResetDay != 5 {
		t.Fatalf("policy-only apply mismatch: %+v", refreshed)
	}
	f.do("POST", fmt.Sprintf("/api/policy-groups/%d/apply", pg.ID), `{"include_quota":true}`, nil, 200, &applyRes)
	refreshed, _ = f.store.GetUser(member.ID)
	if refreshed.TrafficLimit != 214748364800 || refreshed.ResetDay != 10 || refreshed.Policy.MaxOnlineIPs != 5 {
		t.Fatalf("member was not updated by include_quota apply: %+v", refreshed)
	}
	f.do("POST", "/api/policy-groups", `{"name":"Basic","policy":{"mode":"all"}}`, nil, 201, nil)
	f.do("POST", "/api/users", fmt.Sprintf(`{"username":"vip2","enabled":true,"policy_group_id":%d}`, pg.ID), nil, 201, nil)
	f.do("GET", "/api/policy-groups", "", nil, 200, &groups)
	counts := map[string]int{}
	for _, g := range groups {
		counts[g.Name] = g.UserCount
	}
	if len(groups) != 2 || counts["VIP Plan"] != 2 || counts["Basic"] != 0 {
		t.Fatalf("incorrect member counts: %+v", groups)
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
	settings, err := f.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	settings.Telegram.Enabled, settings.Telegram.BotCommandsEnabled = true, true
	settings.Telegram.ChatID, settings.Telegram.BotToken = "-111", "test-token"
	settings.Telegram.AdminUserIDs = []string{"42"}
	if err := f.store.SetManyWithProbeChanges(settings, nil); err != nil {
		t.Fatal(err)
	}
	f.srv.setSettingsCache(settings)
	admin := &telegramAdmin{id: "42", bot: settings.Telegram, epoch: f.srv.restoreEpoch.Load()}
	send := func(raw string) string {
		t.Helper()
		cmd, arg := telegramCommand(raw)
		reply, ok := f.srv.handleTelegramCommand(t.Context(), cmd, arg, admin)
		if !ok {
			t.Fatalf("command %s failed: %s", cmd, reply)
		}
		return reply
	}

	if out := send("/help"); !strings.Contains(out, "/status") {
		t.Fatalf("unexpected /help reply: %s", out)
	}
	if out := send("/status"); !strings.Contains(out, "主机在线") {
		t.Fatalf("unexpected /status reply: %s", out)
	}
	if out := send("/nodes"); !strings.Contains(out, "bot-node") {
		t.Fatalf("unexpected /nodes reply: %s", out)
	}
	if out := send("/user charlie"); !strings.Contains(out, "charlie") {
		t.Fatalf("unexpected /user reply: %s", out)
	}
	if out := send("/reset charlie"); !strings.Contains(out, "已重置") {
		t.Fatalf("unexpected /reset reply: %s", out)
	}
	after, _ := f.store.GetUser(u.ID)
	if after.SuspendedUntil != 0 {
		t.Fatal("/reset should also lift temp suspension")
	}
	if out := send("/backup"); !strings.Contains(out, "备份已完成") || strings.Join(admin.backupTargets, ",") != "local" {
		t.Fatalf("unexpected /backup reply: %s", out)
	}
}

func TestTelegramPrivateAdminAndExactName(t *testing.T) {
	f := setupWhitebox(t)
	replies := make(chan string, 4)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		replies <- string(raw)
		io.WriteString(w, `{"ok":true}`)
	}))
	defer mock.Close()
	f.srv.SetNotificationClient(mock.Client())
	settings, err := f.store.GetAll()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &settings.Telegram
	cfg.Enabled, cfg.BotCommandsEnabled = true, true
	cfg.ChatID, cfg.BotToken, cfg.APIBase = "-111", "test-token", mock.URL
	cfg.AdminUserIDs = []string{"42"}
	if err := f.store.SetManyWithProbeChanges(settings, nil); err != nil {
		t.Fatal(err)
	}
	f.srv.setSettingsCache(settings)
	for _, name := range []string{"Alice Smith", "alice smith"} {
		if _, err := f.store.CreateUser(model.User{Username: name, Enabled: true, SuspendedUntil: time.Now().Unix() + 3600}); err != nil {
			t.Fatal(err)
		}
	}
	send := func(kind string, from, chat int64) {
		var update tgUpdate
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"message":{"chat":{"type":%q,"id":%d},"from":{"id":%d},"text":"/reset Alice Smith"}}`, kind, chat, from)), &update); err != nil {
			t.Fatal(err)
		}
		f.srv.processTelegramUpdate(t.Context(), *cfg, update)
	}
	send("group", 42, -111)
	send("private", 0, 42)
	send("private", 43, 43)
	if len(replies) != 0 {
		t.Fatal("replied to an unauthorized sender")
	}
	u, err := f.store.UserByName("Alice Smith")
	if err != nil || u.SuspendedUntil == 0 {
		t.Fatal("unauthorized reset", err)
	}
	send("private", 42, 42)
	u, err = f.store.UserByName("Alice Smith")
	other, otherErr := f.store.UserByName("alice smith")
	if err != nil || otherErr != nil || u.SuspendedUntil != 0 || other.SuspendedUntil == 0 || len(replies) != 1 {
		t.Fatal("wrong user reset or private reply missing", err, otherErr)
	}
	if raw := <-replies; !strings.Contains(raw, "42") || strings.Contains(raw, "-111") {
		t.Fatal("reply sent to wrong chat")
	}
	var audited int
	if err := f.store.Reader().QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE actor='telegram:42' AND action='telegram_reset' AND target='Alice Smith' AND status='ok'`).Scan(&audited); err != nil || audited != 1 {
		t.Fatal("missing Telegram audit", err)
	}
	var backup tgUpdate
	if err := json.Unmarshal([]byte(`{"message":{"chat":{"type":"private","id":42},"from":{"id":42},"text":"/backup"}}`), &backup); err != nil {
		t.Fatal(err)
	}
	f.srv.processTelegramUpdate(t.Context(), *cfg, backup)
	if len(replies) != 1 {
		t.Fatal("expected one private reply and no Telegram document")
	}
	<-replies
	if err := f.store.Reader().QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE actor='telegram:42' AND action='telegram_backup' AND target='local' AND status='ok'`).Scan(&audited); err != nil || audited != 1 {
		t.Fatal("missing backup destination audit", err)
	}
	cfg.AdminUserIDs = nil
	f.srv.setSettingsCache(settings)
	send("private", 42, 42)
	if len(replies) != 0 {
		t.Fatal("revoked user received a reply")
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
