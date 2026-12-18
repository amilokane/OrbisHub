package agent

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestAccessLogOverflowMetrics(t *testing.T) {
	s := &MultiKernelSupervisor{kernels: map[string]*managed{"singbox": {}, "xray": {}}}
	c := &s.kernels["singbox"].access
	for port := 1; port <= 501; port++ {
		c.recordLocked(accessAggKey{targetPort: port}, 10)
	}
	first := accessAggKey{targetPort: 1}
	c.recordLocked(first, 11)
	stats := s.trafficMetrics().AccessLogs
	if stats["singbox"].Queued != 500 || stats["singbox"].Dropped != 1 || c.batch[first].hits != 2 || stats["xray"].Dropped != 0 {
		t.Fatal(stats)
	}
	if len(c.Drain(500)) != 500 {
		t.Fatal("incomplete drain")
	}
	c.recordLocked(first, 12)
	after := s.trafficMetrics().AccessLogs["singbox"]
	if after.Queued != 1 || after.Dropped != 1 {
		t.Fatal(after)
	}
}

func TestAccessLogCollectorSingboxAndXray(t *testing.T) {
	now := time.Date(2026, 12, 9, 2, 10, 0, 0, time.UTC)
	var col AccessLogCollector
	col.nowFn = func() time.Time { return now }

	// sing-box: multi-line TCP correlation with ANSI escape + IP-to-domain sniff upgrade.
	col.ObserveLine("singbox", "\x1b[36m+0800 2026-12-09 02:10:01 INFO [1001 0ms] inbound/vless[in-3]: inbound connection from 198.51.100.10:52311\x1b[0m")
	col.ObserveLine("singbox", "+0800 2026-12-09 02:10:01 INFO [1001 1ms] inbound/vless[in-3]: [in-3:id:7] inbound connection to 93.184.216.34:443")
	col.ObserveLine("singbox", "+0800 2026-12-09 02:10:01 INFO [1001 2ms] outbound/direct[direct]: outbound connection to example.com:443")

	// Duplicate connection within same window should aggregate hit_count.
	col.ObserveLine("singbox", "+0800 2026-12-09 02:10:02 INFO [1002 0ms] inbound/vless[in-3]: [in-3:id:7] inbound connection from 198.51.100.10:52312")
	col.ObserveLine("singbox", "+0800 2026-12-09 02:10:02 INFO [1002 1ms] inbound/vless[in-3]: [in-3:id:7] inbound connection to example.com:443")
	col.ObserveLine("singbox", "+0800 2026-12-09 02:10:02 INFO [1002 2ms] outbound/direct[direct]: outbound connection to example.com:443")

	// sing-box UDP packet connection with router reject.
	col.ObserveLine("singbox", "+0800 2026-12-09 02:10:03 INFO [1003 0ms] inbound/hysteria2[in-4]: [in-4:id:9] inbound packet connection from [2001:db8::5]:44000")
	col.ObserveLine("singbox", "+0800 2026-12-09 02:10:03 INFO [1003 1ms] inbound/hysteria2[in-4]: [in-4:id:9] inbound packet connection to blocked.test:443")
	col.ObserveLine("singbox", "+0800 2026-12-09 02:10:03 INFO [1003 2ms] router: match[1] domain_suffix=blocked.test => reject")

	// Xray accepted TCP + IPv6 UDP + ignored api-in.
	col.ObserveLine("xray", "2026/12/09 02:10:04.123456 from tcp:203.0.113.8:40111 accepted tcp:api.openai.com:443 [in-5 >> unlock-0] email: in-5:id:7")
	col.ObserveLine("xray", "2026/12/09 02:10:04.223456 from [2001:db8::9]:51000 accepted udp:[2606:4700:4700::1111]:53 [in-5 -> direct] email: in-5:YWxpY2U")
	col.ObserveLine("xray", "2026/12/09 02:10:04.323456 from 127.0.0.1:50000 accepted tcp:127.0.0.1:10085 [api-in -> api] email: api-in:id:1")

	entries := col.Drain(100)
	if len(entries) != 4 {
		t.Fatalf("expected 4 aggregated entries, got %d: %+v", len(entries), entries)
	}

	byTarget := map[string]struct {
		kernel, net, out, src, ident string
		uid                          int64
		port, hits                   int
	}{}
	for _, e := range entries {
		byTarget[e.TargetHost] = struct {
			kernel, net, out, src, ident string
			uid                          int64
			port, hits                   int
		}{e.KernelType, e.Network, e.Outbound, e.SourceIP, e.UserIdentifier, e.UserID, e.TargetPort, e.HitCount}
	}

	if got := byTarget["example.com"]; got.kernel != "singbox" || got.uid != 7 || got.hits != 2 || got.src != "198.51.100.10" || got.port != 443 || got.out != "direct" {
		t.Fatalf("unexpected singbox example.com entry: %+v", got)
	}
	if got := byTarget["blocked.test"]; got.kernel != "singbox" || got.uid != 9 || got.net != "udp" || got.out != "reject" || got.src != "2001:db8::5" {
		t.Fatalf("unexpected singbox blocked.test entry: %+v", got)
	}
	if got := byTarget["api.openai.com"]; got.kernel != "xray" || got.uid != 7 || got.out != "unlock-0" || got.src != "203.0.113.8" || got.port != 443 {
		t.Fatalf("unexpected xray api.openai.com entry: %+v", got)
	}
	if got := byTarget["2606:4700:4700::1111"]; got.kernel != "xray" || got.ident != "alice" || got.net != "udp" || got.port != 53 {
		t.Fatalf("unexpected xray IPv6 entry: %+v", got)
	}
	if second := col.Drain(100); len(second) != 0 {
		t.Fatalf("expected empty second drain, got %+v", second)
	}
}

func TestAccessDeliveryRetainsUncommittedBatch(t *testing.T) {
	d := accessDelivery{pending: []p.AccessLogEntry{{KernelType: "xray", TargetHost: "example.org"}}}
	var sent p.Envelope
	send := func(env p.Envelope) error { sent = env; return nil }
	if err := d.send(nil, true, func(p.Envelope) error { return errors.New("offline") }); err == nil {
		t.Fatal("missing transport error")
	}
	id := d.id
	if err := d.send(nil, true, send); err != nil || id == "" || id != sent.RequestID {
		t.Fatal("changed batch after reconnect", err)
	}
	rejected, _ := p.NewEnvelope(p.AccessLogCommitted, id, p.CommandAckPayload{OK: false})
	d.accept(rejected)
	stats := map[string]p.AccessLogStats{}
	d.report(stats)
	if stats["xray"].Queued != 1 || stats["xray"].DeliveryErrors != 2 {
		t.Fatalf("missing retry metrics: %+v", stats)
	}
	if err := d.send(nil, true, send); err != nil || sent.RequestID != id {
		t.Fatal("lost batch after rejection", err)
	}
	accepted, _ := p.NewEnvelope(p.AccessLogCommitted, id, p.CommandAckPayload{OK: true})
	d.accept(accepted)
	if len(d.pending) != 0 || d.id != "" {
		t.Fatal("committed batch retained")
	}
	d.pending = []p.AccessLogEntry{{KernelType: "xray"}}
	if err := d.send(nil, false, send); err != nil || sent.RequestID != "" || len(d.pending) != 0 {
		t.Fatal("legacy delivery", err)
	}
}

func TestLogReplyBoundsEscapedPayload(t *testing.T) {
	lines := make([]string, 500)
	for i := range lines {
		lines[i] = strings.Repeat("<&>", 1024)
	}
	lines[len(lines)-1] = "newest"
	reply, err := logReply("request", lines)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(reply)
	if err != nil || len(raw)+1 > p.MaxAgentMessageBytes {
		t.Fatalf("reply size %d: %v", len(raw), err)
	}
	var ack p.LogsAckPayload
	if err := json.Unmarshal(reply.Payload, &ack); err != nil || !ack.OK || !ack.Truncated || len(ack.Lines) == 0 || ack.Lines[len(ack.Lines)-1] != "newest" {
		t.Fatalf("tail missing: %v", err)
	}
}
