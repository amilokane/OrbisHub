package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestDashboardStripsExtraUnlocksSecrets(t *testing.T) {
	s := certTestServer(t)
	n, err := s.store.CreateNode(model.Node{
		Name:    "hk-1",
		Host:    "hk.example.com",
		Enabled: true,
		Routing: &model.NodeRouting{
			Unlock: &model.NodeUnlockConfig{
				Enabled: true, Type: "socks5", Mode: "rules",
				Server: "127.0.0.1", Port: 1080, Username: "u1", Password: "secret-primary-password",
				CustomDomains: []string{"openai.com"},
			},
			ExtraUnlocks: []model.NodeUnlockConfig{
				{
					Name: "WARP", Enabled: true, Type: "wireguard", Mode: "rules",
					WGPrivateKey: "secret-wg-private-key", WGPeerPubKey: "pub",
					WGEndpoint: "1.1.1.1:2408", WGLocalAddrs: []string{"172.16.0.2/32"},
					CustomDomains: []string{"netflix.com"},
				},
				{
					Name: "S5", Enabled: true, Type: "socks5", Mode: "rules",
					Server: "127.0.0.1", Port: 1081, Username: "u2", Password: "secret-extra-password",
					CustomDomains: []string{"disneyplus.com"},
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.UpdateNodeWithRouting(n); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	s.dashboard(w, httptest.NewRequest(http.MethodGet, "/api/dashboard", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("dashboard status %d: %s", w.Code, w.Body.String())
	}
	bodyStr := w.Body.String()
	for _, secret := range []string{"secret-primary-password", "secret-wg-private-key", "secret-extra-password"} {
		if strings.Contains(bodyStr, secret) {
			t.Fatalf("dashboard leaked secret %q in response", secret)
		}
	}
}

func TestConsumeAdminRecoveryHashesAtomicCAS(t *testing.T) {
	s := certTestServer(t)
	a, err := s.store.CreateAdmin("root", "hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.EnableAdminTOTP(a.ID, "SECRET", []string{"h1", "h2"}, 0); err != nil {
		t.Fatal(err)
	}
	a, err = s.store.AdminByUsername("root")
	if err != nil {
		t.Fatal(err)
	}
	ok1, err := s.store.ConsumeAdminRecoveryHashes(a.ID, a.TOTPRecoveryHashesRaw, []string{"h2"})
	if err != nil || !ok1 {
		t.Fatalf("first CAS consume should succeed: ok=%v err=%v", ok1, err)
	}
	// Second consume with stale expectedRaw must fail (prevents TOCTOU replay).
	ok2, err := s.store.ConsumeAdminRecoveryHashes(a.ID, a.TOTPRecoveryHashesRaw, []string{"h2"})
	if err != nil || ok2 {
		t.Fatalf("stale CAS consume must fail: ok=%v err=%v", ok2, err)
	}
}

func TestBackupValidationRejectsSSRFAndUnknownSettings(t *testing.T) {
	s := certTestServer(t)

	// Private telegram api_base rejected when notificationClient is nil.
	tgRaw, _ := json.Marshal(model.TelegramConfig{
		Enabled: true,
		APIBase: "http://127.0.0.1:8080",
	})
	if err := s.validateBackupSettings(map[string]string{"telegram_config": string(tgRaw)}); err == nil {
		t.Fatal("expected private telegram api_base in backup to be rejected")
	}

	// Unknown setting key rejected.
	if err := s.validateBackupSettings(map[string]string{"unknown_key": "value"}); err == nil {
		t.Fatal("expected unknown backup setting key to be rejected")
	}

	// Dangerous github_proxy rejected.
	if err := s.validateBackupSettings(map[string]string{"github_proxy": "https://proxy.example/$(id)"}); err == nil {
		t.Fatal("expected dangerous github_proxy in backup to be rejected")
	}

	// Private external subscription URL rejected when externalSubClient is nil.
	if err := s.validateBackupExternalSubscriptions([]model.ExternalSubscription{
		{ID: 1, Name: "local", URL: "http://127.0.0.1:9000/sub"},
	}); err == nil {
		t.Fatal("expected loopback external subscription URL in backup to be rejected")
	}
	if err := s.validateBackupExternalSubscriptions([]model.ExternalSubscription{
		{ID: 2, Name: "public", URL: "https://example.com/sub"},
	}); err != nil {
		t.Fatalf("valid public external subscription URL rejected: %v", err)
	}
}

func TestMatchCertHostAndAutoMatchWildcard(t *testing.T) {
	s := certTestServer(t)
	certPEM, keyPEM, notAfter := generateTestCertWithSANs(t, "*.example.com", []string{"*.example.com", "*.alt.example.net"}, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
	if _, err := s.store.CreateCertificate(model.Certificate{
		Name:       "wildcard",
		Domain:     "*.example.com",
		SANDomains: []string{"*.alt.example.net"},
		Provider:   "manual",
		CertPEM:    certPEM,
		KeyPEM:     keyPEM,
		NotAfter:   notAfter.Unix(),
	}); err != nil {
		t.Fatal(err)
	}
	c, err := s.autoMatchCert(model.Node{Host: "hk.example.com"}, nil)
	if err != nil || c == nil || c.Name != "wildcard" {
		t.Fatalf("expected wildcard Domain to match single-label host, got %+v (%v)", c, err)
	}
	c2, err := s.autoMatchCert(model.Node{Host: "a.b.example.com"}, nil)
	if err != nil || c2 != nil {
		t.Fatalf("wildcard must not match multi-label subdomain, got %+v (%v)", c2, err)
	}
	c3, err := s.autoMatchCert(model.Node{Host: "example.com"}, nil)
	if err != nil || c3 != nil {
		t.Fatalf("wildcard must not match apex domain, got %+v (%v)", c3, err)
	}
	c4, err := s.autoMatchCert(model.Node{Host: "edge.alt.example.net"}, nil)
	if err != nil || c4 == nil || c4.Name != "wildcard" {
		t.Fatalf("expected wildcard SAN to match single-label host, got %+v (%v)", c4, err)
	}
}

func TestDeleteCertificateClearsNodeDDNSAndCountsInUse(t *testing.T) {
	s := certTestServer(t)
	cert, err := s.store.CreateCertificate(model.Certificate{
		Name:          "cf-cert",
		Domain:        "*.example.com",
		Provider:      "acme",
		ACMEChallenge: "cloudflare",
		DNSConfigJSON: `{"provider":"cloudflare","api_token":"tok"}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.store.CreateNode(model.Node{Name: "home", Host: "home.example.com", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	certID := cert.ID
	if err := s.store.SetNodeDDNS(n.ID, &model.NodeDDNSConfig{
		Enabled:       true,
		Mode:          "dns_record",
		IPFamily:      "ipv4",
		DNSProvider:   "cloudflare",
		RecordDomain:  "home.example.com",
		CertID:        &certID,
		DNSConfigured: true,
	}, nil); err != nil {
		t.Fatal(err)
	}

	gotCert, err := s.store.GetCertificate(cert.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotCert.InUseCount != 1 {
		t.Fatalf("expected cert.InUseCount == 1 from DDNS-bound node, got %d", gotCert.InUseCount)
	}

	if err := s.store.DeleteCertificate(cert.ID); err != nil {
		t.Fatal(err)
	}
	after, err := s.store.GetNode(n.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.DDNS == nil || after.DDNS.CertID != nil || after.DDNS.DNSConfigured || after.DDNS.Enabled {
		t.Fatalf("expected DeleteCertificate to detach cert_id and disable dns_record DDNS, got %+v", after.DDNS)
	}
}

func TestDDNSBothModeKeepsHostOnDNSFailure(t *testing.T) {
	s := certTestServer(t)
	dnsFail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer dnsFail.Close()
	s.SetDDNSClient(dnsFail.Client())
	s.ddnsEndpointOverride = &ddnsEndpoints{Cloudflare: dnsFail.URL}

	n, err := s.store.CreateNode(model.Node{Name: "home", Host: "198.51.100.1", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	secret := `{"api_token":"tok"}`
	if err := s.store.SetNodeDDNS(n.ID, &model.NodeDDNSConfig{
		Enabled:         true,
		Mode:            "both",
		IPFamily:        "ipv4",
		IntervalMinutes: 5,
		DNSProvider:     "cloudflare",
		RecordDomain:    "home.example.com",
		LastIPv4:        "203.0.113.55", // Older releases could cache this without updating the record.
		DNSConfigured:   true,
	}, &secret); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(s)
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/agent"
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": []string{"Bearer " + n.Token}})
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer ws.Close()

	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{AgentVersion: "1.3.5", SupportsIPDetect: true})
	if err := ws.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	// Respond to DetectPublicIP command from Hub.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			var env p.Envelope
			if err := ws.ReadJSON(&env); err != nil {
				return
			}
			if env.Type == p.DetectPublicIP {
				ack, _ := p.NewEnvelope(p.DetectPublicIPAck, env.RequestID, p.DetectPublicIPAckPayload{
					CommandAckPayload: p.CommandAckPayload{OK: true},
					IPv4:              "203.0.113.55",
				})
				_ = ws.WriteJSON(ack)
				return
			}
		}
	}()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if online, sup := s.WS.ipDetectSupport(n.ID); online && sup {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	updated, _, syncErr := s.syncNodeDDNS(context.Background(), n.ID, false)
	<-done
	if syncErr == nil {
		t.Fatal("expected DNS failure error")
	}
	if updated.Host != "198.51.100.1" {
		t.Fatalf("both mode must not overwrite node.Host on total DNS failure, got %q", updated.Host)
	}
	if updated.DDNS == nil || updated.DDNS.LastError == "" {
		t.Fatalf("expected DDNS LastError to be recorded, got %+v", updated.DDNS)
	}
}

func TestDDNSTargetEditResetsCachedAddress(t *testing.T) {
	f := setupWhitebox(t)
	n, err := f.store.CreateNode(model.Node{Name: "edge", Host: "old.example.com", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	orig := model.NodeDDNSConfig{Enabled: true, Mode: "both", IPFamily: "ipv4", DNSProvider: "cloudflare", RecordDomain: n.Host, LastIPv4: "203.0.113.15", VerifiedIPv4: true, LastCheckedAt: 42}
	secret := `{"api_token":"token"}`
	if err := f.store.SetNodeDDNS(n.ID, &orig, &secret); err != nil {
		t.Fatal(err)
	}
	var updated model.Node
	f.do("PUT", fmt.Sprintf("/api/nodes/%d/ddns", n.ID), `{"enabled":true,"mode":"both","ip_family":"ipv4","dns_provider":"cloudflare","record_domain":"new.example.com"}`, nil, 200, &updated)
	if updated.Host != n.Host || updated.DDNS == nil || updated.DDNS.VerifiedIPv4 || updated.DDNS.LastIPv4 != "" || updated.DDNS.LastCheckedAt != 0 {
		t.Fatalf("old DNS state leaked into new target: %+v", updated.DDNS)
	}
	if _, _, _, applied, err := f.srv.persistDDNSOutcome(n.ID, f.srv.restoreEpoch.Load(), orig, n.Host, orig); err != nil || applied {
		t.Fatalf("stale result accepted: %v, %v", applied, err)
	}
}

func TestPortHoppingValidatesWholeNode(t *testing.T) {
	hop := model.Inbound{Enabled: true, KernelType: "singbox", Name: "hy2", Protocol: "hysteria2", Port: 443, ConfigJSON: `{"hy2_hop_ports":"23000-23100"}`}
	for network, want := range map[string]int{"udp": 8443, "tcp": 23001} {
		port, err := allocateFreePort([]model.Inbound{hop}, nil, 23001, []string{network})
		if err != nil || port != want {
			t.Fatalf("%s: allocated %d, want %d: %v", network, port, want, err)
		}
	}
	overlap := hop
	overlap.Port = 8443
	overlap.ConfigJSON = `{"hy2_hop_ports":"23100-23200"}`
	udp := model.Inbound{Enabled: true, KernelType: "singbox", Name: "tuic", Protocol: "tuic", Port: 23001, ConfigJSON: "{}"}
	for _, other := range []model.Inbound{overlap, udp} {
		if _, err := checkedPortHops([]model.Inbound{other, hop}, nil); err == nil {
			t.Fatalf("accepted conflict with %s", other.Protocol)
		}
	}
	udp.Enabled = false
	if _, err := checkedPortHops([]model.Inbound{udp, hop}, map[int]bool{23055: true}); err == nil {
		t.Fatal("accepted forward in hop range")
	}
	if rules, err := checkedPortHops([]model.Inbound{udp, hop}, nil); err != nil || len(rules) != 1 {
		t.Fatalf("valid rule rejected: %+v %v", rules, err)
	}
}

func TestBlueprintCertificateNames(t *testing.T) {
	cert := &model.Certificate{Domain: "*.example.com", SANDomains: []string{"edge.example.org"}}
	for host, want := range map[string]string{"a.example.com": "a.example.com", "edge.example.org": "edge.example.org", "a.b.example.com": "", "example.com": "", "203.0.113.1": ""} {
		if got := certSNIForNode(cert, host); got != want {
			t.Errorf("host %q got SNI %q, want %q", host, got, want)
		}
	}
}

func TestIPv6OnlyRoute(t *testing.T) {
	points := []model.LatencyPointResult{{Name: "v6", Route: "old"}}
	mergeRouteLabels(points, model.NodeRoute{Points: []model.RoutePoint{{Name: "v6", Family: "IPv6", Route: "test6"}}})
	if points[0].Route != "" || points[0].RouteV6 != "test6" {
		t.Fatalf("wrong route family: %+v", points)
	}
}

func TestStaleCommandRejectedBeforeWrite(t *testing.T) {
	ctx := context.WithValue(t.Context(), restoreEpochKey{}, uint64(1))
	var m WSManager
	if _, err := m.sendToPeer(ctx, &peer{epoch: 2}, p.RestartKernel, p.RestartKernelPayload{KernelType: "xray"}); err == nil || !strings.Contains(err.Error(), "restored") {
		t.Fatalf("stale command: %v", err)
	}
}
