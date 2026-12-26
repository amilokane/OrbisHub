package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/acme"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
)

func (s *Server) certRoutes(a chi.Router) {
	a.Get("/api/certificates", func(w http.ResponseWriter, r *http.Request) {
		v, e := s.store.ListCertificates()
		if e == nil {
			now := time.Now()
			for i := range v {
				EnrichCertificateStatus(&v[i], now)
			}
		}
		result(w, v, e)
	})
	a.Post("/api/certificates/preflight", s.certificatePreflight)
	a.Post("/api/certificates", s.certificate)
	a.Put("/api/certificates/{id}", s.certificate)
	a.Delete("/api/certificates/{id}", s.certificate)
	a.Post("/api/certificates/{id}/renew", s.certificate)
}

type certificatePreflightCheck struct {
	Key    string `json:"key"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type certificatePreflightResponse struct {
	Valid  bool                        `json:"valid"`
	Checks []certificatePreflightCheck `json:"checks"`
}

func (s *Server) certificatePreflight(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID          int64             `json:"id"`
		Provider    string            `json:"provider"`
		Domain      string            `json:"domain"`
		SAN         []string          `json:"san_domains"`
		Challenge   string            `json:"acme_challenge"`
		DNSProvider string            `json:"dns_provider"`
		DNS         map[string]string `json:"dns_config"`
		HasCertPEM  bool              `json:"has_cert_pem"`
		HasKeyPEM   bool              `json:"has_key_pem"`
	}
	if !body(w, r, &input) {
		return
	}
	old := model.Certificate{}
	if input.ID > 0 {
		var err error
		old, err = s.store.GetCertificate(input.ID)
		if err != nil {
			result(w, nil, err)
			return
		}
	}
	candidate := old
	candidate.Provider = input.Provider
	candidate.Domain = strings.TrimSpace(input.Domain)
	candidate.SANDomains = input.SAN
	candidate.ACMEChallenge = input.Challenge
	if candidate.Provider == "acme" && candidate.ACMEChallenge == "" {
		candidate.ACMEChallenge = "http-01"
	}
	if input.DNSProvider != "" {
		candidate.ACMEChallenge = input.DNSProvider
	}
	checks := make([]certificatePreflightCheck, 0, 4)
	add := func(key string, ok bool, passedDetail, failedDetail string) {
		status := "passed"
		detail := passedDetail
		if !ok {
			status = "failed"
			detail = failedDetail
		}
		checks = append(checks, certificatePreflightCheck{Key: key, Status: status, Detail: detail})
	}
	domainOK := validCertHost(candidate.Domain, candidate.Provider != "acme")
	add("domain", domainOK, "certPreflight.domainValid", "certPreflight.domainInvalid")
	providerOK := candidate.Provider == "acme" || candidate.Provider == "self_signed" || candidate.Provider == "manual"
	add("provider", providerOK, "certPreflight.providerValid", "certPreflight.providerInvalid")
	sanOK := true
	for _, san := range candidate.SANDomains {
		if !validCertHost(san, candidate.Provider != "acme") {
			sanOK = false
			break
		}
	}
	add("san", sanOK, "certPreflight.sanValid", "certPreflight.sanInvalid")
	materialOK := candidate.Provider != "manual" || input.HasCertPEM && input.HasKeyPEM
	add("material", materialOK, "certPreflight.materialValid", "certPreflight.materialInvalid")
	challengeOK := true
	if candidate.Provider == "acme" {
		if candidate.ACMEChallenge != "http-01" && candidate.ACMEChallenge != "dns-01" && candidate.ACMEChallenge != "cloudflare" && candidate.ACMEChallenge != "alidns" && candidate.ACMEChallenge != "dnspod" && candidate.ACMEChallenge != "porkbun" && candidate.ACMEChallenge != "desec" {
			challengeOK = false
		}
		if err := acme.MergeDNSConfig(old, &candidate, input.DNS); err != nil {
			challengeOK = false
		}
	}
	add("challenge", challengeOK, "certPreflight.challengeValid", "certPreflight.challengeInvalid")
	if candidate.Provider == "acme" && candidate.ACMEChallenge == "http-01" && challengeOK {
		checks = append(checks, certificatePreflightCheck{Key: "http01", Status: "warning", Detail: "certHttp01Hint"})
	}
	valid := domainOK && providerOK && sanOK && materialOK && challengeOK
	reply(w, http.StatusOK, certificatePreflightResponse{Valid: valid, Checks: checks})
}
func (s *Server) pushRefs(certID int64, refs []db.NodeKernelRef, epoch uint64) {
	if s.restoreEpoch.Load() != epoch {
		return
	}
	if len(refs) == 0 {
		_ = s.store.SetCertificateSyncState(certID, time.Now().Unix(), "not_required", "")
		return
	}
	_ = s.store.SetCertificateSyncState(certID, time.Now().Unix(), "pending", "")
	cert, certErr := s.store.GetCertificate(certID)
	var failures []string
	for _, ref := range refs {
		if s.restoreEpoch.Load() != epoch {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		_, err := s.SyncNodeKernelConfig(ctx, ref.NodeID, ref.KernelType)
		cancel()
		if err != nil {
			reason := err.Error()
			if certErr == nil {
				reason = renewalReason(cert, err)
			}
			failures = append(failures, fmt.Sprintf("node %d: %s", ref.NodeID, reason))
		}
	}
	status := "applied"
	if len(failures) > 0 {
		status = "failed"
		if len(failures) < len(refs) {
			status = "partial"
		}
	}
	if s.restoreEpoch.Load() != epoch {
		return
	}
	_ = s.store.SetCertificateSyncState(certID, time.Now().Unix(), status, strings.Join(failures, "; "))
}
func renewalReason(c model.Certificate, err error) string {
	msg := err.Error()
	var dns map[string]string
	_ = json.Unmarshal([]byte(c.DNSConfigJSON), &dns)
	secrets := append(slices.Collect(maps.Values(dns)), c.KeyPEM, c.CertPEM)
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	for _, secret := range secrets {
		if secret != "" {
			msg = strings.ReplaceAll(msg, secret, "[redacted]")
		}
	}
	if i := strings.Index(msg, "-----BEGIN"); i >= 0 {
		msg = msg[:i] + "[redacted]"
	}
	msg = credentialPattern.ReplaceAllString(msg, "$1=[redacted]")
	rs := []rune(msg)
	return string(rs[:min(len(rs), 240)])
}

var credentialPattern = regexp.MustCompile(`(?i)(authorization|bearer|token|secret|password|api[_-]?key|signature)[\s:=]+[^,;\n]+`)

func nextCertificateRetry(at time.Time, failures int) time.Time {
	delay := 15 * time.Minute
	for attempt := 1; attempt < failures && delay < 24*time.Hour; attempt++ {
		delay *= 2
	}
	if delay > 24*time.Hour {
		delay = 24 * time.Hour
	}
	return at.Add(delay)
}

var errCertificateRestore = errors.New("backup restored during certificate operation")

// certMu guards the epoch check and the corresponding database operation.
// The per-certificate lock remains held throughout an update, including issuance.
func (s *Server) lockCertificateCommit(ctx context.Context, epoch uint64) error {
	s.certMu.Lock()
	if err := ctx.Err(); err != nil {
		s.certMu.Unlock()
		return err
	}
	if s.restoreEpoch.Load() != epoch {
		s.certMu.Unlock()
		return errCertificateRestore
	}
	return nil
}

func certificateError(w http.ResponseWriter, err error) {
	if errors.Is(err, errCertificateRestore) {
		fail(w, http.StatusConflict, err.Error())
	} else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		fail(w, http.StatusRequestTimeout, err.Error())
	} else {
		result(w, nil, err)
	}
}

func (s *Server) renewCertificate(ctx context.Context, epoch uint64, c *model.Certificate) error {
	attemptAt := time.Now().UTC()
	if err := s.lockCertificateCommit(ctx, epoch); err != nil {
		return err
	}
	if err := s.store.RecordCertificateRenewalAttempt(c.ID, attemptAt.Unix()); err != nil {
		s.certMu.Unlock()
		return err
	}
	c.LastRenewalAttemptAt = attemptAt.Unix()
	c.NextRenewalAt = 0
	s.certMu.Unlock()

	e := s.issuer.Issue(ctx, c)
	if err := s.lockCertificateCommit(ctx, epoch); err != nil {
		return err
	}
	defer s.certMu.Unlock()
	if e != nil {
		reason := renewalReason(*c, e)
		failures := c.RenewalFailures + 1
		next := nextCertificateRetry(attemptAt, failures)
		if err := s.store.RecordCertificateRenewalFailure(c.ID, attemptAt.Unix(), failures, next.Unix(), reason); err != nil {
			return err
		}
		c.RenewalFailures = failures
		c.NextRenewalAt = next.Unix()
		c.LastError = reason
		return e
	}
	c.LastError = ""
	if e := s.store.UpdateCertificate(*c); e != nil {
		return e
	}
	successAt := time.Now().UTC().Unix()
	if e := s.store.RecordCertificateRenewalSuccess(c.ID, successAt); e != nil {
		return e
	}
	c.LastRenewalAttemptAt = successAt
	c.LastRenewalSuccessAt = successAt
	c.NextRenewalAt = 0
	c.RenewalFailures = 0
	certID := c.ID
	refs, e := s.store.ListActiveNodesUsingCertificate(certID)
	if e == nil {
		s.goBackground(func() { s.pushRefs(certID, refs, epoch) })
		*c, e = s.store.GetCertificate(certID)
	}
	return e
}
func (s *Server) certificate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	epoch := ctx.Value(restoreEpochKey{}).(uint64)
	var c model.Certificate
	var e error
	raw := chi.URLParam(r, "id")
	if raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			fail(w, 400, "invalid certificate id")
			return
		}
		release, err := s.certificateOps.acquire(ctx, id)
		if err != nil {
			certificateError(w, err)
			return
		}
		defer release()
		if err := s.lockCertificateCommit(ctx, epoch); err != nil {
			certificateError(w, err)
			return
		}
		c, e = s.store.GetCertificate(id)
		s.certMu.Unlock()
		if e != nil {
			result(w, nil, e)
			return
		}
	}
	if r.Method == "DELETE" {
		if err := s.lockCertificateCommit(ctx, epoch); err != nil {
			certificateError(w, err)
			return
		}
		defer s.certMu.Unlock()
		s.inboundMu.Lock()
		defer s.inboundMu.Unlock()
		c, e = s.store.GetCertificate(c.ID)
		if e != nil {
			result(w, nil, e)
			return
		}
		if c.InUseCount > 0 && r.URL.Query().Get("force") != "1" {
			fail(w, 409, "certificate in use")
			return
		}
		dependents, e := s.store.CertificateSourceDependents(c.ID)
		if e != nil {
			result(w, nil, e)
			return
		}
		refs, e := s.store.ListNodesUsingCertificate(c.ID)
		if e == nil {
			e = s.store.DeleteCertificate(c.ID)
		}
		if e == nil {
			affectedNodes := map[int64]bool{}
			for _, ref := range refs {
				dependents = append(dependents, model.Inbound{NodeID: ref.NodeID, KernelType: ref.KernelType})
				if !affectedNodes[ref.NodeID] {
					affectedNodes[ref.NodeID] = true
					s.syncNodePortHoppingAsync(ref.NodeID)
				}
			}
			s.syncEntries(dependents)
		}
		result(w, ok, e)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/renew") {
		if c.Provider == "manual" {
			fail(w, 400, "manual certificate requires new PEM")
			return
		}
		if e = s.renewCertificate(ctx, epoch, &c); e != nil {
			if errors.Is(e, errCertificateRestore) || ctx.Err() != nil {
				certificateError(w, e)
			} else {
				fail(w, 502, "renewal failed: "+renewalReason(c, e))
			}
			return
		}
		result(w, c, nil)
		return
	}
	var in struct {
		Name, Domain, Provider *string
		SAN                    *[]string         `json:"san_domains"`
		Challenge              *string           `json:"acme_challenge"`
		DNSProvider            *string           `json:"dns_provider"`
		Email                  *string           `json:"acme_email"`
		DNS                    map[string]string `json:"dns_config"`
		Auto                   *bool             `json:"auto_renew"`
		Cert                   *string           `json:"cert_pem"`
		Key                    *string           `json:"key_pem"`
	}
	if !body(w, r, &in) {
		return
	}
	if in.Cert != nil && strings.TrimSpace(*in.Cert) == "" {
		in.Cert = nil
	}
	if in.Key != nil && strings.TrimSpace(*in.Key) == "" {
		in.Key = nil
	}
	old := c
	for _, pair := range []struct{ dst, src *string }{{&c.Name, in.Name}, {&c.Domain, in.Domain}, {&c.Provider, in.Provider}, {&c.ACMEChallenge, in.Challenge}, {&c.ACMEEmail, in.Email}, {&c.CertPEM, in.Cert}, {&c.KeyPEM, in.Key}} {
		if pair.src != nil {
			*pair.dst = *pair.src
		}
	}
	if in.Auto != nil {
		c.AutoRenew = *in.Auto
	}
	if in.SAN != nil {
		c.SANDomains = *in.SAN
	}
	if c.Name == "" || c.Domain == "" {
		fail(w, 400, "name and domain required")
		return
	}
	if !validCertHost(c.Domain, c.Provider != "acme") {
		fail(w, 400, "invalid certificate domain")
		return
	}
	for _, san := range c.SANDomains {
		if !validCertHost(san, c.Provider != "acme") {
			fail(w, 400, "invalid certificate SAN domain")
			return
		}
	}
	if in.DNSProvider != nil {
		if in.Challenge != nil && *in.Challenge != "dns-01" && *in.Challenge != *in.DNSProvider {
			fail(w, 400, "dns_provider conflicts with acme_challenge")
			return
		}
		if *in.DNSProvider != "alidns" && *in.DNSProvider != "cloudflare" && *in.DNSProvider != "dnspod" && *in.DNSProvider != "porkbun" && *in.DNSProvider != "desec" {
			fail(w, 400, "unsupported DNS provider")
			return
		}
		c.ACMEChallenge = *in.DNSProvider
	}
	if c.Provider == "acme" && c.ACMEChallenge == "" {
		c.ACMEChallenge = "http-01"
	}
	if err := acme.MergeDNSConfig(old, &c, in.DNS); err != nil {
		fail(w, 400, err.Error())
		return
	}
	issue := c.ID == 0 || in.Cert != nil || in.Key != nil || c.Domain != old.Domain || !slices.Equal(c.SANDomains, old.SANDomains) || c.Provider != old.Provider
	if issue {
		material := c
		if in.Cert != nil || in.Key != nil {
			material.Provider = "manual"
		}
		if e = s.issuer.Issue(ctx, &material); e != nil {
			if ctx.Err() != nil {
				certificateError(w, ctx.Err())
			} else if material.Provider == "manual" {
				fail(w, 400, e.Error())
			} else {
				reason := renewalReason(material, e)
				log.Printf("certificate %q issuance failed: %s", material.Domain, reason)
				fail(w, 400, "certificate issuance failed: "+reason)
			}
			return
		}
		c.CertPEM, c.KeyPEM, c.NotAfter = material.CertPEM, material.KeyPEM, material.NotAfter
		c.LastError = ""
	}
	if err := s.lockCertificateCommit(ctx, epoch); err != nil {
		certificateError(w, err)
		return
	}
	defer s.certMu.Unlock()
	if c.ID == 0 {
		c, e = s.store.CreateCertificate(c)
		if e == nil {
			reply(w, 201, c)
			return
		}
	} else {
		certID := c.ID
		e = s.store.UpdateCertificate(c)
		if e == nil && issue {
			var refs []db.NodeKernelRef
			refs, e = s.store.ListActiveNodesUsingCertificate(certID)
			if e == nil {
				s.goBackground(func() { s.pushRefs(certID, refs, epoch) })
			}
		}
		if e == nil {
			c, e = s.store.GetCertificate(certID)
		}
	}
	result(w, c, e)
}

func validCertHost(host string, allowIP bool) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return allowIP && addr.Zone() == ""
	}
	if strings.HasPrefix(host, "*.") {
		rest := strings.TrimPrefix(host, "*.")
		return strings.Contains(rest, ".") && model.ValidDomainSuffix(rest)
	}
	return model.ValidDomainSuffix(host)
}
