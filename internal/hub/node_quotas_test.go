package hub_test

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestNativeUserNodeQuotasAccountingAndIsolation(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	tb := int64(1000) << 30
	var nodeA, nodeB, nodeC model.Node
	f.request("POST", "/api/nodes", fmt.Sprintf(`{"name":"HK-A","host":"a.example","traffic_limit":%d,"reset_day":5,"enabled":true}`, tb), 201, &nodeA)
	f.request("POST", "/api/nodes", fmt.Sprintf(`{"name":"JP-B","host":"b.example","traffic_limit":%d,"reset_day":15,"enabled":true}`, tb), 201, &nodeB)
	f.request("POST", "/api/nodes", fmt.Sprintf(`{"name":"SG-C","host":"c.example","traffic_limit":%d,"reset_day":1,"enabled":true}`, tb), 201, &nodeC)

	inA, err := f.store.CreateInbound(model.Inbound{NodeID: nodeA.ID, Name: "vless-a", KernelType: "singbox", Protocol: "vless", Port: 443, ConfigJSON: "{}", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	inB, err := f.store.CreateInbound(model.Inbound{NodeID: nodeB.ID, Name: "vless-b", KernelType: "singbox", Protocol: "vless", Port: 443, ConfigJSON: "{}", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	inC, err := f.store.CreateInbound(model.Inbound{NodeID: nodeC.ID, Name: "vless-c", KernelType: "singbox", Protocol: "vless", Port: 443, ConfigJSON: "{}", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}

	exp := time.Now().Add(30 * 24 * time.Hour).Unix()
	limit200 := int64(200) << 30
	var alice model.User
	f.request("POST", "/api/users", fmt.Sprintf(
		`{"username":"alice","enabled":true,"node_quotas":[{"node_id":%d,"traffic_limit":%d,"expire_at":%d},{"node_id":%d,"traffic_limit":%d,"expire_at":%d}]}`,
		nodeA.ID, limit200, exp, nodeB.ID, limit200, exp,
	), 201, &alice)

	// Zero hidden policy groups should be created!
	var groups []model.PolicyGroup
	f.request("GET", "/api/policy-groups", "", 200, &groups)
	if len(groups) != 0 {
		t.Fatalf("expected 0 policy groups, got %d", len(groups))
	}
	if !alice.PersonalAccessDisabled || len(alice.NodeQuotas) != 2 {
		t.Fatalf("unexpected alice quotas: %+v", alice)
	}
	var intervalQuota sql.NullInt64
	if err := f.store.DB.QueryRow(`SELECT node_quota_id FROM entitlement_intervals WHERE user_id=? AND inbound_id=? AND effective_to=0`, alice.ID, inA.ID).Scan(&intervalQuota); err != nil || !intervalQuota.Valid || intervalQuota.Int64 != alice.NodeQuotas[0].ID && intervalQuota.Int64 != alice.NodeQuotas[1].ID {
		t.Fatalf("expected node quota entitlement interval, got %v (%v)", intervalQuota, err)
	}

	nowSec := time.Now().Unix()
	if !model.UserAllowsInbound(alice, alice.Memberships, nodeA, inA, nowSec) {
		t.Fatalf("alice should be allowed on node A")
	}
	if !model.UserAllowsInbound(alice, alice.Memberships, nodeB, inB, nowSec) {
		t.Fatalf("alice should be allowed on node B")
	}
	if model.UserAllowsInbound(alice, alice.Memberships, nodeC, inC, nowSec) {
		t.Fatalf("alice must not be allowed on unassigned node C")
	}

	// Exhaust 200G on node A; node B must stay active and unaffected!
	cross, err := f.store.BookTraffic(nodeA.ID, []p.TrafficReportPayload{{
		UserID:     alice.ID,
		InboundTag: fmt.Sprintf("in-%d", inA.ID),
		Upload:     int64(50) << 30,
		Download:   int64(150) << 30,
	}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(cross.UserIDs) != 1 || cross.UserIDs[0] != alice.ID {
		t.Fatalf("expected alice to cross node A quota, got %+v", cross)
	}
	var quotaLedgerCount int
	if err := f.store.DB.QueryRow(`SELECT count(*) FROM traffic_ledger WHERE node_id=? AND user_id=? AND bucket_kind="node_quota"`, nodeA.ID, alice.ID).Scan(&quotaLedgerCount); err != nil || quotaLedgerCount != 1 {
		t.Fatalf("expected node quota ledger attribution, got %d (%v)", quotaLedgerCount, err)
	}

	var refreshed model.User
	f.request("GET", fmt.Sprintf("/api/users/%d", alice.ID), "", 200, &refreshed)
	if model.UserAllowsInbound(refreshed, refreshed.Memberships, nodeA, inA, time.Now().Unix()) {
		t.Fatalf("alice should be blocked on exhausted node A")
	}
	if !model.UserAllowsInbound(refreshed, refreshed.Memberships, nodeB, inB, time.Now().Unix()) {
		t.Fatalf("alice should remain allowed on node B after node A exhausted")
	}

	// Host allocations overview must report exact committed/remaining bytes.
	var alloc model.NodeAllocationsSummary
	f.request("GET", fmt.Sprintf("/api/nodes/%d/allocations", nodeA.ID), "", 200, &alloc)
	if alloc.AllocatedUsers != 1 || alloc.CommittedBytes != limit200 || alloc.RemainingBytes != tb-limit200 {
		t.Fatalf("unexpected node A allocations summary: %+v", alloc)
	}

	// Upsert allocation directly from host page & renew via user node-quotas renew API.
	var beforeAllocation model.User
	f.request("GET", fmt.Sprintf("/api/users/%d", alice.ID), "", 200, &beforeAllocation)
	f.request("PUT", fmt.Sprintf("/api/nodes/%d/allocations/%d", nodeC.ID, alice.ID), fmt.Sprintf(
		`{"traffic_limit":%d,"expire_at":%d}`, int64(100)<<30, exp,
	), 200, nil)
	var afterAllocation model.User
	f.request("GET", fmt.Sprintf("/api/users/%d", alice.ID), "", 200, &afterAllocation)
	if !afterAllocation.UpdatedAt.After(beforeAllocation.UpdatedAt) {
		t.Fatalf("node allocation edit did not advance user updated_at: before=%s after=%s", beforeAllocation.UpdatedAt, afterAllocation.UpdatedAt)
	}

	var renewResp struct {
		User    model.User `json:"user"`
		Updated int        `json:"updated"`
	}
	f.request("POST", fmt.Sprintf("/api/users/%d/node-quotas/renew", alice.ID), `{"term":"plus30"}`, 200, &renewResp)
	if !renewResp.User.UpdatedAt.After(afterAllocation.UpdatedAt) {
		t.Fatalf("node quota renewal did not advance user updated_at: before=%s after=%s", afterAllocation.UpdatedAt, renewResp.User.UpdatedAt)
	}
	if renewResp.Updated != 3 {
		t.Fatalf("expected 3 renewed node quotas, got %d", renewResp.Updated)
	}

	// Remove alice from node C directly from host page.
	f.request("DELETE", fmt.Sprintf("/api/nodes/%d/allocations/%d", nodeC.ID, alice.ID), "", 200, nil)
	f.request("GET", fmt.Sprintf("/api/users/%d", alice.ID), "", 200, &refreshed)
	if !refreshed.UpdatedAt.After(renewResp.User.UpdatedAt) {
		t.Fatalf("node quota removal did not advance user updated_at: before=%s after=%s", renewResp.User.UpdatedAt, refreshed.UpdatedAt)
	}
	if len(refreshed.NodeQuotas) != 2 {
		t.Fatalf("expected 2 node quotas after removing node C, got %d", len(refreshed.NodeQuotas))
	}

	// Editing via PUT /api/users/{id} with node_quotas preserves traffic_used on kept node A and drops unchecked node B.
	var edited model.User
	f.request("PUT", fmt.Sprintf("/api/users/%d", alice.ID), fmt.Sprintf(
		`{"node_quotas":[{"node_id":%d,"traffic_limit":%d,"expire_at":%d}]}`,
		nodeA.ID, int64(300)<<30, exp,
	), 200, &edited)
	if len(edited.NodeQuotas) != 1 || edited.NodeQuotas[0].NodeID != nodeA.ID || edited.NodeQuotas[0].TrafficUsed != limit200 {
		t.Fatalf("expected node A traffic_used preserved and node B dropped, got %+v", edited.NodeQuotas)
	}
}
func TestDisabledNodeQuotaFallsBackToActiveMembershipAccounting(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"quota-host","host":"quota.example","enabled":true}`, 201, &node)
	in, err := f.store.CreateInbound(model.Inbound{
		NodeID: node.ID, Name: "vless", KernelType: "singbox", Protocol: "vless", Port: 443, ConfigJSON: "{}", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	var user model.User
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"quota-member","enabled":true,"node_quotas":[{"node_id":%d,"traffic_limit":%d}]}`, node.ID, int64(100)<<30), 201, &user)
	var group model.PolicyGroup
	f.request("POST", "/api/policy-groups", `{"name":"Fallback","policy":{"mode":"all"}}`, 201, &group)
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/members", group.ID), fmt.Sprintf(`{"user_id":%d,"personal_access_action":"keep"}`, user.ID), 201, nil)
	var winningQuotaID int64
	if err := f.store.DB.QueryRow(`SELECT COALESCE(node_quota_id,0) FROM entitlement_intervals WHERE user_id=? AND inbound_id=? AND effective_to=0`, user.ID, in.ID).Scan(&winningQuotaID); err != nil || winningQuotaID == 0 {
		t.Fatalf("node quota should win before disable, got %d (%v)", winningQuotaID, err)
	}

	var intervalStart int64
	if err := f.store.DB.QueryRow(`SELECT effective_from FROM entitlement_intervals WHERE user_id=? AND inbound_id=? AND effective_to=0`, user.ID, in.ID).Scan(&intervalStart); err != nil {
		t.Fatal(err)
	}
	historicalAt := intervalStart + 1
	f.request("PUT", fmt.Sprintf("/api/nodes/%d/allocations/%d", node.ID, user.ID), `{"enabled":false,"traffic_limit":107374182400}`, 200, nil)
	var historicalQuota sql.NullInt64
	var intervalTo int64
	if err := f.store.DB.QueryRow(`SELECT node_quota_id,effective_to FROM entitlement_intervals WHERE user_id=? AND node_id=? AND inbound_id=? AND effective_from<=? AND (effective_to=0 OR effective_to>?) ORDER BY effective_from DESC,id DESC LIMIT 1`, user.ID, node.ID, in.ID, historicalAt, historicalAt).Scan(&historicalQuota, &intervalTo); err != nil || !historicalQuota.Valid {
		t.Fatalf("historical node quota interval missing: id=%+v to=%d at=%d err=%v", historicalQuota, intervalTo, historicalAt, err)
	}
	if _, err := f.store.BookTraffic(node.ID, []p.TrafficReportPayload{
		{UserID: user.ID, InboundTag: fmt.Sprintf("in-%d", in.ID), Upload: 7, Download: 11, CollectedAt: historicalAt},
		{UserID: user.ID, InboundTag: fmt.Sprintf("in-%d", in.ID), Upload: 7, Download: 11, CollectedAt: time.Now().UnixNano()},
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	refreshed, err := f.store.GetUser(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(refreshed.NodeQuotas) != 1 || refreshed.NodeQuotas[0].TrafficUsed != 18 {
		t.Fatalf("late traffic from before disable should remain on node quota: quotas=%+v", refreshed.NodeQuotas)
	}
	if len(refreshed.Memberships) != 1 || refreshed.Memberships[0].TrafficUsed != 18 {
		t.Fatalf("active membership should receive traffic: %+v", refreshed.Memberships)
	}
}
