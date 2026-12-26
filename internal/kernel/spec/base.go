package spec

import (
	"bytes"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/model"
	"net"
	"slices"
	"strconv"
	"strings"
)

type Base struct{ Kind string }

func (b Base) Type() string { return b.Kind }

var (
	singboxCapabilities = Base{Kind: TypeSingbox}.buildCapabilities()
	xrayCapabilities    = Base{Kind: TypeXray}.buildCapabilities()
)

func (b Base) capabilities() Capabilities {
	if b.Kind == TypeXray {
		return xrayCapabilities
	}
	caps := singboxCapabilities
	caps.Type = b.Kind
	return caps
}

func (b Base) Capabilities() Capabilities {
	caps := b.capabilities()
	caps.Protocols = slices.Clone(caps.Protocols)
	for index := range caps.Protocols {
		protocol := &caps.Protocols[index]
		protocol.Networks = slices.Clone(protocol.Networks)
		protocol.MultiUserMethods = slices.Clone(protocol.MultiUserMethods)
		protocol.Transports = slices.Clone(protocol.Transports)
		for offset := range protocol.Transports {
			transport := &protocol.Transports[offset]
			transport.Securities = slices.Clone(transport.Securities)
		}
	}
	return caps
}

func (b Base) buildCapabilities() Capabilities {
	c := Capabilities{Type: b.Kind, Name: "sing-box", ReleaseRepo: "SagerNet/sing-box"}
	xr := b.Kind == TypeXray
	if xr {
		c.Name = "Xray-core"
		c.ReleaseRepo = "XTLS/Xray-core"
	}
	add := func(p, n string, transports []TransportCap) {
		v := ProtocolCap{Protocol: p, MultiUser: true, Networks: strings.Fields(n), Transports: transports}
		if p == "shadowsocks" {
			v.MultiUserMethods = []string{"2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm"}
		}
		c.Protocols = append(c.Protocols, v)
	}
	// Per-transport security matrix (R9): Reality is NOT supported over WebSocket
	// (Xray rejects "REALITY only supports RAW, XHTTP and gRPC for now"; sing-box
	// also requires direct TCP/gRPC transport for Reality).
	vlessTransports := []TransportCap{
		{Type: "tcp", Securities: []string{"none", "tls", "reality"}},
		{Type: "ws", Securities: []string{"none", "tls"}},
		{Type: "grpc", Securities: []string{"none", "tls", "reality"}},
	}
	if xr {
		vlessTransports = append(vlessTransports, TransportCap{Type: "xhttp", Securities: []string{"none", "tls", "reality"}})
	}
	add("vless", "tcp", vlessTransports)
	add("vmess", "tcp", []TransportCap{
		{Type: "tcp", Securities: []string{"none", "tls"}},
		{Type: "ws", Securities: []string{"none", "tls"}},
		{Type: "grpc", Securities: []string{"none", "tls"}},
	})
	add("trojan", "tcp", []TransportCap{
		{Type: "tcp", Securities: []string{"tls"}},
		{Type: "ws", Securities: []string{"tls"}},
		{Type: "grpc", Securities: []string{"tls"}},
	})
	add("shadowsocks", "tcp udp", []TransportCap{
		{Type: "tcp", Securities: []string{"none"}},
		{Type: "udp", Securities: []string{"none"}},
	})
	if !xr {
		add("hysteria2", "udp", []TransportCap{{Type: "udp", Securities: []string{"tls"}}})
		add("tuic", "udp", []TransportCap{{Type: "udp", Securities: []string{"tls"}}})
		add("anytls", "tcp", []TransportCap{{Type: "tcp", Securities: []string{"tls"}}})
	}
	return c
}

// SupportedCombination validates a (kernelType, protocol, transport, security)
// tuple against the shared capability matrix and optional installed kernel version.
func SupportedCombination(kernelType, protocol, transport, security, kernelVersion string) error {
	b := Base{Kind: kernelType}
	caps := b.capabilities()
	var matchedProto *ProtocolCap
	for i := range caps.Protocols {
		if caps.Protocols[i].Protocol == protocol {
			matchedProto = &caps.Protocols[i]
			break
		}
	}
	if matchedProto == nil {
		return fmt.Errorf("%s does not support protocol %q", caps.Name, protocol)
	}
	if transport == "" && len(matchedProto.Transports) > 0 {
		transport = matchedProto.Transports[0].Type
	}
	var matchedTrans *TransportCap
	for i := range matchedProto.Transports {
		if matchedProto.Transports[i].Type == transport {
			matchedTrans = &matchedProto.Transports[i]
			break
		}
	}
	if matchedTrans == nil {
		return fmt.Errorf("%s %s does not support transport %q", caps.Name, protocol, transport)
	}
	if security == "" && len(matchedTrans.Securities) > 0 {
		security = matchedTrans.Securities[0]
	}
	if !slices.Contains(matchedTrans.Securities, security) {
		return fmt.Errorf("%s %s over %s does not support security %q (supported: %s)",
			caps.Name, protocol, transport, security, strings.Join(matchedTrans.Securities, ", "))
	}
	if ver := strings.TrimSpace(kernelVersion); ver != "" {
		if kernelType == TypeSingbox && protocol == "anytls" && !versionAtLeast(ver, 1, 12, 0) {
			return fmt.Errorf("anytls requires sing-box >= 1.12.0 (installed: %s)", ver)
		}
		if kernelType == TypeXray && transport == "xhttp" && !versionAtLeast(ver, 24, 11, 30) {
			return fmt.Errorf("xhttp transport requires Xray >= 24.11.30 (installed: %s)", ver)
		}
	}
	return nil
}

func versionAtLeast(raw string, minMaj, minMin, minPatch int) bool {
	// Extract first semver/calver triple from strings like "sing-box version 1.14.10" or "Xray 26.11.9 (...)".
	for _, field := range strings.Fields(raw) {
		s := strings.TrimPrefix(strings.Trim(field, "(),;"), "v")
		parts := strings.Split(s, ".")
		if len(parts) < 2 {
			continue
		}
		maj, e1 := strconv.Atoi(parts[0])
		minor, e2 := strconv.Atoi(parts[1])
		if e1 != nil || e2 != nil {
			continue
		}
		patch := 0
		if len(parts) >= 3 {
			pStr := parts[2]
			if idx := strings.IndexAny(pStr, "-+"); idx >= 0 {
				pStr = pStr[:idx]
			}
			patch, _ = strconv.Atoi(pStr)
		}
		if maj != minMaj {
			return maj > minMaj
		}
		if minor != minMin {
			return minor > minMin
		}
		return patch >= minPatch
	}
	// If version string cannot be parsed (e.g., custom/dev build), don't block.
	return true
}
func (b Base) PortNetworks(i model.Inbound) []string {
	if i.Protocol == "shadowsocks" {
		var c InboundConfig
		if json.Unmarshal([]byte(i.ConfigJSON), &c) == nil && (c.Transport == "tcp" || c.Transport == "udp") {
			return []string{c.Transport}
		}
	}
	for _, p := range b.capabilities().Protocols {
		if p.Protocol == i.Protocol {
			return slices.Clone(p.Networks)
		}
	}
	return nil
}
func (b Base) Parse(i model.Inbound) (InboundConfig, error) {
	var c InboundConfig
	if i.ConfigJSON != "" {
		if err := json.Unmarshal([]byte(i.ConfigJSON), &c); err != nil {
			return c, err
		}
	}
	switch c.XHTTPMode {
	case "", "auto", "packet-up", "stream-up", "stream-one":
	default:
		return c, errors.New("invalid xhttp_mode")
	}
	if i.SharePort < 0 || i.SharePort > 65535 {
		return c, errors.New("invalid share port")
	}
	if strings.TrimSpace(i.ShareHost) != "" {
		if _, err := model.NormalizeConnectHost(i.ShareHost); err != nil {
			return c, fmt.Errorf("invalid share_host: %w", err)
		}
	}
	if c.DefaultUUID != "" {
		if _, err := uuid.Parse(c.DefaultUUID); err != nil {
			return c, errors.New("invalid default_uuid")
		}
	}
	if c.Hy2UpMbps < 0 || c.Hy2DownMbps < 0 {
		return c, errors.New("negative bandwidth")
	}
	if strings.TrimSpace(c.Hy2HopPorts) != "" || c.Hy2HopInterval != 0 {
		if i.Protocol != "hysteria2" {
			return c, errors.New("port hopping is only supported by hysteria2")
		}
		if c.Hy2HopInterval != 0 && (c.Hy2HopInterval < 5 || c.Hy2HopInterval > 3600) {
			return c, errors.New("hy2_hop_interval must be 0 or between 5 and 3600 seconds")
		}
		if strings.TrimSpace(c.Hy2HopPorts) != "" {
			_, normalized, err := ParsePortHopRanges(c.Hy2HopPorts)
			if err != nil {
				return c, err
			}
			c.Hy2HopPorts = normalized
		}
	}
	if i.Protocol == "shadowsocks" {
		if c.ServerPassword == "" {
			return c, errors.New("shadowsocks requires server_password")
		}
		switch c.SSMethod {
		case "aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305", "xchacha20-ietf-poly1305":
		case "2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
			key, e := base64.StdEncoding.DecodeString(c.ServerPassword)
			size := 32
			if c.SSMethod == "2022-blake3-aes-128-gcm" {
				size = 16
			}
			if e != nil || len(key) != size {
				return c, errors.New("invalid SS2022 server PSK")
			}
		default:
			return c, errors.New("unsupported shadowsocks method")
		}
	}
	if i.Port < 1 || i.Port > 65535 || i.Listen != "" && net.ParseIP(i.Listen) == nil {
		return c, errors.New("invalid listen address or port")
	}
	for _, p := range b.capabilities().Protocols {
		if p.Protocol != i.Protocol {
			continue
		}
		if c.Transport == "" {
			c.Transport = p.Transports[0].Type
		}
		for _, t := range p.Transports {
			if t.Type != c.Transport {
				continue
			}
			if c.Security == "" {
				c.Security = t.Securities[0]
			}
			if !slices.Contains(t.Securities, c.Security) {
				break
			}
			if c.Security == "tls" && i.CertID == nil {
				return c, errors.New("TLS requires cert_id")
			}
			if c.Flow != "" && (i.Protocol != "vless" || c.Transport != "tcp" || c.Security == "none" || c.Flow != "xtls-rprx-vision") {
				return c, errors.New("invalid flow")
			}
			if c.Security == "reality" {
				host, port, err := net.SplitHostPort(c.RealityDest)
				pn, pe := strconv.Atoi(port)
				if err != nil || pe != nil || host == "" || pn <= 0 || pn > 65535 || c.RealityPrivateKey == "" || len(c.RealityServerNames) == 0 {
					return c, errors.New("incomplete reality settings")
				}
				if _, derr := model.NormalizeConnectHost(host); derr != nil {
					return c, fmt.Errorf("invalid reality_dest host: %w", derr)
				}
				normSNIs, serr := model.NormalizeRealitySNIList(c.RealityServerNames)
				if serr != nil {
					return c, fmt.Errorf("invalid reality_server_names: %w", serr)
				}
				c.RealityServerNames = normSNIs
				for _, sid := range c.RealityShortIDs {
					if len(sid) > 16 || len(sid)%2 != 0 {
						return c, errors.New("invalid reality_short_ids entry")
					}
					for _, ch := range sid {
						if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
							return c, errors.New("invalid reality_short_ids entry")
						}
					}
				}
				if err := c.normalizeRealityKeys(); err != nil {
					return c, err
				}
			}
			if len(c.ExtraJSON) > 0 && string(bytes.TrimSpace(c.ExtraJSON)) != "null" {
				var extra map[string]any
				if err := json.Unmarshal(c.ExtraJSON, &extra); err != nil || extra == nil {
					return c, errors.New("extra_json must be an object")
				}
				for _, k := range []string{
					"listen", "port", "listen_port", "protocol", "type", "tag", "network",
					"settings", "users", "streamSettings",
					"tls", "transport", "method", "password", "obfs", "padding_scheme", "congestion_control",
				} {
					if _, ok := extra[k]; ok {
						return c, fmt.Errorf("reserved extra_json field %s", k)
					}
				}
			}
			return c, nil
		}
	}
	return c, errors.New("unsupported protocol, transport or security")
}
func IndividualSS(method string) bool {
	return method == "2022-blake3-aes-128-gcm" || method == "2022-blake3-aes-256-gcm"
}
func (b Base) ValidateInbound(i model.Inbound) error { _, e := b.Parse(i); return e }

func decodeRealityKey(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
		if key, err := enc.DecodeString(s); err == nil && len(key) == 32 {
			return key, nil
		}
	}
	return nil, errors.New("expected a base64-encoded 32-byte X25519 key")
}

func (c *InboundConfig) normalizeRealityKeys() error {
	raw, err := decodeRealityKey(c.RealityPrivateKey)
	if err != nil {
		return fmt.Errorf("reality_private_key: %w", err)
	}
	private, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return fmt.Errorf("reality_private_key: %w", err)
	}
	derived := private.PublicKey().Bytes()
	if c.RealityPublicKey != "" {
		provided, err := decodeRealityKey(c.RealityPublicKey)
		if err != nil {
			return fmt.Errorf("reality_public_key: %w", err)
		}
		if !bytes.Equal(derived, provided) {
			return errors.New("reality_public_key does not match reality_private_key")
		}
	}
	c.RealityPrivateKey = base64.RawURLEncoding.EncodeToString(raw)
	c.RealityPublicKey = base64.RawURLEncoding.EncodeToString(derived)
	return nil
}

// Preserve extension fields when filling in normalized host, SNIs, and key pair on save or restore.
func (b Base) NormalizeInbound(i *model.Inbound) error {
	if strings.TrimSpace(i.ShareHost) != "" {
		normHost, err := model.NormalizeConnectHost(i.ShareHost)
		if err != nil {
			return fmt.Errorf("invalid share_host: %w", err)
		}
		i.ShareHost = normHost
	} else {
		i.ShareHost = ""
	}
	c, err := b.Parse(*i)
	if err != nil || c.Security != "reality" {
		return err
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal([]byte(i.ConfigJSON), &config); err != nil {
		return err
	}
	priv, _ := json.Marshal(c.RealityPrivateKey)
	pub, _ := json.Marshal(c.RealityPublicKey)
	snis, _ := json.Marshal(c.RealityServerNames)
	if bytes.Equal(config["reality_private_key"], priv) &&
		bytes.Equal(config["reality_public_key"], pub) &&
		bytes.Equal(config["reality_server_names"], snis) {
		return nil
	}
	config["reality_private_key"], config["reality_public_key"] = priv, pub
	config["reality_server_names"] = snis
	updated, err := json.Marshal(config)
	if err == nil {
		i.ConfigJSON = string(updated)
	}
	return err
}
func Credentials(ctx RenderContext, i model.Inbound, c InboundConfig) []model.User {
	us := ctx.Users[i.ID]
	if i.RestrictedRelayID == 0 && len(us) == 0 && (c.DefaultUUID != "" || c.ServerPassword != "") {
		// Use the reserved service-identity namespace so even older agents
		// reporting names cannot charge a real account named "default".
		return []model.User{{Username: "@orbishub-relay:default", UUID: c.DefaultUUID, Password: c.ServerPassword}}
	}
	// SS2022 AES requires fixed-size identity keys. Preserve explicit PSKs and
	// derive a method-sized identity from an ordinary generated user password.
	if i.Protocol == "shadowsocks" && strings.HasPrefix(c.SSMethod, "2022-blake3-aes-") {
		size := 32
		if c.SSMethod == "2022-blake3-aes-128-gcm" {
			size = 16
		}
		us = slices.Clone(us)
		for j := range us {
			pass := us[j].Password
			if key, e := base64.StdEncoding.DecodeString(pass); e != nil || len(key) != size {
				key := sha256.Sum256([]byte(pass))
				us[j].Password = base64.StdEncoding.EncodeToString(key[:size])
			}
		}
	}
	return us
}
func (b Base) ExportEndpoints(ctx ExportContext) ([]ProxyEndpoint, error) {
	out := []ProxyEndpoint{}
	for _, i := range ctx.Inbounds {
		if !i.Enabled || i.KernelType != b.Kind {
			continue
		}
		c, e := b.Parse(i)
		if e != nil {
			return nil, e
		}
		us := Credentials(ctx, i, c)
		host, port := i.ShareHost, i.SharePort
		if host == "" {
			host = ctx.Node.Host
		}
		if norm, ok := model.IsConnectableHost(host); ok {
			host = norm
		}
		if port == 0 {
			port = i.Port
		}
		for _, u := range us {
			pass := u.Password
			if i.Protocol == "shadowsocks" {
				if strings.HasPrefix(c.SSMethod, "2022-blake3-aes-") && len(ctx.Users[i.ID]) > 0 {
					pass = c.ServerPassword + ":" + pass
				} else {
					pass = c.ServerPassword
				}
			}
			client := c
			client.RealityPrivateKey = ""
			client.ServerPassword = ""
			client.DefaultUUID = ""
			client.ExtraJSON = nil
			id := u.UUID
			switch i.Protocol {
			case "vless", "vmess":
				pass = ""
			case "tuic":
			default:
				id = ""
			}
			out = append(out, ProxyEndpoint{i.Name, i.Protocol, host, port, id, pass, client})
		}
	}
	return out, nil
}
func Merge(dst map[string]any, raw json.RawMessage) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, &dst)
}
