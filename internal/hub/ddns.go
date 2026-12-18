package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	p "github.com/orbishub/orbishub/internal/protocol"
	"golang.org/x/sync/errgroup"
)

func (s *Server) ddnsEndpoints() ddnsEndpoints {
	if s.ddnsEndpointOverride != nil {
		return *s.ddnsEndpointOverride
	}
	return defaultDDNSEndpoints()
}

type ddnsPatchRequest struct {
	Enabled         bool              `json:"enabled"`
	Mode            string            `json:"mode"`
	IPFamily        string            `json:"ip_family"`
	IntervalMinutes int               `json:"interval_minutes"`
	DNSProvider     string            `json:"dns_provider"`
	RecordDomain    string            `json:"record_domain"`
	CertID          *int64            `json:"cert_id"`
	DNSConfig       map[string]string `json:"dns_config"`
}

func validateDDNSConfig(cfg model.NodeDDNSConfig, creds map[string]string) error {
	if !cfg.Enabled {
		return nil
	}
	switch cfg.Mode {
	case "host_only", "dns_record", "both":
	default:
		return errors.New("ddns mode must be host_only, dns_record, or both")
	}
	switch cfg.IPFamily {
	case "ipv4", "ipv6", "dual":
	default:
		return errors.New("ddns ip_family must be ipv4, ipv6, or dual")
	}
	if cfg.IntervalMinutes < 1 || cfg.IntervalMinutes > 1440 {
		return errors.New("ddns interval_minutes must be between 1 and 1440")
	}
	if cfg.Mode == "dns_record" || cfg.Mode == "both" {
		if !model.ValidDomainSuffix(cfg.RecordDomain) || !strings.Contains(cfg.RecordDomain, ".") {
			return errors.New("invalid DDNS record_domain")
		}
		switch cfg.DNSProvider {
		case "cloudflare":
			if creds["api_token"] == "" {
				return errors.New("cloudflare DDNS requires api_token or a bound Cloudflare certificate")
			}
		case "alidns":
			if creds["access_key_id"] == "" || creds["access_key_secret"] == "" {
				return errors.New("alidns DDNS requires access_key_id and access_key_secret or a bound AliDNS certificate")
			}
		case "dnspod":
			if creds["login_token"] == "" {
				return errors.New("dnspod DDNS requires login_token or a bound DNSPod certificate")
			}
		case "porkbun":
			if creds["api_key"] == "" || creds["secret_api_key"] == "" {
				return errors.New("porkbun DDNS requires api_key and secret_api_key or a bound Porkbun certificate")
			}
		case "desec":
			if creds["api_token"] == "" {
				return errors.New("desec DDNS requires api_token or a bound deSEC certificate")
			}
		default:
			return errors.New("ddns dns_provider must be cloudflare, alidns, dnspod, porkbun, or desec")
		}
	}
	return nil
}

func (s *Server) resolveDDNSCredentials(nodeID int64, cfg *model.NodeDDNSConfig, override map[string]string) (provider string, creds map[string]string, secretJSON string, err error) {
	creds = map[string]string{}
	if cfg.CertID != nil && *cfg.CertID > 0 {
		cert, err := s.store.GetCertificate(*cfg.CertID)
		if err != nil {
			return "", nil, "", errors.New("referenced certificate not found")
		}
		var certCreds map[string]string
		if cert.DNSConfigJSON != "" {
			_ = json.Unmarshal([]byte(cert.DNSConfigJSON), &certCreds)
		}
		creds = normalizeDDNSCreds(certCreds)
		provider = creds["provider"]
		if provider == "" {
			provider = cert.DNSProvider
		}
		if provider == "" {
			provider = cfg.DNSProvider
		}
		return provider, creds, "", nil
	}

	existingRaw, err := s.store.GetNodeDDNSSecret(nodeID)
	if err != nil {
		return "", nil, "", err
	}
	var existing map[string]string
	if existingRaw != "" {
		_ = json.Unmarshal([]byte(existingRaw), &existing)
	}
	creds = normalizeDDNSCreds(existing)
	if len(override) > 0 {
		patch := normalizeDDNSCreds(override)
		for k, v := range patch {
			creds[k] = v
		}
	}
	provider = cfg.DNSProvider
	rawBytes, err := json.Marshal(creds)
	return provider, creds, string(rawBytes), err
}

func (s *Server) nodeDDNS(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var in ddnsPatchRequest
	if !body(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	n, err := s.store.GetNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	cfg := model.NodeDDNSConfig{
		Enabled:         in.Enabled,
		Mode:            strings.TrimSpace(in.Mode),
		IPFamily:        strings.TrimSpace(in.IPFamily),
		IntervalMinutes: in.IntervalMinutes,
		DNSProvider:     strings.ToLower(strings.TrimSpace(in.DNSProvider)),
		RecordDomain:    strings.ToLower(strings.TrimSuffix(strings.TrimSpace(in.RecordDomain), ".")),
		CertID:          in.CertID,
	}
	if cfg.Mode == "" {
		cfg.Mode = "host_only"
	}
	if cfg.IPFamily == "" {
		cfg.IPFamily = "ipv4"
	}
	if cfg.IntervalMinutes == 0 {
		cfg.IntervalMinutes = 5
	}
	if cfg.CertID != nil && *cfg.CertID <= 0 {
		cfg.CertID = nil
	}

	var secretPtr *string
	var resolvedCreds map[string]string
	if cfg.Mode == "dns_record" || cfg.Mode == "both" || cfg.CertID != nil || len(in.DNSConfig) > 0 {
		prov, creds, secretJSON, err := s.resolveDDNSCredentials(id, &cfg, in.DNSConfig)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if prov != "" {
			cfg.DNSProvider = prov
		}
		resolvedCreds = creds
		cfg.DNSConfigured = hasRequiredDDNSCreds(cfg.DNSProvider, creds)
		if cfg.CertID == nil {
			secretPtr = &secretJSON
		}
	}
	if n.DDNS != nil {
		cfg.Revision = n.DDNS.Revision + 1
	} else {
		cfg.Revision = 1
	}
	if n.DDNS != nil && !ddnsSettingsChanged(cfg, *n.DDNS) && len(in.DNSConfig) == 0 {
		cfg.VerifiedIPv4 = n.DDNS.VerifiedIPv4
		cfg.VerifiedIPv6 = n.DDNS.VerifiedIPv6
		cfg.LastIPv4 = n.DDNS.LastIPv4
		cfg.LastIPv6 = n.DDNS.LastIPv6
		cfg.LastCheckedAt = n.DDNS.LastCheckedAt
		cfg.LastUpdatedAt = n.DDNS.LastUpdatedAt
		cfg.LastError = n.DDNS.LastError
	}
	if err := validateDDNSConfig(cfg, resolvedCreds); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SetNodeDDNS(id, &cfg, secretPtr); err != nil {
		result(w, nil, err)
		return
	}
	updated, err := s.store.GetNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	s.WS.merge(&updated)
	reply(w, http.StatusOK, updated)
}

func hasRequiredDDNSCreds(provider string, creds map[string]string) bool {
	switch provider {
	case "cloudflare":
		return creds["api_token"] != ""
	case "alidns":
		return creds["access_key_id"] != "" && creds["access_key_secret"] != ""
	case "dnspod":
		return creds["login_token"] != ""
	case "porkbun":
		return creds["api_key"] != "" && creds["secret_api_key"] != ""
	case "desec":
		return creds["api_token"] != ""
	default:
		return false
	}
}

func (s *Server) syncNodeDDNSHandler(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	node, changed, err := s.syncNodeDDNS(r.Context(), id, true)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	s.WS.merge(&node)
	reply(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"changed": changed,
		"node":    node,
	})
}

func ddnsSettingsChanged(cur, orig model.NodeDDNSConfig) bool {
	if cur.Mode != orig.Mode || cur.IPFamily != orig.IPFamily || cur.RecordDomain != orig.RecordDomain || cur.DNSProvider != orig.DNSProvider {
		return true
	}
	if orig.Enabled != cur.Enabled {
		return true
	}
	if (cur.CertID == nil) != (orig.CertID == nil) || (cur.CertID != nil && orig.CertID != nil && *cur.CertID != *orig.CertID) {
		return true
	}
	return false
}

func (s *Server) persistDDNSOutcome(nodeID int64, epoch uint64, orig model.NodeDDNSConfig, desiredHost string, outcome model.NodeDDNSConfig) (updated model.Node, hostUpdated bool, deps []model.Inbound, applied bool, err error) {
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		return model.Node{}, false, nil, false, nil
	}
	cur, err := s.store.GetNode(nodeID)
	if err != nil {
		return model.Node{}, false, nil, false, err
	}
	if cur.DDNS == nil || ddnsSettingsChanged(*cur.DDNS, orig) || cur.DDNS.Revision != orig.Revision || cur.DDNS.LastCheckedAt != orig.LastCheckedAt {
		return cur, false, nil, false, nil
	}
	next := *cur.DDNS
	next.LastIPv4, next.LastIPv6 = outcome.LastIPv4, outcome.LastIPv6
	next.VerifiedIPv4, next.VerifiedIPv6 = outcome.VerifiedIPv4, outcome.VerifiedIPv6
	next.LastCheckedAt, next.LastUpdatedAt, next.LastError = outcome.LastCheckedAt, outcome.LastUpdatedAt, outcome.LastError
	hostUpdated = desiredHost != "" && desiredHost != cur.Host
	if err := s.store.SaveDDNSOutcome(nodeID, &next, desiredHost); err != nil {
		return cur, false, nil, false, err
	}
	if hostUpdated {
		deps, _ = s.store.SourceDependents(nodeID, 0)
		if detourEntries, derr := s.store.DetourEntriesForNode(nodeID); derr == nil {
			deps = append(deps, detourEntries...)
		}
		if cur.NodeRole == "relay" {
			if filtered, ferr := s.store.SourceFilteredInbounds(); ferr == nil {
				deps = append(deps, filtered...)
			}
		}
	}
	updated, err = s.store.GetNode(nodeID)
	return updated, hostUpdated, deps, true, err
}

func (s *Server) syncNodeDDNS(parent context.Context, nodeID int64, force bool) (model.Node, bool, error) {
	release, err := s.ddnsSyncOps.acquire(parent, nodeID)
	if err != nil {
		return model.Node{}, false, errors.New("DDNS sync already in progress for this node")
	}
	defer release()

	epoch := s.restoreEpoch.Load()
	n, err := s.store.GetNode(nodeID)
	if err != nil {
		return model.Node{}, false, err
	}
	if n.DDNS == nil || (!force && !n.DDNS.Enabled) {
		return n, false, nil
	}
	online, supported := s.WS.ipDetectSupport(nodeID)
	if !online {
		return n, false, errors.New("node is offline")
	}
	if !supported {
		return n, false, errors.New("Agent upgrade required for dynamic IP detection")
	}

	orig := *n.DDNS
	cfg := orig
	if cfg.IPFamily == "" {
		cfg.IPFamily = "ipv4"
	}
	if cfg.Mode == "" {
		cfg.Mode = "host_only"
	}

	cmdCtx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	ack, err := s.WS.SendCommand(cmdCtx, nodeID, p.DetectPublicIP, p.DetectPublicIPPayload{
		Family:    cfg.IPFamily,
		TimeoutMs: 5000,
	})
	nowUnix := time.Now().Unix()
	cfg.LastCheckedAt = nowUnix
	if err != nil {
		cfg.LastError = err.Error()
		_, _, _, applied, _ := s.persistDDNSOutcome(nodeID, epoch, orig, "", cfg)
		if applied && !force {
			s.notifyDDNSError(n, cfg.LastError)
		}
		return n, false, err
	}
	var resp p.DetectPublicIPAckPayload
	if err := json.Unmarshal(ack.Payload, &resp); err != nil {
		cfg.LastError = "invalid IP detect response"
		_, _, _, applied, _ := s.persistDDNSOutcome(nodeID, epoch, orig, "", cfg)
		if applied && !force {
			s.notifyDDNSError(n, cfg.LastError)
		}
		return n, false, errors.New(cfg.LastError)
	}
	if !resp.OK {
		cfg.LastError = resp.Error
		_, _, _, applied, _ := s.persistDDNSOutcome(nodeID, epoch, orig, "", cfg)
		if applied && !force {
			s.notifyDDNSError(n, cfg.LastError)
		}
		return n, false, errors.New(resp.Error)
	}

	oldV4, oldV6 := cfg.LastIPv4, cfg.LastIPv6
	ipChanged := (resp.IPv4 != "" && resp.IPv4 != cfg.LastIPv4) || (resp.IPv6 != "" && resp.IPv6 != cfg.LastIPv6)
	dnsUpdated := false
	v4Failed := false
	v6Failed := false
	var dnsErrs []string

	// 1) Update DNS records if configured; handle IPv4 and IPv6 independently so
	// a partial dual-stack failure still preserves whichever family succeeded.
	if cfg.Mode == "dns_record" || cfg.Mode == "both" {
		// Older configurations have no verified address. Write each family once
		// before trusting cached IPs, then retry only changed or failed records.
		writeV4 := (cfg.IPFamily == "ipv4" || cfg.IPFamily == "dual") && resp.IPv4 != "" && (force || !cfg.VerifiedIPv4 || oldV4 != resp.IPv4)
		writeV6 := (cfg.IPFamily == "ipv6" || cfg.IPFamily == "dual") && resp.IPv6 != "" && (force || !cfg.VerifiedIPv6 || oldV6 != resp.IPv6)
		if writeV4 || writeV6 {
			prov, creds, _, err := s.resolveDDNSCredentials(nodeID, &cfg, nil)
			if err != nil {
				cfg.LastError = err.Error()
				_, _, _, applied, _ := s.persistDDNSOutcome(nodeID, epoch, orig, "", cfg)
				if applied && !force {
					s.notifyDDNSError(n, err.Error())
				}
				return n, false, err
			}
			if prov == "" {
				prov = cfg.DNSProvider
			}
			ep := s.ddnsEndpoints()
			if writeV4 {
				if err := upsertDNSRecord(parent, s.ddnsClient, ep, prov, creds, cfg.RecordDomain, "A", resp.IPv4); err != nil {
					v4Failed = true
					cfg.VerifiedIPv4 = false
					dnsErrs = append(dnsErrs, "A: "+err.Error())
				} else {
					cfg.VerifiedIPv4 = true
					dnsUpdated = true
				}
			}
			if writeV6 {
				if err := upsertDNSRecord(parent, s.ddnsClient, ep, prov, creds, cfg.RecordDomain, "AAAA", resp.IPv6); err != nil {
					v6Failed = true
					cfg.VerifiedIPv6 = false
					dnsErrs = append(dnsErrs, "AAAA: "+err.Error())
				} else {
					cfg.VerifiedIPv6 = true
					dnsUpdated = true
				}
			}
		}
	}

	// 2) Compute desired node.Host if configured.
	var desiredHost string
	if cfg.Mode == "host_only" || cfg.Mode == "both" {
		desiredHost = resp.IPv4
		if cfg.IPFamily == "ipv6" || (desiredHost == "" && resp.IPv6 != "") {
			desiredHost = resp.IPv6
		}
		if cfg.Mode == "both" {
			if !dnsUpdated && (len(dnsErrs) > 0 || (!cfg.VerifiedIPv4 && !cfg.VerifiedIPv6)) {
				// Do not switch node.Host to a DNS record whose update completely failed.
				desiredHost = ""
			} else if cfg.RecordDomain != "" {
				desiredHost = cfg.RecordDomain
			}
		}
	}

	if resp.IPv4 != "" && !v4Failed {
		cfg.LastIPv4 = resp.IPv4
	}
	if resp.IPv6 != "" && !v6Failed {
		cfg.LastIPv6 = resp.IPv6
	}
	if len(dnsErrs) > 0 {
		cfg.LastError = strings.Join(dnsErrs, "; ")
		if dnsUpdated || (desiredHost != "" && desiredHost != n.Host) {
			cfg.LastUpdatedAt = nowUnix
		}
		updated, hostUpdated, deps, applied, persistErr := s.persistDDNSOutcome(nodeID, epoch, orig, desiredHost, cfg)
		if len(deps) > 0 {
			s.syncEntries(deps)
		}
		if persistErr != nil {
			return n, hostUpdated, persistErr
		}
		if applied && !force {
			s.notifyDDNSError(n, cfg.LastError)
		}
		return updated, dnsUpdated || hostUpdated, errors.New(cfg.LastError)
	}

	cfg.LastError = ""
	if ipChanged || (desiredHost != "" && desiredHost != n.Host) || dnsUpdated {
		cfg.LastUpdatedAt = nowUnix
	}
	updated, hostUpdated, deps, applied, err := s.persistDDNSOutcome(nodeID, epoch, orig, desiredHost, cfg)
	if len(deps) > 0 {
		s.syncEntries(deps)
	}
	if err != nil {
		return n, hostUpdated, err
	}
	if !applied {
		return updated, false, nil
	}
	if ipChanged {
		s.notifyDDNSChange(updated, oldV4, oldV6, cfg.LastIPv4, cfg.LastIPv6)
	}
	return updated, ipChanged || hostUpdated || dnsUpdated, nil
}

func (s *Server) notifyDDNSChange(n model.Node, oldV4, oldV6, newV4, newV6 string) <-chan bool {
	changedV4 := newV4 != "" && newV4 != oldV4
	changedV6 := newV6 != "" && newV6 != oldV6
	if !changedV4 && !changedV6 {
		ch := make(chan bool)
		close(ch)
		return ch
	}
	recordDomain := ""
	if n.DDNS != nil && n.DDNS.RecordDomain != "" && (n.DDNS.Mode == "dns_record" || n.DDNS.Mode == "both") {
		recordDomain = n.DDNS.RecordDomain
	}
	return s.notifyRendered("ddns_change", fmt.Sprintf("node:%d", n.ID), func(settings model.SystemSettings, now time.Time) notify.Message {
		return notify.BuildDDNSChange(n.ID, n.Name, oldV4, newV4, oldV6, newV6, recordDomain, settings.HubPublicURL, now)
	}, time.Minute)
}

func (s *Server) notifyDDNSError(n model.Node, reason string) <-chan bool {
	recordDomain, provider := "", ""
	if n.DDNS != nil {
		recordDomain = n.DDNS.RecordDomain
		provider = n.DDNS.DNSProvider
	}
	return s.notifyRendered("ddns_error", fmt.Sprintf("node:%d", n.ID), func(settings model.SystemSettings, now time.Time) notify.Message {
		return notify.BuildDDNSError(n.ID, n.Name, recordDomain, provider, reason, settings.HubPublicURL, now)
	}, -1)
}

func (s *Server) syncDueDDNS(ctx context.Context, now time.Time) error {
	nodes, err := s.store.ListNodes()
	if err != nil {
		return err
	}
	var group errgroup.Group
	group.SetLimit(4)
	for _, item := range nodes {
		if ctx.Err() != nil {
			break
		}
		n := item
		if !n.Enabled || n.DDNS == nil || !n.DDNS.Enabled {
			continue
		}
		interval := n.DDNS.IntervalMinutes
		if interval < 1 {
			interval = 5
		}
		if n.DDNS.LastCheckedAt > 0 && now.Unix()-n.DDNS.LastCheckedAt < int64(interval*60) {
			continue
		}
		online, sup := s.WS.ipDetectSupport(n.ID)
		if !online || !sup {
			continue
		}
		group.Go(func() error {
			if _, changed, err := s.syncNodeDDNS(ctx, n.ID, false); err != nil {
				log.Printf("ddns sync node %d: %v", n.ID, err)
			} else if changed {
				log.Printf("ddns updated node %d (%s)", n.ID, n.Name)
			}
			return nil
		})
	}
	return group.Wait()
}
