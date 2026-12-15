package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

var ipDetectSlots = make(chan struct{}, 2)

type ipDetectSources struct {
	V4 []string
	V6 []string
}

func defaultIPDetectSources() ipDetectSources {
	return ipDetectSources{
		V4: []string{
			"https://1.1.1.1/cdn-cgi/trace",
			"https://api4.ipify.org",
			"https://ipv4.icanhazip.com",
		},
		V6: []string{
			"https://[2606:4700:4700::1111]/cdn-cgi/trace",
			"https://api6.ipify.org",
			"https://ipv6.icanhazip.com",
		},
	}
}

func handleDetectPublicIP(parent context.Context, raw json.RawMessage) p.DetectPublicIPAckPayload {
	var req p.DetectPublicIPPayload
	if len(raw) > 0 && json.Unmarshal(raw, &req) != nil {
		return p.DetectPublicIPAckPayload{CommandAckPayload: p.CommandAckPayload{Error: "invalid IP detect request"}}
	}
	return detectPublicIPWithPolicy(parent, req, defaultIPDetectSources(), false)
}

func detectPublicIP(parent context.Context, req p.DetectPublicIPPayload, sources ipDetectSources) p.DetectPublicIPAckPayload {
	return detectPublicIPWithPolicy(parent, req, sources, true)
}

func detectPublicIPWithPolicy(parent context.Context, req p.DetectPublicIPPayload, sources ipDetectSources, allowLocal bool) p.DetectPublicIPAckPayload {
	timeout := 5 * time.Second
	if req.TimeoutMs >= 1000 && req.TimeoutMs <= 15000 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()

	family := strings.ToLower(strings.TrimSpace(req.Family))
	if family == "" {
		family = "dual"
	}
	var v4, v6 string
	var wg sync.WaitGroup

	queryFamily := func(network string, urls []string, wantV6 bool, dst *string) {
		defer wg.Done()
		client, err := makeProbeHTTPClient("", network, timeout, allowLocal)
		if err != nil {
			return
		}
		defer client.CloseIdleConnections()
		for _, u := range urls {
			code, _, _, body, _, err := probeHTTPGet(ctx, client, u)
			if err != nil || code != 200 {
				continue
			}
			var candidate string
			if strings.Contains(body, "ip=") {
				candidate = strings.TrimSpace(parseCFTrace(body)["ip"])
			} else {
				candidate = strings.TrimSpace(body)
			}
			addr, err := netip.ParseAddr(candidate)
			if err != nil || !addr.IsGlobalUnicast() || addr.IsPrivate() {
				continue
			}
			addr = addr.Unmap()
			if addr.Is6() != wantV6 {
				continue
			}
			*dst = addr.String()
			return
		}
	}

	if family == "ipv4" || family == "dual" {
		wg.Add(1)
		go queryFamily("tcp4", sources.V4, false, &v4)
	}
	if family == "ipv6" || family == "dual" {
		wg.Add(1)
		go queryFamily("tcp6", sources.V6, true, &v6)
	}
	wg.Wait()

	if v4 == "" && v6 == "" {
		return p.DetectPublicIPAckPayload{
			CommandAckPayload: p.CommandAckPayload{Error: "unable to detect public IP address"},
			DetectedAt:        time.Now().Unix(),
		}
	}
	return p.DetectPublicIPAckPayload{
		CommandAckPayload: p.CommandAckPayload{OK: true},
		IPv4:              v4,
		IPv6:              v6,
		DetectedAt:        time.Now().Unix(),
	}
}

// Keep unused imports guard happy if refactored.
var _ = io.Discard
var _ = http.StatusOK
