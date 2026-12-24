package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const certSelect = `SELECT id,name,domain,san_domains,provider,acme_challenge,acme_email,dns_config_json,cert_pem,key_pem,not_after,auto_renew,last_error,last_renewal_attempt_at,last_renewal_success_at,next_renewal_at,renewal_failures,last_sync_at,sync_status,sync_error,created_at,updated_at,((SELECT count(*) FROM inbounds WHERE cert_id=c.id AND enabled) + (SELECT count(*) FROM nodes WHERE json_extract(config,'$.ddns.cert_id')=c.id AND json_extract(config,'$.ddns.enabled')=1)) FROM certificates c `

func scanCert(r interface{ Scan(...any) error }) (c model.Certificate, e error) {
	var san string
	e = r.Scan(&c.ID, &c.Name, &c.Domain, &san, &c.Provider, &c.ACMEChallenge, &c.ACMEEmail, &c.DNSConfigJSON, &c.CertPEM, &c.KeyPEM, &c.NotAfter, &c.AutoRenew, &c.LastError, &c.LastRenewalAttemptAt, &c.LastRenewalSuccessAt, &c.NextRenewalAt, &c.RenewalFailures, &c.LastSyncAt, &c.SyncStatus, &c.SyncError, &c.CreatedAt, &c.UpdatedAt, &c.InUseCount)
	if e == nil {
		e = json.Unmarshal([]byte(san), &c.SANDomains)
		if c.ACMEChallenge == "dns-01" {
			var dns map[string]string
			if json.Unmarshal([]byte(c.DNSConfigJSON), &dns) == nil {
				c.DNSProvider = dns["provider"]
			}
		} else if c.ACMEChallenge == "cloudflare" || c.ACMEChallenge == "dnspod" || c.ACMEChallenge == "alidns" || c.ACMEChallenge == "porkbun" || c.ACMEChallenge == "desec" {
			c.DNSProvider = c.ACMEChallenge
		}
	}
	return
}
func (s *Store) GetCertificate(id int64) (model.Certificate, error) {
	c, err := scanCert(s.Reader().QueryRow(certSelect+`WHERE id=?`, id))
	if err != nil {
		return c, err
	}
	c.References, err = s.ListCertificateReferences(id)
	return c, err
}
func (s *Store) ListCertificates() ([]model.Certificate, error) {
	r, e := s.Reader().Query(certSelect + `ORDER BY id`)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	out := []model.Certificate{}
	for r.Next() {
		c, e := scanCert(r)
		if e != nil {
			return nil, e
		}
		out = append(out, c)
	}
	if err := r.Err(); err != nil {
		_ = r.Close()
		return nil, err
	}
	if err := r.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].References, e = s.ListCertificateReferences(out[i].ID)
		if e != nil {
			return nil, e
		}
	}
	return out, nil
}

func (s *Store) ListCertificateReferences(id int64) ([]model.CertificateReference, error) {
	rows, err := s.Reader().Query(`SELECT i.id,i.node_id,COALESCE(json_extract(n.config,'$.name'),''),i.name,i.enabled,COALESCE(p.publish_status,'')
		FROM inbounds i JOIN nodes n ON n.id=i.node_id
		LEFT JOIN inbound_publish_states p ON p.inbound_id=i.id
		WHERE i.cert_id=? ORDER BY i.node_id,i.sort_order,i.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	references := make([]model.CertificateReference, 0)
	for rows.Next() {
		var ref model.CertificateReference
		ref.Kind = "inbound"
		if err := rows.Scan(&ref.ID, &ref.NodeID, &ref.NodeName, &ref.Name, &ref.Enabled, &ref.SyncStatus); err != nil {
			return nil, err
		}
		references = append(references, ref)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	ddnsRows, err := s.Reader().Query(`SELECT id,COALESCE(json_extract(config,'$.name'),''),json_extract(config,'$.ddns.enabled')
		FROM nodes WHERE json_extract(config,'$.ddns.cert_id')=? ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer ddnsRows.Close()
	for ddnsRows.Next() {
		var ref model.CertificateReference
		var enabled bool
		ref.Kind = "ddns"
		if err := ddnsRows.Scan(&ref.NodeID, &ref.NodeName, &enabled); err != nil {
			return nil, err
		}
		ref.ID = ref.NodeID
		ref.Name = "DDNS"
		ref.Enabled = enabled
		references = append(references, ref)
	}
	return references, ddnsRows.Err()
}
func certArgs(c model.Certificate) []any {
	if c.SANDomains == nil {
		c.SANDomains = []string{}
	}
	san, _ := json.Marshal(c.SANDomains)
	return []any{c.Name, c.Domain, string(san), c.Provider, c.ACMEChallenge, c.ACMEEmail, c.DNSConfigJSON, c.CertPEM, c.KeyPEM, c.NotAfter, c.AutoRenew, c.LastError, time.Now().UTC()}
}
func (s *Store) CreateCertificate(c model.Certificate) (model.Certificate, error) {
	r, e := s.DB.Exec(`INSERT INTO certificates(name,domain,san_domains,provider,acme_challenge,acme_email,dns_config_json,cert_pem,key_pem,not_after,auto_renew,last_error,updated_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, append(certArgs(c), time.Now().UTC())...)
	if e != nil {
		return c, e
	}
	id, e := r.LastInsertId()
	if e != nil {
		return c, e
	}
	return s.GetCertificate(id)
}
func (s *Store) UpdateCertificate(c model.Certificate) error {
	return affected(s.DB.Exec(`UPDATE certificates SET name=?,domain=?,san_domains=?,provider=?,acme_challenge=?,acme_email=?,dns_config_json=?,cert_pem=?,key_pem=?,not_after=?,auto_renew=?,last_error=?,updated_at=? WHERE id=?`, append(certArgs(c), c.ID)...))
}

func (s *Store) RecordCertificateRenewalAttempt(id int64, at int64) error {
	return affected(s.DB.Exec(`UPDATE certificates SET last_renewal_attempt_at=?,next_renewal_at=0 WHERE id=?`, at, id))
}

func (s *Store) RecordCertificateRenewalFailure(id int64, at int64, failures int, next int64, reason string) error {
	return affected(s.DB.Exec(`UPDATE certificates SET last_renewal_attempt_at=?,renewal_failures=?,next_renewal_at=?,last_error=? WHERE id=?`, at, failures, next, reason, id))
}

func (s *Store) RecordCertificateRenewalSuccess(id int64, at int64) error {
	return affected(s.DB.Exec(`UPDATE certificates SET last_renewal_attempt_at=?,last_renewal_success_at=?,next_renewal_at=0,renewal_failures=0,last_error='' WHERE id=?`, at, at, id))
}

func (s *Store) SetCertificateSyncState(id int64, at int64, status, reason string) error {
	return affected(s.DB.Exec(`UPDATE certificates SET last_sync_at=?,sync_status=?,sync_error=? WHERE id=?`, at, status, reason, id))
}
func (s *Store) DeleteCertificate(id int64) error {
	tx, e := s.DB.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	if _, e = tx.Exec(`UPDATE inbounds SET enabled=0,updated_at=? WHERE cert_id=?`, now, id); e != nil {
		return e
	}
	if _, e = tx.Exec(`UPDATE nodes
		SET config = CASE
			WHEN json_extract(config,'$.ddns.mode') IN ('dns_record','both')
			THEN json_set(json_remove(config,'$.ddns.cert_id'),'$.ddns.dns_configured',json('false'),'$.ddns.enabled',json('false'),'$.ddns.last_error','referenced certificate deleted')
			ELSE json_set(json_remove(config,'$.ddns.cert_id'),'$.ddns.dns_configured',json('false'))
		END,
		updated_at=?
		WHERE json_extract(config,'$.ddns.cert_id')=?`, now, id); e != nil {
		return e
	}
	if e = affected(tx.Exec(`DELETE FROM certificates WHERE id=?`, id)); e != nil {
		return e
	}
	return tx.Commit()
}

type NodeKernelRef struct {
	NodeID     int64
	KernelType string
}

func (s *Store) ListNodesUsingCertificate(id int64) ([]NodeKernelRef, error) {
	r, e := s.Reader().Query(`SELECT DISTINCT node_id,kernel_type FROM inbounds WHERE cert_id=?`, id)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	var out []NodeKernelRef
	for r.Next() {
		var v NodeKernelRef
		if e = r.Scan(&v.NodeID, &v.KernelType); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, r.Err()
}

func (s *Store) ListActiveNodesUsingCertificate(id int64) ([]NodeKernelRef, error) {
	r, e := s.Reader().Query(`SELECT DISTINCT node_id,kernel_type FROM inbounds WHERE cert_id=? AND enabled=1`, id)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	var out []NodeKernelRef
	for r.Next() {
		var v NodeKernelRef
		if e = r.Scan(&v.NodeID, &v.KernelType); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, r.Err()
}

// RecomputeCertificateSyncState updates a certificate's sync_status/sync_error
// based on active enabled inbound references and their confirmed cert fingerprints.
func (s *Store) RecomputeCertificateSyncState(certID int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := recomputeCertificateSyncStateTx(tx, certID, time.Now().Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

func recomputeCertificateSyncStateTx(tx *sql.Tx, certID, nowUnix int64) error {
	if certID <= 0 {
		return nil
	}
	var cert model.Certificate
	err := tx.QueryRow(`SELECT id,cert_pem,key_pem,sync_status,sync_error FROM certificates WHERE id=?`, certID).Scan(
		&cert.ID, &cert.CertPEM, &cert.KeyPEM, &cert.SyncStatus, &cert.SyncError,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	wantFP := model.CertificateFingerprint(cert)

	rows, err := tx.Query(`SELECT i.node_id, i.kernel_type, COALESCE(ps.publish_status,''), COALESCE(ps.isolated,0), COALESCE(ps.cert_fingerprint,'')
		FROM inbounds i
		LEFT JOIN inbound_publish_states ps ON ps.inbound_id = i.id
		WHERE i.cert_id=? AND i.enabled=1`, certID)
	if err != nil {
		return err
	}
	refs := make(map[NodeKernelRef]bool)
	for rows.Next() {
		var nodeID int64
		var kernelType, pubStatus, fp string
		var isolated int
		if err := rows.Scan(&nodeID, &kernelType, &pubStatus, &isolated, &fp); err != nil {
			rows.Close()
			return err
		}
		ref := NodeKernelRef{NodeID: nodeID, KernelType: kernelType}
		confirmed := pubStatus == model.PublishStatusPublished && isolated == 0 && fp != "" && fp == wantFP
		if prev, exists := refs[ref]; !exists {
			refs[ref] = confirmed
		} else {
			refs[ref] = prev && confirmed
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if len(refs) == 0 {
		if cert.SyncStatus != "" && cert.SyncStatus != "unknown" {
			_, err = tx.Exec(`UPDATE certificates SET last_sync_at=?, sync_status='not_required', sync_error='' WHERE id=?`, nowUnix, certID)
			return err
		}
		return nil
	}

	confirmedRefs := 0
	confirmedNodes := make(map[int64]bool)
	unconfirmedNodes := make(map[int64]bool)
	for ref, ok := range refs {
		if ok {
			confirmedRefs++
			confirmedNodes[ref.NodeID] = true
		} else {
			unconfirmedNodes[ref.NodeID] = true
		}
	}
	// A node is fully resolved for this cert only if none of its active kernel refs remain unconfirmed.
	for nid := range unconfirmedNodes {
		delete(confirmedNodes, nid)
	}

	switch {
	case confirmedRefs == len(refs):
		_, err = tx.Exec(`UPDATE certificates SET last_sync_at=?, sync_status='applied', sync_error='' WHERE id=?`, nowUnix, certID)
		return err
	case confirmedRefs > 0:
		nextErr := filterResolvedNodeSyncErrors(cert.SyncError, confirmedNodes)
		_, err = tx.Exec(`UPDATE certificates SET last_sync_at=?, sync_status='partial', sync_error=? WHERE id=?`, nowUnix, nextErr, certID)
		return err
	default:
		return nil
	}
}

func filterResolvedNodeSyncErrors(existing string, resolvedNodes map[int64]bool) string {
	if strings.TrimSpace(existing) == "" || len(resolvedNodes) == 0 {
		return existing
	}
	parts := strings.Split(existing, "; ")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		skip := false
		for nid := range resolvedNodes {
			if strings.HasPrefix(trimmed, fmt.Sprintf("node %d:", nid)) {
				skip = true
				break
			}
		}
		if !skip {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, "; ")
}
