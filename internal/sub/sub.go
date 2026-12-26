package sub

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/kernel/singbox"
	"github.com/orbishub/orbishub/internal/model"
	"gopkg.in/yaml.v3"
)

type obj = map[string]any

type templateCacheKey struct {
	format string
	sum    [32]byte
}

var (
	tmplCacheMu sync.RWMutex
	tmplCache   = make(map[templateCacheKey]obj)
)

func deepCloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = deepCloneValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = deepCloneValue(val)
		}
		return out
	case []string:
		out := make([]string, len(x))
		copy(out, x)
		return out
	default:
		return v
	}
}

func parseCachedTemplate(format, tmpl string) (obj, error) {
	key := templateCacheKey{format: format, sum: sha256.Sum256([]byte(tmpl))}
	tmplCacheMu.RLock()
	cached, ok := tmplCache[key]
	tmplCacheMu.RUnlock()
	if ok {
		return deepCloneValue(cached).(obj), nil
	}
	var parsed obj
	var err error
	switch format {
	case "mihomo", "egern":
		err = yaml.Unmarshal([]byte(tmpl), &parsed)
	case "singbox":
		err = json.Unmarshal([]byte(tmpl), &parsed)
	default:
		return nil, errors.New("invalid format")
	}
	if err != nil || parsed == nil {
		return nil, fmt.Errorf("invalid %s template", format)
	}
	tmplCacheMu.Lock()
	if len(tmplCache) >= 32 {
		clear(tmplCache)
	}
	tmplCache[key] = parsed
	tmplCacheMu.Unlock()
	return deepCloneValue(parsed).(obj), nil
}

func ValidateTemplate(format, content string) error {
	switch format {
	case "mihomo", "egern":
		var config obj
		if err := yaml.Unmarshal([]byte(content), &config); err != nil || config == nil {
			return errors.New("template must be a valid YAML object")
		}
		return nil
	case "singbox":
		var config obj
		if err := json.Unmarshal([]byte(content), &config); err != nil || config == nil {
			return errors.New("template must be a valid JSON object")
		}
		return nil
	case "surge", "loon":
		if strings.TrimSpace(content) == "" {
			return errors.New("template content cannot be empty")
		}
		return nil
	default:
		return errors.New("invalid format")
	}
}

type Endpoint struct {
	kernel.ProxyEndpoint
	Node             model.Node
	KernelType       string
	DialerProxy      string
	Source           string
	SubscriptionName string
	ScopedExternal   bool
	Favorite         bool
	Insecure         bool
	CertFingerprint  string
	Hy2ObfsType      string
	ClashExtra       map[string]any
	NodeRole         string
	AccessMode       string
	RelayRequired    bool
	BlockCNInbound   bool
}

func (e Endpoint) WithRelay(name string) Endpoint {
	if e.RelayRequired && e.DialerProxy == "" {
		e.DialerProxy = name
	}
	return e
}

func ExportAll(u model.User, ns []model.Node, ins []model.Inbound, exts []model.ExternalNode, relays []model.Relay, now time.Time) ([]Endpoint, error) {
	out := []Endpoint{}
	nowUnix := now.Unix()
	if model.UserEffectiveStatus(u, u.Memberships, nowUnix) != model.MembershipStatusActive {
		return out, nil
	}
	nodes := map[int64]model.Node{}
	for _, n := range ns {
		if n.Enabled && (n.ExpireAt == nil || n.ExpireAt.After(now)) && (n.TrafficLimit == 0 || n.TrafficUsed < n.TrafficLimit) {
			nodes[n.ID] = n
		}
	}
	used := make(map[string]bool)
	add := func(ep Endpoint, base string) (Endpoint, bool) {
		normHost, ok := model.IsConnectableHost(ep.Host)
		if !ok || ep.Port <= 0 || ep.Port > 65535 {
			return ep, false
		}
		ep.Host = normHost
		ep.Name = base
		for j := 2; used[ep.Name] || reservedOutbound(strings.TrimSpace(ep.Name)); j++ {
			ep.Name = fmt.Sprintf("%s-%d", base, j)
		}
		used[ep.Name] = true
		out = append(out, ep)
		return ep, true
	}
	managed := make(map[int64]Endpoint)
	exportedManaged := make(map[int64]bool)
	external := make(map[int64]Endpoint)
	for _, i := range ins {
		n, ok := nodes[i.NodeID]
		if !ok || !i.Enabled || !model.UserAllowsInbound(u, u.Memberships, n, i, nowUnix) {
			continue
		}
		a, ok := kernel.Default.Get(i.KernelType)
		if !ok {
			return nil, errors.New("unknown kernel")
		}
		eps, e := a.ExportEndpoints(kernel.ExportContext{Node: n, Inbounds: []model.Inbound{i}, Users: map[int64][]model.User{i.ID: {u}}})
		if e != nil {
			return nil, e
		}
		for _, ep := range eps {
			base := ep.Name
			if base == "" {
				base = n.Name + "-" + i.Protocol
			}
			endpoint := Endpoint{ProxyEndpoint: ep, Node: n, KernelType: i.KernelType, Source: "managed",
				NodeRole: n.NodeRole, AccessMode: n.AccessMode, RelayRequired: n.AccessMode == "byo_relay",
				BlockCNInbound: n.Routing != nil && n.Routing.BlockCNInbound}
			if n.AccessMode != "managed_relay_only" {
				if added, ok := add(endpoint, base); ok {
					endpoint = added
					exportedManaged[i.ID] = true
				}
			}
			// Always retain internal reference for port_forward relays whose entry
			// host overrides the exit host.
			managed[i.ID] = endpoint
		}
	}
	for _, n := range exts {
		if !model.UserAllowsExternal(u, u.Memberships, n, nowUnix) {
			continue
		}
		ep, err := ExternalNodeToEndpoint(n)
		if err != nil {
			log.Printf("skip invalid external node %d: %v", n.ID, err)
			continue
		}
		if n.Alias != "" {
			ep.Name = n.Alias
		}
		ep.ScopedExternal = n.Scope != ""
		ep.Favorite = n.Favorite
		if added, ok := add(ep, ep.Name); ok {
			external[n.ID] = added
		}
	}
	for _, r := range relays {
		entry, ok := managed[r.EntryInboundID]
		if !ok || !r.Enabled || !model.UserAllowsRelay(u, u.Memberships, r, nowUnix) {
			continue
		}
		if r.Mode == "port_forward" {
			if r.ListenPort <= 0 || r.ListenPort > 65535 {
				continue
			}
			var exit Endpoint
			switch {
			case r.ExitType == "inbound" && r.ExitInboundID != nil:
				exit, ok = managed[*r.ExitInboundID]
			case r.ExitType == "external" && r.ExitExternalID != nil:
				exit, ok = external[*r.ExitExternalID]
			default:
				continue
			}
			if !ok {
				continue
			}
			if exit.Config.SNI == "" && (supportsTLSInsecure(exit.Protocol, exit.Config.Security) || exit.Config.Security == "reality") {
				exit.Config.SNI = exit.ServerName()
				if exit.Config.SNI == "" {
					exit.Config.SNI = strings.Trim(exit.Host, "[]")
				}
			}
			exit.Host = entry.Node.Host
			exit.Port = r.ListenPort
			exit.Config.Hy2HopPorts = ""
			exit.Config.Hy2HopInterval = 0
			exit.DialerProxy = ""
			exit.RelayRequired = false
			exit.Source = "relay"
			exit.Node.Tags = r.Tags
			_, _ = add(exit, r.Name)
			continue
		}
		if entry.AccessMode == "managed_relay_only" || r.Mode != "client_chain" || !exportedManaged[r.EntryInboundID] {
			continue
		}
		resolveExit := func(exitType string, inID, extID *int64) (Endpoint, bool) {
			switch {
			case exitType == "inbound" && inID != nil:
				ep, ok := managed[*inID]
				return ep, ok
			case exitType == "external" && extID != nil:
				ep, ok := external[*extID]
				return ep, ok
			default:
				return Endpoint{}, false
			}
		}
		if exit, ok := resolveExit(r.ExitType, r.ExitInboundID, r.ExitExternalID); ok {
			exit.DialerProxy, exit.Source = entry.Name, "relay"
			exit.Node.Tags = r.Tags
			_, _ = add(exit, r.Name)
		}
		for idx, backup := range r.BackupExits {
			if exit, ok := resolveExit(backup.ExitType, backup.ExitInboundID, backup.ExitExternalID); ok {
				exit.DialerProxy, exit.Source = entry.Name, "relay"
				exit.Node.Tags = r.Tags
				_, _ = add(exit, fmt.Sprintf("%s-B%d", r.Name, idx+1))
			}
		}
	}
	return out, nil
}
func DetectFormat(ua, q string) string {
	q = strings.ToLower(strings.TrimSpace(q))
	switch q {
	case "mihomo", "singbox", "egern", "surge", "loon", "uri", "base64":
		return q
	}
	ua = strings.ToLower(ua)
	switch {
	case strings.Contains(ua, "egern"):
		return "egern"
	case strings.Contains(ua, "surge"):
		return "surge"
	case strings.Contains(ua, "loon"):
		return "loon"
	case strings.Contains(ua, "mihomo"), strings.Contains(ua, "clash"), strings.Contains(ua, "stash"), strings.Contains(ua, "verge"), strings.Contains(ua, "bettbox"):
		return "mihomo"
	case strings.Contains(ua, "sing-box"), strings.Contains(ua, "singbox"),
		strings.Contains(ua, "hiddify"), strings.Contains(ua, "karing"), strings.Contains(ua, "nekobox"):
		return "singbox"
	}
	for _, product := range strings.FieldsFunc(ua, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }) {
		switch product {
		case "sfa", "sfi", "sfm":
			return "singbox"
		}
	}
	return "base64"
}
func first(v []string) string {
	if len(v) > 0 {
		return v[0]
	}
	return ""
}
func (e Endpoint) URI() string {
	if e.DialerProxy != "" {
		return ""
	}
	c := e.Config
	scheme := e.Protocol
	auth := url.User(e.Password)
	q := url.Values{}
	add := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	switch scheme {
	case "vmess":
		tls := ""
		if c.Security == "tls" {
			tls = "tls"
		}
		path := c.WSPath
		typ := "none"
		if c.Transport == "grpc" {
			path = c.GRPCServiceName
			typ = "gun"
		}
		fields := obj{"v": "2", "ps": e.Name, "add": e.Host, "port": strconv.Itoa(e.Port), "id": e.UUID, "aid": "0", "scy": "auto", "net": c.Transport, "type": typ, "host": c.WSHost, "path": path, "tls": tls, "sni": e.ServerName(), "alpn": strings.Join(c.ALPN, ","), "fp": c.Fingerprint}
		if e.Insecure && c.Security == "tls" {
			fields["allowInsecure"] = true
		}
		b, _ := json.Marshal(fields)
		return "vmess://" + base64.StdEncoding.EncodeToString(b)
	case "shadowsocks":
		scheme = "ss"
		if strings.HasPrefix(c.SSMethod, "2022-") {
			auth = url.UserPassword(c.SSMethod, e.Password)
		} else {
			auth = url.User(base64.RawURLEncoding.EncodeToString([]byte(c.SSMethod + ":" + e.Password)))
		}
	case "tuic":
		auth = url.UserPassword(e.UUID, e.Password)
		add("congestion_control", c.TUICCongestion)
	case "hysteria2":
		if c.Hy2UpMbps > 0 {
			add("upmbps", strconv.Itoa(c.Hy2UpMbps))
		}
		if c.Hy2DownMbps > 0 {
			add("downmbps", strconv.Itoa(c.Hy2DownMbps))
		}
		if c.Hy2ObfsPass != "" {
			obfs := e.Hy2ObfsType
			if obfs == "" {
				obfs = "salamander"
			}
			add("obfs", obfs)
			add("obfs-password", c.Hy2ObfsPass)
		}
		if c.Hy2HopPorts != "" {
			add("mport", c.Hy2HopPorts)
		}
	case "vless", "trojan":
		if scheme == "vless" {
			auth = url.User(e.UUID)
			add("encryption", "none")
		}
		add("security", c.Security)
		add("type", c.Transport)
		add("flow", c.Flow)
		add("pbk", c.RealityPublicKey)
		add("sid", first(c.RealityShortIDs))
		switch c.Transport {
		case "grpc":
			add("serviceName", c.GRPCServiceName)
		case "ws":
			add("path", c.WSPath)
			add("host", c.WSHost)
		case "xhttp":
			add("path", c.XHTTPPath)
			add("host", c.XHTTPHost)
			add("mode", c.XHTTPMode)
		}
	}
	if e.Insecure && supportsTLSInsecure(e.Protocol, c.Security) {
		if scheme == "hysteria2" || scheme == "anytls" {
			q.Set("insecure", "1")
		} else {
			q.Set("allowInsecure", "1")
		}
	}
	add("sni", e.ServerName())
	add("fp", c.Fingerprint)
	add("alpn", strings.Join(c.ALPN, ","))
	host := e.Host
	if norm, ok := model.IsConnectableHost(host); ok {
		host = norm
	} else {
		host = strings.Trim(strings.TrimSpace(host), "[]")
	}
	port := strconv.Itoa(e.Port)
	if scheme == "hysteria2" && c.Hy2HopPorts != "" {
		port = c.Hy2HopPorts
	}
	u := url.URL{Scheme: scheme, User: auth, Host: net.JoinHostPort(host, port), RawQuery: q.Encode(), Fragment: e.Name}
	return u.String()
}
func opt(m obj, k, v string) {
	if v != "" {
		m[k] = v
	}
}
func (e Endpoint) proxy(mih bool) obj {
	if !mih {
		out := singbox.ClientOutbound(e.ProxyEndpoint, e.Name, e.Insecure)
		opt(out, "detour", e.DialerProxy)
		return out
	}
	c := e.Config
	p := obj{}
	// Preserve lossless Clash/Mihomo extension parameters imported from third-party
	// subscriptions (e.g. AnyTLS session options, ech-opts, tfo, smux, padding).
	for k, v := range e.ClashExtra {
		p[k] = v
	}
	p["type"], p["server"], p["name"], p["port"] = e.Protocol, e.Host, e.Name, e.Port
	if _, hasUDP := p["udp"]; !hasUDP {
		p["udp"] = true
	}
	opt(p, "dialer-proxy", e.DialerProxy)
	if e.Insecure && supportsTLSInsecure(e.Protocol, c.Security) {
		p["skip-cert-verify"] = true
	}
	opt(p, "fingerprint", e.CertFingerprint)
	opt(p, "uuid", e.UUID)
	opt(p, "password", e.Password)
	opt(p, "flow", c.Flow)
	switch e.Protocol {
	case "vmess":
		p["alterId"], p["cipher"] = 0, "auto"
	case "shadowsocks":
		p["type"], p["cipher"] = "ss", c.SSMethod
	case "tuic":
		opt(p, "congestion-controller", c.TUICCongestion)
	case "hysteria2":
		if c.Hy2ObfsPass != "" {
			p["obfs"], p["obfs-password"] = "salamander", c.Hy2ObfsPass
		}
		if c.Hy2UpMbps > 0 {
			p["up"] = fmt.Sprintf("%d Mbps", c.Hy2UpMbps)
		}
		if c.Hy2DownMbps > 0 {
			p["down"] = fmt.Sprintf("%d Mbps", c.Hy2DownMbps)
		}
		if c.Hy2HopPorts != "" {
			p["ports"] = c.Hy2HopPorts
			if c.Hy2HopInterval > 0 {
				p["hop-interval"] = c.Hy2HopInterval
			}
		}
	}
	if c.Security == "tls" || c.Security == "reality" {
		fp := c.Fingerprint
		if c.Security == "reality" {
			p["reality-opts"] = obj{"public-key": c.RealityPublicKey, "short-id": first(c.RealityShortIDs)}
			if fp == "" {
				fp = "chrome"
			}
		}
		if e.Protocol == "vless" || e.Protocol == "vmess" {
			p["tls"] = true
			opt(p, "servername", e.ServerName())
		} else {
			opt(p, "sni", e.ServerName())
		}
		opt(p, "client-fingerprint", fp)
		if len(c.ALPN) > 0 {
			p["alpn"] = c.ALPN
		}
	}
	tr := obj{}
	switch c.Transport {
	case "ws":
		opt(tr, "path", c.WSPath)
		if c.WSHost != "" {
			tr["headers"] = obj{"Host": c.WSHost}
		}
	case "grpc":
		tr["grpc-service-name"] = c.GRPCServiceName
	case "xhttp":
		opt(tr, "path", c.XHTTPPath)
		opt(tr, "host", c.XHTTPHost)
		opt(tr, "mode", c.XHTTPMode)
	default:
		return p
	}
	p["network"], p[c.Transport+"-opts"] = c.Transport, tr
	return p
}

// Keep administrator-defined groups and outbounds referenced by template rules.
// Generated entries replace same-name placeholders; their credentials and
// membership always come from the authorized endpoint list.
func mergeNamed(generated []obj, existing any, key string) []obj {
	used := make(map[string]bool)
	for _, entry := range generated {
		if name, ok := entry[key].(string); ok {
			used[name] = true
		}
	}
	entries, _ := existing.([]any)
	for _, v := range entries {
		entry, ok := v.(obj)
		if !ok {
			continue
		}
		name, _ := entry[key].(string)
		if name != "" && !used[name] {
			used[name] = true
			generated = append(generated, entry)
		}
	}
	return generated
}

// RenderWithCount reports the number of authorized endpoints represented in
// the output. Generated groups and custom template outbounds are excluded.
func RenderWithCount(format string, eps []Endpoint, tmpl string) ([]byte, int, error) {
	return RenderWithOptions(format, eps, tmpl, RenderOptions{})
}

func RenderWithOptions(format string, eps []Endpoint, tmpl string, opts RenderOptions) ([]byte, int, error) {
	if format == "uri" || format == "base64" {
		lines := make([]string, 0, len(eps))
		for _, e := range eps {
			if e.DialerProxy == "" {
				lines = append(lines, e.URI())
			}
		}
		b := []byte(strings.Join(lines, "\n"))
		if format == "base64" {
			b = []byte(base64.StdEncoding.EncodeToString(b))
		}
		return b, len(lines), nil
	}
	switch format {
	case "mihomo", "egern", "surge", "loon", "singbox":
	default:
		return nil, 0, errors.New("unknown format")
	}
	rendered, groups := clientNodes(format, eps)
	return renderClientNodes(format, rendered, groups, tmpl, opts, nil)
}

func renderClientNodes(format string, rendered []clientNode, groups proxyGroups, tmpl string, opts RenderOptions, visual []obj) ([]byte, int, error) {
	if (format == "mihomo" || format == "singbox") && strings.TrimSpace(tmpl) == "" && !opts.visualGroups {
		groups.selectFavorites(rendered)
	}
	var regions []regionGroup
	if opts.AutoRegionGroups {
		regions = buildRegionGroups(rendered)
		if len(regions) > 0 {
			regionNames := make([]string, len(regions))
			for i, rg := range regions {
				regionNames[i] = rg.Name
			}
			// Insert region groups immediately after Auto in PROXY selector.
			if len(groups.selector) > 0 && groups.selector[0] == "Auto" {
				groups.selector = append(append([]string{"Auto"}, regionNames...), groups.selector[1:]...)
			} else {
				groups.selector = append(regionNames, groups.selector...)
			}
		}
	}
	if format == "surge" || format == "loon" {
		return renderProfileWithTemplate(format, rendered, regions, tmpl), len(rendered), nil
	}
	cfg := obj{}
	nodes := make([]obj, 0, len(rendered))
	for _, node := range rendered {
		nodes = append(nodes, node.config)
	}
	const testURL = "https://www.gstatic.com/generate_204"
	if format == "egern" {
		cfg["rules"] = []obj{{"default": obj{"policy": "PROXY"}}}
		if strings.TrimSpace(tmpl) != "" {
			parsed, err := parseCachedTemplate("egern", tmpl)
			if err != nil {
				return nil, 0, err
			}
			for k, v := range parsed {
				cfg[k] = v
			}
		}
		policies := []obj{
			{"select": obj{"name": "PROXY", "policies": groups.selector}},
			{"auto_test": obj{"name": "Auto", "policies": groups.auto}},
		}
		for _, rg := range regions {
			policies = append(policies, obj{"auto_test": obj{"name": rg.Name, "policies": rg.Members}})
		}
		if len(groups.residential) > 0 {
			policies = append(policies, obj{"select": obj{"name": residentialGroup, "policies": groups.residential}})
		}
		cfg["proxies"] = nodes
		cfg["policy_groups"] = mergeEgernGroups(policies, cfg["policy_groups"])
		data, err := yaml.Marshal(cfg)
		return data, len(nodes), err
	}
	for _, group := range visual {
		if group["name"] == "Auto" || group["tag"] == "Auto" {
			groups.auto = nil
			break
		}
	}
	if format == "mihomo" {
		cfg["mixed-port"] = 7890
		cfg["mode"] = "rule"
		cfg["rules"] = []string{"MATCH,PROXY"}
		if strings.TrimSpace(tmpl) != "" {
			parsed, err := parseCachedTemplate("mihomo", tmpl)
			if err != nil {
				return nil, 0, err
			}
			for k, v := range parsed {
				cfg[k] = v
			}
		}
		cfg["proxies"] = nodes
		generated := []obj{
			{"name": "PROXY", "type": "select", "proxies": groups.selector},
		}
		if len(groups.auto) > 0 {
			generated = append(generated, obj{"name": "Auto", "type": "url-test", "proxies": groups.auto, "url": testURL, "interval": 300})
		}
		for _, source := range groups.sources {
			generated = append(generated, obj{"name": source.Name, "type": "select", "proxies": source.Members})
		}
		for _, rg := range regions {
			generated = append(generated, obj{"name": rg.Name, "type": "url-test", "proxies": rg.Members, "url": testURL, "interval": 300})
		}
		if len(groups.residential) > 0 {
			generated = append(generated, obj{"name": residentialGroup, "type": "select", "proxies": groups.residential})
		}
		cfg["proxy-groups"] = mergeNamed(append(visual, generated...), cfg["proxy-groups"], "name")
		data, err := yaml.Marshal(cfg)
		return data, len(nodes), err
	}
	cfg["inbounds"] = []obj{{"type": "mixed", "tag": "mixed-in", "listen": "127.0.0.1", "listen_port": 2080}}
	cfg["route"] = obj{"final": "PROXY"}
	if strings.TrimSpace(tmpl) != "" {
		parsed, err := parseCachedTemplate("singbox", tmpl)
		if err != nil {
			return nil, 0, err
		}
		for k, v := range parsed {
			cfg[k] = v
		}
	}
	out := []obj{
		{"type": "selector", "tag": "PROXY", "outbounds": groups.selector},
	}
	if len(groups.auto) > 0 {
		out = append(out, obj{"type": "urltest", "tag": "Auto", "url": testURL, "interval": "5m", "outbounds": groups.auto})
	}
	for _, source := range groups.sources {
		out = append(out, obj{"type": "selector", "tag": source.Name, "outbounds": source.Members})
	}
	for _, rg := range regions {
		out = append(out, obj{"type": "urltest", "tag": rg.Name, "url": testURL, "interval": "5m", "outbounds": rg.Members})
	}
	if len(groups.residential) > 0 {
		out = append(out, obj{"type": "selector", "tag": residentialGroup, "outbounds": groups.residential})
	}
	out = append(append(out, nodes...), obj{"tag": "direct", "type": "direct"})
	cfg["outbounds"] = mergeNamed(append(visual, out...), cfg["outbounds"], "tag")
	data, err := json.MarshalIndent(cfg, "", "  ")
	return data, len(nodes), err
}

func mergeEgernGroups(generated []obj, existing any) []obj {
	extractName := func(item obj) string {
		for _, raw := range item {
			if m, ok := raw.(obj); ok {
				if name, ok := m["name"].(string); ok {
					return name
				}
			}
		}
		return ""
	}
	used := make(map[string]bool)
	for _, entry := range generated {
		if n := extractName(entry); n != "" {
			used[n] = true
		}
	}
	entries, _ := existing.([]any)
	for _, v := range entries {
		entry, ok := v.(obj)
		if !ok {
			continue
		}
		if n := extractName(entry); n != "" && !used[n] {
			used[n] = true
			generated = append(generated, entry)
		}
	}
	return generated
}
