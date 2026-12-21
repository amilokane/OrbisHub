package hub

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

var (
	ErrCertMissing      = errors.New("certificate or private key is missing")
	ErrCertInvalidPair  = errors.New("certificate and private key do not match or are invalid PEM")
	ErrCertNotYetValid  = errors.New("certificate is not yet valid")
	ErrCertExpired      = errors.New("certificate has expired")
	ErrCertHostMismatch = errors.New("certificate does not cover the target host / SNI")
)

// ParseCertificateLeaf validates the PEM pair and returns the parsed leaf cert.
func ParseCertificateLeaf(c model.Certificate) (*x509.Certificate, error) {
	if strings.TrimSpace(c.CertPEM) == "" || strings.TrimSpace(c.KeyPEM) == "" {
		return nil, ErrCertMissing
	}
	pair, err := tls.X509KeyPair([]byte(c.CertPEM), []byte(c.KeyPEM))
	if err != nil || len(pair.Certificate) == 0 {
		return nil, ErrCertInvalidPair
	}
	leaf := pair.Leaf
	if leaf == nil {
		leaf, err = x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, ErrCertInvalidPair
		}
	}
	return leaf, nil
}

// ValidateCertificateMaterial validates PEM encoding, private key match,
// NotBefore/NotAfter validity window, and optional hostname/SNI coverage.
func ValidateCertificateMaterial(c model.Certificate, serverName string, now time.Time) error {
	leaf, err := ParseCertificateLeaf(c)
	if err != nil {
		return err
	}
	if now.IsZero() {
		now = time.Now()
	}
	if now.Before(leaf.NotBefore) {
		return fmt.Errorf("%w (valid from %s)", ErrCertNotYetValid, leaf.NotBefore.UTC().Format(time.RFC3339))
	}
	if !now.Before(leaf.NotAfter) {
		return fmt.Errorf("%w (expired at %s)", ErrCertExpired, leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	host := strings.TrimSpace(serverName)
	if host != "" {
		if norm, err := model.NormalizeConnectHost(host); err == nil && norm != "" {
			host = norm
		}
		if err := verifyCertHost(leaf, host); err != nil {
			return fmt.Errorf("%w (%s)", ErrCertHostMismatch, host)
		}
	}
	return nil
}

func verifyCertHost(leaf *x509.Certificate, host string) error {
	if err := leaf.VerifyHostname(host); err == nil {
		return nil
	}
	// Only fall back to CN when the leaf carries no SANs at all (legacy self-signed certs).
	if len(leaf.DNSNames) == 0 && len(leaf.IPAddresses) == 0 && strings.TrimSpace(leaf.Subject.CommonName) != "" {
		if matchSingleLabelPattern(leaf.Subject.CommonName, host) {
			return nil
		}
	}
	return ErrCertHostMismatch
}

func matchSingleLabelPattern(pattern, host string) bool {
	p := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(pattern, ".")))
	h := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(host, ".")))
	if p == "" || h == "" {
		return false
	}
	if p == h {
		return true
	}
	if strings.HasPrefix(p, "*.") && net.ParseIP(h) == nil {
		suffix := p[1:] // ".example.com"
		if strings.HasSuffix(h, suffix) {
			prefix := strings.TrimSuffix(h, suffix)
			return prefix != "" && !strings.Contains(prefix, ".")
		}
	}
	return false
}

// EnrichCertificateStatus populates NotBefore and Status on a Certificate DTO.
func EnrichCertificateStatus(c *model.Certificate, now time.Time) {
	if c == nil {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	if strings.TrimSpace(c.CertPEM) == "" || strings.TrimSpace(c.KeyPEM) == "" {
		c.Status = "missing"
		return
	}
	leaf, err := ParseCertificateLeaf(*c)
	if err != nil {
		c.Status = "invalid"
		return
	}
	c.NotBefore = leaf.NotBefore.Unix()
	if c.NotAfter == 0 {
		c.NotAfter = leaf.NotAfter.Unix()
	}
	switch {
	case now.Before(leaf.NotBefore):
		c.Status = "not_yet_valid"
	case !now.Before(leaf.NotAfter):
		c.Status = "expired"
	case leaf.NotAfter.Sub(now) <= 14*24*time.Hour:
		c.Status = "expiring"
	default:
		c.Status = "valid"
	}
}

// CertificateFingerprint returns a deterministic SHA-256 fingerprint of a certificate's
// leaf material so runtime verification can detect certificate rotations.
func CertificateFingerprint(c model.Certificate) string {
	h := sha256.New()
	if leaf, err := ParseCertificateLeaf(c); err == nil {
		_, _ = h.Write(leaf.Raw)
		return hex.EncodeToString(h.Sum(nil))[:24]
	}
	_, _ = h.Write([]byte(c.CertPEM))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(c.KeyPEM))
	return hex.EncodeToString(h.Sum(nil))[:24]
}
