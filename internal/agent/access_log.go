package agent

import (
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

const (
	maxPendingSingConns      = 2048
	maxAccessBatchItems      = 500
	maxAccessBatchesPerCycle = 4
)

var (
	ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	// Xray access log examples:
	// 2026/12/09 02:10:01.123456 from 1.2.3.4:54321 accepted tcp:www.google.com:443 [in-1 -> direct] email: in-1:id:5
	// 2026/12/09 02:10:01.123456 from tcp:[2001:db8::1]:54321 accepted udp:dns.google:53 [in-2 >> unlock-0] email: in-2:id:5
	xrayAccessRe = regexp.MustCompile(`\bfrom\s+(\S+)\s+(accepted|rejected)\s+(\S+)(?:\s+\[([^\]]+)\])?.*\bemail:\s*(\S+)`)

	// sing-box info log examples:
	// +0800 2026-12-09 02:10:01 INFO [123456 0ms] inbound/vless[in-1]: [in-1:id:5] inbound connection from 1.2.3.4:54321
	// INFO[0012] [123456 1ms] inbound/vless[in-1]: [in-1:id:5] inbound connection to www.google.com:443
	// +0800 2026-12-09 02:10:01 INFO [123456 2ms] outbound/direct[direct]: outbound connection to www.google.com:443
	// +0800 2026-12-09 02:10:01 INFO [123456 2ms] router: match[...] => relay-1
	singConnPrefixRe = regexp.MustCompile(`\[(\d+)\s+[^\]]+\]\s+(.*)$`)
	singInboundRe    = regexp.MustCompile(`^inbound/([a-zA-Z0-9_-]+)\[([^\]]+)\]:\s*(?:\[([^\]]+)\]\s+)?inbound\s+(packet\s+)?connection\s+(from|to)\s+(\S+)`)
	singOutboundRe   = regexp.MustCompile(`^outbound/([a-zA-Z0-9_-]+)\[([^\]]+)\]:\s*(?:\[([^\]]+)\]\s+)?outbound\s+(?:packet\s+)?connection\s+to\s+(\S+)`)
	singRouterRe     = regexp.MustCompile(`^router:\s*.*(?:=>\s*([a-zA-Z0-9_.-]+)|\baction=(?:reject|block)|\brejected\b)`)
)

type accessAggKey struct {
	kernelType string
	inboundTag string
	userID     int64
	userIdent  string
	protocol   string
	network    string
	sourceIP   string
	targetHost string
	targetPort int
	outbound   string
}

type accessAggVal struct {
	hits   int
	lastTs int64
}

type pendingSingConn struct {
	protocol   string
	inboundTag string
	network    string
	sourceIP   string
	userKey    key
	targetHost string
	targetPort int
	outbound   string
	ready      bool
	updatedAt  time.Time
}

// AccessLogCollector extracts per-user proxy access entries from kernel stdout/stderr
// logs, aggregates duplicate connections within the reporting window, and caps memory.
type AccessLogCollector struct {
	mu        sync.Mutex
	pending   map[string]*pendingSingConn
	batch     map[accessAggKey]accessAggVal
	dropped   uint64
	lastSweep time.Time
	nowFn     func() time.Time
}

func (c *AccessLogCollector) now() time.Time {
	if c.nowFn != nil {
		return c.nowFn()
	}
	return time.Now()
}

func stripANSI(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	return ansiEscapeRe.ReplaceAllString(s, "")
}

func stripProtoPrefix(raw string) (network, addr string) {
	if rest, ok := strings.CutPrefix(raw, "tcp:"); ok {
		return "tcp", strings.TrimPrefix(rest, "//")
	}
	if rest, ok := strings.CutPrefix(raw, "udp:"); ok {
		return "udp", strings.TrimPrefix(rest, "//")
	}
	return "", strings.TrimPrefix(raw, "//")
}

func splitHostPortClean(raw string) (host string, port int) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimRight(raw, ",.;")
	if h, pStr, err := net.SplitHostPort(raw); err == nil {
		n, _ := strconv.Atoi(pStr)
		return strings.Trim(h, "[]"), max(0, min(n, 65535))
	}
	// Handle bare IP/host without port.
	trimmed := strings.Trim(raw, "[]")
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		return addr.Unmap().String(), 0
	}
	return trimmed, 0
}

func extractIP(raw string) string {
	_, addr := stripProtoPrefix(strings.TrimSpace(raw))
	host, _ := splitHostPortClean(addr)
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().String()
	}
	return host
}

func isIPLiteral(host string) bool {
	_, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil
}

// ObserveLine parses a single stdout/stderr line from the given kernel type.
func (c *AccessLogCollector) ObserveLine(kind, line string) {
	if line == "" {
		return
	}
	clean := stripANSI(strings.TrimSpace(line))
	if clean == "" {
		return
	}
	switch kind {
	case "xray":
		c.observeXray(clean)
	case "singbox":
		c.observeSingbox(clean)
	}
}

func (c *AccessLogCollector) observeXray(line string) {
	// Zero-allocation fast-path reject for non-access log lines.
	if !strings.Contains(line, "email:") || !strings.Contains(line, "from ") {
		return
	}
	m := xrayAccessRe.FindStringSubmatch(line)
	if m == nil {
		return
	}
	srcRaw, verdict, destRaw, routePart, emailRaw := m[1], m[2], m[3], m[4], m[5]
	uKey := statsKey(emailRaw)
	if uKey.userID == 0 && uKey.user == "" {
		return
	}
	inboundTag := uKey.tag
	outbound := ""
	if routePart != "" {
		sep := "->"
		if strings.Contains(routePart, ">>") {
			sep = ">>"
		}
		if left, right, ok := strings.Cut(routePart, sep); ok {
			if inboundTag == "" {
				inboundTag = strings.TrimSpace(left)
			}
			outbound = strings.TrimSpace(right)
		} else if inboundTag == "" {
			inboundTag = strings.TrimSpace(routePart)
		}
	}
	if inboundTag == "api-in" {
		return
	}
	if verdict == "rejected" && outbound == "" {
		outbound = "block"
	}
	netType, destAddr := stripProtoPrefix(destRaw)
	if netType == "" {
		netType = "tcp"
	}
	targetHost, targetPort := splitHostPortClean(destAddr)
	if targetHost == "" {
		return
	}
	srcIP := extractIP(srcRaw)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.recordLocked(accessAggKey{
		kernelType: "xray",
		inboundTag: inboundTag,
		userID:     uKey.userID,
		userIdent:  uKey.user,
		network:    netType,
		sourceIP:   srcIP,
		targetHost: targetHost,
		targetPort: targetPort,
		outbound:   outbound,
	}, c.now().Unix())
}

func (c *AccessLogCollector) observeSingbox(line string) {
	// Zero-allocation fast-path reject for DNS, TLS, keepalive and other non-connection info lines.
	if !strings.Contains(line, "] ") ||
		(!strings.Contains(line, "inbound/") && !strings.Contains(line, "outbound/") && !strings.Contains(line, "router:")) {
		return
	}
	pm := singConnPrefixRe.FindStringSubmatch(line)
	if pm == nil {
		return
	}
	connID, body := pm[1], pm[2]
	now := c.now()

	if strings.HasPrefix(body, "inbound/") {
		im := singInboundRe.FindStringSubmatch(body)
		if im == nil {
			return
		}
		proto, tag, userLabel, packetWord, dir, addrRaw := im[1], im[2], im[3], im[4], im[5], im[6]
		if tag == "api-in" {
			return
		}
		netType := "tcp"
		if strings.TrimSpace(packetWord) != "" {
			netType = "udp"
		}

		c.mu.Lock()
		defer c.mu.Unlock()
		c.ensurePendingLocked(now)
		st := c.pending[connID]
		if st == nil {
			st = &pendingSingConn{}
			c.pending[connID] = st
		}
		st.protocol = proto
		st.inboundTag = tag
		st.network = netType
		st.updatedAt = now
		if userLabel != "" {
			uk := statsKey(userLabel)
			if uk.userID > 0 || uk.user != "" {
				st.userKey = uk
				if st.inboundTag == "" {
					st.inboundTag = uk.tag
				}
			}
		}
		if dir == "from" {
			st.sourceIP = extractIP(addrRaw)
		} else {
			st.targetHost, st.targetPort = splitHostPortClean(addrRaw)
			if (st.userKey.userID > 0 || st.userKey.user != "") && st.targetHost != "" {
				st.ready = true
			}
		}
		return
	}

	if strings.HasPrefix(body, "outbound/") {
		om := singOutboundRe.FindStringSubmatch(body)
		if om == nil {
			return
		}
		outTag, userLabel, destRaw := om[2], om[3], om[4]
		c.mu.Lock()
		defer c.mu.Unlock()
		st := c.pending[connID]
		if st == nil {
			return
		}
		if userLabel != "" && st.userKey.userID == 0 && st.userKey.user == "" {
			uk := statsKey(userLabel)
			if uk.userID > 0 || uk.user != "" {
				st.userKey = uk
				if st.inboundTag == "" {
					st.inboundTag = uk.tag
				}
			}
		}
		st.outbound = outTag
		if destHost, destPort := splitHostPortClean(destRaw); destHost != "" {
			if st.targetHost == "" || (isIPLiteral(st.targetHost) && !isIPLiteral(destHost)) {
				st.targetHost = destHost
			}
			if st.targetPort == 0 && destPort > 0 {
				st.targetPort = destPort
			}
		}
		if (st.userKey.userID > 0 || st.userKey.user != "") && st.targetHost != "" {
			c.emitSingLocked(st, now.Unix())
			delete(c.pending, connID)
		}
		return
	}

	if strings.HasPrefix(body, "router:") {
		rm := singRouterRe.FindStringSubmatch(body)
		if rm == nil {
			return
		}
		outTag := rm[1]
		if outTag == "" {
			outTag = "reject"
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		st := c.pending[connID]
		if st == nil {
			return
		}
		st.outbound = outTag
		if st.ready && (outTag == "reject" || outTag == "block") {
			c.emitSingLocked(st, now.Unix())
			delete(c.pending, connID)
		}
	}
}

func (c *AccessLogCollector) ensurePendingLocked(now time.Time) {
	if c.pending == nil {
		c.pending = make(map[string]*pendingSingConn)
		return
	}
	if len(c.pending) < maxPendingSingConns/2 {
		return
	}
	if len(c.pending) < maxPendingSingConns && !c.lastSweep.IsZero() && now.Sub(c.lastSweep) < time.Second {
		return
	}
	c.lastSweep = now
	cutoff := now.Add(-10 * time.Second)
	for id, st := range c.pending {
		if st.updatedAt.Before(cutoff) {
			if st.ready {
				c.emitSingLocked(st, st.updatedAt.Unix())
			}
			delete(c.pending, id)
		}
	}
	// Hard cap if still saturated under burst load.
	if len(c.pending) >= maxPendingSingConns {
		for id, st := range c.pending {
			if st.ready {
				c.emitSingLocked(st, st.updatedAt.Unix())
			}
			delete(c.pending, id)
			if len(c.pending) < maxPendingSingConns*3/4 {
				break
			}
		}
	}
}

func (c *AccessLogCollector) emitSingLocked(st *pendingSingConn, ts int64) {
	outb := st.outbound
	if outb == "" {
		outb = "direct"
	}
	netType := st.network
	if netType == "" {
		netType = "tcp"
	}
	c.recordLocked(accessAggKey{
		kernelType: "singbox",
		inboundTag: st.inboundTag,
		userID:     st.userKey.userID,
		userIdent:  st.userKey.user,
		protocol:   st.protocol,
		network:    netType,
		sourceIP:   st.sourceIP,
		targetHost: st.targetHost,
		targetPort: st.targetPort,
		outbound:   outb,
	}, ts)
}

func (c *AccessLogCollector) recordLocked(k accessAggKey, ts int64) {
	if c.batch == nil {
		c.batch = make(map[accessAggKey]accessAggVal)
	}
	if prev, ok := c.batch[k]; ok {
		prev.hits++
		if ts > prev.lastTs {
			prev.lastTs = ts
		}
		c.batch[k] = prev
		return
	}
	if len(c.batch) >= maxAccessBatchItems {
		c.dropped++
		return
	}
	c.batch[k] = accessAggVal{hits: 1, lastTs: ts}
}

// Drain returns all ready aggregated access log entries and resets the batch buffer.
func (c *AccessLogCollector) Drain(maxItems int) []p.AccessLogEntry {
	if maxItems <= 0 {
		maxItems = maxAccessBatchItems
	}
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()

	readyCutoff := now.Add(-time.Second)
	staleCutoff := now.Add(-10 * time.Second)
	for id, st := range c.pending {
		if st.ready && !st.updatedAt.After(readyCutoff) {
			c.emitSingLocked(st, st.updatedAt.Unix())
			delete(c.pending, id)
		} else if st.updatedAt.Before(staleCutoff) {
			delete(c.pending, id)
		}
	}

	c.lastSweep = now
	if len(c.batch) == 0 {
		return nil
	}
	out := make([]p.AccessLogEntry, 0, min(len(c.batch), maxItems))
	for k, v := range c.batch {
		if len(out) >= maxItems {
			break
		}
		out = append(out, p.AccessLogEntry{
			KernelType:     k.kernelType,
			InboundTag:     k.inboundTag,
			UserID:         k.userID,
			UserIdentifier: k.userIdent,
			Protocol:       k.protocol,
			Network:        k.network,
			SourceIP:       k.sourceIP,
			TargetHost:     k.targetHost,
			TargetPort:     k.targetPort,
			Outbound:       k.outbound,
			HitCount:       v.hits,
			OccurredAt:     v.lastTs,
		})
		delete(c.batch, k)
	}
	return out
}
