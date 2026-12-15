package agent

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestAccessLogCollectorFastPathNoise(t *testing.T) {
	var col AccessLogCollector
	for range 100 {
		col.ObserveLine("singbox", "+0800 2026-12-09 02:10:01 INFO [1001 1ms] dns: exchanged example.com A 1.2.3.4")
		col.ObserveLine("singbox", "INFO[0012] sing-box started (0.04s)")
		col.ObserveLine("xray", "2026/12/09 02:10:01 [Warning] core: Xray started")
	}
	if entries := col.Drain(100); len(entries) != 0 {
		t.Fatalf("expected 0 entries for noise lines, got %+v", entries)
	}
}

func TestInstallKernelMetadataProxyFallback(t *testing.T) {
	const asset = "https://github.com/XTLS/Xray-core/releases/download/v1.2.3/kernel.zip"
	const releaseAPI = "https://api.github.com/repos/XTLS/Xray-core/releases/latest"
	const mirror = "https://mirror.example"

	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	f, _ := z.Create("fake.exe")
	_, _ = io.WriteString(f, "fallback-bin")
	_ = z.Close()
	hash := fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))

	var directTried, mirrorMetaTried bool
	client := &http.Client{Transport: releaseTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case releaseAPI:
			directTried = true
			return nil, errors.New("dial tcp: connection reset by peer")
		case mirror + "/" + releaseAPI:
			mirrorMetaTried = true
			body := fmt.Sprintf(`{"tag_name":"v1.2.3","assets":[{"browser_download_url":%q,"digest":"sha256:%s"}]}`, asset, hash)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
		case mirror + "/" + asset:
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(archive.Bytes())), Header: http.Header{}}, nil
		default:
			t.Fatalf("unexpected URL %s", r.URL)
			return nil, nil
		}
	})}

	s := NewMultiKernelSupervisor(t.TempDir(), map[string]KernelDriver{"xray": releaseDriver{url: asset}})
	defer s.Close()
	if err := s.installKernel(t.Context(), p.InstallKernelPayload{KernelType: "xray", Version: "latest", GitHubProxy: mirror}, client); err != nil {
		t.Fatalf("expected proxy metadata fallback to succeed, got: %v", err)
	}
	if !directTried || !mirrorMetaTried {
		t.Fatalf("expected direct then mirror metadata attempt: direct=%v mirror=%v", directTried, mirrorMetaTried)
	}
	b, err := os.ReadFile(s.kernels["xray"].bin)
	if err != nil || string(b) != "fallback-bin" {
		t.Fatalf("unexpected installed binary: %q err=%v", string(b), err)
	}
}

func TestUnlockProbeBlocksPrivateDestination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ip=203.0.113.1\nloc=US\n"))
	}))
	defer srv.Close()

	ep := unlockProbeEndpoints{
		TraceV4:     srv.URL,
		OpenAITrace: srv.URL,
		OpenAIAPI:   srv.URL,
		ClaudeTrace: srv.URL,
		ClaudeHome:  srv.URL,
		GeminiHome:  srv.URL,
		NetflixOrig: srv.URL,
		NetflixFull: srv.URL,
		DisneyHome:  srv.URL,
		YouTubePrem: srv.URL,
		TikTokHome:  srv.URL,
	}
	res, err := runUnlockProbeWithPolicy(context.Background(), p.ProbeUnlockPayload{Via: "direct", TimeoutMs: 1500}, ep, false)
	if err != nil {
		t.Fatalf("runUnlockProbeWithPolicy returned unexpected error: %v", err)
	}
	if res.IPv4 != nil {
		t.Fatalf("expected private loopback trace to be blocked, got IPv4=%+v", res.IPv4)
	}
	for _, svc := range res.Services {
		if svc.Status != "error" {
			t.Fatalf("expected private probe %s to fail with error, got %+v", svc.Key, svc)
		}
	}
}

func TestKickUserAllSingleDelete(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		paths = append(paths, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	c := &TrafficCollector{
		addr:   strings.TrimPrefix(srv.URL, "http://"),
		secret: "sec",
		prev: map[string]connStat{
			"c1": {ID: "c1"},
			"c2": {ID: "c2"},
		},
	}
	if err := c.KickUser(t.Context(), p.KickUserPayload{All: true}); err != nil {
		t.Fatalf("KickUser(All) failed: %v", err)
	}
	if len(paths) != 1 || paths[0] != "/connections" {
		t.Fatalf("expected single DELETE /connections call, got %v", paths)
	}
}
