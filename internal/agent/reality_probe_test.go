package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestRealitySNIHelpers(t *testing.T) {
	if got := sanitizeCountryCode("  jp\n"); got != "JP" {
		t.Fatalf("sanitizeCountryCode = %q, want JP", got)
	}
	if got := sanitizeCountryCode("1"); got != "" {
		t.Fatalf("sanitizeCountryCode invalid = %q, want empty", got)
	}
	if got := mapCountryToRegion("DE"); got != "EU" {
		t.Fatalf("mapCountryToRegion(DE) = %q, want EU", got)
	}
	if got := mapCountryToRegion("JP"); got != "JP" {
		t.Fatalf("mapCountryToRegion(JP) = %q, want JP", got)
	}
	if got := mapCountryToRegion("AU"); got != "" {
		t.Fatalf("mapCountryToRegion(AU) = %q, want empty", got)
	}
	if !validSNIDomain("www.sony.jp") || !validSNIDomain("addons.mozilla.org") {
		t.Fatal("valid domains rejected")
	}
	for _, bad := range []string{"", "127.0.0.1", "localhost", "-a.com", "a..b.com", "https://a.com"} {
		if validSNIDomain(bad) {
			t.Fatalf("invalid domain %q accepted", bad)
		}
	}
}

func startLocalH2Server(t *testing.T, maxTLS uint16, handler http.HandlerFunc) (port string, roots *x509.CertPool) {
	t.Helper()
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{
		MinVersion: tls.VersionTLS12,
		MaxVersion: maxTLS,
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return port, pool
}

func TestProbeRealitySNIs(t *testing.T) {
	origPort := realityProbeDialPort
	origRoots := realityProbeRootCAs
	origURLs := countryLookupURLs
	t.Cleanup(func() {
		realityProbeDialPort = origPort
		realityProbeRootCAs = origRoots
		countryLookupURLs = origURLs
		egressCountryMu.Lock()
		egressCountryVal = ""
		egressCountryAt = time.Time{}
		egressCountryMu.Unlock()
	})

	// 1. Clean TLS 1.3 + H2 + Non-CF HTTP 200
	port, roots := startLocalH2Server(t, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1" {
			t.Errorf("HEAD request host = %q, want 127.0.0.1", r.Host)
		}
		w.Header().Set("Server", "nginx")
		w.WriteHeader(http.StatusOK)
	})
	realityProbeDialPort = port
	realityProbeRootCAs = roots

	ack := probeRealitySNIs(t.Context(), p.ProbeRealitySNIPayload{
		Domains:   []string{"127.0.0.1"},
		CheckHTTP: true,
		TimeoutMs: 2000,
	}, true)
	if !ack.OK || len(ack.Results) != 1 {
		t.Fatalf("unexpected ack: %+v", ack)
	}
	r := ack.Results[0]
	if !r.OK || r.TLSVersion != "TLSv1.3" || r.ALPN != "h2" || r.HTTPStatus != 200 || r.IsCloudflare || r.IsRedirect || r.RTTMs < 1 {
		t.Fatalf("expected clean TLS1.3+h2 result, got %+v", r)
	}

	// 2. Cloudflare + 301 redirect detection
	cfPort, cfRoots := startLocalH2Server(t, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "cloudflare")
		w.Header().Set("Cf-Ray", "12345-NRT")
		w.Header().Set("Location", "https://other.example/")
		w.WriteHeader(http.StatusMovedPermanently)
	})
	realityProbeDialPort = cfPort
	realityProbeRootCAs = cfRoots

	cfAck := probeRealitySNIs(t.Context(), p.ProbeRealitySNIPayload{
		Domains:   []string{"127.0.0.1"},
		CheckHTTP: true,
		TimeoutMs: 2000,
	}, true)
	if !cfAck.OK || len(cfAck.Results) != 1 {
		t.Fatalf("unexpected cfAck: %+v", cfAck)
	}
	if got := cfAck.Results[0]; !got.IsCloudflare || !got.IsRedirect || got.HTTPStatus != 301 {
		t.Fatalf("expected CF+redirect flags, got %+v", got)
	}

	// 3. TLS 1.2 server must fail TLS 1.3 requirement
	tls12Port, tls12Roots := startLocalH2Server(t, tls.VersionTLS12, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	realityProbeDialPort = tls12Port
	realityProbeRootCAs = tls12Roots

	tls12Ack := probeRealitySNIs(t.Context(), p.ProbeRealitySNIPayload{
		Domains:   []string{"127.0.0.1"},
		CheckHTTP: false,
		TimeoutMs: 2000,
	}, true)
	if !tls12Ack.OK || len(tls12Ack.Results) != 1 {
		t.Fatalf("unexpected tls12Ack: %+v", tls12Ack)
	}
	if got := tls12Ack.Results[0]; got.OK || got.TLSVersion != "TLSv1.2" {
		t.Fatalf("expected TLSv1.2 failure, got %+v", got)
	}

	// 4. Country auto-detection + regional pool selection
	geoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("DE\n"))
	}))
	defer geoSrv.Close()
	countryLookupURLs = []string{geoSrv.URL}
	realityProbeDialPort = port
	realityProbeRootCAs = roots

	geoAck := probeRealitySNIs(t.Context(), p.ProbeRealitySNIPayload{
		DetectCountry: true,
		RegionalPools: map[string][]string{"EU": {"127.0.0.1"}},
		GlobalPool:    []string{"127.0.0.1"},
		CheckHTTP:     false,
		TimeoutMs:     2000,
	}, true)
	if !geoAck.OK || geoAck.Country != "DE" || geoAck.Region != "EU" || len(geoAck.Results) != 1 || geoAck.Results[0].Group != "regional" {
		t.Fatalf("unexpected geoAck: %+v", geoAck)
	}

	// 5. Validation guards
	tooMany := make([]string, 31)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("d%d.example", i)
	}
	if bad := probeRealitySNIs(t.Context(), p.ProbeRealitySNIPayload{Domains: tooMany}, false); bad.OK || bad.Error == "" {
		t.Fatalf("expected too-many-domains error, got %+v", bad)
	}
}

func TestRealityPartialTimeout(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	oldPort := realityProbeDialPort
	_, realityProbeDialPort, err = net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { realityProbeDialPort = oldPort }()
	// One invalid address fails immediately while the listener stalls the TLS handshake.
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	ack := probeRealitySNIs(ctx, p.ProbeRealitySNIPayload{Domains: []string{"fe80::zz%", "127.0.0.1"}}, true)
	if !ack.OK || len(ack.Results) != 2 || ack.Results[0].Error == "" || ack.Results[0].Error == "timeout" || ack.Results[1].Error != "timeout" || ack.Results[1].Domain != "127.0.0.1" || ack.Results[1].Group != "custom" {
		t.Fatalf("partial ack: %+v", ack)
	}
}

func TestRealityHTTPUsesEntireTargetDeadline(t *testing.T) {
	oldPort, oldRoots := realityProbeDialPort, realityProbeRootCAs
	defer func() { realityProbeDialPort, realityProbeRootCAs = oldPort, oldRoots }()
	realityProbeDialPort, realityProbeRootCAs = startLocalH2Server(t, tls.VersionTLS13, func(writer http.ResponseWriter, request *http.Request) {
		select {
		case <-time.After(2700 * time.Millisecond):
			writer.WriteHeader(http.StatusNoContent)
		case <-request.Context().Done():
		}
	})
	result := probeSingleRealitySNI(t.Context(), sniProbeJob{domain: "127.0.0.1"}, 4*time.Second, true, true)
	if !result.OK || result.HTTPStatus != http.StatusNoContent {
		t.Fatal("HEAD was capped prematurely", result)
	}
}

func TestRealityTLSFallbackSharesDeadline(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	oldPort := realityProbeDialPort
	_, realityProbeDialPort, _ = net.SplitHostPort(listener.Addr().String())
	defer func() { realityProbeDialPort = oldPort }()
	fallback := make(chan struct{})
	go func() {
		first, err := listener.Accept()
		if err != nil {
			return
		}
		time.Sleep(500 * time.Millisecond)
		first.Close()
		second, err := listener.Accept()
		if err != nil {
			return
		}
		close(fallback)
		defer second.Close()
		<-t.Context().Done()
	}()
	start := time.Now()
	result := probeSingleRealitySNI(t.Context(), sniProbeJob{domain: "127.0.0.1"}, time.Second, true, true)
	select {
	case <-fallback:
	default:
		t.Fatal("did not use remaining TLS budget")
	}
	if !strings.Contains(result.Error, "timeout") || time.Since(start) > 1350*time.Millisecond {
		t.Fatal(result, time.Since(start))
	}
}
