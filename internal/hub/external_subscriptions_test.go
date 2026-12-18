package hub_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
)

type feedTransport func(*http.Request) (*http.Response, error)

func (fn feedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func serveExternalRequest(f *fixture, path string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set("Authorization", "Bearer "+f.token)
	rec := httptest.NewRecorder()
	f.s.ServeHTTP(rec, req)
	return rec
}

func TestExternalSyncRejectsEditedFeed(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f := setup(t)
			f.login("first-password", 200)
			feed, err := f.store.CreateExternalSubscription(model.ExternalSubscription{
				Name: "feed", URL: "https://old.example/feed", UserAgent: "test", Enabled: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			path := fmt.Sprintf("/api/external-subscriptions/%d", feed.ID)
			f.s.SetExternalSubClient(&http.Client{Transport: feedTransport(func(req *http.Request) (*http.Response, error) {
				f.request("PUT", path, `{"url":"https://new.example/feed","sync_now":false}`, 200, nil)
				return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("trojan://pw@old.example:443#old"))}, nil
			})})
			if rec := serveExternalRequest(f, path+"/sync", nil); rec.Code != http.StatusConflict {
				t.Fatalf("sync returned %d: %s", rec.Code, rec.Body)
			}
			got, err := f.store.GetExternalSubscription(feed.ID)
			if err != nil || got.URL != "https://new.example/feed" || got.LastSyncedAt != 0 || got.NodeCount != 0 || got.LastError != "" {
				t.Fatalf("stale response committed: %+v, %v", got, err)
			}
		})
	}
}

func TestExternalImportCannotWriteAfterRestore(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	backup := f.request("GET", "/api/backup/export", "", 200, nil)
	f.s.SetExternalSubClient(&http.Client{Transport: feedTransport(func(req *http.Request) (*http.Response, error) {
		f.request("POST", "/api/backup/restore", backup, 200, nil)
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("trojan://pw@old.example:443#old"))}, nil
	})})
	if rec := serveExternalRequest(f, "/api/external-nodes/import", strings.NewReader(`{"url":"https://old.example/feed","user_agent":"test"}`)); rec.Code != http.StatusConflict {
		t.Fatalf("import returned %d: %s", rec.Code, rec.Body)
	}
	nodes, err := f.store.ListExternalNodes()
	if err != nil || len(nodes) != 0 {
		t.Fatalf("stale import committed after restore: %v, %v", nodes, err)
	}
}

type delayedDeleteBody struct {
	body       io.Reader
	beforeRead func()
}

func (b delayedDeleteBody) Read(p []byte) (int, error) {
	b.beforeRead()
	return b.body.Read(p)
}

func TestExternalBatchDeleteCannotWriteAfterRestore(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	f.request("POST", "/api/external-nodes", `{"raw_uri":"trojan://pw@exit.example:443#exit"}`, 201, nil)
	backup := f.request("GET", "/api/backup/export", "", 200, nil)
	body := delayedDeleteBody{strings.NewReader(`{"all":true}`), sync.OnceFunc(func() {
		f.request("POST", "/api/backup/restore", backup, 200, nil)
	})}
	if rec := serveExternalRequest(f, "/api/external-nodes/batch-delete", body); rec.Code != http.StatusConflict {
		t.Fatalf("stale delete returned %d: %s", rec.Code, rec.Body)
	}
	nodes, err := f.store.ListExternalNodes()
	if err != nil || len(nodes) != 1 {
		t.Fatalf("stale delete removed restored nodes: %v, %v", nodes, err)
	}
}

func TestExternalNodeBatchDelete(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var n1, n2, n3 model.ExternalNode
	f.request("POST", "/api/external-nodes", `{"raw_uri":"trojan://p1@one.example:443#n1"}`, 201, &n1)
	f.request("POST", "/api/external-nodes", `{"raw_uri":"trojan://p2@two.example:443#n2"}`, 201, &n2)
	f.request("POST", "/api/external-nodes", `{"raw_uri":"trojan://p3@three.example:443#n3"}`, 201, &n3)

	f.request("POST", "/api/external-nodes/batch-delete", `{}`, 400, nil)

	var res struct {
		Deleted int64 `json:"deleted"`
	}
	f.request("POST", "/api/external-nodes/batch-delete", fmt.Sprintf(`{"ids":[%d,%d,%d]}`, n1.ID, n2.ID, n1.ID), 200, &res)
	if res.Deleted != 2 {
		t.Fatalf("expected 2 deleted, got %d", res.Deleted)
	}

	var remaining []model.ExternalNode
	f.request("GET", "/api/external-nodes", "", 200, &remaining)
	if len(remaining) != 1 || remaining[0].ID != n3.ID {
		t.Fatalf("unexpected remaining nodes: %+v", remaining)
	}

	f.request("POST", "/api/external-nodes/batch-delete", `{"all":true}`, 200, &res)
	if res.Deleted != 1 {
		t.Fatalf("expected 1 deleted on all, got %d", res.Deleted)
	}
	f.request("GET", "/api/external-nodes", "", 200, &remaining)
	if len(remaining) != 0 {
		t.Fatalf("expected 0 remaining nodes, got %d", len(remaining))
	}
}

func TestExternalSubscriptionLifecycleAndBackup(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var stage atomic.Int32
	stage.Store(1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch stage.Load() {
		case 1:
			w.Header().Set("Subscription-Userinfo", "upload=1000; download=2000; total=10000; expire=1893456000")
			_, _ = w.Write([]byte(`proxies:
  - name: "剩余流量：8 GB"
    type: trojan
    server: info.example
    port: 443
    password: x
  - name: "HK 01"
    type: anytls
    server: hk1.example
    port: 443
    password: pass1
    sni: hk1.example
  - name: "JP 01"
    type: trojan
    server: jp1.example
    port: 443
    password: pass2
`))
		case 2:
			w.Header().Set("Subscription-Userinfo", "upload=3000; download=4000; total=10000; expire=1893456000")
			_, _ = w.Write([]byte(`proxies:
  - name: "SG 01"
    type: trojan
    server: sg1.example
    port: 443
    password: pass3
`))
		case 4:
			_, _ = w.Write([]byte("trojan://pass2@jp1.example:443#JP%2001\nbroken-entry\n"))
		default:
			http.Error(w, "upstream unavailable", http.StatusBadGateway)
		}
	}))
	defer upstream.Close()
	f.s.SetExternalSubClient(upstream.Client())

	// Also add one manual external node that must remain untouched by subscription sync/delete.
	var manual model.ExternalNode
	f.request("POST", "/api/external-nodes", `{"raw_uri":"trojan://pm@manual.example:443#manual"}`, 201, &manual)

	// Create subscription (sync_now defaults to true).
	var created struct {
		Subscription model.ExternalSubscription `json:"subscription"`
		Synced       int                        `json:"synced"`
		FilteredInfo int                        `json:"filtered_info"`
	}
	f.request("POST", "/api/external-subscriptions", fmt.Sprintf(`{
		"name":"TestAirport",
		"url":%q,
		"tags":["airport"],
		"sync_interval_minutes":360,
		"force_insecure":true
	}`, upstream.URL), 201, &created)
	if created.Synced != 2 || created.FilteredInfo != 1 {
		t.Fatalf("unexpected initial sync result: %+v", created)
	}
	sub := created.Subscription
	if sub.NodeCount != 2 || sub.UploadBytes != 1000 || sub.DownloadBytes != 2000 || sub.TotalBytes != 10000 || sub.ExpireAt != 1893456000 {
		t.Fatalf("unexpected subscription metadata: %+v", sub)
	}

	// Verify backup export & restore preserves subscriptions and linked nodes.
	rawBackup := f.request("GET", "/api/backup/export", "", 200, nil)
	d := json.NewDecoder(bytes.NewReader([]byte(rawBackup)))
	d.UseNumber()
	var backup db.Backup
	if err := d.Decode(&backup); err != nil {
		t.Fatal(err)
	}
	if backup.Counts["external_subscriptions"] != 1 {
		t.Fatalf("unexpected backup counts: %v", backup.Counts)
	}
	if len(backup.Data.ExternalSubscriptions) != 1 || backup.Data.ExternalSubscriptions[0].Name != "TestAirport" {
		t.Fatalf("expected subscription in backup: %+v", backup.Data.ExternalSubscriptions)
	}
	f.request("POST", "/api/backup/restore", rawBackup, 200, nil)

	// Re-sync after upstream updates node list: old subscription nodes replaced, manual preserved.
	stage.Store(2)
	var synced struct {
		Subscription model.ExternalSubscription `json:"subscription"`
		Synced       int                        `json:"synced"`
	}
	f.request("POST", fmt.Sprintf("/api/external-subscriptions/%d/sync", sub.ID), "", 200, &synced)
	if synced.Synced != 1 || synced.Subscription.NodeCount != 1 || synced.Subscription.UploadBytes != 3000 {
		t.Fatalf("unexpected re-sync result: %+v", synced)
	}
	var allNodes []model.ExternalNode
	f.request("GET", "/api/external-nodes", "", 200, &allNodes)
	if len(allNodes) != 2 {
		t.Fatalf("expected 1 manual + 1 synced node, got %d: %+v", len(allNodes), allNodes)
	}

	path := fmt.Sprintf("/api/external-subscriptions/%d", sub.ID)
	stage.Store(1)
	var updated model.ExternalSubscription
	f.request("PUT", path, `{"sync_now":true}`, 200, &updated)
	if updated.ID != sub.ID || updated.NodeCount != 2 || updated.UploadBytes != 1000 {
		t.Fatalf("PUT sync response: %+v", updated)
	}
	f.request("GET", "/api/external-nodes", "", 200, &allNodes)
	if len(allNodes) != 3 {
		t.Fatalf("expected manual node and two refreshed nodes: %+v", allNodes)
	}

	stage.Store(4)
	f.request("POST", path+"/sync", "", 400, nil)
	if partial, err := f.store.GetExternalSubscription(sub.ID); err != nil || partial.NodeCount != 2 || !strings.Contains(partial.LastError, "Previous snapshot retained") {
		t.Fatalf("partial sync: %+v, %v", partial, err)
	}
	stage.Store(1)
	f.request("POST", path+"/sync", "", 200, &synced)
	if synced.Subscription.LastError != "" || synced.Synced != 2 {
		t.Fatalf("valid refresh did not recover: %+v", synced)
	}

	// Failing upstream records last_error without wiping existing synced nodes.
	stage.Store(3)
	f.request("PUT", path, `{"sync_now":true}`, 200, &updated)
	if updated.LastError == "" || updated.NodeCount != 2 {
		t.Fatalf("failed PUT sync response: %+v", updated)
	}
	f.request("POST", fmt.Sprintf("/api/external-subscriptions/%d/sync", sub.ID), "", 400, nil)
	var subs []model.ExternalSubscription
	f.request("GET", "/api/external-subscriptions", "", 200, &subs)
	if len(subs) != 1 || subs[0].LastError == "" || subs[0].NodeCount != 2 {
		t.Fatalf("expected last_error recorded with nodes preserved: %+v", subs)
	}
	f.request("GET", "/api/external-nodes", "", 200, &allNodes)
	if len(allNodes) != 3 {
		t.Fatalf("failed sync must not delete existing nodes: %+v", allNodes)
	}

	// Deleting subscription cascades delete of its nodes while preserving manual node.
	f.request("DELETE", fmt.Sprintf("/api/external-subscriptions/%d", sub.ID), "", 200, nil)
	f.request("GET", "/api/external-nodes", "", 200, &allNodes)
	if len(allNodes) != 1 || allNodes[0].ID != manual.ID {
		t.Fatalf("expected only manual node after subscription delete, got %+v", allNodes)
	}
}
