package hub

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

type realitySNIEntry struct {
	Domain  string
	LabelZH string
	LabelEN string
}

var realityGlobalPool = []realitySNIEntry{
	{Domain: "www.gentoo.org", LabelZH: "Gentoo Linux 官网", LabelEN: "Gentoo Linux"},
	{Domain: "www.openssl.org", LabelZH: "OpenSSL 加密库官网", LabelEN: "OpenSSL"},
	{Domain: "www.debian.org", LabelZH: "Debian Linux 官网", LabelEN: "Debian Linux"},
	{Domain: "www.kernel.org", LabelZH: "Linux 内核官网", LabelEN: "Linux Kernel"},
	{Domain: "addons.mozilla.org", LabelZH: "Firefox 扩展商店", LabelEN: "Firefox Add-ons"},
}

var realityRegionalPools = map[string][]realitySNIEntry{
	"US": {
		{Domain: "www.ebay.com", LabelZH: "eBay 国际电商", LabelEN: "eBay"},
		{Domain: "www.airbnb.com", LabelZH: "Airbnb 国际民宿", LabelEN: "Airbnb"},
		{Domain: "www.ups.com", LabelZH: "UPS 国际物流", LabelEN: "UPS"},
		{Domain: "www.stanford.edu", LabelZH: "斯坦福大学官网", LabelEN: "Stanford University"},
		{Domain: "www.harvard.edu", LabelZH: "哈佛大学官网", LabelEN: "Harvard University"},
	},
	"CA": {
		{Domain: "www.utoronto.ca", LabelZH: "多伦多大学官网", LabelEN: "University of Toronto"},
		{Domain: "www.ubc.ca", LabelZH: "英属哥伦比亚大学", LabelEN: "UBC"},
		{Domain: "www.ebay.com", LabelZH: "eBay 国际电商", LabelEN: "eBay"},
		{Domain: "www.airbnb.com", LabelZH: "Airbnb 国际民宿", LabelEN: "Airbnb"},
		{Domain: "www.ups.com", LabelZH: "UPS 国际物流", LabelEN: "UPS"},
	},
	"JP": {
		{Domain: "www.sony.jp", LabelZH: "索尼日本官网", LabelEN: "Sony Japan"},
		{Domain: "www.yahoo.co.jp", LabelZH: "日本雅虎门户", LabelEN: "Yahoo! Japan"},
		{Domain: "www.honda.co.jp", LabelZH: "本田日本官网", LabelEN: "Honda Japan"},
		{Domain: "www.yamaha.com", LabelZH: "雅马哈国际官网", LabelEN: "Yamaha"},
		{Domain: "www.lovelive-anime.jp", LabelZH: "日本动漫官网", LabelEN: "Love Live! Official"},
	},
	"HK": {
		{Domain: "www.mandarinoriental.com", LabelZH: "香港文华东方酒店", LabelEN: "Mandarin Oriental"},
		{Domain: "www.k11musea.com", LabelZH: "香港 K11 MUSEA", LabelEN: "K11 MUSEA"},
		{Domain: "www.pacificplace.com.hk", LabelZH: "香港太古广场", LabelEN: "Pacific Place"},
		{Domain: "www.cityu.edu.hk", LabelZH: "香港城市大学", LabelEN: "CityU Hong Kong"},
		{Domain: "www.hku.hk", LabelZH: "香港大学官网", LabelEN: "HKU"},
	},
	"SG": {
		{Domain: "www.singtel.com", LabelZH: "新加坡电信官网", LabelEN: "Singtel"},
		{Domain: "www.changiairport.com", LabelZH: "新加坡樟宜机场", LabelEN: "Changi Airport"},
		{Domain: "www.nus.edu.sg", LabelZH: "新加坡国立大学", LabelEN: "NUS"},
		{Domain: "www.smu.edu.sg", LabelZH: "新加坡管理大学", LabelEN: "SMU"},
		{Domain: "www.sutd.edu.sg", LabelZH: "新加坡科技设计大学", LabelEN: "SUTD"},
	},
	"TW": {
		{Domain: "www.asus.com", LabelZH: "华硕国际官网", LabelEN: "ASUS"},
		{Domain: "www.msi.com", LabelZH: "微星国际官网", LabelEN: "MSI"},
		{Domain: "www.gigabyte.com", LabelZH: "技嘉国际官网", LabelEN: "GIGABYTE"},
		{Domain: "www.evaair.com", LabelZH: "台湾长荣航空", LabelEN: "EVA Air"},
		{Domain: "www.gskill.com", LabelZH: "台湾芝奇内存", LabelEN: "G.SKILL"},
	},
	"KR": {
		{Domain: "www.naver.com", LabelZH: "韩国 Naver 门户", LabelEN: "Naver"},
		{Domain: "www.samsung.com", LabelZH: "三星国际官网", LabelEN: "Samsung"},
		{Domain: "www.koreanair.com", LabelZH: "大韩航空官网", LabelEN: "Korean Air"},
		{Domain: "www.coupang.com", LabelZH: "韩国 Coupang 电商", LabelEN: "Coupang"},
		{Domain: "www.cj.net", LabelZH: "韩国 CJ 集团官网", LabelEN: "CJ Group"},
	},
	"EU": {
		{Domain: "www.adidas.com", LabelZH: "德国阿迪达斯官网", LabelEN: "Adidas"},
		{Domain: "www.sorbonne-universite.fr", LabelZH: "法国索邦大学官网", LabelEN: "Sorbonne University"},
		{Domain: "www.kth.se", LabelZH: "瑞典皇家理工学院", LabelEN: "KTH Sweden"},
		{Domain: "www.tudelft.nl", LabelZH: "荷兰代尔夫特理工", LabelEN: "TU Delft"},
		{Domain: "www.postgresql.org", LabelZH: "PostgreSQL 官网", LabelEN: "PostgreSQL"},
	},
	"GB": {
		{Domain: "www.virginatlantic.com", LabelZH: "英国维珍航空", LabelEN: "Virgin Atlantic"},
		{Domain: "www.marksandspencer.com", LabelZH: "英国玛莎百货", LabelEN: "Marks & Spencer"},
		{Domain: "www.unilever.com", LabelZH: "英国联合利华", LabelEN: "Unilever"},
		{Domain: "www.arm.com", LabelZH: "英国 Arm 架构官网", LabelEN: "Arm"},
		{Domain: "www.cam.ac.uk", LabelZH: "剑桥大学官网", LabelEN: "Cambridge University"},
	},
}

var (
	globalpingAPIBase   = "https://api.globalping.io"
	globalpingClient    *http.Client
	globalpingPollDelay = 800 * time.Millisecond
	globalpingMaxPolls  = 12

	hubRealityProbePort       = "443"
	hubRealityProbeRootCAs    *x509.CertPool
	hubRealityProbeAllowLocal bool
)

func lookupRealitySNILabels(domain string) (zh, en string) {
	d := strings.ToLower(strings.TrimSpace(domain))
	for _, entry := range realityGlobalPool {
		if entry.Domain == d {
			return entry.LabelZH, entry.LabelEN
		}
	}
	for _, list := range realityRegionalPools {
		for _, entry := range list {
			if entry.Domain == d {
				return entry.LabelZH, entry.LabelEN
			}
		}
	}
	return "", ""
}

func realityRegionalDomainMap() map[string][]string {
	out := make(map[string][]string, len(realityRegionalPools))
	for region, entries := range realityRegionalPools {
		domains := make([]string, len(entries))
		for i, e := range entries {
			domains[i] = e.Domain
		}
		out[region] = domains
	}
	return out
}

func realityGlobalDomainList() []string {
	out := make([]string, len(realityGlobalPool))
	for i, e := range realityGlobalPool {
		out[i] = e.Domain
	}
	return out
}

type realitySNICandidate struct {
	Domain       string   `json:"domain"`
	LabelZH      string   `json:"label_zh,omitempty"`
	LabelEN      string   `json:"label_en,omitempty"`
	Group        string   `json:"group"`
	Probed       bool     `json:"probed"`
	OK           bool     `json:"ok"`
	Clean        bool     `json:"clean"`
	RTTMs        int64    `json:"rtt_ms"`
	TLSVersion   string   `json:"tls_version,omitempty"`
	ALPN         string   `json:"alpn,omitempty"`
	HTTPStatus   int      `json:"http_status,omitempty"`
	IsCloudflare bool     `json:"is_cloudflare,omitempty"`
	IsRedirect   bool     `json:"is_redirect,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	Error        string   `json:"error,omitempty"`
}

type realitySNIProbeResponse struct {
	NodeID         int64                 `json:"node_id"`
	Probed         bool                  `json:"probed"`
	Source         string                `json:"source"`
	FallbackReason string                `json:"fallback_reason,omitempty"`
	Country        string                `json:"country,omitempty"`
	Region         string                `json:"region,omitempty"`
	ProbedAt       int64                 `json:"probed_at,omitempty"`
	Recommended    string                `json:"recommended,omitempty"`
	Candidates     []realitySNICandidate `json:"candidates"`
}

func normalizeRegionArg(raw string) (string, bool) {
	v := strings.ToUpper(strings.TrimSpace(raw))
	if v == "" || v == "AUTO" {
		return "auto", true
	}
	if v == "GLOBAL" {
		return "GLOBAL", true
	}
	if _, ok := realityRegionalPools[v]; ok {
		return v, true
	}
	return "", false
}

func staticRealityCandidates(region string) []realitySNICandidate {
	var out []realitySNICandidate
	seen := make(map[string]bool)
	add := func(entry realitySNIEntry, group string) {
		if seen[entry.Domain] {
			return
		}
		seen[entry.Domain] = true
		out = append(out, realitySNICandidate{
			Domain:  entry.Domain,
			LabelZH: entry.LabelZH,
			LabelEN: entry.LabelEN,
			Group:   group,
			Probed:  false,
		})
	}
	if list, ok := realityRegionalPools[region]; ok {
		for _, entry := range list {
			add(entry, "regional")
		}
	}
	for _, entry := range realityGlobalPool {
		add(entry, "global")
	}
	return out
}

func candidateWarnings(r p.RealitySNIProbeResult) []string {
	var warns []string
	if r.Error != "" {
		return warns
	}
	if r.TLSVersion != "TLSv1.3" {
		warns = append(warns, "not_tls13")
	}
	if r.ALPN != "h2" {
		warns = append(warns, "not_h2")
	}
	if r.IsCloudflare {
		warns = append(warns, "cloudflare")
	}
	if r.IsRedirect {
		warns = append(warns, "redirect")
	}
	return warns
}

func candidateRankTier(c realitySNICandidate) int {
	if c.Clean {
		return 0
	}
	if c.OK {
		return 1
	}
	return 2
}

func (s *Server) probeRealitySNI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "invalid node id")
		return
	}
	var in struct {
		Region string `json:"region"`
	}
	if !optionalBody(w, r, &in) {
		return
	}
	region, valid := normalizeRegionArg(in.Region)
	if !valid {
		fail(w, 400, "invalid region")
		return
	}
	if _, err := s.store.GetNode(id); err != nil {
		result(w, nil, err)
		return
	}

	online, supported := s.WS.realityProbeSupport(id)
	if !online || !supported {
		reason := "offline"
		if online && !supported {
			reason = "agent_outdated"
		}
		candidates := staticRealityCandidates(region)
		rec := "addons.mozilla.org"
		if len(candidates) > 0 {
			rec = candidates[0].Domain
		}
		respRegion := ""
		if region != "auto" {
			respRegion = region
		}
		reply(w, 200, realitySNIProbeResponse{
			NodeID:         id,
			Probed:         false,
			Source:         "preset",
			FallbackReason: reason,
			Region:         respRegion,
			Recommended:    rec,
			Candidates:     candidates,
		})
		return
	}

	reqPayload := p.ProbeRealitySNIPayload{
		CheckHTTP: true,
		TimeoutMs: 3000,
	}
	switch region {
	case "auto":
		reqPayload.DetectCountry = true
		reqPayload.RegionalPools = realityRegionalDomainMap()
		reqPayload.GlobalPool = realityGlobalDomainList()
	case "GLOBAL":
		reqPayload.GlobalPool = realityGlobalDomainList()
	default:
		reqPayload.Domains = realityRegionalDomainMap()[region]
		reqPayload.GlobalPool = realityGlobalDomainList()
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	release, err := s.realityProbes.acquire(ctx, id)
	if err != nil {
		fail(w, http.StatusRequestTimeout, err.Error())
		return
	}
	defer release()
	env, err := s.WS.SendCommand(ctx, id, p.ProbeRealitySNI, reqPayload)
	if err != nil {
		fail(w, http.StatusBadGateway, "agent probe failed: "+err.Error())
		return
	}
	var ack p.ProbeRealitySNIAckPayload
	if env.Type != p.ProbeRealitySNIAck || json.Unmarshal(env.Payload, &ack) != nil {
		fail(w, http.StatusBadGateway, "invalid reality SNI probe ACK")
		return
	}
	if !ack.OK {
		fail(w, http.StatusBadGateway, cmp.Or(ack.Error, "agent reality SNI probe failed"))
		return
	}

	candidates := make([]realitySNICandidate, 0, len(ack.Results))
	for _, res := range ack.Results {
		zh, en := lookupRealitySNILabels(res.Domain)
		warns := candidateWarnings(res)
		clean := res.OK && !res.IsCloudflare && !res.IsRedirect
		candidates = append(candidates, realitySNICandidate{
			Domain:       res.Domain,
			LabelZH:      zh,
			LabelEN:      en,
			Group:        cmp.Or(res.Group, "global"),
			Probed:       true,
			OK:           res.OK,
			Clean:        clean,
			RTTMs:        res.RTTMs,
			TLSVersion:   res.TLSVersion,
			ALPN:         res.ALPN,
			HTTPStatus:   res.HTTPStatus,
			IsCloudflare: res.IsCloudflare,
			IsRedirect:   res.IsRedirect,
			Warnings:     warns,
			Error:        res.Error,
		})
	}
	slices.SortStableFunc(candidates, func(a, b realitySNICandidate) int {
		if c := cmp.Compare(candidateRankTier(a), candidateRankTier(b)); c != 0 {
			return c
		}
		aReg := 1
		if a.Group == "regional" {
			aReg = 0
		}
		bReg := 1
		if b.Group == "regional" {
			bReg = 0
		}
		if c := cmp.Compare(aReg, bReg); c != 0 {
			return c
		}
		const missingRTT int64 = 1<<62 - 1
		aRTT, bRTT := a.RTTMs, b.RTTMs
		if aRTT <= 0 {
			aRTT = missingRTT
		}
		if bRTT <= 0 {
			bRTT = missingRTT
		}
		if c := cmp.Compare(aRTT, bRTT); c != 0 {
			return c
		}
		return strings.Compare(a.Domain, b.Domain)
	})

	recommended := ""
	for _, c := range candidates {
		if c.Clean {
			recommended = c.Domain
			break
		}
	}
	if recommended == "" {
		for _, c := range candidates {
			if c.OK {
				recommended = c.Domain
				break
			}
		}
	}

	respRegion := ack.Region
	if region != "auto" {
		respRegion = region
	}
	reply(w, 200, realitySNIProbeResponse{
		NodeID:      id,
		Probed:      true,
		Source:      "agent",
		Country:     ack.Country,
		Region:      respRegion,
		ProbedAt:    ack.ProbedAt,
		Recommended: recommended,
		Candidates:  candidates,
	})
}

func cleanRealityDomainInput(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		s = h
	}
	s = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "."))
	if len(s) == 0 || len(s) > 253 || net.ParseIP(s) != nil || !strings.Contains(s, ".") {
		return "", errors.New("enter a valid domain name such as www.sony.jp")
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("enter a valid domain name such as www.sony.jp")
		}
		for i := range len(label) {
			ch := label[i]
			if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-') {
				return "", errors.New("enter a valid domain name such as www.sony.jp")
			}
		}
	}
	return s, nil
}

type realityCheckItem struct {
	Status    string `json:"status"` // "pass", "warn", "fail", "skipped"
	Detail    string `json:"detail,omitempty"`
	IP        string `json:"ip,omitempty"`
	Reachable int    `json:"reachable,omitempty"`
	Total     int    `json:"total,omitempty"`
}

type realitySNIVerifyChecks struct {
	TLS13H2     realityCheckItem `json:"tls13_h2"`
	NonCF       realityCheckItem `json:"non_cf"`
	NoCNCDN     realityCheckItem `json:"no_cn_cdn"`
	CNReachable realityCheckItem `json:"cn_reachable"`
}

type realitySNIVerifyResponse struct {
	Domain     string                 `json:"domain"`
	Source     string                 `json:"source"`  // "agent" or "hub"
	Overall    string                 `json:"overall"` // "pass", "warn", "fail"
	RTTMs      int64                  `json:"rtt_ms"`
	TLSVersion string                 `json:"tls_version,omitempty"`
	ALPN       string                 `json:"alpn,omitempty"`
	HTTPStatus int                    `json:"http_status,omitempty"`
	IsRedirect bool                   `json:"is_redirect,omitempty"`
	ResolvedIP string                 `json:"resolved_ip,omitempty"`
	Checks     realitySNIVerifyChecks `json:"checks"`
	Error      string                 `json:"error,omitempty"`
}

func (s *Server) verifyRealitySNI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "invalid node id")
		return
	}
	var in struct {
		Domain  string `json:"domain"`
		CheckCN *bool  `json:"check_cn"`
	}
	if !body(w, r, &in) {
		return
	}
	domain, err := cleanRealityDomainInput(in.Domain)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if _, err := s.store.GetNode(id); err != nil {
		result(w, nil, err)
		return
	}
	checkCN := in.CheckCN == nil || *in.CheckCN

	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()

	release, err := s.realityProbes.acquire(ctx, id)
	if err != nil {
		fail(w, http.StatusRequestTimeout, err.Error())
		return
	}
	defer release()
	var (
		wg       sync.WaitGroup
		probeRes p.RealitySNIProbeResult
		source   = "hub"
		cnRes    cnProbeOutcome
		hasCN    bool
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		online, supported := s.WS.realityProbeSupport(id)
		if online && supported {
			cmdCtx, cmdCancel := context.WithTimeout(ctx, 10*time.Second)
			defer cmdCancel()
			env, err := s.WS.SendCommand(cmdCtx, id, p.ProbeRealitySNI, p.ProbeRealitySNIPayload{
				Domains:   []string{domain},
				CheckHTTP: true,
				TimeoutMs: 3500,
			})
			if err == nil && env.Type == p.ProbeRealitySNIAck {
				var ack p.ProbeRealitySNIAckPayload
				if json.Unmarshal(env.Payload, &ack) == nil && ack.OK && len(ack.Results) > 0 {
					probeRes = ack.Results[0]
					source = "agent"
					return
				}
			}
		}
		probeRes = hubProbeSingleRealitySNI(ctx, domain, 3500*time.Millisecond)
		source = "hub"
	}()

	if checkCN {
		hasCN = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			cnRes = verifyCNReachability(ctx, domain)
		}()
	}

	wg.Wait()

	resp := realitySNIVerifyResponse{
		Domain:     domain,
		Source:     source,
		RTTMs:      probeRes.RTTMs,
		TLSVersion: probeRes.TLSVersion,
		ALPN:       probeRes.ALPN,
		HTTPStatus: probeRes.HTTPStatus,
		IsRedirect: probeRes.IsRedirect,
		ResolvedIP: probeRes.ResolvedIP,
		Error:      probeRes.Error,
	}

	// 1. TLS 1.3 + ALPN h2
	if probeRes.Error != "" {
		resp.Checks.TLS13H2 = realityCheckItem{Status: "fail", Detail: probeRes.Error}
	} else if probeRes.OK {
		resp.Checks.TLS13H2 = realityCheckItem{Status: "pass", Detail: "TLSv1.3 + h2"}
	} else {
		alpn := cmp.Or(probeRes.ALPN, "none")
		resp.Checks.TLS13H2 = realityCheckItem{Status: "fail", Detail: probeRes.TLSVersion + " / " + alpn}
	}

	// 2. Non-Cloudflare
	if probeRes.Error != "" {
		resp.Checks.NonCF = realityCheckItem{Status: "skipped"}
	} else if probeRes.IsCloudflare {
		resp.Checks.NonCF = realityCheckItem{Status: "warn", Detail: "Cloudflare"}
	} else if probeRes.HTTPStatus == 0 {
		resp.Checks.NonCF = realityCheckItem{Status: "skipped", Detail: "HEAD unavailable"}
	} else {
		resp.Checks.NonCF = realityCheckItem{Status: "pass", Detail: "HTTP " + strconv.Itoa(probeRes.HTTPStatus)}
	}

	// 3 & 4. Mainland China CDN & reachability
	if !hasCN || cnRes.Skipped {
		detail := cnRes.Reason
		resp.Checks.NoCNCDN = realityCheckItem{Status: "skipped", Detail: detail}
		resp.Checks.CNReachable = realityCheckItem{Status: "skipped", Detail: detail}
	} else if cnRes.TimedOut {
		resp.Checks.NoCNCDN = realityCheckItem{Status: "skipped", Detail: "timeout"}
		resp.Checks.CNReachable = realityCheckItem{Status: "warn", Detail: "timeout"}
	} else {
		if cnRes.MainlandIP != "" {
			resp.Checks.NoCNCDN = realityCheckItem{Status: "fail", IP: cnRes.MainlandIP}
		} else {
			resp.Checks.NoCNCDN = realityCheckItem{Status: "pass"}
		}
		if cnRes.Total > 0 && cnRes.Reachable == 0 {
			resp.Checks.CNReachable = realityCheckItem{Status: "fail", Reachable: 0, Total: cnRes.Total}
		} else if cnRes.Total > 0 {
			resp.Checks.CNReachable = realityCheckItem{Status: "pass", Reachable: cnRes.Reachable, Total: cnRes.Total}
		} else {
			resp.Checks.CNReachable = realityCheckItem{Status: "skipped"}
		}
	}

	// Overall assessment
	switch {
	case resp.Checks.TLS13H2.Status == "fail" ||
		resp.Checks.NoCNCDN.Status == "fail" ||
		resp.Checks.CNReachable.Status == "fail":
		resp.Overall = "fail"
	case resp.Checks.NonCF.Status == "warn" ||
		resp.Checks.CNReachable.Status == "warn" ||
		resp.IsRedirect:
		resp.Overall = "warn"
	default:
		resp.Overall = "pass"
	}

	reply(w, 200, resp)
}

func checkHubPublicAddr(_, address string, _ syscall.RawConn) error {
	peer, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if model.IsBlockedPublicAddr(peer.Addr()) {
		return errors.New("target resolves to a local or private address")
	}
	return nil
}

func hubProbeSingleRealitySNI(ctx context.Context, domain string, timeout time.Duration) p.RealitySNIProbeResult {
	res := p.RealitySNIProbeResult{Domain: domain, Group: "custom"}
	dialer := &net.Dialer{Timeout: timeout}
	if !hubRealityProbeAllowLocal {
		dialer.Control = checkHubPublicAddr
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	rawConn, err := dialer.DialContext(probeCtx, "tcp", net.JoinHostPort(domain, hubRealityProbePort))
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
	tlsConn := tls.Client(rawConn, &tls.Config{
		ServerName: domain,
		NextProtos: []string{"h2", "http/1.1"},
		MinVersion: tls.VersionTLS12,
		RootCAs:    hubRealityProbeRootCAs,
	})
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

	res.RTTMs = max(1, int64(math.Round(float64(elapsed)/float64(time.Millisecond))))
	switch state.Version {
	case tls.VersionTLS13:
		res.TLSVersion = "TLSv1.3"
	case tls.VersionTLS12:
		res.TLSVersion = "TLSv1.2"
	default:
		res.TLSVersion = "unknown"
	}
	res.ALPN = state.NegotiatedProtocol
	res.OK = state.Version == tls.VersionTLS13 && res.ALPN == "h2"

	httpTimeout := min(timeout, 2500*time.Millisecond)
	tr := &http.Transport{
		DisableKeepAlives: true,
		ForceAttemptHTTP2: true,
		TLSClientConfig:   &tls.Config{RootCAs: hubRealityProbeRootCAs},
		DialContext: func(dctx context.Context, network, address string) (net.Conn, error) {
			if hubRealityProbePort != "443" {
				if h, _, err := net.SplitHostPort(address); err == nil {
					address = net.JoinHostPort(h, hubRealityProbePort)
				}
			}
			return dialer.DialContext(dctx, network, address)
		},
		TLSHandshakeTimeout: httpTimeout,
	}
	defer tr.CloseIdleConnections()
	hc := &http.Client{
		Transport: tr,
		Timeout:   httpTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	reqCtx, reqCancel := context.WithTimeout(ctx, httpTimeout)
	defer reqCancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodHead, "https://"+domain+"/", nil)
	if err != nil {
		return res
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := hc.Do(req)
	if err != nil {
		return res
	}
	resp.Body.Close()
	res.HTTPStatus = resp.StatusCode
	res.IsRedirect = resp.StatusCode >= 300 && resp.StatusCode < 400
	if resp.Header.Get("Cf-Ray") != "" || strings.Contains(strings.ToLower(resp.Header.Get("Server")), "cloudflare") {
		res.IsCloudflare = true
	}
	return res
}

type cnProbeOutcome struct {
	Skipped    bool
	TimedOut   bool
	Reason     string
	Reachable  int
	Total      int
	MainlandIP string
}

func verifyCNReachability(ctx context.Context, domain string) cnProbeOutcome {
	hc := globalpingClient
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Second}
	}
	reqBody, _ := json.Marshal(map[string]any{
		"type":      "http",
		"target":    domain,
		"locations": []map[string]string{{"country": "CN"}},
		"limit":     2,
		"measurementOptions": map[string]any{
			"protocol": "HTTPS",
			"port":     443,
			"request": map[string]string{
				"method": "HEAD",
				"path":   "/",
			},
		},
	})
	createReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(globalpingAPIBase, "/")+"/v1/measurements", bytes.NewReader(reqBody))
	if err != nil {
		return cnProbeOutcome{Skipped: true, Reason: "request error"}
	}
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("User-Agent", "OrbisHub-SNI-Check/1.0")
	resp, err := hc.Do(createReq)
	if err != nil {
		return cnProbeOutcome{Skipped: true, Reason: "probe service unavailable"}
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return cnProbeOutcome{Skipped: true, Reason: "rate limited"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return cnProbeOutcome{Skipped: true, Reason: "probe service error"}
	}
	var created struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &created) != nil || created.ID == "" {
		return cnProbeOutcome{Skipped: true, Reason: "invalid probe response"}
	}

	type measurementResp struct {
		Status  string `json:"status"`
		Results []struct {
			Result struct {
				Status          string `json:"status"`
				StatusCode      int    `json:"statusCode"`
				ResolvedAddress string `json:"resolvedAddress"`
			} `json:"result"`
		} `json:"results"`
	}

	pollURL := strings.TrimRight(globalpingAPIBase, "/") + "/v1/measurements/" + created.ID
	for range globalpingMaxPolls {
		select {
		case <-ctx.Done():
			return cnProbeOutcome{Skipped: true, Reason: "canceled"}
		case <-time.After(globalpingPollDelay):
		}
		pollReq, err := http.NewRequestWithContext(ctx, http.MethodGet, pollURL, nil)
		if err != nil {
			return cnProbeOutcome{Skipped: true, Reason: "poll error"}
		}
		pollReq.Header.Set("User-Agent", "OrbisHub-SNI-Check/1.0")
		pollResp, err := hc.Do(pollReq)
		if err != nil {
			return cnProbeOutcome{Skipped: true, Reason: "probe service unavailable"}
		}
		bodyBytes, _ := io.ReadAll(io.LimitReader(pollResp.Body, 256<<10))
		pollResp.Body.Close()
		if pollResp.StatusCode < 200 || pollResp.StatusCode >= 300 {
			return cnProbeOutcome{Skipped: true, Reason: "poll error"}
		}
		var m measurementResp
		if json.Unmarshal(bodyBytes, &m) != nil {
			continue
		}
		if m.Status != "finished" {
			continue
		}
		out := cnProbeOutcome{Total: len(m.Results)}
		for _, item := range m.Results {
			if item.Result.Status == "finished" && item.Result.StatusCode > 0 {
				out.Reachable++
			}
			if ipStr := strings.TrimSpace(item.Result.ResolvedAddress); ipStr != "" && out.MainlandIP == "" {
				if addr, err := netip.ParseAddr(ipStr); err == nil {
					if isCN, err := spec.IsMainlandIP(addr); err == nil && isCN {
						out.MainlandIP = addr.Unmap().String()
					}
				}
			}
		}
		return out
	}
	return cnProbeOutcome{TimedOut: true, Reason: "timeout"}
}
