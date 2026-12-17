package sub

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	"gopkg.in/yaml.v3"
)

// ParseExternalImport accepts Clash/Mihomo YAML subscriptions, sing-box JSON
// subscriptions, Base64-encoded proxy URI lists, or plain multi-line proxy URIs.
func ParseExternalImport(content string) ([]model.ExternalNode, []string) {
	trimmed := strings.TrimSpace(strings.TrimPrefix(content, "\uFEFF"))
	if trimmed == "" {
		return []model.ExternalNode{}, []string{}
	}
	if nodes, errs, ok := parseSingboxJSON(trimmed); ok {
		return nodes, errs
	}
	if nodes, errs, ok := parseClashYAML(trimmed); ok {
		return nodes, errs
	}
	return ParseExternalURIs(trimmed)
}

var infoBandwidthPattern = regexp.MustCompile(`(?i)\b\d+(?:\.\d+)?\s*(?:kb|mb|gb|tb)\s*[|/]\s*\d+(?:\.\d+)?\s*(?:kb|mb|gb|tb)\b`)

// IsAirportInfoNode reports whether a node name looks like a non-proxy
// informational placeholder inserted by subscription providers (traffic, expiry, notices).
func IsAirportInfoNode(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	if infoBandwidthPattern.MatchString(lower) {
		return true
	}
	for _, kw := range []string{
		"traffic reset", "expire date", "expired", "remaining traffic", "reset day",
		"剩余流量", "套餐到期", "到期时间", "过期时间", "距离下次重置", "流量重置",
		"官网", "最新网址", "防失联", "群组", "客服", "续费", "公告", "使用说明",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func supportsTLSInsecure(protocol, security string) bool {
	switch protocol {
	case "trojan", "hysteria2", "tuic", "anytls":
		return security == "" || security == "tls"
	default:
		return security == "tls"
	}
}

// ApplyForceInsecure enables skip-cert-verify / insecure on TLS-backed node configs.
func ApplyForceInsecure(nodes []model.ExternalNode) {
	for i := range nodes {
		var cfg model.ExternalNodeConfig
		if json.Unmarshal([]byte(nodes[i].ConfigJSON), &cfg) != nil {
			continue
		}
		if !supportsTLSInsecure(nodes[i].Protocol, cfg.Security) {
			continue
		}
		cfg.Insecure = true
		if b, err := json.Marshal(cfg); err == nil {
			nodes[i].ConfigJSON = string(b)
		}
	}
}

type clashDocument struct {
	Proxies []map[string]any `yaml:"proxies"`
}

func parseClashYAML(content string) ([]model.ExternalNode, []string, bool) {
	if !strings.Contains(content, "proxies:") {
		return nil, nil, false
	}
	var doc clashDocument
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil || len(doc.Proxies) == 0 {
		return nil, nil, false
	}
	nodes := make([]model.ExternalNode, 0, len(doc.Proxies))
	errs := []string{}
	for i, raw := range doc.Proxies {
		node, err := parseClashProxy(raw)
		if err != nil {
			name := yamlString(raw["name"])
			if name != "" {
				errs = append(errs, fmt.Sprintf("proxy %q: %s", name, err))
			} else {
				errs = append(errs, fmt.Sprintf("proxy #%d: %s", i+1, err))
			}
			continue
		}
		nodes = append(nodes, node)
	}
	return nodes, errs, true
}

var clashMappedKeys = map[string]bool{
	"name": true, "type": true, "server": true, "port": true,
	"uuid": true, "password": true, "cipher": true, "flow": true,
	"tls": true, "sni": true, "servername": true, "alpn": true,
	"skip-cert-verify": true, "skip_cert_verify": true, "insecure": true,
	"allow-insecure": true, "allowInsecure": true, "tls-skip-cert-verify": true,
	"client-fingerprint": true, "fingerprint": true,
	"network": true, "ws-opts": true, "grpc-opts": true, "xhttp-opts": true,
	"reality-opts": true, "obfs": true, "obfs-password": true,
	"up": true, "down": true, "congestion-controller": true,
	"ports": true, "hop-interval": true,
	// Exclude group/proxy-chain references that may not exist in OrbisHub templates.
	"dialer-proxy": true,
}

func parseClashProxy(m map[string]any) (model.ExternalNode, error) {
	typ := strings.ToLower(strings.TrimSpace(yamlString(m["type"])))
	name := strings.TrimSpace(yamlString(m["name"]))
	host := strings.TrimSpace(yamlString(m["server"]))
	port := yamlInt(m["port"])
	n := model.ExternalNode{
		Name:    name,
		Host:    host,
		Port:    port,
		Enabled: true,
		Tags:    []string{},
	}
	if n.Name == "" && host != "" && port > 0 {
		n.Name = net.JoinHostPort(host, strconv.Itoa(port))
	}
	var c model.ExternalNodeConfig
	c.Insecure = yamlBool(m["skip-cert-verify"]) ||
		yamlBool(m["skip_cert_verify"]) ||
		yamlBool(m["insecure"]) ||
		yamlBool(m["allow-insecure"]) ||
		yamlBool(m["allowInsecure"]) ||
		yamlBool(m["tls-skip-cert-verify"])
	if tlsMap, ok := yamlMap(m["tls"]); ok {
		if yamlBool(tlsMap["insecure"]) || yamlBool(tlsMap["skip-cert-verify"]) {
			c.Insecure = true
		}
	}
	c.Fingerprint = yamlString(m["client-fingerprint"])
	c.CertFingerprint = strings.TrimSpace(yamlString(m["fingerprint"]))
	c.ALPN = yamlStringSlice(m["alpn"])

	netType := strings.ToLower(strings.TrimSpace(yamlString(m["network"])))
	switch netType {
	case "", "tcp":
		c.Transport = "tcp"
	case "udp", "ws", "grpc", "xhttp":
		c.Transport = netType
	default:
		return n, fmt.Errorf("unsupported transport %q", netType)
	}
	if wsOpts, ok := yamlMap(m["ws-opts"]); ok && (netType == "ws" || (netType == "" && len(wsOpts) > 0)) {
		c.Transport = "ws"
		c.WSPath = yamlString(wsOpts["path"])
		if headers, ok := yamlMap(wsOpts["headers"]); ok {
			c.WSHost = yamlString(headers["Host"])
			if c.WSHost == "" {
				c.WSHost = yamlString(headers["host"])
			}
		}
	}
	if grpcOpts, ok := yamlMap(m["grpc-opts"]); ok && (netType == "grpc" || (netType == "" && len(grpcOpts) > 0)) {
		c.Transport = "grpc"
		c.GRPCServiceName = yamlString(grpcOpts["grpc-service-name"])
	}
	if xhttpOpts, ok := yamlMap(m["xhttp-opts"]); ok && (netType == "xhttp" || (netType == "" && len(xhttpOpts) > 0)) {
		c.Transport = "xhttp"
		c.XHTTPPath = yamlString(xhttpOpts["path"])
		c.XHTTPHost = yamlString(xhttpOpts["host"])
		c.XHTTPMode = yamlString(xhttpOpts["mode"])
	}

	sni := yamlString(m["servername"])
	if sni == "" {
		sni = yamlString(m["sni"])
	}
	c.SNI = sni

	switch typ {
	case "vless":
		n.Protocol = "vless"
		c.UUID = yamlString(m["uuid"])
		c.Flow = yamlString(m["flow"])
		if ropts, ok := yamlMap(m["reality-opts"]); ok && len(ropts) > 0 {
			c.Security = "reality"
			c.RealityPublicKey = yamlString(ropts["public-key"])
			c.RealityShortID = yamlString(ropts["short-id"])
		} else if yamlBool(m["tls"]) {
			c.Security = "tls"
		} else {
			c.Security = "none"
		}
	case "vmess":
		n.Protocol = "vmess"
		c.UUID = yamlString(m["uuid"])
		if yamlBool(m["tls"]) {
			c.Security = "tls"
		} else {
			c.Security = "none"
		}
	case "trojan":
		n.Protocol = "trojan"
		c.Password = yamlString(m["password"])
		c.Security = "tls"
	case "ss", "shadowsocks":
		n.Protocol = "shadowsocks"
		if yamlString(m["plugin"]) != "" {
			return n, errors.New("Shadowsocks plugins are not supported")
		}
		c.SSMethod = yamlString(m["cipher"])
		c.Password = yamlString(m["password"])
		c.Transport = "tcp"
		c.Security = "none"
	case "hysteria2", "hy2":
		n.Protocol = "hysteria2"
		c.Password = yamlString(m["password"])
		c.Hy2ObfsPass = yamlString(m["obfs-password"])
		c.Hy2UpMbps = parseBandwidthMbps(yamlString(m["up"]))
		c.Hy2DownMbps = parseBandwidthMbps(yamlString(m["down"]))
		c.Hy2HopPorts = strings.TrimSpace(yamlString(m["ports"]))
		if hi := yamlInt(m["hop-interval"]); hi >= 5 && hi <= 3600 {
			c.Hy2HopInterval = hi
		}
		c.Transport = "udp"
		c.Security = "tls"
	case "tuic":
		n.Protocol = "tuic"
		c.UUID = yamlString(m["uuid"])
		c.Password = yamlString(m["password"])
		c.TUICCongestion = yamlString(m["congestion-controller"])
		c.Transport = "udp"
		c.Security = "tls"
	case "anytls":
		n.Protocol = "anytls"
		c.Password = yamlString(m["password"])
		c.Transport = "tcp"
		c.Security = "tls"
	default:
		return n, fmt.Errorf("unsupported proxy protocol %q", typ)
	}

	// Preserve all unmapped Clash/Mihomo fields losslessly for Mihomo export.
	extra := map[string]any{}
	for k, v := range m {
		if clashMappedKeys[k] || v == nil {
			continue
		}
		extra[k] = sanitizeJSONValue(v)
	}
	if len(extra) > 0 {
		c.ClashExtra = extra
	}

	c, err := normalizeExternalConfig(n, c)
	if err != nil {
		return n, err
	}
	rawJSON, err := json.Marshal(c)
	if err != nil {
		return n, err
	}
	n.ConfigJSON = string(rawJSON)
	return n, nil
}

func parseSingboxJSON(content string) ([]model.ExternalNode, []string, bool) {
	if !strings.HasPrefix(content, "{") {
		return nil, nil, false
	}
	var doc struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal([]byte(content), &doc); err != nil || len(doc.Outbounds) == 0 {
		return nil, nil, false
	}
	nodes := make([]model.ExternalNode, 0, len(doc.Outbounds))
	errs := []string{}
	for _, ob := range doc.Outbounds {
		typ := strings.ToLower(strings.TrimSpace(yamlString(ob["type"])))
		switch typ {
		case "direct", "block", "dns", "selector", "urltest":
			continue
		}
		node, err := parseSingboxOutbound(ob, typ)
		if err != nil {
			tag := yamlString(ob["tag"])
			if tag != "" {
				errs = append(errs, fmt.Sprintf("outbound %q: %s", tag, err))
			} else {
				errs = append(errs, err.Error())
			}
			continue
		}
		nodes = append(nodes, node)
	}
	return nodes, errs, true
}

func parseSingboxOutbound(m map[string]any, typ string) (model.ExternalNode, error) {
	n := model.ExternalNode{
		Name:     strings.TrimSpace(yamlString(m["tag"])),
		Protocol: typ,
		Host:     strings.TrimSpace(yamlString(m["server"])),
		Port:     yamlInt(m["server_port"]),
		Enabled:  true,
		Tags:     []string{},
	}
	if n.Name == "" && n.Host != "" && n.Port > 0 {
		n.Name = net.JoinHostPort(n.Host, strconv.Itoa(n.Port))
	}
	var c model.ExternalNodeConfig
	if tlsMap, ok := yamlMap(m["tls"]); ok && yamlBool(tlsMap["enabled"]) {
		c.Security = "tls"
		c.SNI = yamlString(tlsMap["server_name"])
		c.Insecure = yamlBool(tlsMap["insecure"])
		c.ALPN = yamlStringSlice(tlsMap["alpn"])
		if utls, ok := yamlMap(tlsMap["utls"]); ok && yamlBool(utls["enabled"]) {
			c.Fingerprint = yamlString(utls["fingerprint"])
		}
		if reality, ok := yamlMap(tlsMap["reality"]); ok && yamlBool(reality["enabled"]) {
			c.Security = "reality"
			c.RealityPublicKey = yamlString(reality["public_key"])
			c.RealityShortID = yamlString(reality["short_id"])
		}
	}
	if raw := m["transport"]; raw != nil {
		tr, ok := yamlMap(raw)
		if !ok {
			return n, fmt.Errorf("invalid sing-box transport")
		}
		switch transport := strings.ToLower(yamlString(tr["type"])); transport {
		case "tcp":
			c.Transport = "tcp"
		case "ws":
			c.Transport = "ws"
			c.WSPath = yamlString(tr["path"])
			if h, ok := yamlMap(tr["headers"]); ok {
				c.WSHost = yamlString(h["Host"])
				if c.WSHost == "" {
					c.WSHost = yamlString(h["host"])
				}
			}
		case "grpc":
			c.Transport = "grpc"
			c.GRPCServiceName = yamlString(tr["service_name"])
		default:
			return n, fmt.Errorf("unsupported sing-box transport %q", transport)
		}
	}
	switch typ {
	case "vless":
		c.UUID = yamlString(m["uuid"])
		c.Flow = yamlString(m["flow"])
	case "vmess":
		c.UUID = yamlString(m["uuid"])
	case "trojan", "anytls":
		c.Password = yamlString(m["password"])
	case "shadowsocks":
		if yamlString(m["plugin"]) != "" {
			return n, errors.New("Shadowsocks plugins are not supported")
		}
		c.SSMethod = yamlString(m["method"])
		c.Password = yamlString(m["password"])
	case "hysteria2":
		c.Password = yamlString(m["password"])
		c.Hy2UpMbps = yamlInt(m["up_mbps"])
		c.Hy2DownMbps = yamlInt(m["down_mbps"])
		if obfs, ok := yamlMap(m["obfs"]); ok {
			c.Hy2ObfsPass = yamlString(obfs["password"])
		}
		if rawPorts := yamlStringSlice(m["server_ports"]); len(rawPorts) > 0 {
			ranges, normalized, err := spec.ParsePortHopRanges(strings.Join(rawPorts, ","))
			if err != nil {
				return n, err
			}
			c.Hy2HopPorts = normalized
			if n.Port == 0 && len(ranges) > 0 {
				n.Port = ranges[0].Start
				if n.Name == "" && n.Host != "" {
					n.Name = net.JoinHostPort(n.Host, strconv.Itoa(n.Port))
				}
			}
		}
		if rawInterval := strings.TrimSpace(yamlString(m["hop_interval"])); rawInterval != "" {
			if d, err := time.ParseDuration(rawInterval); err == nil {
				if sec := int(d.Seconds()); sec >= 5 && sec <= 3600 {
					c.Hy2HopInterval = sec
				}
			} else if sec := yamlInt(m["hop_interval"]); sec >= 5 && sec <= 3600 {
				c.Hy2HopInterval = sec
			}
		}
	case "tuic":
		c.UUID = yamlString(m["uuid"])
		c.Password = yamlString(m["password"])
		c.TUICCongestion = yamlString(m["congestion_control"])
	default:
		return n, fmt.Errorf("unsupported sing-box outbound type %q", typ)
	}
	c, err := normalizeExternalConfig(n, c)
	if err != nil {
		return n, err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return n, err
	}
	n.ConfigJSON = string(b)
	return n, nil
}

func sanitizeJSONValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = sanitizeJSONValue(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = sanitizeJSONValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = sanitizeJSONValue(item)
		}
		return out
	default:
		return v
	}
}

func yamlString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return ""
	}
}

func yamlInt(v any) int {
	switch x := v.(type) {
	case int:
		return x
	case int64:
		return int(x)
	case uint64:
		return int(x)
	case float64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}

func yamlBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return truthy(strings.TrimSpace(x))
	case int:
		return x != 0
	default:
		return false
	}
}

func yamlStringSlice(v any) []string {
	switch x := v.(type) {
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s := strings.TrimSpace(yamlString(item)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return x
	case string:
		return alpnList(x)
	default:
		return nil
	}
}

func yamlMap(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	if m, ok := v.(map[string]any); ok {
		return m, true
	}
	return nil, false
}

func parseBandwidthMbps(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	var digits strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		} else if digits.Len() > 0 {
			break
		}
	}
	if digits.Len() == 0 {
		return 0
	}
	n, _ := strconv.Atoi(digits.String())
	if strings.Contains(strings.ToLower(raw), "gbps") {
		n *= 1000
	}
	return n
}
