package tuning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/version"
)

const confirmationWindow = 90 * time.Second

// The helper replays only its own confirmed settings when its system service starts.
type applied struct {
	Interface, MAC string
	Changes        []p.TuningChange
}
type pending struct {
	Operation applied
	// Attempted is saved before each kernel write, so a crash between the
	// syscall and its readback can safely restore the affected prefix. Older
	// journals omit this field and conservatively restore the whole batch.
	Attempted *int
	// Restore means the administrator is undoing the last confirmed operation.
	Restore  bool
	Deadline int64
}
type diskState struct {
	Current        *p.TuningOperation
	Pending        *pending
	Installed      []applied
	Previous       []p.TuningOperation
	PortHops       []p.PortHopRule `json:"port_hops,omitempty"`
	PortHopBackend string          `json:"port_hop_backend,omitempty"`
}
type host interface {
	inspect(context.Context) (profile, error)
	set(context.Context, profile, string, string) error
}
type engine struct {
	mu               sync.Mutex
	target           host
	file             string
	now              func() time.Time
	state            diskState
	leaseDeadline    time.Time
	recoveryFailures int
	nextRecoveryAt   time.Time
}

func openEngine(h host, file string) (*engine, error) {
	e := &engine{target: h, file: file, now: time.Now}
	b, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(b, &e.state)
		if err == nil {
			if pen := e.state.Pending; pen != nil && (e.state.Current == nil || pen.Deadline <= 0 ||
				len(pen.Operation.Changes) == 0 || pen.Restore && len(e.state.Installed) == 0 ||
				pen.Attempted != nil && (*pen.Attempted < 0 || *pen.Attempted > len(pen.Operation.Changes))) {
				err = errors.New("invalid pending tuning journal")
			}
		}
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return e, err
}
func (e *engine) save(next diskState) error {
	b, err := json.Marshal(next)
	if err != nil {
		return err
	}
	dir := filepath.Dir(e.file)
	f, err := os.CreateTemp(dir, ".tuning-")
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
func value(s profile, key string) string {
	if v, ok := s.Buffers[key]; ok {
		return v
	}
	switch key {
	case congestion:
		return s.Congestion
	case defaultQueue:
		return s.DefaultQdisc
	case activeQueue:
		return s.ActiveQdisc
	}
	return ""
}
func (e *engine) change(ctx context.Context, a applied, reverse bool) error {
	changes := slices.Clone(a.Changes)
	if reverse {
		slices.Reverse(changes)
	}
	var result error
	for _, change := range changes {
		old, next := change.Before, change.After
		if reverse {
			old, next = next, old
		}
		err := e.changeOne(ctx, a, change.Key, old, next)
		if err != nil {
			result = errors.Join(result, err)
			if !reverse {
				break
			}
		}
	}
	return result
}
func (e *engine) changeOne(ctx context.Context, a applied, key, old, next string) error {
	return e.applyOne(ctx, a, key, old, next, nil)
}
func (e *engine) applyOne(ctx context.Context, a applied, key, old, next string, beforeWrite func() error) error {
	s, err := e.readSetting(ctx, a.Interface, key)
	if err != nil {
		return err
	}
	if key == activeQueue && (a.Interface != s.Interface || a.MAC != s.MAC) {
		return errors.New("route interface changed; existing qdisc preserved")
	}
	got := value(s, key)
	if got == next && beforeWrite == nil {
		return nil
	}
	if got != old {
		return fmt.Errorf("%s changed externally; preserving %q", key, got)
	}
	if key == activeQueue && next == "fq" && !s.SimpleQueue {
		return errors.New("existing qdisc is no longer replaceable")
	}
	if beforeWrite != nil {
		if err = beforeWrite(); err != nil {
			return err
		}
	}
	if err = e.target.set(ctx, s, key, next); err != nil {
		return err
	}
	return e.verify(ctx, a, key, next)
}
func (e *engine) readSetting(ctx context.Context, iface, key string) (profile, error) {
	if h, ok := e.target.(linuxHost); ok {
		return h.inspectChange(ctx, iface, key)
	}
	return e.target.inspect(ctx)
}
func (e *engine) verify(ctx context.Context, a applied, key, want string) error {
	s, err := e.readSetting(ctx, a.Interface, key)
	if err != nil {
		return err
	}
	if key == activeQueue && (a.Interface != s.Interface || a.MAC != s.MAC) {
		return errors.New("route interface changed")
	}
	if got := value(s, key); got != want {
		return fmt.Errorf("%s readback: expected %q, got %q", key, want, got)
	}
	return nil
}
func (e *engine) status(ctx context.Context) p.TuningStatus {
	s, err := e.target.inspect(ctx)
	st := p.TuningStatus{
		Supported:     true,
		Writable:      err == nil,
		HelperVersion: version.Version,
		Snapshot:      &s.TuningSnapshot,
		Current:       e.state.Current,
		CanRollback:   len(e.state.Installed) > 0 && e.state.Pending == nil,
		PortHops:      slices.Clone(e.state.PortHops),
	}
	if ph, ok := e.target.(portHopHost); ok {
		st.PortHopBackend = ph.portHopBackend()
	}
	if err != nil {
		st.Reason = err.Error()
	}
	return st
}
func validID(id string) bool {
	if len(id) == 0 || len(id) > 96 {
		return false
	}
	for _, ch := range id {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_') {
			return false
		}
	}
	return true
}
func (e *engine) run(ctx context.Context, req p.TuningRequest) p.TuningReply {
	e.mu.Lock()
	defer e.mu.Unlock()
	var err error
	if req.Action != "status" && req.Action != "sync_port_hopping" && !validID(req.OperationID) {
		err = errors.New("invalid tuning operation ID")
	} else {
		switch req.Action {
		case "status":
		case "sync_port_hopping":
			err = e.syncPortHops(ctx, req.PortHops)
		case "apply", "rollback":
			err = e.begin(ctx, req)
		case "confirm":
			err = e.confirm(ctx, req.OperationID)
		case "cancel":
			err = e.cancel(ctx, req.OperationID)
		default:
			err = errors.New("unsupported tuning action")
		}
	}
	reply := p.TuningReply{OK: err == nil, Status: e.status(ctx)}
	if err != nil {
		reply.Error = err.Error()
	}
	return reply
}

func (e *engine) syncPortHops(ctx context.Context, raw []p.PortHopRule) error {
	rules, err := ValidatePortHopRules(raw)
	if err != nil {
		return err
	}
	ph, ok := e.target.(portHopHost)
	if !ok {
		return errors.New("host does not support port hopping")
	}
	if err := ph.syncPortHops(ctx, rules); err != nil {
		return err
	}
	next := e.state
	next.PortHops = rules
	next.PortHopBackend = ""
	if len(rules) > 0 {
		next.PortHopBackend = ph.portHopBackend()
	}
	if err := e.save(next); err != nil {
		// save updates e.state at rename, even if the final directory sync fails.
		// Restore the committed rules so an unrecorded install cannot outlive us.
		return errors.Join(err, ph.syncPortHops(ctx, e.state.PortHops))
	}
	return nil
}
func (e *engine) begin(ctx context.Context, req p.TuningRequest) error {
	state := e.state
	if op := state.Current; op != nil && op.ID == req.OperationID {
		if op.Action == req.Action {
			return nil
		}
		return errors.New("operation ID already used")
	}
	for _, old := range state.Previous {
		if old.ID == req.OperationID {
			return errors.New("operation already finished")
		}
	}
	if state.Pending != nil {
		return errors.New("a tuning change is in progress")
	}
	if state.Current != nil {
		ops := append(slices.Clone(state.Previous), *state.Current)
		state.Previous = ops[max(0, len(ops)-64):]
	}
	var a applied
	var note string
	var err error
	if req.Action == "rollback" {
		if len(state.Installed) == 0 {
			return errors.New("no confirmed snapshot to restore")
		}
		a = state.Installed[len(state.Installed)-1]
		a.Changes = slices.Clone(a.Changes)
		slices.Reverse(a.Changes)
		for i := range a.Changes {
			c := &a.Changes[i]
			c.Before, c.After = c.After, c.Before
		}
		note = "Restoring saved host settings."
	} else {
		s, err := e.target.inspect(ctx)
		if err != nil {
			return err
		}
		if _, live := e.target.(linuxHost); live {
			s.Sample, _ = observeDelivery(ctx, s.Interface)
		}
		a.Interface, a.MAC = s.Interface, s.MAC
		a.Changes, note = plan(s)
	}
	now := e.now()
	op := p.TuningOperation{ID: req.OperationID, Action: req.Action, State: "running", Changes: a.Changes, StartedAt: now.Unix(), Message: note}
	state.Current = &op
	if len(a.Changes) == 0 {
		op.State = "unchanged"
		op.FinishedAt = now.Unix()
		return e.save(state)
	}
	e.leaseDeadline = now.Add(confirmationWindow)
	state.Pending = &pending{Operation: a, Restore: req.Action == "rollback", Deadline: e.leaseDeadline.Unix()}
	if !state.Pending.Restore {
		state.Pending.Attempted = new(int)
	}
	if err = e.save(state); err != nil {
		return err
	}
	if state.Pending.Restore {
		err = e.change(ctx, a, false)
	} else {
		for i, c := range a.Changes {
			next := e.state
			pen := *next.Pending
			if err = e.applyOne(ctx, a, c.Key, c.Before, c.After, func() error {
				processed := i + 1
				pen.Attempted = &processed
				next.Pending = &pen
				return e.save(next)
			}); err != nil {
				break
			}
		}
	}
	if err != nil {
		if state.Pending.Restore {
			return e.recoveryError(err)
		}
		rbErr := e.undo(context.Background(), "failed", err.Error())
		return errors.Join(err, rbErr)
	}
	if req.Action == "rollback" {
		// Rollback is itself recovery to a known-good state. Finish locally even if
		// the Hub disappears before it receives our reply.
		return e.finish("rolled_back", "Restored and verified the previous host settings.")
	}
	return e.finishProvisional(note)
}
func (e *engine) finishProvisional(note string) error {
	next := e.state
	op := *next.Current
	op.State = "awaiting_confirm"
	op.Message = note
	next.Current = &op
	return e.save(next)
}
func (e *engine) finish(state, msg string) error {
	next := e.state
	if state == "applied" {
		next.Installed = append(slices.Clone(next.Installed), next.Pending.Operation)
	}
	if state == "rolled_back" && next.Pending.Restore {
		next.Installed = next.Installed[:len(next.Installed)-1]
	}
	op := *next.Current
	op.State = state
	op.Message = msg
	op.FinishedAt = e.now().Unix()
	next.Current = &op
	next.Pending = nil
	return e.save(next)
}
func (e *engine) confirm(ctx context.Context, id string) error {
	op := e.state.Current
	if op == nil || op.ID != id {
		return errors.New("unknown tuning operation")
	}
	if op.State == "applied" {
		return nil
	}
	pen := e.state.Pending
	if pen == nil || op.State != "awaiting_confirm" {
		return errors.New("no matching provisional change")
	}
	if e.expired(pen) {
		return errors.Join(errors.New("confirmation expired"), e.undo(ctx, "rolled_back", "Hub confirmation timed out; previous settings restored."))
	}
	for _, c := range pen.Operation.Changes {
		if err := e.verify(ctx, pen.Operation, c.Key, c.After); err != nil {
			return errors.Join(err, e.undo(ctx, "failed", err.Error()))
		}
	}
	if e.expired(pen) {
		return errors.Join(errors.New("confirmation expired"), e.undo(ctx, "rolled_back", "Hub confirmation timed out; previous settings restored."))
	}
	return e.finish("applied", "Verified and saved. "+op.Message)
}
func (e *engine) cancel(ctx context.Context, id string) error {
	op := e.state.Current
	if op == nil || op.ID != id {
		return errors.New("unknown tuning operation")
	}
	if op.State == "cancelled" {
		return nil
	}
	if e.state.Pending == nil {
		return errors.New("tuning operation is already finished")
	}
	return e.undo(ctx, "cancelled", "Cancelled and restored the previous settings.")
}
func (e *engine) undo(ctx context.Context, state, msg string) error {
	pen := e.state.Pending
	if pen == nil {
		return nil
	}
	if pen.Restore {
		// A manual rollback interrupted by a crash must continue moving towards its target.
		if err := e.change(ctx, pen.Operation, false); err != nil {
			return e.recoveryError(err)
		}
		return e.finish("rolled_back", "Restored and verified the previous settings.")
	}
	a := pen.Operation
	if pen.Attempted != nil {
		a.Changes = a.Changes[:*pen.Attempted]
	}
	if err := e.change(ctx, a, true); err != nil {
		return e.recoveryError(err)
	}
	return e.finish(state, msg)
}
func (e *engine) recoveryError(err error) error {
	msg := "Recovery pending: " + err.Error()
	if op := e.state.Current; op.Message != msg {
		next := e.state
		changed := *op
		changed.State = "failed"
		changed.Message = msg
		next.Current = &changed
		if saveErr := e.save(next); saveErr != nil {
			return errors.Join(err, saveErr)
		}
	}
	return err
}
func (e *engine) expired(pen *pending) bool {
	// In a live helper, Go's monotonic time keeps NTP clock corrections from
	// extending the lease. A restarted helper always rolls back immediately.
	if !e.leaseDeadline.IsZero() {
		return !e.now().Before(e.leaseDeadline)
	}
	return e.now().Unix() >= pen.Deadline
}
func (e *engine) watchdog(ctx context.Context, restarted bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	pen := e.state.Pending
	if pen == nil {
		return nil
	}
	inRecovery := e.state.Current != nil && strings.HasPrefix(e.state.Current.Message, "Recovery pending:")
	if !restarted && !e.expired(pen) && !inRecovery {
		return nil
	}
	if !restarted && inRecovery {
		if e.recoveryFailures >= 10 {
			return nil
		}
		if !e.nextRecoveryAt.IsZero() && e.now().Before(e.nextRecoveryAt) {
			return nil
		}
	}
	if err := e.undo(ctx, "rolled_back", "Lost Hub confirmation; restored previous host settings."); err != nil {
		e.recoveryFailures++
		delay := min(time.Second<<min(e.recoveryFailures, 6), 60*time.Second)
		e.nextRecoveryAt = e.now().Add(delay)
		return err
	}
	e.recoveryFailures = 0
	e.nextRecoveryAt = time.Time{}
	return nil
}

func collapseInstalled(batches []applied) applied {
	var out applied
	indexByKey := make(map[string]int)
	for _, a := range batches {
		if a.Interface != "" {
			if out.Interface == "" {
				out.Interface, out.MAC = a.Interface, a.MAC
			}
		}
		for _, c := range a.Changes {
			if c.Key == activeQueue && a.Interface != "" {
				out.Interface, out.MAC = a.Interface, a.MAC
			}
			if idx, ok := indexByKey[c.Key]; ok {
				out.Changes[idx].After = c.After
			} else {
				indexByKey[c.Key] = len(out.Changes)
				out.Changes = append(out.Changes, c)
			}
		}
	}
	filtered := out.Changes[:0]
	for _, c := range out.Changes {
		if c.Before != c.After {
			filtered = append(filtered, c)
		}
	}
	out.Changes = filtered
	return out
}

// Reapply committed settings once after reboot. Runtime restarts should not
// overwrite settings changed by a different administrator on the same boot.
func (e *engine) boot(ctx context.Context, bootID string) error {
	if err := e.watchdog(ctx, true); err != nil {
		return err
	}
	if bootID == "" {
		return errors.New("cannot read Linux boot ID")
	}
	file := filepath.Join(filepath.Dir(e.file), "boot-id")
	old, err := os.ReadFile(file)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if string(old) == bootID {
		return nil
	}
	if len(e.state.Installed) > 0 {
		effective := collapseInstalled(e.state.Installed)
		if len(effective.Changes) > 0 {
			if err = e.change(ctx, effective, false); err != nil {
				return err
			}
		}
	}
	if len(e.state.PortHops) > 0 {
		if err = e.syncPortHops(ctx, e.state.PortHops); err != nil {
			return err
		}
	}
	return os.WriteFile(file, []byte(bootID), 0600)
}
