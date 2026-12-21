package hub_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func TestExternalImportAndPortal(t *testing.T) {
	f := setup(t)
	path := "/api/external-nodes"
	f.request("GET", path, "", 401, nil)
	f.login("first-password", 200)
	f.request("POST", path+"/import", `{"content":"  "}`, 400, nil)
	var result struct {
		Imported []model.ExternalNode
		Errors   []string
	}
	rows := "# comment\r\n\ntrojan://secret@example.test:443#external\nwrong input"
	encoded := base64.RawURLEncoding.EncodeToString([]byte(rows))
	f.request("POST", path+"/import", fmt.Sprintf(`{"content":%q,"tags":["green"]}`, encoded), 200, &result)
	if len(result.Imported) != 1 || len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "4") {
		t.Fatal(result)
	}
	ext := result.Imported[0]
	if !reflect.DeepEqual(ext.Tags, []string{"green"}) || !ext.Enabled || ext.Host != "example.test" {
		t.Fatal(ext)
	}
	f.request("POST", path+"/import", `{"content":"invalid"}`, 200, &result)
	if result.Imported == nil || len(result.Imported) != 0 || len(result.Errors) != 1 {
		t.Fatal(result)
	}
	f.request("POST", path, `{"raw_uri":"invalid"}`, 400, nil)
	f.request("PUT", fmt.Sprintf("%s/%d", path, ext.ID), `{"name":"edited","remark":"a","config_json":{"password":"changed","insecure":true}}`, 200, &ext)
	if ext.Name != "edited" || ext.Remark != "a" || ext.Port != 443 || !strings.Contains(ext.ConfigJSON, "changed") {
		t.Fatal(ext)
	}
	var structured model.ExternalNode
	f.request("POST", path, `{"name":"structured","protocol":"anytls","host":"other.test","port":444,"config_json":"{\"password\":\"psk\"}","enabled":false}`, 201, &structured)
	var list []model.ExternalNode
	f.request("GET", path, "", 200, &list)
	if len(list) != 2 || structured.Tags == nil || !reflect.DeepEqual(list[0], ext) {
		t.Fatal(list)
	}
	f.request("DELETE", fmt.Sprintf("%s/%d", path, structured.ID), "", 200, nil)
	var n model.Node
	f.request("POST", "/api/nodes", `{"name":"node","host":"entry.test"}`, 201, &n)
	var in model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", n.ID), `{"name":"entry","kernel_type":"singbox","protocol":"vless","port":443}`, 201, &in)
	f.request("POST", "/api/relays", fmt.Sprintf(`{"name":"chain","mode":"client_chain","entry_inbound_id":%d,"exit_type":"external","exit_external_id":%d}`, in.ID, ext.ID), 201, nil)
	var u model.User
	f.request("POST", "/api/users", `{"username":"subscriber"}`, 201, &u)
	f.confirmInbounds(n.ID, "singbox")
	var portal struct {
		Endpoints []struct {
			Name, Source, URI string
			DialerProxy       string `json:"dialer_proxy"`
		}
	}
	// Default user policy isolates external nodes strictly.
	f.request("GET", "/api/public/sub/"+u.SubToken, "", 200, &portal)
	if len(portal.Endpoints) != 1 || portal.Endpoints[0].Source != "managed" {
		t.Fatalf("default user must not receive external nodes, got %+v", portal)
	}
	f.request("PUT", fmt.Sprintf("/api/users/%d", u.ID), `{"policy":{"mode":"all","external_mode":"all"}}`, 200, &u)
	portal.Endpoints = nil
	f.request("GET", "/api/public/sub/"+u.SubToken, "", 200, &portal)
	if len(portal.Endpoints) != 3 || portal.Endpoints[0].Source != "managed" || portal.Endpoints[1].Source != "external" || portal.Endpoints[2].Source != "relay" || portal.Endpoints[2].DialerProxy != "entry" || portal.Endpoints[2].URI != "" {
		t.Fatal(portal)
	}
	raw := f.request("GET", "/sub/"+u.SubToken+"?format=uri", "", 200, nil)
	if len(strings.Split(strings.TrimSpace(raw), "\n")) != 2 || !strings.Contains(raw, "changed@example.test") || strings.Contains(raw, "#chain") {
		t.Fatal(raw)
	}
}

func TestServerDetourValidationAndManagedCredentials(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	n, err := f.store.CreateNode(model.Node{Name: "managed", Host: "node.test", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	add := func(kind, configuration string, port int) model.Inbound {
		t.Helper()
		i, err := f.store.CreateInbound(model.Inbound{NodeID: n.ID, Name: kind, KernelType: kind, Protocol: "vless", Enabled: true, ConfigJSON: configuration, Port: port})
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	sb := add("singbox", "{}", 1000)
	xr := add("xray", "{}", 1001)
	const fallback = "a561e85e-8ae6-47d7-9ef4-e1c232906a90"
	target := add("xray", `{"default_uuid":"`+fallback+`","transport":"xhttp","xhttp_path":"/relay"}`, 1002)
	makeRelay := func(entry, exit int64) string {
		return fmt.Sprintf(`{"name":"route","entry_inbound_id":%d,"mode":"server_detour","exit_type":"inbound","exit_inbound_id":%d}`, entry, exit)
	}
	for _, bad := range []string{
		makeRelay(sb.ID, sb.ID), makeRelay(sb.ID, target.ID), makeRelay(sb.ID, 9999), makeRelay(9999, xr.ID),
		strings.Replace(makeRelay(xr.ID, target.ID), "server_detour", "other", 1),
		strings.Replace(makeRelay(xr.ID, target.ID), `"route"`, `"  "`, 1),
		strings.Replace(makeRelay(xr.ID, target.ID), `"exit_type":"inbound"`, `"exit_type":"external"`, 1),
		strings.Replace(makeRelay(xr.ID, target.ID), `"exit_type":"inbound"`, `"exit_type":"inbound","exit_external_id":1`, 1),
	} {
		f.request("POST", "/api/relays", bad, 400, nil)
	}
	var ext model.ExternalNode
	f.request("POST", "/api/external-nodes", `{"raw_uri":"hy2://pw@hy.test:443#hy"}`, 201, &ext)
	f.request("POST", "/api/relays", fmt.Sprintf(`{"name":"hy","mode":"server_detour","entry_inbound_id":%d,"exit_type":"external","exit_external_id":%d}`, xr.ID, ext.ID), 400, nil)
	var r model.Relay
	valid := makeRelay(xr.ID, target.ID)
	f.request("POST", "/api/relays", valid, 201, &r)
	f.request("POST", "/api/relays", valid, 400, nil)
	var disabled model.Relay
	f.request("POST", "/api/relays", strings.Replace(valid, `"name":`, `"enabled":false,"name":`, 1), 201, &disabled)
	f.request("PUT", fmt.Sprintf("/api/relays/%d", disabled.ID), `{"enabled":true}`, 400, nil)
	preview := func() string {
		t.Helper()
		var v struct{ Config string }
		f.request("GET", fmt.Sprintf("/api/nodes/%d/kernels/xray/preview", n.ID), "", 200, &v)
		var cfg struct{ Outbounds []json.RawMessage }
		if err := json.Unmarshal([]byte(v.Config), &cfg); err != nil {
			t.Fatal(err)
		}
		for _, raw := range cfg.Outbounds {
			var ob struct{ Tag string }
			if err := json.Unmarshal(raw, &ob); err != nil {
				t.Fatal(err)
			}
			if ob.Tag == fmt.Sprintf("relay-%d", r.ID) {
				return string(raw)
			}
		}
		return ""
	}
	service := preview()
	if got := service; strings.Contains(got, fallback) || !strings.Contains(got, `"xhttpSettings"`) {
		t.Fatal(got)
	}
	policy := model.AccessPolicy{Mode: "filtered", InboundIDs: []int64{target.ID}}
	first, err := f.store.CreateUser(model.User{Username: "first", Enabled: true, Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.CreateUser(model.User{Username: "second", Enabled: true, Policy: policy}); err != nil {
		t.Fatal(err)
	}
	if got := preview(); got != service || strings.Contains(got, first.UUID) {
		t.Fatal("unexpected managed exit credentials", got)
	}
	target.Enabled = false
	if err = f.store.UpdateInbound(target); err != nil {
		t.Fatal(err)
	}
	if got := preview(); got != "" {
		t.Fatal("disabled exit still rendered")
	}
}

func TestConcurrentEnabledDetours(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var n model.Node
	f.request("POST", "/api/nodes", `{"name":"entry"}`, 201, &n)
	var in model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", n.ID), `{"name":"entry","kernel_type":"xray","protocol":"vless","port":443}`, 201, &in)
	var ext model.ExternalNode
	f.request("POST", "/api/external-nodes", `{"raw_uri":"trojan://pw@host.test:443#exit"}`, 201, &ext)
	payload := fmt.Sprintf(`{"name":"relay","mode":"server_detour","entry_inbound_id":%d,"exit_type":"external","exit_external_id":%d}`, in.ID, ext.ID)
	start := make(chan struct{})
	status := make(chan int, 4)
	for range 4 {
		go func() {
			<-start
			req, err := http.NewRequest("POST", f.url+"/api/relays", strings.NewReader(payload))
			if err != nil {
				status <- 0
				return
			}
			req.Header.Set("Authorization", "Bearer "+f.token)
			res, err := f.client.Do(req)
			if err != nil {
				status <- 0
				return
			}
			res.Body.Close()
			status <- res.StatusCode
		}()
	}
	close(start)
	counts := map[int]int{}
	for range 4 {
		counts[<-status]++
	}
	if counts[201] != 1 || counts[400] != 3 {
		t.Fatal(counts)
	}
}
