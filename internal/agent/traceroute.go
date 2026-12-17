package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

const (
	maxConcurrentTraces = 4
	traceMaxHops        = 30
	traceRounds         = 2
	traceReplyWait      = 3 * time.Second
	traceMarker         = "orbishub-trace"
	icmpV4Protocol      = 1
	icmpV6Protocol      = 58
)

var traceSlots = make(chan struct{}, maxConcurrentTraces)
var traceID atomic.Uint32
var traceIDBase = rand.Uint32()

func handleTrace(ctx context.Context, raw json.RawMessage) p.TraceRouteAckPayload {
	var req p.TraceRoutePayload
	if err := json.Unmarshal(raw, &req); err != nil {
		return p.TraceRouteAckPayload{CommandAckPayload: p.CommandAckPayload{Error: "invalid trace payload"}}
	}
	ack := p.TraceRouteAckPayload{Host: req.Host}
	if !model.ValidLatencyHost(req.Host) || req.MaxHops < 0 || req.MaxHops > traceMaxHops ||
		(req.Family != 0 && req.Family != 4 && req.Family != 6) {
		ack.Error = "invalid trace host, max_hops or family"
		return ack
	}
	if req.MaxHops == 0 {
		req.MaxHops = traceMaxHops
	}
	// Leave time for the Ack inside the Hub's 20-second command timeout.
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", req.Host)
	if err != nil {
		ack.Error = err.Error()
		return ack
	}
	dst, err := traceAddress(addrs, req.Family, routable)
	if err != nil {
		ack.Error = err.Error()
		return ack
	}
	ack.IP, ack.Family = dst.String(), "IPv4"
	if dst.Is6() {
		ack.Family = "IPv6"
	}
	ack.Hops, ack.Reached, err = tracePath(ctx, dst, req.MaxHops)
	if err != nil {
		ack.Error = err.Error()
		return ack
	}
	ack.OK = true
	return ack
}

// Connecting a UDP socket checks the local routing table without sending data.
func routable(ip netip.Addr) bool {
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 33434)))
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func traceAddress(addrs []netip.Addr, family int, canRoute func(netip.Addr) bool) (netip.Addr, error) {
	// Only probe the validated IP, even if a subsequent DNS answer changes.
	for _, ip := range addrs {
		addr := ip.Unmap()
		if !addr.IsValid() || ip.Zone() != "" || model.IsBlockedPublicAddr(addr) {
			return netip.Addr{}, errors.New("target resolves to a local or invalid address")
		}
	}
	for _, want := range []int{4, 6} {
		if family != 0 && want != family {
			continue
		}
		hasFamily := false
		for _, ip := range addrs {
			addr := ip.Unmap()
			if (want == 4) != addr.Is4() {
				continue
			}
			hasFamily = true
			if canRoute(addr) {
				return addr, nil
			}
		}
		if family == 6 {
			if !hasFamily {
				return netip.Addr{}, errors.New(p.TraceNoIPv6Address)
			}
			return netip.Addr{}, errors.New(p.TraceNoIPv6Route)
		}
	}
	return netip.Addr{}, errors.New("no routable address for requested IP family")
}

type traceReply struct {
	seq     int
	ip      netip.Addr
	at      time.Time
	reached bool
}

type traceResult struct {
	hops      []p.TraceRouteHop
	sent      []time.Time
	reachedAt int
	lastReply int
}

// record returns true once every hop up to the destination has answered.
func (r *traceResult) record(reply traceReply) bool {
	if reply.seq < 1 || reply.seq >= len(r.sent) || r.sent[reply.seq].IsZero() || reply.at.Before(r.sent[reply.seq]) {
		return false
	}
	hop := &r.hops[(reply.seq-1)%len(r.hops)]
	// An echo reply is stronger evidence than a router's response at the
	// same TTL if the two rounds took different paths.
	if hop.IP == "" || reply.reached {
		hop.IP = reply.ip.String()
		hop.RttMs = float64(reply.at.Sub(r.sent[reply.seq])) / float64(time.Millisecond)
	}
	r.lastReply = max(r.lastReply, hop.TTL)
	if reply.reached && (r.reachedAt == 0 || hop.TTL < r.reachedAt) {
		r.reachedAt = hop.TTL
	}
	if r.reachedAt == 0 {
		return false
	}
	for _, hop := range r.hops[:r.reachedAt] {
		if hop.IP == "" {
			return false
		}
	}
	return true
}

func tracePath(ctx context.Context, dst netip.Addr, maxHops int) ([]p.TraceRouteHop, bool, error) {
	network, listen := "ip4:icmp", "0.0.0.0"
	var echo icmp.Type = ipv4.ICMPTypeEcho
	if dst.Is6() {
		network, listen, echo = "ip6:ipv6-icmp", "::", ipv6.ICMPTypeEchoRequest
	}
	conn, err := icmp.ListenPacket(network, listen)
	if err != nil {
		// Winsock returns WSAEACCES (10013) when running without elevation.
		if errors.Is(err, os.ErrPermission) || (runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(10013))) {
			return nil, false, errors.New("raw socket permission denied (requires root or CAP_NET_RAW on Linux, or Administrator on Windows)")
		}
		return nil, false, fmt.Errorf("open raw socket: %w", err)
	}
	var setTTL func(int) error
	if dst.Is6() {
		setTTL = conn.IPv6PacketConn().SetHopLimit
	} else {
		setTTL = conn.IPv4PacketConn().SetTTL
	}
	// Interrupt both ReadFrom and WriteTo when the WebSocket session ends.
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	id := int(uint16(traceIDBase + traceID.Add(1)))
	data := []byte(fmt.Sprintf("%s-%016x", traceMarker, rand.Uint64()))
	replies := make(chan traceReply, maxHops*traceRounds)
	readErr := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		buf := make([]byte, 2048)
		for {
			n, from, err := conn.ReadFrom(buf)
			if err != nil {
				readErr <- err
				return
			}
			at := time.Now()
			peer, ok := from.(*net.IPAddr)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(peer.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if seq, reached, ok := matchTraceReply(buf[:n], dst, ip, id, data); ok {
				select {
				case replies <- traceReply{seq: seq, ip: ip, at: at, reached: reached}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	defer func() {
		stop()
		cancel()
		conn.Close()
		<-done
	}()

	target := &net.IPAddr{IP: dst.AsSlice()}
	result := traceResult{hops: make([]p.TraceRouteHop, maxHops), sent: make([]time.Time, maxHops*traceRounds+1)}
	for i := range result.hops {
		result.hops[i].TTL = i + 1
	}
rounds:
	for round := range traceRounds {
		for ttl := 1; ttl <= maxHops; ttl++ {
			seq := round*maxHops + ttl
			msg := icmp.Message{Type: echo, Body: &icmp.Echo{ID: id, Seq: seq, Data: data}}
			b, err := msg.Marshal(nil)
			if err != nil {
				return nil, false, err
			}
			if err := setTTL(ttl); err != nil {
				return nil, false, fmt.Errorf("set hop limit: %w", err)
			}
			result.sent[seq] = time.Now()
			if _, err := conn.WriteTo(b, target); err != nil {
				return nil, false, fmt.Errorf("send ICMP echo: %w", err)
			}
		}
		wait := time.NewTimer(traceReplyWait)
	collect:
		for {
			select {
			case <-ctx.Done():
				wait.Stop()
				return nil, false, ctx.Err()
			case err := <-readErr:
				wait.Stop()
				return nil, false, fmt.Errorf("read ICMP: %w", err)
			case <-wait.C:
				break collect
			case reply := <-replies:
				if result.record(reply) {
					wait.Stop()
					break rounds
				}
			}
		}
	}
	return result.path()
}

func (r *traceResult) path() ([]p.TraceRouteHop, bool, error) {
	if r.lastReply == 0 {
		return nil, false, errors.New(p.TraceNoRouterReplies)
	}
	if r.reachedAt != 0 {
		return r.hops[:r.reachedAt], true, nil
	}
	return r.hops[:r.lastReply], false, nil
}

// An echo reply must come from the destination and match the full payload.
// A router may quote only the original IP header and the first 8 ICMP bytes.
func matchTraceReply(packet []byte, dst, peer netip.Addr, id int, marker []byte) (seq int, reached, ok bool) {
	proto := icmpV4Protocol
	var reply icmp.Type = ipv4.ICMPTypeEchoReply
	if dst.Is6() {
		proto, reply = icmpV6Protocol, ipv6.ICMPTypeEchoReply
	}
	msg, err := icmp.ParseMessage(proto, packet)
	if err != nil || msg.Code != 0 {
		return 0, false, false
	}
	switch body := msg.Body.(type) {
	case *icmp.Echo:
		if msg.Type == reply && peer == dst && body.ID == id && bytes.Equal(body.Data, marker) {
			return body.Seq, true, true
		}
	case *icmp.TimeExceeded:
		seq, ok := quotedTraceSequence(body.Data, dst, id)
		return seq, false, ok
	}
	return 0, false, false
}

func quotedTraceSequence(packet []byte, dst netip.Addr, id int) (int, bool) {
	offset := ipv6.HeaderLen
	echoType := byte(ipv6.ICMPTypeEchoRequest)
	if dst.Is4() {
		if len(packet) < ipv4.HeaderLen || packet[0]>>4 != 4 || packet[9] != icmpV4Protocol ||
			binary.BigEndian.Uint16(packet[6:8])&0x1fff != 0 || [4]byte(packet[16:20]) != dst.As4() {
			return 0, false
		}
		offset = int(packet[0]&0xf) * 4
		if offset < ipv4.HeaderLen {
			return 0, false
		}
		echoType = byte(ipv4.ICMPTypeEcho)
	} else {
		// Our outgoing IPv6 echo requests carry no extension headers.
		if len(packet) < ipv6.HeaderLen || packet[0]>>4 != 6 || packet[6] != icmpV6Protocol ||
			[16]byte(packet[24:40]) != dst.As16() {
			return 0, false
		}
	}
	if len(packet) < offset+8 {
		return 0, false
	}
	echo := packet[offset:]
	if echo[0] != echoType || echo[1] != 0 || int(binary.BigEndian.Uint16(echo[4:6])) != id {
		return 0, false
	}
	return int(binary.BigEndian.Uint16(echo[6:8])), true
}
