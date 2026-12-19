package hub_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/agent"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func Test3B_3C_3D_T07_OneTimeEnrollmentCandidatePromotionAndDiagnostics(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"enroll-edge","host":"198.51.100.41","enabled":true}`, 201, &node)

	// 1) Issue first enrollment code, then re-issue -> first code must be revoked.
	var e1, e2 model.AgentEnrollment
	f.request("POST", fmt.Sprintf("/api/nodes/%d/enrollments", node.ID), `{"deploy_method":"systemd"}`, 201, &e1)
	if e1.EnrollCode == "" || e1.InstallInfo == nil || !strings.Contains(e1.InstallInfo.SystemdCmd, "--enroll-code") {
		t.Fatalf("expected one-time enrollment command, got %+v", e1)
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/enrollments", node.ID), `{"deploy_method":"docker"}`, 201, &e2)
	if e2.EnrollCode == "" || e2.EnrollCode == e1.EnrollCode {
		t.Fatalf("expected distinct re-issued enrollment code")
	}

	// Mark e2 copied and verify deployment-status timeline reflects generated + copied.
	f.request("POST", fmt.Sprintf("/api/nodes/%d/enrollments/%d/copied", node.ID, e2.ID), "", 200, nil)
	var ds model.DeploymentStatus
	f.request("GET", fmt.Sprintf("/api/nodes/%d/deployment-status", node.ID), "", 200, &ds)
	if ds.Online || ds.Steps[0].Status != "done" || ds.Steps[1].Status != "done" || ds.Steps[2].Status != "active" {
		t.Fatalf("unexpected deployment timeline after copy: %+v", ds.Steps)
	}

	// The previous Agent can reconnect without consuming the new install code.
	previous := userOpsSocket(t, f, node)
	f.request("GET", fmt.Sprintf("/api/nodes/%d/deployment-status", node.ID), "", 200, &ds)
	if ds.Steps[2].Status != "active" {
		t.Fatalf("previous Agent verified new deployment: %+v", ds.Steps)
	}
	previous.Close()

	// Revoked first code must be rejected with 401.
	resRevoked, err := f.client.Post(f.url+"/api/agent/enroll", "application/json",
		strings.NewReader(fmt.Sprintf(`{"code":%q,"candidate_token":"0123456789abcdef0123456789abcdef"}`, e1.EnrollCode)))
	if err != nil {
		t.Fatal(err)
	}
	resRevoked.Body.Close()
	if resRevoked.StatusCode != 401 {
		t.Fatalf("expected 401 for revoked enrollment code, got %d", resRevoked.StatusCode)
	}

	// 2) Concurrent redemption of e2 -> only ONE succeeds (200), second gets 409!
	var wg sync.WaitGroup
	start := make(chan struct{})
	codes := make([]int, 2)
	tokens := []string{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			res, err := f.client.Post(f.url+"/api/agent/enroll", "application/json",
				strings.NewReader(fmt.Sprintf(`{"code":%q,"candidate_token":%q,"agent_version":"1.5.3"}`, e2.EnrollCode, tokens[idx])))
			if err != nil {
				t.Errorf("enroll err: %v", err)
				return
			}
			codes[idx] = res.StatusCode
			res.Body.Close()
		}(i)
	}
	close(start)
	wg.Wait()

	var winnerToken string
	wins, conflicts := 0, 0
	for i, c := range codes {
		if c == 200 {
			wins++
			winnerToken = tokens[i]
		} else if c == 409 {
			conflicts++
		} else {
			t.Fatalf("unexpected concurrent enroll status %d", c)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("expected 1 win + 1 conflict, got %v", codes)
	}

	// 3) Connect with candidate token via WebSocket and send Hello -> Hub promotes candidate token to nodes.token!
	wsURL := "ws" + strings.TrimPrefix(f.url, "http") + "/ws/agent"
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer " + winnerToken}})
	if err != nil {
		t.Fatalf("candidate WS dial failed: %v", err)
	}
	defer ws.Close()
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{AgentVersion: "1.5.3", OS: "linux", Arch: "amd64"})
	if err := ws.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	// Wait briefly for Hub to process Hello and promote candidate token.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		f.request("GET", fmt.Sprintf("/api/nodes/%d/deployment-status", node.ID), "", 200, &ds)
		if ds.ReadyForKernels && ds.AgentVersion == "1.5.3" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !ds.ReadyForKernels || ds.SessionID == "" || ds.AgentVersion != "1.5.3" {
		t.Fatalf("deployment not verified after candidate Hello: %+v", ds)
	}
	updatedNode, err := f.store.GetNode(node.ID)
	if err != nil || updatedNode.Token != winnerToken {
		t.Fatalf("candidate token was not promoted to node.Token: got=%q want=%q", updatedNode.Token, winnerToken)
	}

	// 4) Test Agent ResolveEnrollment helper persisting candidate identity before calling Hub.
	var e3 model.AgentEnrollment
	f.request("POST", fmt.Sprintf("/api/nodes/%d/enrollments", node.ID), `{"deploy_method":"systemd"}`, 201, &e3)
	agDir := t.TempDir()
	agClient := &agent.Client{Config: config.AgentConfig{
		HubURL:            f.url,
		EnrollCode:        e3.EnrollCode,
		DataDir:           agDir,
		HeartbeatInterval: time.Second,
		TrafficInterval:   time.Second,
	}}
	tok1, err := agClient.ResolveEnrollment(context.Background(), f.client)
	if err != nil || len(tok1) < 32 {
		t.Fatalf("Agent ResolveEnrollment failed: tok=%q err=%v", tok1, err)
	}
	// Simulate lost response retry: second call with same EnrollCode gets 409 from Hub
	// and cleanly returns the exact persisted candidate token!
	tok2, err := agClient.ResolveEnrollment(context.Background(), f.client)
	if err != nil || tok2 != tok1 {
		t.Fatalf("Agent lost-response retry should recover persisted candidate token: tok1=%q tok2=%q err=%v", tok1, tok2, err)
	}
}

func Test3E_T08_MaintenanceModeAndConfigImport(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"maint-node","host":"198.51.100.51","enabled":true}`, 201, &node)
	var cert model.Certificate
	f.request("POST", "/api/certificates", `{"name":"mc","domain":"maint.test","provider":"self_signed"}`, 201, &cert)
	in1, err := f.store.CreateInbound(model.Inbound{NodeID: node.ID, Name: "maint-vless", KernelType: "singbox", Protocol: "vless", Port: 443, CertID: &cert.ID, ConfigJSON: `{"security":"tls"}`, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	// Two groups sharing this host, with one user in BOTH groups -> impact must deduplicate users!
	var g1, g2 model.PolicyGroup
	f.request("POST", "/api/policy-groups", fmt.Sprintf(`{"name":"Team-A","policy":{"mode":"filtered","node_ids":[%d]}}`, node.ID), 201, &g1)
	f.request("POST", "/api/policy-groups", fmt.Sprintf(`{"name":"Team-B","policy":{"mode":"filtered","inbound_ids":[%d]}}`, in1.ID), 201, &g2)
	var u1 model.User
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"shared-rider","enabled":true,"policy_group_id":%d}`, g1.ID), 201, &u1)
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/members", g2.ID), fmt.Sprintf(`{"user_id":%d}`, u1.ID), 201, nil)

	var impact model.MaintenanceImpactPreview
	f.request("GET", fmt.Sprintf("/api/nodes/%d/maintenance/preview", node.ID), "", 200, &impact)
	if impact.AffectedUserCount != 1 || len(impact.AffectedGroups) != 2 {
		t.Fatalf("expected 1 deduplicated user across 2 groups, got %+v", impact)
	}

	// Start maintenance excluding host from subscription until now+2s.
	endsAt := time.Now().Add(2 * time.Second).Unix()
	var mw model.MaintenanceWindow
	f.request("PUT", fmt.Sprintf("/api/nodes/%d/maintenance", node.ID),
		fmt.Sprintf(`{"reason":"kernel upgrade","ends_at":%d,"pause_alerts":true,"pause_probes":true,"exclude_from_sub":true}`, endsAt), 200, &mw)
	if mw.Status != "active" || !mw.ExcludeFromSub || mw.AffectedUserCount != 1 {
		t.Fatalf("unexpected maintenance window: %+v", mw)
	}

	// While under maintenance with exclude_from_sub=true, subscription excludes this node.
	res, err := f.client.Get(f.url + "/sub/" + u1.SubToken + "?format=uri")
	if err != nil {
		t.Fatal(err)
	}
	var bodyBytes []byte
	bodyBytes = make([]byte, 4096)
	nRead, _ := res.Body.Read(bodyBytes)
	res.Body.Close()
	if strings.Contains(string(bodyBytes[:nRead]), "maint-vless") {
		t.Fatalf("node excluded by maintenance leaked into subscription")
	}

	// Simulate Hub restart / time passing past ends_at -> ReconcileMaintenanceWindows auto-recovers!
	_, ended, err := f.store.ReconcileMaintenanceWindows(endsAt + 10)
	if err != nil || len(ended) != 1 {
		t.Fatalf("expected 1 ended maintenance window after reconciliation, got %+v err=%v", ended, err)
	}
	activeNow, err := f.store.ActiveMaintenanceForNode(node.ID, endsAt+10)
	if err != nil || activeNow != nil {
		t.Fatalf("maintenance should have ended automatically: %+v", activeNow)
	}

	// Config import preview & atomic apply (port 443 conflicts with in1, port 8443 vmess succeeds, direct ignored).
	sampleSB := `{"inbounds":[
		{"type":"vless","tag":"conflict-443","listen":"0.0.0.0","listen_port":443},
		{"type":"vmess","tag":"imported-8443","listen":"0.0.0.0","listen_port":8443},
		{"type":"direct","tag":"ignored-direct","listen":"127.0.0.1","listen_port":1080}
	]}`
	payload, _ := json.Marshal(map[string]string{"kernel_type": "singbox", "content": sampleSB})
	var preview model.ConfigImportPreview
	f.request("POST", fmt.Sprintf("/api/nodes/%d/import-config/preview", node.ID), string(payload), 200, &preview)
	if len(preview.Supported) != 1 || len(preview.Conflicts) != 1 || len(preview.Ignored) != 1 {
		t.Fatalf("unexpected config import preview: %+v", preview)
	}
	var applyOut struct {
		Imported []model.Inbound `json:"imported"`
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/import-config/apply", node.ID), string(payload), 201, &applyOut)
	if len(applyOut.Imported) != 1 || applyOut.Imported[0].Port != 8443 {
		t.Fatalf("unexpected config import apply output: %+v", applyOut)
	}
}

func TestEnrollmentRetriesAroundCommit(t *testing.T) {
	for _, after := range []bool{false, true} {
		t.Run(fmt.Sprintf("after_commit=%v", after), func(t *testing.T) {
			f := setup(t)
			node, err := f.store.CreateNode(model.Node{Name: "edge", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			code, err := f.store.IssueAgentEnrollment(node.ID, "systemd", time.Minute*10)
			if err != nil {
				t.Fatal(err)
			}
			var posts atomic.Int32
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/agent/enroll" && posts.Add(1) == 1 {
					if after {
						f.s.ServeHTTP(httptest.NewRecorder(), r)
					}
					panic(http.ErrAbortHandler)
				}
				f.s.ServeHTTP(w, r)
			}))
			defer gateway.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			client := agent.Client{Config: config.AgentConfig{HubURL: gateway.URL, EnrollCode: code.EnrollCode, DataDir: t.TempDir(), HeartbeatInterval: time.Second}}
			done := make(chan error, 1)
			go func() { done <- client.Run(ctx) }()
			for ctx.Err() == nil {
				latest, err := f.store.LatestAgentEnrollment(node.ID)
				if err != nil {
					t.Fatal(err)
				}
				if latest != nil && latest.ID == code.ID && latest.Status == "verified" {
					cancel()
					if err := <-done; err != nil {
						t.Fatal(err)
					}
					want := int32(2)
					if after {
						want = 1
					}
					if posts.Load() != want {
						t.Fatalf("registration calls %d, want %d", posts.Load(), want)
					}
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Fatalf("candidate not verified: %v", <-done)
		})
	}
}
