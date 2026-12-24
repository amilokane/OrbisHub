package hub

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

// ConfirmRuntimeForTest renders the desired kernel config for (nodeID, kernelType)
// and commits it through ConfirmKernelRuntimeSnapshot. Test-only helper.
func (s *Server) ConfirmRuntimeForTest(nodeID int64, kernelType string) error {
	v, plan, err := s.renderDesiredWithPlan(nodeID, kernelType, &nodeRenderInputs{})
	if err != nil {
		return err
	}
	return s.store.ConfirmKernelRuntimeSnapshot(model.RuntimeAuthSnapshot{
		NodeID:           nodeID,
		KernelType:       kernelType,
		ConfirmedHash:    v.ConfigHash,
		SessionID:        "test-session",
		ConfirmedAt:      time.Now().Unix(),
		InboundIDs:       plan.inboundIDs,
		Grants:           plan.grants,
		InboundRevisions: plan.inboundRevisions,
		CertFingerprints: plan.certFingerprints,
	})
}

func confirmNodeInboundsForTest(t *testing.T, srv *Server, nodeID int64, kernelType string) {
	t.Helper()
	if err := srv.ConfirmRuntimeForTest(nodeID, kernelType); err != nil {
		t.Fatalf("ConfirmRuntimeForTest(node=%d, kernel=%s): %v", nodeID, kernelType, err)
	}
}

// generateTestCertPEM generates a valid self-signed ECDSA certificate and key
// covering the supplied host/domain with configurable validity window.
func generateTestCertPEM(t *testing.T, domain string, notBefore, notAfter time.Time) (certPEM, keyPEM string) {
	t.Helper()
	var sans []string
	if domain != "" {
		sans = []string{domain}
	}
	c, k, _ := generateTestCertWithSANs(t, domain, sans, notBefore, notAfter)
	return c, k
}

func generateTestCertWithSANs(t *testing.T, commonName string, sans []string, notBefore, notAfter time.Time) (certPEM, keyPEM string, expiry time.Time) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, s := range sans {
		if ip := net.ParseIP(s); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else if s != "" {
			tmpl.DNSNames = append(tmpl.DNSNames, s)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	keyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}))
	return certPEM, keyPEM, notAfter
}
