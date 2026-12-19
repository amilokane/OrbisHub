package hub_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/hub"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func Test3A_T01_LegacySchema9MigrationAndRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy_v9.db")
	// 1) Open fresh store, then roll the SQLite file back to an authentic Schema 9
	//    state by recreating v9-shaped tables and setting schema_migrations=9.
	s0, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// Create two nodes & two inbounds to verify exact authorization equivalence.
	n1, err := s0.CreateNode(model.Node{Name: "node-1", Host: "198.51.100.11", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	n2, err := s0.CreateNode(model.Node{Name: "node-2", Host: "198.51.100.12", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	cert, err := s0.CreateCertificate(model.Certificate{Name: "c1", Domain: "edge.test", Provider: "self_signed", CertPEM: "CERT", KeyPEM: "KEY", NotAfter: time.Now().Add(365 * 24 * time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	in1, err := s0.CreateInbound(model.Inbound{NodeID: n1.ID, Name: "n1-vless", KernelType: "singbox", Protocol: "vless", Port: 443, CertID: &cert.ID, ConfigJSON: `{"security":"tls"}`, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	in2, err := s0.CreateInbound(model.Inbound{NodeID: n2.ID, Name: "n2-trojan", KernelType: "xray", Protocol: "trojan", Port: 8443, CertID: &cert.ID, ConfigJSON: `{"security":"tls"}`, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an authentic pre-upgrade Schema 9 state directly in SQLite:
	// - drop v10 tables, remove schema_migrations=10, insert v9 rows for group G1,
	//   User A (ungrouped permanent unlimited), and User B (in G1 with custom policy & quota).
	futureExp := time.Now().Add(30 * 24 * time.Hour).Unix()
	g1Policy, _ := json.Marshal(model.AccessPolicy{Mode: "filtered", NodeIDs: []int64{n1.ID}})
	bCustomPolicy, _ := json.Marshal(model.AccessPolicy{Mode: "filtered", NodeIDs: []int64{n1.ID}, InboundIDs: []int64{in1.ID}, MaxOnlineIPs: 2})
	now := time.Now().UTC()

	for _, stmt := range []string{
		`DROP TABLE IF EXISTS membership_idempotency_keys`,
		`DROP TABLE IF EXISTS traffic_ledger`,
		`DROP TABLE IF EXISTS entitlement_intervals`,
		`DROP TABLE IF EXISTS group_memberships`,
		`DELETE FROM schema_migrations WHERE version >= 10`,
	} {
		if _, err := s0.DB.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	resG, err := s0.DB.Exec(`INSERT INTO policy_groups(name,description,policy_json,traffic_limit,reset_day,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
		"LegacyGroup", "v9 preset", string(g1Policy), int64(100<<30), 5, now, now)
	if err != nil {
		t.Fatal(err)
	}
	g1ID, _ := resG.LastInsertId()

	resA, err := s0.DB.Exec(`INSERT INTO users(username,sub_token,uuid,password,enabled,traffic_limit,traffic_used,upload_used,download_used,reset_day,expire_at,suspended_until,policy_group_id,personal_access_disabled,policy_json,remark,created_at,updated_at) VALUES(?,?,?,?,1,0,123456,23456,100000,1,0,0,NULL,0,'{"mode":"all"}','ungrouped',?,?)`,
		"userA", "tok-userA-v9", uuid.NewString(), "passA", now, now)
	if err != nil {
		t.Fatal(err)
	}
	userAID, _ := resA.LastInsertId()

	resB, err := s0.DB.Exec(`INSERT INTO users(username,sub_token,uuid,password,enabled,traffic_limit,traffic_used,upload_used,download_used,reset_day,expire_at,suspended_until,policy_group_id,personal_access_disabled,policy_json,remark,created_at,updated_at) VALUES(?,?,?,?,1,?,?,?, ?,15,?,0,?,0,?,'custom-member',?,?)`,
		"userB", "tok-userB-v9", uuid.NewString(), "passB", int64(50<<30), int64(10<<30), int64(4<<30), int64(6<<30), futureExp, g1ID, string(bCustomPolicy), now, now)
	if err != nil {
		t.Fatal(err)
	}
	userBID, _ := resB.LastInsertId()
	if err := s0.Close(); err != nil {
		t.Fatal(err)
	}

	// 2) Reopen twice to run Schema 9 -> Schema 10 migration and verify restart idempotency.
	for attempt := 1; attempt <= 2; attempt++ {
		st, err := db.Open(dbPath)
		if err != nil {
			t.Fatalf("open attempt %d failed: %v", attempt, err)
		}
		uA, err := st.GetUser(userAID)
		if err != nil {
			t.Fatal(err)
		}
		uB, err := st.GetUser(userBID)
		if err != nil {
			t.Fatal(err)
		}
		if uA.SubToken != "tok-userA-v9" || uA.TrafficUsed != 123456 || uA.PersonalAccessDisabled || len(uA.Memberships) != 0 {
			t.Fatalf("attempt %d: userA migrated incorrectly: %+v", attempt, uA)
		}
		if uB.SubToken != "tok-userB-v9" || uB.TrafficUsed != int64(10<<30) || !uB.PersonalAccessDisabled || len(uB.Memberships) != 1 {
			t.Fatalf("attempt %d: userB migrated incorrectly: %+v", attempt, uB)
		}
		mB := uB.Memberships[0]
		if mB.GroupID != g1ID || mB.Source != model.MembershipSourceLegacyCompat || mB.QuotaSource != model.QuotaSourceLegacyUser ||
			!mB.PolicyCustomized || !mB.QuotaCustomized || mB.ExpireAt != futureExp || mB.TrafficLimit != int64(50<<30) || mB.TrafficUsed != int64(10<<30) ||
			mB.Policy.MaxOnlineIPs != 2 || !slices.Equal(mB.Policy.InboundIDs, []int64{in1.ID}) {
			t.Fatalf("attempt %d: userB legacy_compat membership mismatch: %+v", attempt, mB)
		}

		// Verify real kernel authorization on both nodes matches pre-upgrade semantics.
		auth1, err := st.AuthorizedUsers(n1, []model.Inbound{in1})
		if err != nil {
			t.Fatal(err)
		}
		auth2, err := st.AuthorizedUsers(n2, []model.Inbound{in2})
		if err != nil {
			t.Fatal(err)
		}
		idsOf := func(us []model.User) []int64 {
			out := make([]int64, len(us))
			for i, u := range us {
				out[i] = u.ID
			}
			return out
		}
		if !slices.Equal(idsOf(auth1[in1.ID]), []int64{userAID, userBID}) {
			t.Fatalf("attempt %d: node1 authorized users = %v, want [%d %d]", attempt, idsOf(auth1[in1.ID]), userAID, userBID)
		}
		if !slices.Equal(idsOf(auth2[in2.ID]), []int64{userAID}) {
			t.Fatalf("attempt %d: node2 authorized users = %v, want [%d]", attempt, idsOf(auth2[in2.ID]), userAID)
		}

		if attempt == 2 {
			// Verify single-source traffic booking for migrated legacy_compat userB (no double counting).
			_, err = st.BookBatch(n1.ID, p.TrafficBatchPayload{
				Stream:   uuid.NewString(),
				Sequence: 1,
				Entries:  []p.TrafficReportPayload{{UserID: userBID, InboundTag: fmt.Sprintf("in-%d", in1.ID), Upload: 1000, Download: 2000}},
			}, time.Now().UTC())
			if err != nil {
				t.Fatal(err)
			}
			uB2, err := st.GetUser(userBID)
			if err != nil {
				t.Fatal(err)
			}
			wantUsed := int64(10<<30) + 3000
			if uB2.TrafficUsed != wantUsed || uB2.Memberships[0].TrafficUsed != wantUsed {
				t.Fatalf("migrated compat usage double-counted or lost: user=%d mem=%d want=%d", uB2.TrafficUsed, uB2.Memberships[0].TrafficUsed, wantUsed)
			}
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func Test3A_T02_MultiGroupDualKernelAndSingleGroupExpiry(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	// Two hosts with sing-box and Xray inbounds:
	// - Node 1: inX (singbox, vless) + inExtraN1 (singbox, trojan -> must NOT be cross-authorized!)
	// - Node 2: inY (xray, trojan) + inZ (xray, vless -> overlap resource in both Group Alpha & Group Beta!)
	var node1, node2 model.Node
	f.request("POST", "/api/nodes", `{"name":"hk-edge","host":"198.51.100.21","enabled":true}`, 201, &node1)
	f.request("POST", "/api/nodes", `{"name":"jp-edge","host":"198.51.100.22","enabled":true}`, 201, &node2)
	var cert model.Certificate
	f.request("POST", "/api/certificates", `{"name":"shared-cert","domain":"edge.example","provider":"self_signed"}`, 201, &cert)

	inX, err := f.store.CreateInbound(model.Inbound{NodeID: node1.ID, Name: "X-hk-vless", KernelType: "singbox", Protocol: "vless", Port: 443, CertID: &cert.ID, ConfigJSON: `{"security":"tls"}`, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	inCrossBlocked, err := f.store.CreateInbound(model.Inbound{NodeID: node1.ID, Name: "N1-trojan-blocked", KernelType: "singbox", Protocol: "trojan", Port: 8443, CertID: &cert.ID, ConfigJSON: `{"security":"tls"}`, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	inY, err := f.store.CreateInbound(model.Inbound{NodeID: node2.ID, Name: "Y-jp-trojan", KernelType: "xray", Protocol: "trojan", Port: 443, CertID: &cert.ID, ConfigJSON: `{"security":"tls"}`, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	inZ, err := f.store.CreateInbound(model.Inbound{NodeID: node2.ID, Name: "Z-overlap-vless", KernelType: "xray", Protocol: "vless", Port: 8443, CertID: &cert.ID, ConfigJSON: `{"security":"tls"}`, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	// Group Alpha: allows X (Node 1, vless) and Z (Node 2, vless) by protocol+inbound rules.
	// Specifically: InboundIDs [inX, inZ] with Protocols ["vless"] (complete rule!).
	var groupA, groupB model.PolicyGroup
	f.request("POST", "/api/policy-groups", fmt.Sprintf(`{"name":"Group-Alpha","color":"#2563eb","max_members":5,"traffic_limit":%d,"reset_day":1,"policy":{"mode":"filtered","inbound_ids":[%d,%d],"protocols":["vless"]}}`, int64(100<<30), inX.ID, inZ.ID), 201, &groupA)
	// Group Beta: allows Y (Node 2, trojan) and Z (Node 2, vless).
	f.request("POST", "/api/policy-groups", fmt.Sprintf(`{"name":"Group-Beta","color":"#16a34a","max_members":5,"traffic_limit":%d,"reset_day":1,"policy":{"mode":"filtered","node_ids":[%d],"inbound_ids":[%d,%d]}}`, int64(200<<30), node2.ID, inY.ID, inZ.ID), 201, &groupB)

	// Create User B in Group Alpha first.
	alphaExp := time.Now().Add(15 * 24 * time.Hour).Unix()
	betaExp := time.Now().Add(45 * 24 * time.Hour).Unix()
	var userB model.User
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"carpool-b","enabled":true,"policy_group_id":%d,"expire_at":%d}`, groupA.ID, alphaExp), 201, &userB)

	// Preview adding User B to Group Beta (2nd group preview must show duplicate route Z and attribution!).
	var preview model.MembershipChangePreview
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/members/preview", groupB.ID), fmt.Sprintf(`{"user_id":%d,"expire_at":%d,"priority":200}`, userB.ID, betaExp), 200, &preview)
	if preview.BeforeCount != 2 || preview.AfterCount != 3 || len(preview.AddedResources) != 1 || preview.AddedResources[0].ID != inY.ID {
		t.Fatalf("unexpected 2nd group preview: %+v", preview)
	}
	if len(preview.DuplicateRoutes) != 1 || preview.DuplicateRoutes[0].InboundID != inZ.ID || preview.DuplicateRoutes[0].AttributionSource != "Group-Alpha" {
		t.Fatalf("expected duplicate route Z attributed to Group-Alpha, got %+v", preview.DuplicateRoutes)
	}

	// Add User B to Group Beta.
	var memB model.GroupMembership
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/members", groupB.ID), fmt.Sprintf(`{"user_id":%d,"expire_at":%d,"priority":200}`, userB.ID, betaExp), 201, &memB)
	if memB.GroupID != groupB.ID || memB.QuotaSource != model.QuotaSourceMembership {
		t.Fatalf("unexpected membership B: %+v", memB)
	}

	// Reload User B and locate both memberships.
	f.request("GET", fmt.Sprintf("/api/users/%d", userB.ID), "", 200, &userB)
	if len(userB.Memberships) != 2 || userB.EffectiveStatus != "active" {
		t.Fatalf("expected 2 active memberships on userB: %+v", userB)
	}
	var memAID int64
	for _, m := range userB.Memberships {
		if m.GroupID == groupA.ID {
			memAID = m.ID
			if m.QuotaSource != model.QuotaSourceMembership {
				t.Fatalf("expected legacy_compat to convert to independent membership when adding 2nd group: %+v", m)
			}
		}
	}

	// Helper to fetch URI subscription lines and portal JSON.
	fetchURI := func(wantCode int) (string, http.Header) {
		t.Helper()
		res, err := f.client.Get(f.url + "/sub/" + userB.SubToken + "?format=uri")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != wantCode {
			t.Fatalf("GET /sub URI returned %d, want %d: %s", res.StatusCode, wantCode, string(body))
		}
		return string(body), res.Header
	}
	fetchPortal := func() map[string]any {
		t.Helper()
		res, err := f.client.Get(f.url + "/api/public/sub/" + userB.SubToken)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		res.Body.Close()
		return out
	}

	// Verify BEFORE expiry: subscription has X, Y, Z (Z once!), never inCrossBlocked;
	// Subscription-Userinfo expire is max(alphaExp, betaExp) == betaExp (NOT alphaExp!).
	uriBefore, hdrBefore := fetchURI(200)
	if !strings.Contains(uriBefore, "X-hk-vless") || !strings.Contains(uriBefore, "Y-jp-trojan") || strings.Count(uriBefore, "Z-overlap-vless") != 1 {
		t.Fatalf("unexpected URI before expiry:\n%s", uriBefore)
	}
	if strings.Contains(uriBefore, "N1-trojan-blocked") {
		t.Fatalf("cross-rule inbound leaked into subscription:\n%s", uriBefore)
	}
	if !strings.Contains(hdrBefore.Get("Subscription-Userinfo"), fmt.Sprintf("expire=%d", betaExp)) {
		t.Fatalf("Subscription-Userinfo should use max finite expire (%d), got %s", betaExp, hdrBefore.Get("Subscription-Userinfo"))
	}

	// Verify BOTH real kernel adapters (sing-box on Node 1 AND Xray on Node 2)!
	verifyKernelUserPresent := func(node model.Node, ins []model.Inbound, targetInboundID int64, wantPresent bool) {
		t.Helper()
		auth, err := f.store.AuthorizedUsers(node, ins)
		if err != nil {
			t.Fatal(err)
		}
		foundAuth := slices.ContainsFunc(auth[targetInboundID], func(u model.User) bool { return u.ID == userB.ID })
		if foundAuth != wantPresent {
			t.Fatalf("AuthorizedUsers(node=%s, inbound=%d) present=%v want=%v", node.Name, targetInboundID, foundAuth, wantPresent)
		}
		kind := ins[0].KernelType
		adapter, ok := kernel.Default.Get(kind)
		if !ok {
			t.Fatalf("missing kernel adapter %s", kind)
		}
		cfgBytes, err := adapter.RenderServerConfig(kernel.RenderContext{Node: node, Inbounds: ins, Users: auth})
		if err != nil {
			t.Fatalf("render %s config: %v", kind, err)
		}
		hasUUID := bytes.Contains(cfgBytes, []byte(userB.UUID)) || bytes.Contains(cfgBytes, []byte(userB.Password))
		if wantPresent && !hasUUID {
			t.Fatalf("%s rendered config missing userB credentials", kind)
		}
	}
	verifyKernelUserPresent(node1, []model.Inbound{inX, inCrossBlocked}, inX.ID, true)
	verifyKernelUserPresent(node1, []model.Inbound{inX, inCrossBlocked}, inCrossBlocked.ID, false)
	verifyKernelUserPresent(node2, []model.Inbound{inY, inZ}, inY.ID, true)
	verifyKernelUserPresent(node2, []model.Inbound{inY, inZ}, inZ.ID, true)

	// Verify traffic on overlap inbound Z is charged ONCE to Group Alpha (priority 100 < 200).
	_, err = f.store.BookBatch(node2.ID, p.TrafficBatchPayload{
		Stream:   uuid.NewString(),
		Sequence: 1,
		Entries:  []p.TrafficReportPayload{{UserID: userB.ID, InboundTag: fmt.Sprintf("in-%d", inZ.ID), Upload: 500, Download: 1500}},
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	f.request("GET", fmt.Sprintf("/api/users/%d", userB.ID), "", 200, &userB)
	for _, m := range userB.Memberships {
		if m.GroupID == groupA.ID && m.TrafficUsed != 2000 {
			t.Fatalf("expected Group-Alpha to receive 2000 bytes for overlap route Z, got %d", m.TrafficUsed)
		}
		if m.GroupID == groupB.ID && m.TrafficUsed != 0 {
			t.Fatalf("expected Group-Beta to receive 0 bytes (single attribution), got %d", m.TrafficUsed)
		}
	}

	// Expire ONLY Group Alpha!
	pastExp := time.Now().Add(-time.Hour).Unix()
	f.request("PUT", fmt.Sprintf("/api/memberships/%d", memAID), fmt.Sprintf(`{"expire_at":%d}`, pastExp), 200, nil)

	// Verify AFTER Group Alpha expires:
	// - Subscription contains ONLY Y and Z (Z once), X is GONE!
	// - sing-box on Node 1 revokes User B from X (0 users on Node 1)!
	// - Xray on Node 2 STILL authorizes User B on Y and Z!
	uriAfter, _ := fetchURI(200)
	if strings.Contains(uriAfter, "X-hk-vless") {
		t.Fatalf("expired Group-Alpha inbound X still in subscription:\n%s", uriAfter)
	}
	if !strings.Contains(uriAfter, "Y-jp-trojan") || strings.Count(uriAfter, "Z-overlap-vless") != 1 {
		t.Fatalf("Group-Beta inbounds Y and Z missing after Group-Alpha expiry:\n%s", uriAfter)
	}
	verifyKernelUserPresent(node1, []model.Inbound{inX, inCrossBlocked}, inX.ID, false)
	verifyKernelUserPresent(node2, []model.Inbound{inY, inZ}, inY.ID, true)
	verifyKernelUserPresent(node2, []model.Inbound{inY, inZ}, inZ.ID, true)

	portalAfter := fetchPortal()
	if portalAfter["status"] != "active" {
		t.Fatalf("portal status should stay active while Group-Beta is active, got %+v", portalAfter["status"])
	}

	// Renew ONLY Group Beta -> Group Alpha stays expired, Group Beta updated.
	newBetaExp := time.Now().Add(90 * 24 * time.Hour).Unix()
	f.request("PUT", fmt.Sprintf("/api/memberships/%d", memB.ID), fmt.Sprintf(`{"expire_at":%d}`, newBetaExp), 200, nil)
	f.request("GET", fmt.Sprintf("/api/users/%d", userB.ID), "", 200, &userB)
	for _, m := range userB.Memberships {
		if m.ID == memAID && m.EffectiveStatus != "expired" {
			t.Fatalf("Group-Alpha should remain expired, got %+v", m)
		}
		if m.ID == memB.ID && (m.ExpireAt != newBetaExp || m.EffectiveStatus != "active") {
			t.Fatalf("Group-Beta renewal failed: %+v", m)
		}
	}

	// Compatibility guard: ambiguous legacy PUT & batch renew on multi-group user.
	f.request("PUT", fmt.Sprintf("/api/users/%d", userB.ID), fmt.Sprintf(`{"expire_at":%d}`, newBetaExp+86400), 409, nil)
	var batchRes struct {
		Skipped     []int64          `json:"skipped"`
		SkipReasons map[int64]string `json:"skip_reasons"`
	}
	f.request("POST", "/api/users/batch", fmt.Sprintf(`{"ids":[%d],"action":"renew","term":"plus30"}`, userB.ID), 200, &batchRes)
	if !slices.Equal(batchRes.Skipped, []int64{userB.ID}) || batchRes.SkipReasons[userB.ID] != "multiple_groups" {
		t.Fatalf("expected batch renew to skip multi-group user with multiple_groups, got %+v", batchRes)
	}

	// Account-level disable revokes ALL groups across ALL kernels & subscription!
	f.request("PUT", fmt.Sprintf("/api/users/%d", userB.ID), `{"enabled":false}`, 200, nil)
	fetchURI(403)
	verifyKernelUserPresent(node1, []model.Inbound{inX, inCrossBlocked}, inX.ID, false)
	verifyKernelUserPresent(node2, []model.Inbound{inY, inZ}, inY.ID, false)
	verifyKernelUserPresent(node2, []model.Inbound{inY, inZ}, inZ.ID, false)
}

func Test3A_T03_SeatCapacityConcurrencyAndIdempotency(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var group model.PolicyGroup
	f.request("POST", "/api/policy-groups", `{"name":"One-Seat-Car","max_members":1,"policy":{"mode":"all"}}`, 201, &group)

	var u1, u2 model.User
	f.request("POST", "/api/users", `{"username":"rider1","enabled":true}`, 201, &u1)
	f.request("POST", "/api/users", `{"username":"rider2","enabled":true}`, 201, &u2)

	// Concurrently attempt to claim the last seat for rider1 and rider2.
	type addResult struct {
		uid    int64
		status int
		key    string
		mem    model.GroupMembership
	}
	results := make([]addResult, 2)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for idx, uid := range []int64{u1.ID, u2.ID} {
		wg.Add(1)
		go func(i int, userID int64) {
			defer wg.Done()
			<-start
			key := fmt.Sprintf("seat-race-%d", userID)
			req, _ := http.NewRequest("POST", fmt.Sprintf("%s/api/policy-groups/%d/members", f.url, group.ID),
				strings.NewReader(fmt.Sprintf(`{"user_id":%d}`, userID)))
			req.Header.Set("Authorization", "Bearer "+f.token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", key)
			res, err := f.client.Do(req)
			if err != nil {
				t.Errorf("request failed: %v", err)
				return
			}
			defer res.Body.Close()
			var mem model.GroupMembership
			_ = json.NewDecoder(res.Body).Decode(&mem)
			results[i] = addResult{uid: userID, status: res.StatusCode, key: key, mem: mem}
		}(idx, uid)
	}
	close(start)
	wg.Wait()

	var winner, loser addResult
	wins, conflicts := 0, 0
	for _, r := range results {
		switch r.status {
		case 201:
			wins++
			winner = r
		case 409:
			conflicts++
			loser = r
		default:
			t.Fatalf("unexpected status %d for user %d", r.status, r.uid)
		}
	}
	if wins != 1 || conflicts != 1 {
		t.Fatalf("expected exactly 1 win and 1 conflict, got wins=%d conflicts=%d (%+v)", wins, conflicts, results)
	}

	// Replay the winning request with the exact same Idempotency-Key -> must return 200 with same ID & not occupy another seat.
	req, _ := http.NewRequest("POST", fmt.Sprintf("%s/api/policy-groups/%d/members", f.url, group.ID),
		strings.NewReader(fmt.Sprintf(`{"user_id":%d}`, winner.uid)))
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", winner.key)
	res, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var replayed model.GroupMembership
	_ = json.NewDecoder(res.Body).Decode(&replayed)
	res.Body.Close()
	if res.StatusCode != 200 || replayed.ID != winner.mem.ID {
		t.Fatalf("idempotent replay mismatch: status=%d got=%+v wantID=%d", res.StatusCode, replayed, winner.mem.ID)
	}

	// Same Idempotency-Key with a DIFFERENT payload must fail with 409.
	reqConflict, _ := http.NewRequest("POST", fmt.Sprintf("%s/api/policy-groups/%d/members", f.url, group.ID),
		strings.NewReader(fmt.Sprintf(`{"user_id":%d}`, loser.uid)))
	reqConflict.Header.Set("Authorization", "Bearer "+f.token)
	reqConflict.Header.Set("Content-Type", "application/json")
	reqConflict.Header.Set("Idempotency-Key", winner.key)
	resC, err := f.client.Do(reqConflict)
	if err != nil {
		t.Fatal(err)
	}
	resC.Body.Close()
	if resC.StatusCode != 409 {
		t.Fatalf("expected 409 on conflicting idempotency payload, got %d", resC.StatusCode)
	}

	// Winner leaves -> history preserved, seat released, loser can now join!
	f.request("DELETE", fmt.Sprintf("/api/memberships/%d", winner.mem.ID), "", 200, nil)
	var allHistory []model.GroupMembership
	f.request("GET", fmt.Sprintf("/api/policy-groups/%d/members?include_left=1", group.ID), "", 200, &allHistory)
	if len(allHistory) != 1 || allHistory[0].Status != "left" || allHistory[0].LeftAt == 0 {
		t.Fatalf("expected left membership history to be preserved: %+v", allHistory)
	}
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/members", group.ID), fmt.Sprintf(`{"user_id":%d}`, loser.uid), 201, nil)
}

func Test3A_BackupRestoreSchema9AndSchema10AndGroupApplyScopes(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node1, node2 model.Node
	f.request("POST", "/api/nodes", `{"name":"n1","host":"198.51.100.31","enabled":true}`, 201, &node1)
	f.request("POST", "/api/nodes", `{"name":"n2","host":"198.51.100.32","enabled":true}`, 201, &node2)
	var cert model.Certificate
	f.request("POST", "/api/certificates", `{"name":"c","domain":"n.test","provider":"self_signed"}`, 201, &cert)
	in1, _ := f.store.CreateInbound(model.Inbound{NodeID: node1.ID, Name: "i1", KernelType: "singbox", Protocol: "vless", Port: 443, CertID: &cert.ID, ConfigJSON: `{"security":"tls"}`, Enabled: true})
	in2, _ := f.store.CreateInbound(model.Inbound{NodeID: node2.ID, Name: "i2", KernelType: "xray", Protocol: "trojan", Port: 443, CertID: &cert.ID, ConfigJSON: `{"security":"tls"}`, Enabled: true})

	var g1, g2 model.PolicyGroup
	f.request("POST", "/api/policy-groups", fmt.Sprintf(`{"name":"G1","max_members":5,"traffic_limit":%d,"reset_day":1,"policy":{"mode":"filtered","node_ids":[%d]}}`, int64(50<<30), node1.ID), 201, &g1)
	f.request("POST", "/api/policy-groups", fmt.Sprintf(`{"name":"G2","max_members":5,"traffic_limit":%d,"reset_day":1,"policy":{"mode":"filtered","node_ids":[%d]}}`, int64(60<<30), node2.ID), 201, &g2)

	var u1, u2 model.User
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"m-inherit","enabled":true,"policy_group_id":%d}`, g1.ID), 201, &u1)
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"m-custom","enabled":true,"policy_group_id":%d,"policy":{"mode":"filtered","inbound_ids":[%d,%d]}}`, g1.ID, in1.ID, in2.ID), 201, &u2)
	// Add u1 to G2 too so we also test multi-group backup round-trip!
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/members", g2.ID), fmt.Sprintf(`{"user_id":%d}`, u1.ID), 201, nil)

	// Update G1 defaults and preview/apply with scope="inherited":
	// - policy-only preview skips u2 (custom policy) -> AffectedMembers=1, SkippedOverrides=1.
	// - include_quota=true updates u2's inherited quota while keeping u2's custom policy intact!
	f.request("PUT", fmt.Sprintf("/api/policy-groups/%d", g1.ID), fmt.Sprintf(`{"name":"G1","max_members":5,"traffic_limit":%d,"reset_day":1,"policy":{"mode":"filtered","inbound_ids":[%d]}}`, int64(80<<30), in1.ID), 200, &g1)
	var applyPreview model.GroupApplyPreview
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/apply/preview", g1.ID), `{"scope":"inherited","include_quota":false}`, 200, &applyPreview)
	if applyPreview.AffectedMembers != 1 || applyPreview.SkippedOverrides != 1 {
		t.Fatalf("unexpected inherited policy-only apply preview: %+v", applyPreview)
	}
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/apply", g1.ID), `{"scope":"inherited","include_quota":true}`, 200, nil)
	u2Refreshed, _ := f.store.GetUser(u2.ID)
	if !slices.Equal(u2Refreshed.Memberships[0].Policy.InboundIDs, []int64{in1.ID, in2.ID}) || u2Refreshed.Memberships[0].TrafficLimit != int64(80<<30) {
		t.Fatalf("scope=inherited did not preserve custom policy while updating inherited quota: %+v", u2Refreshed.Memberships[0])
	}

	// Export Schema 10 backup -> wipe -> restore -> verify multi-group memberships survived intact!
	rawV10 := f.request("GET", "/api/backup/export", "", 200, nil)
	var b10 db.Backup
	dec := json.NewDecoder(strings.NewReader(rawV10))
	dec.UseNumber()
	if err := dec.Decode(&b10); err != nil {
		t.Fatal(err)
	}
	if b10.SchemaVersion != db.SchemaVersion || b10.Counts["group_memberships"] != 3 {
		t.Fatalf("expected Schema %d backup with 3 memberships, got v=%d counts=%+v", db.SchemaVersion, b10.SchemaVersion, b10.Counts)
	}
	f.request("POST", "/api/backup/restore", rawV10, 200, nil)
	u1AfterV10, err := f.store.GetUser(u1.ID)
	if err != nil || len(u1AfterV10.Memberships) != 2 {
		t.Fatalf("Schema 10 restore lost multi-group memberships: err=%v user=%+v", err, u1AfterV10)
	}

	// Simulate an authentic Schema 9 backup (strip v10 tables & columns) and restore onto Schema 10 Hub!
	b9 := b10
	b9.FormatRevision = 0
	b9.SchemaVersion = 9
	b9.Data.GroupMemberships = nil
	b9.Data.EntitlementIntervals = nil
	delete(b9.Counts, "group_memberships")
	delete(b9.Counts, "entitlement_intervals")
	delete(b9.Data.Sequences, "group_memberships")
	delete(b9.Data.Sequences, "entitlement_intervals")
	for _, row := range b9.Data.PolicyGroups {
		for _, col := range []string{"color", "max_members", "grace_days", "quota_mode", "archived", "revision"} {
			delete(row, col)
		}
	}
	for _, row := range b9.Data.Users {
		delete(row, "personal_access_disabled")
	}
	rawV9, err := json.Marshal(b9)
	if err != nil {
		t.Fatal(err)
	}
	f.request("POST", "/api/backup/restore", string(rawV9), 200, nil)

	// After restoring Schema 9 backup:
	// - u2 (had policy_group_id=g1) must have 1 legacy_compat membership with personal_access_disabled=true!
	// - u1 (had policy_group_id=NULL because it was multi-group before stripping) has personal_access_disabled=false!
	u2AfterV9, err := f.store.GetUser(u2.ID)
	if err != nil || !u2AfterV9.PersonalAccessDisabled || len(u2AfterV9.Memberships) != 1 || u2AfterV9.Memberships[0].Source != model.MembershipSourceLegacyCompat {
		t.Fatalf("Schema 9 restore did not backfill legacy_compat membership for u2: err=%v user=%+v", err, u2AfterV9)
	}
	u1AfterV9, err := f.store.GetUser(u1.ID)
	if err != nil || u1AfterV9.PersonalAccessDisabled || len(u1AfterV9.Memberships) != 0 {
		t.Fatalf("Schema 9 restore unexpected state for ungrouped u1: err=%v user=%+v", err, u1AfterV9)
	}

	// Verify standalone Hub server initialization against a migrated DB still works cleanly.
	_ = hub.NewServer(config.HubConfig{JWTSecret: "k"}, f.store, nil)
}
