package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

var (
	realityProbeSlots = make(chan struct{}, 2)

	egressCountryMu  sync.Mutex
	egressCountryVal string
	egressCountryAt  time.Time

	countryLookupURLs = []string{
		"https://ipinfo.io/country",
		"https://ifconfig.co/country-iso",
	}
	realityProbeDialPort = "443"
	realityProbeRootCAs  *x509.CertPool
)

const egressCountryTTL = 6 * time.Hour

func mapCountryToRegion(cc string) string {
	switch cc {
	case "US", "CA", "JP", "HK", "SG", "TW", "KR", "GB":
		return cc
	case "DE", "NL", "FR", "CH", "AT", "SE", "FI", "PL", "IT", "ES", "LU", "IE", "NO", "DK", "BE", "CZ", "PT", "RO", "HU", "BG", "GR", "SK", "SI", "HR", "EE", "LV", "LT":
		return "EU"
	default:
		return ""
	}
}

func detectEgressCountry(ctx context.Context) string {
	egressCountryMu.Lock()
	if egressCountryVal != "" && time.Since(egressCountryAt) < egressCountryTTL {
		cc := egressCountryVal
		egressCountryMu.Unlock()
		return cc
	}
	egressCountryMu.Unlock()

	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: (&net.Dialer{
				Timeout: 1500 * time.Millisecond,
			}).DialContext,
		},
	}
	for _, endpoint := range countryLookupURLs {
		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("User-Agent", "OrbisHub-Agent/1.0")
		resp, err := client.Do(req)
		if err != nil {
			cancel()
			continue
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32))
		resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		cc := sanitizeCountryCode(string(raw))
		if cc != "" {
			egressCountryMu.Lock()
			egressCountryVal = cc
			egressCountryAt = time.Now()
			egressCountryMu.Unlock()
			return cc
		}
	}
	return ""
}

func sanitizeCountryCode(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		if r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
			if b.Len() == 2 {
				break
			}
		}
	}
	if b.Len() != 2 {
		return ""
	}
	return b.String()
}

func validSNIDomain(host string) bool {
	if len(host) == 0 || len(host) > 253 || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	if net.ParseIP(host) != nil {
		return false
	}
	hasDot := false
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			ch := label[i]
			if !((ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-') {
				return false
			}
		}
		hasDot = true
	}
	return hasDot && strings.Contains(host, ".")
}

func handleRealitySNIProbe(ctx context.Context, raw json.RawMessage, allowLocal bool) p.ProbeRealitySNIAckPayload {
	var req p.ProbeRealitySNIPayload
	if err := json.Unmarshal(raw, &req); err != nil {
		return p.ProbeRealitySNIAckPayload{CommandAckPayload: p.CommandAckPayload{Error: "invalid reality SNI probe payload"}}
	}
	return probeRealitySNIs(ctx, req, allowLocal)
}

type sniProbeJob struct {
	domain string
	group  string
}

func probeRealitySNIs(ctx context.Context, req p.ProbeRealitySNIPayload, allowLocal bool) p.ProbeRealitySNIAckPayload {
	ack := p.ProbeRealitySNIAckPayload{}
	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 3000
	}
	if timeoutMs < 500 || timeoutMs > 10000 {
		ack.Error = "invalid timeout_ms"
		return ack
	}

	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var jobs []sniProbeJob
	seen := make(map[string]bool)
	addJob := func(domain, group string) {
		d := strings.ToLower(strings.TrimSpace(domain))
		if d == "" || seen[d] {
			return
		}
		seen[d] = true
		jobs = append(jobs, sniProbeJob{domain: d, group: group})
	}

	if req.DetectCountry {
		ack.Country = detectEgressCountry(ctx)
		ack.Region = mapCountryToRegion(ack.Country)
		if ack.Region != "" {
			for _, d := range req.RegionalPools[ack.Region] {
				addJob(d, "regional")
			}
		}
		for _, d := range req.GlobalPool {
			addJob(d, "global")
		}
	}
	for _, d := range req.Domains {
		group := "custom"
		if len(req.GlobalPool) > 0 && !req.DetectCountry {
			group = "regional"
		}
		addJob(d, group)
	}
	if !req.DetectCountry {
		for _, d := range req.GlobalPool {
			addJob(d, "global")
		}
	}
	if len(jobs) == 0 {
		ack.Error = "no domains to probe"
		return ack
	}
	if len(jobs) > 30 {
		ack.Error = "too many domains (max 30)"
		return ack
	}

	timeout := time.Duration(timeoutMs) * time.Millisecond
	results := make([]p.RealitySNIProbeResult, len(jobs))
	completed := make([]bool, len(jobs))
	work := make(chan int, len(jobs))
	for i := range jobs {
		work <- i
	}
	close(work)

	var wg sync.WaitGroup
	for range min(len(jobs), 10) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range work {
				if ctx.Err() != nil {
					return
				}
				results[i] = probeSingleRealitySNI(ctx, jobs[i], timeout, req.CheckHTTP, allowLocal)
				completed[i] = ctx.Err() == nil
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		if !slices.Contains(completed, true) {
			ack.Error = err.Error()
			return ack
		}
		for i, done := range completed {
			if !done {
				results[i] = p.RealitySNIProbeResult{Domain: jobs[i].domain, Group: jobs[i].group, Error: "timeout"}
			}
		}
	}
	ack.OK = true
	ack.ProbedAt = time.Now().Unix()
	ack.Results = results
	return ack
}

func tlsVersionName(v uint16) string {
	switch v {
	case tls.VersionTLS13:
		return "TLSv1.3"
	case tls.VersionTLS12:
		return "TLSv1.2"
	case tls.VersionTLS11:
		return "TLSv1.1"
	case tls.VersionTLS10:
		return "TLSv1.0"
	default:
		return "unknown"
	}
}

func probeSingleRealitySNI(ctx context.Context, job sniProbeJob, timeout time.Duration, checkHTTP, allowLocal bool) p.RealitySNIProbeResult {
	res := p.RealitySNIProbeResult{
		Domain: job.domain,
		Group:  job.group,
	}
	if !allowLocal && !validSNIDomain(job.domain) {
		res.Error = "invalid domain"
		return res
	}

	if checkHTTP {
		if probeRealityHTTPHead(ctx, &res, min(timeout, 2500*time.Millisecond), allowLocal) {
			return res
		}
	}
	dialer := &net.Dialer{Timeout: timeout}
	if !allowLocal {
		dialer.Control = checkProbeAddress
	}
	addr := net.JoinHostPort(job.domain, realityProbeDialPort)
	tlsCfg := &tls.Config{
		ServerName: job.domain,
		NextProtos: []string{"h2", "http/1.1"},
		MinVersion: tls.VersionTLS12,
		RootCAs:    realityProbeRootCAs,
	}

	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	rawConn, err := dialer.DialContext(probeCtx, "tcp", addr)
	if err != nil {
		if os.IsTimeout(err) || probeCtx.Err() != nil {
			res.Error = "timeout"
		} else {
			res.Error = err.Error()
		}
		return res
	}
	if remote, ok := rawConn.RemoteAddr().(*net.TCPAddr); ok && remote.IP != nil {
		res.ResolvedIP = remote.IP.String()
	}

	tlsConn := tls.Client(rawConn, tlsCfg)
	if err := tlsConn.HandshakeContext(probeCtx); err != nil {
		rawConn.Close()
		if os.IsTimeout(err) || probeCtx.Err() != nil {
			res.Error = "tls handshake timeout"
		} else {
			res.Error = err.Error()
		}
		return res
	}
	elapsed := time.Since(start)
	state := tlsConn.ConnectionState()
	tlsConn.Close()

	setRealityTLS(&res, state, elapsed)
	return res
}

func setRealityTLS(res *p.RealitySNIProbeResult, state tls.ConnectionState, elapsed time.Duration) {
	res.RTTMs = max(1, int64(math.Round(float64(elapsed)/float64(time.Millisecond))))
	res.TLSVersion = tlsVersionName(state.Version)
	res.ALPN = state.NegotiatedProtocol
	res.OK = state.Version == tls.VersionTLS13 && res.ALPN == "h2"
}

func probeRealityHTTPHead(ctx context.Context, res *p.RealitySNIProbeResult, timeout time.Duration, allowLocal bool) bool {
	dialer := &net.Dialer{Timeout: timeout}
	if !allowLocal {
		dialer.Control = checkProbeAddress
	}
	tr := &http.Transport{
		DisableKeepAlives: true, ForceAttemptHTTP2: true,
		TLSClientConfig:     &tls.Config{RootCAs: realityProbeRootCAs, MinVersion: tls.VersionTLS12},
		DialContext:         dialer.DialContext,
		TLSHandshakeTimeout: timeout,
	}
	if port := realityProbeDialPort; port != "443" {
		tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(host, port))
		}
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodHead, "https://"+res.Domain+"/", nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	// Trace callbacks may outlive Do when a dial is canceled.
	var mu sync.Mutex
	var state tls.ConnectionState
	var elapsed time.Duration
	var remoteIP string
	start := time.Now()
	trace := &httptrace.ClientTrace{
		TLSHandshakeDone: func(cs tls.ConnectionState, err error) {
			if err == nil {
				mu.Lock()
				state = cs
				elapsed = time.Since(start)
				mu.Unlock()
			}
		},
		GotConn: func(info httptrace.GotConnInfo) {
			if addr, ok := info.Conn.RemoteAddr().(*net.TCPAddr); ok {
				mu.Lock()
				remoteIP = addr.IP.String()
				mu.Unlock()
			}
		},
	}
	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(req.Context(), trace)))
	mu.Lock()
	if resp != nil && resp.TLS != nil {
		state = *resp.TLS
		if elapsed <= 0 {
			elapsed = time.Since(start)
		}
	}
	handshakeOK := state.HandshakeComplete
	if handshakeOK {
		setRealityTLS(res, state, elapsed)
		res.ResolvedIP = remoteIP
	}
	mu.Unlock()
	if err != nil {
		if !handshakeOK {
			if os.IsTimeout(err) || reqCtx.Err() != nil {
				res.Error = "timeout"
			} else {
				res.Error = err.Error()
			}
		}
		return true
	}
	resp.Body.Close()
	res.HTTPStatus = resp.StatusCode
	res.IsRedirect = resp.StatusCode >= 300 && resp.StatusCode < 400
	if resp.Header.Get("Cf-Ray") != "" || strings.Contains(strings.ToLower(resp.Header.Get("Server")), "cloudflare") {
		res.IsCloudflare = true
	}
	return res.TLSVersion != ""
}
