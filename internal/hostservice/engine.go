package hostservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/version"
)

// Request is local to the restricted Unix socket. Only the Agent upgrade
// handler can supply a release, independently of WebSocket rule messages.
type Request struct {
	p.PortHopRequest
	Release string `json:"release,omitempty"`
}

type diskState struct {
	PortHops       []p.PortHopRule `json:"port_hops"`
	PortHopBackend string          `json:"port_hop_backend,omitempty"`
}

type engine struct {
	mu     sync.Mutex
	target portHopHost
	file   string
	state  diskState
}

func openEngine(target portHopHost, file string) (*engine, error) {
	e := &engine{target: target, file: file}
	raw, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return e, nil
	}
	if err != nil {
		return nil, err
	}
	// The old helper performs recovery on shutdown. Never consume a journal
	// still awaiting recovery, or apply its sysctls when booting the new one.
	var journal struct {
		diskState
		Pending *json.RawMessage
		Current *struct {
			RecoveryPending bool `json:"recovery_pending"`
		}
		Installed json.RawMessage
	}
	if err := json.Unmarshal(raw, &journal); err != nil {
		return nil, fmt.Errorf("read host journal: %w", err)
	}
	if journal.Pending != nil || journal.Current != nil && journal.Current.RecoveryPending {
		return nil, errors.New("unfinished host changes: restore the previous helper to finish recovery before migrating")
	}
	if journal.PortHopBackend != "" && journal.PortHopBackend != "iptables" && journal.PortHopBackend != "nftables" {
		return nil, errors.New("unknown port hopping backend")
	}
	rules, err := ValidatePortHopRules(journal.PortHops)
	if err != nil {
		return nil, err
	}
	e.state = diskState{PortHops: rules, PortHopBackend: journal.PortHopBackend}
	if journal.Installed != nil {
		var installed []struct{}
		if err := json.Unmarshal(journal.Installed, &installed); err != nil {
			return nil, fmt.Errorf("invalid host journal: %w", err)
		}
		// Preserve the original inode before atomically replacing the journal.
		// An interrupted migration may encounter its own backup on retry.
		backup := file + ".pre-1.6.9"
		if err := os.Link(file, backup); err != nil {
			a, errA := os.Stat(file)
			b, errB := os.Stat(backup)
			if errA != nil || errB != nil || !os.SameFile(a, b) {
				return nil, fmt.Errorf("back up old journal: %w", err)
			}
		}
		if err := e.save(e.state); err != nil {
			return nil, err
		}
	} else if journal.PortHops == nil {
		return nil, errors.New("unrecognized host journal")
	}
	return e, nil
}

func (e *engine) save(next diskState) error {
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	dir := filepath.Dir(e.file)
	f, err := os.CreateTemp(dir, ".rules-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), e.file)
	}
	if err == nil {
		// Rename committed the journal. Keep memory consistent even if directory fsync fails.
		e.state = next
		d, openErr := os.Open(dir)
		if openErr != nil {
			return openErr
		}
		if runtimeDirectorySync {
			err = d.Sync()
		}
		err = errors.Join(err, d.Close())
	}
	return err
}

func (e *engine) syncPortHops(ctx context.Context, raw []p.PortHopRule) error {
	rules, err := ValidatePortHopRules(raw)
	if err != nil {
		return err
	}
	ph := e.target
	// iptables can fail after partially replacing a chain. Reconcile the last
	// committed rules even if the original request has already timed out.
	rollback := func(err error) error {
		repair, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return errors.Join(err, ph.syncPortHops(repair, e.state.PortHops))
	}
	if err := ph.syncPortHops(ctx, rules); err != nil {
		return rollback(err)
	}
	next := e.state
	next.PortHops = rules
	next.PortHopBackend = ""
	if len(rules) > 0 {
		next.PortHopBackend = ph.portHopBackend()
	}
	if e.state.PortHopBackend == next.PortHopBackend && EqualPortHopRules(e.state.PortHops, rules) {
		return nil
	}
	if err := e.save(next); err != nil {
		// save updates e.state at rename, even if the final directory sync fails.
		// Restore the committed rules so an unrecorded install cannot outlive us.
		return rollback(err)
	}
	return nil
}

func (e *engine) restore(ctx context.Context) error {
	if len(e.state.PortHops) == 0 {
		return nil
	}
	return e.syncPortHops(ctx, e.state.PortHops)
}

var releaseTag = regexp.MustCompile(`^v[0-9]+[.][0-9]+[.][0-9]+$`)

func (e *engine) requestUpgrade(release string) error {
	if !releaseTag.MatchString(release) || len(release) > 32 {
		return errors.New("invalid release")
	}
	if _, err := os.Stat("/etc/systemd/system/orbishub-update.path"); err != nil {
		return errors.New("managed updates unavailable")
	}
	dir := filepath.Dir(e.file)
	if _, err := os.Stat(filepath.Join(dir, "migrating")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("host migration in progress")
	}
	if _, err := os.Stat(filepath.Join(dir, "managed-agent")); err != nil {
		return errors.New("unmanaged host")
	}
	request := filepath.Join(dir, "update.request")
	if err := os.WriteFile(request+".tmp", []byte(release+"\n"), 0600); err != nil {
		return err
	}
	return os.Rename(request+".tmp", request)
}

func (e *engine) run(ctx context.Context, req Request) p.PortHopReply {
	e.mu.Lock()
	defer e.mu.Unlock()
	if ctx.Err() != nil {
		return p.PortHopReply{Error: ctx.Err().Error()}
	}
	_, err := os.Stat(filepath.Join(filepath.Dir(e.file), "update.request"))
	updating := !errors.Is(err, os.ErrNotExist)
	var failure error
	switch {
	case req.Action == "status" && req.Release == "" && len(req.PortHops) == 0:
	case updating:
		failure = errors.New("upgrade in progress")
	case req.Action == "sync_port_hopping" && req.Release == "":
		failure = e.syncPortHops(ctx, req.PortHops)
	case req.Action == "upgrade" && len(req.PortHops) == 0:
		failure = e.requestUpgrade(req.Release)
	default:
		failure = errors.New("unsupported host operation")
	}
	if failure != nil {
		return p.PortHopReply{Error: failure.Error()}
	}
	return p.PortHopReply{OK: true, Status: p.PortHopStatus{
		Updating: updating, Writable: !updating, HelperVersion: version.Version,
		PortHops: e.state.PortHops, PortHopBackend: e.state.PortHopBackend,
	}}
}
