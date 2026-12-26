package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/agent/drivers"
	"github.com/orbishub/orbishub/internal/config"
	p "github.com/orbishub/orbishub/internal/protocol"
)

// R4: Confirmed identity must NEVER be clobbered when a reinstall with an
// expired/invalid enroll code fails; candidate promotion only happens on
// verified Hub IdentityConfirm matching StartupID + TokenFingerprint.
func TestR4AgentIdentitySafetyAndPromotion(t *testing.T) {
	dir := t.TempDir()
	confirmedTok := "confirmed_token_11111111111111111111111111111111"

	// Hub rejects expired enroll code with 409 enrollment_invalid.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"enrollment_invalid","error":"invalid or expired enrollment code"}`))
	}))
	defer srv.Close()

	// Seed an existing confirmed identity for this Hub.
	if err := savePersistedIdentity(dir, persistedAgentIdentity{
		HubURL:         normalizeHubURL(srv.URL),
		NodeID:         7,
		EnrollmentID:   10,
		NodeToken:      confirmedTok,
		EnrollCodeHash: hashCode("enroll_old_ok"),
		UpdatedAt:      time.Now().Add(-time.Hour).Unix(),
	}); err != nil {
		t.Fatal(err)
	}

	client := &Client{Config: config.AgentConfig{
		HubURL:     srv.URL,
		EnrollCode: "enroll_expired_code",
		DataDir:    dir,
	}}
	tok, err := client.ResolveEnrollment(context.Background(), srv.Client())
	if err == nil {
		t.Fatalf("expected expired enroll code to fail, got token=%q", tok)
	}

	// Crucial R4 assertion: confirmed agent-identity.json MUST remain untouched,
	// and failed candidate file must be cleaned up!
	gotConfirmed, ok := loadConfirmedIdentity(dir, srv.URL)
	if !ok || gotConfirmed.NodeToken != confirmedTok {
		t.Fatalf("R4 regression: confirmed identity was overwritten or lost: ok=%v got=%+v", ok, gotConfirmed)
	}
	if _, candExists := loadCandidateIdentity(dir, srv.URL); candExists {
		t.Fatalf("R4 regression: failed enrollment left stale candidate file behind")
	}

	// Removing EnrollCode (simulating rollback to previous env) immediately reconnects with confirmed token!
	rollbackClient := &Client{Config: config.AgentConfig{
		HubURL:  srv.URL,
		DataDir: dir,
	}}
	restoredTok, err := rollbackClient.ResolveEnrollment(context.Background(), srv.Client())
	if err != nil || restoredTok != confirmedTok {
		t.Fatalf("R4 regression: rollback could not recover confirmed identity: tok=%q err=%v", restoredTok, err)
	}

	// Stale ORBISHUB_ENROLL_CODE remaining in env file after confirmed enrollment reuses confirmed identity!
	staleEnvClient := &Client{Config: config.AgentConfig{
		HubURL:     srv.URL,
		EnrollCode: "enroll_old_ok",
		DataDir:    dir,
	}}
	reusedTok, err := staleEnvClient.ResolveEnrollment(context.Background(), srv.Client())
	if err != nil || reusedTok != confirmedTok {
		t.Fatalf("expected stale already-confirmed enroll code to reuse confirmed identity, got tok=%q err=%v", reusedTok, err)
	}
}

func TestR4CandidateLostResponseAndPhasedPromotion(t *testing.T) {
	dir := t.TempDir()
	var enrollHits atomic.Int32
	var receivedCandidate atomic.Value

	var upgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	var gotHeartbeat atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws/agent" {
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close()
			var env p.Envelope
			if err := conn.ReadJSON(&env); err != nil || env.Type != p.Hello {
				return
			}
			var hello p.HelloPayload
			_ = json.Unmarshal(env.Payload, &hello)
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			fp := hashCode(tok)

			// First send a STALE StartupID confirm -> Agent MUST ignore it!
			stale, _ := p.NewEnvelope(p.IdentityConfirm, "", p.IdentityConfirmPayload{
				Stage: "hello_confirmed", NodeID: 9, EnrollmentID: 42, SessionID: "stale",
				StartupID: "wrong-startup-id", TokenFingerprint: fp,
			})
			_ = conn.WriteJSON(stale)

			// Next send valid hello_confirmed matching StartupID + TokenFingerprint!
			valid, _ := p.NewEnvelope(p.IdentityConfirm, "", p.IdentityConfirmPayload{
				Stage: "hello_confirmed", NodeID: 9, EnrollmentID: 42, SessionID: "sess-42",
				StartupID: hello.StartupID, TokenFingerprint: fp,
			})
			_ = conn.WriteJSON(valid)

			// Agent MUST send immediate Heartbeat after hello_confirmed!
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			var hbEnv p.Envelope
			if err := conn.ReadJSON(&hbEnv); err == nil && hbEnv.Type == p.Heartbeat {
				gotHeartbeat.Store(true)
				ready, _ := p.NewEnvelope(p.IdentityConfirm, "", p.IdentityConfirmPayload{
					Stage: "agent_ready", NodeID: 9, EnrollmentID: 42, SessionID: "sess-42",
					StartupID: hello.StartupID, TokenFingerprint: fp,
				})
				_ = conn.WriteJSON(ready)
				time.Sleep(150 * time.Millisecond)
			}
			return
		}
		n := enrollHits.Add(1)
		var in struct {
			CandidateToken string `json:"candidate_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		receivedCandidate.Store(in.CandidateToken)
		if n == 1 {
			hj, ok := w.(http.Hijacker)
			if ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"enrollment_consumed","error":"enrollment code already used"}`))
	}))
	defer srv.Close()

	// Attempt 1: response lost after candidate persisted to disk.
	c1 := &Client{Config: config.AgentConfig{
		HubURL:     srv.URL,
		EnrollCode: "enroll_lost_resp_1",
		DataDir:    dir,
	}}
	_, _ = c1.ResolveEnrollment(context.Background(), srv.Client())

	cand, ok := loadCandidateIdentity(dir, srv.URL)
	if !ok || cand.NodeToken == "" || cand.NodeToken != receivedCandidate.Load() {
		t.Fatalf("expected persisted candidate matching Hub-received token, ok=%v cand=%+v", ok, cand)
	}

	// Attempt 2: Agent restarts with same enroll code -> recovers persisted candidate!
	c2 := &Client{
		Config: config.AgentConfig{
			HubURL:            srv.URL,
			EnrollCode:        "enroll_lost_resp_1",
			DataDir:           dir,
			HeartbeatInterval: time.Hour,
			TrafficInterval:   time.Hour,
		},
		Supervisor: NewMultiKernelSupervisor(dir),
	}
	tok, usingCand, err := c2.resolveEnrollmentDetail(context.Background(), srv.Client())
	if err != nil || !usingCand || tok != cand.NodeToken {
		t.Fatalf("expected lost-response candidate recovery, got tok=%q usingCand=%v err=%v", tok, usingCand, err)
	}
	c2.Config.NodeToken = tok

	// Connect to mock Hub WS and run sessionWithIdentity -> promotes candidate, sends immediate heartbeat, writes agent-ready.json!
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/agent"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + tok}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	confirmed, _ := c2.sessionWithIdentity(ctx, conn, time.Now(), "startup-current", hashCode("enroll_lost_resp_1"), true, nil)
	if !confirmed || !gotHeartbeat.Load() {
		t.Fatalf("expected sessionWithIdentity to confirm identity and send immediate heartbeat: confirmed=%v hb=%v", confirmed, gotHeartbeat.Load())
	}

	gotConf, ok := loadConfirmedIdentity(dir, srv.URL)
	if !ok || gotConf.NodeToken != cand.NodeToken || gotConf.NodeID != 9 || gotConf.EnrollmentID != 42 {
		t.Fatalf("confirmed identity mismatch after promotion: ok=%v got=%+v", ok, gotConf)
	}
	if _, stillCand := loadCandidateIdentity(dir, srv.URL); stillCand {
		t.Fatalf("candidate file should be removed after atomic promotion")
	}
	readyBytes, err := os.ReadFile(filepath.Join(dir, "agent-ready.json"))
	if err != nil || !strings.Contains(string(readyBytes), "startup-current") || !strings.Contains(string(readyBytes), "sess-42") {
		t.Fatalf("expected agent-ready.json with startup_id and session_id, got %q (%v)", string(readyBytes), err)
	}
}

// R8: Xray TLS certificate paths written into <custom-data-dir>/kernels/xray/certs/
// must be resolved to absolute paths for BOTH staged preflight validation and live config!
func TestR8XrayCertPathResolutionCustomDataDir(t *testing.T) {
	customDir := filepath.Join(t.TempDir(), "custom-agent-data", "kernels", "xray")
	raw := []byte(`{
		"inbounds": [{
			"tag": "in-1",
			"protocol": "trojan",
			"port": 443,
			"streamSettings": {
				"security": "tls",
				"tlsSettings": {
					"certificates": [{
						"certificateFile": "certs/12.crt",
						"keyFile": "certs/12.key"
					}]
				}
			}
		}]
	}`)
	resolved, err := inject("xray", raw, "", nil, customDir)
	if err != nil {
		t.Fatal(err)
	}
	wantCert := filepath.Join(customDir, "certs", "12.crt")
	wantKey := filepath.Join(customDir, "certs", "12.key")
	var parsed map[string]any
	if err := json.Unmarshal(resolved, &parsed); err != nil {
		t.Fatalf("resolved xray config is invalid JSON: %v", err)
	}
	inbs := parsed["inbounds"].([]any)
	tlsCfg := inbs[0].(map[string]any)["streamSettings"].(map[string]any)["tlsSettings"].(map[string]any)
	certObj := tlsCfg["certificates"].([]any)[0].(map[string]any)
	if certObj["certificateFile"] != wantCert || certObj["keyFile"] != wantKey {
		t.Fatalf("R8 cert path resolution failed: got cert=%v key=%v, want cert=%s key=%s",
			certObj["certificateFile"], certObj["keyFile"], wantCert, wantKey)
	}
	if !strings.HasPrefix(drivers.Xray.BinaryName(), "xray") {
		t.Fatalf("unexpected xray binary name: %s", drivers.Xray.BinaryName())
	}
}

// Batch G: Agent Hub Asset Cache download verifies SHA-256 and rejects tampered archives.
func TestBatchGHubAssetCacheInstallDigestValidation(t *testing.T) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	content := []byte("fake-singbox-binary")
	if err := tw.WriteHeader(&tar.Header{Name: "sing-box-1.12.0/sing-box", Mode: 0755, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gw.Close()
	archiveBytes := buf.Bytes()
	sum := sha256.Sum256(archiveBytes)
	goodDigest := hex.EncodeToString(sum[:])

	var sawAuth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth.Store(r.Header.Get("Authorization"))
		w.Header().Set("X-Asset-SHA256", goodDigest)
		_, _ = w.Write(archiveBytes)
	}))
	defer srv.Close()

	sup := NewMultiKernelSupervisor(t.TempDir())
	k := sup.kernels["singbox"]
	wrongDigest := strings.Repeat("a", 64)
	err := sup.installFromHubCache(context.Background(), k, p.InstallKernelPayload{
		KernelType:       "singbox",
		DownloadStrategy: "hub",
		HubAssetURL:      srv.URL + "/install/assets/singbox/v1.12.0/linux/amd64",
		AssetAuthToken:   "node-secret-token",
	}, wrongDigest, srv.Client())
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("expected sha256 mismatch error, got %v", err)
	}
	if sawAuth.Load() != "Bearer node-secret-token" {
		t.Fatalf("expected Bearer auth header sent to Hub asset cache, got %v", sawAuth.Load())
	}
}
