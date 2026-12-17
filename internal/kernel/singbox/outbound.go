package singbox

import (
	"fmt"
	"net"
	"strconv"

	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
)

// ClientOutbound builds the same client configuration for subscriptions and entry servers.
func ClientOutbound(ep spec.ProxyEndpoint, tag string, insecure bool) map[string]any {
	c := ep.Config
	out := obj{"type": ep.Protocol, "tag": tag, "server": ep.Host, "server_port": ep.Port}
	switch ep.Protocol {
	case "vless":
		out["uuid"] = ep.UUID
		if c.Flow != "" {
			out["flow"] = c.Flow
		}
	case "vmess":
		out["uuid"], out["security"] = ep.UUID, "auto"
	case "shadowsocks":
		out["method"], out["password"] = c.SSMethod, ep.Password
	case "tuic":
		out["uuid"], out["password"] = ep.UUID, ep.Password
		if c.TUICCongestion != "" {
			out["congestion_control"] = c.TUICCongestion
		}
	case "hysteria2":
		out["password"] = ep.Password
		if c.Hy2ObfsPass != "" {
			out["obfs"] = obj{"type": "salamander", "password": c.Hy2ObfsPass}
		}
		if c.Hy2UpMbps > 0 {
			out["up_mbps"] = c.Hy2UpMbps
		}
		if c.Hy2DownMbps > 0 {
			out["down_mbps"] = c.Hy2DownMbps
		}
		if ports := spec.SingboxServerPorts(c.Hy2HopPorts); len(ports) > 0 {
			delete(out, "server_port")
			out["server_ports"] = ports
			if c.Hy2HopInterval > 0 {
				out["hop_interval"] = fmt.Sprintf("%ds", c.Hy2HopInterval)
			}
		}
	case "anytls", "trojan":
		out["password"] = ep.Password
	}
	switch c.Transport {
	case "ws":
		tr := obj{"type": "ws", "path": c.WSPath}
		if c.WSHost != "" {
			tr["headers"] = obj{"Host": c.WSHost}
		}
		out["transport"] = tr
	case "grpc":
		out["transport"] = obj{"type": "grpc", "service_name": c.GRPCServiceName}
	}
	if c.Security == "tls" || c.Security == "reality" {
		tls := obj{"enabled": true}
		if sni := ep.ServerName(); sni != "" {
			tls["server_name"] = sni
		}
		if insecure {
			tls["insecure"] = true
		}
		if len(c.ALPN) > 0 {
			tls["alpn"] = c.ALPN
		}
		fp := c.Fingerprint
		if c.Security == "reality" {
			reality := obj{"enabled": true, "public_key": c.RealityPublicKey}
			if len(c.RealityShortIDs) > 0 {
				reality["short_id"] = c.RealityShortIDs[0]
			}
			tls["reality"] = reality
			if fp == "" {
				fp = "chrome"
			}
		}
		if fp != "" && ep.Protocol != "hysteria2" && ep.Protocol != "tuic" {
			tls["utls"] = obj{"enabled": true, "fingerprint": fp}
		}
		out["tls"] = tls
	}
	return out
}

func wireguardEndpoint(tag string, u *model.NodeUnlockConfig) (obj, error) {
	host, rawPort, err := net.SplitHostPort(u.WGEndpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid WireGuard endpoint: %w", err)
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || host == "" || port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid WireGuard endpoint")
	}
	mtu := u.WGMTU
	if mtu == 0 {
		mtu = 1280
	}
	peer := obj{
		"address":     host,
		"port":        port,
		"public_key":  u.WGPeerPubKey,
		"allowed_ips": []string{"0.0.0.0/0", "::/0"},
	}
	if len(u.WGReserved) > 0 {
		peer["reserved"] = u.WGReserved
	}
	return obj{
		"type":        "wireguard",
		"tag":         tag,
		"address":     u.WGLocalAddrs,
		"private_key": u.WGPrivateKey,
		"mtu":         mtu,
		"peers":       []obj{peer},
	}, nil
}

func unlockOutbound(tag string, u *model.NodeUnlockConfig) (obj, error) {
	out := obj{"tag": tag, "type": u.Type, "server": u.Server, "server_port": u.Port}
	switch u.Type {
	case "socks5", "http":
		if u.Type == "socks5" {
			out["type"], out["version"] = "socks", "5"
		}
		if u.Username != "" || u.Password != "" {
			out["username"], out["password"] = u.Username, u.Password
		}
	default:
		return nil, fmt.Errorf("unknown unlock type %q", u.Type)
	}
	return out, nil
}
