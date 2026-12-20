package hub_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestNodeAccessWritesAndBackup(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	for _, fields := range []string{
		`"node_role":"other"`, `"access_mode":"private"`,
		`"routing":{"allowed_source_cidrs":["not-an-ip"]}`,
	} {
		f.request("POST", "/api/nodes", `{"name":"invalid",`+fields+"}", 400, nil)
	}
	var n model.Node
	f.request("POST", "/api/nodes", `{"name":"home","node_role":"residential","access_mode":"byo_relay","routing":{"block_cn_inbound":true,"allowed_source_cidrs":["240e::2","1.2.3.4/27"]}}`, 201, &n)
	path := fmt.Sprintf("/api/nodes/%d", n.ID)
	f.request("PUT", path, `{"node_role":"Direct"}`, 400, nil)
	f.request("PUT", path, `{"access_mode":"self"}`, 400, nil)
	f.request("PUT", path, `{"routing":{"allowed_source_cidrs":["188.1.1.1/33"]}}`, 400, nil)
	for _, source := range []string{"2001:db8::%zone", "127.0..1", "localhost", " 8.8.8.8", "192.0.2.0/42"} {
		f.request("PUT", path+"/routing", fmt.Sprintf(`{"allowed_source_cidrs":[%q]}`, source), 400, nil)
	}
	cidrs := strings.Repeat(`"1.1.1.1",`, 63) + `"::1"`
	f.request("PUT", path+"/routing", `{"allowed_source_cidrs":[`+cidrs+`,"8.8.4.4"]}`, 400, nil)
	f.request("PUT", path+"/routing", `{"allowed_source_cidrs":[`+cidrs+`]}`, 200, nil)
	f.request("PUT", path, `{"access_mode":"managed_relay_only","routing":{"relay_whitelist_only":true,"allowed_source_cidrs":["8.8.4.4","2001:db8::/56"]}}`, 200, nil)
	f.request("PUT", path, `{"name":"updated"}`, 200, nil)
	check := func() {
		t.Helper()
		var got model.Node
		f.request("GET", path, "", 200, &got)
		if got.NodeRole != "residential" || got.AccessMode != "managed_relay_only" || got.Routing == nil ||
			!got.Routing.RelayWhitelistOnly || !slices.Equal(got.Routing.AllowedSourceCIDRs, []string{"8.8.4.4", "2001:db8::/56"}) {
			t.Fatalf("lost config on update or restore: %+v", got)
		}
	}
	check()
	backup, err := f.store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if backup.SchemaVersion != db.SchemaVersion {
		t.Fatalf("schema %d", backup.SchemaVersion)
	}
	config := backup.Data.Nodes[0]["config"].(string)
	for _, version := range []int{5, 6, 7, db.SchemaVersion} {
		backup.FormatRevision = 0
		if version >= 18 {
			backup.FormatRevision = 1
		}
		backup.SchemaVersion = version
		for _, change := range [][2]string{{"residential", "unknown"}, {"managed_relay_only", "typo"}, {"8.8.4.4", "egress.invalid"}} {
			backup.Data.Nodes[0]["config"] = strings.Replace(config, change[0], change[1], 1)
			if err := f.store.RestoreBackup(t.Context(), backup); !errors.Is(err, db.ErrInvalidBackup) {
				t.Fatalf("v%d invalid field %s accepted: %v", version, change[0], err)
			}
		}
		backup.Data.Nodes[0]["config"] = config
		if err := f.store.RestoreBackup(t.Context(), backup); err != nil {
			t.Fatal(err)
		}
		check()
		backup.Data.Nodes[0]["config"] = `{"name":"legacy","enabled":true}`
		if err := f.store.RestoreBackup(t.Context(), backup); err != nil {
			t.Fatal(err)
		}
		got, err := f.store.GetNode(n.ID)
		if err != nil || got.NodeRole != "" || got.AccessMode != "" || got.Routing != nil {
			t.Fatalf("v%d legacy node: %+v %v", version, got, err)
		}
	}
}

func TestRelayEditsPushResidentialSourcePolicy(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var home, entry, global model.Node
	f.request("POST", "/api/nodes", `{"name":"residential","node_role":"residential","routing":{"relay_whitelist_only":true,"allowed_source_cidrs":["114.114.114.114"]}}`, 201, &home)
	f.request("POST", "/api/nodes", `{"name":"entry","host":"223.5.5.5"}`, 201, &entry)
	createInbound := func(node model.Node) model.Inbound {
		t.Helper()
		in, err := f.store.CreateInbound(model.Inbound{NodeID: node.ID, KernelType: "singbox", Protocol: "vless", Port: 443, Listen: "0.0.0.0", Enabled: true, ConfigJSON: `{"default_uuid":"c74b1764-84dc-4ed6-9cf1-7b51fd010e01"}`})
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	in, out := createInbound(entry), createInbound(home)
	cert, err := f.store.CreateCertificate(model.Certificate{Name: "entry", Domain: "entry.example", Provider: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	in.CertID = &cert.ID
	if err := f.store.UpdateInbound(in); err != nil {
		t.Fatal(err)
	}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": {"Bearer " + home.Token}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	checkPush := func(sources ...string) {
		t.Helper()
		if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var msg p.Envelope
		var cfg p.PushKernelConfigPayload
		if err := conn.ReadJSON(&msg); err != nil || msg.Type != p.PushKernelConfig || json.Unmarshal(msg.Payload, &cfg) != nil {
			t.Fatal("missing resync", err, msg.Type)
		}
		var doc struct {
			Route struct {
				Rules []struct {
					Source []string `json:"source_ip_cidr"`
					Invert bool
					Action string
				}
			}
		}
		if err := json.Unmarshal(cfg.Config, &doc); err != nil {
			t.Fatal(err)
		}
		want := append([]string{"127.0.0.0/8", "::1/128", "114.114.114.114/32"}, sources...)
		slices.Sort(want)
		var got []string
		for _, rule := range doc.Route.Rules {
			if rule.Invert && rule.Action == "reject" {
				got = rule.Source
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("pushed source allowlist %v, want %v", got, want)
		}
		ack, _ := p.NewEnvelope(p.ConfigAck, msg.RequestID, p.ConfigAckPayload{CommandAckPayload: p.CommandAckPayload{OK: true}, ConfigHash: cfg.ConfigHash})
		if err := conn.WriteJSON(ack); err != nil {
			t.Fatal(err)
		}
	}
	const globalIP = "240e::1234/128"
	f.request("POST", "/api/nodes", `{"name":"global","host":"[240e::1234]","node_role":"relay"}`, 201, &global)
	checkPush(globalIP)
	var chain model.Relay
	f.request("POST", "/api/relays", fmt.Sprintf(`{"name":"chain","mode":"client_chain","entry_inbound_id":%d,"exit_type":"inbound","exit_inbound_id":%d}`, in.ID, out.ID), 201, &chain)
	checkPush(globalIP, "223.5.5.5/32")
	f.request("PUT", fmt.Sprintf("/api/nodes/%d", entry.ID), `{"host":"223.6.6.6"}`, 200, nil)
	checkPush(globalIP, "223.6.6.6/32")
	f.request("PUT", fmt.Sprintf("/api/relays/%d", chain.ID), `{"enabled":false}`, 200, nil)
	checkPush(globalIP)
	f.request("PUT", fmt.Sprintf("/api/nodes/%d", global.ID), `{"node_role":"direct"}`, 200, nil)
	checkPush()
	f.request("PUT", fmt.Sprintf("/api/relays/%d", chain.ID), `{"enabled":true,"mode":"server_detour"}`, 200, nil)
	checkPush("223.6.6.6/32")
	f.request("DELETE", fmt.Sprintf("/api/certificates/%d?force=1", cert.ID), "", 200, nil)
	checkPush()
	f.request("PATCH", fmt.Sprintf("/api/inbounds/%d", in.ID), `{"enabled":true}`, 200, nil)
	checkPush("223.6.6.6/32")
	f.request("DELETE", fmt.Sprintf("/api/nodes/%d", entry.ID), "", 200, nil)
	checkPush()
}
