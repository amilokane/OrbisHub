package hub_test

import (
	"fmt"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func TestTemplateUsageProtectsAssignmentsAndFormatRestores(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var tpl model.SubTemplate
	f.request("POST", "/api/templates", `{"name":"Managed","format":"mihomo","content":"proxies: []"}`, 201, &tpl)

	var group model.PolicyGroup
	f.request("POST", "/api/policy-groups", fmt.Sprintf(
		`{"name":"Template Group","policy":{"mode":"all","template_ids":{"mihomo":%d}}}`, tpl.ID), 201, &group)
	var user model.User
	f.request("POST", "/api/users", fmt.Sprintf(
		`{"username":"template-user","enabled":true,"policy":{"mode":"all","template_ids":{"mihomo":%d}}}`, tpl.ID), 201, &user)

	var templates []model.SubTemplate
	f.request("GET", "/api/templates", "", 200, &templates)
	if len(templates) != 1 || templates[0].InUseCount != 2 {
		t.Fatalf("expected user and policy-group references, got %+v", templates)
	}

	path := fmt.Sprintf("/api/templates/%d", tpl.ID)
	f.request("DELETE", path, "", 409, nil)
	f.request("PUT", path, `{"name":"Managed","format":"singbox","content":"{}"}`, 409, nil)

	f.request("PUT", fmt.Sprintf("/api/policy-groups/%d", group.ID), `{"policy":{"mode":"all"}}`, 200, nil)
	f.request("PUT", fmt.Sprintf("/api/users/%d", user.ID), `{"policy":{"mode":"all"}}`, 200, nil)
	f.request("PUT", path, `{"expected_revision":1,"name":"Managed","format":"singbox","content":"{}"}`, 200, &tpl)

	f.request("PUT", fmt.Sprintf("/api/users/%d", user.ID), fmt.Sprintf(
		`{"policy":{"mode":"all","template_ids":{"singbox":%d}}}`, tpl.ID), 200, nil)
	var revisions []model.ConfigRevision
	f.request("GET", fmt.Sprintf("/api/revisions?object_type=sub_template&object_id=%d", tpl.ID), "", 200, &revisions)
	if len(revisions) != 2 {
		t.Fatalf("expected both template format revisions, got %d", len(revisions))
	}
	oldRevision := revisions[len(revisions)-1]
	f.request("POST", fmt.Sprintf("/api/revisions/%d/restore", oldRevision.ID), "", 409, nil)

	f.request("PUT", fmt.Sprintf("/api/users/%d", user.ID), `{"policy":{"mode":"all"}}`, 200, nil)
	f.request("POST", fmt.Sprintf("/api/revisions/%d/restore", oldRevision.ID), "", 200, nil)
	f.request("DELETE", path, "", 200, nil)
}
