package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
)

type issueFunc func(context.Context, *model.Certificate) error

func (f issueFunc) Issue(ctx context.Context, c *model.Certificate) error { return f(ctx, c) }

func certTestServer(t *testing.T) *Server {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "cert.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return NewServer(config.HubConfig{}, store, nil)
}

func certRequest(ctx context.Context, s *Server, method, path, data string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	s.certRoutes(r)
	w := httptest.NewRecorder()
	ctx = context.WithValue(ctx, restoreEpochKey{}, s.restoreEpoch.Load())
	r.ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(data)))
	return w
}

func TestCertificateDNSCredentialRotation(t *testing.T) {
	s := certTestServer(t)
	s.issuer = issueFunc(func(context.Context, *model.Certificate) error { return nil })
	request := func(method, path, data string, want int) {
		t.Helper()
		w := certRequest(t.Context(), s, method, path, data)
		if w.Code != want {
			t.Fatalf("%s: status %d: %s", method, w.Code, w.Body.String())
		}
	}
	request("POST", "/api/certificates", `{"name":"dns","domain":"a.example","provider":"acme","acme_challenge":"dns-01","dns_config":{"provider":"alidns","access_key_id":"old" ,"ALICLOUD_SECRET_KEY":"old-secret"}}`, 201)
	path := "/api/certificates/1"
	request("PUT", path, `{"dns_config":{"ALICLOUD_ACCESS_KEY":"new","access_key_secret":"  "}}`, 200)
	check := func(contains, excludes []string) {
		t.Helper()
		c, err := s.store.GetCertificate(1)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range contains {
			if !strings.Contains(c.DNSConfigJSON, v) {
				t.Fatal("missing credential", v)
			}
		}
		for _, v := range excludes {
			if strings.Contains(c.DNSConfigJSON, v) {
				t.Fatal("retained obsolete credential", v)
			}
		}
	}
	check([]string{`"access_key_id":"new"`, `"access_key_secret":"old-secret"`}, []string{"ALICLOUD_ACCESS_KEY"})
	request("PUT", path, `{"dns_provider":"cloudflare","dns_config":{"zone_token":"zone"}}`, 400)
	check([]string{"old-secret"}, []string{"zone_token"})
	request("PUT", path, `{"dns_provider":"cloudflare","dns_config":{"CF_DNS_API_TOKEN":"cf-secret","zone_token":"zone"}}`, 200)
	request("PUT", path, `{"dns_config":{"api_token":"rotated"}}`, 200)
	check([]string{"rotated", "zone"}, []string{"old-secret", "cf-secret", "access_key_id"})
	request("PUT", path, `{"acme_challenge":"alidns","dns_config":{"access_key_id":"id-only"}}`, 400)
}

func TestCertificateRenewalConcurrentRestore(t *testing.T) {
	for _, issueErr := range []error{nil, errors.New("provider failure")} {
		t.Run(fmt.Sprint(issueErr), func(t *testing.T) {
			s := certTestServer(t)
			base := model.Certificate{Provider: "self_signed", Name: "first", Domain: "first.example", CertPEM: "restored pem", LastError: "restored error"}
			first, err := s.store.CreateCertificate(base)
			if err != nil {
				t.Fatal(err)
			}
			base.Name = "other"
			other, err := s.store.CreateCertificate(base)
			if err != nil {
				t.Fatal(err)
			}
			backup, err := s.store.ExportBackup(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			started := make(chan struct{})
			release := make(chan struct{})
			s.issuer = issueFunc(func(ctx context.Context, c *model.Certificate) error {
				close(started)
				select {
				case <-release:
					c.CertPEM = "stale pem"
					return issueErr
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			path := fmt.Sprintf("/api/certificates/%d", first.ID)
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- certRequest(ctx, s, "POST", path+"/renew", "") }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("issuance never started")
			}
			wait, cancelWait := context.WithTimeout(ctx, 25*time.Millisecond)
			w := certRequest(wait, s, "PUT", path, `{"name":"same certificate"}`)
			cancelWait()
			if w.Code != 408 {
				t.Fatalf("same certificate update: %d", w.Code)
			}
			w = certRequest(ctx, s, "PUT", fmt.Sprintf("/api/certificates/%d", other.ID), `{"name":"other certificate"}`)
			if w.Code != 200 {
				t.Fatalf("concurrent update: %d", w.Code)
			}
			if err = s.installBackup(ctx, backup); err != nil {
				t.Fatal(err)
			}
			close(release)
			if w = <-done; w.Code != 409 {
				t.Fatalf("stale renewal: %d %s", w.Code, w.Body.String())
			}
			c, err := s.store.GetCertificate(first.ID)
			if err != nil || c.LastError != first.LastError || c.CertPEM != first.CertPEM {
				t.Fatal("renewal modified restored certificate", err)
			}
		})
	}
}

func TestSchedulerCancelsCertificateRenewal(t *testing.T) {
	s := certTestServer(t)
	c, err := s.store.CreateCertificate(model.Certificate{Name: "scheduled", Domain: "s.example", Provider: "acme", AutoRenew: true})
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	s.issuer = issueFunc(func(ctx context.Context, _ *model.Certificate) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	stop := s.StartScheduler(t.Context())
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		stop()
		t.Fatal("scheduler did not renew")
	}
	done := make(chan struct{})
	go func() { stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown blocked on issuance")
	}
	after, err := s.store.GetCertificate(c.ID)
	if err != nil || after.LastError != "" {
		t.Fatal("cancellation persisted as renewal failure", err)
	}
}

func TestCertificateRenewalRetryMetadataAndRedaction(t *testing.T) {
	s := certTestServer(t)
	cert, err := s.store.CreateCertificate(model.Certificate{
		Name:          "retry",
		Domain:        "retry.example",
		Provider:      "acme",
		ACMEChallenge: "dns-01",
		DNSConfigJSON: "{\"CF_DNS_API_TOKEN\":\"top-secret\"}",
		AutoRenew:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.issuer = issueFunc(func(context.Context, *model.Certificate) error {
		return errors.New("challenge failed with CF_DNS_API_TOKEN=top-secret")
	})
	for wantFailures := 1; wantFailures <= 2; wantFailures++ {
		w := certRequest(t.Context(), s, "POST", fmt.Sprintf("/api/certificates/%d/renew", cert.ID), "")
		if w.Code != 502 || strings.Contains(w.Body.String(), "top-secret") {
			t.Fatalf("renew response leaked or returned unexpected status %d: %s", w.Code, w.Body.String())
		}
		current, err := s.store.GetCertificate(cert.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.RenewalFailures != wantFailures || current.LastRenewalAttemptAt == 0 || current.NextRenewalAt <= current.LastRenewalAttemptAt || strings.Contains(current.LastError, "top-secret") {
			t.Fatalf("renewal failure metadata is incomplete or unsanitized: %+v", current)
		}
	}
}

func TestCertificateRenewalSuccessClearsRetryMetadata(t *testing.T) {
	s := certTestServer(t)
	cert, err := s.store.CreateCertificate(model.Certificate{
		Name:      "renewed",
		Domain:    "renewed.example",
		Provider:  "self_signed",
		AutoRenew: true,
		LastError: "old renewal error",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.DB.Exec("UPDATE certificates SET renewal_failures=3,next_renewal_at=?,last_renewal_attempt_at=? WHERE id=?", time.Now().Add(time.Hour).Unix(), time.Now().Add(-time.Hour).Unix(), cert.ID); err != nil {
		t.Fatal(err)
	}
	s.issuer = issueFunc(func(_ context.Context, current *model.Certificate) error {
		current.CertPEM = "renewed cert"
		current.KeyPEM = "renewed key"
		current.NotAfter = time.Now().Add(90 * 24 * time.Hour).Unix()
		return nil
	})
	response := certRequest(t.Context(), s, "POST", fmt.Sprintf("/api/certificates/%d/renew", cert.ID), "")
	if response.Code != 200 {
		t.Fatalf("renewal response %d: %s", response.Code, response.Body.String())
	}
	current, err := s.store.GetCertificate(cert.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.RenewalFailures != 0 || current.NextRenewalAt != 0 || current.LastRenewalSuccessAt == 0 || current.LastRenewalAttemptAt != current.LastRenewalSuccessAt || current.LastError != "" {
		t.Fatalf("successful renewal did not reset tracking metadata: %+v", current)
	}
}

func TestNextCertificateRetryBackoff(t *testing.T) {
	start := time.Date(2026, 5, 4, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		failures int
		want     time.Duration
	}{
		{1, 15 * time.Minute},
		{2, 30 * time.Minute},
		{4, 2 * time.Hour},
		{8, 24 * time.Hour},
		{20, 24 * time.Hour},
	} {
		if got := nextCertificateRetry(start, test.failures); !got.Equal(start.Add(test.want)) {
			t.Fatalf("failure %d retry time %s, want %s", test.failures, got, start.Add(test.want))
		}
	}
}

func TestCertificatePreflightReportsValidationAndHTTPHint(t *testing.T) {
	s := certTestServer(t)
	response := certRequest(t.Context(), s, "POST", "/api/certificates/preflight", `{"provider":"acme","domain":"bad..example","acme_challenge":"http-01"}`)
	if response.Code != 200 {
		t.Fatalf("invalid domain preflight status %d: %s", response.Code, response.Body.String())
	}
	var result certificatePreflightResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Valid {
		t.Fatalf("invalid domain preflight response %+v, err=%v", result, err)
	}
	if result.Checks[0].Status != "failed" {
		t.Fatalf("domain check did not report failure: %+v", result.Checks)
	}

	response = certRequest(t.Context(), s, "POST", "/api/certificates/preflight", `{"provider":"acme","domain":"edge.example","acme_challenge":"http-01"}`)
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || !result.Valid {
		t.Fatalf("valid HTTP-01 preflight response %s", response.Body.String())
	}
	if result.Checks[len(result.Checks)-1].Status != "warning" || result.Checks[len(result.Checks)-1].Detail != "certHttp01Hint" {
		t.Fatalf("HTTP-01 reachability hint missing: %+v", result.Checks)
	}

	response = certRequest(t.Context(), s, "POST", "/api/certificates/preflight", `{"provider":"acme","domain":"edge.example","acme_challenge":"cloudflare"}`)
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &result) != nil || result.Valid {
		t.Fatalf("incomplete DNS credentials were not rejected: %s", response.Body.String())
	}
}

func TestCertificateBackupWithoutRenewalMetadataRestoresDefaults(t *testing.T) {
	s := certTestServer(t)
	cert, err := s.store.CreateCertificate(model.Certificate{Name: "old backup", Domain: "old.example", Provider: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	backup, err := s.store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	backup.SchemaVersion = 22
	for _, field := range []string{"last_renewal_attempt_at", "last_renewal_success_at", "next_renewal_at", "renewal_failures", "last_sync_at", "sync_status", "sync_error"} {
		delete(backup.Data.Certificates[0], field)
	}
	if err := s.installBackup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	restored, err := s.store.GetCertificate(cert.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.RenewalFailures != 0 || restored.LastRenewalAttemptAt != 0 || restored.LastRenewalSuccessAt != 0 || restored.NextRenewalAt != 0 || restored.SyncStatus != "unknown" {
		t.Fatalf("old backup did not restore safe tracking defaults: %+v", restored)
	}
}
