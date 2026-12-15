package hub

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestAssetsImmutableCacheAndGzipCompression(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "web.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	payload := strings.Repeat("console.log('orbishub-asset');\n", 120)
	webFS := fstest.MapFS{
		"index.html":          {Data: []byte(`<!doctype html><head><base href="/"></head><body>ok</body>`)},
		"assets/app-12345.js": {Data: []byte(payload)},
	}
	srv := NewServer(config.HubConfig{JWTSecret: strings.Repeat("a", 32)}, store, webFS)
	defer srv.Close()

	req := httptest.NewRequest(http.MethodGet, "/assets/app-12345.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") || !strings.Contains(cc, "max-age=31536000") {
		t.Fatalf("unexpected Cache-Control: %q", cc)
	}
	if ce := rec.Header().Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("expected gzip Content-Encoding, got %q", ce)
	}
	gz, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	decoded, err := io.ReadAll(gz)
	if err != nil || string(decoded) != payload {
		t.Fatalf("decoded asset mismatch: len=%d err=%v", len(decoded), err)
	}
}

func TestTrafficSummary3WayAggregation(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "summary.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	n1, _ := store.CreateNode(model.Node{Name: "tokyo", Enabled: true})
	n2, _ := store.CreateNode(model.Node{Name: "sg", Enabled: true})
	in1, _ := store.CreateInbound(model.Inbound{NodeID: n1.ID, KernelType: "singbox", Name: "vless-1", Protocol: "vless", Port: 443, Enabled: true})
	in2, _ := store.CreateInbound(model.Inbound{NodeID: n2.ID, KernelType: "xray", Name: "trojan-1", Protocol: "trojan", Port: 8443, Enabled: true})
	u1, _ := store.CreateUser(model.User{Username: "alice", Enabled: true})
	u2, _ := store.CreateUser(model.User{Username: "bob", Enabled: true})

	now := time.Now().UTC().Truncate(time.Hour)
	h1 := now.Add(-2 * time.Hour).Unix()
	h2 := now.Add(-1 * time.Hour).Unix()
	rows := [][]any{
		{h1, n1.ID, u1.ID, in1.ID, 100, 200},
		{h1, n1.ID, u2.ID, in1.ID, 50, 50},
		{h2, n2.ID, u1.ID, in2.ID, 300, 400},
	}
	for _, r := range rows {
		if _, err := store.DB.Exec(`INSERT INTO traffic_hourly(bucket_hour,node_id,user_id,inbound_id,upload,download) VALUES(?,?,?,?,?,?)`, r...); err != nil {
			t.Fatal(err)
		}
	}

	srv := NewServer(config.HubConfig{JWTSecret: strings.Repeat("b", 32)}, store, nil)
	defer srv.Close()

	res, err := srv.trafficSummary(t.Context(), "24h", " WHERE t.bucket_hour BETWEEN ? AND ?", []any{h1, now.Unix()}, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res["total_upload"].(int64) != 450 || res["total_download"].(int64) != 650 {
		t.Fatalf("unexpected totals: %+v", res)
	}
	series := res["series"].([]map[string]any)
	if len(series) != 2 || series[0]["upload"].(int64) != 150 || series[1]["download"].(int64) != 400 {
		t.Fatalf("unexpected series: %+v", series)
	}
	byNode := res["by_node"].([]map[string]any)
	if len(byNode) != 2 || byNode[0]["node_name"] != "sg" || byNode[1]["node_name"] != "tokyo" {
		t.Fatalf("unexpected by_node order: %+v", byNode)
	}
	byUser := res["by_user"].([]map[string]any)
	if len(byUser) != 2 || byUser[0]["username"] != "alice" || byUser[0]["upload"].(int64) != 400 {
		t.Fatalf("unexpected by_user: %+v", byUser)
	}
}

type failingACMEIssuer struct{ err error }

func (f failingACMEIssuer) Issue(context.Context, *model.Certificate) error { return f.err }

func TestACMECreateSurfacesRedactedReason(t *testing.T) {
	s := certTestServer(t)
	defer s.Close()
	s.issuer = failingACMEIssuer{err: errors.New("dns-01 failed with token super-secret-cf-token on cloudflare")}

	rec := certRequest(t.Context(), s, http.MethodPost, "/api/certificates", `{
		"name":"edge-cert",
		"domain":"edge.example.com",
		"provider":"acme",
		"acme_challenge":"cloudflare",
		"dns_config":{"api_token":"super-secret-cf-token"}
	}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}

	msg := resp["error"]
	if !strings.Contains(msg, "certificate issuance failed:") || !strings.Contains(msg, "dns-01 failed") {
		t.Fatalf("expected surfaced reason, got %q", msg)
	}
	if strings.Contains(msg, "super-secret-cf-token") {
		t.Fatalf("secret leaked in error message: %q", msg)
	}
}

func TestHeartbeatDeduplicatesKernelPersistenceAndMergesLastSeen(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "hb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	node, err := store.CreateNode(model.Node{Name: "hb-node", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(config.HubConfig{JWTSecret: strings.Repeat("c", 32)}, store, nil)
	defer srv.Close()

	q := &peer{token: node.Token, done: make(chan struct{}), pending: map[string]chan p.Envelope{}}
	srv.WS.mu.Lock()
	srv.WS.peers[node.ID] = q
	srv.WS.mu.Unlock()

	kernels := map[string]p.KernelRuntimeInfo{
		"singbox": {Installed: true, Running: true, Version: "1.11.0", Status: "running"},
	}
	helloEnv, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{OS: "linux", Arch: "amd64", AgentVersion: "1.3.7", Kernels: kernels})
	if !srv.receive(node.ID, q, helloEnv) {
		t.Fatal("hello failed")
	}

	// Simulate an unchanged heartbeat right after Hello: persisted state should not rewrite unchanged kernel rows.
	hbEnv, _ := p.NewEnvelope(p.Heartbeat, "", p.HeartbeatPayload{CPUPercent: 12.5, Kernels: kernels})
	if !srv.receive(node.ID, q, hbEnv) {
		t.Fatal("heartbeat failed")
	}

	got, err := store.GetNode(node.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv.WS.merge(&got)
	if !got.Online || got.LastSeenAt == nil || got.CPUPercent != 12.5 {
		t.Fatalf("unexpected merged node: %+v", got)
	}
	if len(got.Kernels) != 1 || got.Kernels[0].Version != "1.11.0" {
		t.Fatalf("unexpected persisted kernels: %+v", got.Kernels)
	}

	// Now change kernel version and ensure the update persists immediately.
	kernelsChanged := map[string]p.KernelRuntimeInfo{
		"singbox": {Installed: true, Running: true, Version: "1.12.0", Status: "running"},
	}
	hbEnv2, _ := p.NewEnvelope(p.Heartbeat, "", p.HeartbeatPayload{CPUPercent: 15.0, Kernels: kernelsChanged})
	if !srv.receive(node.ID, q, hbEnv2) {
		t.Fatal("second heartbeat failed")
	}
	got2, err := store.GetNode(node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got2.Kernels) != 1 || got2.Kernels[0].Version != "1.12.0" {
		t.Fatalf("expected updated kernel version 1.12.0, got %+v", got2.Kernels)
	}
}
