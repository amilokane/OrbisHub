package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/protocol"
)

func proxyStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "proxy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestNodeRoutingPreservesTrafficAndStaleEdits(t *testing.T) {
	s := proxyStore(t)
	n, err := s.CreateNode(model.Node{Name: "before", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.BookTraffic(n.ID, []protocol.TrafficReportPayload{{Upload: 13, Download: 21}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	routing := &model.NodeRouting{BlockPrivate: true, Unlock: &model.NodeUnlockConfig{
		Enabled: true, Type: "socks5", Mode: "rules", Server: "localhost", Port: 1080,
		Password: "private", RulePresets: []string{"streaming"},
	}}
	if err := s.SetNodeRouting(n.ID, routing); err != nil {
		t.Fatal(err)
	}
	n.Name = "after"
	n.Routing = &model.NodeRouting{BlockBT: true}
	if err := s.UpdateNode(n); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetNode(n.ID)
	if err != nil || got.UploadUsed != 13 || got.DownloadUsed != 21 || got.TrafficUsed != 34 ||
		got.Name != "after" || !reflect.DeepEqual(got.Routing, routing) {
		t.Fatalf("unexpected node after edit: %+v, %v", got, err)
	}
	if err := s.SetNodeRouting(n.ID, nil); err != nil {
		t.Fatal(err)
	}
	got, err = s.GetNode(n.ID)
	if err != nil || got.Routing != nil || got.TrafficUsed != 34 {
		t.Fatal(got.Routing, got.TrafficUsed, err)
	}
	if err := s.SetNodeRouting(n.ID+1, routing); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("missing node", err)
	}
}

func TestProxyBackupSchemaAndRoundTrip(t *testing.T) {
	s := proxyStore(t)
	for _, table := range (&BackupData{}).tables() {
		if table.name != "external_nodes" && table.name != "relays" {
			continue
		}
		var columns string
		err := s.DB.QueryRow(`SELECT group_concat(name, ',') FROM
			(SELECT name FROM pragma_table_info(?) ORDER BY cid)`, table.name).Scan(&columns)
		if err != nil || columns != table.columns {
			t.Fatalf("backup columns for %s = %s; schema = %s, %v", table.name, table.columns, columns, err)
		}
	}
	routing := &model.NodeRouting{BlockBT: true, Unlock: &model.NodeUnlockConfig{
		Enabled: true, Type: "http", Mode: "all", Server: "edge.test", Port: 443,
		Username: "user", Password: "password",
	}}
	n, err := s.CreateNode(model.Node{Name: "node", Routing: routing, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.CreateInbound(model.Inbound{NodeID: n.ID, Name: "entry", KernelType: "xray",
		Protocol: "vless", Port: 4443, Enabled: true, ConfigJSON: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.CreateInbound(model.Inbound{NodeID: n.ID, Name: "exit", KernelType: "singbox",
		Protocol: "vless", Port: 4453, Enabled: true, ConfigJSON: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	ext, err := s.CreateExternalNode(model.ExternalNode{Name: "remote", Protocol: "trojan", Host: "exit.test",
		Port: 443, RawURI: "trojan://u@exit.test:443#remote", ConfigJSON: `{ "password": "u", "sni": "exit.test" }`,
		Tags: []string{"東京", "blue"}, Enabled: true, SortOrder: -1, Remark: "備註"})
	if err != nil {
		t.Fatal(err)
	}
	detour, err := s.CreateRelay(model.Relay{Name: "detour", EntryInboundID: in.ID, Mode: "server_detour",
		ExitType: "external", ExitExternalID: &ext.ID, Enabled: true, SortOrder: 2, Tags: []string{"hk"}, Remark: "test"})
	if err != nil {
		t.Fatal(err)
	}
	chain, err := s.CreateRelay(model.Relay{Name: "chain", EntryInboundID: in.ID, Mode: "client_chain",
		ExitType: "inbound", ExitInboundID: &out.ID, Enabled: false, SortOrder: 1})
	if err != nil {
		t.Fatal(err)
	}
	original, err := s.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var backup Backup
	if err := decoder.Decode(&backup); err != nil {
		t.Fatal(err)
	}
	destination := proxyStore(t)
	if err := destination.RestoreBackup(t.Context(), &backup); err != nil {
		t.Fatal(err)
	}
	restored, err := destination.ExportBackup(t.Context())
	expectedData := *original.Data
	expectedData.InboundPublishStates = restored.Data.InboundPublishStates
	if err != nil || !reflect.DeepEqual(restored.Data, &expectedData) {
		t.Fatalf("backup data changed: %v", err)
	}
	node, err := destination.GetNode(n.ID)
	if err != nil || !reflect.DeepEqual(node.Routing, routing) {
		t.Fatal("restored routing", err)
	}
	entries, err := destination.ListExternalNodes()
	if err != nil || !reflect.DeepEqual(entries, []model.ExternalNode{ext}) {
		t.Fatal("restored external nodes", err, entries)
	}
	relays, err := destination.ListRelays()
	if err != nil || !reflect.DeepEqual(relays, []model.Relay{chain, detour}) {
		t.Fatal("restored relays", err, relays)
	}
	targets, err := destination.DetourEntriesForExternal(ext.ID)
	if err != nil || len(targets) != 1 || targets[0].ID != in.ID {
		t.Fatal("affected entries", err, targets)
	}
	detours, err := destination.ListNodeDetours(n.ID, "xray")
	if err != nil || !reflect.DeepEqual(detours, []model.Relay{detour}) {
		t.Fatal("xray detours", err, detours)
	}
	detours, err = destination.ListNodeDetours(n.ID, "singbox")
	if err != nil || len(detours) != 0 {
		t.Fatal("singbox detours", err, detours)
	}
	ext.Host, ext.SortOrder = "moved.test", 12
	if err := destination.UpdateExternalNode(ext); err != nil {
		t.Fatal(err)
	}
	after, err := destination.GetExternalNode(ext.ID)
	if err != nil || after.Host != ext.Host || after.SortOrder != ext.SortOrder || !after.CreatedAt.Equal(ext.CreatedAt) {
		t.Fatal("edited external node", err, after)
	}
	detour.Enabled = false
	if err := destination.UpdateRelay(detour); err != nil {
		t.Fatal(err)
	}
	targets, err = destination.DetourEntriesForExternal(ext.ID)
	if err != nil || len(targets) != 0 {
		t.Fatal("disabled relay", err, targets)
	}
	if err := destination.DeleteExternalNode(ext.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := destination.GetRelay(detour.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("cascade delete", err)
	}
	if err := destination.DeleteRelay(chain.ID); err != nil {
		t.Fatal(err)
	}
}

func TestExternalNodeImportIsAtomic(t *testing.T) {
	s := proxyStore(t)
	// Fail the second persisted entry, after the first INSERT has succeeded.
	if _, err := s.DB.Exec(`CREATE TRIGGER reject_import BEFORE INSERT ON external_nodes
		WHEN NEW.name = 'rejected' BEGIN SELECT RAISE(ABORT, 'rejected entry'); END`); err != nil {
		t.Fatal(err)
	}
	first := model.ExternalNode{Name: "ok", Host: "node.test", Protocol: "trojan", Port: 443, ConfigJSON: "{}"}
	rejected := first
	rejected.Name = "rejected"
	if imported, err := s.CreateExternalNodes([]model.ExternalNode{first, rejected}); err == nil || len(imported) != 0 {
		t.Fatal("expected transaction to roll back", imported, err)
	}
	if nodes, err := s.ListExternalNodes(); err != nil || len(nodes) != 0 {
		t.Fatal(nodes, err)
	}
	saved, err := s.CreateExternalNode(first)
	if err != nil || saved.Tags == nil {
		t.Fatal("empty tags", saved.Tags, err)
	}
	data, err := json.Marshal(model.ExternalNode{})
	if err != nil || !strings.Contains(string(data), `"tags":[]`) {
		t.Fatal("external node tags", string(data), err)
	}
}
