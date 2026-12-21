package hub_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/orbishub/orbishub/internal/agent"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"strings"
	"testing"
	"time"
)

func TestListInbounds(t *testing.T) {
	f := setup(t)
	const path = "/api/inbounds"
	f.request("GET", path, "", 401, nil)
	f.login("first-password", 200)
	check := func(query string, ids ...int64) {
		t.Helper()
		var got []model.Inbound
		f.request("GET", path+query, "", 200, &got)
		if got == nil || len(got) != len(ids) {
			t.Fatalf("%q: got %#v, want IDs %v", query, got, ids)
		}
		for i, id := range ids {
			if got[i].ID != id {
				t.Fatalf("%q: got ID %d at %d, want %d", query, got[i].ID, i, id)
			}
		}
	}
	check("")
	var a, b model.Node
	f.request("POST", "/api/nodes", `{"name":"a"}`, 201, &a)
	f.request("POST", "/api/nodes", `{"name":"b"}`, 201, &b)
	add := func(node int64, kind, proto string, port int) int64 {
		t.Helper()
		in, err := f.store.CreateInbound(model.Inbound{NodeID: node, KernelType: kind, Protocol: proto, Port: port})
		if err != nil {
			t.Fatal(err)
		}
		return in.ID
	}
	x := add(a.ID, "xray", "vless", 443)
	y := add(a.ID, "singbox", "tuic", 444)
	z := add(b.ID, "singbox", "vless", 443)
	nodeA := fmt.Sprintf("?node_id=%d", a.ID)
	check("", x, y, z)
	check(nodeA, x, y)
	check("?kernel_type=singbox", y, z)
	check("?protocol=vless", x, z)
	check(nodeA+"&kernel_type=singbox&protocol=tuic", y)
	check(nodeA + "&kernel_type=singbox&protocol=vless")
	f.request("GET", path+"?node_id=abc", "", 400, nil)
	f.request("GET", path+"?kernel_type=unknown", "", 400, nil)
}

func TestInboundLifecycle(t *testing.T) {
	f := setup(t)
	f.request("GET", "/api/kernels", "", 401, nil)
	f.login("first-password", 200)
	var caps []struct{ Type string }
	f.request("GET", "/api/kernels", "", 200, &caps)
	if len(caps) != 2 {
		t.Fatal(caps)
	}
	for _, endpoint := range []string{"uuid", "reality-keypair", "ss2022-key"} {
		var keys map[string]string
		f.request("POST", "/api/crypto/"+endpoint, "", 200, &keys)
		for _, v := range keys {
			if len(v) == 0 {
				t.Fatal(keys)
			}
		}
	}
	var n model.Node
	f.request("POST", "/api/nodes", `{"name":"node"}`, 201, &n)
	node := fmt.Sprintf("/api/nodes/%d", n.ID)
	collection := node + "/inbounds"
	tcp := `{"kernel_type":"xray","protocol":"vless","port":443,"config_json":"{\"default_uuid\":\"8e5d4b96-0162-4ce3-80dd-f7ebbbe8e523\"}"}`
	var in model.Inbound
	f.request("POST", collection, tcp, 201, &in)
	item := fmt.Sprintf("/api/inbounds/%d", in.ID)
	original, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var changed model.Inbound
	f.request("PUT", item, strings.Replace(tcp, `"port":443`, `"port":8443`, 1), 200, nil)
	f.request("PATCH", item, `{"enabled":false}`, 200, &changed)
	if changed.Enabled || changed.Port != 8443 || changed.ConfigJSON != in.ConfigJSON {
		t.Fatal("toggle changed other fields", changed)
	}
	f.request("PUT", item, string(original), 409, nil)
	f.request("PATCH", item, "{}", 400, nil)
	f.request("PUT", item, tcp, 200, nil)
	f.request("POST", collection, strings.Replace(tcp, "xray", "singbox", 1), 409, nil)
	certPEM, keyPEM := generateTestCertPEM(t, n.Host, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour))
	_, e := f.store.DB.Exec(`INSERT INTO certificates(id,name,domain,cert_pem,key_pem,not_after,created_at,updated_at) VALUES(7,'cert',?,?,?, ?,CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`, n.Host, certPEM, keyPEM, time.Now().Add(24*time.Hour).Unix())
	if e != nil {
		t.Fatal(e)
	}
	f.request("POST", collection, `{"kernel_type":"singbox","protocol":"tuic","port":443,"cert_id":7}`, 201, nil)
	var ins []model.Inbound
	f.request("GET", collection, "", 200, &ins)
	if len(ins) != 2 {
		t.Fatal(ins)
	}
	kernel := node + "/kernels/xray/"
	var preview map[string]string
	f.request("GET", kernel+"preview", "", 200, &preview)
	if !json.Valid([]byte(preview["config"])) || len(preview["config_hash"]) != 64 {
		t.Fatal(preview)
	}
	f.request("POST", kernel+"sync", "", 502, nil)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	pushes := make(chan string, 8)
	a := agent.Client{Config: config.AgentConfig{HubURL: f.url, NodeToken: n.Token, HeartbeatInterval: time.Second}, Handler: func(ctx context.Context, env p.Envelope) (p.Envelope, error) {
		ack := p.CommandAckPayload{OK: true}
		if env.Type == p.FetchLogs {
			return p.NewEnvelope(p.LogsAck, env.RequestID, p.LogsAckPayload{CommandAckPayload: ack, Lines: []string{"recent log"}})
		}
		var cfg p.PushKernelConfigPayload
		if e := json.Unmarshal(env.Payload, &cfg); e != nil {
			return p.Envelope{}, e
		}
		pushes <- cfg.ConfigHash
		return p.NewEnvelope(p.ConfigAck, env.RequestID, p.ConfigAckPayload{CommandAckPayload: ack, ConfigHash: cfg.ConfigHash})
	}}
	go func() { defer close(done); a.Run(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case <-pushes:
	case <-time.After(3 * time.Second):
		t.Fatal("hello reconciliation did not push")
	}
	var sync map[string]string
	f.request("POST", kernel+"sync", "", 200, &sync)
	if sync["config_hash"] != preview["config_hash"] {
		t.Fatal(sync)
	}
	var logs struct{ Lines []string }
	f.request("GET", kernel+"logs?lines=1", "", 200, &logs)
	if len(logs.Lines) != 1 || logs.Lines[0] != "recent log" {
		t.Fatal(logs)
	}
	f.request("DELETE", item, "", 200, nil)
	f.request("DELETE", item, "", 404, nil)
}
