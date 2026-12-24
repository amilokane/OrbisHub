package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	wire "github.com/orbishub/orbishub/internal/agent/statswire"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func pendingCount(c *TrafficCollector, identity key) (total count) {
	for k, v := range c.pending {
		if k.key == identity {
			total.Upload += v.Upload
			total.Download += v.Download
		}
	}
	return
}

func TestClashStreamAndKick(t *testing.T) {
	frames := make(chan string, 4)
	deleted := make(chan string, 1)
	ctx, cancel := context.WithCancel(t.Context())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			http.Error(w, "auth", 401)
			return
		}
		if r.Method == "DELETE" {
			deleted <- r.URL.Path
			return
		}
		if r.URL.Query().Get("token") != "secret" || r.URL.Query().Get("interval") != "1000" {
			http.Error(w, "query", 400)
			return
		}
		up := websocket.Upgrader{}
		ws, e := up.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer ws.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case frame := <-frames:
				if ws.WriteMessage(websocket.TextMessage, []byte(frame)) != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")
	c := TrafficCollector{addr: addr, secret: "secret"}
	done := make(chan struct{})
	go func() { defer close(done); c.clash(ctx, addr, "secret") }()
	defer func() { cancel(); <-done }()
	sample := func(frame string, want count) {
		t.Helper()
		frames <- frame
		until := time.Now().Add(2 * time.Second)
		for time.Now().Before(until) {
			c.mu.Lock()
			ok := c.total == want
			c.mu.Unlock()
			if ok {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("missing frame")
	}
	sample(`{"uploadTotal":4,"connections":[{"id":"abc","upload":4,"metadata":{"inboundUser":"alice","inbound":"in-2"}}]}`, count{4, 0})
	if e := c.KickUser(ctx, p.KickUserPayload{Identifiers: []string{"alice"}}); e != nil {
		t.Fatal(e)
	}
	select {
	case path := <-deleted:
		if path != "/connections/abc" {
			t.Fatal(path)
		}
	default:
		t.Fatal("not kicked")
	}
	sample(`{"uploadTotal":8,"connections":[{"id":"abc","upload":8,"metadata":{"inboundUser":"alice","inbound":"in-2"}}]}`, count{8, 0})
	sample(`{"uploadTotal":10,"connections":[]}`, count{10, 0})
	sample(`{"uploadTotal":1,"connections":[]}`, count{1, 0})
	c.mu.Lock()
	defer c.mu.Unlock()
	if pendingCount(&c, key{tag: "in-2", user: "alice"}).Upload != 4 || pendingCount(&c, key{}).Upload != 3 || len(c.prev) != 0 {
		t.Fatal(c.pending)
	}
}
func TestXrayStats(t *testing.T) {
	v, e := parseXray([]byte(`{"stat":[{"name":"user>>>in-1:YWxpY2U>>>traffic>>>uplink","value":"42"},{"name":"inbound>>>in-1>>>traffic>>>uplink","value":50},{"name":"inbound>>>api-in>>>traffic>>>downlink","value":90}]}`))
	if e != nil || v[key{tag: "in-1", user: "alice"}] != (count{42, 0}) || v[key{tag: "in-1"}] != (count{50, 0}) {
		t.Fatal(v, e)
	}
}

func TestManagedStatsLabelsPreserveCredentials(t *testing.T) {
	ids := map[string]map[string]int64{"in-3": {"alice": 37}}
	for _, kind := range []string{"singbox", "xray"} {
		protocols := []string{"vless", "vmess", "trojan", "shadowsocks"}
		if kind == "singbox" {
			protocols = append(protocols, "hysteria2", "tuic", "anytls")
		}
		for _, protocol := range protocols {
			t.Run(kind+"/"+protocol, func(t *testing.T) {
				field, uuidField := "name", "uuid"
				if kind == "xray" {
					field, uuidField = "email", "id"
				}
				client := object{field: "alice"}
				if protocol == "vless" || protocol == "vmess" || protocol == "tuic" {
					client[uuidField] = "60715afd-b688-479f-aab4-96450624da03"
				}
				if protocol != "vless" && protocol != "vmess" {
					client["password"] = "MTIzNDU2Nzg5MDEyMzQ1Ng=="
				}
				want, err := json.Marshal(client)
				if err != nil {
					t.Fatal(err)
				}
				in := object{"tag": "in-3"}
				if kind == "xray" {
					in["protocol"] = protocol
					in["settings"] = object{"clients": []any{client}}
				} else {
					in["type"] = protocol
					in["users"] = []any{client}
				}
				_, labels := labelUsers(object{"inbounds": []any{in}}, kind, ids)
				if !reflect.DeepEqual(labels, []string{"in-3:id:37"}) || client[field] != labels[0] {
					t.Fatalf("incorrect stats label: %v", labels)
				}
				if k := statsKey(labels[0]); k != (key{tag: "in-3", userID: 37}) {
					t.Fatalf("incorrect decoded identity: %+v", k)
				}
				client[field] = "alice"
				got, err := json.Marshal(client)
				if err != nil || string(got) != string(want) {
					t.Fatalf("credential changed: %s -> %s (%v)", want, got, err)
				}
			})
		}
	}
	user := object{"username": "alice", "password": "secret"}
	in := object{"tag": "in-3", "type": "socks", "users": []any{user}}
	_, labels := labelUsers(object{"inbounds": []any{in}}, "singbox", ids)
	if len(labels) != 0 || user["username"] != "alice" || user["password"] != "secret" {
		t.Fatal("unexpected change to username/password authentication")
	}
}

func TestXrayStatsRoutePrecedesExistingRules(t *testing.T) {
	cfg, err := inject("xray", []byte(`{"routing":{"rules":[{"type":"field","network":"tcp,udp","outboundTag":"block"}]}}`), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	var local struct {
		Routing  struct{ Rules []object }
		Inbounds []struct{ Listen, Tag string }
		API      struct{ Services []string }
	}
	if err := json.Unmarshal(cfg, &local); err != nil {
		t.Fatal(err)
	}
	wantRules := []object{
		{"type": "field", "inboundTag": []any{"api-in"}, "outboundTag": "api"},
		{"type": "field", "network": "tcp,udp", "outboundTag": "block"},
	}
	if !reflect.DeepEqual(local.Routing.Rules, wantRules) || len(local.Inbounds) != 1 ||
		local.Inbounds[0].Tag != "api-in" || local.Inbounds[0].Listen != "127.0.0.1" ||
		!reflect.DeepEqual(local.API.Services, []string{"StatsService"}) {
		t.Fatal("incorrect local Xray stats routing", string(cfg))
	}
}

func TestKickUserDecodesStatsAndNativeConnectionIdentities(t *testing.T) {
	deleted := make(chan string, 8)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.Header.Get("Authorization") != "Bearer test" {
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		deleted <- strings.TrimPrefix(r.URL.Path, "/connections/")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer api.Close()
	c := TrafficCollector{addr: strings.TrimPrefix(api.URL, "http://"), secret: "test", statsEnabled: true}
	var snap snapshot
	if err := json.Unmarshal([]byte(`{"connections":[
		{"id":"clash","metadata":{"inboundUser":"in-3:id:37"}},
		{"id":"native","metadata":{"type":"vless/in-6"}},
		{"id":"other","metadata":{"user":"in-3:id:22"}},
		{"id":"retired","metadata":{"type":"vless/in-6"}},
		{"id":"legacy","metadata":{"user":"in-3:YWxpY2U"}}
	]}`), &snap); err != nil {
		t.Fatal(err)
	}
	c.sample(snap)
	c.applyEvents(&wire.Events{Events: []*wire.Event{
		{Id: "native", Connection: &wire.Connection{Inbound: "in-6", User: "in-6:id:37"}},
		{Id: "retired", Connection: &wire.Connection{Inbound: "in-6", User: "in-6:id:37", ClosedAt: 123}},
	}}, map[string]trackedConnection{})
	checkKick := func(payload p.KickUserPayload, want ...string) {
		t.Helper()
		if err := c.KickUser(t.Context(), payload); err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for len(deleted) > 0 {
			got[<-deleted] = true
		}
		if len(got) != len(want) {
			t.Fatalf("deleted %v, want %v", got, want)
		}
		for _, id := range want {
			if !got[id] {
				t.Fatalf("did not delete %q", id)
			}
		}
	}
	checkKick(p.KickUserPayload{UserID: 37}, "clash", "native")
	checkKick(p.KickUserPayload{UserIDs: []int64{22}}, "other")
	checkKick(p.KickUserPayload{Username: "alice"}, "legacy")
	if err := c.KickUser(t.Context(), p.KickUserPayload{UserID: 38}); err == nil || len(deleted) != 0 {
		t.Fatal("kick with no matching connections must fail")
	}
}

func TestPendingCompactionPreservesBillingBoundary(t *testing.T) {
	c := TrafficCollector{maxPending: 3}
	boundary := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC).UnixNano()
	user := key{tag: "in-7", userID: 1}
	c.addAt(boundary-2, user, 3, 0)
	c.addAt(boundary-1, user, 5, 0)
	c.addAt(boundary, user, 11, 0)
	c.addAt(boundary+1, user, 13, 0)
	var before, after int64
	for sample, bytes := range c.pending {
		if sample.collectedAt < boundary {
			before += bytes.Upload
		} else {
			after += bytes.Upload
		}
	}
	if before != 8 || after != 24 || len(c.pending) > c.maxPending {
		t.Fatalf("before=%d after=%d samples=%d, want 8/24 within cap", before, after, len(c.pending))
	}
}

func TestOutboxMemoryCapAndMetricsOnPersistenceFailure(t *testing.T) {
	box, err := openOutbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Close underlying SQLite DB to force persistent disk/DB write failures.
	_ = box.db.Close()

	sup := &MultiKernelSupervisor{
		kernels: map[string]*managed{
			"singbox": {kind: "singbox"},
		},
	}
	col := &sup.kernels["singbox"].collector
	col.maxPending = 8

	// Phase 1: 30 per-second samples across 3 users -> coalescing keeps len <= 8 with 0 dropped bytes.
	baseTs := time.Date(2025, time.July, 1, 0, 0, 0, 0, time.UTC).UnixNano()
	for i := 0; i < 30; i++ {
		uid := int64((i % 3) + 1)
		col.mu.Lock()
		col.addAt(baseTs+int64(i)*int64(time.Second), key{tag: "in-1", userID: uid}, 10, 20)
		col.mu.Unlock()
	}
	if err := box.collect(sup); err == nil {
		t.Fatal("expected SQLite write failure on closed outbox DB")
	}
	col.mu.Lock()
	pendingLen := len(col.pending)
	totalUp := int64(0)
	totalDown := int64(0)
	for _, v := range col.pending {
		totalUp += v.Upload
		totalDown += v.Download
	}
	col.mu.Unlock()
	if pendingLen > col.maxPending {
		t.Fatalf("pending exceeded cap %d: got %d", col.maxPending, pendingLen)
	}
	if totalUp != 300 || totalDown != 600 {
		t.Fatalf("coalescing lost bytes: got up=%d down=%d, want 300/600", totalUp, totalDown)
	}
	st := box.stats(sup)
	if st == nil || st.PersistFailures != 1 || st.LastPersistError == "" || st.DroppedSamples != 0 {
		t.Fatalf("unexpected outbox stats after coalesced failure: %+v", st)
	}

	// Phase 2: 20 distinct user identities (> cap 8) -> strictly capped and drops are counted.
	for uid := int64(100); uid < 120; uid++ {
		col.mu.Lock()
		col.addAt(baseTs+uid*int64(time.Second), key{tag: "in-1", userID: uid}, 5, 7)
		col.mu.Unlock()
	}
	if err := box.collect(sup); err == nil {
		t.Fatal("expected second SQLite write failure")
	}
	col.mu.Lock()
	pendingLen = len(col.pending)
	col.mu.Unlock()
	if pendingLen > col.maxPending {
		t.Fatalf("pending exceeded hard cap %d after high-cardinality flood: got %d", col.maxPending, pendingLen)
	}
	st = box.stats(sup)
	if st == nil || st.PersistFailures != 2 || st.DroppedSamples == 0 || st.DroppedUpload == 0 || st.DroppedDownload == 0 || st.PendingSamples != pendingLen {
		t.Fatalf("expected non-zero drop & failure metrics, got %+v", st)
	}
}
