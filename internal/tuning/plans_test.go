package tuning

import (
	"path/filepath"
	"testing"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestHTBClassReporting(t *testing.T) {
	for _, raw := range []string{`[{"class":"htb","handle":"7fe3:1","rate":12500000,"ceil":12500000}]`, `[{"handle":"7fe3:1","options":{"rate":12500000,"ceil":12500000}}]`} {
		if rate, err := htbRate([]byte(raw)); err != nil || rate != 100 {
			t.Fatal(rate, err)
		}
	}
	if _, err := htbRate([]byte(`[{"handle":"7fe3:2","rate":12500000,"ceil":12500000}]`)); err == nil {
		t.Fatal("accepted foreign class")
	}
}

func TestArchiveAfterRollback(t *testing.T) {
	h := machine()
	e, err := openEngine(h, filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(req p.TuningRequest) p.TuningReply {
		t.Helper()
		r := e.run(t.Context(), req)
		if !r.OK {
			t.Fatal(req, r.Error)
		}
		return r
	}
	plan := run(p.TuningRequest{Action: "preview", Options: &p.TuningOptions{Mode: "congestion", Algorithm: "bbr"}}).Plan
	run(p.TuningRequest{Action: "apply_plan", OperationID: "apply", PlanID: plan.ID})
	run(p.TuningRequest{Action: "confirm", OperationID: "apply"})
	run(p.TuningRequest{Action: "archive", OperationID: "saved", Archive: &p.ArchiveEdit{Name: "test"}})
	run(p.TuningRequest{Action: "rollback", OperationID: "rollback"})
	restore := run(p.TuningRequest{Action: "preview", Options: &p.TuningOptions{Mode: "restore", ArchiveID: "saved"}}).Plan
	if len(restore.Changes) != 1 || restore.Changes[0].After != "bbr" {
		t.Fatal(restore)
	}
	h.s.MAC = "changed"
	if e.run(t.Context(), p.TuningRequest{Action: "apply_plan", OperationID: "restore", PlanID: restore.ID}).OK {
		t.Fatal("stale interface accepted")
	}
}

func TestUDPEvidenceAndQueueGuards(t *testing.T) {
	h := machine()
	s := h.s
	s.MemoryBytes = 512 << 20
	s.Buffers = map[string]string{"net.core.rmem_max": "262144"}
	s.Counters = map[string]uint64{"RcvbufErrors": 20}
	now := time.Now()
	e := engine{now: func() time.Time { return now }}
	e.measure(&s, true)
	if c, _ := strategy(s, "udp"); len(c) != 0 {
		t.Fatal(c)
	}
	now = now.Add(time.Minute)
	s.Counters = map[string]uint64{"RcvbufErrors": 21}
	e.measure(&s, true)
	e.measure(&s, false)
	if c, _ := strategy(s, "udp"); len(c) != 1 || c[0].Key != "net.core.rmem_max" || c[0].After != "8388608" {
		t.Fatal(c)
	}
	if _, err := e.queueChanges(t.Context(), s, p.TuningOptions{Mode: "queue", Queue: "fq"}); err == nil {
		t.Fatal("unknown queue accepted")
	}
	s.ActiveQdisc = "mq"
	s.DefaultQdisc = "fq"
	err := inspectPolicies(t.Context(), &s, []qdisc{{Root: true, Handle: "0:", Kind: "mq"}, {Parent: ":1", Handle: "0:", Kind: "fq"}}, 1514)
	if err != nil || len(s.TuningSnapshot.Queues) != 3 || value(s, leafPrefix+"1") != "fq" {
		t.Fatal(s, err)
	}
	if (p.TuningOptions{Mode: "queue", Queue: "htb"}).Valid() || (p.TuningOptions{Mode: "congestion", Algorithm: "bbr", Rate: 10}).Valid() {
		t.Fatal("invalid option combination")
	}
}

func TestCongestionPlanGuards(t *testing.T) {
	for _, tc := range []string{"apply", "expire", "drift", "restart"} {
		t.Run(tc, func(t *testing.T) {
			h := machine()
			file := filepath.Join(t.TempDir(), "state.json")
			e, err := openEngine(h, file)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			e.now = func() time.Time { return now }
			r := e.run(t.Context(), p.TuningRequest{Action: "preview", Options: &p.TuningOptions{Mode: "congestion", Algorithm: "bbr"}})
			if !r.OK || r.Plan == nil || len(r.Plan.Changes) != 1 || r.Plan.Changes[0].Key != congestion || len(h.writes) != 0 {
				t.Fatal(r)
			}
			switch tc {
			case "expire":
				now = now.Add(121 * time.Second)
			case "drift":
				h.s.Congestion = "reno"
			case "restart":
				e, err = openEngine(h, file)
				if err != nil {
					t.Fatal(err)
				}
			}
			req := p.TuningRequest{Action: "apply_plan", PlanID: r.Plan.ID, OperationID: "example"}
			result := e.run(t.Context(), req)
			if tc != "apply" {
				if result.OK || len(h.writes) > 0 {
					t.Fatalf("accepted stale preview: %+v", result)
				}
				return
			}
			if !result.OK || !e.run(t.Context(), req).OK || len(h.writes) != 1 || h.s.ActiveQdisc != "pfifo_fast" {
				t.Fatal(result, h.writes)
			}
			now = now.Add(91 * time.Second)
			if err := e.watchdog(t.Context(), false); err != nil || h.s.Congestion != "cubic" {
				t.Fatalf("rollback failed: %v", err)
			}
		})
	}
}
