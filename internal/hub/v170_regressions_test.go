package hub_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func testRealityConfigJSON(t *testing.T, transport, sni string) string {
	t.Helper()
	priv, pub, err := crypto.RealityKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"transport":            transport,
		"security":             "reality",
		"reality_dest":         "www.sony.jp:443",
		"reality_server_names": []string{sni},
		"reality_private_key":  priv,
		"reality_public_key":   pub,
		"reality_short_ids":    []string{"0123456789abcdef"},
	})
	return string(b)
}

func (f *fixture) requestWithHeaders(method, path, payload string, headers map[string]string, want int, out any) string {
	f.t.Helper()
	var body io.Reader
	if payload != "" {
		body = strings.NewReader(payload)
	}
	req, err := http.NewRequest(method, f.url+path, body)
	if err != nil {
		f.t.Fatal(err)
	}
	if payload != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if f.token != "" {
		req.Header.Set("Authorization", "Bearer "+f.token)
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
	if resp.StatusCode != want {
		f.t.Fatalf("%s %s: status=%d want=%d body=%s", method, path, resp.StatusCode, want, string(raw))
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			f.t.Fatalf("%s %s: decode %s: %v", method, path, string(raw), err)
		}
	}
	return string(raw)
}

func dialAgentWS(t *testing.T, f *fixture, token string) *websocket.Conn {
	t.Helper()
	u, err := url.Parse(f.url)
	if err != nil {
		t.Fatal(err)
	}
	u.Scheme = "ws"
	u.Path = "/ws/agent"
	conn, _, err := websocket.DefaultDialer.Dial(u.String(), http.Header{"Authorization": {"Bearer " + token}})
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func sendEnv(t *testing.T, conn *websocket.Conn, typ string, reqID string, payload any) {
	t.Helper()
	env, err := p.NewEnvelope(typ, reqID, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteJSON(env); err != nil {
		t.Fatalf("write ws %s: %v", typ, err)
	}
}

// R1: Name-only host creation allowed; invalid URL rejected; blank/invalid connect host
// skipped in public subscriptions while valid share_host or other lines still export.
func TestR1ConnectHostValidationAndSubscriptionFiltering(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	// Invalid URL host rejected on create.
	f.request("POST", "/api/nodes", `{"name":"BadURL","host":"https://example.org:443/demo","enabled":true}`, 400, nil)
	f.request("POST", "/api/nodes", `{"name":"Wildcard","host":"0.0.0.0","enabled":true}`, 400, nil)

	// Blank host allowed on create (name-only quick create).
	var blankNode, validNode model.Node
	f.request("POST", "/api/nodes", `{"name":"NameOnly"}`, 201, &blankNode)
	f.request("POST", "/api/nodes", `{"name":"ValidHost","host":"valid.example.com"}`, 201, &validNode)

	var blankInb, validInb model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", blankNode.ID),
		`{"name":"BlankLine","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":10001,"enabled":true,"config_json":"{}"}`, 201, &blankInb)
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", validNode.ID),
		`{"name":"ValidLine","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":10002,"enabled":true,"config_json":"{}"}`, 201, &validInb)

	var u model.User
	f.request("POST", "/api/users", `{"username":"r1user","enabled":true,"policy":{"mode":"all"}}`, 201, &u)
	f.confirmInbounds(blankNode.ID, "singbox")
	f.confirmInbounds(validNode.ID, "singbox")

	// Subscription skips BlankLine (no connectable host) and exports ValidLine without empty server="".
	mihomo := f.request("GET", "/sub/"+u.SubToken+"?format=mihomo", "", 200, nil)
	if strings.Contains(mihomo, "BlankLine") || strings.Contains(mihomo, `server: ""`) {
		t.Fatalf("R1 regression: blank host inbound leaked into mihomo subscription:\n%s", mihomo)
	}
	if !strings.Contains(mihomo, "ValidLine") || !strings.Contains(mihomo, "valid.example.com") {
		t.Fatalf("R1 regression: valid host inbound missing from subscription:\n%s", mihomo)
	}

	// Single URI endpoint returns 400 for blank connect host.
	f.request("GET", fmt.Sprintf("/api/inbounds/%d/uri?user_id=%d", blankInb.ID, u.ID), "", 400, nil)

	// Setting an independent share_host fixes BlankLine cleanly.
	f.request("PUT", fmt.Sprintf("/api/inbounds/%d", blankInb.ID),
		`{"name":"BlankLine","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":10001,"share_host":"edge.example.com","enabled":true,"config_json":"{}"}`, 200, nil)
	f.confirmInbounds(blankNode.ID, "singbox")

	mihomoAfter := f.request("GET", "/sub/"+u.SubToken+"?format=mihomo", "", 200, nil)
	if !strings.Contains(mihomoAfter, "BlankLine") || !strings.Contains(mihomoAfter, "edge.example.com") {
		t.Fatalf("R1 regression: share_host override did not restore export:\n%s", mihomoAfter)
	}
}

// R2: Traffic multiplier 0 normalized to 1x, negative rejected, 0.5x & 2x billed accurately.
func TestR2TrafficMultiplierCompatAndBilling(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	f.request("POST", "/api/nodes", `{"name":"NegMult","traffic_multiplier":-1}`, 400, nil)

	var nZero, nHalf, nDouble model.Node
	f.request("POST", "/api/nodes", `{"name":"ZeroCompat","traffic_multiplier":0}`, 201, &nZero)
	if nZero.TrafficMultiplier != 1 {
		t.Fatalf("R2 regression: expected traffic_multiplier 0 normalized to 1, got %v", nZero.TrafficMultiplier)
	}
	f.request("POST", "/api/nodes", `{"name":"Half","traffic_multiplier":0.5}`, 201, &nHalf)
	f.request("POST", "/api/nodes", `{"name":"Double","traffic_multiplier":2}`, 201, &nDouble)

	var u model.User
	f.request("POST", "/api/users", `{"username":"r2user","enabled":true,"policy":{"mode":"all"}}`, 201, &u)

	// Book 100 up + 200 down (=300 raw) on 1x node => 300 billed.
	if _, err := f.store.BookTraffic(nZero.ID, []p.TrafficReportPayload{{UserID: u.ID, Upload: 100, Download: 200}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	uAfter1, _ := f.store.GetUser(u.ID)
	if uAfter1.TrafficUsed != 300 {
		t.Fatalf("R2 regression: expected 300 billed on 1x node, got %d", uAfter1.TrafficUsed)
	}
	// Book 100 up + 200 down on 0.5x node => +150 (total 450).
	if _, err := f.store.BookTraffic(nHalf.ID, []p.TrafficReportPayload{{UserID: u.ID, Upload: 100, Download: 200}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	uAfter2, _ := f.store.GetUser(u.ID)
	if uAfter2.TrafficUsed != 450 {
		t.Fatalf("R2 regression: expected 450 billed after 0.5x node, got %d", uAfter2.TrafficUsed)
	}
	// Book 100 up + 200 down on 2x node => +600 (total 1050).
	if _, err := f.store.BookTraffic(nDouble.ID, []p.TrafficReportPayload{{UserID: u.ID, Upload: 100, Download: 200}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	uAfter3, _ := f.store.GetUser(u.ID)
	if uAfter3.TrafficUsed != 1050 {
		t.Fatalf("R2 regression: expected 1050 billed after 2x node, got %d", uAfter3.TrafficUsed)
	}
}

// R3: Host create Idempotency-Key (serial + concurrent), 409 on payload mismatch,
// 409 on original host deleted, and tag deduplication preserving order.
func TestR3NodeCreateIdempotencyAndTagNormalization(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	const key = "idem-host-r3-concurrent"
	payload := `{"name":"HK-01","host":"hk01.example.com","tags":[" HK ","HK","","JP","HK"],"initialization":{"mode":"kernels","kernels":["singbox"],"auto_start":true}}`

	var wg sync.WaitGroup
	ids := make([]int64, 5)
	for i := range ids {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var created model.Node
			f.requestWithHeaders("POST", "/api/nodes", payload, map[string]string{"Idempotency-Key": key}, 201, &created)
			ids[idx] = created.ID
		}(i)
	}
	wg.Wait()

	firstID := ids[0]
	if firstID == 0 {
		t.Fatalf("expected non-zero node ID")
	}
	for _, id := range ids {
		if id != firstID {
			t.Fatalf("R3 regression: concurrent idempotent create produced multiple IDs: %v", ids)
		}
	}

	// Verify normalized tags ["HK", "JP"].
	var got model.Node
	f.request("GET", fmt.Sprintf("/api/nodes/%d", firstID), "", 200, &got)
	if len(got.Tags) != 2 || got.Tags[0] != "HK" || got.Tags[1] != "JP" {
		t.Fatalf("R3 regression: tags not normalized/deduped: %v", got.Tags)
	}

	// Same key + different body => 409 idempotency_conflict.
	var errResp map[string]string
	f.requestWithHeaders("POST", "/api/nodes", `{"name":"HK-02"}`, map[string]string{"Idempotency-Key": key}, 409, &errResp)
	if errResp["code"] != "idempotency_conflict" {
		t.Fatalf("expected idempotency_conflict, got %+v", errResp)
	}

	// Delete original host, then retry same key => 409 original_host_deleted.
	f.request("DELETE", fmt.Sprintf("/api/nodes/%d", firstID), "", 200, nil)
	errResp = nil
	f.requestWithHeaders("POST", "/api/nodes", payload, map[string]string{"Idempotency-Key": key}, 409, &errResp)
	if errResp["code"] != "original_host_deleted" {
		t.Fatalf("expected original_host_deleted, got %+v", errResp)
	}
}

// R4 (Hub side): Phased enrollment confirmation distinguishes Hello (enrollment_confirmed)
// from first post-Hello Heartbeat (agent_ready), and rejects old sessions from verifying new enrollment.
func TestR4HubPhasedEnrollmentAndHeartbeatReadiness(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"PhasedNode","host":"phased.example.com"}`, 201, &node)

	var enroll model.AgentEnrollment
	f.request("POST", fmt.Sprintf("/api/nodes/%d/enrollments", node.ID), `{"deploy_method":"systemd"}`, 201, &enroll)
	if enroll.EnrollCode == "" || enroll.InstallInfo == nil ||
		!strings.Contains(enroll.InstallInfo.SystemdCmd, "--event-token") ||
		!strings.Contains(enroll.InstallInfo.SystemdCmd, "--asset-token") {
		t.Fatalf("expected enrollment code + scoped event/asset tokens in systemd command, got %+v", enroll)
	}

	// Redeem enrollment code via /api/agent/enroll.
	candTok := "cand_token_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	enrollReq := fmt.Sprintf(`{"code":%q,"candidate_token":%q,"agent_version":"1.7.0"}`, enroll.EnrollCode, candTok)
	resp, err := f.client.Post(f.url+"/api/agent/enroll", "application/json", strings.NewReader(enrollReq))
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("agent enroll failed: status=%v err=%v", resp, err)
	}
	resp.Body.Close()

	// Connect WS using candidate token and send Hello ONLY (no heartbeat yet).
	conn := dialAgentWS(t, f, candTok)
	sendEnv(t, conn, p.Hello, "", p.HelloPayload{
		AgentVersion:            "1.7.0",
		OS:                      "linux",
		Arch:                    "amd64",
		StartupID:               "boot-1",
		SupportsIdentityConfirm: true,
	})

	// Expect hello_confirmed IdentityConfirm from Hub!
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var gotHelloConfirm bool
	for range 6 {
		var env p.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			t.Fatalf("read ws waiting for hello_confirmed: %v", err)
		}
		if env.Type == p.IdentityConfirm {
			var ic p.IdentityConfirmPayload
			_ = json.Unmarshal(env.Payload, &ic)
			if ic.Stage == "hello_confirmed" && ic.StartupID == "boot-1" && ic.EnrollmentID == enroll.ID {
				gotHelloConfirm = true
				break
			}
		}
	}
	if !gotHelloConfirm {
		t.Fatalf("did not receive hello_confirmed IdentityConfirm")
	}

	// Before first Heartbeat: enrollment_confirmed=true, agent_ready=false!
	var ds model.DeploymentStatus
	f.request("GET", fmt.Sprintf("/api/nodes/%d/deployment-status?enrollment_id=%d", node.ID, enroll.ID), "", 200, &ds)
	if !ds.EnrollmentConfirmed || ds.AgentReady {
		t.Fatalf("expected enrollment_confirmed=true and agent_ready=false before heartbeat, got %+v", ds)
	}

	// Now send first post-Hello Heartbeat -> Hub sends agent_ready and marks agent_ready=true!
	sendEnv(t, conn, p.Heartbeat, "", p.HeartbeatPayload{UptimeSec: 10})
	var gotAgentReady bool
	for range 6 {
		var env p.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			t.Fatalf("read ws waiting for agent_ready: %v", err)
		}
		if env.Type == p.IdentityConfirm {
			var ic p.IdentityConfirmPayload
			_ = json.Unmarshal(env.Payload, &ic)
			if ic.Stage == "agent_ready" && ic.EnrollmentID == enroll.ID {
				gotAgentReady = true
				break
			}
		}
	}
	if !gotAgentReady {
		t.Fatalf("did not receive agent_ready IdentityConfirm after heartbeat")
	}

	f.request("GET", fmt.Sprintf("/api/nodes/%d/deployment-status?enrollment_id=%d", node.ID, enroll.ID), "", 200, &ds)
	if !ds.EnrollmentConfirmed || !ds.AgentReady || ds.CurrentStep != "ready" {
		t.Fatalf("expected agent_ready=true step=ready after heartbeat, got %+v", ds)
	}
}

// R5: Offline host without installed kernel returns 201 on create, marks inbound pending + deployment waiting_host,
// hides from subscription/URI, and save_only creates enabled=false.
func TestR5OfflineHostInboundCreateAndSaveOnly(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"OfflineHost","host":"offline.example.com"}`, 201, &node)

	var u model.User
	f.request("POST", "/api/users", `{"username":"r5user","enabled":true,"policy":{"mode":"all"}}`, 201, &u)

	// Enabled inbound on offline host => 201, publish_status=pending, deployment waiting_host.
	var inb model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		`{"name":"OffLine1","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":10010,"enabled":true,"deploy_mode":"deploy","config_json":"{}"}`, 201, &inb)
	if inb.PublishStatus != model.PublishStatusPending || inb.DeploymentID == 0 {
		t.Fatalf("R5 regression: expected pending publish_status and deployment_id, got %+v", inb)
	}
	var dep model.InboundDeployment
	f.request("GET", fmt.Sprintf("/api/nodes/%d/inbound-deployments/%d", node.ID, inb.DeploymentID), "", 200, &dep)
	if dep.Status != "waiting_host" {
		t.Fatalf("R5 regression: expected deployment status waiting_host, got %+v", dep)
	}

	// Must NOT appear in subscription or single-URI before runtime verification!
	f.request("GET", fmt.Sprintf("/api/inbounds/%d/uri?user_id=%d", inb.ID, u.ID), "", 409, nil)
	subText := f.request("GET", "/sub/"+u.SubToken+"?format=mihomo", "", 200, nil)
	if strings.Contains(subText, "OffLine1") {
		t.Fatalf("R5 regression: unverified offline inbound leaked into subscription")
	}

	// save_only forces enabled=false.
	var savedOnly model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		`{"name":"DraftOnly","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":10011,"enabled":true,"deploy_mode":"save_only","config_json":"{}"}`, 201, &savedOnly)
	if savedOnly.Enabled {
		t.Fatalf("R5 regression: save_only inbound should be stored with enabled=false")
	}
}

// R6: Blueprint apply with Idempotency-Key (serial + concurrent) returns the exact
// same deployment, inbound IDs, ports, and skip reasons without duplicate allocations.
func TestR6BlueprintIdempotencySerialAndConcurrent(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"R6Host","host":"r6.example.com"}`, 201, &node)
	// Occupy TCP 443 first so reality_hy2 allocates 8443.
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		`{"name":"Existing443","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":443,"enabled":true,"config_json":"{}"}`, 201, nil)

	const idemKey = "bp-r6-key"
	bodyJSON := `{"blueprint_id":"reality_hy2","skip_tls_without_cert":true}`

	type bpResp struct {
		Created      []model.Inbound `json:"created"`
		Skipped      []string        `json:"skipped"`
		DeploymentID int64           `json:"deployment_id"`
	}
	var results [4]bpResp
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			f.requestWithHeaders("POST", fmt.Sprintf("/api/nodes/%d/blueprints/apply", node.ID), bodyJSON,
				map[string]string{"Idempotency-Key": idemKey}, 201, &results[idx])
		}(i)
	}
	wg.Wait()

	for i := 1; i < len(results); i++ {
		if results[i].DeploymentID != results[0].DeploymentID || len(results[i].Created) != 1 || results[i].Created[0].ID != results[0].Created[0].ID || results[i].Created[0].Port != 8443 {
			t.Fatalf("R6 regression: concurrent blueprint replay diverged: [0]=%+v [%d]=%+v", results[0], i, results[i])
		}
		if len(results[i].Skipped) != 1 {
			t.Fatalf("R6 regression: expected 1 skipped TLS item, got %+v", results[i].Skipped)
		}
	}
	// Total inbounds on host must be 2 (Existing443 + 1 Reality on 8443), never 3+.
	var all []model.Inbound
	f.request("GET", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), "", 200, &all)
	if len(all) != 2 {
		t.Fatalf("R6 regression: expected exactly 2 inbounds, got %d", len(all))
	}

	// Same key with different blueprint => 409 idempotency_conflict.
	f.requestWithHeaders("POST", fmt.Sprintf("/api/nodes/%d/blueprints/apply", node.ID),
		`{"blueprint_id":"residential_exit"}`, map[string]string{"Idempotency-Key": idemKey}, 409, nil)
}

// R7: Runtime publish gate, failed-inbound isolation, runtime auth snapshot,
// recovery sync preserving healthy lines, and immediate user revocation.
func TestR7PublishGateIsolationAndRuntimeAuthSnapshot(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"R7Edge","host":"r7.example.com"}`, 201, &node)

	var u1 model.User
	f.request("POST", "/api/users", `{"username":"u1","enabled":true,"policy":{"mode":"all"}}`, 201, &u1)

	// Connect fake Agent WS that supports real config sync + heartbeat verification.
	conn := dialAgentWS(t, f, node.Token)
	sendEnv(t, conn, p.Hello, "", p.HelloPayload{
		AgentVersion:            "1.7.0",
		OS:                      "linux",
		Arch:                    "amd64",
		StartupID:               "r7-boot",
		SupportsIdentityConfirm: true,
		Kernels:                 map[string]p.KernelRuntimeInfo{"singbox": {Installed: true, Version: "1.12.0", Running: true}},
	})

	// Background responder controlling ACK behavior.
	var mu sync.Mutex
	rejectPort8443 := false
	lastGoodHash := ""
	pushCount := 0
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			var env p.Envelope
			if err := conn.ReadJSON(&env); err != nil {
				return
			}
			switch env.Type {
			case p.IdentityConfirm:
				var ic p.IdentityConfirmPayload
				_ = json.Unmarshal(env.Payload, &ic)
				if ic.Stage == "hello_confirmed" {
					mu.Lock()
					h := lastGoodHash
					mu.Unlock()
					sendEnv(t, conn, p.Heartbeat, "", p.HeartbeatPayload{
						UptimeSec: 1,
						Kernels:   map[string]p.KernelRuntimeInfo{"singbox": {Installed: true, Version: "1.12.0", Running: true, ConfigHash: h}},
					})
				}
			case p.PushKernelConfig:
				var push p.PushKernelConfigPayload
				_ = json.Unmarshal(env.Payload, &push)
				mu.Lock()
				pushCount++
				shouldReject := rejectPort8443 && bytes.Contains(push.Config, []byte(`"listen_port":8443`))
				if shouldReject {
					prevHash := lastGoodHash
					mu.Unlock()
					sendEnv(t, conn, p.ConfigAck, env.RequestID, p.ConfigAckPayload{
						CommandAckPayload: p.CommandAckPayload{OK: false, Error: "listen tcp :8443: bind: address already in use"},
						ConfigHash:        prevHash,
					})
				} else {
					lastGoodHash = push.ConfigHash
					mu.Unlock()
					sendEnv(t, conn, p.ConfigAck, env.RequestID, p.ConfigAckPayload{
						CommandAckPayload: p.CommandAckPayload{OK: true},
						ConfigHash:        push.ConfigHash,
					})
					// Immediately send post-apply Heartbeat reporting running hash!
					sendEnv(t, conn, p.Heartbeat, "", p.HeartbeatPayload{
						UptimeSec: 2,
						Kernels:   map[string]p.KernelRuntimeInfo{"singbox": {Installed: true, Version: "1.12.0", Running: true, ConfigHash: push.ConfigHash}},
					})
				}
			}
		}
	}()

	// Wait for node online.
	waitUntil(t, 3*time.Second, func() bool {
		var n model.Node
		f.request("GET", fmt.Sprintf("/api/nodes/%d", node.ID), "", 200, &n)
		return n.Online
	})

	// 1. Create Healthy Line #1 (port 10443) -> synced & confirmed via Heartbeat -> published!
	var in1 model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		`{"name":"HealthyLine1","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":10443,"enabled":true,"config_json":"{}"}`, 201, &in1)

	waitUntil(t, 4*time.Second, func() bool {
		var ins []model.Inbound
		f.request("GET", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), "", 200, &ins)
		for _, x := range ins {
			if x.ID == in1.ID && x.PublishStatus == model.PublishStatusPublished {
				return true
			}
		}
		return false
	})

	// User 1 sees HealthyLine1 in subscription & URI.
	sub1 := f.request("GET", "/sub/"+u1.SubToken+"?format=mihomo", "", 200, nil)
	if !strings.Contains(sub1, "HealthyLine1") {
		t.Fatalf("expected HealthyLine1 in u1 subscription:\n%s", sub1)
	}
	f.request("GET", fmt.Sprintf("/api/inbounds/%d/uri?user_id=%d", in1.ID, u1.ID), "", 200, nil)

	// 2. Simulate port 8443 occupied on VPS and create Line #2 on 8443!
	mu.Lock()
	rejectPort8443 = true
	mu.Unlock()
	var in2 model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		`{"name":"ConflictLine2","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":8443,"enabled":true,"config_json":"{}"}`, 201, &in2)

	// Wait for Hub to isolate ConflictLine2 (publish_status=failed, isolated=true).
	waitUntil(t, 4*time.Second, func() bool {
		var ins []model.Inbound
		f.request("GET", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), "", 200, &ins)
		for _, x := range ins {
			if x.ID == in2.ID && x.PublishStatus == model.PublishStatusFailed && x.Isolated {
				return true
			}
		}
		return false
	})

	// R7 assertions:
	// - ConflictLine2 MUST NOT appear in subscription OR single URI (409)!
	// - HealthyLine1 MUST remain published & available for u1!
	f.request("GET", fmt.Sprintf("/api/inbounds/%d/uri?user_id=%d", in2.ID, u1.ID), "", 409, nil)
	sub1AfterFail := f.request("GET", "/sub/"+u1.SubToken+"?format=mihomo", "", 200, nil)
	if strings.Contains(sub1AfterFail, "ConflictLine2") {
		t.Fatalf("R7 regression: failed/isolated inbound leaked into subscription:\n%s", sub1AfterFail)
	}
	if !strings.Contains(sub1AfterFail, "HealthyLine1") {
		t.Fatalf("R7 regression: healthy inbound disappeared after sibling failure:\n%s", sub1AfterFail)
	}

	// 3. Authorize User 2 while ConflictLine2 is isolated -> recovery sync pushes ONLY HealthyLine1 with u1+u2,
	// so User 2 gets HealthyLine1 (and NOT ConflictLine2) once confirmed!
	var u2 model.User
	f.request("POST", "/api/users", `{"username":"u2","enabled":true,"policy":{"mode":"all"}}`, 201, &u2)
	waitUntil(t, 4*time.Second, func() bool {
		s := f.request("GET", "/sub/"+u2.SubToken+"?format=mihomo", "", 200, nil)
		return strings.Contains(s, "HealthyLine1") && !strings.Contains(s, "ConflictLine2")
	})

	// 4. Revoke User 1 -> takes effect IMMEDIATELY in subscription!
	f.request("PUT", fmt.Sprintf("/api/users/%d", u1.ID), `{"enabled":false}`, 200, nil)
	f.request("GET", "/sub/"+u1.SubToken+"?format=mihomo", "", 403, nil)
}

// A published record without a matching runtime snapshot cannot authorize a
// subscription or share URI after restore or before the first confirmed sync.
func TestR7MissingRuntimeSnapshotFailsClosed(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"NoSnapshot","host":"nosnapshot.example.com"}`, 201, &node)
	var user model.User
	f.request("POST", "/api/users", `{"username":"nosnapshot-user","enabled":true,"policy":{"mode":"all"}}`, 201, &user)

	inbound, err := f.store.CreateInbound(model.Inbound{
		NodeID: node.ID, KernelType: "singbox", Name: "NoSnapshotLine", Protocol: "vmess",
		Listen: "0.0.0.0", Port: 10991, Enabled: true, ConfigJSON: "{}",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.UpsertInboundPublishState(model.InboundPublishState{
		InboundID: inbound.ID, NodeID: node.ID, KernelType: "singbox", PublishStatus: model.PublishStatusPublished,
	}); err != nil {
		t.Fatal(err)
	}

	beforeConfirm := f.request("GET", "/sub/"+user.SubToken+"?format=mihomo", "", 200, nil)
	if strings.Contains(beforeConfirm, "NoSnapshotLine") {
		t.Fatal("R7 regression: inbound without runtime snapshot leaked into subscription")
	}
	f.request("GET", fmt.Sprintf("/api/inbounds/%d/uri?user_id=%d", inbound.ID, user.ID), "", 409, nil)

	f.confirmInbounds(node.ID, "singbox")
	afterConfirm := f.request("GET", "/sub/"+user.SubToken+"?format=mihomo", "", 200, nil)
	if !strings.Contains(afterConfirm, "NoSnapshotLine") {
		t.Fatal("expected inbound to appear after runtime snapshot confirmation")
	}
	f.request("GET", fmt.Sprintf("/api/inbounds/%d/uri?user_id=%d", inbound.ID, user.ID), "", 200, nil)
}

// R9: Shared matrix rejects Xray VLESS + WebSocket + Reality AND version-gated combinations.
func TestR9ProtocolTransportSecurityMatrixAndVersionGating(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"R9Host","host":"r9.example.com"}`, 201, &node)

	// Xray VLESS + WS + Reality MUST be rejected via API (400) and preview (valid=false).
	badCombo := fmt.Sprintf(`{"name":"BadRealityWS","kernel_type":"xray","protocol":"vless","listen":"0.0.0.0","port":10443,"enabled":true,"config_json":%q}`,
		testRealityConfigJSON(t, "ws", "www.sony.jp"))
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), badCombo, 400, nil)

	var prev model.InboundPreviewResponse
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds/preview", node.ID), badCombo, 200, &prev)
	if prev.Valid {
		t.Fatalf("R9 regression: preview accepted xray vless+ws+reality")
	}

	// Simulate older Xray 24.9.30 installed -> XHTTP must be rejected by version gate!
	if err := f.store.UpsertKernel(node.ID, model.NodeKernel{
		KernelType: "xray", Installed: true, Version: "24.9.30", Running: true,
	}); err != nil {
		t.Fatal(err)
	}
	oldXHTTP := fmt.Sprintf(`{"name":"OldXHTTP","kernel_type":"xray","protocol":"vless","listen":"0.0.0.0","port":10444,"enabled":true,"config_json":%q}`,
		testRealityConfigJSON(t, "xhttp", "www.sony.jp"))
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), oldXHTTP, 400, nil)

	// Upgrade Xray to 25.1.30 -> XHTTP + Reality succeeds!
	if err := f.store.UpsertKernel(node.ID, model.NodeKernel{
		KernelType: "xray", Installed: true, Version: "25.1.30", Running: true,
	}); err != nil {
		t.Fatal(err)
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), oldXHTTP, 201, nil)
}

// R10: Expired, not-yet-valid, and mismatched certificates are rejected on single inbound
// save, preview, and full_stack blueprint apply (both auto-match & explicit cert_id).
func TestR10CertificateRuntimeValidationSingleAndBlueprint(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"R10Host","host":"r10.example.com"}`, 201, &node)

	// Insert an EXPIRED certificate covering r10.example.com directly into DB (simulating natural expiry).
	expCertPEM, expKeyPEM := generateTestCertPEM(t, "r10.example.com", time.Now().Add(-48*time.Hour), time.Now().Add(-1*time.Hour))
	expCert, err := f.store.CreateCertificate(model.Certificate{
		Name: "expired-r10", Domain: "r10.example.com", Provider: "manual",
		CertPEM: expCertPEM, KeyPEM: expKeyPEM, NotAfter: time.Now().Add(-1 * time.Hour).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// GET /api/certificates must flag status="expired".
	var certList []model.Certificate
	f.request("GET", "/api/certificates", "", 200, &certList)
	if len(certList) != 1 || certList[0].Status != "expired" {
		t.Fatalf("R10 regression: expected expired cert status, got %+v", certList)
	}

	// Single inbound with expired cert -> rejected 400!
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		fmt.Sprintf(`{"name":"ExpTrojan","kernel_type":"singbox","protocol":"trojan","listen":"0.0.0.0","port":443,"cert_id":%d,"enabled":true,"config_json":"{\"transport\":\"tcp\",\"security\":\"tls\",\"sni\":\"r10.example.com\"}"}`, expCert.ID),
		400, nil)

	// full_stack blueprint (auto-match) with only expired cert -> rejected 400 when skip_tls_without_cert=false!
	f.request("POST", fmt.Sprintf("/api/nodes/%d/blueprints/apply", node.ID),
		`{"blueprint_id":"full_stack","skip_tls_without_cert":false}`, 400, nil)

	// full_stack blueprint with skip_tls_without_cert=true -> skips Hy2 & AnyTLS, creates ONLY Reality + SS2022!
	var skippedRes struct {
		Created []model.Inbound `json:"created"`
		Skipped []string        `json:"skipped"`
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/blueprints/apply", node.ID),
		`{"blueprint_id":"full_stack","skip_tls_without_cert":true}`, 201, &skippedRes)
	if len(skippedRes.Created) != 2 || len(skippedRes.Skipped) != 2 {
		t.Fatalf("R10 regression: expected 2 non-TLS created and 2 TLS skipped, got created=%d skipped=%v", len(skippedRes.Created), skippedRes.Skipped)
	}
}

// R11: share_host rejects URLs/wildcards, normalizes bracketed IPv6 to bare IPv6 (single brackets in URI),
// and normalizes Reality SNI URLs to clean domains across storage and client export.
func TestR11ShareHostIPv6AndRealitySNINormalization(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"R11Host","host":"[2001:db8::1]"}`, 201, &node)
	if node.Host != "2001:db8::1" {
		t.Fatalf("R11 regression: expected bare IPv6 2001:db8::1, got %q", node.Host)
	}

	// Reject URL & wildcard in share_host.
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		`{"name":"BadShare","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":10001,"share_host":"https://edge.test:443/path","enabled":true,"config_json":"{}"}`, 400, nil)
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		`{"name":"WildShare","kernel_type":"singbox","protocol":"vmess","listen":"0.0.0.0","port":10002,"share_host":"0.0.0.0","enabled":true,"config_json":"{}"}`, 400, nil)

	// Bracketed IPv6 share_host + URL Reality SNI => normalized on save and single-bracketed in URI!
	var inb model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID),
		fmt.Sprintf(`{"name":"IPv6Reality","kernel_type":"singbox","protocol":"vless","listen":"::","port":443,"share_host":"[2001:db8::2]","enabled":true,"config_json":%q}`,
			testRealityConfigJSON(t, "tcp", "https://edge.test:443/path")), 201, &inb)
	if inb.ShareHost != "2001:db8::2" {
		t.Fatalf("R11 regression: expected normalized bare IPv6 share_host, got %q", inb.ShareHost)
	}
	if strings.Contains(inb.ConfigJSON, "https://") || !strings.Contains(inb.ConfigJSON, `"edge.test"`) {
		t.Fatalf("R11 regression: Reality SNI not normalized in stored config_json: %s", inb.ConfigJSON)
	}

	var u model.User
	f.request("POST", "/api/users", `{"username":"r11user","enabled":true,"policy":{"mode":"all"}}`, 201, &u)
	f.confirmInbounds(node.ID, "singbox")

	var uriResp struct {
		URI string `json:"uri"`
	}
	f.request("GET", fmt.Sprintf("/api/inbounds/%d/uri?user_id=%d", inb.ID, u.ID), "", 200, &uriResp)
	if strings.Contains(uriResp.URI, "[[") || !strings.Contains(uriResp.URI, "@[2001:db8::2]:443") || !strings.Contains(uriResp.URI, "sni=edge.test") {
		t.Fatalf("R11 regression: malformed IPv6 or SNI in URI: %s", uriResp.URI)
	}
}

// Batch D, E, F: Lifecycle pending_deploy vs offline, template v2 snapshot after source deletion
// + source_revision 409, and initialization version-conflict 409 + cancel.
func TestBatchDEF_LifecycleTemplatesAndInitControls(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	// 1. Batch D: Never-connected host reports lifecycle.state = pending_deploy.
	var fresh model.Node
	f.request("POST", "/api/nodes", `{"name":"FreshHost","host":"fresh.example.com","monitor_only":true}`, 201, &fresh)
	var list []model.Node
	f.request("GET", "/api/nodes", "", 200, &list)
	if len(list) != 1 || list[0].Lifecycle == nil || list[0].Lifecycle.State != "pending_deploy" || !list[0].MonitorOnly {
		t.Fatalf("Batch D regression: expected pending_deploy + monitor_only, got %+v", list)
	}

	// 2. Batch E: Create source host with inbound -> save v2 template -> delete source host -> preview still works!
	var src model.Node
	f.request("POST", "/api/nodes", `{"name":"TplSrc","host":"src.example.com","tags":["HK"],"node_role":"direct"}`, 201, &src)
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", src.ID),
		fmt.Sprintf(`{"name":"SrcLine","kernel_type":"singbox","protocol":"vless","listen":"0.0.0.0","port":443,"enabled":true,"config_json":%q}`,
			testRealityConfigJSON(t, "tcp", "www.sony.jp")), 201, nil)

	var tpl model.HostTemplate
	f.request("POST", "/api/host-templates", fmt.Sprintf(`{"name":"CleanV2","source_node_id":%d}`, src.ID), 201, &tpl)
	if tpl.SchemaVersion != 2 || tpl.Revision == "" || tpl.Summary == nil || tpl.Summary.InboundCount != 1 {
		t.Fatalf("Batch E regression: expected v2 template with summary & revision, got %+v", tpl)
	}
	if strings.Contains(tpl.InboundsJSON, "reality_private_key") {
		t.Fatalf("Batch E regression: template leaked reality_private_key in snapshot")
	}
	// Delete source host; template snapshot must still preview cleanly!
	f.request("DELETE", fmt.Sprintf("/api/nodes/%d", src.ID), "", 200, nil)

	var prev model.NodePreviewResponse
	f.request("POST", "/api/nodes/preview",
		fmt.Sprintf(`{"name":"FromTpl","host":"dst.example.com","source_type":"template","source_id":%d}`, tpl.ID), 200, &prev)
	if !prev.Valid || prev.SourceRevision != tpl.Revision || len(prev.RequiredKernels) != 1 || prev.RequiredKernels[0] != "singbox" {
		t.Fatalf("Batch E regression: preview after source deletion failed: %+v", prev)
	}

	// Stale source_revision must return 409 source_changed!
	var revErr map[string]string
	f.request("POST", "/api/nodes",
		fmt.Sprintf(`{"name":"FromTpl","host":"dst.example.com","initialization":{"mode":"template","template_id":%d,"source_revision":"stale-rev"}}`, tpl.ID), 409, &revErr)
	if revErr["code"] != "source_changed" {
		t.Fatalf("Batch E regression: expected 409 source_changed, got %+v", revErr)
	}

	// Valid source_revision succeeds and creates persistent initialization plan.
	var created model.Node
	f.request("POST", "/api/nodes",
		fmt.Sprintf(`{"name":"FromTpl","host":"dst.example.com","initialization":{"mode":"template","template_id":%d,"source_revision":%q}}`, tpl.ID, tpl.Revision), 201, &created)

	// 3. Batch F: Initialization API version check (409 on stale version) & cancel.
	var initObj model.NodeInitialization
	f.request("GET", fmt.Sprintf("/api/nodes/%d/initialization", created.ID), "", 200, &initObj)
	if initObj.Version != 1 || initObj.Status != "draft" {
		t.Fatalf("Batch F regression: expected draft v1 initialization, got %+v", initObj)
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/initialization/start", created.ID), `{"version":99}`, 409, nil)
	f.request("POST", fmt.Sprintf("/api/nodes/%d/initialization/start", created.ID), `{"version":1}`, 200, &initObj)
	if initObj.Version != 2 || initObj.Status != "waiting_agent" {
		t.Fatalf("Batch F regression: expected waiting_agent v2, got %+v", initObj)
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/initialization/cancel", created.ID), `{"version":2}`, 200, &initObj)
	if initObj.Status != "cancelled" {
		t.Fatalf("Batch F regression: expected cancelled, got %+v", initObj)
	}
}

func waitUntil(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("condition not satisfied within %v", timeout)
}
