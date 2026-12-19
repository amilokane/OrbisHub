package hub_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func TestDetourRejectsUnavailableExit(t *testing.T) {
	for _, kind := range []string{"singbox", "xray"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t)
			f.login("first-password", 200)
			var entryNode, exitNode model.Node
			f.request("POST", "/api/nodes", `{"name":"entry","host":"entry.test"}`, 201, &entryNode)
			f.request("POST", "/api/nodes", `{"name":"exit","host":"exit.test"}`, 201, &exitNode)
			var entry, exit model.Inbound
			f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", entryNode.ID), fmt.Sprintf(`{"kernel_type":%q,"protocol":"vless","port":443}`, kind), 201, &entry)
			f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", exitNode.ID), `{"kernel_type":"xray","protocol":"vless","port":443}`, 201, &exit)
			var relay model.Relay
			f.request("POST", "/api/relays", fmt.Sprintf(`{"name":"detour","mode":"server_detour","entry_inbound_id":%d,"exit_type":"inbound","exit_inbound_id":%d}`, entry.ID, exit.ID), 201, &relay)
			preview := func(blocked bool) {
				t.Helper()
				var p struct{ Config string }
				f.request("GET", fmt.Sprintf("/api/nodes/%d/kernels/%s/preview", entryNode.ID, kind), "", 200, &p)
				type rule struct {
					Inbound, InboundTag           []string
					Outbound, OutboundTag, Action string
				}
				var config struct {
					Route, Routing struct{ Rules []rule }
					Outbounds      []struct{ Tag, Protocol string }
				}
				if err := json.Unmarshal([]byte(p.Config), &config); err != nil {
					t.Fatal(err)
				}
				entryTag := fmt.Sprintf("in-%d", entry.ID)
				relayTag := fmt.Sprintf("relay-%d", relay.ID)
				if kind == "singbox" {
					for _, rule := range config.Route.Rules {
						if slices.Contains(rule.Inbound, entryTag) && rule.Action != "sniff" {
							if blocked && rule.Action == "reject" || !blocked && rule.Outbound == relayTag {
								return
							}
							break
						}
					}
				} else {
					for _, rule := range config.Routing.Rules {
						if slices.Contains(rule.InboundTag, entryTag) {
							if !blocked && rule.OutboundTag == relayTag {
								return
							}
							for _, ob := range config.Outbounds {
								if blocked && ob.Tag == rule.OutboundTag && ob.Protocol == "blackhole" {
									return
								}
							}
							break
						}
					}
				}
				t.Fatalf("entry route has blocked=%t expectation, got %s", blocked, p.Config)
			}
			preview(false)
			exitPath := fmt.Sprintf("/api/inbounds/%d", exit.ID)
			f.request("PATCH", exitPath, `{"enabled":false}`, 200, nil)
			preview(true)
			f.request("PATCH", exitPath, `{"enabled":true}`, 200, nil)
			preview(false)
			if kind == "singbox" {
				f.request("PUT", exitPath, `{"kernel_type":"xray","protocol":"vless","port":443,"config_json":"{\"transport\":\"xhttp\"}"}`, 200, nil)
				preview(true)
				f.request("DELETE", exitPath, "", 200, nil)
			} else {
				f.request("DELETE", fmt.Sprintf("/api/nodes/%d", exitNode.ID), "", 200, nil)
			}
			preview(true)
			raw := f.request("GET", "/api/backup/export", "", 200, nil)
			f.request("POST", "/api/backup/restore", raw, 200, nil)
			preview(true)
			f.request("PUT", fmt.Sprintf("/api/relays/%d", relay.ID), `{"enabled":false}`, 200, nil)
		})
	}
}

func TestDetourCyclesRejectedOnCreateUpdateEnableAndRestore(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var n model.Node
	f.request("POST", "/api/nodes", `{"name":"entry","host":"node.test"}`, 201, &n)
	var ids []int64
	for port := 1001; port <= 1004; port++ {
		var in model.Inbound
		f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", n.ID), fmt.Sprintf(`{"kernel_type":"xray","protocol":"vless","port":%d}`, port), 201, &in)
		ids = append(ids, in.ID)
	}
	body := func(entry, exit int64, enabled bool) string {
		return fmt.Sprintf(`{"name":"chain","mode":"server_detour","entry_inbound_id":%d,"exit_type":"inbound","exit_inbound_id":%d,"enabled":%t}`, entry, exit, enabled)
	}
	for i := range 2 {
		f.request("POST", "/api/relays", body(ids[i], ids[i+1], true), 201, nil)
	}
	checkCycle := func(method, path, b string) {
		t.Helper()
		if msg := f.request(method, path, b, 400, nil); !strings.Contains(msg, "cycle") {
			t.Fatalf("expected cycle error, got %s", msg)
		}
	}
	checkCycle("POST", "/api/relays", body(ids[2], ids[0], true))
	var closing model.Relay
	f.request("POST", "/api/relays", body(ids[2], ids[0], false), 201, &closing)
	path := fmt.Sprintf("/api/relays/%d", closing.ID)
	checkCycle("PUT", path, `{"enabled":true}`)
	f.request("PUT", path, body(ids[2], ids[3], true), 200, nil)
	checkCycle("PUT", path, body(ids[2], ids[0], true))
	b, err := f.store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b.Data.Relays[2]["exit_inbound_id"] = ids[0]
	for _, version := range []int{5, 6, 7} {
		b.FormatRevision = 0
		if version == 18 {
			b.FormatRevision = 1
		}
		b.SchemaVersion = version
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		checkCycle("POST", "/api/backup/restore", string(raw))
	}
	actual, err := f.store.GetRelay(closing.ID)
	if err != nil || actual.ExitInboundID == nil || *actual.ExitInboundID != ids[3] {
		t.Fatal("failed restore changed the active route", err, actual)
	}
}
