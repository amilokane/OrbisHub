package tuning

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

// Only settings in this table may be read or written by a network profile.
var bufferFiles = map[string]string{
	"net.core.somaxconn":                 "/proc/sys/net/core/somaxconn",
	"net.ipv4.tcp_max_syn_backlog":       "/proc/sys/net/ipv4/tcp_max_syn_backlog",
	"net.ipv4.tcp_moderate_rcvbuf":       "/proc/sys/net/ipv4/tcp_moderate_rcvbuf",
	"net.ipv4.tcp_window_scaling":        "/proc/sys/net/ipv4/tcp_window_scaling",
	"net.ipv4.tcp_mtu_probing":           "/proc/sys/net/ipv4/tcp_mtu_probing",
	"net.ipv4.tcp_slow_start_after_idle": "/proc/sys/net/ipv4/tcp_slow_start_after_idle",
	"net.core.netdev_max_backlog":        "/proc/sys/net/core/netdev_max_backlog",
	"net.core.rmem_max":                  "/proc/sys/net/core/rmem_max",
	"net.core.wmem_max":                  "/proc/sys/net/core/wmem_max",
	"net.ipv4.tcp_rmem":                  "/proc/sys/net/ipv4/tcp_rmem",
	"net.ipv4.tcp_wmem":                  "/proc/sys/net/ipv4/tcp_wmem",
}

// deliverySample is a passive kernel measurement from one established TCP
// flow, in the direction in which this host sends. It is not NIC line speed.
type deliverySample struct {
	bps, rttMs float64
	acked      uint64
}

func rateBPS(s string) float64 {
	for _, u := range []struct {
		suffix string
		factor float64
	}{
		{"Gbps", 1e9}, {"Mbps", 1e6}, {"Kbps", 1e3}, {"kbps", 1e3}, {"bps", 1},
	} {
		if n, ok := strings.CutSuffix(s, u.suffix); ok {
			value, err := strconv.ParseFloat(n, 64)
			if err == nil {
				return value * u.factor
			}
			return 0
		}
	}
	return 0
}

func deliverySamples(raw []byte, local map[netip.Addr]bool) map[string]deliverySample {
	result := make(map[string]deliverySample)
	for line := range strings.SplitSeq(string(raw), "\n") {
		f := strings.Fields(line)
		if slices.Contains(f, "app_limited") {
			continue
		}
		var ends []netip.AddrPort
		var v deliverySample
		for i, word := range f {
			if len(ends) < 2 {
				if ep, err := netip.ParseAddrPort(word); err == nil {
					ends = append(ends, ep)
				}
			}
			if r, ok := strings.CutPrefix(word, "rtt:"); ok {
				value, _, _ := strings.Cut(r, "/")
				v.rttMs, _ = strconv.ParseFloat(value, 64)
			}
			if n, ok := strings.CutPrefix(word, "bytes_acked:"); ok {
				v.acked, _ = strconv.ParseUint(n, 10, 64)
			}
			if word == "delivery_rate" && i+1 < len(f) {
				v.bps = rateBPS(f[i+1])
			}
		}
		if len(ends) != 2 || !local[ends[0].Addr().Unmap()] {
			continue
		}
		remote := ends[1].Addr().Unmap()
		if !remote.IsGlobalUnicast() || remote.IsPrivate() || local[remote] {
			continue
		}
		if !(v.bps >= 1e6 && v.bps <= 100e9 && v.rttMs >= 1 && v.rttMs <= 2000) {
			continue
		}
		result[ends[0].String()+"/"+ends[1].String()] = v
	}
	return result
}

func stableDelivery(observations []map[string]deliverySample) (deliverySample, bool) {
	if len(observations) < 3 {
		return deliverySample{}, false
	}
	var best deliverySample
	for id, first := range observations[0] {
		low, high := first, first
		lastAck := first.acked
		complete := true
		for _, sample := range observations[1:] {
			s, ok := sample[id]
			if !ok {
				complete = false
				break
			}
			if s.acked <= lastAck {
				complete = false
				break
			}
			lastAck = s.acked
			low.bps, high.bps = min(low.bps, s.bps), max(high.bps, s.bps)
			low.rttMs, high.rttMs = min(low.rttMs, s.rttMs), max(high.rttMs, s.rttMs)
		}
		if complete && high.bps <= low.bps*1.25 && high.rttMs <= low.rttMs*1.25 && low.bps*low.rttMs > best.bps*best.rttMs {
			best = low
		}
	}
	return best, best.bps > 0
}

func observeDelivery(ctx context.Context, iface string) (deliverySample, bool) {
	dev, err := net.InterfaceByName(iface)
	if err != nil {
		return deliverySample{}, false
	}
	addresses, err := dev.Addrs()
	if err != nil {
		return deliverySample{}, false
	}
	local := map[netip.Addr]bool{}
	for _, a := range addresses {
		if ip, e := netip.ParsePrefix(a.String()); e == nil {
			local[ip.Addr().Unmap()] = true
		}
	}
	var samples []map[string]deliverySample
	// These queries read the local kernel's TCP_INFO; no test traffic is sent.
	for i := 0; i < 3; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return deliverySample{}, false
			case <-time.After(350 * time.Millisecond):
			}
		}
		raw, err := tool(ctx, "ss", "-H", "-O", "-t", "-i", "-n", "state", "established")
		if err != nil {
			return deliverySample{}, false
		}
		current := deliverySamples(raw, local)
		if len(current) == 0 {
			return deliverySample{}, false
		}
		samples = append(samples, current)
	}
	return stableDelivery(samples)
}

func readBuffers() map[string]string {
	values := map[string]string{}
	for key, file := range bufferFiles {
		if v, err := readText(file); err == nil {
			values[key] = v
		}
	}
	return values
}

func bufferPlan(memory uint64, values map[string]string, sample deliverySample) ([]p.TuningChange, string) {
	if sample.bps <= 0 || sample.rttMs <= 0 || memory < 128<<20 {
		return nil, "TCP buffers retained: no stable paired delivery-rate/RTT sample or insufficient memory."
	}
	// tcpfit 0.5.9 calc_buf_max, applied to observed delivery rate. Preserve
	// existing larger maxima and per-socket minimum/default allocations.
	capacity := min(memory/32, uint64(256<<20))
	bdp := sample.bps / 8 * sample.rttMs / 1000
	limit := uint64(min(float64(capacity), max(float64(4<<20), math.Ceil(2*bdp)+(2<<20))))
	var changes []p.TuningChange
	for _, key := range []string{"net.core.rmem_max", "net.core.wmem_max", "net.ipv4.tcp_rmem", "net.ipv4.tcp_wmem"} {
		old := values[key]
		fields := strings.Fields(old)
		want := 1
		if strings.HasPrefix(key, "net.ipv4.") {
			want = 3
		}
		if len(fields) != want {
			return nil, "TCP buffers retained: kernel limits unavailable."
		}
		var n uint64
		for _, field := range fields {
			v, err := strconv.ParseUint(field, 10, 64)
			if err != nil || v == 0 || v < n {
				return nil, "TCP buffers retained: kernel limits unavailable."
			}
			n = v
		}
		if n >= limit {
			continue
		}
		fields[len(fields)-1] = strconv.FormatUint(limit, 10)
		changes = append(changes, p.TuningChange{Key: key, Before: old, After: strings.Join(fields, " ")})
	}
	return changes, fmt.Sprintf("Passive TCP measurements: %.1f Mbit/s, %.1f ms RTT. Buffer target %d bytes. Bandwidth limit retained.", sample.bps/1e6, sample.rttMs, limit)
}
