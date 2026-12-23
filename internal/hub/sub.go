package hub

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/sub"
)

func prefersHTML(accept string) bool {
	html, other := -1.0, 0.0
	for _, part := range strings.Split(accept, ",") {
		typ, params, e := mime.ParseMediaType(part)
		if e != nil {
			continue
		}
		q := 1.0
		if raw, ok := params["q"]; ok {
			q, e = strconv.ParseFloat(raw, 64)
			if e != nil || q < 0 || q > 1 {
				continue
			}
		}
		switch typ {
		case "text/html":
			html = max(html, q)
		case "text/plain", "application/json", "text/yaml", "application/yaml", "text/*", "application/*", "*/*":
			other = max(other, q)
		}
	}
	return html > 0 && html >= other
}
func (s *Server) dynamicSubscription(w http.ResponseWriter, r *http.Request, webFS fs.FS) bool {
	if r.Method != "GET" || strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	last := strings.LastIndexByte(path, '/')
	if last < 0 || last == len(path)-1 {
		return false
	}
	dir, token := path[:last], path[last+1:]
	if dir != s.currentSubPath() {
		return false
	}
	if s.subLimiter != nil {
		if ok, retry := s.subLimiter.allow(s.subscriptionClientIP(r), time.Now()); !ok {
			writeRateLimited(w, retry)
			return true
		}
	}
	settings, e := s.cachedSettings()
	if e != nil {
		result(w, nil, e)
		return true
	}
	if dir != settings.SubPath {
		s.setSubPath(settings.SubPath)
		return false
	}
	q := r.URL.Query()
	w.Header().Add("Vary", "User-Agent, Accept")
	w.Header().Set("Cache-Control", "private, no-store")
	if prefersHTML(r.Header.Get("Accept")) && !q.Has("format") && q.Get("raw") != "1" && q.Get("download") != "1" {
		if webFS == nil {
			http.NotFound(w, r)
		} else {
			s.serveIndex(w, r, webFS)
		}
		return true
	}
	s.subscription(w, r, token, settings, false)
	return true
}
func (s *Server) publicSubscription(w http.ResponseWriter, r *http.Request) {
	if s.subLimiter != nil {
		if ok, retry := s.subLimiter.allow(s.subscriptionClientIP(r), time.Now()); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	settings, e := s.cachedSettings()
	if e != nil {
		result(w, nil, e)
		return
	}
	if !settings.FeaturePortal {
		fail(w, http.StatusForbidden, "rider portal is disabled")
		return
	}
	s.subscription(w, r, chi.URLParam(r, "token"), settings, true)
}
func (s *Server) endpoints(u model.User, now time.Time) ([]sub.Endpoint, error) {
	return s.endpointsWithMode(u, now, true)
}

func (s *Server) endpointsWithMode(u model.User, now time.Time, requireRuntimeUserGrant bool) ([]sub.Endpoint, error) {
	if model.UserEffectiveStatus(u, u.Memberships, now.Unix()) != model.MembershipStatusActive {
		return []sub.Endpoint{}, nil
	}
	ns, e := s.store.SubscriptionNodes()
	if e != nil {
		return nil, e
	}
	var ins []model.Inbound
	if requireRuntimeUserGrant {
		ins, e = s.store.SubscriptionInbounds()
		if e != nil {
			return nil, e
		}
		ins, e = s.filterInboundsByRuntimeAuth(u, ins)
		if e != nil {
			return nil, e
		}
	} else {
		// Dry-run policy preview simulates what the user will receive after saving
		// and syncing enabled non-failed inbounds (including dedicated relay entries
		// that currently have zero users).
		allIns, err := s.store.ListAllInbounds()
		if err != nil {
			return nil, err
		}
		for _, in := range allIns {
			if in.Enabled && !in.Isolated && in.PublishStatus != model.PublishStatusFailed {
				ins = append(ins, in)
			}
		}
	}
	exts, e := s.store.SubscriptionExternalNodesForUser(u, now.Unix())
	if e != nil {
		return nil, e
	}
	relays, e := s.store.SubscriptionRelays()
	if e != nil {
		return nil, e
	}
	var lookup *relayLookup
	for i, r := range relays {
		// ExportAll already filters single exits using the same active nodes,
		// enabled inbounds and the requesting user's policy.
		if r.Mode != "port_forward" || len(r.BackupExits) == 0 {
			continue
		}
		if lookup == nil {
			lookup = s.relayLookup()
			for _, n := range ns {
				lookup.nodes[n.ID] = n
			}
			for _, in := range ins {
				lookup.inbounds[in.ID] = in
			}
			for _, ext := range exts {
				lookup.external[ext.ID] = ext
			}
		}
		choice, err := lookup.selectForward(r)
		if err != nil {
			return nil, err
		}
		relays[i] = choice.relay
	}
	return sub.ExportAll(u, ns, ins, exts, relays, now)
}

var unsafeFilename = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func parseRemoteAddr(remote string) (netip.Addr, string) {
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return netip.Addr{}, host
	}
	addr = addr.Unmap()
	return addr, addr.String()
}

func (s *Server) isTrustedProxyAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	for _, p := range s.cfg.TrustedProxies {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func (s *Server) isTrustedProxyPeer(r *http.Request) bool {
	if !s.cfg.TrustProxy {
		return false
	}
	if len(s.cfg.TrustedProxies) == 0 {
		return true
	}
	addr, _ := parseRemoteAddr(r.RemoteAddr)
	return s.isTrustedProxyAddr(addr)
}

func (s *Server) subscriptionClientIP(r *http.Request) string {
	if s.isTrustedProxyPeer(r) {
		var forwarded []netip.Addr
		for _, line := range r.Header.Values("X-Forwarded-For") {
			for _, part := range strings.Split(line, ",") {
				if addr, err := netip.ParseAddr(strings.TrimSpace(part)); err == nil {
					forwarded = append(forwarded, addr.Unmap())
				}
			}
		}
		// Walk right-to-left: proxies append peer IPs to the right, whereas clients
		// can spoof arbitrary entries on the left.
		for i := len(forwarded) - 1; i >= 0; i-- {
			addr := forwarded[i]
			if len(s.cfg.TrustedProxies) > 0 && s.isTrustedProxyAddr(addr) {
				continue
			}
			return addr.String()
		}
		if addr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("X-Real-IP"))); err == nil {
			return addr.Unmap().String()
		}
	}
	_, host := parseRemoteAddr(r.RemoteAddr)
	return host
}

func (s *Server) recordSubPull(r *http.Request, u model.User, format string, count int) error {
	ua := r.UserAgent()
	if len(ua) > 256 {
		ua = ua[:256]
	}
	ua = strings.ToValidUTF8(ua, "")
	return s.store.RecordSubPull(model.SubPullLog{
		UserID: u.ID, ClientIP: s.subscriptionClientIP(r), UserAgent: ua,
		Format: format, EndpointCount: count, PulledAt: time.Now().Unix(),
	}, u.SubToken)
}

func (s *Server) subscription(w http.ResponseWriter, r *http.Request, token string, settings model.SystemSettings, portal bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	u, e := s.store.UserByToken(token)
	if e != nil {
		result(w, nil, e)
		return
	}
	now := time.Now()
	nowUnix := now.Unix()
	status := model.UserEffectiveStatus(u, u.Memberships, nowUnix)
	if !portal && status == "disabled" {
		fail(w, 403, "subscription disabled")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	relay := q.Get("relay")
	if err != nil || len(q["relay"]) > 1 || !utf8.ValidString(relay) || strings.ContainsFunc(relay, func(r rune) bool {
		return unicode.IsControl(r) || r == '\u2028' || r == '\u2029'
	}) {
		fail(w, 400, "invalid subscription query or relay name")
		return
	}
	relay = strings.TrimSpace(relay)
	if utf8.RuneCountInString(relay) > 128 {
		fail(w, 400, "relay name exceeds 128 characters")
		return
	}
	eps, e := s.endpoints(u, now)
	if e != nil {
		result(w, nil, e)
		return
	}
	if portal {
		base, ok := s.publicURL(w, r, settings)
		if !ok {
			return
		}
		link := base + "/" + settings.SubPath + "/" + u.SubToken
		params := url.Values{}
		if relay != "" {
			params.Set("relay", relay)
		}
		auto := link
		if len(params) > 0 {
			auto += "?" + params.Encode()
		}
		urls := map[string]string{"auto": auto}
		for _, f := range []string{"mihomo", "singbox", "egern", "surge", "loon", "uri", "base64"} {
			params.Set("format", f)
			urls[f] = link + "?" + params.Encode()
		}
		out := []map[string]any{}
		for _, ep := range eps {
			tags := ep.Node.Tags
			if tags == nil {
				tags = []string{}
			}
			uri := ep.URI() // A BYO exit can also be copied into a manually configured chain.
			ep = ep.WithRelay(relay)
			// Only managed endpoints have an Agent that can report availability.
			var online *bool
			if ep.Node.ID != 0 {
				v := s.WS.online(ep.Node.ID)
				online = &v
			}
			item := map[string]any{
				"name": ep.Name, "node_name": ep.Node.Name, "tags": tags, "kernel_type": ep.KernelType,
				"protocol": ep.Protocol, "transport": ep.Config.Transport, "security": ep.Config.Security,
				"online": online, "uri": uri, "source": ep.Source, "dialer_proxy": ep.DialerProxy,
				"node_role": ep.NodeRole, "access_mode": ep.AccessMode, "relay_required": ep.RelayRequired,
				"block_cn_inbound": ep.BlockCNInbound,
			}
			if ep.SubscriptionName != "" {
				item["subscription_name"] = ep.SubscriptionName
			}
			if ep.RelayRequired {
				item["snippets"] = ep.Snippets()
			}
			out = append(out, item)
		}
		dailyTraffic := s.userDailyTraffic7d(u.ID, now)
		infoUp, infoDown, infoTotal, infoExpire := model.UserSubscriptionUserinfo(u, u.Memberships, nowUnix)
		portalMemberships := make([]map[string]any, 0, len(u.Memberships))
		for _, m := range u.Memberships {
			if m.Status == model.MembershipStatusLeft {
				continue
			}
			unlimited, limit, used, up, down := m.EffectiveQuota(u)
			portalMemberships = append(portalMemberships, map[string]any{
				"id":              m.ID,
				"group_id":        m.GroupID,
				"group_name":      m.GroupName,
				"group_color":     m.GroupColor,
				"status":          model.MembershipEffectiveStatus(u, m, nowUnix),
				"quota_unlimited": unlimited,
				"traffic_limit":   limit,
				"traffic_used":    used,
				"upload_used":     up,
				"download_used":   down,
				"reset_day":       m.ResetDay,
				"expire_at":       m.ExpireAt,
				"grace_until":     m.GraceUntil,
			})
		}
		tgBindEnabled := settings.FeatureTGRiderBind
		tgBotReady := settings.Telegram.Enabled && strings.TrimSpace(settings.Telegram.BotToken) != ""
		var tgBinding map[string]any
		if b, bErr := s.store.GetRiderBinding(u.ID, "telegram"); bErr == nil {
			tgBinding = map[string]any{
				"external_handle":    b.ExternalHandle,
				"notify_expiry":      b.NotifyExpiry,
				"notify_quota":       b.NotifyQuota,
				"notify_maintenance": b.NotifyMaintenance,
				"created_at":         b.CreatedAt,
			}
		}
		reply(w, 200, map[string]any{
			"username":                u.Username,
			"status":                  status,
			"upload_used":             infoUp,
			"download_used":           infoDown,
			"traffic_used":            infoUp + infoDown,
			"traffic_limit":           infoTotal,
			"reset_day":               u.ResetDay,
			"expire_at":               infoExpire,
			"next_expire_at":          u.NextExpireAt,
			"suspended_until":         u.SuspendedUntil,
			"personal_access_enabled": u.HasPersonalAccess(),
			"memberships":             portalMemberships,
			"announcement":            settings.PortalAnnouncement,
			"allow_token_reset":       settings.PortalAllowTokenReset,
			"tg_bind_enabled":         tgBindEnabled,
			"tg_bot_ready":            tgBotReady,
			"tg_binding":              tgBinding,
			"daily_traffic":           dailyTraffic,
			"sub_url":                 auto,
			"urls":                    urls,
			"endpoints":               out,
		})
		return
	}
	f := sub.DetectFormat(r.UserAgent(), q.Get("format"))
	if relay != "" && f != "uri" && f != "base64" {
		for i := range eps {
			eps[i] = eps[i].WithRelay(relay)
		}
	}
	tmpl, e := s.resolveSubscriptionTemplate(f, u, strings.TrimSpace(q.Get("template")))
	if e != nil {
		result(w, nil, e)
		return
	}
	b, count, e := renderSubscriptionTemplate(f, eps, tmpl, sub.RenderOptions{
		AutoRegionGroups: settings.SubAutoRegionGroups,
	})
	if e != nil {
		result(w, nil, e)
		return
	}
	if err := s.recordSubPull(r, u, f, count); err != nil {
		result(w, nil, err)
		return
	}
	suffix, typ := ".txt", "text/plain; charset=utf-8"
	switch f {
	case "singbox":
		suffix, typ = ".json", "application/json"
	case "mihomo", "egern":
		suffix, typ = ".yaml", "application/yaml"
	case "surge", "loon":
		suffix = ".conf"
	}
	h := w.Header()
	h.Set("Content-Type", typ)
	infoUp, infoDown, infoTotal, infoExpire := model.UserSubscriptionUserinfo(u, u.Memberships, nowUnix)
	h.Set("Subscription-Userinfo", fmt.Sprintf("upload=%d; download=%d; total=%d; expire=%d", infoUp, infoDown, infoTotal, infoExpire))
	h.Set("Profile-Update-Interval", "24")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": unsafeFilename.ReplaceAllString(u.Username, "_") + suffix}))
	w.Write(b)
}

// previewSubscription uses the same entitlement, availability and template path as a pull.
func (s *Server) previewSubscription(w http.ResponseWriter, r *http.Request) {
	var req struct {
		db.UserPatch
		NodeQuotas        *[]db.NodeQuotaInput `json:"node_quotas,omitempty"`
		Format            string               `json:"format"`
		ExpectedUpdatedAt *time.Time           `json:"expected_updated_at"`
	}
	if !body(w, r, &req) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	u, err := s.store.GetUser(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	if req.ExpectedUpdatedAt != nil && !u.UpdatedAt.Equal(*req.ExpectedUpdatedAt) {
		fail(w, 409, "account changed, reload and preview again")
		return
	}
	now := time.Now()
	settings, err := s.cachedSettings()
	if err != nil {
		result(w, nil, err)
		return
	}
	names := func(user model.User, proposed bool) ([]string, error) {
		eps, err := s.endpointsWithMode(user, now, !proposed)
		if err != nil {
			return nil, err
		}
		tpl, err := s.resolveSubscriptionTemplate(req.Format, user, "")
		if err != nil {
			return nil, err
		}
		if _, _, err = renderSubscriptionTemplate(req.Format, eps, tpl, sub.RenderOptions{AutoRegionGroups: settings.SubAutoRegionGroups}); err != nil {
			return nil, err
		}
		if tpl.RulesJSON != "" {
			rules, err := sub.ParseVisualRules(tpl.RulesJSON)
			if err != nil {
				return nil, err
			}
			eps = sub.OrderEndpoints(eps, rules)
		}
		return sub.ClientNames(req.Format, eps), nil
	}
	before, err := names(u, false)
	if err != nil {
		fail(w, 400, "unable to render current subscription")
		return
	}
	req.Apply(&u)
	if !validAccessPolicy(u.Policy) || u.TrafficLimit < 0 || u.ExpireAt < 0 {
		fail(w, 400, "invalid policy or quota")
		return
	}
	if req.ClearGroup {
		u.PersonalAccessDisabled = false
		u.Memberships = nil
	} else if len(u.Memberships) == 1 {
		m := &u.Memberships[0]
		if m.QuotaSource == model.QuotaSourceLegacyUser || u.PersonalAccessDisabled {
			if req.Policy != nil {
				m.Policy = *req.Policy
			}
			if req.TrafficLimit != nil {
				m.TrafficLimit = *req.TrafficLimit
				m.QuotaUnlimited = m.TrafficLimit == 0
			}
			if req.ExpireAt != nil {
				m.ExpireAt = *req.ExpireAt
				m.GraceUntil = 0
				g, err := s.store.GetPolicyGroup(m.GroupID)
				if err != nil {
					result(w, nil, err)
					return
				}
				if m.ExpireAt > 0 {
					m.GraceUntil = m.ExpireAt + int64(g.GraceDays)*86400
				}
			}
		}
	}
	if req.NodeQuotas != nil {
		if err := validateNodeQuotaInputs(*req.NodeQuotas); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		nextQuotas := make([]model.UserNodeQuota, 0, len(*req.NodeQuotas))
		for _, input := range *req.NodeQuotas {
			node, err := s.store.GetNode(input.NodeID)
			if err != nil {
				fail(w, http.StatusBadRequest, "node not found")
				return
			}
			enabled := true
			if input.Enabled != nil {
				enabled = *input.Enabled
			}
			quota := model.UserNodeQuota{
				ID: 0, UserID: u.ID, NodeID: input.NodeID, NodeName: node.Name, NodeResetDay: node.ResetDay,
				Enabled: enabled, TrafficLimit: input.TrafficLimit, ResetDay: input.ResetDay, ExpireAt: input.ExpireAt,
			}
			for _, existing := range u.NodeQuotas {
				if existing.NodeID == quota.NodeID {
					quota.ID = existing.ID
					quota.TrafficUsed = existing.TrafficUsed
					quota.UploadUsed = existing.UploadUsed
					quota.DownloadUsed = existing.DownloadUsed
					quota.CreatedAt = existing.CreatedAt
					quota.LastResetAt = existing.LastResetAt
					break
				}
			}
			nextQuotas = append(nextQuotas, quota)
		}
		u.NodeQuotas = nextQuotas
	}
	after, err := names(u, true)
	if err != nil {
		fail(w, 400, "unable to render subscription draft")
		return
	}
	reply(w, 200, map[string][]string{"before": before, "after": after})
}

func renderSubscriptionTemplate(f string, eps []sub.Endpoint, t model.SubTemplate, opts sub.RenderOptions) ([]byte, int, error) {
	if t.RulesJSON == "" {
		return sub.RenderWithOptions(f, eps, t.Content, opts)
	}
	rules, err := sub.ParseVisualRules(t.RulesJSON)
	if err != nil {
		return nil, 0, err
	}
	data, names, _, _, err := sub.RenderWithVisualRules(f, eps, t.Content, rules, opts)
	return data, len(names), err
}
func (s *Server) resolveSubscriptionTemplate(format string, u model.User, requested string) (model.SubTemplate, error) {
	switch format {
	case "mihomo", "singbox", "egern", "surge", "loon":
	default:
		return model.SubTemplate{}, nil
	}
	if requested != "" {
		if id, err := strconv.ParseInt(requested, 10, 64); err == nil && id > 0 {
			if t, err := s.store.GetTemplate(id); err == nil && t.Format == format {
				return t, nil
			}
		}
		if list, err := s.store.ListTemplates(); err == nil {
			for _, t := range list {
				if t.Format == format && strings.EqualFold(t.Name, requested) {
					return t, nil
				}
			}
		}
	}
	if (u.HasPersonalAccess() || len(u.Memberships) == 0) && len(u.Policy.TemplateIDs) > 0 {
		if tid := u.Policy.TemplateIDs[format]; tid > 0 {
			if t, err := s.store.GetTemplate(tid); err == nil && t.Format == format {
				return t, nil
			}
		}
	}
	for _, src := range model.UserEntitlementSources(u, u.Memberships, time.Now().Unix()) {
		if !src.Usable || src.Kind != "group" || len(src.Policy.TemplateIDs) == 0 {
			continue
		}
		if tid := src.Policy.TemplateIDs[format]; tid > 0 {
			if t, err := s.store.GetTemplate(tid); err == nil && t.Format == format {
				return t, nil
			}
		}
	}
	t, err := s.store.DefaultTemplate(format)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return model.SubTemplate{}, nil
		}
		return model.SubTemplate{}, err
	}
	return t, nil
}

type portalDailyTraffic struct {
	Day      string `json:"day"`
	Upload   int64  `json:"upload"`
	Download int64  `json:"download"`
}

func (s *Server) userDailyTraffic7d(userID int64, now time.Time) []portalDailyTraffic {
	nowUTC := now.UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
	start := today.AddDate(0, 0, -6)
	buckets := make([]portalDailyTraffic, 7)
	index := make(map[string]int, 7)
	for i := 0; i < 7; i++ {
		day := start.AddDate(0, 0, i).Format("2006-01-02")
		buckets[i] = portalDailyTraffic{Day: day}
		index[day] = i
	}
	rows, err := s.store.Reader().Query(`SELECT bucket_hour, COALESCE(SUM(upload),0), COALESCE(SUM(download),0)
		FROM traffic_hourly WHERE user_id=? AND bucket_hour>=? GROUP BY bucket_hour`, userID, start.Unix())
	if err != nil {
		return buckets
	}
	defer rows.Close()
	for rows.Next() {
		var h, up, down int64
		if rows.Scan(&h, &up, &down) == nil {
			day := time.Unix(h, 0).UTC().Format("2006-01-02")
			if i, ok := index[day]; ok {
				buckets[i].Upload += up
				buckets[i].Download += down
			}
		}
	}
	return buckets
}

func (s *Server) publicResetSubToken(w http.ResponseWriter, r *http.Request) {
	epoch := s.restoreEpoch.Load()
	if s.subLimiter != nil {
		if ok, retry := s.subLimiter.allow(s.subscriptionClientIP(r), time.Now()); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if epoch != s.restoreEpoch.Load() {
		fail(w, http.StatusConflict, "database restored during portal request")
		return
	}
	settings, err := s.cachedSettings()
	if err != nil {
		result(w, nil, err)
		return
	}
	if !settings.PortalAllowTokenReset {
		fail(w, http.StatusForbidden, "self-service token reset is disabled")
		return
	}
	base, ok := s.publicURL(w, r, settings)
	if !ok {
		return
	}
	token := chi.URLParam(r, "token")
	u, err := s.store.UserByToken(token)
	if err != nil {
		result(w, nil, err)
		return
	}
	if !u.Enabled {
		fail(w, http.StatusForbidden, "account disabled")
		return
	}
	if err := s.store.ResetUserToken(u.ID); err != nil {
		result(w, nil, err)
		return
	}
	updated, err := s.store.GetUser(u.ID)
	if err != nil {
		result(w, nil, err)
		return
	}
	s.recordUserActivity(r, updated.ID, updated.Username, "sub", "self_reset_token", "user rotated subscription token via self-service portal")
	reply(w, http.StatusOK, map[string]string{
		"sub_token":  updated.SubToken,
		"portal_url": base + "/" + settings.SubPath + "/" + updated.SubToken,
	})
}

func (s *Server) publicCreateTGBindCode(w http.ResponseWriter, r *http.Request) {
	epoch := s.restoreEpoch.Load()
	if s.subLimiter != nil {
		if ok, retry := s.subLimiter.allow(s.subscriptionClientIP(r), time.Now()); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	settings, err := s.cachedSettings()
	if err != nil {
		result(w, nil, err)
		return
	}
	if !settings.FeaturePortal || !settings.FeatureTGRiderBind || !settings.Telegram.Enabled || strings.TrimSpace(settings.Telegram.BotToken) == "" {
		fail(w, http.StatusForbidden, "telegram rider binding is disabled")
		return
	}
	u, err := s.store.UserByToken(chi.URLParam(r, "token"))
	if err != nil {
		result(w, nil, err)
		return
	}
	if !u.Enabled {
		fail(w, http.StatusForbidden, "account disabled")
		return
	}
	s.gate.Lock()
	if epoch != s.restoreEpoch.Load() {
		s.gate.Unlock()
		fail(w, http.StatusConflict, "database restored during portal request")
		return
	}
	pc, err := s.store.IssueRiderPairingCode(u.ID, 10*time.Minute)
	s.gate.Unlock()
	if err != nil {
		result(w, nil, err)
		return
	}
	botUsername := s.cachedTelegramBotUsername(r.Context(), settings.Telegram)
	deepLink := ""
	if botUsername != "" {
		deepLink = fmt.Sprintf("https://t.me/%s?start=bind_%s", botUsername, pc.Code)
	}
	reply(w, http.StatusOK, map[string]any{
		"code":         pc.Code,
		"expires_at":   pc.ExpiresAt,
		"bot_username": botUsername,
		"deep_link":    deepLink,
	})
}

func (s *Server) publicUpdateTGBinding(w http.ResponseWriter, r *http.Request) {
	epoch := s.restoreEpoch.Load()
	if s.subLimiter != nil {
		if ok, retry := s.subLimiter.allow(s.subscriptionClientIP(r), time.Now()); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	var in struct {
		NotifyExpiry      *bool `json:"notify_expiry"`
		NotifyQuota       *bool `json:"notify_quota"`
		NotifyMaintenance *bool `json:"notify_maintenance"`
	}
	if !body(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if epoch != s.restoreEpoch.Load() {
		fail(w, http.StatusConflict, "database restored during portal request")
		return
	}
	settings, err := s.cachedSettings()
	if err != nil {
		result(w, nil, err)
		return
	}
	if !settings.FeaturePortal || !settings.FeatureTGRiderBind {
		fail(w, http.StatusForbidden, "telegram rider binding is disabled")
		return
	}
	u, err := s.store.UserByToken(chi.URLParam(r, "token"))
	if err != nil {
		result(w, nil, err)
		return
	}
	existing, err := s.store.GetRiderBinding(u.ID, "telegram")
	if err != nil {
		fail(w, http.StatusNotFound, "telegram not bound")
		return
	}
	if in.NotifyExpiry != nil {
		existing.NotifyExpiry = *in.NotifyExpiry
	}
	if in.NotifyQuota != nil {
		existing.NotifyQuota = *in.NotifyQuota
	}
	if in.NotifyMaintenance != nil {
		existing.NotifyMaintenance = *in.NotifyMaintenance
	}
	saved, err := s.store.UpsertRiderBinding(existing)
	if err != nil {
		result(w, nil, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{
		"external_handle":    saved.ExternalHandle,
		"notify_expiry":      saved.NotifyExpiry,
		"notify_quota":       saved.NotifyQuota,
		"notify_maintenance": saved.NotifyMaintenance,
		"created_at":         saved.CreatedAt,
	})
}

func (s *Server) publicDeleteTGBinding(w http.ResponseWriter, r *http.Request) {
	epoch := s.restoreEpoch.Load()
	if s.subLimiter != nil {
		if ok, retry := s.subLimiter.allow(s.subscriptionClientIP(r), time.Now()); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if epoch != s.restoreEpoch.Load() {
		fail(w, http.StatusConflict, "database restored during portal request")
		return
	}
	settings, err := s.cachedSettings()
	if err != nil {
		result(w, nil, err)
		return
	}
	if !settings.FeaturePortal {
		fail(w, http.StatusForbidden, "rider portal is disabled")
		return
	}
	u, err := s.store.UserByToken(chi.URLParam(r, "token"))
	if err != nil {
		result(w, nil, err)
		return
	}
	result(w, ok, s.store.DeleteRiderBinding(u.ID, "telegram"))
}
