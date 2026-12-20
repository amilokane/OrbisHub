package sub

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/model"
	"gopkg.in/yaml.v3"
)

func TestResidentialExport(t *testing.T) {
	nodes := []model.Node{
		{ID: 1, Enabled: true, Host: "entry.example", NodeRole: "relay"},
		{ID: 2, Enabled: true, Host: "home.example", NodeRole: "residential", AccessMode: "byo_relay", Routing: &model.NodeRouting{BlockCNInbound: true}},
		{ID: 3, Enabled: true, Host: "hidden.example", NodeRole: "residential", AccessMode: "managed_relay_only"},
	}
	ins := make([]model.Inbound, len(nodes))
	cert := int64(1)
	for i, n := range nodes {
		ins[i] = model.Inbound{ID: n.ID, NodeID: n.ID, Enabled: true, Port: 443, Protocol: "trojan", KernelType: "singbox", Name: n.Host, CertID: &cert}
	}
	relays := []model.Relay{
		{Name: "official", Enabled: true, Mode: "client_chain", EntryInboundID: 1, ExitType: "inbound", ExitInboundID: &ins[2].ID},
		{Name: "hidden-entry", Enabled: true, Mode: "client_chain", EntryInboundID: 3, ExitType: "inbound", ExitInboundID: &ins[1].ID},
	}
	user := model.User{Enabled: true, Password: "pwd"}
	eps, err := ExportAll(user, nodes, ins, nil, relays, time.Now())
	if err != nil || len(eps) != 3 {
		t.Fatal(eps, err)
	}
	if !eps[1].RelayRequired || !eps[1].BlockCNInbound || eps[1].NodeRole != "residential" || eps[1].URI() == "" {
		t.Fatal(eps[1])
	}
	if ep := eps[2]; ep.Name != "official" || ep.Host != "hidden.example" || ep.URI() != "" || ep.WithRelay("香港IEPL").DialerProxy != eps[0].Name {
		t.Fatal(ep)
	}
	if data, n, err := RenderWithCount("uri", eps, ""); err != nil || n != 2 || strings.Contains(string(data), "hidden.example") {
		t.Fatal(n, string(data), err)
	}
	user.Policy = model.AccessPolicy{Mode: "filtered", InboundIDs: []int64{2, 3}}
	eps, err = ExportAll(user, nodes, ins, nil, relays, time.Now())
	if err != nil || len(eps) != 1 || eps[0].Name != "home.example" {
		t.Fatal(eps, err)
	}
}

func nativeEndpoint(name, protocol string) Endpoint {
	cfg := kernel.InboundConfig{Security: "tls", Transport: "tcp", SNI: "front.example"}
	return Endpoint{ProxyEndpoint: kernel.ProxyEndpoint{Name: name, Protocol: protocol, Host: "edge.example", Port: 443, Config: cfg}, Insecure: true}
}

func TestScopedProfileGroups(t *testing.T) {
	self := nativeEndpoint("my-host", "vless")
	self.Source = "managed"
	line := nativeEndpoint("hongkong", "trojan")
	line.Source, line.ScopedExternal, line.SubscriptionName = "external", true, "Sample"
	for _, format := range []string{"mihomo", "singbox"} {
		for _, favorite := range []bool{false, true} {
			line.Favorite = favorite
			data, count, err := RenderWithCount(format, []Endpoint{self, line}, "")
			if err != nil || count != 2 {
				t.Fatalf("%s: count=%d err=%v", format, count, err)
			}
			type group struct {
				Name, Tag          string
				Proxies, Outbounds []string
			}
			var profile struct {
				Groups    []group `yaml:"proxy-groups"`
				Outbounds []group
			}
			if err := yaml.Unmarshal(data, &profile); err != nil {
				t.Fatal(err)
			}
			groups := map[string][]string{}
			for _, g := range profile.Groups {
				groups[g.Name] = g.Proxies
			}
			for _, g := range profile.Outbounds {
				groups[g.Tag] = g.Outbounds
			}
			if !slices.Equal(groups["机场 · Sample"], []string{line.Name}) || !slices.Equal(groups["自建"], []string{self.Name}) || slices.Contains(groups["PROXY"], "Auto") != favorite {
				t.Fatalf("%s: %v", format, groups)
			}
			if auto, ok := groups["Auto"]; ok != favorite || ok && !slices.Equal(auto, []string{line.Name}) {
				t.Fatalf("unexpected auto group: %v", auto)
			}
		}
		rules := model.SubVisualRules{Groups: []model.VisualProxyGroupRule{
			{Name: "Parent", ChildGroups: []string{"Empty"}},
			{Name: "Empty", Protocols: []string{"missing"}},
			{Name: "Selected", ChildGroups: []string{"Parent"}, ManualInclude: []string{line.Name}},
		}}
		data, _, counts, _, err := RenderWithVisualRules(format, []Endpoint{line}, "", rules, RenderOptions{})
		if err != nil || counts["Selected"] != 1 || strings.Contains(string(data), "Parent") || strings.Contains(string(data), "Empty") || !strings.Contains(string(data), "PROXY") {
			t.Fatalf("%s: %v err=%v", format, counts, err)
		}
	}
}

func TestResidentialGroupsAndSnippets(t *testing.T) {
	home := nativeEndpoint("家宽", "trojan")
	home.Password, home.RelayRequired = "p@ss", true
	entry := nativeEndpoint("香港IEPL", "trojan")
	entry.Password = "entrypw"
	for _, relay := range []string{"", entry.Name} {
		ep := home.WithRelay(relay)
		for _, format := range []string{"mihomo", "singbox", "egern"} {
			t.Run(format+"/"+relay, func(t *testing.T) {
				data, n, err := RenderWithCount(format, []Endpoint{ep, entry}, "")
				if err != nil || n != 2 {
					t.Fatalf("count=%d err=%v", n, err)
				}
				type group struct {
					Name                         string
					Tag                          string
					Proxies, Policies, Outbounds []string
				}
				var cfg struct {
					Mihomo    []group            `yaml:"proxy-groups"`
					Egern     []map[string]group `yaml:"policy_groups"`
					Outbounds []group
				}
				if err = yaml.Unmarshal(data, &cfg); err != nil {
					t.Fatal(err)
				}
				groups := map[string][]string{}
				for _, g := range cfg.Mihomo {
					groups[g.Name] = g.Proxies
				}
				for _, g := range cfg.Outbounds {
					groups[g.Tag] = g.Outbounds
				}
				for _, g := range cfg.Egern {
					for _, p := range g {
						groups[p.Name] = p.Policies
					}
				}
				if !slices.Equal(groups["Auto"], []string{entry.Name}) || !slices.Equal(groups[residentialGroup], []string{ep.Name}) || !slices.Contains(groups["PROXY"], residentialGroup) {
					t.Fatal(groups)
				}
				snippet := ep.Snippets()[format]
				want := relay
				if want == "" {
					want = "<你的前置中转名称>"
				}
				if !strings.Contains(snippet, want) {
					t.Fatal(snippet)
				}
				if relay != "" {
					key := map[string]string{"mihomo": "dialer-proxy", "singbox": "detour", "egern": "prev_hop"}[format]
					if !strings.Contains(string(data), key) {
						t.Fatalf("missing %s in %s", key, data)
					}
				}
			})
		}
		for _, format := range []string{"surge", "loon"} {
			snippet := ep.Snippets()[format]
			want := relay
			if want == "" {
				want = "<你的前置中转名称>"
			}
			if format == "surge" {
				want = "underlying-proxy=" + want
			} else {
				want = "家宽 = " + want + ", 家宽 (exit), udp=true"
			}
			if !strings.Contains(snippet, want) {
				t.Fatal(snippet)
			}
		}
	}
}

func TestNativeProtocolOptions(t *testing.T) {
	cases := []struct {
		protocol           string
		surge, loon, egern []string
	}{
		{"shadowsocks", []string{"ss, edge.example", "encrypt-method=aes-256-gcm", `password="one,two"`}, []string{"Shadowsocks, edge.example", `aes-256-gcm, "one,two"`}, []string{"method: aes-256-gcm"}},
		{"vmess", []string{"username=id", "ws=true", "ws-path=/socket", "ws-headers=Host:cdn.example", "tls=true"},
			[]string{`auto, "id"`, "transport=ws", "host=cdn.example", "over-tls=true"}, []string{"wss:", "user_id: id", "Host: cdn.example"}},
		{"trojan", []string{`password="one,two"`, "ws=true", "sni=front.example", "skip-cert-verify=true"},
			[]string{`"one,two"`, "transport=ws", "path=/socket"}, []string{"websocket:", "host: cdn.example", "skip_tls_verify: true"}},
		{"vless", nil, []string{`"id"`, "flow=xtls-rprx-vision", `public-key="public"`, "short-id=abcd", "over-tls=true"}, []string{"reality:", "public_key: public", "flow: xtls-rprx-vision"}},
		{"hysteria2", []string{"salamander-password=salt", "download-bandwidth=100"}, []string{"Hysteria2,", "salamander-password=salt"}, []string{"auth: one,two", "obfs_password: salt", "bandwidth: 20"}},
		{"tuic", []string{"tuic-v5,", "uuid=id", `password="one,two"`}, nil, []string{"uuid: id", "password: one,two"}},
		{"anytls", []string{"anytls,", `password="one,two"`}, []string{"AnyTLS,", `"one,two"`}, []string{"anytls:", "password: one,two"}},
	}
	for _, tc := range cases {
		e := nativeEndpoint(tc.protocol, tc.protocol)
		e.Password, e.UUID = "one,two", "id"
		c := &e.Config
		switch tc.protocol {
		case "shadowsocks":
			c.SSMethod, c.Security = "aes-256-gcm", "none"
		case "trojan", "vmess":
			c.Transport, c.WSHost, c.WSPath = "ws", "cdn.example", "/socket"
		case "vless":
			c.Security, c.Flow, c.RealityPublicKey, c.RealityShortIDs = "reality", "xtls-rprx-vision", "public", []string{"abcd"}
		case "hysteria2":
			c.Hy2ObfsPass, c.Hy2DownMbps, c.Hy2UpMbps, c.Transport = "salt", 100, 20, "udp"
		case "tuic":
			c.Transport = "udp"
		}
		for format, expectations := range map[string][]string{"surge": tc.surge, "loon": tc.loon, "egern": tc.egern} {
			data, n, err := RenderWithCount(format, []Endpoint{e}, "")
			if err != nil {
				t.Fatal(err)
			}
			if expectations == nil {
				if n != 0 || strings.Contains(string(data), "edge.example") {
					t.Fatal(string(data))
				}
				continue
			}
			if n != 1 {
				t.Fatalf("%s %s skipped", format, tc.protocol)
			}
			for _, str := range expectations {
				if !strings.Contains(string(data), str) {
					t.Errorf("%s %s missing %q in %s", format, tc.protocol, str, data)
				}
			}
		}
	}
}

func TestUnsupportedProfileHopsAndUnsafeValues(t *testing.T) {
	bad := nativeEndpoint("incompatible", "vless")
	bad.Config.Transport = "xhttp"
	exit := nativeEndpoint("cannot-exit", "trojan")
	exit.DialerProxy = bad.Name
	second := exit
	second.Name, second.DialerProxy = "outer", exit.Name
	for _, f := range []string{"surge", "singbox", "egern"} {
		data, n, err := RenderWithCount(f, []Endpoint{second, exit, bad}, "")
		if err != nil || n != 0 || strings.Contains(string(data), "edge.example") {
			t.Fatal(f, n, err, string(data))
		}
	}
	bad.Config.Transport, bad.UUID = "grpc", "test-id"
	bad.Config.GRPCServiceName = "rpc"
	data, n, err := RenderWithCount("loon", []Endpoint{exit, bad}, "")
	if err != nil || n != 1 || strings.Contains(string(data), "[Proxy Chain]") || !strings.Contains(string(data), "grpc-service-name=rpc") {
		t.Fatal(string(data), n, err)
	}
	for _, f := range []string{"surge", "loon"} {
		unsafe := nativeEndpoint("line\n[Rule]", "trojan")
		cred := nativeEndpoint("bad value", "trojan")
		cred.Password = "legit\r\n[Rule]"
		clean := nativeEndpoint("good", "trojan")
		clean.Password = "good-secret"
		data, n, err := RenderWithCount(f, []Endpoint{unsafe, cred, clean}, "")
		if err != nil || n != 1 || strings.Count(string(data), "[Rule]") != 1 || !strings.Contains(string(data), "good-secret") {
			t.Fatal(string(data), n, err)
		}
	}
}

func TestSingleNodeSnippetJSON(t *testing.T) {
	e := nativeEndpoint("home", "trojan")
	e.Password, e.RelayRequired = "pw", true
	var out obj
	if err := json.Unmarshal([]byte(e.Snippets()["singbox"]), &out); err != nil || out["password"] != e.Password || out["detour"] != "<你的前置中转名称>" {
		t.Fatal(out, err)
	}
}
