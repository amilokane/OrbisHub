package hub

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestInstallCommitGenerationAndPeer(t *testing.T) {
	session := &peer{epoch: 1}
	server := &Server{WS: &WSManager{peers: map[int64]*peer{1: session}}}
	server.restoreEpoch.Store(1)
	writes := 0
	commit := func() error { writes++; return nil }
	if !server.withInstallPeer(1, 1, session, commit) {
		t.Fatal("current peer rejected")
	}
	server.WS.peers[1] = &peer{epoch: 1}
	server.withInstallPeer(1, 1, session, commit)
	server.restoreEpoch.Store(2)
	server.withInstallPeer(1, 1, server.WS.peers[1], commit)
	if writes != 1 {
		t.Fatalf("accepted %d commits", writes)
	}
}

func TestNodeSyncLocksAreIndependentAndCancellable(t *testing.T) {
	var locks nodeSyncLocks
	release := locks.lock(1)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	other, err := locks.acquire(ctx, 33)
	if err != nil {
		t.Fatal(err)
	}
	other()
	cancel()
	if _, err = locks.acquire(ctx, 1); err != context.Canceled {
		t.Fatal(err)
	}
	release()
	if len(locks.nodes) != 0 {
		t.Fatal("node lock leaked")
	}
}

func TestTaskIdentityAndInitSelection(t *testing.T) {
	hash := func(payload, checksum string) string {
		return taskRequestHash(createTaskRequest{Payload: map[string]string{"value": payload}, SHA256: checksum}, []int64{1}, "latest")
	}
	if hash("a", "1") == hash("b", "1") || hash("a", "1") == hash("a", "2") {
		t.Fatal("task identity omitted content")
	}
	server := &Server{}
	for _, mode := range []string{"clone", "template"} {
		if got := server.deriveInitRequiredKernels(model.NodeInitializationSpec{Mode: mode, SelectedItems: []string{"routing"}}); len(got) > 0 {
			t.Fatal(got)
		}
	}
	for _, allow := range []bool{false, true} {
		port, err := allocatePort(nil, map[int]bool{443: true}, 443, []string{"tcp"}, allow)
		if err != nil || (port != 0) != allow {
			t.Fatal(port, err)
		}
	}
}

func TestInitializationCancelStopsWork(t *testing.T) {
	fixture := setupWhitebox(t)
	node, _, err := fixture.store.CreateNodeIdempotent(0, "", "", model.Node{Name: "target", Enabled: true}, &model.NodeInitializationSpec{Mode: "clone", AutoStart: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := fixture.store.ClaimNodeInitialization(node.ID, 0, "session", "run", false); err != nil || !ok {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fixture.srv.initCancels = map[int64]context.CancelFunc{node.ID: cancel}
	fixture.do("POST", fmt.Sprintf("/api/nodes/%d/initialization/cancel", node.ID), "{}", nil, 200, nil)
	if ctx.Err() == nil {
		t.Fatal("cancel did not signal active work")
	}
	fixture.do("POST", "/api/tasks", `{"type":"kernel_restart","node_ids":[1]}`, nil, 400, nil)
	fixture.do("POST", "/api/tasks", `{"type":"kernel_restart","kernel_type":"unknown","node_ids":[1]}`, nil, 400, nil)
	user, err := fixture.store.CreateUser(model.User{Username: "quota"})
	if err != nil {
		t.Fatal(err)
	}
	fixture.srv.recordUserAlertActivity("quota_alert", fmt.Sprintf("user:%d:node_quota:42:warn", user.ID), "test")
	var count int
	if err = fixture.store.DB.QueryRow("SELECT count(*) FROM user_activity_logs WHERE user_id=? AND action='quota_warn'", user.ID).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestLatestKernelDoesNotUseOldAsset(t *testing.T) {
	fixture := setupWhitebox(t)
	server := fixture.srv
	server.assetHTTPClient = &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		response := httptest.NewRecorder()
		fmt.Fprint(response, `[{"tag_name":"v2.1.0"}]`)
		return response.Result(), nil
	})}
	if err := os.MkdirAll(server.assetCacheDir(), 0700); err != nil {
		t.Fatal(err)
	}
	content := []byte("old")
	info := model.CachedAssetInfo{Component: "singbox", Version: "v2.0.0", OS: "linux", Arch: "amd64", Size: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256(content)), VerifiedAt: time.Now().Unix()}
	binary, metadata := server.assetPaths(assetCacheKey(info.Component, info.Version, info.OS, info.Arch))
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(binary, content, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(metadata, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"", "latest", "2.0.0"} {
		payload := p.InstallKernelPayload{KernelType: "singbox", Version: version}
		server.attachHubCachedKernelAsset(t.Context(), model.Node{OS: "linux", Arch: "amd64"}, model.SystemSettings{HubPublicURL: "https://hub.example"}, &payload)
		if (payload.HubAssetURL != "") != (version == "2.0.0") || version != "2.0.0" && payload.Version != "v2.1.0" {
			t.Fatalf("request=%q: %+v", version, payload)
		}
	}
}
