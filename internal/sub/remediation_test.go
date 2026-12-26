package sub

import (
	"github.com/orbishub/orbishub/internal/model"
	"strings"
	"testing"
	"time"
)

func TestHy2AuthoritiesAndExplicitObfs(t *testing.T) {
	for _, sample := range []struct {
		uri   string
		port  int
		ports string
	}{
		{"hy2://pass@example.org", 443, ""},
		{"hysteria2://pass@[2001:db8::1]", 443, ""},
		{"hy2://pass@[2001:db8::1]:5000-5010,6000-6010?obfs=gecko&obfs-password=test", 5000, "5000-5010,6000-6010"},
		{"hy2://pass@example.org:443,8443?obfs=salamander&obfs-password=test", 443, "443,8443"},
	} {
		parsed, err := parseExternalURI(sample.uri)
		if err != nil {
			t.Errorf("%s: %v", sample.uri, err)
			continue
		}
		endpoint, err := ExternalNodeToEndpoint(parsed)
		if err != nil || endpoint.Port != sample.port || endpoint.Config.Hy2HopPorts != sample.ports {
			t.Fatalf("%s: %d %s %v", sample.uri, endpoint.Port, endpoint.Config.Hy2HopPorts, err)
		}
		rendered := endpoint.URI()
		if sample.ports != "" && !strings.Contains(rendered, ":"+sample.ports) {
			t.Error(rendered)
		}
		if strings.Contains(sample.uri, "gecko") && !strings.Contains(rendered, "obfs=gecko") {
			t.Error(rendered)
		}
		if _, err = parseExternalURI(rendered); err != nil {
			t.Error(rendered, err)
		}
	}
	for _, bad := range []string{"hy2://pass@example.org?obfs=unknown&obfs-password=x", "hy2://pass@example.org?obfs=salamander"} {
		if _, err := parseExternalURI(bad); err == nil {
			t.Error(bad)
		}
	}
}

func TestForwardPreservesTLSAndVisualNamespace(t *testing.T) {
	user := model.User{Enabled: true, UUID: "user", Policy: model.AccessPolicy{ExternalMode: "all"}}
	entry := model.Node{ID: 1, Name: "entry", Host: "entry.example", Enabled: true}
	inbound := model.Inbound{ID: 1, NodeID: 1, KernelType: "xray", Name: "line", Enabled: true, Protocol: "vless", Port: 443}
	exit, err := parseExternalURI("trojan://pass@exit.example:443#exit")
	if err != nil {
		t.Fatal(err)
	}
	exit.ID = 2
	relay := model.Relay{Name: "forward", Enabled: true, Mode: "port_forward", ListenPort: 8443, EntryInboundID: 1, ExitType: "external", ExitExternalID: &exit.ID}
	endpoints, err := ExportAll(user, []model.Node{entry}, []model.Inbound{inbound}, []model.ExternalNode{exit}, []model.Relay{relay}, time.Now())
	if err != nil || len(endpoints) != 3 || endpoints[2].Host != entry.Host || endpoints[2].Config.SNI != "exit.example" {
		t.Fatalf("%+v %v", endpoints, err)
	}
	for _, name := range []string{"direct", "REJECT", "Auto", "PROXY", "forward"} {
		rules := model.SubVisualRules{Groups: []model.VisualProxyGroupRule{{Name: name}}}
		if _, _, _, _, err := RenderWithVisualRules("singbox", endpoints, "", rules, RenderOptions{}); err == nil {
			t.Error(name)
		}
	}
}
