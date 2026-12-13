package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestRunUnlockProbeAndDetectIP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/trace-v4":
			_, _ = w.Write([]byte("ip=203.0.113.10\nloc=JP\n"))
		case strings.HasPrefix(r.URL.Path, "/meta/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success":      true,
				"country":      "Japan",
				"country_code": "JP",
				"region":       "Tokyo",
				"city":         "Tokyo",
				"connection": map[string]any{
					"asn": 2516,
					"isp": "KDDI Corporation",
					"org": "KDDI",
				},
				"security": map[string]any{"hosting": false},
			})
		case r.URL.Path == "/openai-trace":
			_, _ = w.Write([]byte("loc=JP\n"))
		case r.URL.Path == "/openai-api":
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":"missing api key"}}`))
		case r.URL.Path == "/claude-trace":
			_, _ = w.Write([]byte("loc=JP\n"))
		case r.URL.Path == "/claude-home":
			w.WriteHeader(200)
			_, _ = w.Write([]byte("ok"))
		case r.URL.Path == "/gemini":
			w.WriteHeader(200)
			_, _ = w.Write([]byte("welcome to gemini"))
		case r.URL.Path == "/nf-full":
			w.WriteHeader(404)
		case r.URL.Path == "/nf-orig":
			w.Header().Set("X-Originating-Url", "https://www.netflix.com/jp-en/title/80018499")
			w.WriteHeader(200)
		case r.URL.Path == "/disney":
			w.WriteHeader(200)
		case r.URL.Path == "/yt":
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"INNERTUBE_CONTEXT_GL":"JP"}`))
		case r.URL.Path == "/tiktok":
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"region":"JP"}`))
		case r.URL.Path == "/ip4":
			_, _ = w.Write([]byte("203.0.113.10\n"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	ep := unlockProbeEndpoints{
		TraceV4:     srv.URL + "/trace-v4",
		TraceV6:     srv.URL + "/missing",
		IPMetaURL:   srv.URL + "/meta/%s",
		OpenAITrace: srv.URL + "/openai-trace",
		OpenAIAPI:   srv.URL + "/openai-api",
		ClaudeTrace: srv.URL + "/claude-trace",
		ClaudeHome:  srv.URL + "/claude-home",
		GeminiHome:  srv.URL + "/gemini",
		NetflixOrig: srv.URL + "/nf-orig",
		NetflixFull: srv.URL + "/nf-full",
		DisneyHome:  srv.URL + "/disney",
		YouTubePrem: srv.URL + "/yt",
		TikTokHome:  srv.URL + "/tiktok",
	}
	res, err := runUnlockProbe(context.Background(), p.ProbeUnlockPayload{Via: "direct", TimeoutMs: 3000}, ep)
	if err != nil {
		t.Fatalf("runUnlockProbe failed: %v", err)
	}
	if res.IPv4 == nil || res.IPv4.IP != "203.0.113.10" || res.IPv4.ASN != "AS2516" || res.IPv4.IPType != "isp" {
		t.Fatalf("unexpected IPv4 egress info: %+v", res.IPv4)
	}
	byKey := map[string]string{}
	for _, s := range res.Services {
		byKey[s.Key] = s.Status + ":" + s.Region
	}
	if byKey["openai"] != "unlocked:JP" || byKey["claude"] != "unlocked:JP" || byKey["netflix"] != "originals:JP" || byKey["youtube"] != "unlocked:JP" || byKey["tiktok"] != "unlocked:JP" {
		t.Fatalf("unexpected service unlock map: %+v", byKey)
	}

	ipAck := detectPublicIP(context.Background(), p.DetectPublicIPPayload{Family: "ipv4", TimeoutMs: 2000}, ipDetectSources{
		V4: []string{srv.URL + "/ip4"},
	})
	if !ipAck.OK || ipAck.IPv4 != "203.0.113.10" {
		t.Fatalf("unexpected detectPublicIP result: %+v", ipAck)
	}
}

func TestUnlockProbeRedirectsLargeYouTubeAndMetadataFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/trace-v4":
			_, _ = w.Write([]byte("ip=198.51.100.22\nloc=US\n"))
		case strings.HasPrefix(r.URL.Path, "/meta-primary/"):
			w.WriteHeader(429) // Simulate ipwho.is rate limit
		case strings.HasPrefix(r.URL.Path, "/meta-fallback/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"country_name": "United States",
				"country_code": "US",
				"region":       "California",
				"city":         "San Jose",
				"asn":          "AS7922",
				"org":          "Comcast Cable Communications, LLC",
			})
		case r.URL.Path == "/openai-trace":
			_, _ = w.Write([]byte("loc=US\n"))
		case r.URL.Path == "/openai-api":
			w.WriteHeader(401)
		case r.URL.Path == "/claude-trace":
			_, _ = w.Write([]byte("loc=US\n"))
		case r.URL.Path == "/claude-home":
			http.Redirect(w, r, "/app-unavailable-in-region", http.StatusFound)
		case r.URL.Path == "/app-unavailable-in-region":
			w.WriteHeader(200)
			_, _ = w.Write([]byte("<html>landing</html>"))
		case r.URL.Path == "/gemini":
			http.Redirect(w, r, "/unsupported-country", http.StatusFound)
		case r.URL.Path == "/unsupported-country":
			w.WriteHeader(200)
			_, _ = w.Write([]byte("<html>page</html>"))
		case r.URL.Path == "/disney":
			http.Redirect(w, r, "/unavailable", http.StatusFound)
		case r.URL.Path == "/unavailable":
			w.WriteHeader(200)
			_, _ = w.Write([]byte("<html>sorry</html>"))
		case r.URL.Path == "/nf-full":
			w.WriteHeader(200)
		case r.URL.Path == "/yt":
			w.WriteHeader(200)
			// Place region token well beyond 128 KiB to verify raised body limit.
			_, _ = w.Write([]byte(strings.Repeat("a", 200<<10) + `{"INNERTUBE_CONTEXT_GL":"US"}`))
		case r.URL.Path == "/tiktok":
			w.WriteHeader(200)
			_, _ = w.Write([]byte(`{"region":"US"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	ep := unlockProbeEndpoints{
		TraceV4:           srv.URL + "/trace-v4",
		TraceV6:           srv.URL + "/missing",
		IPMetaURL:         srv.URL + "/meta-primary/%s",
		IPMetaFallbackURL: srv.URL + "/meta-fallback/%s",
		OpenAITrace:       srv.URL + "/openai-trace",
		OpenAIAPI:         srv.URL + "/openai-api",
		ClaudeTrace:       srv.URL + "/claude-trace",
		ClaudeHome:        srv.URL + "/claude-home",
		GeminiHome:        srv.URL + "/gemini",
		NetflixOrig:       srv.URL + "/nf-full",
		NetflixFull:       srv.URL + "/nf-full",
		DisneyHome:        srv.URL + "/disney",
		YouTubePrem:       srv.URL + "/yt",
		TikTokHome:        srv.URL + "/tiktok",
	}
	res, err := runUnlockProbe(context.Background(), p.ProbeUnlockPayload{Via: "direct", TimeoutMs: 3000}, ep)
	if err != nil {
		t.Fatalf("runUnlockProbe failed: %v", err)
	}
	if res.IPv4 == nil || res.IPv4.ASN != "AS7922" || res.IPv4.Country != "United States" || res.IPv4.IPType != "isp" {
		t.Fatalf("expected fallback metadata, got: %+v", res.IPv4)
	}
	byKey := map[string]string{}
	for _, s := range res.Services {
		byKey[s.Key] = s.Status + ":" + s.Region
	}
	if byKey["claude"] != "blocked:US" || byKey["gemini"] != "blocked:" || byKey["disney"] != "blocked:" {
		t.Fatalf("expected redirect-followed services to be blocked, got: %+v", byKey)
	}
	if byKey["youtube"] != "unlocked:US" {
		t.Fatalf("expected YouTube >128KiB body region US, got: %q", byKey["youtube"])
	}
}

func TestHandleUnlockProbeDoesNotDoubleAcquireSlots(t *testing.T) {
	// Fill both outer slots as agent.go does for 2 concurrent probes;
	// handleUnlockProbe must not try to acquire unlockProbeSlots a second time.
	unlockProbeSlots <- struct{}{}
	unlockProbeSlots <- struct{}{}
	defer func() {
		<-unlockProbeSlots
		<-unlockProbeSlots
	}()

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancelled immediately so runUnlockProbe exits fast without hitting external network.
	ack := handleUnlockProbe(ctx, json.RawMessage(`{"via":"direct"}`))
	if strings.Contains(ack.Error, "concurrency limit reached") {
		t.Fatalf("handleUnlockProbe deadlocked on double semaphore acquisition: %+v", ack)
	}
}
