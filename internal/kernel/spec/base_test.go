package spec

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func TestXHTTPModeValidation(t *testing.T) {
	base := Base{Kind: TypeXray}
	for mode, valid := range map[string]bool{"": true, "auto": true, "packet-up": true, "stream-up": true, "stream-one": true, "packet": false, "AUTO": false, "stream-one ": false} {
		cfg, err := json.Marshal(InboundConfig{Transport: "xhttp", XHTTPMode: mode})
		if err != nil {
			t.Fatal(err)
		}
		_, err = base.Parse(model.Inbound{Protocol: "vless", Port: 443, ConfigJSON: string(cfg)})
		if (err == nil) != valid {
			t.Errorf("%q: %v", mode, err)
		}
	}
}

func TestCapabilitiesDoNotExposeCachedSlices(t *testing.T) {
	for _, kind := range []string{TypeSingbox, TypeXray} {
		base := Base{Kind: kind}
		changed := base.Capabilities()
		for index := range changed.Protocols {
			protocol := &changed.Protocols[index]
			protocol.Protocol = "changed"
			protocol.Networks[0] = "changed"
			if len(protocol.MultiUserMethods) > 0 {
				protocol.MultiUserMethods[0] = "changed"
			}
			protocol.Transports[0].Type = "changed"
			protocol.Transports[0].Securities[0] = "changed"
		}
		base.PortNetworks(model.Inbound{Protocol: "vless"})[0] = "changed"
		if !reflect.DeepEqual(base.Capabilities(), base.buildCapabilities()) {
			t.Fatal("mutated cached capabilities", kind)
		}
	}
}
