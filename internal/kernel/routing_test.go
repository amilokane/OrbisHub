package kernel_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
)

type object = map[string]any

type serverConfig struct {
	Endpoints []object
	Inbounds  []object
	Outbounds []object
	Route     struct {
		Final string
		Rules []object
	}
	Routing struct {
		DomainStrategy string
		Rules          []object
	}
}

func render(t *testing.T, kind string, ctx spec.RenderContext) serverConfig {
	t.Helper()
	a, _ := kernel.Default.Get(kind)
	data, err := a.RenderServerConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var cfg serverConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// Normalize Go slices and integer types in expectations to JSON types.
func assertJSON(t *testing.T, got, want any) {
	t.Helper()
	actual, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != string(expected) {
		t.Errorf("got %s, want %s", actual, expected)
	}
}

func TestRoutingDomainResolution(t *testing.T) {
	u := &model.NodeUnlockConfig{RulePresets: []string{"streaming", "ai", "ai"}, CustomDomains: []string{"OPENAI.COM.", "local.example", "gamer.com.tw"}}
	got := spec.ResolveUnlockDomains(u)
	if len(got) != 27 || !slices.IsSorted(got) || !slices.Contains(got, "openai.com") || !slices.Contains(got, "local.example") {
		t.Fatal(got)
	}
	if !slices.Equal(got, spec.ResolveUnlockDomains(u)) || len(spec.ResolveUnlockDomains(nil)) != 0 {
		t.Fatal("domain resolution is not deterministic")
	}
}

func routingContext(kind string) spec.RenderContext {
	entry := model.Inbound{ID: 31, KernelType: kind, Enabled: true, Protocol: "vless", Port: 1080}
	second := entry
	second.ID, second.Port, second.ConfigJSON = 32, 1081, `{"sniff":true}`
	disabled := entry
	disabled.ID, disabled.Enabled = 33, false
	return spec.RenderContext{
		Inbounds: []model.Inbound{entry, second, disabled},
		Node: model.Node{Routing: &model.NodeRouting{BlockBT: true, BlockPrivate: true, Unlock: &model.NodeUnlockConfig{
			Enabled: true, Mode: "rules", Type: "socks5", Username: "proxy", Password: "pass", Server: "127.0.0.1", Port: 1080,
			CustomDomains: []string{"b.test", "a.test", "b.test"},
		}}},
		Relays: []spec.RelayOutbound{{RelayID: 7, EntryInboundID: 31, Insecure: true, Target: spec.ProxyEndpoint{
			Protocol: "trojan", Host: "exit.test", Port: 8443, Password: "secret", Config: spec.InboundConfig{
				Transport: "ws", WSPath: "/socket", WSHost: "origin.test", Security: "tls", SNI: "tls.test", ALPN: []string{"http/1.1"},
			},
		}}},
	}
}

func TestSingboxRoutingAndRelay(t *testing.T) {
	ctx := routingContext("singbox")
	cfg := render(t, "singbox", ctx)
	assertJSON(t, cfg.Route.Rules, []object{
		{"inbound": []string{"in-31", "in-32"}, "action": "sniff"},
		{"protocol": "bittorrent", "action": "reject"},
		{"ip_cidr": spec.PrivateCIDRs, "action": "reject"},
		{"inbound": []string{"in-31"}, "outbound": "relay-7"},
		{"domain_suffix": []string{"a.test", "b.test"}, "outbound": "unlock"},
	})
	if cfg.Route.Final != "" {
		t.Fatal(cfg.Route.Final)
	}
	assertJSON(t, cfg.Outbounds, []object{
		{"type": "direct", "tag": "direct"},
		{"tag": "relay-7", "type": "trojan", "server": "exit.test", "server_port": 8443, "password": "secret",
			"tls":       object{"enabled": true, "server_name": "tls.test", "alpn": []string{"http/1.1"}, "insecure": true},
			"transport": object{"type": "ws", "path": "/socket", "headers": object{"Host": "origin.test"}}},
		{"tag": "unlock", "type": "socks", "version": "5", "server": "127.0.0.1", "server_port": 1080, "username": "proxy", "password": "pass"},
	})
}

func TestXrayRoutingAndRelay(t *testing.T) {
	ctx := routingContext("xray")
	cfg := render(t, "xray", ctx)
	if cfg.Routing.DomainStrategy != "IPIfNonMatch" || len(cfg.Inbounds) != 2 {
		t.Fatal(cfg)
	}
	for _, in := range cfg.Inbounds {
		assertJSON(t, in["sniffing"], object{"enabled": true, "destOverride": []string{"http", "tls", "quic"}})
	}
	assertJSON(t, cfg.Routing.Rules, []object{
		{"type": "field", "protocol": []string{"bittorrent"}, "outboundTag": "block"},
		{"type": "field", "ip": spec.PrivateCIDRs, "outboundTag": "block"},
		{"type": "field", "inboundTag": []string{"in-31"}, "outboundTag": "relay-7"},
		{"type": "field", "domain": []string{"domain:a.test", "domain:b.test"}, "outboundTag": "unlock"},
	})
	assertJSON(t, cfg.Outbounds, []object{
		{"protocol": "freedom", "tag": "direct"}, {"protocol": "blackhole", "tag": "block"},
		{"tag": "relay-7", "protocol": "trojan", "settings": object{"servers": []object{{"address": "exit.test", "port": 8443, "password": "secret"}}},
			"streamSettings": object{"network": "ws", "wsSettings": object{"host": "origin.test", "path": "/socket"}, "security": "tls",
				"tlsSettings": object{"serverName": "tls.test", "alpn": []string{"http/1.1"}, "allowInsecure": true}}},
		{"tag": "unlock", "protocol": "socks", "settings": object{"servers": []object{{"address": "127.0.0.1", "port": 1080, "users": []object{{"user": "proxy", "pass": "pass"}}}}}},
	})
}

func TestWireGuardRoutingAll(t *testing.T) {
	u := &model.NodeUnlockConfig{Enabled: true, Type: "wireguard", Mode: "all", WGEndpoint: "[2001:db8::20]:2408", WGLocalAddrs: []string{"10.0.0.2/32", "fd00::1/128"}, WGPeerPubKey: "public", WGPrivateKey: "private", WGReserved: []int{0, 127, 255}}
	ctx := spec.RenderContext{Node: model.Node{Routing: &model.NodeRouting{Unlock: u}}}
	sb := render(t, "singbox", ctx)
	if sb.Route.Final != "unlock" || len(sb.Route.Rules) != 0 {
		t.Fatal(sb)
	}
	if len(sb.Endpoints) != 1 || len(sb.Outbounds) != 1 {
		t.Fatal(sb)
	}
	assertJSON(t, sb.Endpoints[0], object{
		"type": "wireguard", "tag": "unlock", "address": u.WGLocalAddrs, "private_key": "private", "mtu": 1280,
		"peers": []object{{"address": "2001:db8::20", "port": 2408, "public_key": "public", "allowed_ips": []string{"0.0.0.0/0", "::/0"}, "reserved": u.WGReserved}},
	})
	xr := render(t, "xray", ctx)
	assertJSON(t, xr.Routing.Rules, []object{{"type": "field", "network": "tcp,udp", "outboundTag": "unlock"}})
	assertJSON(t, xr.Outbounds[2], object{"protocol": "wireguard", "tag": "unlock", "settings": object{
		"peers": []object{{"publicKey": "public", "endpoint": "[2001:db8::20]:2408"}}, "secretKey": "private", "address": u.WGLocalAddrs, "mtu": 1280, "reserved": u.WGReserved,
	}})
	u.WGReserved, u.WGMTU = nil, 1420
	ep := render(t, "singbox", ctx).Endpoints[0]
	peers := ep["peers"].([]any)[0].(object)
	if peers["reserved"] != nil || ep["mtu"] != float64(1420) {
		t.Fatal(ep)
	}
	xSettings := render(t, "xray", ctx).Outbounds[2]["settings"].(object)
	if xSettings["reserved"] != nil || xSettings["mtu"] != float64(1420) {
		t.Fatal(xSettings)
	}
}

func TestSniffSelectionAndHTTPUnlock(t *testing.T) {
	for _, kind := range []string{"singbox", "xray"} {
		t.Run(kind, func(t *testing.T) {
			ctx := routingContext(kind)
			u := ctx.Node.Routing.Unlock
			ctx.Node.Routing.BlockBT = false
			ctx.Node.Routing.BlockPrivate = false
			ctx.Relays = nil
			u.Type, u.Username, u.Password = "http", "", ""
			for _, enabled := range []bool{true, false} {
				u.Enabled = enabled
				cfg := render(t, kind, ctx)
				if kind == "singbox" {
					tags := []string{"in-32"}
					if enabled {
						tags = []string{"in-31", "in-32"}
						assertJSON(t, cfg.Outbounds[1], object{"tag": "unlock", "type": "http", "server": u.Server, "server_port": u.Port})
					} else if len(cfg.Outbounds) != 1 {
						t.Fatal(cfg.Outbounds)
					}
					assertJSON(t, cfg.Route.Rules[0], object{"action": "sniff", "inbound": tags})
				} else {
					sniff := cfg.Inbounds[0]["sniffing"].(object)
					if sniff["enabled"] != enabled {
						t.Fatal(cfg.Inbounds)
					}
					if enabled {
						assertJSON(t, cfg.Outbounds[2], object{"tag": "unlock", "protocol": "http", "settings": object{"servers": []object{{"address": u.Server, "port": u.Port}}}})
					} else if len(cfg.Outbounds) != 2 {
						t.Fatal(cfg.Outbounds)
					}
				}
			}
		})
	}
}

func TestSupportedRelayOutbounds(t *testing.T) {
	for _, kind := range []string{"singbox", "xray"} {
		for _, proto := range strings.Fields("vless vmess trojan shadowsocks hysteria2 tuic anytls") {
			t.Run(kind+"/"+proto, func(t *testing.T) {
				cfg := routingContext(kind)
				ep := &cfg.Relays[0].Target
				ep.Protocol, ep.UUID, ep.Config.Transport = proto, "user-id", ""
				ep.Config.SSMethod, ep.Config.TUICCongestion = "aes-256-gcm", "cubic"
				ep.Config.Hy2UpMbps, ep.Config.Hy2DownMbps, ep.Config.Hy2ObfsPass = 40, 50, "obfs"
				if proto == "vless" {
					ep.Config.Security, ep.Config.Transport, ep.Config.GRPCServiceName = "reality", "grpc", "rpc"
					ep.Config.RealityShortIDs, ep.Config.RealityPublicKey = []string{"0a"}, "public-key"
				}
				if kind == "xray" && !slices.Contains([]string{"vless", "vmess", "trojan", "shadowsocks"}, proto) {
					rendered := render(t, kind, cfg)
					assertJSON(t, rendered.Routing.Rules[len(rendered.Routing.Rules)-2], object{"type": "field", "inboundTag": []string{"in-31"}, "outboundTag": "block"})
					return
				}
				outbounds := render(t, kind, cfg).Outbounds
				out := outbounds[len(outbounds)-2]
				if out["tag"] != "relay-7" {
					t.Fatal(out)
				}
				if kind == "singbox" {
					if out["type"] != proto || out["server"] != ep.Host || out["server_port"] != float64(ep.Port) {
						t.Fatal(out)
					}
					switch proto {
					case "vless":
						assertJSON(t, out["transport"], object{"type": "grpc", "service_name": "rpc"})
						assertJSON(t, out["tls"].(object)["reality"], object{"enabled": true, "public_key": "public-key", "short_id": "0a"})
						fallthrough
					case "vmess":
						if out["uuid"] != ep.UUID || out["password"] != nil {
							t.Fatal(out)
						}
					case "tuic":
						if out["congestion_control"] != "cubic" || out["uuid"] != ep.UUID || out["password"] != ep.Password {
							t.Fatal(out)
						}
					case "hysteria2":
						assertJSON(t, out["obfs"], object{"type": "salamander", "password": "obfs"})
						if out["up_mbps"] != float64(40) || out["down_mbps"] != float64(50) {
							t.Fatal(out)
						}
						fallthrough
					default:
						if out["password"] != ep.Password {
							t.Fatal(out)
						}
					}
				} else {
					if out["protocol"] != proto {
						t.Fatal(out)
					}
					settings := out["settings"].(object)
					switch proto {
					case "vless", "vmess":
						user := object{"id": "user-id", "security": "auto"}
						if proto == "vless" {
							user = object{"id": "user-id", "encryption": "none"}
							st := out["streamSettings"].(object)
							assertJSON(t, st["realitySettings"], object{"publicKey": "public-key", "serverName": "tls.test", "shortId": "0a", "fingerprint": "chrome"})
						}
						assertJSON(t, settings["vnext"], []object{{"address": ep.Host, "port": ep.Port, "users": []object{user}}})
					default:
						server := object{"address": ep.Host, "port": ep.Port, "password": ep.Password}
						if proto == "shadowsocks" {
							server["method"] = ep.Config.SSMethod
						}
						assertJSON(t, settings["servers"], []object{server})
					}
				}
			})
		}
	}
}

func TestRelayXHTTP(t *testing.T) {
	for _, kind := range []string{"singbox", "xray"} {
		ctx := routingContext(kind)
		ep := &ctx.Relays[0].Target
		ep.Protocol = "vless"
		ep.Config.Transport, ep.Config.XHTTPPath, ep.Config.XHTTPHost, ep.Config.XHTTPMode = "xhttp", "/rpc", "x.test", "auto"
		if kind == "singbox" {
			cfg := render(t, kind, ctx)
			assertJSON(t, cfg.Route.Rules[len(cfg.Route.Rules)-2], object{"inbound": []string{"in-31"}, "action": "reject"})
			continue
		}
		cfg := render(t, kind, ctx)
		stream := cfg.Outbounds[2]["streamSettings"].(object)
		if !reflect.DeepEqual(stream["xhttpSettings"], object{"path": "/rpc", "host": "x.test", "mode": "auto"}) {
			t.Fatal(stream)
		}
	}
}

func TestAdvancedOutboundRouting(t *testing.T) {
	ctx := spec.RenderContext{
		Inbounds: []model.Inbound{{ID: 1, KernelType: "singbox", Enabled: true, Protocol: "vless", Port: 443}},
		Node: model.Node{Routing: &model.NodeRouting{
			IPStrategy:   "prefer_ipv4",
			CustomDNS:    []string{"1.1.1.1", "https://dns.google/dns-query"},
			BlockDomains: []string{"bad.example"},
			Unlock: &model.NodeUnlockConfig{
				Enabled: true, Type: "socks5", Mode: "rules", Server: "127.0.0.1", Port: 1080, CustomDomains: []string{"openai.com"},
			},
			ExtraUnlocks: []model.NodeUnlockConfig{{
				Name: "WARP", Enabled: true, Type: "wireguard", Mode: "rules",
				WGPrivateKey: "priv", WGPeerPubKey: "pub", WGEndpoint: "engage.cloudflareclient.com:2408",
				WGLocalAddrs: []string{"172.16.0.2/32"}, CustomDomains: []string{"netflix.com"},
			}},
		}},
	}
	sbAdapter, _ := kernel.Default.Get("singbox")
	sbRaw, err := sbAdapter.RenderServerConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var sb map[string]any
	if err := json.Unmarshal(sbRaw, &sb); err != nil {
		t.Fatal(err)
	}
	dns := sb["dns"].(map[string]any)
	if dns["strategy"] != "prefer_ipv4" || dns["final"] != "dns-1" {
		t.Fatalf("unexpected sing-box dns: %+v", dns)
	}
	route := sb["route"].(map[string]any)
	if route["default_domain_resolver"] == nil {
		t.Fatalf("expected default_domain_resolver in route: %+v", route)
	}
	if eps, ok := sb["endpoints"].([]any); !ok || len(eps) != 1 || eps[0].(map[string]any)["tag"] != "unlock-1" {
		t.Fatalf("expected extra wireguard endpoint unlock-1, got: %+v", sb["endpoints"])
	}

	ctx.Inbounds[0].KernelType = "xray"
	xrAdapter, _ := kernel.Default.Get("xray")
	xrRaw, err := xrAdapter.RenderServerConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var xr map[string]any
	if err := json.Unmarshal(xrRaw, &xr); err != nil {
		t.Fatal(err)
	}
	if xr["dns"] == nil {
		t.Fatalf("expected xray dns block")
	}
	outs := xr["outbounds"].([]any)
	direct := outs[0].(map[string]any)
	if direct["settings"].(map[string]any)["domainStrategy"] != "UseIPv4v6" {
		t.Fatalf("unexpected xray direct outbound: %+v", direct)
	}
	if len(outs) != 4 {
		t.Fatalf("expected 4 xray outbounds (direct, block, unlock-1, unlock), got %d", len(outs))
	}
}

func TestSingboxAlwaysEmitsDefaultDomainResolver(t *testing.T) {
	sbAdapter, _ := kernel.Default.Get("singbox")
	// Even with no IPStrategy and no CustomDNS, sing-box 1.12+ requires route.default_domain_resolver.
	raw, err := sbAdapter.RenderServerConfig(spec.RenderContext{
		Inbounds: []model.Inbound{{ID: 1, KernelType: "singbox", Enabled: true, Protocol: "vless", Port: 443}},
		Node:     model.Node{},
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	route, ok := cfg["route"].(map[string]any)
	if !ok || route["default_domain_resolver"] != "local" {
		t.Fatalf("expected route.default_domain_resolver=\"local\", got: %+v", cfg["route"])
	}
	// With CustomDNS and no IPStrategy, it should resolve to dns-1.
	raw2, err := sbAdapter.RenderServerConfig(spec.RenderContext{
		Inbounds: []model.Inbound{{ID: 1, KernelType: "singbox", Enabled: true, Protocol: "vless", Port: 443}},
		Node:     model.Node{Routing: &model.NodeRouting{CustomDNS: []string{"1.1.1.1"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var cfg2 map[string]any
	if err := json.Unmarshal(raw2, &cfg2); err != nil {
		t.Fatal(err)
	}
	route2, ok := cfg2["route"].(map[string]any)
	if !ok || route2["default_domain_resolver"] != "dns-1" {
		t.Fatalf("expected route.default_domain_resolver=\"dns-1\", got: %+v", cfg2["route"])
	}
}
