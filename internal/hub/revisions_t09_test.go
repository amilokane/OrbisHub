package hub_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func Test6_T09_ConfigHistoryConflictInvalidReferenceAndRestore(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	// 1. Create a template -> rev 1 recorded.
	var tpl model.SubTemplate
	f.request("POST", "/api/templates", `{"name":"Main Mihomo","format":"mihomo","content":"port: 7890\nproxies: []\n"}`, 201, &tpl)
	if tpl.Revision != 1 {
		t.Fatalf("expected initial revision 1, got %d", tpl.Revision)
	}

	// Window A updates template with expected_revision=1 -> succeeds (rev 2).
	var updatedA model.SubTemplate
	f.request("PUT", fmt.Sprintf("/api/templates/%d", tpl.ID),
		`{"name":"Main Mihomo","format":"mihomo","content":"port: 7891\nproxies: []\n","expected_revision":1}`, 200, &updatedA)
	if updatedA.Revision != 2 {
		t.Fatalf("expected revision 2 after Window A save, got %d", updatedA.Revision)
	}

	// Window B submits stale expected_revision=1 -> must receive 409 with current_revision=2 & diff so draft is preserved!
	var conflict struct {
		Error           string                    `json:"error"`
		CurrentRevision int64                     `json:"current_revision"`
		Current         model.SubTemplate         `json:"current"`
		Diff            []model.RevisionDiffEntry `json:"diff"`
	}
	f.request("PUT", fmt.Sprintf("/api/templates/%d", tpl.ID),
		`{"name":"Main Mihomo","format":"mihomo","content":"port: 7892\nproxies: []\n","expected_revision":1}`, 409, &conflict)
	if conflict.CurrentRevision != 2 || len(conflict.Diff) == 0 {
		t.Fatalf("expected 409 conflict with current_revision=2 and diff, got %+v", conflict)
	}

	// List revisions -> 2 revisions exist; restore rev 1 -> creates rev 3 without losing history!
	var revs []model.ConfigRevision
	f.request("GET", fmt.Sprintf("/api/revisions?object_type=sub_template&object_id=%d", tpl.ID), "", 200, &revs)
	if len(revs) != 2 {
		t.Fatalf("expected 2 revisions, got %d", len(revs))
	}
	rev1ID := revs[len(revs)-1].ID
	var restoreResp struct {
		Restored model.SubTemplate `json:"restored"`
	}
	f.request("POST", fmt.Sprintf("/api/revisions/%d/restore", rev1ID), "", 200, &restoreResp)
	if !strings.Contains(restoreResp.Restored.Content, "7890") || restoreResp.Restored.Revision != 3 {
		t.Fatalf("expected restored content 7890 at rev 3, got %+v", restoreResp.Restored)
	}

	// 2. Policy group referencing a node that gets deleted -> restore preview & restore MUST fail with explicit reason!
	var n model.Node
	f.request("POST", "/api/nodes", `{"name":"ephemeral-host","host":"198.51.100.66","enabled":true}`, 201, &n)
	var grp model.PolicyGroup
	f.request("POST", "/api/policy-groups", fmt.Sprintf(
		`{"name":"ScopedGroup","policy":{"mode":"filtered","node_ids":[%d]}}`, n.ID), 201, &grp)

	var grpRevs []model.ConfigRevision
	f.request("GET", fmt.Sprintf("/api/revisions?object_type=policy_group&object_id=%d", grp.ID), "", 200, &grpRevs)
	if len(grpRevs) == 0 {
		t.Fatalf("expected revision for policy group")
	}

	// Delete the referenced host!
	f.request("DELETE", fmt.Sprintf("/api/nodes/%d?force=1", n.ID), "", 200, nil)

	var prev model.RevisionRestorePreview
	f.request("GET", fmt.Sprintf("/api/revisions/%d/preview", grpRevs[0].ID), "", 200, &prev)
	if prev.Valid || len(prev.Errors) == 0 {
		t.Fatalf("expected invalid restore preview due to deleted host, got %+v", prev)
	}
	f.request("POST", fmt.Sprintf("/api/revisions/%d/restore", grpRevs[0].ID), "", 409, nil)
}
