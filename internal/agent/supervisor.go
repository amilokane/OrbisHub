package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/orbishub/orbishub/internal/agent/drivers"
	p "github.com/orbishub/orbishub/internal/protocol"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type KernelDriver = drivers.KernelDriver
type ring struct {
	mu          sync.Mutex
	data        [500]string
	count, next int
}

func (r *ring) add(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data[r.next] = strings.TrimSuffix(line, "\r")
	r.next = (r.next + 1) % len(r.data)
	r.count = min(r.count+1, len(r.data))
}
func (r *ring) tail(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	n = max(0, min(n, r.count))
	a := make([]string, n)
	for i := range a {
		a[i] = r.data[(r.next-n+i+500)%500]
	}
	return a
}

// Count JSON escaping as well as the wire envelope and WriteJSON newline.
func logReply(id string, lines []string) (p.Envelope, error) {
	reply := p.LogsAckPayload{CommandAckPayload: p.CommandAckPayload{OK: true}, Truncated: true, Lines: []string{}}
	empty, err := p.NewEnvelope(p.LogsAck, id, reply)
	if err != nil {
		return p.Envelope{}, err
	}
	header, err := json.Marshal(empty)
	if err != nil {
		return p.Envelope{}, err
	}
	remaining := p.MaxAgentMessageBytes - len(header) - 1
	first := len(lines)
	for first > 0 {
		encoded, err := json.Marshal(lines[first-1])
		if err != nil {
			return p.Envelope{}, err
		}
		if len(encoded)+1 > remaining {
			break
		}
		remaining -= len(encoded) + 1
		first--
	}
	reply.Truncated = first > 0
	reply.Lines = lines[first:]
	return p.NewEnvelope(p.LogsAck, id, reply)
}

type lineWriter struct {
	r       *ring
	onLine  func(string)
	partial []byte
}

func (w *lineWriter) Write(data []byte) (int, error) {
	n := len(data)
	for len(data) > 0 {
		line, rest, ok := bytes.Cut(data, []byte{'\n'})
		w.partial = append(w.partial, line[:min(len(line), 8192-len(w.partial))]...)
		if !ok {
			break
		}
		text := string(w.partial)
		w.r.add(text)
		if w.onLine != nil {
			w.onLine(strings.TrimSuffix(text, "\r"))
		}
		w.partial = w.partial[:0]
		data = rest
	}
	return n, nil
}

type process struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

const maxRestartFailures = 5

type managed struct {
	opMu        sync.Mutex
	mu          sync.Mutex
	kind        string
	collector   TrafficCollector
	access      AccessLogCollector
	driver      KernelDriver
	dir, bin    string
	proc        *process
	retry       *time.Timer
	failures    int
	failureHash string
	logs        ring
	state       p.KernelRuntimeInfo
}
type MultiKernelSupervisor struct {
	clearPortHops func(context.Context) error
	kernels       map[string]*managed
	Observe       time.Duration
}

func NewMultiKernelSupervisor(root string, custom ...map[string]KernelDriver) *MultiKernelSupervisor {
	set := map[string]KernelDriver{"singbox": drivers.Singbox, "xray": drivers.Xray}
	if len(custom) > 0 {
		set = custom[0]
	}
	s := &MultiKernelSupervisor{kernels: map[string]*managed{}, Observe: 800 * time.Millisecond, clearPortHops: clearHostPortHops}
	for t, d := range set {
		dir, _ := filepath.Abs(filepath.Join(root, "kernels", t))
		k := &managed{kind: t, driver: d, dir: dir, bin: filepath.Join(dir, "bin", d.BinaryName())}
		s.kernels[t] = k
		if _, e := os.Stat(k.bin); e == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			k.state.Version, _ = d.Version(ctx, k.bin)
			cancel()
			k.state.Installed = true
			if _, e = os.Stat(k.config()); e == nil {
				k.mu.Lock()
				if e = k.startSavedConfig(); e != nil {
					k.state.LastError = e.Error()
				} else {
					hash, _ := os.ReadFile(filepath.Join(dir, "config.hash"))
					// Plain hashes from older agents predate local traffic API injection.
					// Request a fresh config when the renderer or installed kernel changes.
					if value, ok := strings.CutPrefix(string(hash), k.hashPrefix()); ok {
						k.state.ConfigHash = value
					}
				}
				k.mu.Unlock()
			}
		}
	}
	return s
}
func (k *managed) config() string     { return filepath.Join(k.dir, "config.json") }
func (k *managed) hashPrefix() string { return "metering-v3\n" + k.state.Version + "\n" }

// If the Agent exited between installing the binary and installing its config,
// reconcile the on-disk API with the actual binary before starting the kernel.
func (k *managed) startSavedConfig() error {
	if k.state.Version != "" {
		candidate, err := k.stageStatsMigration(k.state.Version)
		if err != nil {
			return err
		}
		if candidate != "" {
			defer os.Remove(candidate)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := k.driver.Validate(ctx, k.bin, candidate); err != nil {
				return err
			}
			if err := os.Rename(candidate, k.config()); err != nil {
				return err
			}
		}
	}
	return k.start()
}

func (k *managed) start() error {
	started := time.Now()
	cmd := exec.Command(k.bin, k.driver.RunArgs(k.config())...)
	cmd.Dir = k.dir
	if k.kind == "xray" {
		cmd.Env = append(os.Environ(),
			"XRAY_LOCATION_CERT="+k.dir,
			"XRAY_LOCATION_ASSET="+filepath.Dir(k.bin),
		)
	}
	setChildProcAttr(cmd)
	onLine := func(line string) { k.access.ObserveLine(k.kind, line) }
	stdout, stderr := &lineWriter{r: &k.logs, onLine: onLine}, &lineWriter{r: &k.logs, onLine: onLine}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if e := cmd.Start(); e != nil {
		return e
	}
	q := &process{cmd: cmd, done: make(chan struct{})}
	k.proc = q
	go func() {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); raw, _ := os.ReadFile(k.config()); k.collector.run(ctx, k.kind, k.bin, raw) }()
		q.err = cmd.Wait()
		cancel()
		<-done
		for _, w := range []*lineWriter{stdout, stderr} {
			if len(w.partial) > 0 {
				text := string(w.partial)
				w.r.add(text)
				if w.onLine != nil {
					w.onLine(strings.TrimSuffix(text, "\r"))
				}
			}
		}
		close(q.done)
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.proc == q {
			if time.Since(started) >= time.Minute {
				k.failures = 0
				k.failureHash = ""
			}
			if k.state.ConfigHash != "" {
				k.failureHash = k.state.ConfigHash
			}
			k.state.LastError = fmt.Sprintf("kernel exited: %v", q.err)
			k.scheduleRestart(q)
		}
	}()
	return nil
}

// Caller holds mu. A stop, config replacement, or explicit restart invalidates
// the process pointer before a scheduled retry can run.
func (k *managed) scheduleRestart(q *process) {
	if k.failures >= maxRestartFailures {
		k.state.LastError = fmt.Sprintf("kernel restart limit reached (%d crashes): %v", k.failures, q.err)
		return
	}
	delay := time.Second << k.failures
	k.failures++
	k.retry = time.AfterFunc(delay, func() {
		k.mu.Lock()
		defer k.mu.Unlock()
		if k.proc != q {
			return
		}
		k.retry = nil
		if err := k.start(); err != nil {
			k.state.LastError = err.Error()
			k.scheduleRestart(q)
		} else {
			k.state.LastError = ""
		}
	})
}
func (k *managed) stopProcessOnly() {
	if k.retry != nil {
		k.retry.Stop()
		k.retry = nil
	}
	if k.proc != nil {
		k.collector.sampleBeforeStop()
		stopProcess(k.proc.cmd.Process, k.proc.done)
		k.proc = nil
	}
}
func (k *managed) resetRestartBudget() {
	k.failures = 0
	k.failureHash = ""
}
func (k *managed) stop() {
	k.stopProcessOnly()
	k.resetRestartBudget()
}

// Pull counters while the stats endpoint is still reachable. Streaming
// collectors keep draining until the kernel exits.
func (c *TrafficCollector) sampleBeforeStop() {
	c.mu.Lock()
	poll := c.finalPoll
	c.mu.Unlock()
	if poll == nil {
		return
	}
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	done := make(chan struct{})
	select {
	case poll <- done:
	case <-deadline.C:
		return
	}
	select {
	case <-done:
	case <-deadline.C:
	}
}

func (s *MultiKernelSupervisor) Close() {
	for _, k := range s.kernels {
		k.mu.Lock()
		k.stop()
		k.mu.Unlock()
	}
}
func (s *MultiKernelSupervisor) DrainAccessLogs(maxItems int) []p.AccessLogEntry {
	if maxItems <= 0 {
		maxItems = maxAccessBatchItems
	}
	var out []p.AccessLogEntry
	for _, k := range s.kernels {
		remaining := maxItems - len(out)
		if remaining <= 0 {
			break
		}
		entries := k.access.Drain(remaining)
		if len(entries) > 0 {
			out = append(out, entries...)
		}
	}
	return out
}

func (s *MultiKernelSupervisor) Status() map[string]p.KernelRuntimeInfo {
	out := map[string]p.KernelRuntimeInfo{}
	for t, k := range s.kernels {
		k.mu.Lock()
		v := k.state
		if k.proc != nil {
			select {
			case <-k.proc.done:
				v.Status = "exited"
			default:
				v.Running = true
				v.Status = "running"
			}
		}
		out[t] = v
		k.mu.Unlock()
	}
	return out
}
func (k *managed) launch(ctx context.Context, window time.Duration) error {
	if e := k.start(); e != nil {
		return e
	}
	select {
	case <-k.proc.done:
		err := fmt.Errorf("kernel exited: %v: %s", k.proc.err, strings.Join(k.logs.tail(4), "\n"))
		k.stopProcessOnly()
		return err
	case <-ctx.Done():
		k.stopProcessOnly()
		return ctx.Err()
	case <-time.After(window):
		return nil
	}
}
func (s *MultiKernelSupervisor) ApplyConfig(ctx context.Context, v p.PushKernelConfigPayload) (err error) {
	k := s.kernels[v.KernelType]
	if k == nil {
		return errors.New("unknown kernel")
	}
	k.opMu.Lock()
	defer k.opMu.Unlock()
	k.mu.Lock()
	sameHash := v.ConfigHash != "" && k.state.ConfigHash == v.ConfigHash
	if k.proc != nil && sameHash {
		select {
		case <-k.proc.done:
		default:
			k.mu.Unlock()
			return nil
		}
	}
	if sameHash && k.failureHash == v.ConfigHash {
		if k.failures >= maxRestartFailures {
			msg := fmt.Errorf("restart limit reached (%d crashes) for unchanged config; update config or manually restart kernel", k.failures)
			k.state.LastError = msg.Error()
			k.mu.Unlock()
			return msg
		}
		if k.retry != nil {
			msg := fmt.Errorf("kernel crash backoff in progress (attempt %d/%d)", k.failures, maxRestartFailures)
			k.mu.Unlock()
			return msg
		}
	}
	version := k.state.Version
	k.mu.Unlock()
	setLastError := func(e error) {
		k.mu.Lock()
		if e != nil {
			k.state.LastError = e.Error()
		} else {
			k.state.LastError = ""
		}
		k.mu.Unlock()
	}
	defer func() { setLastError(err) }()
	if err = os.MkdirAll(k.dir, 0700); err != nil {
		return
	}
	stage, err := os.MkdirTemp(k.dir, "stage-")
	if err != nil {
		return
	}
	defer os.RemoveAll(stage)
	certs := filepath.Join(stage, "certs")
	if err = os.Mkdir(certs, 0700); err != nil {
		return
	}
	for _, f := range v.Certificates {
		base := filepath.Join(certs, fmt.Sprint(f.ID))
		if err = os.WriteFile(base+".crt", []byte(f.CertPEM), 0600); err != nil {
			return
		}
		if err = os.WriteFile(base+".key", []byte(f.KeyPEM), 0600); err != nil {
			return
		}
	}
	tmp := filepath.Join(stage, "config.tmp.json")
	local, err := inject(v.KernelType, v.Config, version, v.StatsUserIDs)
	if err != nil {
		return err
	}
	preflightCfg := local
	liveCfg := local
	if v.KernelType == "xray" {
		// Resolve relative "certs/<id>.{crt,key}" to absolute paths in both
		// preflight stage dir and live kernel dir so Xray loads TLS material
		// reliably across Windows, Linux, and custom data directories (R8).
		preflightCfg = resolveXrayCertPaths(local, stage)
		liveCfg = resolveXrayCertPaths(local, k.dir)
	}
	if err = os.WriteFile(tmp, preflightCfg, 0600); err != nil {
		return
	}
	preflight, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err = k.driver.Validate(preflight, k.bin, tmp); err != nil {
		return
	}
	if v.KernelType == "xray" && !bytes.Equal(liveCfg, preflightCfg) {
		if err = os.WriteFile(tmp, liveCfg, 0600); err != nil {
			return
		}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	bak := filepath.Join(k.dir, "config.bak.json")
	cfg := k.config()
	had := true
	if b, e := os.ReadFile(cfg); e == nil {
		if err = os.WriteFile(bak, b, 0600); err != nil {
			return
		}
	} else if !os.IsNotExist(e) {
		return e
	} else {
		had = false
	}
	live := filepath.Join(k.dir, "certs")
	old := filepath.Join(stage, "old-certs")
	if sameHash {
		if k.failureHash == v.ConfigHash {
			if k.failures >= maxRestartFailures {
				return fmt.Errorf("restart limit reached (%d crashes) for unchanged config; update config or manually restart kernel", k.failures)
			}
			if k.retry != nil {
				return fmt.Errorf("kernel crash backoff in progress (attempt %d/%d)", k.failures, maxRestartFailures)
			}
		}
		// Keep crash budget across Hub-driven re-pushes of the exact same config.
		k.stopProcessOnly()
		k.failureHash = v.ConfigHash
		k.failures++
	} else {
		k.stop()
	}
	saved := false
	swapped := false
	changed := false
	defer func() {
		if err == nil {
			return
		}
		k.stopProcessOnly()
		var rb error
		if changed {
			if had {
				rb = os.Rename(bak, cfg)
			} else {
				rb = os.Remove(cfg)
			}
		}
		if swapped {
			rb = errors.Join(rb, os.RemoveAll(live))
		}
		if saved {
			rb = errors.Join(rb, os.Rename(old, live))
		}
		if had && rb == nil && !sameHash {
			rb = k.start()
		}
		err = errors.Join(err, rb)
	}()
	if e := os.Rename(live, old); e == nil {
		saved = true
	} else if !os.IsNotExist(e) {
		return e
	}
	if err = os.Rename(certs, live); err != nil {
		return
	}
	swapped = true
	if err = os.Rename(tmp, cfg); err != nil {
		return
	}
	changed = true
	if err = k.launch(ctx, s.Observe); err != nil {
		return
	}
	hash := filepath.Join(stage, "hash")
	if err = os.WriteFile(hash, []byte(k.hashPrefix()+v.ConfigHash), 0600); err != nil {
		return
	}
	if err = os.Rename(hash, filepath.Join(k.dir, "config.hash")); err != nil {
		return
	}
	_ = os.Remove(bak)
	k.state.ConfigHash = v.ConfigHash
	return nil
}
func (s *MultiKernelSupervisor) Handle(ctx context.Context, env p.Envelope) (p.Envelope, error) {
	if env.Type == p.PortHopping {
		reply := handlePortHops(ctx, env.Payload)
		return p.NewEnvelope(p.PortHoppingAck, env.RequestID, reply)
	}
	if env.Type == p.StopNode {
		var err error
		for _, k := range s.kernels {
			k.opMu.Lock()
			k.mu.Lock()
			k.stop()
			// No saved config means a subsequent Agent process or binary upgrade
			// cannot resurrect the disabled node before Hub re-enables it.
			for _, file := range []string{k.config(), filepath.Join(k.dir, "config.hash"), filepath.Join(k.dir, "config.bak.json")} {
				if e := os.Remove(file); e != nil && !errors.Is(e, os.ErrNotExist) {
					err = errors.Join(err, e)
				}
			}
			k.state.ConfigHash = ""
			k.mu.Unlock()
			k.opMu.Unlock()
		}
		if s.clearPortHops != nil {
			err = errors.Join(err, s.clearPortHops(ctx))
		}
		if err != nil {
			return p.Envelope{}, err
		}
		return p.NewEnvelope(p.CommandAck, env.RequestID, p.CommandAckPayload{OK: true})
	}
	if env.Type == p.KickUser {
		var v p.KickUserPayload
		if e := json.Unmarshal(env.Payload, &v); e != nil {
			return p.Envelope{}, e
		}
		k := s.kernels["singbox"]
		if k == nil {
			return p.Envelope{}, errors.New("connection kick requires sing-box")
		}
		if e := k.collector.KickUser(ctx, v); e != nil {
			return p.Envelope{}, e
		}
		return p.NewEnvelope(p.CommandAck, env.RequestID, p.CommandAckPayload{OK: true})
	}
	var key p.RestartKernelPayload
	if err := json.Unmarshal(env.Payload, &key); err != nil {
		return p.Envelope{}, err
	}
	k := s.kernels[key.KernelType]
	if k == nil {
		return p.Envelope{}, errors.New("unknown kernel")
	}
	var err error
	var ack p.CommandAckPayload
	switch env.Type {
	case p.PushKernelConfig:
		var v p.PushKernelConfigPayload
		if err = json.Unmarshal(env.Payload, &v); err == nil {
			err = s.ApplyConfig(ctx, v)
		}
		ack.OK = err == nil
		if err != nil {
			ack.Error = err.Error()
		}
		return p.NewEnvelope(p.ConfigAck, env.RequestID, p.ConfigAckPayload{CommandAckPayload: ack, ConfigHash: v.ConfigHash})
	case p.FetchLogs:
		var v p.FetchLogsPayload
		if err = json.Unmarshal(env.Payload, &v); err != nil {
			return p.Envelope{}, err
		}
		return logReply(env.RequestID, k.logs.tail(v.Lines))
	case p.RestartKernel:
		k.opMu.Lock()
		k.mu.Lock()
		k.stop()
		err = k.launch(ctx, s.Observe)
		if err != nil {
			k.state.LastError = err.Error()
		} else {
			k.state.LastError = ""
		}
		k.mu.Unlock()
		k.opMu.Unlock()
	case p.InstallKernel:
		var v p.InstallKernelPayload
		if err = json.Unmarshal(env.Payload, &v); err == nil {
			err = s.InstallKernel(ctx, v)
		}
	default:
		err = errors.New("unsupported command")
	}
	ack.OK = err == nil
	if err != nil {
		ack.Error = err.Error()
	}
	if env.Type == p.InstallKernel {
		st := s.Status()[key.KernelType]
		st.LastError = ack.Error
		return p.NewEnvelope(p.CommandAck, env.RequestID, p.InstallAckPayload{CommandAckPayload: ack, Runtime: st})
	}
	return p.NewEnvelope(p.CommandAck, env.RequestID, ack)
}

// resolveXrayCertPaths rewrites relative "certs/<id>.{crt,key}" references inside
// Xray inbound tlsSettings to absolute paths rooted at baseDir so Xray loads TLS
// material reliably across Windows, Linux, and custom data directories (R8).
func resolveXrayCertPaths(raw []byte, baseDir string) []byte {
	var cfg map[string]any
	if json.Unmarshal(raw, &cfg) != nil || cfg == nil {
		return raw
	}
	inbounds, ok := cfg["inbounds"].([]any)
	if !ok {
		return raw
	}
	changed := false
	rewritePath := func(m map[string]any, key string) {
		val, ok := m[key].(string)
		if !ok || val == "" || filepath.IsAbs(val) {
			return
		}
		clean := filepath.Clean(val)
		if strings.HasPrefix(clean, "certs"+string(filepath.Separator)) || strings.HasPrefix(val, "certs/") {
			m[key] = filepath.Join(baseDir, clean)
			changed = true
		}
	}
	for _, item := range inbounds {
		inb, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ss, ok := inb["streamSettings"].(map[string]any)
		if !ok {
			continue
		}
		tlsCfg, ok := ss["tlsSettings"].(map[string]any)
		if !ok {
			continue
		}
		certs, ok := tlsCfg["certificates"].([]any)
		if !ok {
			continue
		}
		for _, ci := range certs {
			cm, ok := ci.(map[string]any)
			if !ok {
				continue
			}
			rewritePath(cm, "certificateFile")
			rewritePath(cm, "keyFile")
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		return raw
	}
	return out
}
