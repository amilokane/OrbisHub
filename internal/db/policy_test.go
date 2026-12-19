package db

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"testing"

	"github.com/orbishub/orbishub/internal/model"
)

func policyStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "policy.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestRestorePreservesAllIDHighWaterMarks(t *testing.T) {
	store := policyStore(t)
	node, err := store.CreateNode(model.Node{Name: "restored"})
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateUser(model.User{Username: "restored"})
	if err != nil {
		t.Fatal(err)
	}
	// A backed-up table may have no remaining rows and a high-water mark
	// above the range of integers exactly representable as a float64.
	const remote = int64(1<<54) + 1
	if _, err = store.DB.Exec("INSERT INTO sqlite_sequence(name,seq) VALUES('inbounds',?)", remote); err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var b Backup
	if err = decoder.Decode(&b); err != nil || b.Data.Sequences["inbounds"] != remote {
		t.Fatal(b.Data.Sequences, err)
	}
	// Each table exercises a different source of the maximum sequence.
	if _, err = store.DB.Exec("UPDATE sqlite_sequence SET seq=12 WHERE name='nodes'"); err != nil {
		t.Fatal(err)
	}
	if _, err = store.DB.Exec("DELETE FROM sqlite_sequence WHERE name='inbounds'"); err != nil {
		t.Fatal(err)
	}
	b.Data.Users[0]["id"] = user.ID + 10
	for _, version := range []int{b.SchemaVersion, 6, 5} {
		b.FormatRevision = 0
		if version == 18 {
			b.FormatRevision = 1
		}
		b.SchemaVersion = version
		if version == 5 {
			b.Data.Sequences, b.Data.NodeRoutes = nil, nil
		}
		if err := store.RestoreBackup(t.Context(), &b); err != nil {
			t.Fatal(err)
		}
		for table, want := range map[string]int64{"nodes": 12, "inbounds": remote, "users": user.ID + 10} {
			var seq int64
			if err := store.DB.QueryRow("SELECT seq FROM sqlite_sequence WHERE name=?", table).Scan(&seq); err != nil || seq != want {
				t.Fatalf("v%d %s: seq=%d want=%d err=%v", version, table, seq, want, err)
			}
		}
	}
	next, err := store.CreateNode(model.Node{Name: "next"})
	if err != nil || next.ID != 13 {
		t.Fatal(next.ID, err)
	}
	in, err := store.CreateInbound(model.Inbound{NodeID: node.ID})
	if err != nil || in.ID != remote+1 {
		t.Fatal(in.ID, err)
	}
	for _, invalid := range []map[string]int64{{"admins": 1}, {"node_routes": 2}, {"nodes": -1}, {"users": math.MaxInt64}} {
		b.Data.Sequences = invalid
		if err := store.RestoreBackup(t.Context(), &b); !errors.Is(err, ErrInvalidBackup) {
			t.Fatal(invalid, err)
		}
	}
}

func TestDeleteAndRestorePrunePolicyReferences(t *testing.T) {
	store := policyStore(t)
	for _, name := range []string{"retired", "remaining"} {
		node, err := store.CreateNode(model.Node{Name: name, Enabled: true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateInbound(model.Inbound{NodeID: node.ID, KernelType: "xray", Protocol: "vmess", Port: 443, ConfigJSON: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ username, policy string }{
		{"node", `{"mode":"filtered","allow_nodes":[1],"protocols":["vmess"]}`},
		{"inbound", `{"mode":"filtered","allow_inbounds":[1],"protocols":["vmess"]}`},
		{"mixed", `{"mode":"filtered","node_ids":[1,2],"inbound_ids":[1,2],"deny_nodes":[1,2],"deny_inbounds":[1,2]}`},
		{"protocol", `{"mode":"filtered","node_ids":[],"inbound_ids":[],"protocols":["vmess"]}`},
	} {
		u, err := store.CreateUser(model.User{Username: tc.username})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.DB.Exec("UPDATE users SET policy_json=? WHERE id=?", tc.policy, u.ID); err != nil {
			t.Fatal(err)
		}
	}
	backup, err := store.ExportBackup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		users, err := store.ListUsers()
		if err != nil || len(users) != 4 {
			t.Fatal(users, err)
		}
		remaining := model.Node{ID: 2}
		inbound := model.Inbound{ID: 2, Protocol: "vmess"}
		for i, u := range users {
			if got := model.PolicyAllows(u.Policy, remaining, inbound); got != (i == 3) {
				t.Errorf("%s: granted=%v policy=%+v", u.Username, got, u.Policy)
			}
		}
		node, in, mixed := users[0].Policy, users[1].Policy, users[2].Policy
		if !node.RequireNodeID || len(node.NodeIDs) != 0 || !in.RequireInboundID || len(in.InboundIDs) != 0 {
			t.Errorf("emptied allowlists: node=%+v inbound=%+v", node, in)
		}
		for _, ids := range [][]int64{mixed.NodeIDs, mixed.InboundIDs, mixed.DenyNodes, mixed.DenyInbounds} {
			if !slices.Equal(ids, []int64{2}) {
				t.Errorf("surviving IDs %v", ids)
			}
		}
	}
	if err := store.DeleteNode(1); err != nil {
		t.Fatal(err)
	}
	check() // Includes the inbound removed by ON DELETE CASCADE.
	if err := store.RestoreBackup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteInbound(1); err != nil {
		t.Fatal(err)
	}
	u, err := store.GetUser(2)
	if err != nil || !u.Policy.RequireInboundID || len(u.Policy.InboundIDs) != 0 {
		t.Fatal(u.Policy, err)
	}
	// Restore historical rows containing stale references, including a
	// deleted inbound. A new endpoint must not inherit those grants.
	backup.FormatRevision = 0
	backup.SchemaVersion = 5
	backup.Data.NodeRoutes, backup.Data.Sequences = nil, nil
	backup.Data.Nodes, backup.Data.Inbounds = backup.Data.Nodes[1:], backup.Data.Inbounds[1:]
	backup.Counts = backup.Data.Counts()
	if err := store.RestoreBackup(t.Context(), backup); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestDeleteRollsBackIfPolicyUpdateFails(t *testing.T) {
	store := policyStore(t)
	node, err := store.CreateNode(model.Node{Name: "transaction"})
	if err != nil {
		t.Fatal(err)
	}
	in, err := store.CreateInbound(model.Inbound{NodeID: node.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateUser(model.User{Username: "user", Policy: model.AccessPolicy{
		Mode: "filtered", InboundIDs: []int64{in.ID},
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.Exec(`CREATE TRIGGER fail_policy_update BEFORE UPDATE OF policy_json ON users
		BEGIN SELECT RAISE(ABORT, 'simulated failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteNode(node.ID); err == nil {
		t.Fatal("delete succeeded despite failed policy cleanup")
	}
	if _, err := store.GetNode(node.ID); err != nil {
		t.Fatal("node deletion was not rolled back", err)
	}
	if _, err := store.GetInbound(in.ID); err != nil {
		t.Fatal("inbound deletion was not rolled back", err)
	}
}
