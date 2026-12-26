package sub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
)

func decodeBase64(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if data, err := enc.DecodeString(s); err == nil {
			return data, nil
		}
	}
	return nil, errors.New("invalid base64")
}

// ParseExternalURIs processes each line independently. Diagnostics omit the
// original URI because it contains proxy credentials.
func ParseExternalURIs(content string) ([]model.ExternalNode, []string) {
	content = strings.TrimPrefix(content, "\uFEFF")
	if !strings.Contains(content, "://") {
		if data, err := decodeBase64(strings.Join(strings.Fields(content), "")); err == nil && utf8.Valid(data) {
			content = strings.TrimPrefix(string(data), "\uFEFF")
		}
	}
	nodes, problems := []model.ExternalNode{}, []string{}
	for i, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		node, err := parseExternalURI(line)
		if err != nil {
			problems = append(problems, fmt.Sprintf("line %d: %s", i+1, err))
			continue
		}
		nodes = append(nodes, node)
	}
	return nodes, problems
}

func parseExternalURI(line string) (model.ExternalNode, error) {
	scheme, body, ok := strings.Cut(line, "://")
	n := model.ExternalNode{Protocol: strings.ToLower(scheme), RawURI: line, Enabled: true, Tags: []string{}}
	if !ok || body == "" {
		return n, errors.New("expected a proxy share URI")
	}
	var cfg model.ExternalNodeConfig
	var err error
	switch n.Protocol {
	case "vmess":
		err = parseVMess(body, &n, &cfg)
	case "ss":
		n.Protocol = "shadowsocks"
		err = parseShadowsocks(body, &n, &cfg)
	case "hy2", "hysteria2", "tuic", "anytls", "trojan", "vless":
		if n.Protocol == "hy2" {
			n.Protocol = "hysteria2"
		}
		err = parseShareURL(line, &n, &cfg)
	default:
		err = errors.New("unsupported proxy protocol")
	}
	if err != nil {
		return n, err
	}
	if n.Name == "" {
		n.Name = net.JoinHostPort(n.Host, strconv.Itoa(n.Port))
	}
	cfg, err = normalizeExternalConfig(n, cfg)
	if err != nil {
		return n, err
	}
	b, err := json.Marshal(cfg)
	n.ConfigJSON = string(b)
	return n, err
}

func parseShareAddress(u *url.URL, n *model.ExternalNode) error {
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 || u.Hostname() == "" {
		return errors.New("expected a host and a port from 1 to 65535")
	}
	n.Host, n.Port, n.Name = u.Hostname(), int(port), u.Fragment
	return nil
}

func truthy(s string) bool {
	return s == "1" || strings.EqualFold(s, "true")
}

func alpnList(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
}

func hysteriaAuthority(line string) (string, string, error) {
	prefix, rest, found := strings.Cut(line, "://")
	if !found {
		return line, "", errors.New("missing hysteria2 authority")
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	authority := rest[:end]
	hostStart := strings.LastIndexByte(authority, '@') + 1
	address := authority[hostStart:]
	colon := strings.LastIndexByte(address, ':')
	if colon < 0 || colon < strings.LastIndexByte(address, ']') {
		return prefix + "://" + authority + ":443" + rest[end:], "", nil
	}
	ports := address[colon+1:]
	if !strings.ContainsAny(ports, ",-") {
		return line, "", nil
	}
	ranges, normalized, err := spec.ParsePortHopRanges(ports)
	if err != nil || len(ranges) == 0 {
		return line, "", errors.New("invalid hysteria2 port list")
	}
	return prefix + "://" + authority[:hostStart+colon+1] + strconv.Itoa(ranges[0].Start) + rest[end:], normalized, nil
}

func parseShareURL(line string, n *model.ExternalNode, c *model.ExternalNodeConfig) error {
	if n.Protocol == "hysteria2" {
		var err error
		line, c.Hy2HopPorts, err = hysteriaAuthority(line)
		if err != nil {
			return err
		}
	}
	u, err := url.Parse(line)
	if err != nil {
		return errors.New("invalid share URI address or escaping")
	}
	if err = parseShareAddress(u, n); err != nil {
		return err
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return errors.New("invalid share URI query")
	}
	c.Security, c.SNI, c.Fingerprint, c.ALPN = q.Get("security"), q.Get("sni"), q.Get("fp"), alpnList(q.Get("alpn"))
	c.Insecure = truthy(q.Get("allowInsecure")) || truthy(q.Get("insecure")) || truthy(q.Get("skip-cert-verify"))
	c.Transport, c.Flow = q.Get("type"), q.Get("flow")
	c.RealityPublicKey, c.RealityShortID = q.Get("pbk"), q.Get("sid")
	switch c.Transport {
	case "ws":
		c.WSPath, c.WSHost = q.Get("path"), q.Get("host")
	case "grpc":
		c.GRPCServiceName = q.Get("serviceName")
	case "xhttp":
		c.XHTTPPath, c.XHTTPHost, c.XHTTPMode = q.Get("path"), q.Get("host"), q.Get("mode")
	}
	switch n.Protocol {
	case "vless":
		c.UUID = u.User.Username()
	case "tuic":
		c.UUID = u.User.Username()
		c.Password, _ = u.User.Password()
		c.TUICCongestion = q.Get("congestion_control")
	default:
		c.Password = u.User.Username()
		if rest, ok := u.User.Password(); ok {
			c.Password += ":" + rest
		}
	}
	if n.Protocol == "hysteria2" {
		c.Hy2ObfsPass = q.Get("obfs-password")
		c.Hy2ObfsType = strings.ToLower(strings.TrimSpace(q.Get("obfs")))
		if mp := strings.TrimSpace(q.Get("mport")); mp != "" && c.Hy2HopPorts == "" {
			c.Hy2HopPorts = mp
		} else if mp := strings.TrimSpace(q.Get("ports")); mp != "" && c.Hy2HopPorts == "" {
			c.Hy2HopPorts = mp
		}
		for key, target := range map[string]*int{"upmbps": &c.Hy2UpMbps, "downmbps": &c.Hy2DownMbps} {
			if value := q.Get(key); value != "" {
				*target, err = strconv.Atoi(value)
				if err != nil {
					return errors.New("invalid hysteria2 bandwidth")
				}
			}
		}
	}
	return nil
}

func parseVMess(body string, n *model.ExternalNode, c *model.ExternalNodeConfig) error {
	data, err := decodeBase64(body)
	if err != nil {
		return errors.New("invalid VMess base64")
	}
	// json.Number accepts both numeric and quoted port values.
	var v struct {
		Ps, Add, ID, Net, Path, Host, TLS, SNI, ALPN, FP string
		Port                                             json.Number
		AllowInsecure                                    json.RawMessage
	}
	if err = json.Unmarshal(data, &v); err != nil {
		return errors.New("invalid VMess JSON")
	}
	n.Host = strings.Trim(strings.TrimSpace(v.Add), "[]")
	n.Name = v.Ps
	n.Port, err = strconv.Atoi(strings.TrimSpace(v.Port.String()))
	if err != nil {
		return errors.New("invalid VMess port")
	}
	c.UUID = v.ID
	c.Transport = strings.ToLower(strings.TrimSpace(v.Net))
	c.Security = strings.ToLower(strings.TrimSpace(v.TLS))
	c.SNI = v.SNI
	c.Fingerprint, c.ALPN = v.FP, alpnList(v.ALPN)
	c.Insecure = truthy(strings.Trim(string(v.AllowInsecure), "\""))
	switch c.Transport {
	case "ws":
		c.WSPath, c.WSHost = v.Path, v.Host
	case "grpc":
		c.GRPCServiceName = v.Path
	}
	return nil
}

func parseShadowsocks(body string, n *model.ExternalNode, c *model.ExternalNodeConfig) error {
	main, fragment, _ := strings.Cut(body, "#")
	name, err := url.PathUnescape(fragment)
	if err != nil {
		return errors.New("invalid Shadowsocks name")
	}
	main, query, _ := strings.Cut(main, "?")
	options, err := url.ParseQuery(query)
	if err != nil {
		return errors.New("invalid Shadowsocks query")
	}
	if options.Has("plugin") {
		return errors.New("Shadowsocks plugins are not supported")
	}
	var auth, address string
	if idx := strings.LastIndexByte(main, '@'); idx >= 0 {
		auth, address = main[:idx], main[idx+1:]
		auth, err = url.PathUnescape(auth)
		if err == nil && !strings.Contains(auth, ":") {
			var decoded []byte
			decoded, err = decodeBase64(auth)
			auth = string(decoded)
		}
		if err != nil {
			return errors.New("invalid Shadowsocks credentials")
		}
		address = strings.TrimSuffix(address, "/")
	} else {
		decoded, err := decodeBase64(main)
		if err != nil {
			return errors.New("invalid Shadowsocks base64")
		}
		legacy := string(decoded)
		i := strings.LastIndexByte(legacy, '@')
		if i < 0 {
			return errors.New("missing Shadowsocks address")
		}
		auth, address = legacy[:i], legacy[i+1:]
	}
	c.SSMethod, c.Password, _ = strings.Cut(auth, ":")
	u, err := url.Parse("ss://" + address)
	if err != nil || u.Path != "" || u.User != nil {
		return errors.New("invalid Shadowsocks address")
	}
	u.Fragment = name
	return parseShareAddress(u, n)
}

func normalizeExternalConfig(n model.ExternalNode, c model.ExternalNodeConfig) (model.ExternalNodeConfig, error) {
	if n.Port < 1 || n.Port > 65535 || n.Host == "" || strings.ContainsAny(n.Host, "/?#@[]") ||
		strings.IndexFunc(n.Host, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return c, errors.New("invalid host or port")
	}
	if strings.Contains(n.Host, ":") {
		if _, err := netip.ParseAddr(n.Host); err != nil {
			return c, errors.New("invalid IPv6 host")
		}
	}
	if c.Hy2ObfsType != "" {
		if n.Protocol != "hysteria2" || (c.Hy2ObfsType != "salamander" && c.Hy2ObfsType != "gecko") || c.Hy2ObfsPass == "" {
			return c, errors.New("invalid hysteria2 obfs type or missing password")
		}
		if c.Hy2ObfsType == "salamander" {
			c.Hy2ObfsType = ""
		}
	}
	if c.Hy2DownMbps < 0 || c.Hy2UpMbps < 0 {
		return c, errors.New("negative hysteria2 bandwidth")
	}
	if c.Hy2HopPorts != "" {
		_, normalized, err := spec.ParsePortHopRanges(c.Hy2HopPorts)
		if err != nil {
			return c, err
		}
		c.Hy2HopPorts = normalized
	}
	transport, security := "tcp", "none"
	switch n.Protocol {
	case "vless", "vmess":
		if c.UUID == "" {
			return c, errors.New("missing UUID")
		}
	case "tuic":
		if c.UUID == "" || c.Password == "" {
			return c, errors.New("TUIC requires a UUID and password")
		}
		transport, security = "udp", "tls"
	case "shadowsocks":
		if c.SSMethod == "" || c.Password == "" {
			return c, errors.New("Shadowsocks requires a method and password")
		}
	case "hysteria2", "trojan", "anytls":
		if c.Password == "" {
			return c, errors.New("missing password")
		}
		security = "tls"
		if n.Protocol == "hysteria2" {
			transport = "udp"
		}
	default:
		return c, errors.New("unsupported proxy protocol")
	}
	if c.Security == "" {
		c.Security = security
	}
	if c.Transport == "" {
		c.Transport = transport
	}
	return c, nil
}

func ExternalNodeToEndpoint(n model.ExternalNode) (Endpoint, error) {
	var c model.ExternalNodeConfig
	raw := []byte(n.ConfigJSON)
	// Older backups may carry only the share URI and an empty config object.
	var compact bytes.Buffer
	if n.RawURI != "" && json.Compact(&compact, raw) == nil && compact.String() == "{}" {
		parsed, err := parseExternalURI(n.RawURI)
		if err != nil || parsed.Protocol != n.Protocol {
			return Endpoint{}, errors.New("invalid original share URI for external protocol")
		}
		raw = []byte(parsed.ConfigJSON)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return Endpoint{}, errors.New("invalid external config JSON")
	}
	c, err := normalizeExternalConfig(n, c)
	if err != nil {
		return Endpoint{}, err
	}
	cfg := kernel.InboundConfig{
		Transport: c.Transport, WSPath: c.WSPath, WSHost: c.WSHost, GRPCServiceName: c.GRPCServiceName,
		XHTTPPath: c.XHTTPPath, XHTTPHost: c.XHTTPHost, XHTTPMode: c.XHTTPMode,
		Security: c.Security, SNI: c.SNI, ALPN: c.ALPN, RealityPublicKey: c.RealityPublicKey,
		Fingerprint: c.Fingerprint, Flow: c.Flow, SSMethod: c.SSMethod, Hy2UpMbps: c.Hy2UpMbps,
		Hy2DownMbps: c.Hy2DownMbps, Hy2ObfsPass: c.Hy2ObfsPass, Hy2HopPorts: c.Hy2HopPorts,
		Hy2HopInterval: c.Hy2HopInterval, TUICCongestion: c.TUICCongestion,
	}
	if c.RealityShortID != "" {
		cfg.RealityShortIDs = []string{c.RealityShortID}
	}
	ep := kernel.ProxyEndpoint{Name: n.Name, Protocol: n.Protocol, Host: n.Host, Port: n.Port, UUID: c.UUID, Password: c.Password, Config: cfg}
	return Endpoint{ProxyEndpoint: ep, Hy2ObfsType: c.Hy2ObfsType, Source: "external", SubscriptionName: n.SubscriptionName, Insecure: c.Insecure, CertFingerprint: c.CertFingerprint, ClashExtra: c.ClashExtra, Node: model.Node{Name: n.Name, Tags: n.Tags}}, nil
}
