package singbox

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
	for _, proto := range strings.Fields("vless vmess trojan shadowsocks hysteria2 tuic anytls") {
		t.Run(proto, func(t *testing.T) {
			i := model.Inbound{ID: 1, Enabled: true, Port: 443, CertID: &cert, KernelType: "singbox", Protocol: proto, ConfigJSON: `{"default_uuid":"8e5d4b96-0162-4ce3-80dd-f7ebbbe8e523","ss_method":"aes-128-gcm","server_password":"credential"}`}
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
			if cfg.Inbounds[0]["type"] != proto || !strings.Contains(string(raw), "in-1") {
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
	i := model.Inbound{ID: 2, Enabled: true, Port: 443, KernelType: "singbox", Protocol: "shadowsocks", ConfigJSON: `{"ss_method":"2022-blake3-aes-128-gcm","server_password":"AAAAAAAAAAAAAAAAAAAAAA=="}`}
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

func TestCustomDNSRendersDoTAndDoH(t *testing.T) {
	a := New()
	in := model.Inbound{
		ID: 1, Enabled: true, Port: 443, KernelType: "singbox", Protocol: "vless",
		ConfigJSON: `{"default_uuid":"8e5d4b96-0162-4ce3-80dd-f7ebbbe8e523"}`,
	}
	raw, err := a.RenderServerConfig(spec.RenderContext{
		Node:     model.Node{Routing: &model.NodeRouting{CustomDNS: []string{"tls://1.1.1.1", "https://dns.google/dns-query"}}},
		Inbounds: []model.Inbound{in},
	})
	if err != nil {
		t.Fatalf("sing-box should support tls:// DoT and https:// DoH, got %v", err)
	}
	var cfg struct {
		DNS struct {
			Servers []map[string]any `json:"servers"`
		} `json:"dns"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	var sawTLS, sawHTTPS bool
	for _, srv := range cfg.DNS.Servers {
		if srv["type"] == "tls" && srv["server"] == "1.1.1.1" {
			sawTLS = true
		}
		if srv["type"] == "https" && srv["server"] == "dns.google" {
			sawHTTPS = true
		}
	}
	if !sawTLS || !sawHTTPS {
		t.Fatalf("expected both tls and https DNS servers in sing-box config, got %+v", cfg.DNS.Servers)
	}
}

func TestCustomDoHPreservesQueryAndEscapes(t *testing.T) {
	for suffix, want := range map[string]string{
		"?key=a%2Bb&flag=1":                "/dns-query?key=a%2Bb&flag=1",
		"/dns-query?client=one&client=two": "/dns-query?client=one&client=two",
		"/private%2Fresolver?q=a+b":        "/private%2Fresolver?q=a+b",
	} {
		dns, _, err := buildSingboxDNS([]string{"https://dns.example" + suffix}, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := dns["servers"].([]obj)[0]["path"]; got != want {
			t.Errorf("%q: got %v, want %q", suffix, got, want)
		}
	}
}
