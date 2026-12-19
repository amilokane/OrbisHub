package db

import (
	"errors"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func TestRefreshPreservesSubscriptionRelayExits(t *testing.T) {
	s := proxyStore(t)
	feed, err := s.CreateExternalSubscription(model.ExternalSubscription{Name: "feed", URL: "https://feed.example/"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNode(model.Node{Name: "entry", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	in, err := s.CreateInbound(model.Inbound{NodeID: n.ID, Name: "entry", KernelType: "xray", Protocol: "vless", Port: 443, Enabled: true, ConfigJSON: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	a := model.ExternalNode{Name: "shared", Protocol: "trojan", Host: "server.example", Port: 443, ConfigJSON: `{"password":"A"}`, Enabled: true}
	b := a
	b.ConfigJSON = `{"password":"B"}`
	outdated := a
	outdated.Host = "obsolete.example"
	nodes := []model.ExternalNode{a, b, a, outdated}
	_, old, err := s.ReplaceSubscriptionNodes(feed.ID, nodes, SubscriptionSyncMeta{})
	if err != nil {
		t.Fatal(err)
	}
	for i, mode := range []string{"client_chain", "server_detour", "port_forward"} {
		_, err := s.CreateRelay(model.Relay{Name: mode, Mode: mode, EntryInboundID: in.ID, ExitType: "external", ExitExternalID: &old[i].ID, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.Exec("UPDATE external_nodes SET enabled=0, remark='local' WHERE id=?", old[1].ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ReplaceSubscriptionNodes(feed.ID, []model.ExternalNode{a}, SubscriptionSyncMeta{ParseWarning: "broken entry"}); !errors.Is(err, ErrPartialSubscription) {
		t.Fatalf("unsafe partial refresh: %v", err)
	}
	if rows, err := s.ListExternalNodes(); err != nil || len(rows) != len(nodes) {
		t.Fatalf("partial refresh lost nodes: %v, %v", rows, err)
	}
	_, fresh, err := s.ReplaceSubscriptionNodes(feed.ID, []model.ExternalNode{b, a, a}, SubscriptionSyncMeta{})
	if err != nil {
		t.Fatal(err)
	}
	if fresh[0].Enabled || fresh[0].Remark != "local" {
		t.Fatalf("refresh overwrote local settings: %+v", fresh[0])
	}
	for i, prev := range []model.ExternalNode{old[1], old[0], old[2]} {
		if fresh[i].ID != prev.ID || !fresh[i].CreatedAt.Equal(prev.CreatedAt) || fresh[i].SortOrder != i {
			t.Fatalf("entry %d was replaced or out of order, got ID %d, want %d", i, fresh[i].ID, prev.ID)
		}
	}
	relays, err := s.ListRelays()
	if err != nil || len(relays) != 3 {
		t.Fatalf("lost relay after reorder: %v, %v", relays, err)
	}
	for _, r := range relays {
		want := old[0].ID
		switch r.Mode {
		case "server_detour":
			want = old[1].ID
		case "port_forward":
			want = old[2].ID
		}
		if r.ExitExternalID == nil || *r.ExitExternalID != want {
			t.Fatalf("relay %s lost exit %d", r.Mode, want)
		}
	}
	rows, err := s.ListExternalNodes()
	if err != nil || len(rows) != 3 {
		t.Fatalf("obsolete exit survived: %v, %v", rows, err)
	}
}

func TestBackupValidatesSubscriptionCount(t *testing.T) {
	s := proxyStore(t)
	_, err := s.CreateExternalSubscription(model.ExternalSubscription{Name: "empty feed", URL: "https://feed.example/"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b.Data.ExternalSubscriptions = nil
	if err := s.RestoreBackup(t.Context(), b); !errors.Is(err, ErrInvalidBackup) {
		t.Fatalf("restore accepted missing subscription: %v", err)
	}
	live, err := s.ListExternalSubscriptions()
	if err != nil || len(live) != 1 {
		t.Fatalf("failed restore changed subscriptions: %v, %v", live, err)
	}
	b.SchemaVersion = 17
	b.FormatRevision = 0
	delete(b.Counts, "external_subscriptions")
	if err := b.Validate(); err != nil {
		t.Fatalf("legacy backup: %v", err)
	}
}
