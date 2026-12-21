package hub_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/hub"
	"path/filepath"
)

func TestSecurityHeadersAndLoginBruteForceLockout(t *testing.T) {
	f := setup(t)
	resp, err := f.client.Get(f.url + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	for k, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "DENY",
		"Referrer-Policy":        "no-referrer",
	} {
		if got := resp.Header.Get(k); got != want {
			t.Fatalf("header %s = %q, want %q", k, got, want)
		}
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("unexpected CSP: %q", csp)
	}
	// Five consecutive bad passwords trigger exponential lockout with 429 + Retry-After.
	for range 5 {
		f.login("wrong-pass", http.StatusUnauthorized)
	}
	req, _ := http.NewRequest("POST", f.url+"/api/auth/login", strings.NewReader(`{"username":"root","password":"first-password"}`))
	resp, err = f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got status=%d retry=%q", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}

func TestBootstrapAndConfigHardening(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := hub.BootstrapAdmin(config.HubConfig{AdminUser: "admin", AdminPass: "short"}, d); err == nil {
		t.Fatal("expected BootstrapAdmin to reject short password")
	}
	if _, err := config.LoadHub([]string{"-data-dir", dir, "-jwt-secret", "too-short"}); err == nil {
		t.Fatal("expected LoadHub to reject short jwt_secret")
	}
}

func TestDashboardStripsSecrets(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	f.request("POST", "/api/nodes", `{"name":"edge"}`, 201, nil)
	f.request("POST", "/api/users", `{"username":"alice","enabled":true}`, 201, nil)
	raw := f.request("GET", "/api/dashboard", "", 200, nil)
	if strings.Contains(raw, `"token":"`) && !strings.Contains(raw, `"token":""`) {
		t.Fatalf("dashboard leaked node token: %s", raw)
	}
	if strings.Contains(raw, `"sub_token":"`) && !strings.Contains(raw, `"sub_token":""`) {
		t.Fatalf("dashboard leaked user sub_token: %s", raw)
	}
}

func TestEmbeddedInstallScriptsServed(t *testing.T) {
	f := setup(t)
	agentSh := f.request("GET", "/install/agent.sh", "", 200, nil)
	if !strings.Contains(agentSh, "CAP_NET_BIND_SERVICE") || !strings.Contains(agentSh, "orbishub-agent.service") {
		t.Fatalf("unexpected /install/agent.sh response: %q", agentSh[:min(len(agentSh), 120)])
	}
	if strings.Contains(agentSh, "# INSERT_") || !strings.Contains(agentSh, "orbishub-update.path") || strings.Contains(agentSh, "--restore-on-uninstall") || !strings.Contains(agentSh, "host-helper") {
		t.Fatal("incomplete agent installer")
	}
	dockerSh := f.request("GET", "/install/agent-docker.sh", "", 200, nil)
	if !strings.Contains(dockerSh, "--host-only") || !strings.Contains(dockerSh, "ORBISHUB_HOST_GID") {
		t.Fatal("incomplete docker installer")
	}
	hostSh := f.request("GET", "/install/host.sh", "", 200, nil)
	if !strings.Contains(hostSh, "orbishub-host.service") {
		t.Fatalf("unexpected /install/host.sh response")
	}
}

func TestExternalImportClashAndURLSSRF(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	// Reject local/private subscription URLs to prevent SSRF.
	f.request("POST", "/api/external-nodes/import", `{"url":"http://127.0.0.1:8080/sub"}`, 400, nil)
	f.request("POST", "/api/external-nodes/import", `{"url":"http://localhost/sub"}`, 400, nil)
	f.request("POST", "/api/external-nodes/import", `{"url":"http://169.254.169.254/latest/meta-data/"}`, 400, nil)
	// Accept Clash/Mihomo YAML pasted directly as content.
	clash := `{"content":"proxies:\n  - name: Tokyo\n    type: ss\n    server: jp.example.com\n    port: 8388\n    cipher: aes-256-gcm\n    password: pass\n","tags":["airport"]}`
	var res struct {
		Imported []map[string]any `json:"imported"`
		Errors   []string         `json:"errors"`
	}
	f.request("POST", "/api/external-nodes/import", clash, 200, &res)
	if len(res.Imported) != 1 || len(res.Errors) != 0 {
		t.Fatalf("unexpected clash import result: %+v", res)
	}
}
