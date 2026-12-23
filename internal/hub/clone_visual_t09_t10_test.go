package hub_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
	"gopkg.in/yaml.v3"
)

func Test7_T09_T10_HostCloneIdempotencyAndVisualSubPreview(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	// 1. Setup Source & Target hosts + 2 inbounds on Source.
	var src, dst model.Node
	f.request("POST", "/api/nodes", `{"name":"JP-Source","host":"198.51.100.71","enabled":true,"tags":["premium"]}`, 201, &src)
	f.request("POST", "/api/nodes", `{"name":"HK-Target","host":"198.51.100.72","enabled":true}`, 201, &dst)
	dstOrigToken := dst.Token

	var in1, in2 model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", src.ID),
		`{"name":"JP-VMess-1","kernel_type":"singbox","protocol":"vmess","listen":"::","port":20001,"enabled":true,"config_json":"{}"}`, 201, &in1)
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", src.ID),
		`{"name":"JP-VMess-2","kernel_type":"singbox","protocol":"vmess","listen":"::","port":20002,"enabled":true,"config_json":"{}"}`, 201, &in2)

	// Add a conflicting port 20002 on Target to test port-conflict rejection (zero partial config!).
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", dst.ID),
		`{"name":"HK-Existing","kernel_type":"singbox","protocol":"vmess","listen":"::","port":20002,"enabled":true,"config_json":"{}"}`, 201, nil)

	cloneFailReq := fmt.Sprintf(`{"target_node_id":%d,"include_inbounds":true,"conflict_mode":"fail","idempotency_key":"clone-fail-1"}`, dst.ID)
	f.request("POST", fmt.Sprintf("/api/nodes/%d/clone", src.ID), cloneFailReq, 409, nil)

	// Verify target still has ONLY its 1 existing inbound (no partial config created!).
	var dstInboundsAfterFail []model.Inbound
	f.request("GET", fmt.Sprintf("/api/nodes/%d/inbounds", dst.ID), "", 200, &dstInboundsAfterFail)
	if len(dstInboundsAfterFail) != 1 {
		t.Fatalf("expected zero partial inbounds on conflict, got %d", len(dstInboundsAfterFail))
	}

	// Now clone with conflict_mode=skip + Idempotency-Key -> creates 1 inbound (20001); replay returns same result without duplicates!
	cloneSkipReq := fmt.Sprintf(`{"target_node_id":%d,"include_inbounds":true,"conflict_mode":"skip","idempotency_key":"clone-ok-1"}`, dst.ID)
	var cloneRes1, cloneRes2 struct {
		CreatedInbounds int `json:"created_inbounds"`
	}
	f.request("POST", fmt.Sprintf("/api/nodes/%d/clone", src.ID), cloneSkipReq, 200, &cloneRes1)
	f.request("POST", fmt.Sprintf("/api/nodes/%d/clone", src.ID), cloneSkipReq, 200, &cloneRes2)
	if cloneRes1.CreatedInbounds != 1 || cloneRes2.CreatedInbounds != 1 {
		t.Fatalf("expected idempotent created_inbounds=1, got %+v / %+v", cloneRes1, cloneRes2)
	}
	var dstInboundsAfterOK []model.Inbound
	f.request("GET", fmt.Sprintf("/api/nodes/%d/inbounds", dst.ID), "", 200, &dstInboundsAfterOK)
	if len(dstInboundsAfterOK) != 2 {
		t.Fatalf("expected exactly 2 inbounds on target after idempotent retry, got %d", len(dstInboundsAfterOK))
	}
	// Verify target host identity & token preserved!
	var dstAfter model.Node
	f.request("GET", fmt.Sprintf("/api/nodes/%d", dst.ID), "", 200, &dstAfter)
	if dstAfter.Token != dstOrigToken || dstAfter.Host != "198.51.100.72" {
		t.Fatalf("target host identity/token was modified during clone")
	}

	// Host Templates CRUD.
	var ht model.HostTemplate
	f.request("POST", "/api/host-templates", fmt.Sprintf(`{"name":"Edge Standard","description":"Standard VMess stack","source_node_id":%d}`, src.ID), 201, &ht)
	if ht.ID == 0 {
		t.Fatalf("expected host template created")
	}

	// 2. T10 Visual Subscription Preview:
	//    User A authorized for ALL nodes (4 inbounds across src+dst), User B authorized ONLY for src (2 inbounds)!
	var uAll, uSrcOnly model.User
	f.request("POST", "/api/users", `{"username":"user-all","enabled":true,"policy":{"mode":"all"}}`, 201, &uAll)
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"user-src","enabled":true,"policy":{"mode":"filtered","node_ids":[%d]}}`, src.ID), 201, &uSrcOnly)
	f.confirmInbounds(src.ID, "singbox")
	f.confirmInbounds(dst.ID, "singbox")

	// Cycle validation must reject cyclic proxy groups!
	f.request("POST", "/api/templates/visual-preview", fmt.Sprintf(`{
		"format":"mihomo","user_id":%d,
		"rules":{"order_mode":"region","groups":[
			{"name":"A","type":"select","child_groups":["B"]},
			{"name":"B","type":"select","child_groups":["A"]}
		]}
	}`, uAll.ID), 400, nil)

	// Valid Mihomo preview for uAll (4 endpoints) vs uSrcOnly (2 endpoints) -> parses as valid YAML!
	var prevAll, prevSrc struct {
		EndpointCount  int                           `json:"endpoint_count"`
		OrderedNodes   []string                      `json:"ordered_nodes"`
		GroupCounts    map[string]int                `json:"group_counts"`
		GroupNodes     map[string][]string           `json:"group_nodes"`
		NodeTags       map[string][]string           `json:"node_tags"`
		CapabilityDiff model.SubFormatCapabilityDiff `json:"capability_diff"`
		Rendered       string                        `json:"rendered"`
	}
	rulesJSON := `{"order_mode":"region","groups":[{"name":"Proxy","type":"select","child_groups":["Auto"]},{"name":"Auto","type":"url-test","include_auto_new":true},{"name":"Empty","type":"url-test","regions":["US"]},{"name":"Premium","type":"select","tags":["premium"]}]}`
	f.request("POST", "/api/templates/visual-preview", fmt.Sprintf(`{"format":"mihomo","user_id":%d,"rules":%s}`, uAll.ID, rulesJSON), 200, &prevAll)
	f.request("POST", "/api/templates/visual-preview", fmt.Sprintf(`{"format":"mihomo","user_id":%d,"rules":%s}`, uSrcOnly.ID, rulesJSON), 200, &prevSrc)
	if prevAll.EndpointCount != 4 || prevSrc.EndpointCount != 2 {
		t.Fatalf("per-user isolation failed: all=%d srcOnly=%d", prevAll.EndpointCount, prevSrc.EndpointCount)
	}
	if len(prevAll.GroupNodes["Auto"]) != 4 || len(prevAll.GroupNodes["Proxy"]) != 4 || prevAll.GroupNodes["Empty"] == nil || len(prevAll.GroupNodes["Empty"]) != 0 {
		t.Fatalf("unexpected group members: %+v", prevAll.GroupNodes)
	}
	if len(prevSrc.GroupNodes["Auto"]) != 2 || len(prevSrc.GroupNodes["Proxy"]) != 2 {
		t.Fatalf("preview leaked nodes outside the selected user policy: %+v", prevSrc.GroupNodes)
	}
	if len(prevAll.GroupNodes["Premium"]) != 2 || len(prevAll.NodeTags["JP-VMess-1"]) != 1 {
		t.Fatalf("preview omitted endpoint tags or tag-filter matches: tags=%+v groups=%+v", prevAll.NodeTags, prevAll.GroupNodes)
	}
	var mihomoDoc map[string]any
	if err := yaml.Unmarshal([]byte(prevSrc.Rendered), &mihomoDoc); err != nil || mihomoDoc["proxy-groups"] == nil {
		t.Fatalf("rendered mihomo YAML invalid: err=%v", err)
	}

	// Persisted rules must render for default and explicitly selected downloads.
	rules := `{"groups":[{"name":"CustomEdge","type":"select","include_auto_new":true}]}`
	var tpl model.SubTemplate
	f.request("POST", "/api/templates", fmt.Sprintf(`{"name":"edge","format":"mihomo","is_default":true,"content":"{}","rules_json":%q}`, rules), 201, &tpl)
	path := fmt.Sprintf("/api/templates/%d", tpl.ID)
	checkDownload := func(want bool) {
		t.Helper()
		for _, suffix := range []string{"", fmt.Sprintf("&template=%d", tpl.ID)} {
			rendered := f.request("GET", "/sub/"+uAll.SubToken+"?format=mihomo"+suffix, "", 200, nil)
			if strings.Contains(rendered, "CustomEdge") != want {
				t.Fatalf("unexpected visual rules, want custom group=%v", want)
			}
		}
	}
	f.request("PUT", path, `{"expected_revision":1,"content":"port: 7890"}`, 200, nil)
	f.request("PUT", path, `{"expected_revision":1,"rules_json":null,"content":"port: 9999"}`, 409, nil)
	checkDownload(true)
	revisions, err := f.store.ListConfigRevisions("sub_template", tpl.ID, 5)
	if err != nil || len(revisions) != 2 {
		t.Fatal(len(revisions), err)
	}
	f.request("PUT", path, `{"expected_revision":2,"rules_json":null}`, 200, nil)
	checkDownload(false)
	f.request("POST", fmt.Sprintf("/api/revisions/%d/restore", revisions[0].ID), "", 200, nil)
	checkDownload(true)
	raw := f.request("GET", "/api/backup/export", "", 200, nil)
	f.request("PUT", path, `{"rules_json":""}`, 200, nil)
	checkDownload(false)
	f.request("POST", "/api/backup/restore", raw, 200, nil)
	f.confirmInbounds(src.ID, "singbox")
	f.confirmInbounds(dst.ID, "singbox")
	checkDownload(true)

	// Valid sing-box preview parses cleanly as valid JSON with injected visual selector/urltest!
	var prevSB struct {
		EndpointCount int    `json:"endpoint_count"`
		Rendered      string `json:"rendered"`
	}
	f.request("POST", "/api/templates/visual-preview", fmt.Sprintf(`{"format":"singbox","user_id":%d,"rules":%s}`, uSrcOnly.ID, rulesJSON), 200, &prevSB)
	var sbDoc map[string]any
	if err := json.Unmarshal([]byte(prevSB.Rendered), &sbDoc); err != nil || sbDoc["outbounds"] == nil {
		t.Fatalf("rendered sing-box JSON invalid: err=%v", err)
	}

	// Surge capability diff explicitly reports unsupported auto-inject visual groups.
	var prevSurge struct {
		CapabilityDiff model.SubFormatCapabilityDiff `json:"capability_diff"`
	}
	f.request("POST", "/api/templates/visual-preview", fmt.Sprintf(`{"format":"surge","user_id":%d,"rules":%s}`, uSrcOnly.ID, rulesJSON), 200, &prevSurge)
	if len(prevSurge.CapabilityDiff.UnsupportedFeatures) == 0 {
		t.Fatalf("expected Surge capability diff to list unsupported visual group auto-injection")
	}
}
