package db

import (
	"fmt"
	"github.com/orbishub/orbishub/internal/model"
	"testing"
	"time"
)

func TestAutoUpgradeHistoryIgnoresUnrelatedTasks(t *testing.T) {
	store := proxyStore(t)
	for index := range 16 {
		initiator, status, itemStatus := "admin", "completed", "verified"
		if index == 0 {
			initiator = "auto_update"
		}
		if index == 1 {
			initiator, status, itemStatus = "auto_update", "failed", "rolled_back"
		}
		if index == 2 {
			initiator, status, itemStatus = "auto_update", "running", "pending_verify"
		}
		if _, _, err := store.CreateTask(model.BackgroundTask{Type: model.TaskTypeAgentUpgrade, TargetVersion: "2.0.0", Initiator: initiator, Status: status}, []model.TaskItem{{NodeID: 1, Status: itemStatus, ExecutionID: fmt.Sprint(index)}}); err != nil {
			t.Fatal(err)
		}
	}
	history, err := store.AutoUpgradeHistory("2.0.0")
	if err != nil || !history.Active || !history.Passed || history.Failures != 1 {
		t.Fatal(history, err)
	}
	other, err := store.AutoUpgradeHistory("3.0.0")
	if err != nil || other != (AutoUpgradeHistory{}) {
		t.Fatal(other, err)
	}
}

func TestConfirmDeploymentBeyondRecentWindow(t *testing.T) {
	store := proxyStore(t)
	node, err := store.CreateNode(model.Node{Name: "test", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	var oldest, first int64
	for index := range 22 {
		created, dep, err := store.CommitInboundPlan(t.Context(), InboundPlan{Inbounds: []model.Inbound{{NodeID: node.ID, Name: "in", KernelType: "singbox", Protocol: "vless", ConfigJSON: "{}", Port: 1000 + index, Enabled: true}}, Deployment: model.InboundDeployment{NodeID: node.ID, Kind: "single", Status: "syncing"}, ItemStatus: "syncing"})
		if err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			oldest, first = dep.ID, created[0].ID
		}
	}
	if err := store.ConfirmKernelRuntimeSnapshot(model.RuntimeAuthSnapshot{NodeID: node.ID, KernelType: "singbox", ConfirmedHash: "verified", InboundIDs: []int64{first}}); err != nil {
		t.Fatal(err)
	}
	dep, err := store.GetInboundDeployment(node.ID, oldest)
	if err != nil || dep.Status != "deployed" {
		t.Fatal(dep, err)
	}
}

func TestForecastWithoutResetAndPartialHistory(t *testing.T) {
	store := proxyStore(t)
	user, err := store.CreateUser(model.User{Username: "noreset", TrafficLimit: 500})
	if err != nil {
		t.Fatal(err)
	}
	node, err := store.CreateNode(model.Node{Name: "forecast", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	if _, err = store.DB.Exec("UPDATE users SET reset_day=0,created_at=? WHERE id=?", today.AddDate(0, 0, -6).Add(time.Hour), user.ID); err != nil {
		t.Fatal(err)
	}
	for _, days := range []int{-6, -4, -1, 0, -2} {
		if _, err = store.DB.Exec("INSERT INTO traffic_hourly VALUES(?,?,?,1,100,0)", today.AddDate(0, 0, days).Unix(), node.ID, user.ID); err != nil {
			t.Fatal(err)
		}
		forecast, err := store.ComputeTrafficForecast("user", user.ID, today)
		if err != nil {
			t.Fatal(err)
		}
		if forecast.ResetAt != 0 || forecast.CrossesResetDay || forecast.SufficientSamples != (days == -2) {
			t.Fatalf("day %d: %+v", days, forecast)
		}
	}
	if _, err = store.DB.Exec("DROP TABLE traffic_hourly"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.ComputeTrafficForecast("user", user.ID, today); err == nil {
		t.Fatal("ignored history error")
	}
}

func TestMembershipGraceOnAssignmentAndReassignment(t *testing.T) {
	store := proxyStore(t)
	expiry := time.Now().Add(48 * time.Hour).Unix()
	user, err := store.CreateUser(model.User{Username: "member", Enabled: true, ExpireAt: expiry})
	if err != nil {
		t.Fatal(err)
	}
	for _, days := range []int{2, 4} {
		group, err := store.CreatePolicyGroup(model.PolicyGroup{Name: fmt.Sprint(days), GraceDays: days, Policy: model.AccessPolicy{Mode: "all"}})
		if err != nil {
			t.Fatal(err)
		}
		if err = store.WriteUserPatch(user.ID, UserPatch{PolicyGroupID: &group.ID}); err != nil {
			t.Fatal(err)
		}
		snapshot, err := store.UserByToken(user.SubToken)
		if err != nil || len(snapshot.Memberships) != 1 || snapshot.Memberships[0].GraceUntil != expiry+int64(days)*86400 {
			t.Fatal(snapshot.Memberships, err)
		}
	}
}
