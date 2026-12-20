package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	"github.com/orbishub/orbishub/internal/sub"
)

func (s *Server) validateExternalScope(scope string, owner int64) error {
	if !model.ValidExternalScope(scope) || owner < 0 || (scope == "" && owner != 0) {
		return errors.New("invalid external node scope or owner")
	}
	if owner != 0 {
		if _, err := s.store.GetUser(owner); err != nil {
			return errors.New("select an existing subscription account")
		}
	}
	return nil
}

func editExternalNode(raw json.RawMessage, n model.ExternalNode) (model.ExternalNode, error) {
	var change struct {
		RawURI *string `json:"raw_uri"`
	}
	if string(raw) == "null" || json.Unmarshal(raw, &change) != nil {
		return n, errors.New("expected an external node object")
	}
	if change.RawURI != nil && *change.RawURI != "" && *change.RawURI != n.RawURI {
		nodes, errs := sub.ParseExternalURIs(*change.RawURI)
		if len(errs) > 0 || len(nodes) != 1 {
			return n, errors.New("raw_uri must contain one valid proxy URI")
		}
		ep := nodes[0]
		n.Name, n.Protocol, n.Host, n.Port, n.ConfigJSON = ep.Name, ep.Protocol, ep.Host, ep.Port, ep.ConfigJSON
	}
	// Explicit fields override the URI, including when an editor resubmits an
	// unchanged original link alongside edits to the decoded configuration.
	input := struct {
		*model.ExternalNode
		Config json.RawMessage `json:"config_json"`
	}{ExternalNode: &n}
	if err := json.Unmarshal(raw, &input); err != nil {
		return n, errors.New("invalid external node fields")
	}
	if input.Config != nil {
		n.ConfigJSON = string(input.Config)
		if input.Config[0] == '"' {
			if err := json.Unmarshal(input.Config, &n.ConfigJSON); err != nil {
				return n, err
			}
		}
	}
	n.Alias = strings.TrimSpace(n.Alias)
	n.Name = strings.TrimSpace(n.Name)
	if n.Name == "" {
		return n, errors.New("external node name is required")
	}
	if !strings.HasPrefix(strings.TrimSpace(n.ConfigJSON), "{") {
		return n, errors.New("config_json must contain a JSON object")
	}
	return n, nil
}

// Authentication captures the database generation before the request body or
// a remote subscription is read. A restore can reuse every external node ID.
func (s *Server) lockExternalMutation(w http.ResponseWriter, r *http.Request) bool {
	s.gate.Lock()
	if !s.requestEpochCurrent(w, r) {
		s.gate.Unlock()
		return false
	}
	return true
}

func (s *Server) externalNodes(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		nodes, err := s.store.ListExternalNodes()
		for i := range nodes {
			nodes[i].Region = sub.DetectRegion(nodes[i].Name, nodes[i].Tags)
		}
		result(w, nodes, err)
		return
	}
	var raw json.RawMessage
	if r.Method != http.MethodDelete && !body(w, r, &raw) {
		return
	}
	if !s.lockExternalMutation(w, r) {
		return
	}
	defer s.gate.Unlock()
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	n := model.ExternalNode{Enabled: true}
	var entries []model.Inbound
	if r.Method != http.MethodPost {
		var err error
		n, err = s.store.GetExternalNode(id)
		if err == nil {
			entries, err = s.store.DetourEntriesForExternal(id)
		}
		if err != nil {
			result(w, nil, err)
			return
		}
	}
	if r.Method == http.MethodDelete {
		if hasDedicatedEntry(entries) {
			fail(w, http.StatusConflict, db.ErrDedicatedExit.Error())
			return
		}
		err := s.store.DeleteExternalNode(id)
		if err == nil {
			s.syncEntries(entries)
		}
		result(w, ok, err)
		return
	}
	original := n
	n, err := editExternalNode(raw, n)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	n.SubscriptionID = original.SubscriptionID
	if original.ID != 0 && !n.UpdatedAt.Equal(original.UpdatedAt) {
		fail(w, 409, "external node changed, reload before saving")
		return
	}
	if original.SubscriptionID != nil {
		n.Scope, n.OwnerID = original.Scope, original.OwnerID
	}
	if (original.Scope != n.Scope || original.OwnerID != n.OwnerID) && len(entries) > 0 {
		fail(w, 409, "remove the active relay references before changing the scope")
		return
	}
	if err := s.validateExternalScope(n.Scope, n.OwnerID); err != nil {
		fail(w, 400, err.Error())
		return
	}
	ep, err := sub.ExternalNodeToEndpoint(n)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	n.ID = id
	if r.Method == http.MethodPost {
		n, err = s.store.CreateExternalNode(n)
		if err != nil {
			result(w, nil, err)
			return
		}
		reply(w, http.StatusCreated, n)
		return
	}
	if n.Enabled {
		for _, in := range entries {
			if !spec.SupportsRelay(in.KernelType, ep.Protocol, ep.Config.Transport) {
				fail(w, 400, incompatibleExit(in.KernelType, ep.Protocol, ep.Config.Transport).Error())
				return
			}
		}
	}
	if err = s.store.UpdateExternalNode(n); err == nil {
		s.syncEntries(entries)
		n, err = s.store.GetExternalNode(id)
	}
	result(w, n, err)
}

type externalPreview struct {
	epoch   uint64
	expires time.Time
	source  model.ExternalSubscription
	nodes   []model.ExternalNode
	meta    db.SubscriptionSyncMeta
}

func (s *Server) cacheExternalPreview(source model.ExternalSubscription, nodes []model.ExternalNode, meta db.SubscriptionSyncMeta) string {
	now := time.Now()
	if s.externalPreviews == nil {
		s.externalPreviews = make(map[string]*externalPreview)
	}
	var oldest string
	for key, p := range s.externalPreviews {
		if p.epoch != s.restoreEpoch.Load() || now.After(p.expires) {
			delete(s.externalPreviews, key)
			continue
		}
		if oldest == "" || p.expires.Before(s.externalPreviews[oldest].expires) {
			oldest = key
		}
	}
	if len(s.externalPreviews) >= 5 {
		delete(s.externalPreviews, oldest)
	}
	token := uuid.NewString()
	s.externalPreviews[token] = &externalPreview{epoch: s.restoreEpoch.Load(), expires: now.Add(5 * time.Minute), source: source, nodes: nodes, meta: meta}
	return token
}

// Confirmation consumes the short-lived snapshot once, without a second fetch.
func (s *Server) applyExternalPreview(w http.ResponseWriter, r *http.Request, token string) {
	if !s.lockExternalMutation(w, r) {
		return
	}
	defer s.gate.Unlock()
	p := s.externalPreviews[token]
	if p == nil || time.Now().After(p.expires) || p.epoch != s.restoreEpoch.Load() {
		fail(w, 409, "preview expired, preview again")
		return
	}
	if err := s.validateExternalScope(p.source.Scope, p.source.OwnerID); err != nil {
		fail(w, 409, err.Error())
		return
	}
	var err error
	if p.source.ID != 0 {
		current, getErr := s.store.GetExternalSubscription(p.source.ID)
		if getErr != nil || !current.UpdatedAt.Equal(p.source.UpdatedAt) || current.OwnerID != p.source.OwnerID || current.Scope != p.source.Scope {
			fail(w, 409, "subscription changed, preview again")
			return
		}
		entries, getErr := s.store.DetourEntriesForSubscription(current.ID)
		if getErr != nil {
			result(w, nil, getErr)
			return
		}
		meta := p.meta
		meta.Guard = false
		meta.Expected, meta.Changes = meta.Changes, nil
		_, _, err = s.store.ReplaceSubscriptionNodes(current.ID, p.nodes, meta)
		if errors.Is(err, db.ErrDedicatedExit) {
			delete(s.externalPreviews, token)
			fail(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, db.ErrReviewSubscription) {
			delete(s.externalPreviews, token)
			fail(w, 409, "dependencies changed, preview again")
			return
		}
		if err == nil {
			s.syncEntries(entries)
		}
	} else if p.source.URL != "" {
		if !s.checkNewSource(w, p.source.URL) {
			return
		}
		_, _, err = s.store.ImportSubscription(p.source, p.nodes, p.meta)
	} else {
		_, err = s.store.CreateExternalNodes(p.nodes)
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	delete(s.externalPreviews, token)
	reply(w, 200, map[string]int{"count": len(p.nodes)})
}

func (s *Server) checkNewSource(w http.ResponseWriter, rawURL string) bool {
	sources, err := s.store.ListExternalSubscriptions()
	if err != nil {
		result(w, nil, err)
		return false
	}
	for _, source := range sources {
		if source.URL == rawURL {
			fail(w, 409, "subscription already exists: "+source.Name)
			return false
		}
	}
	return true
}

func (s *Server) importExternalNodes(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Preview       bool     `json:"preview"`
		Token         string   `json:"preview_token"`
		SaveSource    bool     `json:"save_source"`
		Name          string   `json:"name"`
		Interval      int      `json:"sync_interval_minutes"`
		Scope         *string  `json:"scope"`
		OwnerID       int64    `json:"owner_id"`
		URL           string   `json:"url"`
		Content       string   `json:"content"`
		UserAgent     string   `json:"user_agent"`
		Tags          []string `json:"tags"`
		FilterInfo    *bool    `json:"filter_info"`
		ForceInsecure bool     `json:"force_insecure"`
	}
	if !body(w, r, &input) {
		return
	}
	if input.Token != "" {
		s.applyExternalPreview(w, r, input.Token)
		return
	}
	subURL := strings.TrimSpace(input.URL)
	content := strings.TrimSpace(input.Content)
	if subURL == "" && isSingleHTTPURL(content) {
		subURL = content
		content = ""
	}
	var nodes []model.ExternalNode
	var errs []string
	var meta db.SubscriptionSyncMeta
	if subURL != "" {
		var err error
		nodes, errs, meta, err = s.fetchAndParseSubscription(r.Context(), subURL, strings.TrimSpace(input.UserAgent))
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if len(nodes) == 0 && len(errs) == 0 {
			fail(w, http.StatusBadRequest, "no supported proxy nodes found in subscription")
			return
		}
	} else {
		if content == "" {
			fail(w, 400, "content or url is required")
			return
		}
		nodes, errs = sub.ParseExternalImport(content)
	}
	filterInfo := input.FilterInfo == nil || *input.FilterInfo
	nodes, filteredCount := prepareImportedNodes(nodes, filterInfo, input.ForceInsecure, input.Tags)
	if !s.lockExternalMutation(w, r) {
		return
	}
	defer s.gate.Unlock()
	scope := ""
	if input.Scope != nil {
		scope = *input.Scope
	} else if input.Preview {
		scope = "private"
	}
	if err := s.validateExternalScope(scope, input.OwnerID); err != nil {
		fail(w, 400, err.Error())
		return
	}
	for i := range nodes {
		nodes[i].Scope, nodes[i].OwnerID = scope, input.OwnerID
	}
	if input.Preview {
		source := model.ExternalSubscription{Scope: scope, OwnerID: input.OwnerID}
		if input.SaveSource {
			if subURL == "" || strings.TrimSpace(input.Name) == "" || input.Interval < 0 || input.Interval > maxSubSyncIntervalMinutes {
				fail(w, 400, "invalid subscription name, URL or interval")
				return
			}
			if !s.checkNewSource(w, subURL) {
				return
			}
			source.Name, source.URL, source.SyncIntervalMinutes = strings.TrimSpace(input.Name), subURL, input.Interval
			source.Enabled, source.FilterInfo, source.ForceInsecure = true, filterInfo, input.ForceInsecure
			source.Tags, source.UserAgent = input.Tags, strings.TrimSpace(input.UserAgent)
		}
		unique := uniqueExternalNodes(nodes)
		names := make([]string, 0, len(unique))
		for _, n := range unique {
			names = append(names, n.Name+" · "+n.Protocol)
		}
		now := time.Now()
		token := ""
		if len(unique) > 0 {
			meta.SyncedAt = now.Unix()
			token = s.cacheExternalPreview(source, unique, meta)
		}
		reply(w, 200, map[string]any{"preview_token": token, "names": names, "duplicates": len(nodes) - len(unique), "errors": errs, "filtered_info": filteredCount})
		return
	}
	imported, err := s.store.CreateExternalNodes(nodes)
	if err != nil {
		result(w, nil, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"imported": imported, "errors": errs, "filtered_info": filteredCount})
}

func uniqueExternalNodes(nodes []model.ExternalNode) []model.ExternalNode {
	type key struct {
		protocol, host, name, config string
		port                         int
	}
	seen := make(map[key]bool, len(nodes))
	return slices.DeleteFunc(nodes, func(n model.ExternalNode) bool {
		k := key{n.Protocol, strings.ToLower(n.Host), n.Name, n.ConfigJSON, n.Port}
		duplicate := seen[k]
		seen[k] = true
		return duplicate
	})
}

func hasDedicatedEntry(entries []model.Inbound) bool {
	return slices.ContainsFunc(entries, func(in model.Inbound) bool { return in.RestrictedRelayID != 0 })
}

func (s *Server) batchDeleteExternalNodes(w http.ResponseWriter, r *http.Request) {
	var input struct {
		IDs []int64 `json:"ids"`
		All bool    `json:"all"`
	}
	if !body(w, r, &input) {
		return
	}
	if !input.All && len(input.IDs) == 0 {
		fail(w, http.StatusBadRequest, "ids or all is required")
		return
	}
	if !s.lockExternalMutation(w, r) {
		return
	}
	defer s.gate.Unlock()
	var (
		entries []model.Inbound
		deleted int64
		err     error
	)
	if input.All {
		entries, err = s.store.DetourEntriesForAllExternals()
	} else {
		entries, err = s.store.DetourEntriesForExternals(input.IDs)
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	if hasDedicatedEntry(entries) {
		fail(w, http.StatusConflict, db.ErrDedicatedExit.Error())
		return
	}
	if input.All {
		deleted, err = s.store.DeleteAllExternalNodes()
	} else {
		deleted, err = s.store.DeleteExternalNodes(input.IDs)
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	s.syncEntries(entries)
	reply(w, http.StatusOK, map[string]any{"deleted": deleted})
}

func prepareImportedNodes(nodes []model.ExternalNode, filterInfo, forceInsecure bool, tags []string) ([]model.ExternalNode, int) {
	filteredCount := 0
	if filterInfo {
		kept := make([]model.ExternalNode, 0, len(nodes))
		for _, n := range nodes {
			if sub.IsAirportInfoNode(n.Name) {
				filteredCount++
				continue
			}
			kept = append(kept, n)
		}
		nodes = kept
	}
	if forceInsecure {
		sub.ApplyForceInsecure(nodes)
	}
	for i := range nodes {
		nodes[i].Tags = tags
	}
	return nodes, filteredCount
}

func isSingleHTTPURL(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, "\r\n \t") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

func (s *Server) validateSubscriptionURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errors.New("invalid subscription URL (expected http:// or https://)")
	}
	if s.externalSubClient != nil {
		return nil
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return errors.New("subscription URL must target a public host")
	}
	if addr, err := netip.ParseAddr(host); err == nil && model.IsBlockedPublicAddr(addr) {
		return errors.New("subscription URL must target a public address")
	}
	return nil
}

var defaultSubscriptionHTTPClient = func() *http.Client {
	client := notify.SafeHTTPClient()
	client.Timeout = 20 * time.Second
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
			return errors.New("unsupported redirect scheme")
		}
		return nil
	}
	return client
}()

func (s *Server) subscriptionHTTPClient() *http.Client {
	if s.externalSubClient != nil {
		return s.externalSubClient
	}
	return defaultSubscriptionHTTPClient
}

func (s *Server) fetchAndParseSubscription(ctx context.Context, rawURL, userAgent string) ([]model.ExternalNode, []string, db.SubscriptionSyncMeta, error) {
	if err := s.validateSubscriptionURL(rawURL); err != nil {
		return nil, nil, db.SubscriptionSyncMeta{}, err
	}
	client := s.subscriptionHTTPClient()
	agents := []string{userAgent}
	if userAgent == "" {
		// Try Clash Meta UA first (rich YAML metadata), then fall back to v2rayN UA (Base64 URI list).
		agents = []string{"clash-verge/v2.0.0", "v2rayN/6.60"}
	}
	var lastNodes []model.ExternalNode
	var lastErrs []string
	var lastMeta db.SubscriptionSyncMeta
	var lastErr error
	for _, ua := range agents {
		bodyBytes, meta, err := fetchSubscriptionBody(ctx, client, rawURL, ua)
		if err != nil {
			lastErr = err
			continue
		}
		nodes, errs := sub.ParseExternalImport(string(bodyBytes))
		if len(nodes) > 0 {
			return nodes, errs, meta, nil
		}
		lastNodes, lastErrs, lastMeta = nodes, errs, meta
	}
	if lastErr != nil && len(lastNodes) == 0 && len(lastErrs) == 0 {
		return nil, nil, db.SubscriptionSyncMeta{}, fmt.Errorf("failed to fetch subscription: %w", lastErr)
	}
	return lastNodes, lastErrs, lastMeta, nil
}

func fetchSubscriptionBody(ctx context.Context, client *http.Client, rawURL, ua string) ([]byte, db.SubscriptionSyncMeta, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, db.SubscriptionSyncMeta{}, errors.New("invalid subscription request")
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, db.SubscriptionSyncMeta{}, errors.New("upstream connection failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, db.SubscriptionSyncMeta{}, fmt.Errorf("subscription server returned HTTP %d", resp.StatusCode)
	}
	const maxSubBytes = 8 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSubBytes+1))
	if err != nil {
		return nil, db.SubscriptionSyncMeta{}, err
	}
	if len(data) > maxSubBytes {
		return nil, db.SubscriptionSyncMeta{}, errors.New("subscription response exceeds 8 MiB limit")
	}
	meta := parseSubscriptionUserinfo(resp.Header.Get("Subscription-Userinfo"))
	return data, meta, nil
}

// parseSubscriptionUserinfo parses the standard airport response header, e.g.:
// "upload=12345; download=67890; total=107374182400; expire=1799999999".
func parseSubscriptionUserinfo(header string) db.SubscriptionSyncMeta {
	var meta db.SubscriptionSyncMeta
	header = strings.TrimSpace(header)
	if header == "" {
		return meta
	}
	for _, part := range strings.Split(header, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		n, err := parseNonNegInt64(v)
		if err != nil {
			continue
		}
		switch k {
		case "upload":
			meta.UploadBytes = n
			meta.HasUserinfo = true
		case "download":
			meta.DownloadBytes = n
			meta.HasUserinfo = true
		case "total":
			meta.TotalBytes = n
			meta.HasUserinfo = true
		case "expire":
			meta.ExpireAt = n
			meta.HasUserinfo = true
		}
	}
	return meta
}

func parseNonNegInt64(raw string) (int64, error) {
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n < 0 {
			return 0, nil
		}
		return n, nil
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, errors.New("invalid number")
	}
	if f < 0 {
		return 0, nil
	}
	if f >= float64(math.MaxInt64) {
		return math.MaxInt64, nil
	}
	return int64(f), nil
}

func (s *Server) externalVisibility(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs    []int64 `json:"ids"`
		Hidden *bool   `json:"hidden"`
	}
	if !body(w, r, &req) {
		return
	}
	if len(req.IDs) == 0 || req.Hidden == nil {
		fail(w, 400, "select nodes and visibility")
		return
	}
	if !s.lockExternalMutation(w, r) {
		return
	}
	defer s.gate.Unlock()
	result(w, ok, s.store.SetExternalHidden(req.IDs, *req.Hidden))
}
