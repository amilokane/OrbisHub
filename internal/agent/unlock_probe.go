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
	IPMetaPrimaryURL  string // %s replaced by IP (ipapi.is format)
	IPMetaURL         string // %s replaced by IP (ipwho.is format)
	IPMetaFallbackURL string // %s replaced by IP (ipapi.co format)
	OpenAITrace       string
	OpenAIAPI         string
	OpenAIApp         string
	ClaudeTrace       string
	ClaudeHome        string
	ClaudeAPI         string
	GeminiHome        string
	NetflixOrig       string
	NetflixFull       string
	DisneyHome        string
	DisneyToken       string
	YouTubePrem       string
	TikTokHome        string
	TikTokAPI         string
}

func defaultUnlockEndpoints() unlockProbeEndpoints {
	return unlockProbeEndpoints{
		TraceV4:           "https://1.1.1.1/cdn-cgi/trace",
		TraceV6:           "https://[2606:4700:4700::1111]/cdn-cgi/trace",
		IPMetaPrimaryURL:  "https://api.ipapi.is/?q=%s",
		IPMetaURL:         "https://ipwho.is/%s",
		IPMetaFallbackURL: "https://ipapi.co/%s/json/",
		OpenAITrace:       "https://chatgpt.com/cdn-cgi/trace",
		OpenAIAPI:         "https://api.openai.com/v1/models",
		OpenAIApp:         "https://ios.chat.openai.com/public-api/mobile/server_status/v1",
		ClaudeTrace:       "https://claude.ai/cdn-cgi/trace",
		ClaudeHome:        "https://claude.ai/login",
		ClaudeAPI:         "https://claude.ai/api/organizations",
		GeminiHome:        "https://gemini.google.com/",
		NetflixOrig:       "https://www.netflix.com/title/80018499",
		NetflixFull:       "https://www.netflix.com/title/70143836",
		DisneyHome:        "https://www.disneyplus.com/",
		DisneyToken:       "https://disney.api.edge.bamgrid.com/token",
		YouTubePrem:       "https://www.youtube.com/premium",
		TikTokHome:        "https://www.tiktok.com/",
		TikTokAPI:         "https://www.tiktok.com/api/v1/item_list/",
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

func dialSOCKS5(ctx context.Context, proxyAddr, user, pass, targetAddr string, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = 6 * time.Second
	}
	d := &net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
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
	if ctx.Err() != nil {
		conn.Close()
		return nil, ctx.Err()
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
				return dialSOCKS5(ctx, u.Host, user, pass, addr, timeout)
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

type probeResponse struct {
	code     int
	header   http.Header
	finalURL string
	hops     string
	cookies  string
	body     string
	ms       int64
	err      error
}

func probeRequest(ctx context.Context, client *http.Client, method, target string, maxBytes int64) probeResponse {
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return probeResponse{err: err}
	}
	req.Header.Set("User-Agent", probeUA)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := client.Do(req)
	result := probeResponse{ms: time.Since(start).Milliseconds(), err: err}
	if err != nil {
		return result
	}
	defer resp.Body.Close()
	result.code, result.header = resp.StatusCode, resp.Header
	if resp.Request != nil && resp.Request.URL != nil {
		result.finalURL = resp.Request.URL.String()
		// A region cookie or a denial redirect can precede the final landing page.
		for prev := resp.Request.Response; prev != nil && prev.Request != nil; prev = prev.Request.Response {
			result.hops += " " + prev.Header.Get("Location")
			result.cookies += ";" + strings.Join(prev.Header.Values("Set-Cookie"), ";")
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	result.body, result.err = string(body), err
	return result
}

func probeHTTPGet(ctx context.Context, client *http.Client, target string) (int, http.Header, string, string, int64, error) {
	r := probeRequest(ctx, client, http.MethodGet, target, 128<<10)
	return r.code, r.header, r.finalURL, r.body, r.ms, r.err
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

var (
	reHostingOrg = regexp.MustCompile(`(?i)cloud|hosting|data[ -]?cent(?:er|re)|colocation|servers?|vps|\b(?:idc|networks?|global|labs)\b|` +
		`amazon|google|digitalocean|vultr|linode|ovh|hetzner|alibaba|tencent|oracle|microsoft|netlab|\bdmit|racknerd|contabo|m247|` +
		`leaseweb|xtom|misaka|choopa|akamai|equinix|zenlayer|g-?core|stark|datapacket|hosthatch|claw|bandwagon|it7|` +
		`sharktech|psychz|cogent|hurricane electric|packethub`)
	reAccessISP = regexp.MustCompile(`(?i)\b(?:kddi|comcast|verizon|at&t|t-mobile|charter communications|` +
		`deutsche telekom|ntt east|ntt west|china telecom|china unicom|china mobile)\b`)
)

func classifyIPType(hosting bool, isp, org string, providerTypes ...string) string {
	if hosting || reHostingOrg.MatchString(isp) || reHostingOrg.MatchString(org) {
		return "hosting"
	}
	result := "unknown"
	for _, kind := range providerTypes {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "hosting":
			return "hosting"
		case "isp":
			result = "isp"
		}
	}
	return result
}

func probeCountry(raw string) string {
	cc := strings.ToUpper(strings.TrimSpace(raw))
	if len(cc) != 2 || cc[0] < 'A' || cc[0] > 'Z' || cc[1] < 'A' || cc[1] > 'Z' || cc == "XX" || cc == "ZZ" {
		return ""
	}
	return cc
}

func fetchEgressIP(ctx context.Context, client *http.Client, traceURL string, ep unlockProbeEndpoints) *model.EgressIPInfo {
	code, _, _, body, _, err := probeHTTPGet(ctx, client, traceURL)
	if err != nil || code != 200 {
		return nil
	}
	kv := parseCFTrace(body)
	ip := strings.TrimSpace(kv["ip"])
	addr, err := netip.ParseAddr(ip)
	if err != nil || addr.Zone() != "" {
		return nil
	}
	info := &model.EgressIPInfo{IP: ip, CountryCode: probeCountry(kv["loc"]), IPType: "unknown"}
	lookup := func(tmpl string, dst any) bool {
		if tmpl == "" {
			return false
		}
		code, _, _, body, _, err := probeHTTPGet(ctx, client, fmt.Sprintf(tmpl, url.PathEscape(ip)))
		return err == nil && code == 200 && json.Unmarshal([]byte(body), dst) == nil
	}
	setLocation := func(country, cc, region, city string) {
		info.Country, info.Region, info.City = country, region, city
		if cc = probeCountry(cc); cc != "" {
			info.CountryCode = cc
		}
	}
	// A missing hosting flag isn't evidence of residential service. Even an
	// explicit false only supports a known access ISP, not any named business.
	classify := func(dc *bool, mobile, masked bool, types ...string) string {
		if mobile || (dc != nil && !*dc && !masked && reAccessISP.MatchString(info.ISP+" "+info.Org)) {
			types = append(types, "isp")
		}
		return classifyIPType(dc != nil && *dc, info.ISP, info.Org, types...)
	}
	var primary struct {
		Error      json.RawMessage `json:"error"`
		IP         string          `json:"ip"`
		Datacenter *bool           `json:"is_datacenter"`
		Mobile     bool            `json:"is_mobile"`
		Proxy      bool            `json:"is_proxy"`
		VPN        bool            `json:"is_vpn"`
		ASN        struct {
			ASN  int    `json:"asn"`
			Org  string `json:"org"`
			Type string `json:"type"`
		} `json:"asn"`
		Company struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"company"`
		Location struct {
			Country     string `json:"country"`
			CountryCode string `json:"country_code"`
			State       string `json:"state"`
			City        string `json:"city"`
		} `json:"location"`
	}
	if lookup(ep.IPMetaPrimaryURL, &primary) && (primary.Error == nil || string(primary.Error) == "false" || string(primary.Error) == "null") {
		// Never enrich the trace with a provider's own default (requester) IP.
		if reported, err := netip.ParseAddr(primary.IP); primary.IP == "" || (err == nil && reported == addr) {
			info.ISP, info.Org = primary.Company.Name, primary.ASN.Org
			if info.ISP == "" {
				info.ISP = info.Org
			}
			if primary.ASN.ASN > 0 {
				info.ASN = fmt.Sprintf("AS%d", primary.ASN.ASN)
			}
			info.IPType = classify(primary.Datacenter, primary.Mobile, primary.Proxy || primary.VPN, primary.ASN.Type, primary.Company.Type)
			loc := primary.Location
			setLocation(loc.Country, loc.CountryCode, loc.State, loc.City)
			if info.IPType != "unknown" || info.ASN != "" || info.ISP != "" {
				return info
			}
		}
	}
	var who struct {
		Success     bool   `json:"success"`
		Country     string `json:"country"`
		CountryCode string `json:"country_code"`
		Region      string `json:"region"`
		City        string `json:"city"`
		Connection  struct {
			ASN int    `json:"asn"`
			Org string `json:"org"`
			ISP string `json:"isp"`
		} `json:"connection"`
		Security struct {
			Hosting *bool `json:"hosting"`
		} `json:"security"`
	}
	if lookup(ep.IPMetaURL, &who) && who.Success {
		setLocation(who.Country, who.CountryCode, who.Region, who.City)
		if who.Connection.ASN > 0 {
			info.ASN = fmt.Sprintf("AS%d", who.Connection.ASN)
		}
		info.ISP, info.Org = who.Connection.ISP, who.Connection.Org
		info.IPType = classify(who.Security.Hosting, false, false)
		if info.IPType != "unknown" || info.ASN != "" || info.ISP != "" || info.Org != "" {
			return info
		}
	}
	var fallback struct {
		Error       bool   `json:"error"`
		CountryName string `json:"country_name"`
		CountryCode string `json:"country_code"`
		Region      string `json:"region"`
		City        string `json:"city"`
		ASN         string `json:"asn"`
		Org         string `json:"org"`
	}
	if lookup(ep.IPMetaFallbackURL, &fallback) && !fallback.Error {
		setLocation(fallback.CountryName, fallback.CountryCode, fallback.Region, fallback.City)
		info.ASN = strings.ToUpper(strings.TrimSpace(fallback.ASN))
		info.ISP, info.Org = fallback.Org, fallback.Org
		info.IPType = classifyIPType(false, info.ISP, info.Org)
	}
	return info
}

var (
	reNetflixRegion = regexp.MustCompile(`(?i)netflix\.com/([a-z]{2})(?:-[a-z]{2})?/title`)
	reYTGLLoc       = regexp.MustCompile(`(?i)"INNERTUBE_CONTEXT_GL"\s*:\s*"([a-z]{2})"`)
	reCountryCode   = regexp.MustCompile(`(?i)\b(?:country_?code|gl)["']?\s*[:=]\s*["']?([a-z]{2})\b`)
	reGeminiBefore  = regexp.MustCompile(`(?i)["']([a-z]{2})["']\s*,\s*2\s*,\s*1\s*,\s*200\s*,`)
	reGeminiAfter   = regexp.MustCompile(`(?i),\s*2\s*,\s*1\s*,\s*200\s*,\s*["']([a-z]{2})["']`)
	reDisneyLocale  = regexp.MustCompile(`(?i)(?:^|/)[a-z]{2}-([a-z]{2})(?:/|$)`)
	reDisneyBlocked = regexp.MustCompile(`(?i)\binSupportedLocation["']?\s*[:=]\s*["']?false\b`)
	reDisneyAllowed = regexp.MustCompile(`(?i)\binSupportedLocation["']?\s*[:=]\s*["']?true\b`)
	reTikTokRegion  = regexp.MustCompile(`(?i)\b(?:region|store-idc-country|store-country-code)["']?\s*[:=]\s*["']?([a-z]{2})\b`)
	reTikTokVerify  = regexp.MustCompile(`(?i)\b(?:captcha|verify|verification required|security check)\b`)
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
		if direct, err := makeProbeHTTPClient("", "tcp4", timeout, allowLocal); err == nil && direct != nil {
			v4Client = direct
			defer v4Client.CloseIdleConnections()
		}
		v6Client, _ = makeProbeHTTPClient("", "tcp6", timeout, allowLocal)
		if v6Client != nil {
			defer v6Client.CloseIdleConnections()
		}
	}

	checkers := []func(context.Context, *http.Client, unlockProbeEndpoints) model.UnlockServiceResult{
		probeOpenAI, probeClaude, probeGemini, probeNetflix, probeDisney, probeYouTube, probeTikTok,
	}
	out := model.NodeUnlockProbe{
		CheckedAt: time.Now().Unix(),
		Via:       via,
		Services:  make([]model.UnlockServiceResult, len(checkers)),
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		out.IPv4 = fetchEgressIP(ctx, v4Client, ep.TraceV4, ep)
	})
	if v6Client != nil {
		wg.Go(func() {
			out.IPv6 = fetchEgressIP(ctx, v6Client, ep.TraceV6, ep)
		})
	}
	// Match direct services to the IPv4 exit; proxy probes keep the proxy's DNS and routing.
	for i, check := range checkers {
		wg.Go(func() {
			out.Services[i] = check(ctx, v4Client, ep)
		})
	}
	wg.Wait()

	// Reuse the existing trace only after all writers finish. Never infer
	// availability from the exit country or override a service-specific region.
	if out.IPv4 != nil {
		for i := range out.Services {
			svc := &out.Services[i]
			if svc.Status == "unlocked" && svc.Region == "" && (svc.Key == "gemini" || svc.Key == "tiktok") {
				svc.Region = out.IPv4.CountryCode
				checkUnlockRegion(svc)
			}
		}
	}
	return out, nil
}

func checkUnlockRegion(svc *model.UnlockServiceResult) {
	blocked := restrictedAICountries[svc.Region]
	if svc.Key == "tiktok" {
		blocked = svc.Region == "CN" || svc.Region == "HK"
	}
	if blocked {
		svc.Status, svc.Detail = "blocked", "unsupported region"
	}
}

func probeContains(text string, markers ...string) bool {
	for _, marker := range markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func (r probeResponse) redirect() string {
	return strings.ToLower(r.finalURL + " " + r.header.Get("Location") + r.hops)
}

func (r probeResponse) challenged(low string) bool {
	return strings.EqualFold(r.header.Get("Cf-Mitigated"), "challenge") ||
		probeContains(low, "just a moment", "challenge-platform", "cf_chl", "cf-chl-")
}

func (r probeResponse) denied(low string) bool {
	return r.code == http.StatusForbidden || r.code == http.StatusUnavailableForLegalReasons ||
		probeContains(low, "access denied", "unsupported_country", "unsupported country", "country is not supported", "not available in your country", "not available in your region")
}

func (r probeResponse) failure(res model.UnlockServiceResult) model.UnlockServiceResult {
	res.Status = "error"
	if r.err != nil {
		res.Detail = r.err.Error()
	} else {
		res.Detail = fmt.Sprintf("HTTP %d", r.code)
	}
	return res
}

func (r probeResponse) region(patterns ...*regexp.Regexp) string {
	body := strings.ReplaceAll(r.body, `\"`, `"`)
	for _, source := range []string{r.redirect(), strings.Join(r.header.Values("Set-Cookie"), ";") + r.cookies, body} {
		for _, pattern := range patterns {
			if m := pattern.FindStringSubmatch(source); len(m) == 2 {
				if cc := probeCountry(m[1]); cc != "" {
					return cc
				}
			}
		}
	}
	return ""
}

func probeOpenAI(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "openai", Name: "OpenAI / ChatGPT"}
	trace := probeRequest(ctx, client, http.MethodGet, ep.OpenAITrace, 16<<10)
	if trace.code == 200 {
		res.Region = probeCountry(parseCFTrace(trace.body)["loc"])
	}
	api := probeRequest(ctx, client, http.MethodGet, ep.OpenAIAPI, 128<<10)
	res.LatencyMs = api.ms
	low := strings.ToLower(api.body)
	if restrictedAICountries[res.Region] || api.denied(low) || api.challenged(low) {
		res.Status, res.Detail = "blocked", "API blocked or unsupported region"
		return res
	}
	if api.err != nil || (api.code != 401 && api.code != 200) {
		return api.failure(res)
	}
	// A missing-key response from /models alone says nothing about ChatGPT.
	low = strings.ToLower(trace.body)
	if trace.denied(low) || trace.challenged(low) {
		res.Status, res.Detail = "blocked", "Web/App blocked (API only)"
		return res
	}
	if ep.OpenAIApp != "" {
		app := probeRequest(ctx, client, http.MethodGet, ep.OpenAIApp, 128<<10)
		low = strings.ToLower(app.body)
		if app.denied(low) || app.challenged(low) || probeContains(low, "vpn detected", "using a vpn", "disable your vpn", "vpn_blocked") ||
			probeContains(app.redirect(), "unsupported", "access-denied") {
			res.Status, res.Detail = "blocked", "Web/App blocked (API only)"
			return res
		}
		if app.err != nil || app.code != 200 {
			res = app.failure(res)
			res.Detail = "API only; app check failed: " + res.Detail
			return res
		}
	}
	res.Status = "unlocked"
	return res
}

func probeClaude(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "claude", Name: "Claude"}
	trace := probeRequest(ctx, client, http.MethodGet, ep.ClaudeTrace, 16<<10)
	if trace.code == 200 {
		res.Region = probeCountry(parseCFTrace(trace.body)["loc"])
	}
	if restrictedAICountries[res.Region] {
		res.Status, res.Detail = "blocked", "unsupported region"
		return res
	}
	home := probeRequest(ctx, client, http.MethodGet, ep.ClaudeHome, 128<<10)
	res.LatencyMs = home.ms
	low := strings.ToLower(home.body)
	if probeContains(home.redirect(), "app-unavailable", "unsupported") ||
		probeContains(low, "app-unavailable", "unsupported_country", "unavailable in", "not available in your", "access denied", "you have been blocked") {
		res.Status, res.Detail = "blocked", "Web access denied or unavailable in region"
		return res
	}
	if (home.code == 403 || home.code == 200) && home.challenged(low) {
		if res.Region == "" || ep.ClaudeAPI == "" {
			res.Status, res.Detail = "error", "Web challenge; API access unverified"
			return res
		}
		api := probeRequest(ctx, client, http.MethodGet, ep.ClaudeAPI, 128<<10)
		low = strings.ToLower(api.body)
		if api.denied(low) || probeContains(api.redirect(), "app-unavailable", "unsupported") {
			res.Status, res.Detail = "blocked", "API blocked after web challenge"
			return res
		}
		// A second challenge or an HTML error page isn't an API auth response.
		var auth struct {
			Error   json.RawMessage `json:"error"`
			Message string          `json:"message"`
		}
		if api.err == nil && (api.code == 400 || api.code == 401) && !api.challenged(low) &&
			json.Unmarshal([]byte(api.body), &auth) == nil && ((auth.Error != nil && string(auth.Error) != "null") || auth.Message != "") {
			res.Status, res.Detail = "unlocked", "API verified; web challenged"
		} else {
			res.Status, res.Detail = "error", "Web challenge; API access unverified"
		}
		return res
	}
	if home.denied(low) {
		res.Status, res.Detail = "blocked", fmt.Sprintf("Web access denied (HTTP %d)", home.code)
		return res
	}
	if home.err != nil || home.code != 200 {
		return home.failure(res)
	}
	res.Status = "unlocked"
	return res
}

func probeGemini(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "gemini", Name: "Google Gemini"}
	home := probeRequest(ctx, client, http.MethodGet, ep.GeminiHome, 512<<10)
	res.LatencyMs = home.ms
	res.Region = home.region(reCountryCode, reGeminiBefore, reGeminiAfter)
	low := strings.ToLower(home.body)
	if home.denied(low) || home.challenged(low) || probeContains(home.redirect(), "unsupported", "unavailable", "/sorry/") ||
		probeContains(low, "gemini isn't currently supported", "gemini is not currently supported", "gemini isn’t currently supported", "gemini is not available") {
		res.Status, res.Detail = "blocked", "access denied or unsupported region"
		return res
	}
	if home.err != nil || home.code != 200 {
		return home.failure(res)
	}
	if res.Region == "" && !probeContains(low, "gemini", ",2,1,200,") {
		res.Status, res.Detail = "error", "Gemini availability unconfirmed"
		return res
	}
	res.Status = "unlocked"
	checkUnlockRegion(&res)
	return res
}

func probeNetflix(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "netflix", Name: "Netflix"}
	for i, target := range []string{ep.NetflixFull, ep.NetflixOrig} {
		page := probeRequest(ctx, client, http.MethodGet, target, 128<<10)
		res.LatencyMs = page.ms
		if page.err != nil || page.code == 429 || page.code >= 500 {
			return page.failure(res)
		}
		low := strings.ToLower(page.body)
		if page.denied(low) || page.challenged(low) || probeContains(page.redirect(), "/blocked", "/unavailable") {
			res.Status, res.Detail = "blocked", "Title access denied"
			return res
		}
		if page.code != 200 {
			continue
		}
		orig := page.header.Get("X-Originating-Url")
		if m := reNetflixRegion.FindStringSubmatch(orig + " " + page.finalURL); len(m) == 2 {
			res.Region = probeCountry(m[1])
		} else if strings.Contains(strings.ToLower(orig), "netflix.com/title/") {
			res.Region = "US"
		}
		res.Status = "unlocked"
		if i == 1 {
			res.Status, res.Detail = "originals", "Originals only"
		}
		return res
	}
	res.Status, res.Detail = "blocked", "Neither title available"
	return res
}

func disneyLocationDenied(page probeResponse) bool {
	low := strings.ToLower(page.body)
	return page.denied(low) || page.challenged(low) || probeContains(page.redirect(), "unavailable", "unsupported") ||
		probeContains(low, "location_unsupported", "unsupported_location", "location_not_supported", "location_not_allowed", "geo_blocked", "is not available in your location") ||
		reDisneyBlocked.MatchString(strings.ReplaceAll(page.body, `\"`, `"`))
}

func probeDisney(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "disney", Name: "Disney+"}
	home := probeRequest(ctx, client, http.MethodGet, ep.DisneyHome, 512<<10)
	res.LatencyMs = home.ms
	if u, err := url.Parse(home.finalURL); err == nil {
		if m := reDisneyLocale.FindStringSubmatch(u.Path); len(m) == 2 {
			res.Region = probeCountry(m[1])
		}
	}
	if disneyLocationDenied(home) {
		res.Status, res.Detail = "blocked", "Disney+ unavailable in region"
		return res
	}
	if home.err != nil || home.code != 200 {
		return home.failure(res)
	}
	// Marketing pages and ordinary unauthenticated token errors are not
	// evidence of playback support. Require a positive location signal.
	if reDisneyAllowed.MatchString(strings.ReplaceAll(home.body, `\"`, `"`)) {
		res.Status = "unlocked"
		return res
	}
	if ep.DisneyToken != "" {
		token := probeRequest(ctx, client, http.MethodPost, ep.DisneyToken, 128<<10)
		if cc := token.region(reCountryCode); cc != "" {
			res.Region = cc
		}
		if disneyLocationDenied(token) {
			res.Status, res.Detail = "blocked", "BAMGrid location denied"
			return res
		}
		if token.err != nil || token.code >= 500 || token.code == 429 {
			return token.failure(res)
		}
		if token.code == 200 && reDisneyAllowed.MatchString(strings.ReplaceAll(token.body, `\"`, `"`)) {
			res.Status = "unlocked"
			return res
		}
	}
	res.Status, res.Detail = "error", "Disney+ location unconfirmed"
	return res
}

func probeYouTube(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "youtube", Name: "YouTube Premium"}
	page := probeRequest(ctx, client, http.MethodGet, ep.YouTubePrem, 512<<10)
	res.LatencyMs = page.ms
	if m := reYTGLLoc.FindStringSubmatch(page.body); len(m) == 2 {
		res.Region = probeCountry(m[1])
	}
	low := strings.ToLower(page.body)
	if res.Region == "CN" || page.denied(low) || page.challenged(low) || strings.Contains(page.redirect(), "/sorry/") {
		res.Status, res.Detail = "blocked", "Premium unavailable or access denied"
		return res
	}
	if page.err != nil || page.code != 200 {
		return page.failure(res)
	}
	if res.Region == "" && !strings.Contains(low, "youtube premium") {
		res.Status, res.Detail = "error", "Premium availability unconfirmed"
		return res
	}
	res.Status = "unlocked"
	return res
}

func probeTikTok(ctx context.Context, client *http.Client, ep unlockProbeEndpoints) model.UnlockServiceResult {
	res := model.UnlockServiceResult{Key: "tiktok", Name: "TikTok"}
	for i, target := range []string{ep.TikTokHome, ep.TikTokAPI} {
		if target == "" {
			continue
		}
		page := probeRequest(ctx, client, http.MethodGet, target, 512<<10)
		res.LatencyMs = page.ms
		res.Region = page.region(reTikTokRegion, reCountryCode)
		low := strings.ToLower(page.body)
		if page.denied(low) || page.challenged(low) || reTikTokVerify.MatchString(page.redirect()) || reTikTokVerify.MatchString(low) {
			res.Status, res.Detail = "blocked", "TikTok access denied or verification required"
			return res
		}
		if page.err != nil || page.code != 200 {
			return page.failure(res)
		}
		if res.Region != "" || (i == 1 && json.Valid([]byte(page.body)) && probeContains(low, `"item_list"`, `"itemlist"`)) {
			res.Status = "unlocked"
			checkUnlockRegion(&res)
			return res
		}
	}
	res.Status, res.Detail = "error", "TikTok availability unconfirmed"
	return res
}
