package db

import (
	"fmt"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"testing"
	"time"
)

func TestEventTimeGrantsAndPacks(t *testing.T) {
	store := proxyStore(t)
	node, err := store.CreateNode(model.Node{Name: "edge", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	inbound, err := store.CreateInbound(model.Inbound{NodeID: node.ID, KernelType: "singbox", Protocol: "vless", Port: 443, ConfigJSON: "{}", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateUser(model.User{Username: "delayed", Enabled: true, PersonalAccessDisabled: true})
	if err != nil {
		t.Fatal(err)
	}
	group, err := store.CreatePolicyGroup(model.PolicyGroup{Name: "pool", TrafficLimit: 10, Policy: model.AccessPolicy{Mode: "all"}})
	if err != nil {
		t.Fatal(err)
	}
	member, _, err := store.AddGroupMember(AddGroupMemberInput{UserID: user.ID, GroupID: group.ID, PersonalAccessAction: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	until := start.Add(time.Minute)
	if _, err = store.DB.Exec("UPDATE group_memberships SET expire_at=?,grace_until=? WHERE id=?", start.Unix(), until.Unix(), member.ID); err != nil {
		t.Fatal(err)
	}
	for _, created := range []time.Time{start.Add(30 * time.Second), start} {
		if _, err = store.DB.Exec(`INSERT INTO traffic_packs(user_id,group_id,membership_id,total_bytes,used_bytes,created_at,expire_at,source,capacity_origin,note) VALUES(?,?,?,100,0,?,?,'grant','outside_pool','')`, user.ID, group.ID, member.ID, created, until.Unix()); err != nil {
			t.Fatal(err)
		}
	}
	var entries []p.TrafficReportPayload
	for _, collected := range []time.Time{member.CreatedAt.Add(-time.Second), start, until} {
		entries = append(entries, p.TrafficReportPayload{UserID: user.ID, InboundTag: fmt.Sprintf("in-%d", inbound.ID), Upload: 15, CollectedAt: collected.UnixNano()})
	}
	arrival := until.Add(time.Hour)
	if _, err = store.BookTraffic(node.ID, entries, arrival); err != nil {
		t.Fatal(err)
	}
	if err = store.SyncExpiredEntitlements([]int64{user.ID}, arrival); err != nil {
		t.Fatal(err)
	}
	var used, early, late, closed int64
	if err = store.DB.QueryRow(`SELECT traffic_used,(SELECT used_bytes FROM traffic_packs ORDER BY id DESC LIMIT 1),(SELECT used_bytes FROM traffic_packs ORDER BY id LIMIT 1),(SELECT effective_to FROM entitlement_intervals WHERE membership_id=?) FROM group_memberships WHERE id=?`, member.ID, member.ID).Scan(&used, &early, &late, &closed); err != nil || used != 15 || early != 5 || late != 0 || closed != until.UnixNano() {
		t.Fatalf("used=%d packs=%d/%d end=%d err=%v", used, early, late, closed, err)
	}
}
