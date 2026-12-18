package hub_test

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func saveOpsUser(t *testing.T, f *fixture, u model.User) model.User {
	t.Helper()
	saved, err := f.store.CreateUser(u)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func checkUserBatch(t *testing.T, f *fixture, body string, succeeded, failed []int64) {
	t.Helper()
	var result struct{ Succeeded, Failed []int64 }
	f.request("POST", "/api/users/batch", body, 200, &result)
	if !reflect.DeepEqual(result.Succeeded, succeeded) || !reflect.DeepEqual(result.Failed, failed) {
		t.Fatalf("batch %s returned %+v, want succeeded %v and failed %v", body, result, succeeded, failed)
	}
}

func userOpsSocket(t *testing.T, f *fixture, node model.Node) *websocket.Conn {
	t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.url, "http")+"/ws/agent", http.Header{"Authorization": {"Bearer " + node.Token}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	return ws
}

func readUserCommand(t *testing.T, ws *websocket.Conn) p.Envelope {
	t.Helper()
	if err := ws.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var env p.Envelope
	if err := ws.ReadJSON(&env); err != nil {
		t.Fatal(err)
	}
	return env
}

func ackUserCommand(t *testing.T, ws *websocket.Conn, env p.Envelope, kind string, payload any) {
	t.Helper()
	ack, err := p.NewEnvelope(kind, env.RequestID, payload)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
}

func userKick(t *testing.T, ws *websocket.Conn, env p.Envelope) p.KickUserPayload {
	t.Helper()
	var kick p.KickUserPayload
	if env.Type != p.KickUser || json.Unmarshal(env.Payload, &kick) != nil {
		t.Fatalf("expected a kick, received %s", env.Type)
	}
	ackUserCommand(t, ws, env, p.CommandAck, p.CommandAckPayload{OK: true})
	return kick
}

func userConfig(t *testing.T, ws *websocket.Conn, env p.Envelope) p.PushKernelConfigPayload {
	t.Helper()
	var cfg p.PushKernelConfigPayload
	if env.Type != p.PushKernelConfig || json.Unmarshal(env.Payload, &cfg) != nil {
		t.Fatalf("expected a config push, received %s", env.Type)
	}
	ackUserCommand(t, ws, env, p.ConfigAck, p.ConfigAckPayload{CommandAckPayload: p.CommandAckPayload{OK: true}, ConfigHash: cfg.ConfigHash})
	return cfg
}

func TestUserResetCredentials(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"edge"}`, 201, &node)
	var cert model.Certificate
	f.request("POST", "/api/certificates", `{"name":"edge cert","domain":"edge.example","provider":"self_signed"}`, 201, &cert)
	_, err := f.store.CreateInbound(model.Inbound{NodeID: node.ID, Name: "tuic", KernelType: "singbox", Protocol: "tuic", Port: 443, CertID: &cert.ID, ConfigJSON: "{}", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	old := saveOpsUser(t, f, model.User{Username: "alice", Enabled: true})
	ws := userOpsSocket(t, f, node)
	path := fmt.Sprintf("/api/users/%d", old.ID)
	f.request("POST", fmt.Sprintf("/api/users/%d/reset-credentials", old.ID+1), "", 404, nil)
	var rotated model.User
	f.request("POST", path+"/reset-credentials", "", 200, &rotated)
	if rotated.ID != old.ID || rotated.UUID == old.UUID || rotated.Password == old.Password || rotated.SubToken != old.SubToken || !rotated.UpdatedAt.After(old.UpdatedAt) {
		t.Fatal("reset did not rotate both credentials, advance updated_at and preserve the subscription")
	}
	password, err := hex.DecodeString(rotated.Password)
	if uuid.Validate(rotated.UUID) != nil || err != nil || len(password) != 16 {
		t.Fatal("unexpected rotated credential format")
	}
	var stored model.User
	f.request("GET", path, "", 200, &stored)
	if !reflect.DeepEqual(stored, rotated) {
		t.Fatal("reset response differs from the persisted user")
	}
	kick := userKick(t, ws, readUserCommand(t, ws))
	if kick.All || !slices.Equal(kick.Identifiers, []string{old.Username}) || (kick.UserID != old.ID && !slices.Equal(kick.UserIDs, []int64{old.ID})) {
		t.Fatalf("unexpected kick targets %+v", kick)
	}
	cfg := userConfig(t, ws, readUserCommand(t, ws))
	var config struct {
		Inbounds []struct {
			Users []struct{ Name, UUID, Password string }
		}
	}
	if err := json.Unmarshal(cfg.Config, &config); err != nil {
		t.Fatal(err)
	}
	if cfg.KernelType != "singbox" || len(config.Inbounds) != 1 || len(config.Inbounds[0].Users) != 1 {
		t.Fatal("expected one user in the pushed sing-box inbound")
	}
	account := config.Inbounds[0].Users[0]
	if account.Name != rotated.Username || account.UUID != rotated.UUID || account.Password != rotated.Password {
		t.Fatal("pushed TUIC config did not use the rotated credentials")
	}
}

func TestBatchUsersActions(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	expiry := time.Now().UTC().AddDate(0, 2, 0)
	alice := saveOpsUser(t, f, model.User{Username: "alice", Enabled: true, ExpireAt: expiry.Unix(), TrafficLimit: 100})
	bob := saveOpsUser(t, f, model.User{Username: "bob", Enabled: true, TrafficLimit: math.MaxInt64 - 5})
	if _, err := f.store.DB.Exec("UPDATE users SET traffic_used = 60, upload_used = 20, download_used = 40 WHERE id = ?", alice.ID); err != nil {
		t.Fatal(err)
	}
	read := func(id int64) model.User {
		t.Helper()
		var u model.User
		f.request("GET", fmt.Sprintf("/api/users/%d", id), "", 200, &u)
		return u
	}
	ok := []int64{alice.ID}
	empty := []int64{}
	missing := bob.ID + 1
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"disable","ids":[%d,%d,%d,%d,%d]}`, bob.ID, missing, alice.ID, bob.ID, missing), []int64{bob.ID, alice.ID}, []int64{missing})
	if read(alice.ID).Enabled || read(bob.ID).Enabled {
		t.Fatal("batch disable left an account enabled")
	}
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"enable","ids":[%d]}`, alice.ID), ok, empty)
	if !read(alice.ID).Enabled || read(bob.ID).Enabled {
		t.Fatal("batch enable did not enable just the selected account")
	}
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"renew","term":"plus30","ids":[%d,%d]}`, alice.ID, alice.ID), ok, empty)
	if got := read(alice.ID).ExpireAt; got != expiry.AddDate(0, 0, 30).Unix() {
		t.Fatalf("future expiry after renewal = %v", time.Unix(got, 0).UTC())
	}
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"reset_traffic","ids":[%d]}`, alice.ID), ok, empty)
	if u := read(alice.ID); u.TrafficUsed != 0 || u.UploadUsed != 0 || u.DownloadUsed != 0 || u.LastResetAt == nil || u.TrafficLimit != 100 {
		t.Fatal("traffic reset did not clear and timestamp usage while preserving the limit")
	}
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"add_traffic","delta_bytes":5,"ids":[%d]}`, bob.ID), []int64{bob.ID}, empty)
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"add_traffic","delta_bytes":10,"ids":[%d,%d,%d]}`, bob.ID, alice.ID, alice.ID), ok, []int64{bob.ID})
	if read(bob.ID).TrafficLimit != math.MaxInt64 || read(alice.ID).TrafficLimit != 110 {
		t.Fatal("add_traffic failed to handle duplicate IDs or the int64 boundary")
	}
	policy := model.AccessPolicy{Mode: "filtered", InboundIDs: []int64{1, 2}, NodeIDs: []int64{3}, Protocols: []string{"tuic", "vless"}, Tags: []string{"blue"}, DenyNodes: []int64{4}, DenyInbounds: []int64{5}}
	policyJSON, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"policy","policy":%s,"ids":[%d]}`, policyJSON, alice.ID), ok, empty)
	if got := read(alice.ID).Policy; !reflect.DeepEqual(got, policy) {
		t.Fatalf("policy after batch = %+v, want %+v", got, policy)
	}
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"delete","ids":[%d]}`, alice.ID), ok, empty)
	f.request("GET", fmt.Sprintf("/api/users/%d", alice.ID), "", 404, nil)
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"delete","ids":[%d]}`, alice.ID), empty, []int64{alice.ID})
}

func TestBatchUsersRenewalDates(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	leapDay := time.Date(2400, time.February, 29, 20, 45, 12, 0, time.UTC)
	leap := saveOpsUser(t, f, model.User{Username: "leap", Enabled: true, ExpireAt: leapDay.Unix()})
	past := saveOpsUser(t, f, model.User{Username: "expired", Enabled: true, ExpireAt: 1})
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"renew","ids":[%d],"term":"plusYear"}`, leap.ID), []int64{leap.ID}, []int64{})
	want := time.Date(2401, time.February, 28, 20, 45, 12, 0, time.UTC)
	if u, err := f.store.GetUser(leap.ID); err != nil || u.ExpireAt != want.Unix() {
		t.Fatalf("leap-year renewal produced %v, want %v (err %v)", time.Unix(u.ExpireAt, 0).UTC(), want, err)
	}
	earliest := time.Now().UTC().AddDate(0, 0, 90).Unix()
	checkUserBatch(t, f, fmt.Sprintf(`{"action":"renew","ids":[%d],"term":"plus90"}`, past.ID), []int64{past.ID}, []int64{})
	latest := time.Now().UTC().AddDate(0, 0, 90).Unix()
	if u, err := f.store.GetUser(past.ID); err != nil || u.ExpireAt < earliest || u.ExpireAt > latest {
		t.Fatalf("expired account renewal produced %d, want [%d, %d] (err %v)", u.ExpireAt, earliest, latest, err)
	}
}

func TestBatchUsersValidation(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	u := saveOpsUser(t, f, model.User{Username: "alice", Enabled: true})
	for _, body := range []string{
		`{`, `{"action":"enable"}`, `{"action":"enable","ids":[]}`,
		fmt.Sprintf(`{"action":"delete","ids":[%d,0]}`, u.ID),
		fmt.Sprintf(`{"action":"delete","ids":[%d,-1]}`, u.ID),
		`{"ids":[1]}`, `{"action":"unknown","ids":[1]}`,
		`{"action":"renew","ids":[1]}`, `{"action":"renew","ids":[1],"term":"plus31"}`,
		`{"action":"add_traffic","ids":[1],"delta_bytes":0}`, `{"action":"add_traffic","ids":[1],"delta_bytes":-1}`,
		`{"action":"add_traffic","ids":[1],"delta_bytes":9223372036854775808}`,
		`{"action":"policy","ids":[1]}`, `{"action":"policy","ids":[1],"policy":null}`,
		`{"action":"policy","ids":[1],"policy":{"mode":"unknown"}}`,
	} {
		f.request("POST", "/api/users/batch", body, 400, nil)
	}
	if got, err := f.store.GetUser(u.ID); err != nil || !reflect.DeepEqual(got, u) {
		t.Fatal("invalid batch changed the selected user", err)
	}
}

func TestBatchUsersConsolidatedSync(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"edge"}`, 201, &node)
	for i, inbound := range []struct{ kernel, protocol string }{{"singbox", "vless"}, {"singbox", "vless"}, {"xray", "vmess"}} {
		_, err := f.store.CreateInbound(model.Inbound{NodeID: node.ID, KernelType: inbound.kernel, Protocol: inbound.protocol, Port: 8443 + i, Enabled: true, ConfigJSON: "{}"})
		if err != nil {
			t.Fatal(err)
		}
	}
	alice := saveOpsUser(t, f, model.User{Username: "alice", Enabled: true})
	bob := saveOpsUser(t, f, model.User{Username: "bob", Enabled: true})
	xrayOnly := saveOpsUser(t, f, model.User{Username: "xray-only", Enabled: true, Policy: model.AccessPolicy{Mode: "filtered", Protocols: []string{"vmess"}}})
	kept := saveOpsUser(t, f, model.User{Username: "kept", Enabled: true})
	ws := userOpsSocket(t, f, node)
	checkUserBatch(t, f, fmt.Sprintf(`{"ids":[%d,%d,%d,%d],"action":"delete"}`, alice.ID, bob.ID, xrayOnly.ID, alice.ID), []int64{alice.ID, bob.ID, xrayOnly.ID}, []int64{})

	kicks := 0
	pushes := map[string]int{}
	for range 3 {
		env := readUserCommand(t, ws)
		switch env.Type {
		case p.KickUser:
			kick := userKick(t, ws, env)
			slices.Sort(kick.Identifiers)
			slices.Sort(kick.UserIDs)
			if kick.All || !slices.Equal(kick.Identifiers, []string{"alice", "bob"}) || !slices.Equal(kick.UserIDs, []int64{alice.ID, bob.ID}) {
				t.Fatalf("sing-box kick targets = %+v", kick)
			}
			kicks++
		case p.PushKernelConfig:
			cfg := userConfig(t, ws, env)
			pushes[cfg.KernelType]++
			config := string(cfg.Config)
			if !strings.Contains(config, kept.UUID) || strings.Contains(config, alice.UUID) || strings.Contains(config, bob.UUID) || strings.Contains(config, xrayOnly.UUID) {
				t.Fatalf("%s config has incorrect user credentials after deletion", cfg.KernelType)
			}
		default:
			t.Fatalf("unexpected agent command %s", env.Type)
		}
	}
	if kicks != 1 || pushes["singbox"] != 1 || pushes["xray"] != 1 {
		t.Fatalf("batch sent %d kicks and %v config pushes", kicks, pushes)
	}
	if err := ws.SetReadDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	var extra p.Envelope
	err := ws.ReadJSON(&extra)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("expected a quiet agent connection, received %q (%v)", extra.Type, err)
	}
}

func TestBatchPreservesUnlimitedAndPermanentAccounts(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	free := saveOpsUser(t, f, model.User{Username: "unlimited", Enabled: true})
	limited := saveOpsUser(t, f, model.User{Username: "limited", Enabled: true, ExpireAt: 1, TrafficLimit: 100})
	if _, err := f.store.DB.Exec("UPDATE users SET traffic_used=150 WHERE id=?", free.ID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ action, reason string }{
		{`"action":"add_traffic","delta_bytes":10`, "unlimited_traffic"},
		{`"action":"renew","term":"plus30"`, "permanent"},
	} {
		var res struct {
			Succeeded, Skipped, Failed []int64
			SkipReasons                map[int64]string `json:"skip_reasons"`
		}
		f.request("POST", "/api/users/batch", fmt.Sprintf(`{%s,"ids":[%d,%d]}`, tc.action, free.ID, limited.ID), 200, &res)
		if !slices.Equal(res.Succeeded, []int64{limited.ID}) || !slices.Equal(res.Skipped, []int64{free.ID}) || len(res.Failed) != 0 || res.SkipReasons[free.ID] != tc.reason {
			t.Fatalf("mixed batch: %+v", res)
		}
	}
	got, err := f.store.GetUser(free.ID)
	if err != nil || got.ExpireAt != 0 || got.TrafficLimit != 0 || got.Status(time.Now().Unix()) != "active" {
		t.Fatalf("unexpected account change: %+v %v", got, err)
	}
	got, err = f.store.GetUser(limited.ID)
	if err != nil || got.TrafficLimit != 110 || got.ExpireAt <= time.Now().Unix() {
		t.Fatalf("limited account: %+v %v", got, err)
	}
}
