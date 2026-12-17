package db

import (
	"encoding/json"
	"github.com/orbishub/orbishub/internal/model"
	"time"
)

const certSelect = `SELECT id,name,domain,san_domains,provider,acme_challenge,acme_email,dns_config_json,cert_pem,key_pem,not_after,auto_renew,last_error,created_at,updated_at,((SELECT count(*) FROM inbounds WHERE cert_id=c.id AND enabled) + (SELECT count(*) FROM nodes WHERE json_extract(config,'$.ddns.cert_id')=c.id AND json_extract(config,'$.ddns.enabled')=1)) FROM certificates c `

func scanCert(r interface{ Scan(...any) error }) (c model.Certificate, e error) {
	var san string
	e = r.Scan(&c.ID, &c.Name, &c.Domain, &san, &c.Provider, &c.ACMEChallenge, &c.ACMEEmail, &c.DNSConfigJSON, &c.CertPEM, &c.KeyPEM, &c.NotAfter, &c.AutoRenew, &c.LastError, &c.CreatedAt, &c.UpdatedAt, &c.InUseCount)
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
	return scanCert(s.Reader().QueryRow(certSelect+`WHERE id=?`, id))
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
	return out, r.Err()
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
