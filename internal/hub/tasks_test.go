package hub_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func Test4_TasksIdempotencyVerificationRetryCancelAndRestart(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var n1, n2 model.Node
	f.request("POST", "/api/nodes", `{"name":"task-node-1","host":"198.51.100.11","enabled":true}`, 201, &n1)
	f.request("POST", "/api/nodes", `{"name":"task-node-2","host":"198.51.100.12","enabled":true}`, 201, &n2)

	// 1. Idempotent task creation: same Idempotency-Key returns same batch; different payload returns 409.
	reqBody := fmt.Sprintf(`{"type":"agent_upgrade","node_ids":[%d,%d],"target_version":"v1.5.4","idempotency_key":"upgrade-key-1"}`, n1.ID, n2.ID)
	var first model.BackgroundTask
	f.request("POST", "/api/tasks", reqBody, 202, &first)
	if first.ID == 0 || len(first.Items) != 2 {
		t.Fatalf("expected task with 2 items, got %+v", first)
	}
	var second model.BackgroundTask
	f.request("POST", "/api/tasks", reqBody, 202, &second)
	if second.ID != first.ID {
		t.Fatalf("idempotent submit should return same task ID %d, got %d", first.ID, second.ID)
	}
	conflictBody := fmt.Sprintf(`{"type":"agent_upgrade","node_ids":[%d],"target_version":"v1.5.5","idempotency_key":"upgrade-key-1"}`, n1.ID)
	f.request("POST", "/api/tasks", conflictBody, 409, nil)

	// 2. Real WS upgrade verification:
	//    Create task item waiting for reconnect from old session, connect WS with new session -> Hello -> Heartbeat -> verified!
	wsURL := "ws" + strings.TrimPrefix(f.url, "http") + "/ws/agent"
	hdr := http.Header{"Authorization": {"Bearer " + n1.Token}}
	connOld, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial old ws: %v", err)
	}
	helloOld, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{AgentVersion: "1.5.3", OS: "linux", Arch: "amd64", SupportsUpgrade: true})
	_ = connOld.WriteJSON(helloOld)
	time.Sleep(80 * time.Millisecond)

	var diagBefore model.DeploymentStatus
	f.request("GET", fmt.Sprintf("/api/nodes/%d/deployment-status", n1.ID), "", 200, &diagBefore)
	oldSessionID := diagBefore.SessionID
	if oldSessionID == "" {
		t.Fatalf("expected active session id on connected agent")
	}

	t2, _, err := f.store.CreateTask(model.BackgroundTask{
		Type:          model.TaskTypeAgentUpgrade,
		Status:        "running",
		Initiator:     "admin",
		TargetVersion: "1.5.4",
		PayloadJSON:   "{}",
	}, []model.TaskItem{
		{
			NodeID:          n1.ID,
			NodeName:        n1.Name,
			Status:          model.TaskItemWaitingReconnect,
			Attempt:         1,
			ExecutionID:     "exec-1",
			SessionIDBefore: oldSessionID,
			FromVersion:     "1.5.3",
			TargetVersion:   "1.5.4",
			UpdatedAt:       time.Now().Unix(),
		},
		{
			NodeID:        n2.ID,
			NodeName:      n2.Name,
			Status:        model.TaskItemFailed,
			Attempt:       1,
			ExecutionID:   "exec-2",
			FromVersion:   "1.5.3",
			TargetVersion: "1.5.4",
			Error:         "network timeout",
			UpdatedAt:     time.Now().Unix(),
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Heartbeat from OLD session must NOT verify the upgrade!
	hbOld, _ := p.NewEnvelope(p.Heartbeat, "", p.HeartbeatPayload{CPUPercent: 5})
	_ = connOld.WriteJSON(hbOld)
	time.Sleep(80 * time.Millisecond)
	afterOldHB, _ := f.store.GetTask(t2.ID, 0, 50)
	if afterOldHB.Items[0].Status != model.TaskItemWaitingReconnect {
		t.Fatalf("stale session heartbeat must not verify item, got %s", afterOldHB.Items[0].Status)
	}
	_ = connOld.Close()

	// Stale execution ID update must be rejected!
	staleItem := afterOldHB.Items[0]
	staleItem.Status = model.TaskItemVerified
	if ok, _ := f.store.UpdateTaskItem(staleItem, "wrong-exec-id"); ok {
		t.Fatalf("update with stale execution ID must be rejected")
	}

	// 3-minute timeout moves waiting_reconnect -> pending_verify.
	if n, err := f.store.MarkStaleWaitingItemsPendingVerify(time.Now().Unix() + 10); err != nil || n != 1 {
		t.Fatalf("expected 1 item marked pending_verify, got n=%d err=%v", n, err)
	}
	afterTimeout, _ := f.store.GetTask(t2.ID, 0, 50)
	if afterTimeout.Items[0].Status != model.TaskItemPendingVerify || afterTimeout.PendingVerifyItems != 1 {
		t.Fatalf("expected pending_verify, got %+v", afterTimeout)
	}

	// New session reconnects with target version 1.5.4 -> Hello + Heartbeat -> verified!
	connNew, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial new ws: %v", err)
	}
	defer connNew.Close()
	helloNew, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{AgentVersion: "1.5.4", OS: "linux", Arch: "amd64", SupportsUpgrade: true})
	_ = connNew.WriteJSON(helloNew)
	time.Sleep(80 * time.Millisecond)
	hbNew, _ := p.NewEnvelope(p.Heartbeat, "", p.HeartbeatPayload{CPUPercent: 4})
	_ = connNew.WriteJSON(hbNew)
	time.Sleep(80 * time.Millisecond)

	var verified model.BackgroundTask
	f.request("GET", fmt.Sprintf("/api/tasks/%d", t2.ID), "", 200, &verified)
	if verified.Items[0].Status != model.TaskItemVerified || verified.CompletedItems != 1 {
		t.Fatalf("expected verified after new session hello+heartbeat, got %+v", verified)
	}

	// 3. Partial failure retry: ONLY failed item (n2) is retried!
	retried, err := f.store.RetryFailedTaskItems(t2.ID)
	if err != nil || len(retried) != 1 || retried[0].NodeID != n2.ID || retried[0].Attempt != 2 {
		t.Fatalf("expected only n2 retried at attempt 2, got %+v err=%v", retried, err)
	}

	// 4. Cancel queued item leaves verified item untouched.
	var cancelRes struct {
		Cancelled int                  `json:"cancelled"`
		Task      model.BackgroundTask `json:"task"`
	}
	f.request("POST", fmt.Sprintf("/api/tasks/%d/cancel", t2.ID), "", 200, &cancelRes)
	if cancelRes.Cancelled != 1 || cancelRes.Task.Items[1].Status != model.TaskItemCancelled || cancelRes.Task.Items[0].Status != model.TaskItemVerified {
		t.Fatalf("expected 1 cancelled item and 1 preserved verified item, got %+v", cancelRes)
	}

	// 5. Auto-update policy CRUD & host card active_task badge check.
	var pol model.AutoUpdatePolicy
	f.request("PUT", "/api/auto-update", `{"enabled":true,"channel":"pinned","target_version":"1.5.4","canary_count":1,"concurrency":2,"pause_on_failure":true}`, 200, &pol)
	if !pol.Enabled || pol.CanaryCount != 1 || pol.Concurrency != 2 {
		t.Fatalf("unexpected auto-update policy: %+v", pol)
	}

	// 6. Hub restart recovery marks in-flight running items as pending_verify & exposes host card badge.
	t4, _, _ := f.store.CreateTask(model.BackgroundTask{
		Type: model.TaskTypeAgentUpgrade, Status: "running", Initiator: "admin", PayloadJSON: "{}",
	}, []model.TaskItem{{NodeID: n1.ID, NodeName: n1.Name, Status: model.TaskItemRunning, Attempt: 1, ExecutionID: "exec-run"}})
	if err := f.store.ReconcileTasksOnStartup(); err != nil {
		t.Fatal(err)
	}
	afterRestart, _ := f.store.GetTask(t4.ID, 0, 50)
	if afterRestart.Items[0].Status != model.TaskItemPendingVerify {
		t.Fatalf("expected running item to become pending_verify on startup, got %s", afterRestart.Items[0].Status)
	}
	var nodes []model.Node
	f.request("GET", "/api/nodes", "", 200, &nodes)
	foundBadge := false
	for _, n := range nodes {
		if n.ID == n1.ID && n.ActiveTask != nil && n.ActiveTask.Status == model.TaskItemPendingVerify {
			foundBadge = true
		}
	}
	if !foundBadge {
		t.Fatalf("expected active_task badge on host with pending_verify task")
	}
}

func TestOnlineSyncTaskAcceptsAckAndReleasesHostLock(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var n model.Node
	f.request("POST", "/api/nodes", `{"name":"task-edge","enabled":true}`, 201, &n)
	if _, err := f.store.CreateInbound(model.Inbound{NodeID: n.ID, KernelType: "singbox", Name: "metered", Protocol: "vmess", Port: 23456, Listen: "::", Enabled: true, ConfigJSON: "{}"}); err != nil {
		t.Fatal(err)
	}
	ws := userOpsSocket(t, f, n)
	for _, kind := range []string{"kernel_sync", "config_restore"} {
		var task model.BackgroundTask
		f.request("POST", "/api/tasks", fmt.Sprintf(`{"type":%q,"node_ids":[%d],"kernel_type":"singbox"}`, kind, n.ID), 202, &task)
		userConfig(t, ws, readUserCommand(t, ws))
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			got, err := f.store.GetTask(task.ID, 0, 1)
			if err != nil {
				t.Fatal(err)
			}
			if got.CompletedItems == 1 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		got, err := f.store.GetTask(task.ID, 0, 1)
		if err != nil || got.CompletedItems != 1 {
			t.Fatal(got, err)
		}
	}
}
