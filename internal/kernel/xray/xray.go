package xray

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	"strings"
)

type Adapter struct{ spec.Base }

func New() Adapter { return Adapter{spec.Base{Kind: spec.TypeXray}} }

type obj = map[string]any

func (a Adapter) RenderServerConfig(ctx spec.RenderContext) ([]byte, error) {
	ins := []obj{}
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
		clients := []obj{}
		for _, u := range spec.Credentials(ctx, i, c) {
			o := obj{"email": model.KernelStatsName(u.ID, u.Username)}
			switch i.Protocol {
			case "vless", "vmess":
				o["id"] = u.UUID
				if c.Flow != "" {
					o["flow"] = c.Flow
				}
			default:
				o["password"] = u.Password
			}
			clients = append(clients, o)
		}
		settings := obj{"clients": clients}
		switch i.Protocol {
		case "vless":
			settings["decryption"] = "none"
		case "shadowsocks":
			settings["network"] = strings.Join(a.PortNetworks(i), ",")
			settings["method"] = c.SSMethod
			settings["password"] = c.ServerPassword
			if !strings.HasPrefix(c.SSMethod, "2022-blake3-aes-") || len(ctx.Users[i.ID]) == 0 {
				delete(settings, "clients")
			}
		}
		st := streamSettings(c)
		switch c.Security {
		case "tls":
			if i.CertID == nil {
				return nil, fmt.Errorf("inbound %d: TLS requires cert_id", i.ID)
			}
			base := fmt.Sprintf("certs/%d", *i.CertID)
			tls := obj{"serverName": c.SNI, "certificates": []obj{{"certificateFile": base + ".crt", "keyFile": base + ".key"}}}
			if len(c.ALPN) > 0 {
				tls["alpn"] = c.ALPN
			}
			st["tlsSettings"] = tls
		case "reality":
			if len(c.RealityServerNames) == 0 {
				return nil, fmt.Errorf("inbound %d: missing Reality server names", i.ID)
			}
			st["realitySettings"] = obj{"target": c.RealityDest, "serverNames": c.RealityServerNames, "privateKey": c.RealityPrivateKey, "shortIds": c.RealityShortIDs}
		}
		listen := i.Listen
		if listen == "" {
			listen = "0.0.0.0"
		}
		v := obj{"tag": fmt.Sprintf("in-%d", i.ID), "listen": listen, "port": i.Port, "protocol": i.Protocol, "settings": settings, "streamSettings": st, "sniffing": obj{"enabled": c.Sniff, "destOverride": []string{"http", "tls", "quic"}}}
		if e = spec.Merge(v, c.ExtraJSON); e != nil {
			return nil, e
		}
		if sniffAll {
			sniff, _ := v["sniffing"].(obj)
			if sniff == nil {
				sniff = obj{"destOverride": []string{"http", "tls", "quic"}}
				v["sniffing"] = sniff
			}
			sniff["enabled"] = true
		}
		ins = append(ins, v)
	}
	cfg := obj{"log": obj{"loglevel": "warning"}}
	if len(routing.CustomDNS) > 0 {
		servers := make([]string, 0, len(routing.CustomDNS))
		for _, raw := range routing.CustomDNS {
			if s := strings.TrimSpace(raw); s != "" {
				servers = append(servers, s)
			}
		}
		if len(servers) > 0 {
			cfg["dns"] = obj{"servers": servers}
		}
	}
	directOut := obj{"protocol": "freedom", "tag": "direct"}
	switch routing.IPStrategy {
	case "prefer_ipv4":
		directOut["settings"] = obj{"domainStrategy": "UseIPv4v6"}
	case "prefer_ipv6":
		directOut["settings"] = obj{"domainStrategy": "UseIPv6v4"}
	case "ipv4_only":
		directOut["settings"] = obj{"domainStrategy": "UseIPv4"}
	case "ipv6_only":
		directOut["settings"] = obj{"domainStrategy": "UseIPv6"}
	}
	out := []obj{directOut, {"protocol": "blackhole", "tag": "block"}}
	rules := []obj{}
	sources, _, err := ctx.SourceRejectRule(a.Type())
	if err != nil {
		return nil, err
	}
	if len(sources) > 0 {
		rules = append(rules, obj{"type": "field", "source": sources, "outboundTag": "block"})
	}
	if routing.BlockBT {
		rules = append(rules, obj{"type": "field", "protocol": []string{"bittorrent"}, "outboundTag": "block"})
	}
	if routing.BlockPrivate {
		rules = append(rules, obj{"type": "field", "ip": spec.PrivateCIDRs, "outboundTag": "block"})
	}
	if len(blockDomains) > 0 {
		prefixed := make([]string, len(blockDomains))
		for i, d := range blockDomains {
			prefixed[i] = "domain:" + d
		}
		rules = append(rules, obj{"type": "field", "domain": prefixed, "outboundTag": "block"})
	}
	for _, relay := range ctx.Relays {
		tag := "block"
		if !relay.Reject && spec.SupportsRelay(a.Type(), relay.Target.Protocol, relay.Target.Config.Transport) {
			tag = fmt.Sprintf("relay-%d", relay.RelayID)
			out = append(out, relayOutbound(relay.Target, tag, relay.Insecure))
		}
		rules = append(rules, obj{"type": "field", "inboundTag": []string{fmt.Sprintf("in-%d", relay.EntryInboundID)}, "outboundTag": tag})
	}
	addUnlock := func(tag string, u *model.NodeUnlockConfig, allowAll bool) error {
		proxy, err := unlockOutbound(tag, u)
		if err != nil {
			return err
		}
		out = append(out, proxy)
		unlockRule := obj{"type": "field", "outboundTag": tag}
		switch u.Mode {
		case "rules":
			domains := spec.ResolveUnlockDomains(u)
			if len(domains) == 0 {
				return errors.New("unlock rules mode requires at least one domain")
			}
			prefixed := make([]string, len(domains))
			for i, d := range domains {
				prefixed[i] = "domain:" + d
			}
			unlockRule["domain"] = prefixed
		case "all":
			if !allowAll {
				return errors.New("extra unlock rules must use rules mode")
			}
			unlockRule["network"] = "tcp,udp"
		default:
			return fmt.Errorf("unknown unlock mode %q", u.Mode)
		}
		rules = append(rules, unlockRule)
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
	for _, pf := range ctx.PortForwards {
		if pf.ListenPort <= 0 || pf.TargetHost == "" || pf.TargetPort <= 0 {
			continue
		}
		ins = append(ins, obj{
			"tag":      fmt.Sprintf("pf-%d", pf.RelayID),
			"listen":   "0.0.0.0",
			"port":     pf.ListenPort,
			"protocol": "dokodemo-door",
			"settings": obj{
				"address": pf.TargetHost,
				"port":    pf.TargetPort,
				"network": "tcp,udp",
			},
		})
	}
	cfg["routing"] = obj{"domainStrategy": "IPIfNonMatch", "rules": rules}
	cfg["outbounds"] = out
	cfg["inbounds"] = ins
	return json.MarshalIndent(cfg, "", "  ")
}
