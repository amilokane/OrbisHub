package tuning

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

const congestion = "net.ipv4.tcp_congestion_control"
const defaultQueue = "net.core.default_qdisc"
const activeQueue = "interface.qdisc"

var sysFiles = map[string]string{
	congestion:   "/proc/sys/net/ipv4/tcp_congestion_control",
	defaultQueue: "/proc/sys/net/core/default_qdisc",
}

type profile struct {
	Queues map[string]queueState
	p.TuningSnapshot
	Buffers     map[string]string
	Sample      deliverySample
	MAC         string
	SimpleQueue bool
	QueueError  string
	OwnedQueue  bool
}

// Inspect is available to the unprivileged agent even without the optional helper.
func Inspect(ctx context.Context) p.TuningStatus {
	if runtime.GOOS != "linux" {
		return p.TuningStatus{Reason: "Linux hosts only"}
	}
	s, err := (linuxHost{}).inspect(ctx)
	if err != nil {
		return p.TuningStatus{Supported: true, Snapshot: &s.TuningSnapshot, Reason: err.Error()}
	}
	sampleTCP(ctx, &s)
	return p.TuningStatus{Supported: true, Snapshot: &s.TuningSnapshot, Reason: "Host tuning helper is not connected"}
}

type linuxHost struct{}

func readText(path string) (string, error) {
	b, err := os.ReadFile(path)
	return strings.Join(strings.Fields(string(b)), " "), err
}
func (linuxHost) inspect(ctx context.Context) (profile, error) {
	var s profile
	s.Buffers = readBuffers()
	readNetworkStats(&s)
	var err error
	s.Kernel, _ = readText("/proc/sys/kernel/osrelease")
	if data, e := os.ReadFile("/proc/meminfo"); e == nil {
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) == 3 && f[0] == "MemTotal:" {
				v, e := strconv.ParseUint(f[1], 10, 64)
				if e == nil {
					s.MemoryBytes = v * 1024
				}
				break
			}
		}
	}
	s.Congestion, err = readText(sysFiles[congestion])
	if err != nil {
		return s, err
	}
	s.DefaultQdisc, _ = readText(sysFiles[defaultQueue])
	s.Parameters = s.Buffers
	if v, er := readText("/sys/module/tcp_bbr/version"); er == nil && (v == "1" || v == "2" || v == "3") {
		s.BBRVersion = v
	}
	algorithms, err := readText("/proc/sys/net/ipv4/tcp_available_congestion_control")
	if err != nil {
		return s, err
	}
	s.Available = strings.Fields(algorithms)
	if !slices.Contains(s.Available, "bbr") && filepath.Base(s.Kernel) == s.Kernel {
		// A read-only existence check; the kernel may autoload this module when
		// the administrator explicitly applies tcp_congestion_control=bbr.
		modules, _ := filepath.Glob(filepath.Join("/lib/modules", s.Kernel, "kernel/net/ipv4/tcp_bbr.ko*"))
		s.BBRModule = len(modules) > 0
	}
	// Ask the kernel's route lookup which interface would carry a public packet.
	// A route lookup performs no traffic probe; IPv6-only machines use the fallback.
	var routeError error
	for _, destination := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		b, e := tool(ctx, "ip", "-j", "route", "get", destination)
		if e != nil {
			routeError = e
			continue
		}
		var routes []struct{ Dev string }
		if json.Unmarshal(b, &routes) == nil && len(routes) == 1 && routes[0].Dev != "lo" {
			s.Interface = routes[0].Dev
			break
		}
	}
	if s.Interface == "" {
		s.QueueError = "Cannot determine default route interface."
		if routeError != nil {
			s.QueueError += " " + routeError.Error()
		}
		return s, nil
	}
	interfaceStats(&s)
	s, err = inspectQueue(ctx, s)
	if err != nil {
		s.QueueError = err.Error()
	}
	return s, nil
}

// Recovery uses the recorded interface and individual sysctls. A vanished
// default route must not prevent undoing changes on the original interface.
func (linuxHost) inspectChange(ctx context.Context, iface, key string) (profile, error) {
	var s profile
	var err error
	if file, ok := bufferFiles[key]; ok {
		v, err := readText(file)
		s.Buffers = map[string]string{key: v}
		return s, err
	}
	if queueKey(key) && key != activeQueue {
		s.Interface = iface
		s.DefaultQdisc, _ = readText(sysFiles[defaultQueue])
		return inspectQueue(ctx, s)
	}
	switch key {
	case congestion:
		s.Congestion, err = readText(sysFiles[congestion])
	case defaultQueue, activeQueue:
		s.DefaultQdisc, err = readText(sysFiles[defaultQueue])
		if err == nil && key == activeQueue {
			s.Interface = iface
			return inspectQueue(ctx, s)
		}
	default:
		err = fmt.Errorf("unsupported tuning key %q", key)
	}
	return s, err
}
func inspectQueue(ctx context.Context, s profile) (profile, error) {
	iface, err := net.InterfaceByName(s.Interface)
	if err != nil {
		return s, err
	}
	s.MAC = iface.HardwareAddr.String()
	b, err := tool(ctx, "tc", "-j", "qdisc", "show", "dev", s.Interface)
	if err != nil {
		return s, err
	}
	quantum := 0
	if kind, _ := readText(filepath.Join("/sys/class/net", s.Interface, "type")); kind == "1" {
		quantum = iface.MTU + 14
	}
	s.ActiveQdisc, s.SimpleQueue, s.OwnedQueue = queueProfile(b, quantum)
	var queues []qdisc
	if json.Unmarshal(b, &queues) == nil && len(queues) > 1 {
		s.Children = map[string]int{}
		for _, q := range queues {
			if !q.Root {
				s.Children[q.Kind]++
			}
		}
	}
	s.SimpleQueue = s.SimpleQueue && s.DefaultQdisc == s.ActiveQdisc
	if err := inspectPolicies(ctx, &s, queues, quantum); err != nil {
		s.QueueError = err.Error()
	}
	if s.ActiveQdisc == "" {
		return s, fmt.Errorf("cannot identify active qdisc for %s", s.Interface)
	}
	return s, nil
}
func tool(ctx context.Context, name string, args ...string) ([]byte, error) {
	var path string
	// Ignore inherited PATH in the privileged process.
	for _, dir := range []string{"/usr/sbin/", "/sbin/", "/usr/bin/", "/bin/"} {
		if s, err := os.Stat(dir + name); err == nil && s.Mode().IsRegular() {
			path = dir + name
			break
		}
	}
	if path == "" {
		return nil, fmt.Errorf("required program %s is unavailable", name)
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	b, err := exec.CommandContext(c, path, args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s: %w: %.200s", name, err, b)
	}
	return b, nil
}

type qdisc struct {
	Parent       string
	Root         bool
	Kind, Handle string
	Options      json.RawMessage
}

func queueProfile(data []byte, quantum int) (string, bool, bool) {
	var qs []qdisc
	if json.Unmarshal(data, &qs) != nil {
		return "", false, false
	}
	for _, q := range qs {
		if !q.Root {
			continue
		}
		// A kernel-assigned default root can be restored by deleting our explicit
		// root under the previous default_qdisc. Explicit or custom roots stay.
		var opts map[string]json.RawMessage
		defaultOpts := len(q.Options) == 0 || json.Unmarshal(q.Options, &opts) == nil && len(opts) == 0
		if q.Kind == "pfifo_fast" && !defaultOpts && len(opts) >= 2 {
			var bands int
			var priomap []int
			var multi bool
			_, hasMulti := opts["multiqueue"]
			defaultOpts = (len(opts) == 2 || len(opts) == 3 && hasMulti) && json.Unmarshal(opts["bands"], &bands) == nil && bands == 3 &&
				json.Unmarshal(opts["priomap"], &priomap) == nil && slices.Equal(priomap, []int{1, 2, 2, 2, 1, 2, 0, 0, 1, 1, 1, 1, 1, 1, 1, 1}) &&
				(!hasMulti || json.Unmarshal(opts["multiqueue"], &multi) == nil && !multi)
		}
		simple := q.Kind == "pfifo_fast" && defaultOpts
		if q.Kind == "fq_codel" && quantum > 0 {
			defaults := map[string]string{"limit": "10240", "flows": "1024", "quantum": strconv.Itoa(quantum), "target": "5000", "interval": "100000", "memory_limit": "33554432", "ecn": "true", "drop_batch": "64"}
			simple = len(opts) == len(defaults)
			for k, v := range defaults {
				if string(opts[k]) != v {
					simple = false
					break
				}
			}
		}
		return q.Kind, len(qs) == 1 && q.Handle == "0:" && simple, len(qs) == 1 && q.Kind == "fq" && q.Handle == "7fe1:"
	}
	return "", false, false
}
func plan(s profile) ([]p.TuningChange, string) {
	var changes []p.TuningChange
	buffers, note := bufferPlan(s.MemoryBytes, s.Buffers, s.Sample)
	changes = append(changes, buffers...)
	if slices.Contains(s.Available, "bbr") || s.BBRModule {
		if s.Congestion == "cubic" || s.Congestion == "reno" {
			changes = append(changes, p.TuningChange{Key: congestion, Before: s.Congestion, After: "bbr"})
		}
	} else {
		note += " BBR unavailable in this kernel."
	}
	if s.DefaultQdisc != "" && (s.ActiveQdisc == "fq" && s.OwnedQueue || s.SimpleQueue) {
		if s.SimpleQueue {
			changes = append(changes, p.TuningChange{Key: activeQueue, Before: s.ActiveQdisc, After: "fq"})
		}
		if s.DefaultQdisc != "fq" {
			changes = append(changes, p.TuningChange{Key: defaultQueue, Before: s.DefaultQdisc, After: "fq"})
		}
	} else {
		note += " Existing queue configuration preserved."
	}
	return changes, note
}
func (linuxHost) set(ctx context.Context, s profile, key, value string) error {
	if file, ok := bufferFiles[key]; ok {
		return os.WriteFile(file, []byte(value+"\n"), 0)
	}
	if file, ok := sysFiles[key]; ok {
		return os.WriteFile(file, []byte(value+"\n"), 0)
	}
	if queueKey(key) {
		return setPolicy(ctx, s, key, value)
	}
	return fmt.Errorf("unsupported tuning key")
}
