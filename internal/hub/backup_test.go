package hub_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/version"
)

func TestBackupRoundTrip(t *testing.T) {
	f := setup(t)
	const exportPath = "/api/backup/export"
	const restorePath = "/api/backup/restore"
	f.request("GET", exportPath, "", 401, nil)
	f.request("POST", restorePath, "{}", 401, nil)
	f.login("first-password", 200)
	f.request("PUT", "/api/settings", `{"sub_path":"test/sub","traffic_retention_days":19}`, 200, nil)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"edge","host":"node.example","tags":["test"]}`, 201, &node)
	f.request("PUT", fmt.Sprintf("/api/nodes/%d/routing", node.ID), `{"block_bt":true,"block_private":true,"unlock":{"enabled":true,"type":"socks5","mode":"rules","server":"unlock.test","port":1080,"username":"backup-user","password":"backup-password","rule_presets":["ai"],"custom_domains":["extra.test"]}}`, 200, &node)
	if err := f.store.UpdateLastSeenAndMeta(node.ID, "linux", "amd64", "v-test"); err != nil {
		t.Fatal(err)
	}
	var cert model.Certificate
	f.request("POST", "/api/certificates", `{"name":"cert","domain":"node.example","provider":"self_signed","acme_email":"acme@example.org","dns_config":{"token":"dns-value"}}`, 201, &cert)
	var in model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), fmt.Sprintf(`{"name":"tuic","kernel_type":"singbox","protocol":"tuic","port":443,"cert_id":%d}`, cert.ID), 201, &in)
	f.confirmInbounds(node.ID, "singbox")
	var user model.User
	f.request("POST", "/api/users", `{"username":"alice"}`, 201, &user)
	f.request("POST", "/api/templates", `{"name":"conf","format":"singbox","content":"{}","is_default":true}`, 201, nil)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.store.DB.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE users SET traffic_used=?,last_reset_at=CURRENT_TIMESTAMP WHERE id=?", int64(1<<54)+1, user.ID)
	var ext model.ExternalNode
	f.request("POST", "/api/external-nodes", `{"raw_uri":"trojan://user@remote.example:443?insecure=1#exit","tags":["test"],"sort_order":3,"remark":"remote exit"}`, 201, &ext)
	var relay model.Relay
	f.request("POST", "/api/relays", fmt.Sprintf(`{"name":"relay","mode":"server_detour","entry_inbound_id":%d,"exit_type":"external","exit_external_id":%d,"tags":["test"],"sort_order":4,"remark":"hop"}`, in.ID, ext.ID), 201, &relay)
	exec(`INSERT INTO traffic_hourly(bucket_hour,node_id) VALUES(1,?)`, node.ID)
	exec(`INSERT INTO sub_pull_logs(user_id,client_ip,format,pulled_at) VALUES(?,'127.0.0.1','portal',1)`, user.ID)
	exec(`INSERT INTO notification_logs(event_type,target_key,title,message,status,created_at) VALUES('test','test','test','test','sent',1)`)
	if err := f.store.UpsertKernel(node.ID, model.NodeKernel{KernelType: "singbox"}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.InsertLatencySamples(node.ID, model.NodeLatency{UpdatedAt: 12, Points: []model.LatencyPointResult{{Name: "sample"}}}); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SaveNodeRoute(node.ID, model.NodeRoute{CheckedAt: 12, Points: []model.RoutePoint{{Name: "sample", Route: "联通 9929"}}}); err != nil {
		t.Fatal(err)
	}

	admin, err := f.store.AdminByUsername("root")
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest("GET", f.url+exportPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+f.token)
	res, err := f.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/json" || res.Header.Get("Cache-Control") != "no-store" || !regexp.MustCompile(`^attachment; filename="orbishub-backup-[0-9]{8}-[0-9]{6}\.json"$`).MatchString(res.Header.Get("Content-Disposition")) {
		t.Fatal("invalid export response", err, res.Status, res.Header)
	}
	for _, secret := range []string{admin.PasswordHash, `"admins"`, `"traffic_hourly"`, `"node_latency_history"`, `"notification_logs"`, `"sub_pull_logs"`} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatal("export contains excluded data")
		}
	}
	tableSize, err := strconv.Atoi(res.Header.Get("X-Backup-Largest-Table-Bytes"))
	if err != nil || tableSize <= 0 || tableSize > len(raw) || res.Header.Get("X-Backup-Largest-Table") == "" || res.Header.Get("X-Backup-JSON-Bytes") != strconv.Itoa(len(raw)) {
		t.Fatal("missing or invalid backup capacity", res.Header)
	}
	decode := func(raw []byte) db.Backup {
		t.Helper()
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var b db.Backup
		if err := d.Decode(&b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	original := decode(raw)
	if original.Format != "orbishub-backup" || original.SchemaVersion != db.SchemaVersion || original.AppVersion != version.Version || original.ExportedAt.IsZero() || original.ExportedAt.Location() != time.UTC {
		t.Fatal("invalid backup metadata")
	}
	if original.FormatRevision != db.BackupRevision || !reflect.DeepEqual(original.Counts, original.Data.Counts()) {
		t.Fatal(original.Counts)
	}
	for _, name := range []string{"certificates", "nodes", "node_routes", "inbounds", "users", "sub_templates", "external_nodes", "relays"} {
		if original.Counts[name] != 1 {
			t.Fatal(name, original.Counts)
		}
	}
	c := original.Data.Certificates[0]
	if c["acme_email"] != "acme@example.org" || !strings.Contains(c["dns_config_json"].(string), "dns-value") || !strings.Contains(c["key_pem"].(string), "PRIVATE KEY") || !strings.Contains(c["cert_pem"].(string), "CERTIFICATE") {
		t.Fatal("incomplete certificate backup")
	}
	if n := original.Data.Nodes[0]; n["token"] != node.Token || n["agent_version"] != "v-test" || n["last_seen_at"] == nil {
		t.Fatal("incomplete node backup")
	}
	if original.Data.Users[0]["traffic_used"].(json.Number).String() != "18014398509481985" {
		t.Fatal("traffic counter lost precision")
	}

	// Change live rows and settings, then force a late foreign key error.
	exec(`UPDATE nodes SET token='replacement' WHERE id=?`, node.ID)
	exec(`UPDATE relays SET name='live'`)
	f.request("PUT", "/api/settings", `{"sub_path":"changed"}`, 200, nil)
	live := decode([]byte(f.request("GET", exportPath, "", 200, nil)))
	for _, test := range []struct {
		name   string
		change func(*db.Backup)
	}{
		{"format", func(b *db.Backup) { b.Format = "other" }},
		{"schema", func(b *db.Backup) { b.SchemaVersion = 4 }},
		{"missing data", func(b *db.Backup) { b.Data = nil }},
		{"missing collection", func(b *db.Backup) { b.Data.Users = nil }},
		{"port", func(b *db.Backup) { b.Data.ExternalNodes[0]["port"] = 99999 }},
		{"bad number", func(b *db.Backup) { b.Data.Users[0]["traffic_limit"] = "one" }},
		{"bad UUID", func(b *db.Backup) { b.Data.Users[0]["uuid"] = "broken" }},
		{"template format", func(b *db.Backup) { b.Data.Templates[0]["format"] = "other" }},
		{"template content", func(b *db.Backup) { b.Data.Templates[0]["content"] = "[]" }},
		{"unknown kernel", func(b *db.Backup) { b.Data.Inbounds[0]["kernel_type"] = "unknown" }},
		{"unknown protocol", func(b *db.Backup) { b.Data.Inbounds[0]["protocol"] = "unknown" }},
		{"relay exit type", func(b *db.Backup) { b.Data.Relays[0]["exit_type"] = "inbound" }},
		{"json", func(b *db.Backup) { b.Data.Nodes[0]["config"] = "[" }},
		{"settings", func(b *db.Backup) { b.Data.Settings["sub_path"] = "nested/api" }},
		{"invalid release proxy", func(b *db.Backup) { b.Data.Settings["github_proxy"] = "http://proxy.test" }},
		{"telegram", func(b *db.Backup) { b.Data.Settings["telegram_config"] = `{"enabled":true}` }},
		{"foreign key", func(b *db.Backup) { b.Data.Relays[0]["exit_external_id"] = 999 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			testFixture := *f
			testFixture.t = t
			bad := decode(raw)
			test.change(&bad)
			content, err := json.Marshal(bad)
			if err != nil {
				t.Fatal(err)
			}
			testFixture.request("POST", restorePath, string(content), 400, nil)
			after := decode([]byte(testFixture.request("GET", exportPath, "", 200, nil)))
			if !reflect.DeepEqual(live.Data, after.Data) {
				t.Fatal("rejected backup changed live data")
			}
		})
	}
	f.request("POST", restorePath, string(raw)+"{}", 400, nil)
	f.request("POST", restorePath, strings.Repeat(" ", (64<<20)+1), 413, nil)

	wsURL := "ws" + strings.TrimPrefix(f.url, "http") + "/ws/agent"
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": []string{"Bearer replacement"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	var out struct {
		Status string
		Counts map[string]int
	}
	f.request("POST", restorePath, string(raw), 200, &out)
	if out.Status != "ok" || !reflect.DeepEqual(out.Counts, original.Counts) {
		t.Fatal(out)
	}
	hello, _ := p.NewEnvelope(p.Hello, "", p.HelloPayload{SupportsStop: true})
	if err = ws.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}
	ws.SetReadDeadline(time.Now().Add(3 * time.Second))
	var stop p.Envelope
	if err = ws.ReadJSON(&stop); err != nil || stop.Type != p.StopNode {
		t.Fatalf("restored token did not retire the previous session: %s, %v", stop.Type, err)
	}
	ack, _ := p.NewEnvelope(p.CommandAck, stop.RequestID, p.CommandAckPayload{OK: true})
	if err = ws.WriteJSON(ack); err != nil {
		t.Fatal(err)
	}
	var state model.Node
	f.request("GET", fmt.Sprintf("/api/nodes/%d", node.ID), "", 200, &state)
	if state.Online || state.Latency != nil {
		t.Fatal("stale agent state after restore")
	}
	if state.Routing == nil || !reflect.DeepEqual(state.Routing, node.Routing) {
		t.Fatal("restored node routing differs")
	}
	var externalNodes []model.ExternalNode
	f.request("GET", "/api/external-nodes", "", 200, &externalNodes)
	var relays []model.Relay
	f.request("GET", "/api/relays", "", 200, &relays)
	if !reflect.DeepEqual(externalNodes, []model.ExternalNode{ext}) || !reflect.DeepEqual(relays, []model.Relay{relay}) {
		t.Fatal("restored external nodes or relays differ")
	}
	restored := decode([]byte(f.request("GET", exportPath, "", 200, nil)))
	expectedRestoredData := *original.Data
	expectedRestoredData.InboundPublishStates = restored.Data.InboundPublishStates
	if len(restored.Data.InboundPublishStates) != 1 || restored.Data.InboundPublishStates[0]["publish_status"] != "unverified" {
		t.Fatal("restored inbound was not gated for runtime confirmation", restored.Data.InboundPublishStates)
	}
	if len(restored.Data.Certificates) != 1 || restored.Data.Certificates[0]["sync_status"] != "unknown" || restored.Data.Certificates[0]["last_sync_at"] != json.Number("0") {
		t.Fatal("restored certificate sync status was not reset after restore", restored.Data.Certificates)
	}
	expectedCerts := make([]db.BackupRow, len(original.Data.Certificates))
	for i, row := range original.Data.Certificates {
		cp := make(db.BackupRow, len(row))
		for k, v := range row {
			cp[k] = v
		}
		cp["sync_status"] = "unknown"
		cp["last_sync_at"] = json.Number("0")
		cp["sync_error"] = ""
		expectedCerts[i] = cp
	}
	expectedRestoredData.Certificates = expectedCerts
	if !reflect.DeepEqual(&expectedRestoredData, restored.Data) {
		t.Fatal("restored rows differ")
	}
	afterAdmin, err := f.store.AdminByUsername("root")
	if err != nil || !reflect.DeepEqual(admin, afterAdmin) {
		t.Fatal("admin changed", err)
	}
	f.login("first-password", 200)
	for _, table := range []string{"node_latency_latest", "node_latency_history", "traffic_hourly", "sub_pull_logs", "node_kernels", "notification_logs"} {
		var n int
		want := 0
		if table == "notification_logs" {
			want = 1
		}
		if err := f.store.DB.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil || n != want {
			t.Fatal(table, n, err)
		}
	}
	if n, err := f.store.CreateNode(model.Node{Name: "next"}); err != nil || n.ID <= node.ID {
		t.Fatal("node id sequence", err, n.ID)
	}
	conn, _, err := websocket.DefaultDialer.DialContext(context.Background(), wsURL, http.Header{"Authorization": []string{"Bearer " + node.Token}})
	if err != nil {
		t.Fatal("restored token rejected", err)
	}
	conn.Close()
}

func TestBackupExportPreviewRestoreWithActiveNodeQuotas(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)

	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"quota-edge","host":"qe.example","enabled":true}`, 201, &node)
	var in model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), `{"name":"vless","kernel_type":"singbox","protocol":"vless","port":8443,"enabled":true}`, 201, &in)
	var user model.User
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"quota-alice","enabled":true,"node_quotas":[{"node_id":%d,"traffic_limit":104857600}]}`, node.ID), 201, &user)

	exported := f.request("GET", "/api/backup/export", "", 200, nil)
	var preview struct {
		Counts map[string]int `json:"counts"`
	}
	f.request("POST", "/api/backup/restore?preview=1", exported, 200, &preview)
	if preview.Counts["user_node_quotas"] != 1 || preview.Counts["entitlement_intervals"] < 1 {
		t.Fatalf("unexpected preview counts: %+v", preview.Counts)
	}
	var restoreResp struct {
		Status string `json:"status"`
	}
	f.request("POST", "/api/backup/restore", exported, 200, &restoreResp)
	if restoreResp.Status != "ok" {
		t.Fatalf("unexpected restore response: %+v", restoreResp)
	}
}

func TestEncryptedRestoreToFreshHubPreservesQuotaAndReplayWatermark(t *testing.T) {
	f := setup(t)
	f.login("first-password", 200)
	var node model.Node
	f.request("POST", "/api/nodes", `{"name":"meter","host":"meter.example","enabled":true}`, 201, &node)
	var cert model.Certificate
	f.request("POST", "/api/certificates", `{"name":"leaf","domain":"meter.example","provider":"self_signed"}`, 201, &cert)
	var in model.Inbound
	f.request("POST", fmt.Sprintf("/api/nodes/%d/inbounds", node.ID), fmt.Sprintf(`{"name":"metered","kernel_type":"singbox","protocol":"tuic","port":443,"cert_id":%d,"enabled":true}`, cert.ID), 201, &in)
	var u model.User
	expiry := time.Now().Add(48 * time.Hour).Unix()
	f.request("POST", "/api/users", fmt.Sprintf(`{"username":"metered","enabled":true,"node_quotas":[{"node_id":%d,"traffic_limit":1000,"expire_at":%d}]}`, node.ID, expiry), 201, &u)
	f.confirmInbounds(node.ID, in.KernelType)
	path := "/sub/" + u.SubToken + "?format=mihomo"
	before := f.request("GET", path, "", 200, nil)
	if !strings.Contains(before, node.Host) {
		t.Fatal("confirmed node-only quota missing from subscription")
	}
	batch := p.TrafficBatchPayload{Stream: uuid.NewString(), Sequence: 1, Entries: []p.TrafficReportPayload{{
		UserID: u.ID, InboundTag: fmt.Sprintf("in-%d", in.ID), Upload: 30, Download: 40,
	}}}
	if _, err := f.store.BookBatch(node.ID, batch, time.Now()); err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"X-Backup-Passphrase": "test-backup"}
	backup := f.requestWithHeaders("GET", "/api/backup/export?encrypted=1", "", headers, 200, nil)
	fresh := setup(t)
	fresh.login("first-password", 200)
	fresh.requestWithHeaders("POST", "/api/backup/restore", backup[:len(backup)/2], headers, 400, nil)
	fresh.requestWithHeaders("POST", "/api/backup/restore", backup, headers, 200, nil)
	if _, err := fresh.store.BookBatch(node.ID, batch, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := fresh.store.GetUser(u.ID)
	if err != nil || len(got.NodeQuotas) != 1 || got.NodeQuotas[0].TrafficUsed != 70 || got.NodeQuotas[0].ExpireAt != expiry {
		t.Fatal("quota changed on restore or replay", got.NodeQuotas, err)
	}
	original, err := f.store.GetCertificate(cert.ID)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := fresh.store.GetCertificate(cert.ID)
	if err != nil || leaf.CertPEM == "" || model.CertificateFingerprint(original) != model.CertificateFingerprint(leaf) {
		t.Fatal("certificate mismatch", err)
	}
	dialAgentWS(t, fresh, node.Token)
	fresh.confirmInbounds(node.ID, in.KernelType)
	if after := fresh.request("GET", path, "", 200, nil); before != after {
		t.Fatal("subscription changed after restoring the backup")
	}
}
