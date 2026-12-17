//go:build !linux

package agent

import "net"

func flowStats(*net.TCPConn) flowCounters { return flowCounters{} }
