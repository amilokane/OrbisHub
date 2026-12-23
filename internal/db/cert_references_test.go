package db

import (
	"path/filepath"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func TestCertificateReferencesIncludeInboundAndDDNS(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "cert-references.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	cert, err := store.CreateCertificate(model.Certificate{Name: "edge TLS", Domain: "edge.example", Provider: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	node, err := store.CreateNode(model.Node{Name: "node-east", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	certID := cert.ID
	if err := store.SetNodeDDNS(node.ID, &model.NodeDDNSConfig{Enabled: true, CertID: &certID, Mode: "dns_record"}, nil); err != nil {
		t.Fatal(err)
	}
	inbound, err := store.CreateInbound(model.Inbound{
		NodeID:     node.ID,
		KernelType: "singbox",
		Name:       "TLS inbound",
		Protocol:   "trojan",
		Port:       443,
		CertID:     &certID,
		Enabled:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec("INSERT INTO inbound_publish_states(inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at) VALUES(?,?,?,'published',0,0,'','','','',1)", inbound.ID, node.ID, "singbox"); err != nil {
		t.Fatal(err)
	}

	got, err := store.GetCertificate(cert.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.InUseCount != 2 || len(got.References) != 2 {
		t.Fatalf("reference summary: in_use=%d refs=%+v", got.InUseCount, got.References)
	}
	if got.References[0].Kind != "inbound" || got.References[0].Name != "TLS inbound" || got.References[0].SyncStatus != "published" {
		t.Fatalf("inbound reference missing details: %+v", got.References[0])
	}
	if got.References[1].Kind != "ddns" || got.References[1].NodeName != "node-east" || !got.References[1].Enabled {
		t.Fatalf("DDNS reference missing details: %+v", got.References[1])
	}
}
