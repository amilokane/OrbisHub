package xray

import (
	"encoding/json"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	"strings"
	"testing"
)

func TestProtocols(t *testing.T) {
	a := New()
	cert := int64(7)
	for _, proto := range strings.Fields("vless vmess trojan shadowsocks") {
		t.Run(proto, func(t *testing.T) {
			i := model.Inbound{ID: 1, Enabled: true, Port: 443, CertID: &cert, KernelType: "xray", Protocol: proto, ConfigJSON: `{"default_uuid":"8e5d4b96-0162-4ce3-80dd-f7ebbbe8e523","ss_method":"aes-128-gcm","server_password":"credential"}`}
			ctx := spec.RenderContext{Inbounds: []model.Inbound{i}, Node: model.Node{Host: "example.org"}}
			if e := a.ValidateInbound(i); e != nil {
				t.Fatal(e)
			}
			raw, e := a.RenderServerConfig(ctx)
			if e != nil {
				t.Fatal(e)
			}
			var cfg struct{ Inbounds []map[string]any }
			if e = json.Unmarshal(raw, &cfg); e != nil || len(cfg.Inbounds) != 1 {
				t.Fatal(string(raw), e)
			}
			if cfg.Inbounds[0]["protocol"] != proto || !strings.Contains(string(raw), "in-1") {
				t.Fatal(string(raw))
			}
			ep, e := a.ExportEndpoints(ctx)
			if e != nil || len(ep) != 1 || ep[0].Host != "example.org" || ep[0].Port != 443 || ep[0].Protocol != proto {
				t.Fatal(ep, e)
			}
			i.ConfigJSON = `{"transport":"invalid"}`
			if a.ValidateInbound(i) == nil {
				t.Error("invalid transport accepted")
			}
		})
	}
}
func TestAuthorizedSS2022(t *testing.T) {
	i := model.Inbound{ID: 2, Enabled: true, Port: 443, KernelType: "xray", Protocol: "shadowsocks", ConfigJSON: `{"ss_method":"2022-blake3-aes-128-gcm","server_password":"AAAAAAAAAAAAAAAAAAAAAA=="}`}
	ctx := spec.RenderContext{Inbounds: []model.Inbound{i}, Users: map[int64][]model.User{2: {{Username: "alice", Password: "AQEBAQEBAQEBAQEBAQEBAQ=="}}}}
	a := New()
	raw, e := a.RenderServerConfig(ctx)
	if e != nil || !strings.Contains(string(raw), "alice") {
		t.Fatal(string(raw), e)
	}
	ep, e := a.ExportEndpoints(ctx)
	if e != nil || len(ep) != 1 || ep[0].Password != "AAAAAAAAAAAAAAAAAAAAAA==:AQEBAQEBAQEBAQEBAQEBAQ==" {
		t.Fatal(ep, e)
	}
}
func TestRealityVisionAndXHTTP(t *testing.T) {
	for _, cfg := range []string{`{"security":"reality","flow":"xtls-rprx-vision","reality_dest":"example.org:443","reality_private_key":"dwdtCnMYpX08FsFyUbJmRd9ML4frwJkqsXf7pR25LCo","reality_server_names":["example.org"],"reality_short_ids":["0011"],"default_uuid":"8e5d4b96-0162-4ce3-80dd-f7ebbbe8e523"}`, `{"transport":"xhttp","xhttp_path":"/test","xhttp_mode":"auto"}`} {
		ctx := spec.RenderContext{Inbounds: []model.Inbound{{Enabled: true, KernelType: "xray", Protocol: "vless", Port: 443, ConfigJSON: cfg}}}
		a := New()
		raw, e := a.RenderServerConfig(ctx)
		if e != nil {
			t.Fatal(string(raw), e)
		}
		if strings.Contains(cfg, "reality") {
			if !strings.Contains(string(raw), "xtls-rprx-vision") {
				t.Fatal(string(raw))
			}
			ep, e := a.ExportEndpoints(ctx)
			if e != nil || ep[0].Config.RealityPrivateKey != "" {
				t.Fatal(ep, e)
			}
		} else if !strings.Contains(string(raw), "xhttpSettings") {
			t.Fatal(string(raw))
		}
	}
}

func TestCustomDNSRejectsDoTAndRendersSupportedServers(t *testing.T) {
	a := New()
	baseInbound := model.Inbound{
		ID: 1, Enabled: true, Port: 443, KernelType: "xray", Protocol: "vless",
		ConfigJSON: `{"default_uuid":"8e5d4b96-0162-4ce3-80dd-f7ebbbe8e523"}`,
	}

	// DoT-only must return an explicit error instead of silently omitting dns.
	if _, err := a.RenderServerConfig(spec.RenderContext{
		Node:     model.Node{Routing: &model.NodeRouting{CustomDNS: []string{"tls://1.1.1.1"}}},
		Inbounds: []model.Inbound{baseInbound},
	}); err == nil || !strings.Contains(err.Error(), "DNS-over-TLS") {
		t.Fatalf("expected Xray to reject tls:// DoT DNS, got err=%v", err)
	}

	// Mixed DoH + DoT must also fail explicitly rather than silently dropping DoT.
	if _, err := a.RenderServerConfig(spec.RenderContext{
		Node:     model.Node{Routing: &model.NodeRouting{CustomDNS: []string{"https://1.1.1.1/dns-query", "tls://8.8.8.8"}}},
		Inbounds: []model.Inbound{baseInbound},
	}); err == nil {
		t.Fatal("expected Xray to reject mixed custom DNS containing tls://")
	}

	// Supported DoH and plain IP servers render cleanly.
	raw, err := a.RenderServerConfig(spec.RenderContext{
		Node:     model.Node{Routing: &model.NodeRouting{CustomDNS: []string{"https://1.1.1.1/dns-query", "8.8.8.8"}}},
		Inbounds: []model.Inbound{baseInbound},
	})
	if err != nil {
		t.Fatalf("expected supported DNS to render, got %v", err)
	}
	if !strings.Contains(string(raw), `"https://1.1.1.1/dns-query"`) || !strings.Contains(string(raw), `"8.8.8.8"`) {
		t.Fatalf("rendered Xray config missing DNS servers: %s", string(raw))
	}
}

func TestCustomDNSIPPortsAreStructured(t *testing.T) {
	servers := []string{"1.1.1.1:5353", "[2001:db8::1]:5300", "2001:db8::2", "https://dns.example:444/dns-query"}
	raw, err := New().RenderServerConfig(spec.RenderContext{Node: model.Node{Routing: &model.NodeRouting{CustomDNS: servers}}})
	if err != nil {
		t.Fatal(err)
	}
	var result struct{ DNS struct{ Servers []any } }
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	got := result.DNS.Servers
	if len(got) != 4 || got[2] != servers[2] || got[3] != servers[3] {
		t.Fatal(got)
	}
	for index, name := range []string{"1.1.1.1", "2001:db8::1"} {
		server, ok := got[index].(obj)
		if !ok || server["address"] != name || server["port"] != []float64{5353, 5300}[index] {
			t.Fatal(got)
		}
	}
}
