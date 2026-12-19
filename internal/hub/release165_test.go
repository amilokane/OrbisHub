package hub

import (
	"fmt"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestTaskQueueBeyondAPILimitAndCancel(t *testing.T) {
	f := setupWhitebox(t)
	items := make([]model.TaskItem, 501)
	for i := range items {
		items[i].NodeID = int64(i + 1)
	}
	task, _, err := f.store.CreateTask(model.BackgroundTask{Type: model.TaskTypeKernelSync}, items)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.runTaskItems(task, 0, 4)
	got, err := f.store.GetTask(task.ID, 500, 1)
	if err != nil || got.SkippedItems != 501 || got.Status != "completed" || len(got.Items) != 1 {
		t.Fatal(got, err)
	}
	var attempts int
	if err := f.store.DB.QueryRow("SELECT COUNT(*) FROM task_attempts").Scan(&attempts); err != nil || attempts != 501 {
		t.Fatal(attempts, err)
	}
	queued, _, err := f.store.CreateTask(model.BackgroundTask{Type: model.TaskTypeKernelSync}, items[:1])
	if err != nil {
		t.Fatal(err)
	}
	it := queued.Items[0]
	it.Status = model.TaskItemRunning
	if n, err := f.store.CancelQueuedTaskItems(queued.ID); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if f.srv.commitTaskItem(it, 0) {
		t.Fatal("cancelled item was claimed")
	}
}

func TestRetiredEndpointsAndMissingTables(t *testing.T) {
	f := setupWhitebox(t)
	for _, path := range []string{"/api/payments", "/api/expenses", "/api/invitations", "/api/requests/1/approve", "/api/waitlist/1/promote", "/api/policy-groups/1/pricing", "/api/public/portal/me/requests"} {
		f.do("POST", path, "{}", nil, 404, nil)
	}
	f.do("PUT", "/api/policy-groups/1/pool", "{}", nil, 404, nil)
	f.do("POST", "/api/policy-groups", `{"name":"old-mode","quota_mode":"shared"}`, nil, 400, nil)
	b, err := f.store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b.Data.Settings["feature_billing"] = "true"
	b.Counts = b.Data.Counts()
	if _, err = f.store.DB.Exec("DROP TABLE traffic_pools;DROP TABLE join_requests;DROP TABLE payments"); err != nil {
		t.Fatal(err)
	}
	if err = f.store.RestoreBackup(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	after, err := f.store.ExportBackup(t.Context())
	if err != nil || after.Data.Settings["feature_billing"] != "" {
		t.Fatal(err)
	}
}

func TestHistoricalGroupTrafficAndManualReset(t *testing.T) {
	f := setupWhitebox(t)
	var u model.User
	var n model.Node
	var in model.Inbound
	f.do("POST", "/api/nodes", `{"name":"edge","host":"edge.example","enabled":true}`, nil, 201, &n)
	f.do("POST", fmt.Sprintf("/api/nodes/%d/inbounds", n.ID), `{"name":"edge","kernel_type":"singbox","protocol":"vmess","port":21000,"enabled":true,"config_json":"{}"}`, nil, 201, &in)
	f.do("POST", "/api/users", `{"username":"tester","enabled":true}`, nil, 201, &u)
	add := func(name string) model.GroupMembership {
		var group model.PolicyGroup
		var m model.GroupMembership
		f.do("POST", "/api/policy-groups", fmt.Sprintf(`{"name":%q,"traffic_limit":100,"policy":{"mode":"all"}}`, name), nil, 201, &group)
		f.do("POST", fmt.Sprintf("/api/policy-groups/%d/members", group.ID), fmt.Sprintf(`{"user_id":%d,"personal_access_action":"transfer"}`, u.ID), nil, 201, &m)
		return m
	}
	book := func(at time.Time, size int64) {
		t.Helper()
		if _, err := f.store.BookTraffic(n.ID, []p.TrafficReportPayload{{UserID: u.ID, InboundTag: fmt.Sprintf("in-%d", in.ID), Upload: size, CollectedAt: at.UnixNano()}}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	a := add("alpha")
	collected := time.Now()
	time.Sleep(time.Millisecond)
	b := add("beta")
	userPath := fmt.Sprintf("/api/users/%d", u.ID)
	f.do("PUT", userPath, `{"remark":"edited"}`, nil, 200, &u)
	if len(u.Memberships) != 2 {
		t.Fatal(u.Memberships)
	}
	f.do("POST", userPath+"/reset-traffic", "", nil, 409, nil)
	f.do("DELETE", fmt.Sprintf("/api/memberships/%d", a.ID), "", nil, 200, nil)
	book(collected, 50)
	a, err := f.store.GetGroupMembership(a.ID)
	if err != nil || a.Status != "left" || a.TrafficUsed != 50 {
		t.Fatal(a, err)
	}
	b, err = f.store.GetGroupMembership(b.ID)
	if err != nil || b.TrafficUsed != 0 {
		t.Fatal(b, err)
	}
	beforeReset := time.Now()
	book(beforeReset, 100)
	f.do("POST", userPath+"/reset-traffic", "", nil, 200, &u)
	if u.TrafficUsed != 0 || u.Memberships[0].TrafficUsed != 0 {
		t.Fatal(u)
	}
	book(beforeReset, 20)
	book(time.Now(), 7)
	got, err := f.store.GetUser(u.ID)
	if err != nil || got.TrafficUsed != 7 || got.Memberships[0].TrafficUsed != 7 {
		t.Fatal(got, err)
	}
}

func TestPartialAccessLossDoesNotKickOtherInbounds(t *testing.T) {
	old := model.User{ID: 1, Username: "alice", Enabled: true, PersonalAccessDisabled: true}
	for _, id := range []int64{1, 2} {
		old.Memberships = append(old.Memberships, model.GroupMembership{ID: id, Status: "active", QuotaUnlimited: true, Policy: model.AccessPolicy{Mode: "filtered", InboundIDs: []int64{id}}})
	}
	next := old
	next.Memberships = old.Memberships[1:]
	change := userSyncChange{old: old, next: next}
	ins := []model.Inbound{{ID: 1, NodeID: 1, Enabled: true, KernelType: "singbox"}, {ID: 2, NodeID: 1, Enabled: true, KernelType: "singbox"}}
	targets := map[db.NodeKernelRef]p.KickUserPayload{}
	change.collectTargets(model.Node{ID: 1}, ins, time.Now().Unix(), targets)
	if len(targets) != 1 {
		t.Fatal(targets)
	}
	for _, kick := range targets {
		if len(kick.UserIDs) != 0 {
			t.Fatal(kick)
		}
	}
	targets = map[db.NodeKernelRef]p.KickUserPayload{}
	change.collectTargets(model.Node{ID: 2}, ins[1:], time.Now().Unix(), targets)
	if len(targets) != 0 {
		t.Fatal(targets)
	}
}

func TestBookedQuotaLossKeepsOtherGrant(t *testing.T) {
	f := setupWhitebox(t)
	var u model.User
	f.do("POST", "/api/users", `{"username":"multi","enabled":true}`, nil, 201, &u)
	var nodes [2]model.Node
	var ins [2]model.Inbound
	for i := range nodes {
		f.do("POST", "/api/nodes", fmt.Sprintf(`{"name":"edge-%d","enabled":true}`, i), nil, 201, &nodes[i])
		f.do("POST", fmt.Sprintf("/api/nodes/%d/inbounds", nodes[i].ID), `{"name":"vmess","kernel_type":"singbox","protocol":"vmess","port":21000,"enabled":true,"config_json":"{}"}`, nil, 201, &ins[i])
		var g model.PolicyGroup
		f.do("POST", "/api/policy-groups", fmt.Sprintf(`{"name":"g-%d","traffic_limit":100,"policy":{"mode":"filtered","inbound_ids":[%d]}}`, i, ins[i].ID), nil, 201, &g)
		f.do("POST", fmt.Sprintf("/api/policy-groups/%d/members", g.ID), fmt.Sprintf(`{"user_id":%d,"personal_access_action":"transfer"}`, u.ID), nil, 201, nil)
	}
	now := time.Now()
	cross, err := f.store.BookTraffic(nodes[0].ID, []p.TrafficReportPayload{{UserID: u.ID, InboundTag: fmt.Sprintf("in-%d", ins[0].ID), Upload: 101}}, now)
	if err != nil || len(cross.UserIDs) != 1 {
		t.Fatal(cross.UserIDs, err)
	}
	next, err := f.store.GetUser(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	targets := map[db.NodeKernelRef]p.KickUserPayload{}
	change := userSyncChange{old: cross.Before[u.ID], next: next}
	for i, n := range nodes {
		change.collectTargets(n, ins[i:i+1], now.Unix(), targets)
	}
	if len(targets) != 1 || len(targets[db.NodeKernelRef{NodeID: nodes[0].ID, KernelType: "singbox"}].UserIDs) != 1 {
		t.Fatalf("unexpected kicks: %+v", targets)
	}
}

func TestCloneFailureRollsBackAndKeyBindsParameters(t *testing.T) {
	f := setupWhitebox(t)
	src, err := f.store.CreateNode(model.Node{Name: "src", Enabled: true, Routing: &model.NodeRouting{BlockBT: true}})
	if err != nil {
		t.Fatal(err)
	}
	dst, err := f.store.CreateNode(model.Node{Name: "dst", Enabled: true, TrafficUsed: 42})
	if err != nil {
		t.Fatal(err)
	}
	for _, port := range []int{30001, 30002} {
		if _, err := f.store.CreateInbound(model.Inbound{NodeID: src.ID, KernelType: "singbox", Name: fmt.Sprint(port), Protocol: "vmess", Port: port, Listen: "::", Enabled: true, ConfigJSON: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	req := model.HostCloneRequest{TargetNodeID: dst.ID, IncludeInbounds: true, IncludeRouting: true}
	for _, trigger := range []string{"BEFORE INSERT ON inbounds WHEN NEW.port=30002", "BEFORE UPDATE OF config ON nodes"} {
		if _, err := f.store.DB.Exec("CREATE TRIGGER block_clone " + trigger + " BEGIN SELECT RAISE(ABORT,'injected failure'); END"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.store.CloneNode(src.ID, req, "atomic"); err == nil {
			t.Fatalf("clone succeeded during %s", trigger)
		}
		if _, err := f.store.DB.Exec("DROP TRIGGER block_clone"); err != nil {
			t.Fatal(err)
		}
		if rows, err := f.store.ListInboundsByNode(dst.ID); err != nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
	}
	results := make(chan bool, 2)
	for range 2 {
		go func() {
			_, created, err := f.store.CloneNode(src.ID, req, "atomic")
			if err != nil {
				t.Error(err)
			}
			results <- created
		}()
	}
	if <-results == <-results {
		t.Fatal("expected one committed clone and one replay")
	}
	got, err := f.store.GetNode(dst.ID)
	if err != nil || got.Routing == nil || !got.Routing.BlockBT || got.Token != dst.Token || got.TrafficUsed != 42 {
		t.Fatalf("target state changed or route missing: %v", err)
	}
	req.IncludeRouting = false
	if _, _, err := f.store.CloneNode(src.ID, req, "atomic"); err != db.ErrIdempotencyConflict {
		t.Fatal(err)
	}
}
