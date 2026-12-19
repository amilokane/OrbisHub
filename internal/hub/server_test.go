package hub_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/agent"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/hub"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/version"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type fixture struct {
	store      *db.Store
	t          *testing.T
	s          *hub.Server
	url, token string
	client     *http.Client
}

func setup(t *testing.T) *fixture {
	d, e := db.Open(filepath.Join(t.TempDir(), "hub.db"))
	if e != nil {
		t.Fatal(e)
	}
	cfg := config.HubConfig{AdminUser: "root", AdminPass: "first-password", JWTSecret: "test-key"}
	g, e := hub.BootstrapAdmin(cfg, d)
	if e != nil || g {
		t.Fatal(g, e)
	}
	s := hub.NewServer(cfg, d, fstest.MapFS{"index.html": {Data: []byte("SPA fixture")}})
	srv := httptest.NewServer(s)
	t.Cleanup(func() { srv.Close(); s.WS.Close(); d.Close() })
	f := &fixture{store: d, t: t, s: s, url: srv.URL, client: srv.Client()}
	f.client.Timeout = 5 * time.Second
	return f
}
func (f *fixture) request(method, path, body string, status int, out any) string {
	f.t.Helper()
	req, e := http.NewRequest(method, f.url+path, strings.NewReader(body))
	if e != nil {
		f.t.Fatal(e)
	}
	if f.token != "" {
		req.Header.Set("Authorization", "Bearer "+f.token)
	}
	resp, e := f.client.Do(req)
	if e != nil {
		f.t.Fatal(e)
	}
	defer resp.Body.Close()
	b, e := io.ReadAll(resp.Body)
	if e != nil || resp.StatusCode != status {
		f.t.Fatalf("%s %s: %d %s (%v)", method, path, resp.StatusCode, b, e)
	}
	if out != nil {
		if e = json.Unmarshal(b, out); e != nil {
			f.t.Fatal(e)
		}
	}
	return string(b)
}
func (f *fixture) login(pass string, status int) {
	var r struct{ Token string }
	f.request("POST", "/api/auth/login", fmt.Sprintf(`{"username":"root","password":%q}`, pass), status, &r)
	f.token = r.Token
}
func TestAPI(t *testing.T) {
	f := setup(t)
	f.request("GET", "/api/nodes", "", 401, nil)
	f.login("wrong", 401)
	f.login("first-password", 200)
	var a model.Admin
	b := f.request("GET", "/api/auth/me", "", 200, &a)
	if strings.Contains(b, "password") || a.Username != "root" {
		t.Fatal(b)
	}
	f.request("PUT", "/api/auth/password", `{"current_password":"bad","new_password":"next-password"}`, 400, nil)
	f.request("GET", "/api/auth/me", "", 200, nil)
	var renewal struct{ Token string }
	f.request("PUT", "/api/auth/password", `{"current_password":"first-password","new_password":"next-password"}`, 200, &renewal)
	f.request("GET", "/api/auth/me", "", 401, nil)
	f.token = renewal.Token
	f.request("GET", "/api/auth/me", "", 200, nil)
	f.login("first-password", 401)
	f.login("next-password", 200)
	var n model.Node
	b = f.request("POST", "/api/nodes", `{"name":"node"}`, 201, &n)
	if !strings.Contains(b, `"tags":[]`) || !strings.Contains(b, `"kernels":[]`) || n.Online || len(n.Token) != 64 {
		t.Fatal(b)
	}
	path := fmt.Sprintf("/api/nodes/%d", n.ID)
	f.request("PUT", path, `{"name":"updated","expire_at":"2030-01-01T00:00:00Z"}`, 200, &n)
	if n.Name != "updated" || n.ExpireAt == nil {
		t.Fatal(n)
	}
	var nodes []model.Node
	f.request("GET", "/api/nodes", "", 200, &nodes)
	if len(nodes) != 1 || nodes[0].ID != n.ID {
		t.Fatal(nodes)
	}
	var i model.InstallInfo
	f.request("GET", path+"/install", "", 200, &i)
	if i.NodeToken != n.Token || i.HubURL != f.url {
		t.Fatal(i)
	}
	for _, setting := range []string{"network_mode: host", "agent-data:/agent-data", "ORBISHUB_DATA_DIR: /agent-data", n.Token, f.url} {
		if !strings.Contains(i.DockerCompose, setting) {
			t.Fatal("missing Agent Compose setting")
		}
	}
	var d model.DashboardSummary
	f.request("GET", "/api/dashboard", "", 200, &d)
	if d.NodesTotal != 1 || len(d.Nodes) != 1 {
		t.Fatal(d)
	}
	for _, v := range strings.Fields("api ws assets install healthz login nodes hosts inbounds certificates users templates settings .well-known api/x /feed/users/ x/../y x/./y") {
		f.request("PUT", "/api/settings", fmt.Sprintf(`{"sub_path":%q}`, v), 400, nil)
	}
	var defaults model.SystemSettings
	f.request("GET", "/api/settings", "", 200, &defaults)
	if !reflect.DeepEqual(defaults, model.SystemSettings{BackupPassphraseBase64: true, Telegram: model.DefaultTelegramConfig(), Bark: model.DefaultBarkConfig(), BackupSchedule: model.DefaultBackupScheduleConfig(), SubPath: "sub", DefaultTheme: "system", TrafficRetentionDays: 365, LatencyTargets: []model.LatencyTarget{}, FeaturePortal: true, Version: version.Version}) {
		t.Fatal(defaults)
	}
	for _, bad := range []string{`{"traffic_retention_days":null}`, `{"traffic_retention_days":-1}`, `{"traffic_retention_days":"7"}`, `{"default_theme":"auto"}`, `{"github_proxy":"http://mirror.test"}`, `{"github_proxy":"https://u:p@mirror.test"}`, `{"github_proxy":"https://mirror.test/?token=test"}`} {
		f.request("PUT", "/api/settings", bad, 400, nil)
	}
	want := model.SystemSettings{BackupPassphraseBase64: true, Telegram: model.DefaultTelegramConfig(), Bark: model.DefaultBarkConfig(), BackupSchedule: model.DefaultBackupScheduleConfig(), SubPath: "apix/user-sub", TrafficRetentionDays: 7, DefaultTheme: "dark", LatencyTargets: []model.LatencyTarget{}, FeaturePortal: true, Version: version.Version, HubPublicURL: "https://example.org/hub/"}
	var updated, stored model.SystemSettings
	f.request("PUT", "/api/settings", `{"sub_path":"/apix/user-sub/","traffic_retention_days":7,"default_theme":"dark","version":"ignored","hub_public_url":"https://example.org/hub/"}`, 200, &updated)
	f.request("GET", "/api/settings", "", 200, &stored)
	if !reflect.DeepEqual(updated, want) || !reflect.DeepEqual(stored, want) {
		t.Fatal(updated, stored)
	}
	f.request("GET", path+"/install", "", 200, &i)
	if i.HubURL != "https://example.org/hub" || !strings.Contains(i.BinaryCmd, "--hub-url "+i.HubURL+" ") {
		t.Fatal(i)
	}
	f.request("DELETE", path, "", 200, nil)
	f.request("GET", path, "", 404, nil)
	f.request("GET", "/api/missing", "", 404, nil)
	if f.request("GET", "/nodes/7", "", 200, nil) != "SPA fixture" {
		t.Fatal("no fallback")
	}
}
func TestAgentTunnel(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var n model.Node
	f.request("POST", "/api/nodes", `{"name":"test"}`, 201, &n)
	path := fmt.Sprintf("/api/nodes/%d", n.ID)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	client := agent.Client{Config: config.AgentConfig{HubURL: f.url, NodeToken: n.Token, HeartbeatInterval: 25 * time.Millisecond}}
	go func() { done <- client.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(time.Second):
			t.Error("agent did not stop")
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.request("GET", path, "", 200, &n)
		if n.Online && n.AgentVersion != "" && n.OS != "" && n.LastSeenAt != nil && n.MemTotal > 0 && n.MemUsed > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing heartbeat", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	call, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	resp, e := f.s.WS.SendCommand(call, n.ID, p.Ping, p.PingPayload{})
	if e != nil || resp.Type != p.Pong || resp.RequestID == "" {
		t.Fatal(resp, e)
	}
	old := n.Token
	var reset model.Node
	f.request("POST", path+"/reset-token", "", 200, &reset)
	f.request("GET", path, "", 200, &n)
	if n.Token == old || reset.ID != n.ID || reset.Name != n.Name || reset.Token == "" || n.Token != reset.Token || reset.Online || n.Online {
		t.Fatal("reset did not revoke connection")
	}
	url := "ws" + strings.TrimPrefix(f.url, "http") + "/ws/agent"
	_, r, e := websocket.DefaultDialer.Dial(url, http.Header{"Authorization": []string{"Bearer " + old}})
	if e == nil || r == nil || r.StatusCode != 401 {
		t.Fatal("revoked credential accepted", e)
	}
	r.Body.Close()
}
