package agent

import (
	"net"

	"golang.org/x/sys/unix"
)

func flowStats(c *net.TCPConn) flowCounters {
	raw, err := c.SyscallConn()
	if err != nil {
		return flowCounters{}
	}
	var stats flowCounters
	raw.Control(func(fd uintptr) {
		info, err := unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
		if err == nil {
			stats = flowCounters{float64(info.Rtt) / 1000, int64(info.Data_segs_out), int64(info.Total_retrans)}
		}
	})
	return stats
}
