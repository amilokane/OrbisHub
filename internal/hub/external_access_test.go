package hub_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func TestPrivateImportAndExplicitAirportGrants(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var owner, friend model.User
	f.request("POST", "/api/users", `{"username":"owner"}`, 201, &owner)
	f.request("POST", "/api/users", `{"username":"friend","policy":{"mode":"all","external_mode":"all"}}`, 201, &friend)
	const path = "/api/external-nodes/import"
	const link = "trojan://upstream-secret@hk.test:443#HongKong"
	var preview struct {
		Token      string `json:"preview_token"`
		Duplicates int
	}
	raw := f.request("POST", path, fmt.Sprintf(`{"content":%q,"preview":true,"owner_id":%d}`, link+"\n"+link, owner.ID), 200, &preview)
	if preview.Token == "" || preview.Duplicates != 1 || strings.Contains(raw, "upstream-secret") {
		t.Fatalf("invalid preview %s", raw)
	}
	if nodes, err := f.store.ListExternalNodes(); err != nil || len(nodes) != 0 {
		t.Fatal("preview wrote nodes", err)
	}
	confirm := fmt.Sprintf(`{"preview_token":%q}`, preview.Token)
	f.request("POST", path, confirm, 200, nil)
	f.request("POST", path, confirm, 409, nil)
	var nodes []model.ExternalNode
	f.request("GET", "/api/external-nodes", "", 200, &nodes)
	if len(nodes) != 1 || nodes[0].Scope != "private" || nodes[0].OwnerID != owner.ID {
		t.Fatal("unexpected import scope")
	}
	ext := nodes[0]
	check := func(u model.User, direct, relay bool) {
		t.Helper()
		for _, route := range []string{"/sub/" + u.SubToken + "?format=uri", "/api/public/sub/" + u.SubToken} {
			raw := f.request("GET", route, "", 200, nil)
			if strings.Contains(raw, "upstream-secret") != direct || strings.Contains(raw, "entry.test") != relay {
				t.Fatalf("unexpected routes for %s: %s", u.Username, raw)
			}
		}
	}
	check(owner, true, false)
	check(friend, false, false)
	var n model.Node
	f.request("POST", "/api/nodes", `{"name":"entry","host":"entry.test"}`, 201, &n)
	var in model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", n.ID), `{"name":"friends","kernel_type":"singbox","protocol":"vless","port":443}`, 201, &in)
	detour := fmt.Sprintf(`{"name":"dedicated","mode":"server_detour","entry_inbound_id":%d,"exit_type":"external","exit_external_id":%d}`, in.ID, ext.ID)
	f.request("POST", "/api/relays", detour, 400, nil)
	f.request("PUT", fmt.Sprintf("/api/external-nodes/%d", ext.ID), `{"scope":"shared"}`, 200, nil)
	var relay model.Relay
	f.request("POST", "/api/relays", detour, 201, &relay)
	f.confirmInbounds(n.ID, "singbox")
	f.request("DELETE", fmt.Sprintf("/api/external-nodes/%d", ext.ID), "", 409, nil)
	f.request("POST", "/api/external-nodes/batch-delete", `{"all":true}`, 409, nil)
	check(friend, false, false)
	userPath := fmt.Sprintf("/api/users/%d", friend.ID)
	grant := fmt.Sprintf(`{"policy":{"mode":"filtered","shared_relay_ids":[%d]}}`, relay.ID)
	var diff struct{ Before, After []string }
	raw = f.request("POST", userPath+"/preview", strings.Replace(grant, "{", `{"format":"mihomo",`, 1), 200, &diff)
	if len(diff.Before) != 0 || len(diff.After) != 1 || strings.Contains(raw, "secret") || strings.Contains(raw, friend.UUID) {
		t.Fatalf("preview: %s", raw)
	}
	check(friend, false, false)
	f.request("PUT", userPath, grant, 200, nil)
	f.confirmInbounds(n.ID, "singbox")
	check(friend, false, true)
	authorized := func(expected int) {
		t.Helper()
		ins, err := f.store.ListInboundsByNode(n.ID)
		if err != nil {
			t.Fatal(err)
		}
		users, err := f.store.AuthorizedUsers(n, ins)
		if err != nil || len(users[in.ID]) != expected || expected > 0 && users[in.ID][0].ID != friend.ID {
			t.Fatalf("wrong kernel grants: %d, %v", len(users[in.ID]), err)
		}
	}
	authorized(1)
	f.request("PUT", userPath, fmt.Sprintf(`{"policy":{"mode":"all","shared_external_ids":[%d]}}`, ext.ID), 200, nil)
	check(friend, true, false)
	authorized(0)
	// Another inbound keeps rendering active, even when the dedicated one is empty.
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", n.ID), `{"name":"ordinary","kernel_type":"singbox","protocol":"vless","port":444}`, 201, nil)
	config := func(wantExit bool) {
		t.Helper()
		var preview map[string]string
		f.request("GET", fmt.Sprintf("/api/nodes/%d/kernels/singbox/preview?redact=0", n.ID), "", 200, &preview)
		if strings.Contains(preview["config"], "upstream-secret") != wantExit || !strings.Contains(preview["config"], "444") {
			t.Fatal("dedicated relay credentials do not match the grant")
		}
	}
	config(false)
	f.request("PUT", userPath, fmt.Sprintf(`{"policy":{"mode":"filtered","shared_external_ids":[%d],"shared_relay_ids":[%d]}}`, ext.ID, relay.ID), 200, nil)
	config(true)
	f.request("PUT", fmt.Sprintf("/api/external-nodes/%d", ext.ID), `{"enabled":false}`, 200, nil)
	check(friend, false, false)
	config(false)
	f.request("PUT", fmt.Sprintf("/api/external-nodes/%d", ext.ID), `{"enabled":true}`, 200, nil)
	f.request("DELETE", fmt.Sprintf("/api/users/%d", owner.ID), "", 200, nil)
	config(false)
	authorized(0)
	f.request("GET", userPath, "", 200, &friend)
	if len(friend.Policy.SharedExternalIDs)+len(friend.Policy.SharedRelayIDs) != 0 {
		t.Fatal("stale airport grants after deleting owner")
	}
	f.request("POST", "/api/users", `{"username":"owner"}`, 201, &owner)
	f.confirmInbounds(n.ID, "singbox")
	check(friend, false, false)
	check(owner, false, true)
}

func TestSubscriptionPreviewCommitAndRestore(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var owner model.User
	f.request("POST", "/api/users", `{"username":"owner"}`, 201, &owner)
	calls := 0
	f.s.SetExternalSubClient(&http.Client{Transport: feedTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprintf("trojan://pw@hk%d.test:443#HongKong", calls)))}, nil
	})})
	var preview struct {
		Token string `json:"preview_token"`
	}
	f.request("POST", "/api/external-nodes/import", fmt.Sprintf(`{"content":"https://airport.test/feed?secret=hidden","preview":true,"save_source":true,"name":"test","owner_id":%d,"sync_interval_minutes":360}`, owner.ID), 200, &preview)
	f.request("POST", "/api/external-nodes/import", fmt.Sprintf(`{"preview_token":%q}`, preview.Token), 200, nil)
	var subs []model.ExternalSubscription
	raw := f.request("GET", "/api/external-subscriptions", "", 200, &subs)
	if calls != 1 || len(subs) != 1 || strings.Contains(raw, "hidden") || subs[0].NodeCount != 1 {
		t.Fatalf("unexpected source: %s", raw)
	}
	f.request("PUT", fmt.Sprintf("/api/external-subscriptions/%d", subs[0].ID), `{"name":"renamed","scope":"shared","url":""}`, 200, nil)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"host","host":"example.test","provider":"Acme","upload_mbps":100}`, 201, &node)
	hostPath := fmt.Sprintf("/api/nodes/%d", node.ID)
	f.request("PUT", hostPath, `{"city":"Tokyo","datacenter":"TY2","download_mbps":200}`, 200, nil)
	f.request("PUT", hostPath, `{"upload_mbps":-1}`, 400, nil)
	b, err := f.store.ExportBackup(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.RestoreBackup(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	restored, err := f.store.GetNode(node.ID)
	if err != nil || restored.Provider != "Acme" || restored.City != "Tokyo" || restored.UploadMbps != 100 || restored.DownloadMbps != 200 {
		t.Fatal("host profile lost", err)
	}
	source, err := f.store.GetExternalSubscription(subs[0].ID)
	if err != nil || !strings.Contains(source.URL, "hidden") {
		t.Fatal("source URL lost", err)
	}
	nodes, err := f.store.ListExternalNodes()
	if err != nil || len(nodes) != 1 || nodes[0].Host != "hk1.test" || nodes[0].Scope != "shared" || nodes[0].OwnerID != owner.ID {
		t.Fatal("invalid restored snapshot", err)
	}

	originalID := nodes[0].ID
	sourcePath := fmt.Sprintf("/api/external-subscriptions/%d", source.ID)
	f.request("PUT", fmt.Sprintf("/api/external-nodes/%d", originalID), `{"alias":"HK","favorite":true,"scope":"","owner_id":0}`, 200, nil)
	f.request("POST", sourcePath+"/sync", "", 200, &preview)
	if current, err := f.store.GetExternalNode(originalID); err != nil || !current.Favorite || current.Scope != "shared" || current.Alias != "HK" {
		t.Fatal("large update replaced active source or lost preferences", err)
	}
	f.request("POST", "/api/external-nodes/import", fmt.Sprintf(`{"preview_token":%q}`, preview.Token), 200, nil)
	versions, err := f.store.ExternalVersions(source.ID)
	if err != nil || len(versions) != 1 || versions[0].Count != 1 {
		t.Fatal("missing rollback snapshot", err)
	}
	b, err = f.store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err = f.store.RestoreBackup(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	f.request("POST", sourcePath+"/rollback", fmt.Sprintf(`{"version":%d}`, versions[0].ID), 200, &preview)
	f.request("POST", "/api/external-nodes/import", fmt.Sprintf(`{"preview_token":%q}`, preview.Token), 200, nil)
	restoredSource, err := f.store.GetExternalSubscription(source.ID)
	if err != nil || restoredSource.Enabled {
		t.Fatal("automatic sync still enabled after rollback", err)
	}
	if current, err := f.store.GetExternalNode(originalID); err != nil || current.Host != "hk1.test" || current.Alias != "HK" || !current.Favorite || current.Scope != "shared" || current.OwnerID != owner.ID {
		t.Fatal("rollback lost ID or scope", err)
	}
	var in model.Inbound
	f.request("POST", hostPath+"/inbounds", `{"name":"friends","kernel_type":"singbox","protocol":"vless","port":443}`, 201, &in)
	f.request("POST", "/api/relays", fmt.Sprintf(`{"name":"dedicated","mode":"server_detour","entry_inbound_id":%d,"exit_type":"external","exit_external_id":%d}`, in.ID, originalID), 201, nil)
	f.request("DELETE", sourcePath, "", 409, nil)
	raw = f.request("POST", sourcePath+"/sync", "", 200, &preview)
	if !strings.Contains(raw, `"blocked":true`) || !strings.Contains(raw, `"review_pending":true`) {
		t.Fatal("missing active relay protection")
	}
	f.request("POST", "/api/external-nodes/import", fmt.Sprintf(`{"preview_token":%q}`, preview.Token), 409, nil)
	if _, err := f.store.GetExternalNode(originalID); err != nil {
		t.Fatal("active exit removed", err)
	}
	var all, explicit model.PolicyGroup
	f.request("POST", "/api/policy-groups", `{"name":"all","policy":{"mode":"all","external_mode":"all"}}`, 201, &all)
	var friend model.User
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"friend","policy_group_id":%d}`, all.ID), 201, &friend)
	check := func(want bool) {
		t.Helper()
		body := f.request("GET", "/sub/"+friend.SubToken+"?format=uri", "", 200, nil)
		access := f.request("GET", sourcePath+"/access", "", 200, nil)
		if strings.Contains(body, "hk1.test") != want || strings.Contains(body, "example.test") != want || strings.Contains(access, `"username":"friend"`) != want || strings.Contains(access, "secret=hidden") {
			t.Fatalf("source access and download disagree with multi-group grants, expected %v", want)
		}
	}
	check(false)
	var relays []model.Relay
	f.request("GET", "/api/relays", "", 200, &relays)
	f.request("POST", "/api/policy-groups", fmt.Sprintf(`{"name":"explicit","policy":{"mode":"filtered","shared_external_ids":[%d],"shared_relay_ids":[%d]}}`, originalID, relays[0].ID), 201, &explicit)
	f.request("POST", fmt.Sprintf("/api/policy-groups/%d/members", explicit.ID), fmt.Sprintf(`{"user_id":%d}`, friend.ID), 201, nil)
	f.confirmInbounds(in.NodeID, "singbox")
	check(true)
	path := fmt.Sprintf("/api/users/%d", friend.ID)
	f.request("PUT", path, `{"policy":{"mode":"all"}}`, 409, nil)
	patch := fmt.Sprintf(`{"account_controls":{"deny_external_subs":[%d],"max_online_ips":3}}`, source.ID)
	var diff struct{ Before, After []string }
	f.request("POST", path+"/preview", strings.Replace(patch, "{", `{"format":"mihomo",`, 1), 200, &diff)
	if len(diff.Before) != 2 || len(diff.After) != 0 {
		t.Fatalf("unexpected multi-group draft %+v", diff)
	}
	var saved model.User
	f.request("PUT", path, patch, 200, &saved)
	if saved.Policy.MaxOnlineIPs != 3 || !saved.PersonalAccessDisabled || len(saved.Memberships) != 2 {
		t.Fatal("account controls changed the memberships")
	}
	check(false)
	f.request("PUT", path, `{"account_controls":{"deny_external_subs":[]}}`, 200, nil)
	check(true)
	relayPath := fmt.Sprintf("/api/relays/%d", relays[0].ID)
	f.request("PUT", relayPath, `{"enabled":false}`, 200, nil)
	f.request("PUT", relayPath, `{"enabled":true}`, 200, nil)
	raw = f.request("GET", "/sub/"+friend.SubToken+"?format=uri", "", 200, nil)
	if !strings.Contains(raw, "hk1.test") || strings.Contains(raw, "example.test") {
		t.Fatal("disabled relay retained its previous grants or affected independent direct permission")
	}
}
