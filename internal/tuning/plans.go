package tuning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	p "github.com/orbishub/orbishub/internal/protocol"
)

type pendingPlan struct {
	plan     p.TuningPlan
	target   applied
	deadline time.Time
}

func sampleTCP(ctx context.Context, s *profile) {
	s.SampleTime = time.Now().Unix()
	data, err := tool(ctx, "ss", "-H", "-O", "-t", "-i", "-n", "state", "established")
	if err != nil {
		return
	}
	s.ActiveTCP = map[string]int{}
	for line := range strings.SplitSeq(string(data), "\n") {
		for _, field := range strings.Fields(line) {
			if slices.Contains(s.Available, field) {
				s.ActiveTCP[field]++
				break
			}
		}
	}
}

func (e *engine) assessTCP(ctx context.Context, s *profile) {
	s.Sample, _ = observeDelivery(ctx, s.Interface)
	if s.OwnedQueue && !e.ownsQueue(*s, activeQueue, "fq") {
		s.OwnedQueue = false
	}
	if (s.SimpleQueue || s.OwnedQueue) && !queueFiltersClear(ctx, s.Interface, "root") {
		s.SimpleQueue = false
		s.OwnedQueue = false
	}
}

func findings(s profile, mode string, changes []p.TuningChange, note string) []p.TuningFinding {
	var out []p.TuningFinding
	inspect := func(item, result string) { out = append(out, p.TuningFinding{Item: item, Result: result}) }
	if mode == "restore" || mode == "congestion" || mode == "queue" {
		return nil
	}
	changed := func(key string) bool {
		return slices.ContainsFunc(changes, func(c p.TuningChange) bool { return c.Key == key })
	}
	if mode != "udp" {
		if !changed(congestion) {
			switch {
			case s.Congestion == "bbr":
				inspect("cc", "met")
			case s.Congestion != "cubic" && s.Congestion != "reno":
				inspect("cc", "protected")
			default:
				inspect("cc", "unavailable")
			}
		}
		if !changed(activeQueue) && !changed(defaultQueue) {
			switch {
			case s.QueueError != "" || s.ActiveQdisc == "":
				inspect("queue", "unavailable")
			case s.ActiveQdisc == "fq":
				inspect("queue", "met")
			default:
				inspect("queue", "protected")
			}
		}
		if strings.HasPrefix(note, "Passive") && !changed("net.core.rmem_max") && !changed("net.core.wmem_max") && !changed("net.ipv4.tcp_rmem") && !changed("net.ipv4.tcp_wmem") {
			inspect("buffers", "met")
		}
	}
	if mode == "udp" || mode == "proxy" || mode == "relay" {
		key := "ListenOverflows"
		if mode == "udp" {
			key = "RcvbufErrors"
		}
		if _, ok := s.Delta[key]; !ok {
			inspect("interval", "unavailable")
		} else if mode == "udp" && s.Delta["RcvbufErrors"] == 0 && s.Delta["SndbufErrors"] == 0 {
			inspect("interval", "met")
		}
	}
	return out
}

func (e *engine) preview(ctx context.Context, o *p.TuningOptions) (*p.TuningPlan, error) {
	if o == nil || !o.Valid() {
		return nil, errors.New("invalid tuning options")
	}
	if e.state.Pending != nil {
		return nil, errors.New("tuning busy")
	}
	s, err := e.target.inspect(ctx)
	if err != nil {
		return nil, err
	}
	var changes []p.TuningChange
	var note string
	switch o.Mode {
	case "congestion":
		if !slices.Contains(s.Available, o.Algorithm) && !(o.Algorithm == "bbr" && s.BBRModule) {
			return nil, errors.New("algorithm unavailable")
		}
		if s.Congestion != o.Algorithm {
			changes = append(changes, p.TuningChange{Key: congestion, Before: s.Congestion, After: o.Algorithm})
		}
	case "restore":
		changes, err = e.archiveChanges(s, o.ArchiveID)
		if err != nil {
			return nil, err
		}
	case "queue":
		changes, err = e.queueChanges(ctx, s, *o)
		if err != nil {
			return nil, err
		}
	case "smart", "proxy", "bulk", "relay", "latency", "udp":
		e.measure(&s, false)
		if _, live := e.target.(linuxHost); live && s.Interface != "" && o.Mode != "udp" {
			e.assessTCP(ctx, &s)
		}
		changes, note = strategy(s, o.Mode)
		if o.Mode != "udp" && s.Congestion != "cubic" && s.Congestion != "reno" && s.Congestion != "bbr" {
			note += " Custom congestion control retained."
		}
		if s.QueueError != "" {
			note += " " + s.QueueError
		}
	default:
		return nil, errors.New("unknown tuning mode")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	now := e.now()
	if e.plans == nil {
		e.plans = make(map[string]pendingPlan)
	}
	for id, entry := range e.plans {
		if !now.Before(entry.deadline) {
			delete(e.plans, id)
		}
	}
	if len(e.plans) >= 32 {
		return nil, errors.New("too many pending previews")
	}
	deadline := now.Add(120 * time.Second)
	preview := p.TuningPlan{Findings: findings(s, o.Mode, changes, note), ID: uuid.NewString(), Mode: o.Mode, ExpiresAt: deadline.Unix(), Changes: changes, Message: note}
	target := applied{Changes: changes}
	if o.Mode != "congestion" {
		target.Interface, target.MAC = s.Interface, s.MAC
	}
	if err := e.checkManaged(target); err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		e.plans[preview.ID] = pendingPlan{plan: preview, target: target, deadline: deadline}
	}
	return &preview, nil
}

func (e *engine) consumePlan(ctx context.Context, id string) (pendingPlan, error) {
	entry, found := e.plans[id]
	if !found || !e.now().Before(entry.deadline) {
		return pendingPlan{}, errors.New("preview expired")
	}
	delete(e.plans, id)
	s, err := e.target.inspect(ctx)
	if err != nil {
		return pendingPlan{}, err
	}
	a := entry.target
	if a.Interface != "" && (s.Interface != a.Interface || s.MAC != a.MAC) {
		return pendingPlan{}, errors.New("route changed since preview")
	}
	for _, c := range a.Changes {
		if value(s, c.Key) != c.Before {
			return pendingPlan{}, fmt.Errorf("%s changed since preview", c.Key)
		}
	}
	return entry, nil
}

func queueFiltersClear(ctx context.Context, iface, parent string) bool {
	args := []string{"-j", "filter", "show", "dev", iface}
	if parent == "root" || strings.HasPrefix(parent, ":") || strings.HasPrefix(parent, "0:") {
		args = append(args, "root")
	} else {
		args = append(args, "parent", parent)
	}
	b, err := tool(ctx, "tc", args...)
	var filters []json.RawMessage
	return err == nil && json.Unmarshal(b, &filters) == nil && filters != nil && len(filters) == 0
}

var releaseTag = regexp.MustCompile(`^v[0-9]+[.][0-9]+[.][0-9]+$`)

func (e *engine) requestUpgrade(version string) error {
	if _, err := os.Stat("/etc/systemd/system/orbishub-update.path"); err != nil {
		return errors.New("managed updates unavailable")
	}
	if !releaseTag.MatchString(version) || len(version) > 32 || e.state.Pending != nil {
		return errors.New("invalid release or pending recovery")
	}
	const temp = updateRequest + ".tmp"
	if err := os.WriteFile(temp, []byte(version+"\n"), 0600); err != nil {
		return err
	}
	return os.Rename(temp, updateRequest)
}

const updateRequest = "/var/lib/orbishub-tuning/update.request"

func upgradeInProgress() bool { _, err := os.Stat(updateRequest); return err == nil }
