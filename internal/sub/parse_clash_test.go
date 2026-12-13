package sub

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func TestParseExternalImportClashYAML(t *testing.T) {
	clash := `
proxies:
  - name: "HK-VLESS"
    type: vless
    server: hk.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    servername: www.microsoft.com
    client-fingerprint: chrome
    flow: xtls-rprx-vision
    reality-opts:
      public-key: abcdef123456
      short-id: 01ab
  - name: "HK-AnyTLS"
    type: anytls
    server: any.example.com
    port: 15006
    password: secret-password
    sni: ixigua.com
    alpn:
      - h2
    client-fingerprint: chrome
    fingerprint: "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899"
    skip-cert-verify: true
    idle-session-check-interval: 30
    idle-session-timeout: 30
    min-idle-session: 1
    tfo: true
  - name: "US-HY2"
    type: hysteria2
    server: us.example.com
    port: 8443
    password: hy2-password
    sni: us.example.com
    up: 100 Mbps
    down: 500 Mbps
    insecure: true
  - name: "SG-Trojan-WS"
    type: trojan
    server: sg.example.com
    port: 443
    password: tr-password
    sni: sg.example.com
    network: ws
    ws-opts:
      path: /ws
      headers:
        Host: cdn.example.com
  - name: "Unsupported"
    type: ssr
    server: bad.example.com
    port: 443
`
	nodes, errs := ParseExternalImport(clash)
	if len(nodes) != 4 {
		t.Fatalf("expected 4 valid nodes, got %d (errs=%v)", len(nodes), errs)
	}
	if len(errs) != 1 {
		t.Fatalf("expected 1 error for unsupported protocol, got %v", errs)
	}
	ep, err := ExternalNodeToEndpoint(nodes[1])
	if err != nil {
		t.Fatalf("anytls ExternalNodeToEndpoint: %v", err)
	}
	if !ep.Insecure || ep.CertFingerprint == "" {
		t.Fatalf("expected insecure=true and cert_fingerprint preserved, got %+v", ep)
	}
	rendered, count, err := RenderWithCount("mihomo", []Endpoint{ep}, "")
	if err != nil || count != 1 {
		t.Fatalf("render mihomo failed: %v (count=%d)", err, count)
	}
	yamlStr := string(rendered)
	for _, want := range []string{
		"skip-cert-verify: true",
		"fingerprint: aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899",
		"idle-session-check-interval: 30",
		"idle-session-timeout: 30",
		"min-idle-session: 1",
		"tfo: true",
	} {
		if !strings.Contains(yamlStr, want) {
			t.Fatalf("rendered mihomo missing %q:\n%s", want, yamlStr)
		}
	}
}

func TestParseExternalImportSingboxJSONAndInfoFilter(t *testing.T) {
	sb := `{"outbounds":[
		{"type":"selector","tag":"PROXY","outbounds":["HK-01"]},
		{"type":"anytls","tag":"HK-01","server":"hk.example.com","server_port":443,"password":"pw","tls":{"enabled":true,"server_name":"ixigua.com","insecure":true,"alpn":["h2"],"utls":{"enabled":true,"fingerprint":"chrome"}}}
	]}`
	nodes, errs := ParseExternalImport(sb)
	if len(nodes) != 1 || len(errs) != 0 || nodes[0].Protocol != "anytls" {
		t.Fatalf("unexpected sing-box parse: nodes=%+v errs=%v", nodes, errs)
	}
	ep, err := ExternalNodeToEndpoint(nodes[0])
	if err != nil || !ep.Insecure || ep.Config.SNI != "ixigua.com" {
		t.Fatalf("unexpected sing-box endpoint: %+v (%v)", ep, err)
	}
	for _, info := range []string{"Traffic Reset：25 Days Left", "Expire Date：2027/01/01", "24.05 GB | 200 GB", "剩余流量：120GB"} {
		if !IsAirportInfoNode(info) {
			t.Errorf("expected %q to be detected as airport info node", info)
		}
	}
	for _, real := range []string{"🇭🇰 Hong Kong 01", "🇯🇵 Japan 05", "US-LosAngeles"} {
		if IsAirportInfoNode(real) {
			t.Errorf("false positive airport info node for %q", real)
		}
	}
}

func TestSingboxImportUnsupportedTransport(t *testing.T) {
	nodes, diagnostics := ParseExternalImport(`{"outbounds":[{"type":"vless","tag":"incompatible","server":"example.test","server_port":443,"uuid":"11111111-2222-3333-4444-555555555555","transport":{"type":"httpupgrade"}}]}`)
	if len(nodes) != 0 || len(diagnostics) != 1 || !strings.Contains(diagnostics[0], "httpupgrade") || !strings.Contains(diagnostics[0], "incompatible") {
		t.Fatalf("unexpected import result: %v %v", nodes, diagnostics)
	}
}

func TestClashEmptyTransportOptsForceInsecureAndVMessIPv6(t *testing.T) {
	clash := `
proxies:
  - name: "TCP-EmptyOpts"
    type: vless
    server: tcp.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    network: tcp
    tls: true
    ws-opts: {}
    grpc-opts: {}
  - name: "VLESS-Reality"
    type: vless
    server: real.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    reality-opts:
      public-key: pubkey123
      short-id: ab12
  - name: "SS-Plain"
    type: ss
    server: ss.example.com
    port: 8388
    cipher: aes-128-gcm
    password: pass
`
	nodes, errs := ParseExternalImport(clash)
	if len(nodes) != 3 || len(errs) != 0 {
		t.Fatalf("unexpected parse: nodes=%d errs=%v", len(nodes), errs)
	}
	ApplyForceInsecure(nodes)
	var tcpCfg, realCfg, ssCfg model.ExternalNodeConfig
	_ = json.Unmarshal([]byte(nodes[0].ConfigJSON), &tcpCfg)
	_ = json.Unmarshal([]byte(nodes[1].ConfigJSON), &realCfg)
	_ = json.Unmarshal([]byte(nodes[2].ConfigJSON), &ssCfg)
	if tcpCfg.Transport != "tcp" || !tcpCfg.Insecure {
		t.Fatalf("expected tcp transport preserved and TLS insecure applied, got %+v", tcpCfg)
	}
	if realCfg.Security != "reality" || realCfg.Insecure {
		t.Fatalf("ApplyForceInsecure must not set insecure on Reality, got %+v", realCfg)
	}
	if ssCfg.Insecure {
		t.Fatalf("ApplyForceInsecure must not set insecure on Shadowsocks, got %+v", ssCfg)
	}

	// VMess with bracketed IPv6 host and uppercase Net/TLS.
	rawVMess := base64.StdEncoding.EncodeToString([]byte(`{"v":"2","ps":"v6","add":"[2001:db8::1]","port":"443","id":"uid","net":"WS","host":"cdn.example","path":"/ws","tls":"TLS"}`))
	vmNodes, vmErrs := ParseExternalURIs("vmess://" + rawVMess)
	if len(vmNodes) != 1 || len(vmErrs) != 0 {
		t.Fatalf("vmess parse failed: %v %v", vmNodes, vmErrs)
	}
	var vmCfg model.ExternalNodeConfig
	_ = json.Unmarshal([]byte(vmNodes[0].ConfigJSON), &vmCfg)
	if vmNodes[0].Host != "2001:db8::1" || vmCfg.Transport != "ws" || vmCfg.Security != "tls" || vmCfg.WSHost != "cdn.example" || vmCfg.WSPath != "/ws" {
		t.Fatalf("unexpected vmess parsed node=%+v cfg=%+v", vmNodes[0], vmCfg)
	}
}
