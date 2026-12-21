package hostservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	p "github.com/orbishub/orbishub/internal/protocol"
)

type fakePortHopHost struct {
	applied []p.PortHopRule
}

func (f *fakePortHopHost) portHopBackend() string { return "nftables" }
func (f *fakePortHopHost) syncPortHops(_ context.Context, rules []p.PortHopRule) error {
	f.applied = append([]p.PortHopRule(nil), rules...)
	return nil
}

func TestPortHopValidationAndEngine(t *testing.T) {
	rules, err := ValidatePortHopRules([]p.PortHopRule{
		{ListenPort: 443, PortRanges: []string{"30000:30100", "20000-20500"}},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rules) != 1 || rules[0].PortRanges[0] != "20000-20500" || rules[0].PortRanges[1] != "30000-30100" {
		t.Fatalf("unexpected normalized rules: %+v", rules)
	}
	if _, err := ValidatePortHopRules([]p.PortHopRule{
		{ListenPort: 443, PortRanges: []string{"20000-20500"}},
		{ListenPort: 8443, PortRanges: []string{"20400-20600"}},
	}); err == nil {
		t.Fatal("expected overlapping ranges across inbounds to fail")
	}

	host := &fakePortHopHost{}
	file := filepath.Join(t.TempDir(), "state.json")
	eng, err := openEngine(host, file)
	if err != nil {
		t.Fatal(err)
	}
	reply := eng.run(context.Background(), Request{PortHopRequest: p.PortHopRequest{
		Action:   "sync_port_hopping",
		PortHops: []p.PortHopRule{{ListenPort: 443, PortRanges: []string{"20000-20999"}}},
	}})
	if !reply.OK || reply.Status.PortHopBackend != "nftables" || len(reply.Status.PortHops) != 1 {
		t.Fatalf("unexpected sync reply: %+v", reply)
	}
	if len(host.applied) != 1 || host.applied[0].ListenPort != 443 {
		t.Fatalf("expected rules applied to host: %+v", host.applied)
	}

	// Reopen and simulate boot replay.
	host2 := &fakePortHopHost{}
	eng2, err := openEngine(host2, file)
	if err != nil {
		t.Fatal(err)
	}
	if err := eng2.restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(host2.applied) != 1 || host2.applied[0].PortRanges[0] != "20000-20999" {
		t.Fatalf("expected boot to replay port hops: %+v", host2.applied)
	}
	if eng2.state.PortHopBackend != "nftables" {
		t.Fatal("backend missing after replay")
	}
	reply = eng2.run(t.Context(), Request{PortHopRequest: p.PortHopRequest{Action: "sync_port_hopping"}})
	if !reply.OK || len(host2.applied) != 0 {
		t.Fatal("failed to clear", reply)
	}
	reopened, err := openEngine(host2, file)
	if err != nil {
		t.Fatal(err)
	}
	if err = reopened.restore(t.Context()); err != nil || len(host2.applied) != 0 || len(reopened.state.PortHops) != 0 || reopened.state.PortHopBackend != "" {
		t.Fatal("cleared rules returned after restart", err)
	}
}

func TestPortHopJournalFailureRestoresCommittedRules(t *testing.T) {
	host := &fakePortHopHost{}
	eng, err := openEngine(host, filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	rules := []p.PortHopRule{{ListenPort: 443, PortRanges: []string{"30000-30010"}}}
	if err := eng.syncPortHops(t.Context(), rules); err != nil {
		t.Fatal(err)
	}
	eng.file = filepath.Join(t.TempDir(), "missing", "state.json")
	if err := eng.syncPortHops(t.Context(), nil); err == nil {
		t.Fatal("expected journal failure")
	}
	if len(host.applied) != 1 || host.applied[0].ListenPort != 443 || len(eng.state.PortHops) != 1 {
		t.Fatal("failed journal write changed the applied or recorded rules")
	}
}

func TestPortHopNFTFallbackToIPTables(t *testing.T) {
	rules := []p.PortHopRule{{ListenPort: 443, PortRanges: []string{"20000-20999"}}}
	var iptCalled bool
	backend, err := syncPortHopsWithFallback(
		context.Background(),
		true,
		true,
		func(context.Context, []p.PortHopRule) error { return context.DeadlineExceeded },
		func(context.Context, []p.PortHopRule) error { iptCalled = true; return nil },
		rules,
	)
	if err != nil || backend != "iptables" || !iptCalled {
		t.Fatalf("expected fallback to iptables, got backend=%q err=%v iptCalled=%v", backend, err, iptCalled)
	}
	// When both fail, return combined error.
	_, err = syncPortHopsWithFallback(
		context.Background(),
		true,
		true,
		func(context.Context, []p.PortHopRule) error { return context.DeadlineExceeded },
		func(context.Context, []p.PortHopRule) error { return context.Canceled },
		rules,
	)
	if err == nil {
		t.Fatal("expected error when both nftables and iptables fail")
	}
}

func TestMigrateHostJournal(t *testing.T) {
	const old = `{"Installed":[{"Changes":[{"key":"net.ipv4.tcp_congestion_control","before":"cubic","after":"bbr"}]}],"Pending":null,"port_hops":[{"listen_port":443,"port_ranges":["2000-2010"]}],"port_hop_backend":"nftables"}`
	for _, original := range []string{old, `{"Installed":null,"Pending":null}`} {
		file := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(file, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		host := &fakePortHopHost{}
		for range 2 {
			eng, err := openEngine(host, file)
			if err != nil {
				t.Fatal(err)
			}
			if err := eng.restore(t.Context()); err != nil {
				t.Fatal(err)
			}
			if original == old && (len(host.applied) != 1 || host.applied[0].ListenPort != 443 || eng.state.PortHopBackend != "nftables") {
				t.Fatal("lost port hopping rules or backend", eng.state)
			}
			if eng.run(t.Context(), Request{PortHopRequest: p.PortHopRequest{Action: "apply"}}).OK {
				t.Fatal("retired operation accepted")
			}
		}
		backup, err := os.ReadFile(file + ".pre-1.6.9")
		if err != nil || string(backup) != original {
			t.Fatal("backup changed", err)
		}
		data, err := os.ReadFile(file)
		if err != nil || !strings.HasPrefix(string(data), `{"port_hops":[`) || strings.Contains(string(data), "Installed") || strings.Contains(string(data), "Pending") {
			t.Fatal("unexpected migrated journal", string(data), err)
		}
	}
}

func TestMigrationRejectsUnfinishedOrInvalidJournal(t *testing.T) {
	for _, original := range []string{
		`{"Pending":{"Attempted":1},"Installed":null}`,
		`{"Current":{"recovery_pending":true},"Installed":[]}`,
		`{"Installed":{},"port_hops":[]}`,
		`{"port_hops":[{"listen_port":-1}]}`, `{}`, `{`,
	} {
		file := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(file, []byte(original), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := openEngine(&fakePortHopHost{}, file); err == nil {
			t.Fatal("accepted", original)
		}
		data, err := os.ReadFile(file)
		if err != nil || string(data) != original {
			t.Fatal("journal changed", err)
		}
	}
}
