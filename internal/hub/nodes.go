package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
)

// Decode only administrator-editable fields. Runtime state and credentials are server-owned.
type nodePatch struct {
	Provider       *string                       `json:"provider"`
	Country        *string                       `json:"country"`
	City           *string                       `json:"city"`
	Datacenter     *string                       `json:"datacenter"`
	Plan           *string                       `json:"plan"`
	UploadMbps     *float64                      `json:"upload_mbps"`
	DownloadMbps   *float64                      `json:"download_mbps"`
	NodeRole       *string                       `json:"node_role"`
	AccessMode     *string                       `json:"access_mode"`
	MonitorOnly    *bool                         `json:"monitor_only"`
	Routing        json.RawMessage               `json:"routing"`
	Name           *string                       `json:"name"`
	Host           *string                       `json:"host"`
	Tags           *[]string                     `json:"tags"`
	Enabled        *bool                         `json:"enabled"`
	Limit          *int64                        `json:"traffic_limit"`
	Multiplier     *float64                      `json:"traffic_multiplier"`
	Reset          *int                          `json:"reset_day"`
	Expire         json.RawMessage               `json:"expire_at"`
	AlertMute      json.RawMessage               `json:"alert_mute"`
	Remark         *string                       `json:"remark"`
	Initialization *model.NodeInitializationSpec `json:"initialization"`
}

func (in nodePatch) apply(w http.ResponseWriter, n *model.Node) (ok, routingEdited bool) {
	return in.applyWithContext(w, n, n.Host, false)
}

func (in nodePatch) applyWithContext(w http.ResponseWriter, n *model.Node, originalHost string, isCreate bool) (ok, routingEdited bool) {
	if in.Provider != nil {
		n.Provider = strings.TrimSpace(*in.Provider)
	}
	if in.Country != nil {
		n.Country = strings.TrimSpace(*in.Country)
	}
	if in.City != nil {
		n.City = strings.TrimSpace(*in.City)
	}
	if in.Datacenter != nil {
		n.Datacenter = strings.TrimSpace(*in.Datacenter)
	}
	if in.Plan != nil {
		n.Plan = strings.TrimSpace(*in.Plan)
	}
	if in.UploadMbps != nil {
		v := *in.UploadMbps
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			fail(w, 400, "invalid upload bandwidth")
			return false, false
		}
		n.UploadMbps = v
	}
	if in.DownloadMbps != nil {
		v := *in.DownloadMbps
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			fail(w, 400, "invalid download bandwidth")
			return false, false
		}
		n.DownloadMbps = v
	}
	if in.NodeRole != nil {
		n.NodeRole = *in.NodeRole
	}
	if in.AccessMode != nil {
		n.AccessMode = *in.AccessMode
	}
	if in.MonitorOnly != nil {
		n.MonitorOnly = *in.MonitorOnly
	}
	if in.Routing != nil {
		var routing *model.NodeRouting
		if err := json.Unmarshal(in.Routing, &routing); err != nil {
			fail(w, 400, "invalid routing")
			return false, false
		}
		if err := validateRouting(routing); err != nil {
			fail(w, 400, err.Error())
			return false, false
		}
		n.Routing = routing
	}
	if err := n.ValidateAccess(); err != nil {
		fail(w, 400, err.Error())
		return false, false
	}
	if in.Name != nil {
		n.Name = strings.TrimSpace(*in.Name)
	}
	if in.Host != nil {
		rawHost := *in.Host
		// Preserve an unchanged legacy invalid host when editing unrelated fields,
		// but strictly validate on create or whenever the host value changes.
		if isCreate || rawHost != originalHost {
			norm, err := model.NormalizeConnectHost(rawHost)
			if err != nil {
				fail(w, 400, err.Error())
				return false, false
			}
			n.Host = norm
		}
	}
	if in.Tags != nil {
		n.Tags = model.NormalizeTags(*in.Tags)
	}
	if in.Enabled != nil {
		n.Enabled = *in.Enabled
	}
	if in.Limit != nil {
		n.TrafficLimit = *in.Limit
	}
	if in.Multiplier != nil {
		v := *in.Multiplier
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			fail(w, 400, "invalid traffic multiplier")
			return false, false
		}
		if v == 0 {
			v = 1
		}
		n.TrafficMultiplier = v
	}
	if in.Reset != nil {
		n.ResetDay = *in.Reset
	}
	if in.Expire != nil {
		if json.Unmarshal(in.Expire, &n.ExpireAt) != nil {
			fail(w, 400, "invalid expiration date")
			return false, false
		}
	}
	if in.AlertMute != nil {
		var mute *model.NodeAlertMute
		if err := json.Unmarshal(in.AlertMute, &mute); err != nil {
			fail(w, 400, "invalid alert_mute")
			return false, false
		}
		normalized, err := model.NormalizeNodeAlertMute(mute)
		if err != nil {
			fail(w, 400, err.Error())
			return false, false
		}
		n.AlertMute = normalized
	}
	if in.Remark != nil {
		n.Remark = *in.Remark
	}
	if n.Name == "" || n.TrafficLimit < 0 || math.IsNaN(n.TrafficMultiplier) || math.IsInf(n.TrafficMultiplier, 0) || n.TrafficMultiplier < 0 || n.ResetDay < 0 || n.ResetDay > 31 {
		fail(w, 400, "invalid node configuration")
		return false, false
	}
	n.TrafficMultiplier = model.EffectiveTrafficMultiplier(n.TrafficMultiplier)
	return true, in.Routing != nil
}

func relayRoleIP(n model.Node) string {
	if !n.Enabled || n.NodeRole != "relay" {
		return ""
	}
	if ip := publicRelayIP(n.Host); ip.IsValid() {
		return ip.String()
	}
	return ""
}

func (s *Server) nodes(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		ns, e := s.store.ListNodes()
		if e == nil {
			s.enrichNodes(ns)
		}
		result(w, ns, e)
		return
	}
	n := model.Node{Enabled: true, TrafficMultiplier: 1, ResetDay: 1}
	var patch nodePatch
	if !body(w, r, &patch) {
		return
	}
	if ok, _ := patch.applyWithContext(w, &n, "", true); !ok {
		return
	}
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(idemKey) > 128 {
		fail(w, 400, "invalid Idempotency-Key")
		return
	}
	if patch.Initialization != nil {
		if err := validateInitSpec(n, patch.Initialization); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	reqHash, err := hashNodeCreateRequest(n, patch.Initialization)
	if err != nil {
		result(w, nil, err)
		return
	}
	actor, _ := r.Context().Value(adminKey{}).(model.Admin)
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	if patch.Initialization != nil && patch.Initialization.SourceRevision != "" {
		if err := s.verifyNodeSourceRevision(patch.Initialization); err != nil {
			failCode(w, http.StatusConflict, "source_changed", err.Error())
			return
		}
	}
	var filtered []model.Inbound
	if relayRoleIP(n) != "" {
		var err error
		filtered, err = s.store.SourceFilteredInbounds()
		if err != nil {
			result(w, nil, err)
			return
		}
	}
	created, deduped, e := s.store.CreateNodeIdempotent(actor.ID, idemKey, reqHash, n, patch.Initialization)
	if errors.Is(e, db.ErrNodeIdempotencyConflict) {
		failCode(w, http.StatusConflict, "idempotency_conflict", e.Error())
		return
	}
	if errors.Is(e, db.ErrNodeIdempotencyDeleted) {
		failCode(w, http.StatusConflict, "original_host_deleted", e.Error())
		return
	}
	if e != nil {
		result(w, nil, e)
		return
	}
	if !deduped {
		s.syncEntries(filtered)
	}
	if !created.AlertMute.Active(time.Now().Unix()) {
		created.AlertMute = nil
	}
	reply(w, 201, created)
}

func hashNodeCreateRequest(n model.Node, initSpec *model.NodeInitializationSpec) (string, error) {
	payload := struct {
		Node model.Node                    `json:"node"`
		Init *model.NodeInitializationSpec `json:"init,omitempty"`
	}{Node: n, Init: initSpec}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func validateInitSpec(n model.Node, spec *model.NodeInitializationSpec) error {
	if spec == nil {
		return nil
	}
	spec.Mode = strings.TrimSpace(spec.Mode)
	switch spec.Mode {
	case "", "agent_only":
		spec.Mode = "agent_only"
		return nil
	case "kernels", "blueprint", "template", "clone":
	default:
		return fmt.Errorf("invalid initialization mode %q", spec.Mode)
	}
	if n.MonitorOnly {
		return errors.New("monitor-only host only supports agent-only initialization")
	}
	if spec.Mode == "blueprint" && strings.TrimSpace(spec.BlueprintID) == "" {
		return errors.New("blueprint_id is required for blueprint initialization")
	}
	if spec.Mode == "template" && spec.TemplateID <= 0 {
		return errors.New("template_id is required for template initialization")
	}
	if spec.Mode == "clone" && spec.SourceNodeID <= 0 {
		return errors.New("source_node_id is required for clone initialization")
	}
	return nil
}
func (s *Server) node(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var patch nodePatch
	if r.Method == http.MethodPut && !body(w, r, &patch) {
		return
	}
	if r.Method == http.MethodGet {
		s.restoreMu.RLock()
		node, err := s.store.GetNode(id)
		if err == nil {
			s.enrichNode(&node)
		}
		s.restoreMu.RUnlock()
		result(w, node, err)
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	var entries []model.Inbound
	operational := patch.NodeRole != nil || patch.AccessMode != nil || patch.Routing != nil || patch.Host != nil ||
		patch.Tags != nil || patch.Enabled != nil || patch.Limit != nil || patch.Expire != nil
	if operational || r.Method == "DELETE" {
		var err error
		entries, err = s.store.DetourEntriesForNode(id)
		if err != nil {
			result(w, nil, err)
			return
		}
		exits, err := s.store.DetourExitsForNode(id)
		if err != nil {
			result(w, nil, err)
			return
		}
		entries = append(entries, exits...)
	}
	n, e := s.store.GetNode(id)
	if e != nil {
		result(w, nil, e)
		return
	}
	force := r.URL.Query().Get("force") == "1" || r.URL.Query().Get("force") == "true"
	// A node that has never connected, or already confirmed suspension, can
	// be removed immediately. Keep the token for every outstanding stop.
	canRemove := !s.WS.online(id) && (n.LastSeenAt == nil || (!n.Enabled && n.PendingAction == "" && n.StopConfirmed))
	old := n
	var routingEdited bool
	if r.Method == "PUT" {
		var valid bool
		if valid, routingEdited = patch.applyWithContext(w, &n, old.Host, false); !valid {
			return
		}
	} else if r.Method == "DELETE" {
		n.Enabled = false
	}
	if r.Method == "PUT" && !operational {
		if err := s.store.UpdateNode(n); err != nil {
			result(w, nil, err)
			return
		}
		n, e = s.store.GetNode(id)
	} else if relayRoleIP(n) != relayRoleIP(old) {
		filtered, err := s.store.SourceFilteredInbounds()
		if err != nil {
			result(w, nil, err)
			return
		}
		entries = append(entries, filtered...)
	} else if n.Enabled != old.Enabled || publicRelayIP(n.Host) != publicRelayIP(old.Host) {
		filtered, err := s.store.SourceDependents(id, 0)
		if err != nil {
			result(w, nil, err)
			return
		}
		entries = append(entries, filtered...)
	}
	if r.Method == "DELETE" && (canRemove || force) {
		stopToken := ""
		if force && !canRemove {
			stopToken = n.Token
		}
		e := s.store.DeleteNodeWithPendingStop(id, stopToken)
		if e == nil {
			s.discardLinkTests(id)
			var retiredPeer *peer
			if stopToken != "" {
				s.WS.mu.Lock()
				if q := s.WS.peers[id]; q != nil {
					q.write.Lock()
					q.stopOnly.Store(true)
					q.write.Unlock()
					delete(s.WS.peers, id)
					s.WS.dropRetired(s.WS.retired[q.token])
					s.WS.retired[q.token] = q
					retiredPeer = q
				}
				s.WS.mu.Unlock()
			} else {
				s.WS.Disconnect(id)
			}
			s.clearOfflineAlert(id)
			s.WS.setLatency(id, model.NodeLatency{})
			s.WS.setRoute(id, model.NodeRoute{})
			s.WS.deleteUnlockProbe(id)
			s.syncEntries(entries)
			if retiredPeer != nil {
				s.beginNodeStop(n, retiredPeer)
			}
		}
		result(w, ok, e)
		return
	}
	if operational || r.Method == "DELETE" {
		if r.Method == "DELETE" {
			n.PendingAction = "delete"
		}
		if n.Enabled {
			n.PendingAction = ""
			n.StopConfirmed = false
		} else if n.PendingAction == "" && !n.StopConfirmed && (!canRemove || n.LastSeenAt != nil) {
			n.PendingAction = "disable"
		}
		if routingEdited {
			e = s.store.UpdateNodeWithRouting(n)
		} else {
			e = s.store.UpdateNode(n)
		}
		if e == nil {
			s.syncEntries(entries)
			if !n.Enabled || n.PendingAction != "" {
				_ = s.store.RevokeNodeEnrollments(id)
			}
			if n.PendingAction != "" {
				s.beginNodeStop(n, s.WS.currentPeer(id))
				s.clearOfflineAlert(id)
			} else if n.Enabled && (routingEdited || !old.Enabled || !slices.Equal(old.Tags, n.Tags) || nodeAvailable(old, time.Now()) != nodeAvailable(n, time.Now())) {
				if old.PendingAction != "" {
					s.WS.Disconnect(id)
				}
				s.syncNodeInbounds(id)
			}
			n, e = s.store.GetNode(id)
		}
	}
	if e == nil {
		if r.Method == http.MethodPut && n.IsAlertMuted("host_offline", time.Now().Unix()) {
			s.clearOfflineAlert(id)
		}
		s.enrichNode(&n)
	}
	if e == nil && r.Method == "DELETE" && n.PendingAction != "" {
		reply(w, http.StatusAccepted, n)
		return
	}
	result(w, n, e)
}

func (s *Server) nodeImpact(w http.ResponseWriter, r *http.Request) {
	var patch nodePatch
	if !body(w, r, &patch) {
		return
	}
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	old, err := s.store.GetNodeConfig(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	next := old
	if ok, _ := patch.apply(w, &next); !ok {
		return
	}
	ins, err := s.store.ListInboundsByNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	users, err := s.store.ListUsers()
	if err != nil {
		result(w, nil, err)
		return
	}
	relays, err := s.store.ListRelays()
	if err != nil {
		result(w, nil, err)
		return
	}
	dependent := map[int64]bool{}
	names, accounts, links := []string{}, []string{}, []string{}
	inherited := 0
	now := time.Now().Unix()
	for _, in := range ins {
		dependent[in.ID] = true
		if in.ShareHost == "" {
			inherited++
		}
		names = append(names, fmt.Sprintf("%s (%s/%d)", in.Name, in.Protocol, in.Port))
	}
	for _, u := range users {
		sources := model.UserEntitlementSources(u, u.Memberships, now)
		for _, in := range ins {
			if in.Enabled && (model.SourcesAllowInbound(u, sources, old, in) || model.SourcesAllowInbound(u, sources, next, in)) {
				accounts = append(accounts, u.Username)
				break
			}
		}
	}
	for _, relay := range relays {
		if dependent[relay.EntryInboundID] || relay.ExitInboundID != nil && dependent[*relay.ExitInboundID] || slices.ContainsFunc(relay.BackupExits, func(ref model.RelayExitRef) bool { return ref.ExitInboundID != nil && dependent[*ref.ExitInboundID] }) {
			links = append(links, relay.Name)
		}
	}
	reply(w, 200, map[string]any{"inbounds": names, "users": accounts, "relays": links, "inherited": inherited, "independent": len(ins) - inherited})
}

func (s *Server) syncNodeInbounds(id int64) {
	if ins, err := s.store.ListInboundsByNode(id); err == nil {
		s.syncEntries(ins)
	}
}
func (s *Server) reset(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	n, e := s.store.GetNode(id)
	if e != nil {
		result(w, nil, e)
		return
	}
	if n.PendingAction != "" || !n.Enabled && canConnect(n) {
		fail(w, http.StatusConflict, "wait for the Agent to confirm shutdown before rotating its token")
		return
	}
	_, e = s.store.ResetToken(id)
	if e != nil {
		result(w, nil, e)
		return
	}
	_ = s.store.RevokeNodeEnrollments(id)
	s.WS.Disconnect(id)
	s.syncDependentRelaysAsync(id, s.restoreEpoch.Load())
	n, e = s.store.GetNode(id)
	s.WS.merge(&n)
	result(w, n, e)
}

var hostPattern = regexp.MustCompile(`^[a-zA-Z0-9.\[\]:-]+$`)

func (s *Server) install(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	n, e := s.store.GetNode(id)
	if e != nil {
		result(w, nil, e)
		return
	}
	settings, e := s.store.GetAll()
	if e != nil {
		result(w, nil, e)
		return
	}
	url, valid := s.publicURL(w, r, settings)
	if !valid {
		return
	}
	binURL := url
	if strings.ContainsAny(binURL, "[]") {
		binURL = shellQuote(binURL)
	}
	args := "agent --hub-url " + binURL + " --node-token " + n.Token
	compose := fmt.Sprintf(`services:
  agent:
    image: ghcr.io/amilokane/orbishub-agent:latest
    restart: unless-stopped
    network_mode: host
    cap_add:
      - NET_RAW
      - NET_BIND_SERVICE
    environment:
      ORBISHUB_HUB_URL: %q
      ORBISHUB_NODE_TOKEN: %q
      ORBISHUB_DATA_DIR: /agent-data
      ORBISHUB_HOST_NETWORK: "1"
    volumes:
      - agent-data:/agent-data
volumes:
  agent-data:
`, url, n.Token)
	systemdCmd := "curl -fsSLg " + shellQuote(url+"/install/agent.sh") + " | sudo bash -s -- --hub-url " + shellQuote(url) + " --node-token " + shellQuote(n.Token)
	if settings.GitHubProxy != "" && model.ValidGitHubProxy(settings.GitHubProxy) {
		systemdCmd += " --github-proxy " + shellQuote(settings.GitHubProxy)
	}
	dockerRunCmd := fmt.Sprintf(
		"docker run -d --name orbishub-agent --restart unless-stopped --network host -e ORBISHUB_HOST_NETWORK=1 --cap-add NET_RAW --cap-add NET_BIND_SERVICE -e ORBISHUB_HUB_URL=%s -e ORBISHUB_NODE_TOKEN=%s -v orbishub-agent-data:/agent-data ghcr.io/amilokane/orbishub-agent:latest",
		shellQuote(url), shellQuote(n.Token),
	)
	dockerManagedCmd := "curl -fsSLg " + shellQuote(url+"/install/agent-docker.sh") + " | sudo bash -s -- " + shellQuote(url) + " " + shellQuote(n.Token)
	reply(w, 200, model.InstallInfo{DockerManagedCmd: dockerManagedCmd, HubURL: url, NodeToken: n.Token, BinaryCmd: "orbishub " + args, SystemdCmd: systemdCmd, DockerRunCmd: dockerRunCmd, DockerCompose: compose})
}

var publicURLPattern = regexp.MustCompile(`^https?://[a-zA-Z0-9.\[\]:-]+(/[a-zA-Z0-9._~%/-]*)?$`)

var segment = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

func validateSubPath(path string) error {
	for _, part := range strings.Split(path, "/") {
		switch strings.ToLower(part) {
		case "api", "ws", "assets", "install", "healthz", "login", "nodes", "hosts", "inbounds", "certificates", "users", "templates", "settings", ".well-known", ".", "..":
			return fmt.Errorf("reserved subscription path")
		}
		if !segment.MatchString(part) {
			return fmt.Errorf("invalid subscription path")
		}
	}
	return nil
}

func sanitizeSettings(m model.SystemSettings) model.SystemSettings {
	m.BackupPassphraseBase64 = true
	m.Telegram.BotTokenConfigured = strings.TrimSpace(m.Telegram.BotToken) != ""
	m.Telegram.BotToken = ""
	m.Webhook.SecretConfigured = strings.TrimSpace(m.Webhook.Secret) != ""
	m.Webhook.Secret = ""
	m.Bark.DeviceKeyConfigured = strings.TrimSpace(m.Bark.DeviceKey) != ""
	m.Bark.DeviceKey = ""
	m.BackupSchedule.PassphraseConfigured = strings.TrimSpace(m.BackupSchedule.Passphrase) != ""
	m.BackupSchedule.Passphrase = ""
	m.BackupSchedule.WebDAVPasswordConfigured = strings.TrimSpace(m.BackupSchedule.WebDAVPassword) != ""
	m.BackupSchedule.WebDAVPassword = ""
	return m
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	if r.Method == "GET" {
		m, e := s.cachedSettings()
		if e == nil {
			m = sanitizeSettings(m)
		}
		result(w, m, e)
		return
	}
	// Omitted fields retain their current values, including a zero retention period.
	var in struct {
		SubPath                  *string         `json:"sub_path"`
		HubPublicURL             *string         `json:"hub_public_url"`
		GitHubProxy              *string         `json:"github_proxy"`
		DefaultTheme             *string         `json:"default_theme"`
		SubAutoRegionGroups      *bool           `json:"sub_auto_region_groups"`
		UnlockProbeScheduleHours *int            `json:"unlock_probe_schedule_hours"`
		PortalAnnouncement       *string         `json:"portal_announcement"`
		PortalAllowTokenReset    *bool           `json:"portal_allow_token_reset"`
		FeatureTGRiderBind       *bool           `json:"feature_tg_rider_bind"`
		FeaturePortal            *bool           `json:"feature_portal"`
		TrafficRetentionDays     json.RawMessage `json:"traffic_retention_days"`
		LatencyTargets           json.RawMessage `json:"latency_targets"`
		Telegram                 json.RawMessage `json:"telegram"`
		Webhook                  json.RawMessage `json:"webhook"`
		Bark                     json.RawMessage `json:"bark"`
		BackupSchedule           json.RawMessage `json:"backup_schedule"`
	}
	if !body(w, r, &in) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	m, e := s.store.GetAll()
	if e != nil {
		result(w, nil, e)
		return
	}
	if in.SubPath != nil {
		m.SubPath = strings.Trim(*in.SubPath, "/")
		if err := validateSubPath(m.SubPath); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	if in.HubPublicURL != nil {
		m.HubPublicURL = *in.HubPublicURL
		// This URL is interpolated into copyable shell and compose commands.
		if !validPublicURL(m.HubPublicURL) {
			fail(w, 400, "invalid public URL")
			return
		}
	}
	if in.GitHubProxy != nil {
		if !model.ValidGitHubProxy(*in.GitHubProxy) {
			fail(w, 400, "GitHub proxy must be an HTTPS base URL without credentials, query or fragment")
			return
		}
		m.GitHubProxy = *in.GitHubProxy
	}
	if in.TrafficRetentionDays != nil {
		if string(in.TrafficRetentionDays) == "null" || json.Unmarshal(in.TrafficRetentionDays, &m.TrafficRetentionDays) != nil || m.TrafficRetentionDays < 0 {
			fail(w, 400, "invalid retention period")
			return
		}
	}
	if in.DefaultTheme != nil {
		m.DefaultTheme = *in.DefaultTheme
		switch m.DefaultTheme {
		case "light", "dark", "system":
		default:
			fail(w, 400, "invalid theme")
			return
		}
	}
	if in.SubAutoRegionGroups != nil {
		m.SubAutoRegionGroups = *in.SubAutoRegionGroups
	}
	if in.UnlockProbeScheduleHours != nil {
		if *in.UnlockProbeScheduleHours < 0 || *in.UnlockProbeScheduleHours > 168 {
			fail(w, 400, "unlock_probe_schedule_hours must be 0..168")
			return
		}
		m.UnlockProbeScheduleHours = *in.UnlockProbeScheduleHours
	}
	if in.PortalAnnouncement != nil {
		if utf8.RuneCountInString(*in.PortalAnnouncement) > 2000 {
			fail(w, 400, "portal announcement exceeds 2000 characters")
			return
		}
		m.PortalAnnouncement = strings.TrimSpace(*in.PortalAnnouncement)
	}
	if in.PortalAllowTokenReset != nil {
		m.PortalAllowTokenReset = *in.PortalAllowTokenReset
	}
	if in.FeatureTGRiderBind != nil {
		m.FeatureTGRiderBind = *in.FeatureTGRiderBind
	}
	if in.FeaturePortal != nil {
		m.FeaturePortal = *in.FeaturePortal
	}
	if in.Webhook != nil {
		existingSecret := m.Webhook.Secret
		if string(in.Webhook) == "null" || json.Unmarshal(in.Webhook, &m.Webhook) != nil {
			fail(w, 400, "invalid webhook configuration")
			return
		}
		if strings.TrimSpace(m.Webhook.Secret) == "" {
			m.Webhook.Secret = existingSecret
		}
		m.Webhook.SecretConfigured = false
		if err := m.Webhook.Validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if s.notificationClient == nil {
			if err := notify.ValidatePublicURL(m.Webhook.URL, "Webhook"); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
	}
	if in.Bark != nil {
		existingKey := m.Bark.DeviceKey
		if string(in.Bark) == "null" || json.Unmarshal(in.Bark, &m.Bark) != nil {
			fail(w, 400, "invalid Bark configuration")
			return
		}
		if strings.TrimSpace(m.Bark.DeviceKey) == "" {
			m.Bark.DeviceKey = existingKey
		}
		m.Bark.DeviceKeyConfigured = false
		if err := m.Bark.Validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if s.notificationClient == nil {
			if err := notify.ValidatePublicURL(m.Bark.URL, "Bark"); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
	}
	if in.BackupSchedule != nil {
		previousSchedule := m.BackupSchedule
		var clearFlags struct {
			ClearPassphrase     bool `json:"clear_passphrase"`
			ClearWebDAVPassword bool `json:"clear_webdav_password"`
		}
		_ = json.Unmarshal(in.BackupSchedule, &clearFlags)
		if string(in.BackupSchedule) == "null" || json.Unmarshal(in.BackupSchedule, &m.BackupSchedule) != nil {
			fail(w, 400, "invalid backup schedule configuration")
			return
		}
		if clearFlags.ClearPassphrase {
			m.BackupSchedule.Passphrase = ""
		} else if trimmed := strings.TrimSpace(m.BackupSchedule.Passphrase); trimmed == "" {
			m.BackupSchedule.Passphrase = previousSchedule.Passphrase
		} else {
			m.BackupSchedule.Passphrase = trimmed
		}
		if clearFlags.ClearWebDAVPassword {
			m.BackupSchedule.WebDAVPassword = ""
		} else if strings.TrimSpace(m.BackupSchedule.WebDAVPassword) == "" {
			m.BackupSchedule.WebDAVPassword = previousSchedule.WebDAVPassword
		}
		m.BackupSchedule.PassphraseConfigured = false
		m.BackupSchedule.WebDAVPasswordConfigured = false
		schedule := &m.BackupSchedule
		schedule.BackupRunState = previousSchedule.BackupRunState
		if schedule.TargetLocal != previousSchedule.TargetLocal || schedule.TargetTelegram != previousSchedule.TargetTelegram || schedule.TargetWebDAV != previousSchedule.TargetWebDAV || schedule.WebDAVURL != previousSchedule.WebDAVURL {
			schedule.BackupRunState = model.BackupRunState{}
		}
		if m.BackupSchedule.Interval == "" {
			m.BackupSchedule.Interval = "daily"
		}
		if m.BackupSchedule.Retention == 0 {
			m.BackupSchedule.Retention = 7
		}
		if err := m.BackupSchedule.Validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if s.notificationClient == nil {
			if err := notify.ValidatePublicURL(m.BackupSchedule.WebDAVURL, "WebDAV"); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
	}
	changed := make(map[int64]model.NodeLatency)
	var toProbe []int64
	if in.Telegram != nil {
		existingToken := m.Telegram.BotToken
		if string(in.Telegram) == "null" || json.Unmarshal(in.Telegram, &m.Telegram) != nil {
			fail(w, 400, "invalid telegram configuration")
			return
		}
		if strings.TrimSpace(m.Telegram.BotToken) == "" {
			m.Telegram.BotToken = existingToken
		}
		m.Telegram.BotTokenConfigured = false
		if err := m.Telegram.Validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if s.notificationClient == nil {
			if err := notify.ValidatePublicAPIBase(m.Telegram.APIBase); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
	}
	if in.LatencyTargets != nil {
		var targets []model.LatencyTarget
		if json.Unmarshal(in.LatencyTargets, &targets) != nil || targets == nil {
			fail(w, 400, "latency_targets must be an array")
			return
		}
		if err := validateLatencyTargets(targets); err != nil {
			fail(w, 400, err.Error())
			return
		}
		// Serialize selection changes with the final check of in-flight probes.
		s.gate.Lock()
		defer s.gate.Unlock()
		if !slices.Equal(m.LatencyTargets, targets) {
			nodes, err := s.store.ListNodes()
			if err != nil {
				result(w, nil, err)
				return
			}
			for _, n := range nodes {
				previous := resolveNodeTargets(m.LatencyTargets, n)
				current := resolveNodeTargets(targets, n)
				if slices.Equal(previous, current) {
					continue
				}
				changed[n.ID] = s.retainedLatency(n.ID, current)
				if len(current) != 0 && n.Enabled && s.WS.online(n.ID) {
					toProbe = append(toProbe, n.ID)
				}
			}
		}
		m.LatencyTargets = targets
	}
	if e = s.store.SetManyWithProbeChanges(m, changed); e != nil {
		result(w, nil, e)
		return
	}
	s.setWebMount(m.HubPublicURL)
	s.setSubPath(m.SubPath)
	for id, latest := range changed {
		s.WS.setRoute(id, model.NodeRoute{})
		s.WS.setLatency(id, latest)
	}
	m, e = s.store.GetAll()
	if e == nil {
		s.setSettingsCache(m)
		m = sanitizeSettings(m)
	}
	result(w, m, e)
	for _, id := range toProbe {
		nodeID := id
		s.scheduleAutomaticProbes(nodeID)
	}
}
func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	d, e := s.store.DashboardCounts()
	if e == nil {
		d.Nodes, e = s.store.ListNodes()
	}
	if e != nil {
		result(w, nil, e)
		return
	}
	now := time.Now()
	expiringBy := now.Add(14 * 24 * time.Hour)
	s.enrichNodes(d.Nodes)
	d.NodesTotal = len(d.Nodes)
	onlineByID := make(map[int64]bool, len(d.Nodes))
	for i := range d.Nodes {
		n := &d.Nodes[i]
		onlineByID[n.ID] = n.Online
		if n.Enabled && n.ExpireAt != nil && n.ExpireAt.After(now) && !n.ExpireAt.After(expiringBy) {
			d.NodesExpiring++
		}
		if n.Online {
			d.NodesOnline++
		}
		d.TotalUpload += n.UploadUsed
		d.TotalDownload += n.DownloadUsed
		d.TotalUpRate += n.UpRate
		d.TotalDownRate += n.DownRate
		d.ActiveConnections += n.ActiveConnections
		d.ConnectionsUnavailable = d.ConnectionsUnavailable || n.Online && n.ConnectionsUnavailable
		// Strip secrets that are not used by the dashboard view.
		n.Token = ""
		if n.Routing != nil {
			if n.Routing.Unlock != nil {
				n.Routing.Unlock.Password = ""
				n.Routing.Unlock.WGPrivateKey = ""
			}
			for j := range n.Routing.ExtraUnlocks {
				n.Routing.ExtraUnlocks[j].Password = ""
				n.Routing.ExtraUnlocks[j].WGPrivateKey = ""
			}
		}
	}
	for i := range d.TopUsers {
		d.TopUsers[i].SubToken = ""
		d.TopUsers[i].Password = ""
		d.TopUsers[i].UUID = ""
	}
	d.RelaysTotal = len(d.Relays)
	for i := range d.Relays {
		rel := &d.Relays[i]
		rel.EntryOnline = onlineByID[rel.EntryNodeID]
		if rel.ExitType == "external" {
			rel.ExitOnline = rel.ExitExists
		} else if rel.ExitExists {
			rel.ExitOnline = onlineByID[rel.ExitNodeID]
		}
		if !rel.Enabled {
			continue
		}
		d.RelaysEnabled++
		switch {
		case !rel.EntryEnabled:
			rel.Issue = "entry_disabled"
		case !rel.EntryOnline:
			rel.Issue = "entry_offline"
		case !rel.ExitExists:
			rel.Issue = "exit_missing"
		case !rel.ExitEnabled:
			rel.Issue = "exit_disabled"
		case !rel.ExitOnline:
			rel.Issue = "exit_offline"
		default:
			rel.Healthy = true
		}
		if !rel.Healthy {
			d.RelaysBroken++
		}
	}
	d.RateSeries = s.WS.rateSnapshot(now.Unix())
	result(w, d, nil)
}

func (s *Server) publicURL(w http.ResponseWriter, r *http.Request, settings model.SystemSettings) (string, bool) {
	url := strings.TrimRight(settings.HubPublicURL, "/")
	if !validPublicURL(settings.HubPublicURL) {
		fail(w, 400, "invalid configured public URL")
		return "", false
	}
	if settings.HubPublicURL == "" {
		scheme, host := "http", r.Host
		if r.TLS != nil {
			scheme = "https"
		}
		if s.isTrustedProxyPeer(r) {
			if p := r.Header.Get("X-Forwarded-Proto"); p == "https" || p == "http" {
				scheme = p
			}
			if h := r.Header.Get("X-Forwarded-Host"); h != "" {
				host = h
			}
		}
		if !hostPattern.MatchString(host) {
			fail(w, 400, "invalid host")
			return "", false
		}
		url = scheme + "://" + host
	}
	return url, true
}
