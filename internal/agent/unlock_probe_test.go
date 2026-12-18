package agent

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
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
	if byKey["gemini"] != "unlocked:JP" || byKey["openai"] != "unlocked:JP" || byKey["claude"] != "unlocked:JP" ||
		byKey["netflix"] != "originals:JP" || byKey["youtube"] != "unlocked:JP" || byKey["tiktok"] != "unlocked:JP" {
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
	// ipapi.co has no non-hosting/type signal, even for a known cable brand.
	if res.IPv4 == nil || res.IPv4.ASN != "AS7922" || res.IPv4.Country != "United States" ||
		res.IPv4.Org != "Comcast Cable Communications, LLC" || res.IPv4.IPType != "unknown" {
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

func TestUnlockIPTypeSignals(t *testing.T) {
	for _, name := range []string{
		"NetLab Global", "DMIT", "RackNerd", "Contabo", "M247", "Leaseweb", "xTom", "Misaka", "Choopa", "Akamai",
		"Vultr", "Equinix", "Zenlayer", "GCore", "Stark", "DataPacket", "HostHatch", "GreenCloud", "Claw", "Bandwagon",
		"IT7", "Sharktech", "Psychz", "Cogent", "Hurricane Electric", "PacketHub", "Server", "VPS", "Network", "Global",
		"Labs", "IDC", "Data Centre", "Cloud", "Hosting", "Hetzner", "Microsoft", "DigitalOcean",
	} {
		if got := classifyIPType(false, "", name, "isp"); got != "hosting" {
			t.Errorf("hosting keyword %q lost to ISP signal: %q", name, got)
		}
	}
	if got := classifyIPType(false, "KDDI", "KDDI Corporation"); got != "unknown" {
		t.Errorf("bare name isn't evidence of ISP access: %q", got)
	}
}

func TestUnlockIPAPIEnrichment(t *testing.T) {
	const ip = "2001:db8::123"
	if got := defaultUnlockEndpoints().IPMetaPrimaryURL; got != "https://api.ipapi.is/?q=%s" {
		t.Fatalf("unexpected primary endpoint: %q", got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/trace":
			_, _ = w.Write([]byte("ip=" + ip + "\nloc=JP\n"))
		case "/primary":
			if got := r.URL.Query().Get("q"); got != ip {
				t.Errorf("queried IP = %q, want %q", got, ip)
			}
			_, _ = w.Write([]byte(`{"ip":"2001:db8::123","is_datacenter":true,"is_mobile":true,
				"asn":{"asn":64512,"org":"Example AS","type":"isp"},
				"company":{"name":"Example Inc.","type":"business"},
				"location":{"country":"Germany","country_code":"de","state":"Hesse","city":"Frankfurt"}}`))
		default:
			t.Errorf("unexpected metadata fallback: %s", r.URL)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()
	ep := unlockProbeEndpoints{
		IPMetaPrimaryURL:  srv.URL + "/primary?q=%s",
		IPMetaURL:         srv.URL + "/who/%s",
		IPMetaFallbackURL: srv.URL + "/co/%s",
	}
	got := fetchEgressIP(t.Context(), srv.Client(), srv.URL+"/trace", ep)
	if got == nil || got.IP != ip || got.IPType != "hosting" || got.ASN != "AS64512" || got.Org != "Example AS" || got.ISP != "Example Inc." ||
		got.Country != "Germany" || got.CountryCode != "DE" || got.Region != "Hesse" || got.City != "Frankfurt" {
		t.Fatalf("wrong ipapi.is enrichment: %+v", got)
	}
}

func TestUnlockIPMetadataFallbacks(t *testing.T) {
	const limited = `{"error":"quota exceeded"}`
	const failed = `{"success":false}`
	for _, tc := range []struct {
		name, primary, who, co, want string
	}{
		{"ASN hosting", `{"asn":{"type":"Hosting"},"company":{"type":"isp"}}`, "", "", "hosting"},
		{"company hosting", `{"asn":{"type":"isp"},"company":{"type":"hosting"}}`, "", "", "hosting"},
		{"company ISP", `{"company":{"type":"isp"}}`, "", "", "isp"},
		{"ASN ISP", `{"is_datacenter":false,"asn":{"org":"Example Fiber","type":"ISP"}}`, "", "", "isp"},
		{"mobile", `{"is_mobile":true}`, "", "", "isp"},
		{"mobile hosting", `{"is_mobile":true,"company":{"name":"NetLab Global"}}`, "", "", "hosting"},
		{"business", `{"is_datacenter":false,"asn":{"org":"Example","type":"business"}}`, "", "", "unknown"},
		{"education", `{"asn":{"org":"Example College","type":"education"}}`, "", "", "unknown"},
		{"known provider", `{"is_datacenter":false,"company":{"name":"Comcast"}}`, "", "", "isp"},
		{"VPN not residential evidence", `{"is_vpn":true,"is_datacenter":false,"company":{"name":"Comcast"}}`, "", "", "unknown"},
		{"proxy not residential evidence", `{"is_proxy":true,"is_datacenter":false,"company":{"name":"Comcast"}}`, "", "", "unknown"},
		{"mismatched primary IP", `{"ip":"192.0.2.2","is_mobile":true}`, `{"success":true,"connection":{"org":"DMIT"}}`, "", "hosting"},
		{"ipwho free", limited, `{"success":true,"connection":{"isp":"KDDI"}}`, "", "unknown"},
		{"ipwho flag only", limited, `{"success":true,"security":{"hosting":true}}`, "", "hosting"},
		{"ipwho NetLab", "{", `{"success":true,"connection":{"org":"NetLab Global"},"security":{"hosting":false}}`, "", "hosting"},
		{"ipwho unrecognized", `{}`, `{"success":true,"connection":{"org":"Example"},"security":{"hosting":false}}`, "", "unknown"},
		{"ipwho known non-hosting", limited, `{"success":true,"connection":{"isp":"KDDI"},"security":{"hosting":false}}`, "", "isp"},
		{"ipapi.co hosting", limited, failed, `{"org":"NetLab Global"}`, "hosting"},
		{"ipapi.co no signal", limited, failed, `{"org":"Example Inc."}`, "unknown"},
		{"trace only", limited, failed, `{"error":true}`, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body string
				switch r.URL.Path {
				case "/trace":
					body = "ip=192.0.2.1\nloc=ca\n"
				case "/primary":
					body = tc.primary
				case "/who/192.0.2.1":
					body = tc.who
				case "/co/192.0.2.1":
					body = tc.co
				}
				if body == "" {
					t.Errorf("unexpected metadata request: %s", r.URL)
				}
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			ep := unlockProbeEndpoints{
				IPMetaPrimaryURL:  srv.URL + "/primary?q=%s",
				IPMetaURL:         srv.URL + "/who/%s",
				IPMetaFallbackURL: srv.URL + "/co/%s",
			}
			got := fetchEgressIP(t.Context(), srv.Client(), srv.URL+"/trace", ep)
			if got == nil || got.IPType != tc.want || got.CountryCode != "CA" || got.IP != "192.0.2.1" {
				t.Fatalf("got %+v, want type %q and preserved trace", got, tc.want)
			}
		})
	}
}

func TestUnlockOpenAIAppAndWeb(t *testing.T) {
	for _, tc := range []struct {
		name       string
		trace, api int
		app        int
		body, want string
	}{
		{"API and app reachable", 200, 401, 200, `{"status":"ok"}`, "unlocked"},
		{"unsupported", 200, 401, 403, `{"error":"unsupported_country"}`, "blocked"},
		{"VPN", 200, 200, 403, "VPN", "blocked"},
		{"Cloudflare", 200, 401, 403, "cf_chl", "blocked"},
		{"denied", 200, 200, 403, "access denied", "blocked"},
		{"soft block", 200, 401, 200, `{"error":"unsupported_country"}`, "blocked"},
		{"app outage", 200, 401, 503, "", "error"},
		{"web denied", 403, 401, 200, "", "blocked"},
		{"API denied", 200, 403, 200, "", "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/trace":
					w.WriteHeader(tc.trace)
					_, _ = w.Write([]byte("loc=us\n"))
				case "/api":
					w.WriteHeader(tc.api)
				case "/app":
					w.WriteHeader(tc.app)
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			defer srv.Close()
			got := probeOpenAI(t.Context(), srv.Client(), unlockProbeEndpoints{
				OpenAITrace: srv.URL + "/trace", OpenAIAPI: srv.URL + "/api", OpenAIApp: srv.URL + "/app",
			})
			if got.Status != tc.want || (tc.trace == 200 && got.Region != "US") || (tc.want == "blocked" && tc.api != 403 && !strings.Contains(got.Detail, "Web/App blocked")) {
				t.Fatalf("got %+v, want %q", got, tc.want)
			}
		})
	}
}

func TestUnlockClaudeChallenge(t *testing.T) {
	for _, tc := range []struct {
		name, cc, login string
		api             int
		body, want      string
	}{
		{"plain 403", "JP", "Forbidden", 0, "", "blocked"},
		{"denied beats challenge", "JP", "Just a moment; Access denied", 0, "", "blocked"},
		{"unsupported country", "CN", "challenge-platform", 0, "", "blocked"},
		{"no trace country", "", "challenge-platform", 0, "", "error"},
		{"challenge header", "DE", "", 401, `{"error":{"type":"authentication_error"}}`, "unlocked"},
		{"challenge HTML", "DE", "Just a moment...", 400, `{"message":"missing api key"}`, "unlocked"},
		{"API denied", "US", "challenge-platform", 403, "", "blocked"},
		{"API region block", "US", "challenge-platform", 400, `{"error":"unsupported_country"}`, "blocked"},
		{"HTML auth page", "US", "challenge-platform", 401, "<html>Unauthorized</html>", "error"},
		{"unexpected JSON", "US", "challenge-platform", 401, `{}`, "error"},
		{"outage", "US", "challenge-platform", 503, "", "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/trace":
					_, _ = w.Write([]byte("loc=" + tc.cc + "\n"))
				case "/login":
					if tc.login == "" {
						w.Header().Set("cf-mitigated", "challenge")
					}
					w.WriteHeader(403)
					_, _ = w.Write([]byte(tc.login))
				case "/api":
					if tc.api == 0 {
						t.Error("unexpected verification request")
						return
					}
					w.WriteHeader(tc.api)
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			defer srv.Close()
			got := probeClaude(t.Context(), srv.Client(), unlockProbeEndpoints{
				ClaudeTrace: srv.URL + "/trace", ClaudeHome: srv.URL + "/login", ClaudeAPI: srv.URL + "/api",
			})
			if got.Status != tc.want || got.Region != tc.cc || (tc.want == "unlocked" && !strings.Contains(got.Detail, "API verified")) {
				t.Fatalf("got %+v, want %q in %q", got, tc.want, tc.cc)
			}
		})
	}
}

func TestUnlockGeminiRegion(t *testing.T) {
	for _, tc := range []struct {
		name               string
		code               int
		body, cookie, path string
		want, cc           string
	}{
		{"HTML", 200, `{"countryCode": "de"}`, "", "", "unlocked", "DE"},
		{"escaped HTML", 200, `\"countryCode\":\"jp\"`, "", "", "unlocked", "JP"},
		{"marker before", 200, `["FR",2,1,200,0]`, "", "", "unlocked", "FR"},
		{"marker after", 200, `[0,2,1,200,"AU"]`, "", "", "unlocked", "AU"},
		{"cookie", 200, "Gemini", "gl=ca; Path=/", "", "unlocked", "CA"},
		{"redirect", 200, "Gemini", "", "/app?gl=gb", "unlocked", "GB"},
		{"restricted", 200, "Gemini", "", "/app?gl=HK", "blocked", "HK"},
		{"unsupported", 200, "Gemini isn't currently supported", "", "", "blocked", ""},
		{"forbidden", 403, "", "", "", "blocked", ""},
		{"legal block", 451, "", "", "", "blocked", ""},
		{"bad marker", 200, `{"countryCode":"USA"}`, "", "", "error", ""},
		{"unconfirmed", 200, "<html>landing</html>", "", "", "error", ""},
		{"outage", 503, "", "", "", "error", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/" && tc.path != "" {
					http.Redirect(w, r, tc.path, 302)
					return
				}
				if tc.cookie != "" {
					w.Header().Set("Set-Cookie", tc.cookie)
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			got := probeGemini(t.Context(), srv.Client(), unlockProbeEndpoints{GeminiHome: srv.URL})
			if got.Status != tc.want || got.Region != tc.cc {
				t.Fatalf("got %+v, want %q in %q", got, tc.want, tc.cc)
			}
		})
	}
}

func TestUnlockDisneyLocation(t *testing.T) {
	for _, tc := range []struct {
		path, page     string
		code           int
		body, want, cc string
	}{
		{"/en-de", "Marketing", 403, "", "blocked", "DE"},
		{"/en-us/", "Marketing", 200, `{"inSupportedLocation":false}`, "blocked", "US"},
		{"/ja-jp", "Marketing", 200, `{"inSupportedLocation":true}`, "unlocked", "JP"},
		{"/zh-hk", `{"inSupportedLocation": false}`, 0, "", "blocked", "HK"},
		{"/en-de/home", `{"inSupportedLocation":true}`, 0, "", "unlocked", "DE"},
		{"/en-us", "Marketing", 400, `{"error":"location_not_supported"}`, "blocked", "US"},
		{"/en-us", "Marketing", 401, `{"error":"invalid_client"}`, "error", "US"},
		{"/en-us", "Marketing", 200, `{}`, "error", "US"},
		{"/en-us", "Marketing", 503, "", "error", "US"},
		{"/home", "Marketing", 200, `{"location":{"countryCode":"CA","inSupportedLocation":true}}`, "unlocked", "CA"},
	} {
		t.Run(tc.path+"/"+tc.want, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/":
					http.Redirect(w, r, tc.path, 302)
				case tc.path:
					_, _ = w.Write([]byte(tc.page))
				case "/token":
					if tc.code == 0 || r.Method != http.MethodPost {
						t.Errorf("unexpected token request: %s", r.Method)
						return
					}
					w.WriteHeader(tc.code)
					_, _ = w.Write([]byte(tc.body))
				}
			}))
			defer srv.Close()
			got := probeDisney(t.Context(), srv.Client(), unlockProbeEndpoints{DisneyHome: srv.URL, DisneyToken: srv.URL + "/token"})
			if got.Status != tc.want || got.Region != tc.cc {
				t.Fatalf("got %+v, want %q in %q", got, tc.want, tc.cc)
			}
		})
	}
}

func TestUnlockTikTok(t *testing.T) {
	for _, tc := range []struct {
		name           string
		code           int
		page           string
		api            int
		body, want, cc string
	}{
		{"region", 200, `{"region": "us"}`, 0, "", "unlocked", "US"},
		{"CN", 200, `{"region":"CN"}`, 0, "", "blocked", "CN"},
		{"HK", 200, "TikTok", 200, `{"region":"HK"}`, "blocked", "HK"},
		{"captcha", 200, `{"region":"DE"} CAPTCHA`, 0, "", "blocked", "DE"},
		{"verify", 200, "Please verify you are human", 0, "", "blocked", ""},
		{"denied", 200, "Access Denied", 0, "", "blocked", ""},
		{"forbidden", 403, "", 0, "", "blocked", ""},
		{"legal", 451, "", 0, "", "blocked", ""},
		{"API region", 200, "TikTok", 200, `{"region":"CA"}`, "unlocked", "CA"},
		{"API blocked", 200, "TikTok", 403, "", "blocked", ""},
		{"API captcha", 200, "TikTok", 200, "captcha", "blocked", ""},
		{"no evidence", 200, "TikTok", 200, `{}`, "error", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api" {
					if tc.api == 0 {
						t.Error("unexpected API fallback")
						return
					}
					w.WriteHeader(tc.api)
					_, _ = w.Write([]byte(tc.body))
					return
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.page))
			}))
			defer srv.Close()
			got := probeTikTok(t.Context(), srv.Client(), unlockProbeEndpoints{TikTokHome: srv.URL, TikTokAPI: srv.URL + "/api"})
			if got.Status != tc.want || got.Region != tc.cc {
				t.Fatalf("got %+v, want %q in %q", got, tc.want, tc.cc)
			}
		})
	}
}

func TestUnlockServicesUseIPv4UnlessProxied(t *testing.T) {
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	defer listener.Close()
	base := "http://" + listener.Addr().String()
	// If any service dials IPv6 directly it will hit this listener, whereas
	// the explicit HTTP proxy should receive and answer all seven probes.
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected direct IPv6 service request: %s", r.URL)
		w.WriteHeader(403)
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/trace":
			_, _ = w.Write([]byte("ip=192.0.2.5\nloc=HK\n"))
		case "/gemini":
			_, _ = w.Write([]byte("Welcome to Gemini"))
		case "/items":
			_, _ = w.Write([]byte(`{"item_list":[]}`))
		case "/disney":
			_, _ = w.Write([]byte(`{"inSupportedLocation":true}`))
		case "/yt":
			_, _ = w.Write([]byte(`{"INNERTUBE_CONTEXT_GL": "gb"}`))
		default:
			_, _ = w.Write([]byte("ok"))
		}
	}))
	defer proxy.Close()
	ep := unlockProbeEndpoints{
		TraceV4:     base + "/trace",
		OpenAITrace: base, OpenAIAPI: base, OpenAIApp: base,
		ClaudeTrace: base, ClaudeHome: base,
		GeminiHome:  base + "/gemini",
		NetflixFull: base, NetflixOrig: base,
		DisneyHome:  base + "/disney",
		YouTubePrem: base + "/yt",
		TikTokHome:  base, TikTokAPI: base + "/items",
	}
	for _, proxyURL := range []string{"", proxy.URL} {
		res, err := runUnlockProbe(t.Context(), p.ProbeUnlockPayload{ProxyURL: proxyURL, TimeoutMs: 2000}, ep)
		if err != nil || len(res.Services) != 7 {
			t.Fatalf("unexpected result %+v: %v", res, err)
		}
		for _, svc := range res.Services {
			if proxyURL == "" {
				if svc.Status != "error" {
					t.Errorf("IPv4-only direct service used IPv6: %+v", svc)
				}
				continue
			}
			if svc.Key == "gemini" || svc.Key == "tiktok" {
				if svc.Status != "blocked" || svc.Region != "HK" {
					t.Errorf("expected restricted trace fallback, got %+v", svc)
				}
			} else if svc.Status != "unlocked" {
				t.Errorf("expected proxy path, got %+v", svc)
			}
		}
	}
}

func detectPublicIP(parent context.Context, req p.DetectPublicIPPayload, sources ipDetectSources) p.DetectPublicIPAckPayload {
	return detectPublicIPWithPolicy(parent, req, sources, true)
}

func runUnlockProbe(parent context.Context, req p.ProbeUnlockPayload, ep unlockProbeEndpoints) (model.NodeUnlockProbe, error) {
	return runUnlockProbeWithPolicy(parent, req, ep, true)
}
