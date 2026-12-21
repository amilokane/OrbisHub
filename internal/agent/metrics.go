package agent

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	p "github.com/orbishub/orbishub/internal/protocol"
)

type sampler struct{ total, idle uint64 }

func (s *sampler) cpu() float64 {
	if runtime.GOOS == "windows" {
		total, idle := windowsCPUTimes()
		return s.cpuDelta(total, idle)
	}
	if runtime.GOOS != "linux" {
		return 0
	}
	b, e := os.ReadFile("/proc/stat")
	if e != nil {
		return 0
	}
	f := strings.Fields(strings.SplitN(string(b), "\n", 2)[0])
	if len(f) < 5 {
		return 0
	}
	var total, idle uint64
	for i, v := range f[1:min(len(f), 9)] {
		n, e := strconv.ParseUint(v, 10, 64)
		if e != nil {
			return 0
		}
		total += n
		if i == 3 || i == 4 {
			idle += n
		}
	}
	return s.cpuDelta(total, idle)
}

func (s *sampler) cpuDelta(total, idle uint64) float64 {
	t, d := s.total, s.idle
	s.total, s.idle = total, idle
	if t == 0 || total <= t || idle < d || idle-d > total-t {
		return 0
	}
	return 100 * (1 - float64(idle-d)/float64(total-t))
}

// A newly started agent may not have created its data directory yet.
func diskUsage(dataDir string) (used, total uint64) {
	dir, err := filepath.Abs(dataDir)
	if err != nil {
		return 0, 0
	}
	for {
		used, total, err = diskSpace(dir)
		if err == nil {
			return used, total
		}
		parent := filepath.Dir(dir)
		if !errors.Is(err, os.ErrNotExist) || parent == dir {
			return 0, 0
		}
		dir = parent
	}
}

func (s *sampler) sample(dataDir string) (h p.HeartbeatPayload) {
	h.DiskUsed, h.DiskTotal = diskUsage(dataDir)
	h.CPUPercent = s.cpu()
	if runtime.GOOS == "windows" {
		h.MemUsed, h.MemTotal = windowsMemory()
		return
	}
	if runtime.GOOS == "linux" {
		// Only report the host default, never an isolated container's TCP stack.
		if !inContainer() || os.Getenv("ORBISHUB_HOST_NETWORK") == "1" {
			if cc, err := os.ReadFile("/proc/sys/net/ipv4/tcp_congestion_control"); err == nil {
				h.TCPAlgorithm = strings.TrimSpace(string(cc))
			}
		}
		b, _ := os.ReadFile("/proc/meminfo")
		var free uint64
		var gotTotal, gotAvail bool
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "MemTotal:") {
				if f := strings.Fields(l); len(f) >= 2 {
					if v, err := strconv.ParseUint(f[1], 10, 64); err == nil {
						h.MemTotal = v * 1024
						gotTotal = true
					}
				}
			} else if strings.HasPrefix(l, "MemAvailable:") {
				if f := strings.Fields(l); len(f) >= 2 {
					if v, err := strconv.ParseUint(f[1], 10, 64); err == nil {
						free = v * 1024
						gotAvail = true
					}
				}
			}
			if gotTotal && gotAvail {
				break
			}
		}
		if h.MemTotal > 0 && free <= h.MemTotal {
			h.MemUsed = h.MemTotal - free
			return
		}
	}
	return
}
