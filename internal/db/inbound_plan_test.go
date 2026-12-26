package db

import (
	"errors"
	"github.com/orbishub/orbishub/internal/model"
	"testing"
)

func TestInboundPlanCancellationAndAtomicity(t *testing.T) {
	store := proxyStore(t)
	node, _, err := store.CreateNodeIdempotent(0, "", "", model.Node{Name: "target", Enabled: true}, &model.NodeInitializationSpec{Mode: "clone", AutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := store.ClaimNodeInitialization(node.ID, 0, "session", "run", false); err != nil || !ok {
		t.Fatal(err)
	}
	plan := InboundPlan{InitExecutionID: "run", Latency: &model.NodeLatencyTargets{Points: []string{"test"}}, Inbounds: []model.Inbound{{NodeID: node.ID, KernelType: "singbox", Name: "test", Protocol: "vless", Port: 443, Enabled: true, ConfigJSON: "{}"}}, Deployment: model.InboundDeployment{NodeID: node.ID, Kind: "init", Status: "syncing"}, ItemStatus: "syncing"}
	runtime := model.NodeKernel{KernelType: "singbox", Version: "1.0.0"}
	if err := store.UpsertInitializationKernel(node.ID, "run", runtime); err != nil {
		t.Fatal(err)
	}
	if _, err := store.TransitionNodeInitialization(node.ID, 0, "cancel"); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertInitializationKernel(node.ID, "run", runtime); err == nil {
		t.Fatal("cancelled install accepted")
	}
	if _, _, err := store.CommitInboundPlan(t.Context(), plan); !errors.Is(err, ErrInitVersionConflict) {
		t.Fatal(err)
	}
	plan.InitExecutionID = ""
	plan.Scope, plan.Key, plan.RequestHash = "single_inbound", "key", "hash"
	plan.Result = func(created []model.Inbound, dep model.InboundDeployment) any { return created[0] }
	if _, err = store.DB.Exec(`CREATE TRIGGER fail_result BEFORE INSERT ON inbound_idempotency_keys BEGIN SELECT RAISE(ABORT,'no result'); END`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.CommitInboundPlan(t.Context(), plan); err == nil {
		t.Fatal("partial write")
	}
	for _, table := range []string{"inbounds", "inbound_publish_states", "inbound_deployments", "inbound_deployment_items"} {
		var count int
		if err := store.DB.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s count=%d err=%v", table, count, err)
		}
	}
	current, err := store.GetNode(node.ID)
	if err != nil || current.LatencyTargets != nil {
		t.Fatalf("partial field update %v", err)
	}
	if _, err = store.DB.Exec("DROP TRIGGER fail_result"); err != nil {
		t.Fatal(err)
	}
	current.Name = "admin edit"
	if err = store.UpdateNode(current); err != nil {
		t.Fatal(err)
	}
	created, dep, err := store.CommitInboundPlan(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	current, err = store.GetNode(node.ID)
	if err != nil || current.Name != "admin edit" || current.LatencyTargets == nil {
		t.Fatal("lost node fields", err)
	}
	if err = store.FinishDeploymentInstall(dep, model.NodeKernel{KernelType: "singbox"}, "failed"); err != nil {
		t.Fatal(err)
	}
	failed, err := store.GetInboundDeployment(node.ID, dep.ID)
	if err != nil || failed.Status != "failed" || failed.Items[0].Status != "failed" {
		t.Fatal(failed, err)
	}
	if _, items, err := store.ResetDeploymentItemsForRetry(node.ID, dep.ID, "next"); err != nil || len(items) != 1 {
		t.Fatal(items, err)
	}
	if err = store.FinishDeploymentInstall(dep, model.NodeKernel{KernelType: "singbox"}, "stale"); err == nil {
		t.Fatal("stale execution accepted")
	}
	if err = store.DeleteInbound(created[0].ID); err != nil {
		t.Fatal(err)
	}
	if skipped, items, err := store.ResetDeploymentItemsForRetry(node.ID, dep.ID, "again"); err != nil || len(items) != 0 || skipped.Items[0].Status != "skipped" {
		t.Fatal(skipped, items, err)
	}
}
