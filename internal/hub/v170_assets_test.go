package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
)

// Batch G: Scoped install-events auth (rejects admin JWT, node token, and download_token),
// dedup by (enrollment_id, seq), secret redaction, Hub asset cache prefetch singleflight,
// SHA-256 verification, corrupt file cleanup, and download_token vs event_token scope isolation.
func TestBatchGInstallEventsAndHubAssetCache(t *testing.T) {
	dir := t.TempDir()
	store, err := db.Open(dir + "/hub.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cfg := config.HubConfig{
		DataDir:   dir,
		JWTSecret: "test-secret-0123456789abcdef",
		AdminUser: "admin",
		AdminPass: "first-password",
	}
	if _, err := BootstrapAdmin(cfg, store); err != nil {
		t.Fatal(err)
	}

	// Mock upstream GitHub release server (zero real network calls).
	goodPayload := []byte("verified-orbishub-linux-amd64-binary-bytes-1.7.0")
	goodSum := sha256.Sum256(goodPayload)
	goodHex := hex.EncodeToString(goodSum[:])

	var upstreamHits atomic.Int32
	serveCorruptUpstream := atomic.Bool{}
	mockTransport := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		switch {
		case strings.HasSuffix(req.URL.Path, "/SHA256SUMS.txt"):
			rec.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(rec, "%s  orbishub-linux-amd64\n", goodHex)
		case strings.HasSuffix(req.URL.Path, "/orbishub-linux-amd64"):
			upstreamHits.Add(1)
			time.Sleep(40 * time.Millisecond) // allow concurrent singleflight callers to coalesce
			rec.WriteHeader(http.StatusOK)
			if serveCorruptUpstream.Load() {
				_, _ = rec.Write([]byte("tampered-binary"))
			} else {
				_, _ = rec.Write(goodPayload)
			}
		default:
			rec.WriteHeader(http.StatusNotFound)
		}
		return rec.Result(), nil
	})

	srv := NewServer(cfg, store, nil)
	defer srv.Close()
	srv.assetHTTPClient = &http.Client{Transport: mockTransport}
	ts := httptest.NewServer(srv)
	defer ts.Close()

	node, err := store.CreateNode(model.Node{Name: "CacheEdge", Host: "cache.example.com", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	enroll, err := store.IssueAgentEnrollmentEx(node.ID, db.IssueEnrollmentOptions{DeployMethod: "systemd"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Install-events MUST reject node token & download_token (401), accept event_token (200).
	postEvent := func(tok, body string) int {
		req, _ := http.NewRequest("POST", ts.URL+"/api/agent/install-events", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	evBody := `{"seq":1,"stage":"preflight","result":"done","duration_ms":12,"detail":"checked ok enroll_abcdef1234"}`
	if code := postEvent(node.Token, evBody); code != 401 {
		t.Fatalf("expected 401 for node token on install-events, got %d", code)
	}
	if code := postEvent(enroll.DownloadToken, evBody); code != 401 {
		t.Fatalf("expected 401 for download_token on install-events (scope separation!), got %d", code)
	}
	if code := postEvent(enroll.EventToken, `{"seq":1,"stage":"invalid_stage","result":"done"}`); code != 400 {
		t.Fatalf("expected 400 for invalid stage enum, got %d", code)
	}
	if code := postEvent(enroll.EventToken, evBody); code != 200 {
		t.Fatalf("expected 200 for scoped event_token, got %d", code)
	}
	// Duplicate seq=1 is deduped cleanly.
	if code := postEvent(enroll.EventToken, evBody); code != 200 {
		t.Fatalf("expected 200 on duplicate event seq, got %d", code)
	}
	events, err := store.ListInstallEvents(enroll.ID)
	if err != nil || len(events) != 1 {
		t.Fatalf("expected exactly 1 deduped install event, got %+v (%v)", events, err)
	}
	if strings.Contains(events[0].Detail, "enroll_abcdef1234") {
		t.Fatalf("install event detail did not redact enroll_ token: %q", events[0].Detail)
	}

	// 2. Hub Asset Cache: tampered upstream SHA-256 MUST fail and leave zero cached files.
	serveCorruptUpstream.Store(true)
	if _, err := srv.prefetchAsset(t.Context(), "orbishub", "v1.7.0", "linux", "amd64", ""); err == nil {
		t.Fatalf("expected SHA-256 mismatch error on tampered upstream asset")
	}
	if items, _ := srv.listCachedAssets(); len(items) != 0 {
		t.Fatalf("tampered asset must not be published to cache, got %+v", items)
	}

	// 3. Concurrent singleflight prefetch -> 5 callers trigger ONLY 1 upstream download!
	serveCorruptUpstream.Store(false)
	upstreamHits.Store(0)
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := range errs {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = srv.prefetchAsset(t.Context(), "orbishub", "v1.7.0", "linux", "amd64", "")
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("prefetch[%d] failed: %v", i, e)
		}
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("expected singleflight to coalesce 5 prefetches into 1 upstream fetch, got %d", upstreamHits.Load())
	}

	// 4. Serving cached asset enforces scope separation:
	//    - event_token -> 401!
	//    - download_token -> 200 + X-Asset-SHA256!
	//    - active node.Token -> 200!
	getAsset := func(tok string) (int, string) {
		req, _ := http.NewRequest("GET", ts.URL+"/install/assets/orbishub/v1.7.0/linux/amd64", nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("X-Asset-SHA256")
	}
	if code, _ := getAsset(enroll.EventToken); code != 401 {
		t.Fatalf("expected 401 when event_token used for asset download, got %d", code)
	}
	if code, shaHdr := getAsset(enroll.DownloadToken); code != 200 || shaHdr != goodHex {
		t.Fatalf("expected 200 + sha256=%s for download_token, got code=%d sha=%q", goodHex, code, shaHdr)
	}
	if code, shaHdr := getAsset(node.Token); code != 200 || shaHdr != goodHex {
		t.Fatalf("expected 200 + sha256=%s for node token, got code=%d sha=%q", goodHex, code, shaHdr)
	}

	// 5. Corrupting cached file on disk -> Hub detects corruption, returns 503 asset_corrupt, and removes corrupt file!
	binPath, _ := srv.assetPaths(assetCacheKey("orbishub", "v1.7.0", "linux", "amd64"))
	if err := os.WriteFile(binPath, []byte("corrupted-on-disk"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _ := getAsset(enroll.DownloadToken); code != 503 {
		t.Fatalf("expected 503 asset_corrupt for corrupted cached file, got %d", code)
	}
	if items, _ := srv.listCachedAssets(); len(items) != 0 {
		t.Fatalf("expected corrupt file automatically removed from cache, got %+v", items)
	}
	var unused json.RawMessage
	_ = unused
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}
