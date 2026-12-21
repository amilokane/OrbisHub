package hub_test

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

func TestRealityKeyPairOnInboundSave(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"edge","host":"edge.test"}`, 201, &node)
	const private = "dwdtCnMYpX08FsFyUbJmRd9ML4frwJkqsXf7pR25LCo"
	const public = "hSDwCYkwp1R0i33ctD73Wg2_Og0mOBr066SpjqqbTmo"
	body := func(priv, pub string) string {
		cfg := fmt.Sprintf(`{"security":"reality","reality_dest":"edge.test:443","reality_server_names":["edge.test"],"reality_private_key":%q,"reality_public_key":%q,"default_uuid":"67a38b17-b47e-4b7a-9818-aec9d85baae5","extension":{"keep":true}}`, priv, pub)
		return fmt.Sprintf(`{"kernel_type":"singbox","protocol":"vless","port":443,"config_json":%q}`, cfg)
	}
	var in model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), body(private+"=", ""), 201, &in)
	f.confirmInbounds(node.ID, "singbox")
	path := fmt.Sprintf("/api/inbounds/%d", in.ID)
	checkKeys := func() {
		t.Helper()
		stored, err := f.store.GetInbound(in.ID)
		if err != nil {
			t.Fatal(err)
		}
		var cfg map[string]json.RawMessage
		if err := json.Unmarshal([]byte(stored.ConfigJSON), &cfg); err != nil {
			t.Fatal(err)
		}
		if string(cfg["reality_private_key"]) != fmt.Sprintf("%q", private) || string(cfg["reality_public_key"]) != fmt.Sprintf("%q", public) || string(cfg["extension"]) != `{"keep":true}` {
			t.Fatal("key pair or extension not retained")
		}
		var exported struct{ URI string }
		f.request("GET", path+"/uri", "", 200, &exported)
		uri, err := url.Parse(exported.URI)
		if err != nil || uri.Query().Get("pbk") != public {
			t.Fatal("missing derived public key", err)
		}
	}
	checkKeys()
	f.request("PUT", path, body(private, strings.ReplaceAll(public, "_", "/")+"="), 200, nil)
	f.request("PUT", path, body(private, ""), 200, nil)
	f.confirmInbounds(node.ID, "singbox")
	checkKeys()
	if msg := f.request("PUT", path, body(private, private), 400, nil); !strings.Contains(msg, "does not match") {
		t.Fatal(msg)
	}
	f.request("PUT", path, body("bad-private", ""), 400, nil)
	f.request("PUT", path, body(private, "bad-public"), 400, nil)
	checkKeys()
}

func TestInboundURI(t *testing.T) {
	f := setup(t)
	f.request("GET", "/api/inbounds/1/uri", "", 401, nil)
	f.login("first-password", 200)
	f.request("GET", "/api/inbounds/999/uri", "", 404, nil)

	node, err := f.store.CreateNode(model.Node{Name: "edge", Host: "edge.example", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	create := func(proto, kind, config string) model.Inbound {
		t.Helper()
		in, err := f.store.CreateInbound(model.Inbound{
			Name: "Share " + proto, NodeID: node.ID, Protocol: proto, KernelType: kind,
			Port: 443, ConfigJSON: config, Enabled: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	const defaultID = "67a38b17-b47e-4b7a-9818-aec9d85baae5"
	defaults := create("vless", "xray", `{"default_uuid":"`+defaultID+`","transport":"ws","ws_path":"/socket"}`)
	usersOnly := create("vless", "singbox", "{}")
	unshared := create("vless", "xray", `{"server_password":"irrelevant-for-vless"}`)
	ss := create("shadowsocks", "singbox", `{"ss_method":"aes-128-gcm","server_password":"edge-secret"}`)
	const serverPSK = "AAAAAAAAAAAAAAAAAAAAAA=="
	const identityPSK = "AQEBAQEBAQEBAQEBAQEBAQ=="
	ss2022 := create("shadowsocks", "xray", `{"ss_method":"2022-blake3-aes-128-gcm","server_password":"`+serverPSK+`"}`)
	defaults.Enabled = false
	if err := f.store.UpdateInbound(defaults); err != nil {
		t.Fatal(err)
	}

	addUser := func(user model.User) model.User {
		t.Helper()
		u, err := f.store.CreateUser(user)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	addUser(model.User{Username: "disabled"})
	addUser(model.User{Username: "expired", Enabled: true, ExpireAt: time.Now().Add(-time.Hour).Unix()})
	addUser(model.User{Username: "wrong-node", Enabled: true, Policy: model.AccessPolicy{
		Mode: "filtered", NodeIDs: []int64{node.ID + 1},
	}})
	policy := model.AccessPolicy{Mode: "filtered", InboundIDs: []int64{usersOnly.ID, ss2022.ID}}
	first := addUser(model.User{Username: "first", Enabled: true, Policy: policy, Password: identityPSK})
	addUser(model.User{Username: "second", Enabled: true, Policy: policy})

	path := func(in model.Inbound) string { return fmt.Sprintf("/api/inbounds/%d/uri", in.ID) }
	getURI := func(in model.Inbound) *url.URL {
		t.Helper()
		var got struct {
			ID         int64
			Name       string
			Protocol   string
			KernelType string `json:"kernel_type"`
			URI        string
		}
		f.request("GET", path(in), "", 200, &got)
		if got.ID != in.ID || got.Name != in.Name || got.KernelType != in.KernelType || got.Protocol != in.Protocol {
			t.Fatalf("unexpected share metadata: %+v", got)
		}
		u, err := url.Parse(got.URI)
		if err != nil || u.Host != "edge.example:443" || u.Fragment != in.Name {
			t.Fatalf("unexpected share URI %q (%v)", got.URI, err)
		}
		return u
	}
	u := getURI(defaults)
	if u.Scheme != "vless" || u.User.Username() != defaultID || u.Query().Get("type") != "ws" || u.Query().Get("path") != "/socket" {
		t.Fatal(u)
	}
	stored, err := f.store.GetInbound(defaults.ID)
	if err != nil || stored.Enabled {
		t.Fatalf("sharing a disabled inbound changed its state: enabled=%t, err=%v", stored.Enabled, err)
	}
	u = getURI(usersOnly)
	if u.Scheme != "vless" || u.User.Username() != first.UUID {
		t.Fatalf("expected first authorized user's UUID, got %s", u)
	}
	f.request("GET", path(ss), "", 400, nil)
	u = getURI(ss2022)
	if password, ok := u.User.Password(); !ok || password != serverPSK+":"+identityPSK || u.User.Username() != "2022-blake3-aes-128-gcm" || u.Scheme != "ss" {
		t.Fatalf("expected both SS2022 keys in the share URI")
	}
	var failure struct{ Error string }
	f.request("GET", path(unshared), "", 400, &failure)
	if !strings.Contains(failure.Error, "credentials") {
		t.Fatalf("expected a missing credentials message, got %q", failure.Error)
	}
}
