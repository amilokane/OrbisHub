package singbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	"net"
	"net/url"
	"strconv"
	"strings"
)

type Adapter struct{ spec.Base }

func New() Adapter { return Adapter{spec.Base{Kind: spec.TypeSingbox}} }

type obj = map[string]any

func (a Adapter) RenderServerConfig(ctx spec.RenderContext) ([]byte, error) {
	ins := []obj{}
	sniff := []string{}
	routing := ctx.RoutingConfig()
	blockDomains := spec.ResolveDomains(routing.BlockDomains)
	sniffAll := routing.BlockBT || len(blockDomains) > 0 || (routing.Unlock != nil && routing.Unlock.Mode == "rules") || len(routing.ExtraUnlocks) > 0
	for _, i := range ctx.Inbounds {
		if !i.Enabled || i.KernelType != a.Type() {
			continue
		}
		// An empty managed SS2022 user list would enable single-password mode:
		// clients already know the server key. Remove the listener instead.
		if i.Protocol == "shadowsocks" && ctx.Users != nil && len(ctx.Users[i.ID]) == 0 {
			continue
		}
		c, e := a.Parse(i)
		if e != nil {
			return nil, e
		}
		listen := i.Listen
		if listen == "" {
			listen = "0.0.0.0"
		}
		v := obj{"type": i.Protocol, "tag": fmt.Sprintf("in-%d", i.ID), "listen": listen, "listen_port": i.Port}
		users := []obj{}
		for _, u := range spec.Credentials(ctx, i, c) {
			o := obj{"name": model.KernelStatsName(u.ID, u.Username)}
			switch i.Protocol {
			case "vless", "vmess":
				o["uuid"] = u.UUID
				if c.Flow != "" {
					o["flow"] = c.Flow
				}
			case "tuic":
				o["uuid"] = u.UUID
				o["password"] = u.Password
			default:
				o["password"] = u.Password
			}
			users = append(users, o)
		}
		v["users"] = users
		switch i.Protocol {
		case "shadowsocks":
			if nets := a.PortNetworks(i); len(nets) == 1 {
				v["network"] = nets[0]
			}
			v["method"] = c.SSMethod
			v["password"] = c.ServerPassword
			if !strings.HasPrefix(c.SSMethod, "2022-blake3-aes-") || len(ctx.Users[i.ID]) == 0 {
				delete(v, "users")
			}
		case "anytls":
			if len(c.PaddingScheme) > 0 {
				v["padding_scheme"] = c.PaddingScheme
			}
		case "tuic":
			if c.TUICCongestion != "" {
				v["congestion_control"] = c.TUICCongestion
			}
		case "hysteria2":
			v["up_mbps"] = c.Hy2UpMbps
			v["down_mbps"] = c.Hy2DownMbps
			if c.Hy2ObfsPass != "" {
				v["obfs"] = obj{"type": "salamander", "password": c.Hy2ObfsPass}
			}
		}
		switch c.Transport {
		case "ws":
			t := obj{"type": "ws", "path": c.WSPath}
			if c.WSHost != "" {
				t["headers"] = obj{"Host": c.WSHost}
			}
			v["transport"] = t
		case "grpc":
			v["transport"] = obj{"type": "grpc", "service_name": c.GRPCServiceName}
		}
		if c.Security != "none" {
			tls := obj{"enabled": true, "server_name": c.SNI}
			if len(c.ALPN) > 0 {
				tls["alpn"] = c.ALPN
			}
			if c.Security == "reality" {
				if len(c.RealityServerNames) == 0 {
					return nil, fmt.Errorf("inbound %d: missing Reality server names", i.ID)
				}
				host, port, _ := net.SplitHostPort(c.RealityDest)
				n, e := strconv.Atoi(port)
				if e != nil {
					return nil, e
				}
				tls["server_name"] = c.RealityServerNames[0]
				shortIDs := c.RealityShortIDs
				if len(shortIDs) == 0 {
					shortIDs = []string{""}
				}
				tls["reality"] = obj{"enabled": true, "private_key": c.RealityPrivateKey, "short_id": shortIDs, "handshake": obj{"server": host, "server_port": n}}
			} else {
				if i.CertID == nil {
					return nil, fmt.Errorf("inbound %d: TLS requires cert_id", i.ID)
				}
				base := fmt.Sprintf("certs/%d", *i.CertID)
				tls["certificate_path"] = base + ".crt"
				tls["key_path"] = base + ".key"
			}
			v["tls"] = tls
		}
		if e = spec.Merge(v, c.ExtraJSON); e != nil {
			return nil, e
		}
		if sniffAll || c.Sniff {
			sniff = append(sniff, v["tag"].(string))
		}
		ins = append(ins, v)
	}
	dnsCfg, defaultDNSTag, err := buildSingboxDNS(routing.CustomDNS, routing.IPStrategy)
	if err != nil {
		return nil, err
	}
	var pfTags []string
	for _, pf := range ctx.PortForwards {
		if pf.ListenPort <= 0 || pf.TargetHost == "" || pf.TargetPort <= 0 {
			continue
		}
		tag := fmt.Sprintf("pf-%d", pf.RelayID)
		pfTags = append(pfTags, tag)
		ins = append(ins, obj{
			"type":             "direct",
			"tag":              tag,
			"listen":           "::",
			"listen_port":      pf.ListenPort,
			"override_address": pf.TargetHost,
			"override_port":    pf.TargetPort,
		})
	}
	cfg := obj{"log": obj{"level": "info"}, "dns": dnsCfg, "inbounds": ins}
	out := []obj{{"type": "direct", "tag": "direct"}}
	route := obj{"default_domain_resolver": defaultDNSTag}
	if routing.IPStrategy != "" {
		route["default_domain_resolver"] = obj{"server": defaultDNSTag, "strategy": routing.IPStrategy}
	}
	var rules []obj
	if len(sniff) > 0 {
		rules = append(rules, obj{"inbound": sniff, "action": "sniff"})
	}
	sources, invert, err := ctx.SourceRejectRule(a.Type())
	if err != nil {
		return nil, err
	}
	if len(sources) > 0 {
		rule := obj{"source_ip_cidr": sources, "action": "reject"}
		if invert {
			rule["invert"] = true
		}
		rules = append(rules, rule)
	}
	if len(pfTags) > 0 {
		rules = append(rules, obj{"inbound": pfTags, "outbound": "direct"})
	}
	if routing.BlockBT {
		rules = append(rules, obj{"protocol": "bittorrent", "action": "reject"})
	}
	if routing.BlockPrivate {
		rules = append(rules, obj{"ip_cidr": spec.PrivateCIDRs, "action": "reject"})
	}
	if len(blockDomains) > 0 {
		rules = append(rules, obj{"domain_suffix": blockDomains, "action": "reject"})
	}
	for _, relay := range ctx.Relays {
		inbounds := []string{fmt.Sprintf("in-%d", relay.EntryInboundID)}
		if relay.Reject || !spec.SupportsRelay(a.Type(), relay.Target.Protocol, relay.Target.Config.Transport) {
			rules = append(rules, obj{"inbound": inbounds, "action": "reject"})
			continue
		}
		tag := fmt.Sprintf("relay-%d", relay.RelayID)
		if relay.Strategy == "url_test" && len(relay.Backups) > 0 {
			memberTags := []string{fmt.Sprintf("%s-0", tag)}
			out = append(out, ClientOutbound(relay.Target, memberTags[0], relay.Insecure))
			for idx, bk := range relay.Backups {
				if !spec.SupportsRelay(a.Type(), bk.Target.Protocol, bk.Target.Config.Transport) {
					continue
				}
				mtag := fmt.Sprintf("%s-%d", tag, idx+1)
				memberTags = append(memberTags, mtag)
				out = append(out, ClientOutbound(bk.Target, mtag, bk.Insecure))
			}
			if len(memberTags) > 1 {
				out = append(out, obj{
					"type":      "urltest",
					"tag":       tag,
					"outbounds": memberTags,
					"url":       "https://www.gstatic.com/generate_204",
					"interval":  "3m",
					"tolerance": 50,
				})
			} else {
				out[len(out)-1]["tag"] = tag
			}
		} else {
			out = append(out, ClientOutbound(relay.Target, tag, relay.Insecure))
		}
		rules = append(rules, obj{"inbound": inbounds, "outbound": tag})
	}
	var endpoints []obj
	addUnlock := func(tag string, u *model.NodeUnlockConfig, allowAll bool) error {
		if u.Type == "wireguard" {
			ep, err := wireguardEndpoint(tag, u)
			if err != nil {
				return err
			}
			endpoints = append(endpoints, ep)
		} else {
			proxy, err := unlockOutbound(tag, u)
			if err != nil {
				return err
			}
			out = append(out, proxy)
		}
		switch u.Mode {
		case "rules":
			domains := spec.ResolveUnlockDomains(u)
			if len(domains) == 0 {
				return errors.New("unlock rules mode requires at least one domain")
			}
			rules = append(rules, obj{"domain_suffix": domains, "outbound": tag})
		case "all":
			if !allowAll {
				return errors.New("extra unlock rules must use rules mode")
			}
			route["final"] = tag
		default:
			return fmt.Errorf("unknown unlock mode %q", u.Mode)
		}
		return nil
	}
	for idx := range routing.ExtraUnlocks {
		u := routing.ExtraUnlocks[idx]
		if err := addUnlock(fmt.Sprintf("unlock-%d", idx+1), &u, false); err != nil {
			return nil, err
		}
	}
	if u := routing.Unlock; u != nil {
		if err := addUnlock("unlock", u, true); err != nil {
			return nil, err
		}
	}
	if len(endpoints) > 0 {
		cfg["endpoints"] = endpoints
	}
	if len(rules) > 0 {
		route["rules"] = rules
	}
	if len(route) > 0 {
		cfg["route"] = route
	}
	cfg["outbounds"] = out
	return json.MarshalIndent(cfg, "", "  ")
}

func buildSingboxDNS(custom []string, ipStrategy string) (obj, string, error) {
	servers := []obj{}
	needLocal := false
	for idx, raw := range custom {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		tag := fmt.Sprintf("dns-%d", idx+1)
		switch {
		case strings.HasPrefix(s, "https://"), strings.HasPrefix(s, "tls://"):
			u, err := url.Parse(s)
			if err != nil || u.Hostname() == "" {
				return nil, "", fmt.Errorf("invalid DNS server %q", s)
			}
			srv := obj{"tag": tag, "server": u.Hostname()}
			if u.Scheme == "https" {
				srv["type"] = "https"
				port := 443
				if p := u.Port(); p != "" {
					if v, err := strconv.Atoi(p); err == nil && v > 0 && v <= 65535 {
						port = v
					} else {
						return nil, "", fmt.Errorf("invalid DNS port in %q", s)
					}
				}
				srv["server_port"] = port
				if u.Path == "" {
					u.Path = "/dns-query"
				}
				if path := u.RequestURI(); path != "/dns-query" {
					srv["path"] = path
				}
			} else {
				srv["type"] = "tls"
				port := 853
				if p := u.Port(); p != "" {
					if v, err := strconv.Atoi(p); err == nil && v > 0 && v <= 65535 {
						port = v
					} else {
						return nil, "", fmt.Errorf("invalid DNS port in %q", s)
					}
				}
				srv["server_port"] = port
			}
			if net.ParseIP(u.Hostname()) == nil {
				srv["domain_resolver"] = "local"
				needLocal = true
			}
			servers = append(servers, srv)
		default:
			host := s
			port := 53
			if ip := net.ParseIP(strings.Trim(s, "[]")); ip != nil {
				host = ip.String()
			} else if h, p, err := net.SplitHostPort(s); err == nil {
				if ip := net.ParseIP(h); ip != nil {
					host = ip.String()
				} else {
					return nil, "", fmt.Errorf("invalid DNS server %q", s)
				}
				v, err := strconv.Atoi(p)
				if err != nil || v < 1 || v > 65535 {
					return nil, "", fmt.Errorf("invalid DNS port in %q", s)
				}
				port = v
			} else {
				return nil, "", fmt.Errorf("invalid DNS server %q", s)
			}
			servers = append(servers, obj{"type": "udp", "tag": tag, "server": host, "server_port": port})
		}
	}
	defaultTag := "local"
	if len(servers) == 0 {
		servers = []obj{{"type": "local", "tag": "local"}}
	} else {
		defaultTag = servers[0]["tag"].(string)
		if needLocal {
			servers = append(servers, obj{"type": "local", "tag": "local"})
		}
	}
	dns := obj{"servers": servers}
	if defaultTag != "local" {
		dns["final"] = defaultTag
	}
	if ipStrategy != "" {
		dns["strategy"] = ipStrategy
	}
	return dns, defaultTag, nil
}
