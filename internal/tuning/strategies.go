package tuning

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	p "github.com/orbishub/orbishub/internal/protocol"
)

func readNetworkStats(s *profile) {
	s.Counters = map[string]uint64{}
	for _, path := range []string{"/proc/net/snmp", "/proc/net/netstat"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		for i := 0; i+1 < len(lines); i += 2 {
			names, values := strings.Fields(lines[i]), strings.Fields(lines[i+1])
			if len(names) < 2 || len(names) != len(values) || names[0] != values[0] {
				continue
			}
			for j, name := range names {
				switch names[0] + name {
				case "Udp:RcvbufErrors", "Udp:SndbufErrors", "Udp:InErrors", "Tcp:RetransSegs", "Tcp:OutSegs", "TcpExt:ListenOverflows", "TcpExt:TCPReqQFullDrop", "TcpExt:ListenDrops":
					if n, err := strconv.ParseUint(values[j], 10, 64); err == nil {
						s.Counters[name] = n
					}
				}
			}
		}
	}
	if data, err := os.ReadFile("/proc/net/softnet_stat"); err == nil {
		for line := range strings.SplitSeq(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) > 1 {
				if n, err := strconv.ParseUint(fields[1], 16, 64); err == nil {
					s.Counters["SoftnetDrops"] += n
				}
			}
		}
	}
}

func interfaceStats(s *profile) {
	for _, key := range []string{"rx_dropped", "tx_dropped"} {
		raw, err := readText(filepath.Join("/sys/class/net", s.Interface, "statistics", key))
		if err != nil {
			continue
		}
		if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
			s.Counters[key] = v
		}
	}
	ports := map[string]bool{}
	for _, path := range []string{"/proc/net/udp", "/proc/net/udp6"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for row := range strings.SplitSeq(string(data), "\n") {
			fields := strings.Fields(row)
			if len(fields) < 2 {
				continue
			}
			if _, port, ok := strings.Cut(fields[1], ":"); ok && port != "0000" {
				ports[port] = true
			}
		}
		s.UDPPorts = new(int)
		*s.UDPPorts = len(ports)
	}
}

// Keep interval statistics in memory. Ignore counters reset by a reboot or wrap.
func (e *engine) measure(s *profile, advance bool) {
	s.Delta = nil
	s.Interval = 0
	now := e.now().Unix()
	if e.sampledInterface != s.Interface {
		e.sampledAt = 0
		e.lastDelta = nil
		e.lastInterval = 0
		e.sampledInterface = s.Interface
	}
	if e.sampledAt > 0 && now-e.sampledAt < 15 && e.lastInterval > 0 {
		s.Interval = e.lastInterval
		s.Delta = e.lastDelta
		return
	}
	if e.sampledAt > 0 && now > e.sampledAt && now-e.sampledAt <= 300 {
		s.Interval = now - e.sampledAt
		s.Delta = map[string]uint64{}
		for key, v := range s.Counters {
			if old, ok := e.counters[key]; ok && v >= old {
				s.Delta[key] = v - old
			}
		}
	}
	if advance && (e.sampledAt == 0 || now-e.sampledAt >= 15) {
		e.sampledAt = now
		e.counters = s.Counters
		e.lastDelta = s.Delta
		e.lastInterval = s.Interval
	}
}

func strategy(s profile, mode string) ([]p.TuningChange, string) {
	var changes []p.TuningChange
	var note string
	if mode != "udp" {
		changes, note = plan(s)
	}
	raise := func(key string, target int) {
		old, err := strconv.Atoi(s.Buffers[key])
		if err != nil || old < 0 || old >= target {
			return
		}
		for i, c := range changes {
			if c.Key == key {
				if n, _ := strconv.Atoi(c.After); n < target {
					changes[i].After = strconv.Itoa(target)
				}
				return
			}
		}
		changes = append(changes, p.TuningChange{Key: key, Before: s.Buffers[key], After: strconv.Itoa(target)})
	}
	switch mode {
	case "proxy", "relay":
		if s.MemoryBytes >= 256<<20 && s.Interval > 0 {
			if s.Delta["ListenOverflows"] > 0 {
				raise("net.core.somaxconn", 8192)
			}
			if s.Delta["TCPReqQFullDrop"] > 0 {
				raise("net.ipv4.tcp_max_syn_backlog", 8192)
			}
			if s.Delta["SoftnetDrops"] > 0 {
				raise("net.core.netdev_max_backlog", 8192)
			}
		}
		if mode == "relay" {
			raise("net.ipv4.tcp_mtu_probing", 1)
		}
	case "bulk":
		raise("net.ipv4.tcp_window_scaling", 1)
		raise("net.ipv4.tcp_moderate_rcvbuf", 1)
	case "latency":
		if s.Buffers["net.ipv4.tcp_slow_start_after_idle"] == "1" && s.Sample.bps >= 100e6 {
			changes = append(changes, p.TuningChange{Key: "net.ipv4.tcp_slow_start_after_idle", Before: "1", After: "0"})
		}
	case "udp":
		if s.MemoryBytes >= 128<<20 && s.Interval > 0 {
			limit := int(min(s.MemoryBytes/64, uint64(16<<20)))
			if s.Delta["RcvbufErrors"] > 0 {
				raise("net.core.rmem_max", limit)
			}
			if s.Delta["SndbufErrors"] > 0 {
				raise("net.core.wmem_max", limit)
			}
		}
		note = "UDP buffer changes use interval error counts."
	}
	return changes, strings.TrimSpace(note)
}
