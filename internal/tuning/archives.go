package tuning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	p "github.com/orbishub/orbishub/internal/protocol"
)

type archiveEntry struct {
	Info           p.TuningArchive
	Interface, MAC string
	Values         map[string]string
	Managed        []p.TuningChange
}

func (e *engine) editArchive(ctx context.Context, id string, change *p.ArchiveEdit) error {
	if change == nil || e.state.Pending != nil {
		return errors.New("archive unavailable during tuning")
	}
	name := strings.TrimSpace(change.Name)
	if len(name) > 128 || utf8.RuneCountInString(name) > 48 || (change.Name != "" && name == "") {
		return errors.New("invalid archive name")
	}
	next := e.state
	next.Archives = slices.Clone(next.Archives)
	for i, a := range next.Archives {
		if a.Info.ID == change.ID {
			if name == "" {
				next.Archives = slices.Delete(next.Archives, i, i+1)
			} else {
				next.Archives[i].Info.Name = name
			}
			e.plans = nil
			return e.save(next)
		}
		if a.Info.ID == id {
			return nil
		}
	}
	if change.ID != "" || name == "" || len(next.Archives) >= 24 {
		return errors.New("archive missing or limit reached (24)")
	}
	s, err := e.target.inspect(ctx)
	if err != nil {
		return err
	}
	values := map[string]string{congestion: s.Congestion}
	for key, v := range s.Buffers {
		values[key] = v
	}
	if s.DefaultQdisc != "" {
		values[defaultQueue] = s.DefaultQdisc
	}
	for key, q := range s.Queues {
		values[key] = q.value
	}
	next.Archives = append(next.Archives, archiveEntry{Info: p.TuningArchive{ID: id, Name: name, CreatedAt: e.now().Unix()}, Interface: s.Interface, MAC: s.MAC, Values: values, Managed: collapseInstalled(e.state.Installed).Changes})
	return e.save(next)
}

func (e *engine) archiveChanges(s profile, id string) ([]p.TuningChange, error) {
	var selected *archiveEntry
	if id != "original" {
		for i := range e.state.Archives {
			if e.state.Archives[i].Info.ID == id {
				selected = &e.state.Archives[i]
				break
			}
		}
		if selected == nil {
			return nil, errors.New("archive missing")
		}
		if selected.Interface != s.Interface || selected.MAC != s.MAC {
			return nil, errors.New("archive interface changed")
		}
	}
	// Only restore settings managed here or recorded as managed in the snapshot.
	effective := map[string]p.TuningChange{}
	var order []string
	for _, batch := range e.state.Installed {
		for _, c := range batch.Changes {
			if queueKey(c.Key) && (s.Interface != batch.Interface || s.MAC != batch.MAC) {
				return nil, errors.New("queue interface changed")
			}
			if old, ok := effective[c.Key]; ok {
				c.Before = old.Before
			} else {
				order = append(order, c.Key)
			}
			effective[c.Key] = c
		}
	}
	if selected != nil {
		for _, c := range selected.Managed {
			if _, ok := effective[c.Key]; !ok {
				c.After = c.Before
				effective[c.Key] = c
				order = append(order, c.Key)
			}
		}
	}
	var changes []p.TuningChange
	slices.Reverse(order)
	for _, key := range order {
		item := effective[key]
		if value(s, key) != item.After {
			return nil, fmt.Errorf("%s changed externally", key)
		}
		target := item.Before
		if selected != nil {
			if selected.Values[key] == "" {
				return nil, fmt.Errorf("%s was unavailable in this archive", key)
			}
			target = selected.Values[key]
		}
		if item.After != target {
			changes = append(changes, p.TuningChange{Key: key, Before: item.After, After: target})
		}
	}
	// When recreating a smart profile, set its explicit root before changing
	// the kernel default. Rollback must undo these steps in reverse order.
	if selected != nil && selected.Values[activeQueue] != effective[activeQueue].Before {
		slices.SortStableFunc(changes, func(a, b p.TuningChange) int {
			if a.Key == b.Key {
				return 0
			}
			if a.Key == defaultQueue {
				return 1
			}
			if b.Key == defaultQueue {
				return -1
			}
			return 0
		})
	}
	return changes, nil
}

func (e *engine) checkManaged(a applied) error {
	changesQueue := slices.ContainsFunc(a.Changes, func(c p.TuningChange) bool { return queueKey(c.Key) })
	latest := map[string]string{}
	for _, batch := range e.state.Installed {
		for _, c := range batch.Changes {
			if changesQueue && queueKey(c.Key) && (a.Interface != batch.Interface || a.MAC != batch.MAC) {
				return errors.New("managed interface changed")
			}
			latest[c.Key] = c.After
		}
	}
	for _, c := range a.Changes {
		if v, ok := latest[c.Key]; ok && v != c.Before {
			return fmt.Errorf("%s changed externally", c.Key)
		}
	}
	return nil
}

func (e *engine) ownsQueue(s profile, key, got string) bool {
	matches := func(a applied) bool {
		if a.Interface != s.Interface || a.MAC != s.MAC {
			return false
		}
		for _, c := range a.Changes {
			if c.Key == key && (c.After == got || c.Before == got) {
				return true
			}
		}
		return false
	}
	if pen := e.state.Pending; pen != nil && matches(pen.Operation) {
		if pen.Restore || pen.Attempted == nil {
			return true
		}
		for _, change := range pen.Operation.Changes[:*pen.Attempted] {
			if change.Key == key && change.After == got {
				return true
			}
		}
	}
	for _, a := range e.state.Installed {
		if matches(a) {
			return true
		}
	}
	return false
}
