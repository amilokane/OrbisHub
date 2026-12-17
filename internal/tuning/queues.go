package tuning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	p "github.com/orbishub/orbishub/internal/protocol"
)

// Explicit handles distinguish our queues from an administrator's configuration.
const leafPrefix = "interface.mq."
const rootHandle = "7fe3:"
const htbClass = "7fe3:1"
const partialHTB = "htb-incomplete"

func policyHandle(kind string, num uint64) string {
	if num > 0 {
		if kind == "fq_codel" {
			num += 0x40
		}
		return fmt.Sprintf("%x:", 0x7e00+num)
	}
	switch kind {
	case "fq":
		return "7fe1:"
	case "fq_codel":
		return "7fe2:"
	case "htb":
		return rootHandle
	case "cake":
		return "7fe5:"
	}
	return ""
}

type queueState struct {
	value    string
	parent   string
	number   uint64
	owned    bool
	explicit bool
}

func queueKey(key string) bool { return key == activeQueue || strings.HasPrefix(key, leafPrefix) }

// tc class emits rate/ceil on the class itself. Some builds group them under options.
func htbRate(data []byte) (uint64, error) {
	var classes []struct {
		Handle     string
		Rate, Ceil uint64
		Options    struct{ Rate, Ceil uint64 }
	}
	if json.Unmarshal(data, &classes) != nil || classes == nil || len(classes) > 1 {
		return 0, errors.New("cannot verify HTB class")
	}
	if len(classes) == 0 {
		return 0, nil
	}
	c := classes[0]
	if c.Rate == 0 {
		c.Rate, c.Ceil = c.Options.Rate, c.Options.Ceil
	}
	if c.Handle != htbClass || c.Rate == 0 || c.Rate != c.Ceil || c.Rate%125000 != 0 {
		return 0, errors.New("unexpected HTB class")
	}
	return c.Rate / 125000, nil
}

func inspectPolicies(ctx context.Context, s *profile, all []qdisc, quantum int) error {
	if s.DefaultQdisc == "" || len(all) == 0 {
		return nil
	}
	s.Queues = map[string]queueState{}
	s.TuningSnapshot.Queues = nil
	if s.ActiveQdisc == "mq" {
		if len(all) < 2 || len(all) > 33 {
			return nil
		}
		for _, q := range all {
			if q.Root {
				if q.Handle != "0:" || q.Kind != "mq" {
					return nil
				}
				continue
			}
			if !strings.HasPrefix(q.Parent, ":") && !strings.HasPrefix(q.Parent, "0:") {
				return nil
			}
			num, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(q.Parent, "0:"), ":"), 16, 16)
			if err != nil || num < 1 || num > 32 {
				return nil
			}
			if q.Kind != "fq" && q.Kind != "fq_codel" {
				return nil
			}
			handle := policyHandle(q.Kind, num)
			owned := q.Handle == handle
			q.Root = true
			raw, _ := json.Marshal([]qdisc{q})
			_, simple, _ := queueProfile(raw, quantum)
			if !owned && !(q.Handle == "0:" && q.Kind == s.DefaultQdisc && (simple || q.Kind == "fq")) {
				return nil
			}
			key := leafPrefix + strconv.Itoa(int(num))
			s.Queues[key] = queueState{value: q.Kind, parent: q.Parent, number: num, owned: owned}
		}
		if len(s.Queues) == len(all)-1 {
			s.TuningSnapshot.Queues = []string{"fq", "fq_codel", "original"}
		}
		return nil
	}
	var root qdisc
	for _, q := range all {
		if q.Root {
			root = q
		}
	}
	managed := root.Handle != "" && root.Handle == policyHandle(root.Kind, 0)
	if !managed && !(s.SimpleQueue || (root.Kind == "fq" && root.Handle == "0:" && root.Kind == s.DefaultQdisc)) {
		return nil
	}
	q := queueState{value: root.Kind, parent: "root", owned: managed}
	if root.Kind == "htb" && managed {
		if len(all) > 2 {
			return nil
		}
		var child qdisc
		for _, c := range all {
			if !c.Root {
				child = c
			}
		}
		if child.Kind != "" && (child.Parent != htbClass || !(child.Handle == "7fe4:" && child.Kind == "fq" || child.Handle == "0:" && child.Kind == "pfifo")) {
			return nil
		}
		data, err := tool(ctx, "tc", "-j", "class", "show", "dev", s.Interface)
		if err != nil {
			return err
		}
		rate, err := htbRate(data)
		if err != nil {
			return err
		}
		if rate == 0 || child.Kind != "fq" {
			q.value = partialHTB
			s.Queues[activeQueue] = q
			return errors.New("HTB setup incomplete")
		}
		q.value = fmt.Sprintf("htb@%d", rate)
	} else if len(all) != 1 {
		return nil
	} else if root.Kind == "cake" && managed {
		var options struct{ Bandwidth uint64 }
		if json.Unmarshal(root.Options, &options) != nil || options.Bandwidth == 0 || options.Bandwidth%125000 != 0 {
			return errors.New("cannot verify CAKE bandwidth")
		}
		q.value = fmt.Sprintf("cake@%d", options.Bandwidth/125000)
	} else if root.Kind != "fq" && root.Kind != "fq_codel" && root.Kind != "pfifo_fast" {
		return nil
	}
	s.Queues[activeQueue] = q
	s.Policy = q.value
	s.TuningSnapshot.Queues = []string{"fq", "fq_codel", "htb", "cake", "original"}
	return nil
}

func (e *engine) originalValue(key, fallback string) string {
	for _, batch := range e.state.Installed {
		for _, change := range batch.Changes {
			if change.Key == key {
				return change.Before
			}
		}
	}
	return fallback
}

func (e *engine) queueChanges(ctx context.Context, s profile, o p.TuningOptions) ([]p.TuningChange, error) {
	if !slices.Contains(s.TuningSnapshot.Queues, o.Queue) {
		return nil, errors.New("queue protected or unsupported")
	}
	keys := make([]string, 0, len(s.Queues))
	for key := range s.Queues {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var changes []p.TuningChange
	for _, key := range keys {
		q := s.Queues[key]
		if q.owned && !e.ownsQueue(s, key, q.value) {
			return nil, errors.New("queue has no matching journal record")
		}
		want := o.Queue
		if o.Rate > 0 {
			want += fmt.Sprintf("@%d", o.Rate)
		}
		if want == "original" {
			want = e.originalValue(key, q.value)
		}
		if want == "pfifo_fast" && s.DefaultQdisc != want {
			return nil, errors.New("restore the original profile to reset default_qdisc first")
		}
		if q.value == want {
			continue
		}
		if !queueFiltersClear(ctx, s.Interface, q.parent) || strings.HasPrefix(q.value, "htb@") && !queueFiltersClear(ctx, s.Interface, htbClass) {
			return nil, errors.New("queue filters present or unavailable")
		}
		changes = append(changes, p.TuningChange{Key: key, Before: q.value, After: want})
	}
	return changes, nil
}

func setPolicy(ctx context.Context, s profile, key, want string) error {
	q, ok := s.Queues[key]
	if !ok || len(s.TuningSnapshot.Queues) == 0 && q.value != partialHTB || !queueFiltersClear(ctx, s.Interface, q.parent) {
		return errors.New("queue ownership or filters changed")
	}
	if strings.HasPrefix(q.value, "htb@") && !queueFiltersClear(ctx, s.Interface, htbClass) {
		return errors.New("HTB filters changed")
	}
	apply := func(args ...string) error { _, err := tool(ctx, "tc", args...); return err }
	location := []string{"root"}
	if q.parent != "root" {
		location = []string{"parent", q.parent}
	}
	if q.owned && q.parent == "root" && want == s.DefaultQdisc && !q.explicit {
		return apply(append([]string{"qdisc", "del", "dev", s.Interface}, location...)...)
	}
	args := append([]string{"qdisc", "replace", "dev", s.Interface}, location...)
	kind, number, ok := strings.Cut(want, "@")
	args = append(args, "handle", policyHandle(kind, q.number))
	switch want {
	case "fq", "fq_codel":
		return apply(append(args, want)...)
	case "pfifo_fast":
		return errors.New("cannot restore changed default queue")
	}
	rate, err := strconv.Atoi(number)
	if !ok || err != nil || rate < 1 || rate > 100000 || q.parent != "root" {
		return errors.New("invalid queue policy")
	}
	speed := strconv.Itoa(rate) + "mbit"
	if kind == "cake" {
		return apply(append(args, "cake", "bandwidth", speed)...)
	}
	if kind != "htb" {
		return errors.New("unknown queue type")
	}
	if err := apply(append(args, "htb", "default", "1")...); err != nil {
		return err
	}
	burst := strconv.Itoa(max(32768, rate*500))
	if err := apply("class", "replace", "dev", s.Interface, "parent", rootHandle, "classid", htbClass, "htb", "rate", speed, "ceil", speed, "burst", burst, "cburst", burst, "quantum", "1514"); err != nil {
		return err
	}
	return apply("qdisc", "replace", "dev", s.Interface, "parent", htbClass, "handle", "7fe4:", "fq")
}
