package agent

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

var unlockProbeSlots = make(chan struct{}, 2)

type unlockProbeEndpoints struct {
	TraceV4           string
	TraceV6           string
	IPMetaURL         string // %s replaced by IP (ipwho.is format)
	IPMetaFallbackURL string // %s replaced by IP (ipapi.co format)
	OpenAITrace       string
	OpenAIAPI         string
	ClaudeTrace       string
	ClaudeHome        string
	GeminiHome        string
	NetflixOrig       string
	NetflixFull       string
	DisneyHome        string
	YouTubePrem       string
	TikTokHome        string
}

func defaultUnlockEndpoints() unlockProbeEndpoints {
	return unlockProbeEndpoints{
		TraceV4:           "https://1.1.1.1/cdn-cgi/trace",
		TraceV6:           "https://[2606:4700:4700::1111]/cdn-cgi/trace",
		IPMetaURL:         "https://ipwho.is/%s",
		IPMetaFallbackURL: "https://ipapi.co/%s/json/",
		OpenAITrace:       "https://chatgpt.com/cdn-cgi/trace",
		OpenAIAPI:         "https://api.openai.com/v1/models",
		ClaudeTrace:       "https://claude.ai/cdn-cgi/trace",
		ClaudeHome:        "https://claude.ai/login",
		GeminiHome:        "https://gemini.google.com/",
		NetflixOrig:       "https://www.netflix.com/title/80018499",
		NetflixFull:       "https://www.netflix.com/title/70143836",
		DisneyHome:        "https://www.disneyplus.com/",
		YouTubePrem:       "https://www.youtube.com/premium",
		TikTokHome:        "https://www.tiktok.com/",
	}
}

const probeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

func handleUnlockProbe(parent context.Context, raw json.RawMessage) p.ProbeUnlockAckPayload {
	var req p.ProbeUnlockPayload
	if len(raw) > 0 && json.Unmarshal(raw, &req) != nil {
		return p.ProbeUnlockAckPayload{CommandAckPayload: p.CommandAckPayload{Error: "invalid unlock probe request"}}
	}
	res, err := runUnlockProbeWithPolicy(parent, req, defaultUnlockEndpoints(), false)
	if err != nil {
		return p.ProbeUnlockAckPayload{CommandAckPayload: p.CommandAckPayload{Error: err.Error()}}
	}
	return p.ProbeUnlockAckPayload{
		CommandAckPayload: p.CommandAckPayload{OK: true},
		Result:            res,
	}
}

func dialSOCKS5(ctx context.Context, proxyAddr, user, pass, targetAddr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 6 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	// Greeting
	methods := []byte{0x05, 0x01, 0x00}
	if user != "" || pass != "" {
		methods = []byte{0x05, 0x02, 0x00, 0x02}
	}
	if _, err := conn.Write(methods); err != nil {
		conn.Close()
		return nil, err
	}
	var resp [2]byte
	if _, err := io.ReadFull(conn, resp[:]); err != nil {
		conn.Close()
		return nil, err
	}
	if resp[0] != 0x05 {
		conn.Close()
		return nil, errors.New("invalid SOCKS5 greeting response")
	}
	switch resp[1] {
	case 0x00:
	case 0x02:
		if len(user) > 255 || len(pass) > 255 {
			conn.Close()
			return nil, errors.New("SOCKS5 credentials too long")
		}
		buf := make([]byte, 0, 3+len(user)+len(pass))
		buf = append(buf, 0x01, byte(len(user)))
		buf = append(buf, user...)
		buf = append(buf, byte(len(pass)))
		buf = append(buf, pass...)
		if _, err := conn.Write(buf); err != nil {
			conn.Close()
			return nil, err
		}
		if _, err := io.ReadFull(conn, resp[:]); err != nil || resp[1] != 0x00 {
			conn.Close()
			return nil, errors.New("SOCKS5 authentication failed")
		}
	default:
		conn.Close()
		return nil, errors.New("SOCKS5 auth method rejected")
	}
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		conn.Close()
		return nil, err
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		conn.Close()
		return nil, errors.New("invalid target port")
	}
	reqBuf := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			reqBuf = append(reqBuf, 0x01)
			reqBuf = append(reqBuf, ip4...)
		} else {
			reqBuf = append(reqBuf, 0x04)
			reqBuf = append(reqBuf, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			conn.Close()
			return nil, errors.New("target host too long")
		}
		reqBuf = append(reqBuf, 0x03, byte(len(host)))
		reqBuf = append(reqBuf, host...)
	}
	reqBuf = binary.BigEndian.AppendUint16(reqBuf, uint16(portNum))
	if _, err := conn.Write(reqBuf); err != nil {
		conn.Close()
		return nil, err
	}
	var head [4]byte
	if _, err := io.ReadFull(conn, head[:]); err != nil {
		conn.Close()
		return nil, err
	}
	if head[1] != 0x00 {
		conn.Close()
		return nil, fmt.Errorf("SOCKS5 connect error code %d", head[1])
	}
	var skip int
	switch head[3] {
	case 0x01:
		skip = 4 + 2
	case 0x04:
		skip = 16 + 2
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			conn.Close()
			return nil, err
		}
		skip = int(l[0]) + 2
	default:
		conn.Close()
		return nil, errors.New("unexpected SOCKS5 address type")
	}
	if _, err := io.CopyN(io.Discard, conn, int64(skip)); err != nil {
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func makeProbeHTTPClient(proxyURL string, network string, timeout time.Duration, allowLocal bool) (*http.Client, error) {
	tr := &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
	}
	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil {
			return nil, err
		}
		switch u.Scheme {
		case "http", "https":
			tr.Proxy = http.ProxyURL(u)
		case "socks5", "socks5h":
			user := ""
			pass := ""
			if u.User != nil {
				user = u.User.Username()
				pass, _ = u.User.Password()
			}
			tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
				return dialSOCKS5(ctx, u.Host, user, pass, addr)
			}
		default:
			return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
		}
	} else {
		dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
		if !allowLocal {
			dialer.Control = func(_, address string, _ syscall.RawConn) error {
				host, _, err := net.SplitHostPort(address)
				if err != nil {
					return err
				}
				addr, err := netip.ParseAddr(host)
				if err != nil || model.IsBlockedPublicAddr(addr) {
					return errors.New("blocked non-public probe destination")
				}
				return nil
			}
		}
		if network != "" {
			tr.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			}
		} else {
			tr.DialContext = dialer.DialContext
		}
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return http.ErrUseLastResponse
			}
			if !allowLocal && req.URL.Scheme != "https" {
				return errors.New("refused non-HTTPS probe redirect")
			}
			return nil
		},
	}, nil
}

func probeHTTPGetLimit(ctx context.Context, client *http.Client, target string, maxBytes int64) (int, http.Header, string, string, int64, error) {
	if maxBytes <= 0 {
		maxBytes = 128 << 10
	}
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, "", "", 0, err
	}
	req.Header.Set("User-Agent", probeUA)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := client.Do(req)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		return 0, nil, "", "", elapsed, err
	}
	defer resp.Body.Close()
	finalURL := ""
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	return resp.StatusCode, resp.Header, finalURL, string(bodyBytes), elapsed, nil
}

func probeHTTPGet(ctx context.Context, client *http.Client, target string) (int, http.Header, string, string, int64, error) {
	return probeHTTPGetLimit(ctx, client, target, 128<<10)
}

func parseCFTrace(body string) map[string]string {
	out := make(map[string]string)
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		if k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "="); ok {
			out[k] = v
		}
	}
	return out
}

func classifyIPType(hosting bool, isp, org string) string {
	lowOrg := strings.ToLower(isp + " " + org)
	if hosting ||
		strings.Contains(lowOrg, "cloud") || strings.Contains(lowOrg, "hosting") ||
		strings.Contains(lowOrg, "datacenter") || strings.Contains(lowOrg, "amazon") ||
		strings.Contains(lowOrg, "google") || strings.Contains(lowOrg, "digitalocean") ||
		strings.Contains(lowOrg, "vultr") || strings.Contains(lowOrg, "linode") ||
		strings.Contains(lowOrg, "ovh") || strings.Contains(lowOrg, "hetzner") ||
		strings.Contains(lowOrg, "alibaba") || strings.Contains(lowOrg, "tencent") ||
		strings.Contains(lowOrg, "oracle") || strings.Contains(lowOrg, "microsoft") {
		return "hosting"
	}
	if strings.TrimSpace(isp) != "" || strings.TrimSpace(org) != "" {
		return "isp"
	}
	return "unknown"
}

func fetchEgressIP(ctx context.Context, client *http.Client, traceURL, metaTmpl, fallbackTmpl string) *model.EgressIPInfo {
	code, _, _, body, _, err := probeHTTPGet(ctx, client, traceURL)
	if err != nil || code != 200 {
		return nil
	}
	kv := parseCFTrace(body)
	ipStr := strings.TrimSpace(kv["ip"])
	if _, err := netip.ParseAddr(ipStr); err != nil {
		return nil
	}
	info := &model.EgressIPInfo{
		IP:          ipStr,
		CountryCode: strings.ToUpper(strings.TrimSpace(kv["loc"])),
		IPType:      "unknown",
	}
	enriched := false
	if metaTmpl != "" {
		metaURL := fmt.Sprintf(metaTmpl, url.PathEscape(ipStr))
		mc, _, _, mbody, _, merr := probeHTTPGet(ctx, client, metaURL)
		if merr == nil && mc == 200 {
			var parsed struct {
				Success     bool   `json:"success"`
				Country     string `json:"country"`
				CountryCode string `json:"country_code"`
				Region      string `json:"region"`
				City        string `json:"city"`
				Type        string `json:"type"`
				Connection  struct {
					ASN int    `json:"asn"`
					Org string `json:"org"`
					ISP string `json:"isp"`
				} `json:"connection"`
				Security struct {
					Hosting bool `json:"hosting"`
					Proxy   bool `json:"proxy"`
				} `json:"security"`
			}
			if json.Unmarshal([]byte(mbody), &parsed) == nil && parsed.Success {
				if parsed.Country != "" {
					info.Country = parsed.Country
				}
				if parsed.CountryCode != "" {
					info.CountryCode = strings.ToUpper(parsed.CountryCode)
				}
				info.Region = parsed.Region
				info.City = parsed.City
				if parsed.Connection.ASN > 0 {
					info.ASN = fmt.Sprintf("AS%d", parsed.Connection.ASN)
				}
				info.ISP = parsed.Connection.ISP
				info.Org = parsed.Connection.Org
				info.IPType = classifyIPType(parsed.Security.Hosting, info.ISP, info.Org)
				enriched = info.ASN != "" || info.ISP != "" || info.Country != ""
			}
		}
	}
	if !enriched && fallbackTmpl != "" {
		fbURL := fmt.Sprintf(fallbackTmpl, url.PathEscape(ipStr))
		fc, _, _, fbody, _, ferr := probeHTTPGet(ctx, client, fbURL)
		if ferr == nil && fc == 200 {
			var parsed struct {
				Error       bool   `json:"error"`
				CountryName string `json:"country_name"`
				CountryCode string `json:"country_code"`
				Region      string `json:"region"`
				City        string `json:"city"`
				ASN         string `json:"asn"`
				Org         string `json:"org"`
			}
			if json.Unmarshal([]byte(fbody), &parsed) == nil && !parsed.Error {
				if parsed.CountryName != "" {
					info.Country = parsed.CountryName
				}
				if parsed.CountryCode != "" {
					info.CountryCode = strings.ToUpper(parsed.CountryCode)
				}
				if parsed.Region != "" {
					info.Region = parsed.Region
				}
				if parsed.City != "" {
					info.City = parsed.City
				}
				if parsed.ASN != "" {
					info.ASN = strings.ToUpper(strings.TrimSpace(parsed.ASN))
				}
				if parsed.Org != "" {
					info.Org = parsed.Org
					info.ISP = parsed.Org
				}
				info.IPType = classifyIPType(false, info.ISP, info.Org)
			}
		}
	}
	return info
}

var (
	reNetflixRegion = regexp.MustCompile(`(?i)netflix\.com/([a-z]{2})(?:-en)?/title`)
	reYTGLLoc       = regexp.MustCompile(`"INNERTUBE_CONTEXT_GL":"([A-Z]{2})"`)
	reTikTokRegion  = regexp.MustCompile(`"region":"([A-Z]{2})"`)
)

var restrictedAICountries = map[string]bool{
	"CN": true, "HK": true, "MO": true, "RU": true, "BY": true, "IR": true, "KP": true, "SY": true, "CU": true,
}

func runUnlockProbe(parent context.Context, req p.ProbeUnlockPayload, ep unlockProbeEndpoints) (model.NodeUnlockProbe, error) {
	return runUnlockProbeWithPolicy(parent, req, ep, true)
}

func runUnlockProbeWithPolicy(parent context.Context, req p.ProbeUnlockPayload, ep unlockProbeEndpoints, allowLocal bool) (model.NodeUnlockProbe, error) {
	timeout := 6 * time.Second
	if req.TimeoutMs >= 1000 && req.TimeoutMs <= 15000 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(parent, 22*time.Second)
	defer cancel()

	via := strings.TrimSpace(req.Via)
	if via == "" {
		via = "direct"
	}
	proxyURL := strings.TrimSpace(req.ProxyURL)
	mainClient, err := makeProbeHTTPClient(proxyURL, "", timeout, allowLocal)
	if err != nil {
		return model.NodeUnlockProbe{}, err
	}
	defer mainClient.CloseIdleConnections()
	v4Client := mainClient
	var v6Client *http.Client
	if proxyURL == "" {
		v4Client, _ = makeProbeHTTPClient("", "tcp4", timeout, allowLocal)
		if v4Client != nil {
			defer v4Client.CloseIdleConnections()
		}
		v6Client, _ = makeProbeHTTPClient("", "tcp6", timeout, allowLocal)
		if v6Client != nil {
			defer v6Client.CloseIdleConnections()
		}
	}

	out := model.NodeUnlockProbe{
		CheckedAt: time.Now().Unix(),
		Via:       via,
		Services:  make([]model.UnlockServiceResult, 7),
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		out.IPv4 = fetchEgressIP(ctx, v4Client, ep.TraceV4, ep.IPMetaURL, ep.IPMetaFallbackURL)
	}()
	if v6Client != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out.IPv6 = fetchEgressIP(ctx, v6Client, ep.TraceV6, ep.IPMetaURL, ep.IPMetaFallbackURL)
		}()
	}

	checkers := []struct {
		idx int
		fn  func() model.UnlockServiceResult
	}{
		{0, func() model.UnlockServiceResult { return probeOpenAI(ctx, mainClient, ep) }},
		{1, func() model.UnlockServiceResult { return probeClaude(ctx, mainClient, ep) }},
		{2, func() model.UnlockServiceResult { return probeGemini(ctx, mainClient, ep) }},
		{3, func() model.UnlockServiceResult { return probeNetflix(ctx, mainClient, ep) }},
		{4, func() model.UnlockServiceResult { return probeDisney(ctx, mainClient, ep) }},
		{5, func() model.UnlockServiceResult { return probeYouTube(ctx, mainClient, ep) }},
		{6, func() model.UnlockServiceResult { return probeTikTok(ctx, mainClient, ep) }},
	}
	for _, c := range checkers {
		wg.Add(1)
		go func(idx int, fn func() model.UnlockServiceResult) {
			defer wg.Done()
			out.Services[idx] = fn()
		}(c.idx, c.fn)
	}
	wg.Wait()
	return out, nil
}

func probeOpenAI(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "openai", Name: "OpenAI / ChatGPT"}
	traceCode, _, _, traceBody, _, _ := probeHTTPGet(ctx, client, ep.OpenAITrace)
	if traceCode == 200 {
		res.Region = strings.ToUpper(strings.TrimSpace(parseCFTrace(traceBody)["loc"]))
	}
	code, _, _, body, ms, err := probeHTTPGet(ctx, client, ep.OpenAIAPI)
	res.LatencyMs = ms
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	low := strings.ToLower(body)
	if strings.Contains(low, "unsupported_country") || restrictedAICountries[res.Region] {
		res.Status = "blocked"
		res.Detail = "unsupported region"
		return res
	}
	if code == 401 || code == 200 {
		res.Status = "unlocked"
		return res
	}
	if code == 403 {
		res.Status = "blocked"
		res.Detail = "HTTP 403"
		return res
	}
	res.Status = "error"
	res.Detail = fmt.Sprintf("HTTP %d", code)
	return res
}

func probeClaude(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "claude", Name: "Claude"}
	traceCode, _, _, traceBody, ms, err := probeHTTPGet(ctx, client, ep.ClaudeTrace)
	res.LatencyMs = ms
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	if traceCode == 200 {
		res.Region = strings.ToUpper(strings.TrimSpace(parseCFTrace(traceBody)["loc"]))
	}
	if restrictedAICountries[res.Region] {
		res.Status = "blocked"
		res.Detail = "unsupported region"
		return res
	}
	code, hdr, finalURL, body, ms2, err := probeHTTPGet(ctx, client, ep.ClaudeHome)
	if ms2 > 0 {
		res.LatencyMs = ms2
	}
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	loc := strings.ToLower(hdr.Get("Location"))
	finalLow := strings.ToLower(finalURL)
	bodyLow := strings.ToLower(body)
	if strings.Contains(loc, "app-unavailable") || strings.Contains(finalLow, "app-unavailable") || strings.Contains(bodyLow, "app-unavailable-in-region") {
		res.Status = "blocked"
		res.Detail = "unavailable in region"
		return res
	}
	if code == 200 || code == 302 || code == 307 || code == 403 {
		// Cloudflare managed challenge on login still allows supported region unless blocked above.
		if code == 403 && strings.Contains(bodyLow, "unavailable") {
			res.Status = "blocked"
			res.Detail = "HTTP 403"
			return res
		}
		res.Status = "unlocked"
		return res
	}
	res.Status = "error"
	res.Detail = fmt.Sprintf("HTTP %d", code)
	return res
}

func probeGemini(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "gemini", Name: "Google Gemini"}
	code, hdr, finalURL, body, ms, err := probeHTTPGet(ctx, client, ep.GeminiHome)
	res.LatencyMs = ms
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	low := strings.ToLower(body)
	loc := strings.ToLower(hdr.Get("Location"))
	finalLow := strings.ToLower(finalURL)
	if strings.Contains(loc, "unsupported") || strings.Contains(finalLow, "unsupported") ||
		strings.Contains(low, "gemini isn't currently supported") || strings.Contains(low, "not available in your country") {
		res.Status = "blocked"
		res.Detail = "unsupported region"
		return res
	}
	if code == 200 || (code >= 300 && code < 400) {
		res.Status = "unlocked"
		return res
	}
	res.Status = "blocked"
	res.Detail = fmt.Sprintf("HTTP %d", code)
	return res
}

func probeNetflix(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "netflix", Name: "Netflix"}
	fullCode, fullHdr, _, _, ms, err := probeHTTPGet(ctx, client, ep.NetflixFull)
	res.LatencyMs = ms
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	extractRegion := func(h http.Header) string {
		if orig := h.Get("X-Originating-Url"); orig != "" {
			if m := reNetflixRegion.FindStringSubmatch(orig); len(m) == 2 {
				return strings.ToUpper(m[1])
			}
			return "US"
		}
		return ""
	}
	if fullCode == 200 {
		res.Status = "unlocked"
		res.Region = extractRegion(fullHdr)
		return res
	}
	origCode, origHdr, _, _, _, origErr := probeHTTPGet(ctx, client, ep.NetflixOrig)
	if origErr == nil && origCode == 200 {
		res.Status = "originals"
		res.Region = extractRegion(origHdr)
		res.Detail = "Originals only"
		return res
	}
	res.Status = "blocked"
	res.Detail = fmt.Sprintf("HTTP %d", fullCode)
	return res
}

func probeDisney(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "disney", Name: "Disney+"}
	code, hdr, finalURL, body, ms, err := probeHTTPGet(ctx, client, ep.DisneyHome)
	res.LatencyMs = ms
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	loc := strings.ToLower(hdr.Get("Location"))
	finalLow := strings.ToLower(finalURL)
	low := strings.ToLower(body)
	if strings.Contains(loc, "unavailable") || strings.Contains(finalLow, "unavailable") ||
		strings.Contains(low, "not available in your region") || code == 403 || code == 451 {
		res.Status = "blocked"
		res.Detail = fmt.Sprintf("HTTP %d", code)
		return res
	}
	if code == 200 || (code >= 300 && code < 400) {
		res.Status = "unlocked"
		return res
	}
	res.Status = "error"
	res.Detail = fmt.Sprintf("HTTP %d", code)
	return res
}

func probeYouTube(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "youtube", Name: "YouTube Premium"}
	code, _, _, body, ms, err := probeHTTPGetLimit(ctx, client, ep.YouTubePrem, 512<<10)
	res.LatencyMs = ms
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	if m := reYTGLLoc.FindStringSubmatch(body); len(m) == 2 {
		res.Region = m[1]
	}
	if res.Region == "CN" || strings.Contains(strings.ToLower(body), "premium is not available in your country") {
		res.Status = "blocked"
		res.Detail = "unavailable / CN"
		return res
	}
	if code == 200 {
		res.Status = "unlocked"
		return res
	}
	res.Status = "error"
	res.Detail = fmt.Sprintf("HTTP %d", code)
	return res
}

func probeTikTok(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "tiktok", Name: "TikTok"}
	code, _, _, body, ms, err := probeHTTPGet(ctx, client, ep.TikTokHome)
	res.LatencyMs = ms
	if err != nil {
		res.Status = "error"
		res.Detail = err.Error()
		return res
	}
	if m := reTikTokRegion.FindStringSubmatch(body); len(m) == 2 {
		res.Region = m[1]
	}
	if code == 403 || code == 451 || res.Region == "CN" || res.Region == "HK" {
		res.Status = "blocked"
		res.Detail = fmt.Sprintf("HTTP %d", code)
		return res
	}
	if code == 200 || (code >= 300 && code < 400) {
		res.Status = "unlocked"
		return res
	}
	res.Status = "error"
	res.Detail = fmt.Sprintf("HTTP %d", code)
	return res
}
