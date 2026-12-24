package model

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"strings"
)

// CertificateFingerprint returns a deterministic SHA-256 fingerprint of a
// certificate's leaf material so runtime verification and sync state
// convergence can detect certificate rotations consistently across packages.
func CertificateFingerprint(c Certificate) string {
	h := sha256.New()
	if leaf := parseLeafCertificate(c.CertPEM); leaf != nil {
		_, _ = h.Write(leaf.Raw)
		return hex.EncodeToString(h.Sum(nil))[:24]
	}
	_, _ = h.Write([]byte(c.CertPEM))
	_, _ = h.Write([]byte("|"))
	_, _ = h.Write([]byte(c.KeyPEM))
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func parseLeafCertificate(certPEM string) *x509.Certificate {
	rest := []byte(strings.TrimSpace(certPEM))
	for len(rest) > 0 {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		if blk.Type == "CERTIFICATE" {
			if cert, err := x509.ParseCertificate(blk.Bytes); err == nil {
				return cert
			}
		}
	}
	return nil
}
