package hub

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type ddnsEndpoints struct {
	Cloudflare string
	AliDNS     string
	DNSPod     string
	Porkbun    string
	DESEC      string
}

func defaultDDNSEndpoints() ddnsEndpoints {
	return ddnsEndpoints{
		Cloudflare: "https://api.cloudflare.com/client/v4",
		AliDNS:     "https://alidns.aliyuncs.com/",
		DNSPod:     "https://dnsapi.cn",
		Porkbun:    "https://api.porkbun.com/api/json/v3/dns",
		DESEC:      "https://desec.io/api/v1/domains",
	}
}

func normalizeDDNSCreds(raw map[string]string) map[string]string {
	out := make(map[string]string, len(raw))
	aliases := map[string]string{
		"CF_DNS_API_TOKEN":       "api_token",
		"ALICLOUD_ACCESS_KEY":    "access_key_id",
		"ALICLOUD_SECRET_KEY":    "access_key_secret",
		"DNSPOD_API_KEY":         "login_token",
		"PORKBUN_API_KEY":        "api_key",
		"PORKBUN_SECRET_API_KEY": "secret_api_key",
		"DESEC_TOKEN":            "api_token",
	}
	for k, v := range raw {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if mapped, ok := aliases[k]; ok {
			if out[mapped] == "" {
				out[mapped] = v
			}
			continue
		}
		out[k] = v
	}
	return out
}

func upsertDNSRecord(ctx context.Context, client *http.Client, ep ddnsEndpoints, provider string, creds map[string]string, fqdn, recordType, ip string) error {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	fqdn = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(fqdn), "."))
	creds = normalizeDDNSCreds(creds)
	switch provider {
	case "cloudflare":
		return upsertCloudflareRecord(ctx, client, ep.Cloudflare, creds["api_token"], fqdn, recordType, ip)
	case "alidns":
		return upsertAliDNSRecord(ctx, client, ep.AliDNS, creds["access_key_id"], creds["access_key_secret"], fqdn, recordType, ip)
	case "dnspod":
		return upsertDNSPodRecord(ctx, client, ep.DNSPod, creds["login_token"], fqdn, recordType, ip)
	case "porkbun":
		return upsertPorkbunRecord(ctx, client, ep.Porkbun, creds["api_key"], creds["secret_api_key"], fqdn, recordType, ip)
	case "desec":
		return upsertDESECRecord(ctx, client, ep.DESEC, creds["api_token"], fqdn, recordType, ip)
	default:
		return fmt.Errorf("unsupported DDNS provider %q", provider)
	}
}

func candidateParentZones(fqdn string) []string {
	labels := strings.Split(fqdn, ".")
	if len(labels) < 2 {
		return nil
	}
	out := make([]string, 0, len(labels)-1)
	for i := 0; i <= len(labels)-2; i++ {
		out = append(out, strings.Join(labels[i:], "."))
	}
	return out
}

func splitRootAndRR(fqdn, zone string) string {
	if fqdn == zone {
		return "@"
	}
	return strings.TrimSuffix(fqdn, "."+zone)
}

func upsertCloudflareRecord(ctx context.Context, client *http.Client, baseURL, token, fqdn, recordType, ip string) error {
	if token == "" {
		return errors.New("missing Cloudflare api_token")
	}
	baseURL = strings.TrimRight(baseURL, "/")
	doCF := func(method, path string, body any, out any) error {
		var rdr io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return err
			}
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, baseURL+path, rdr)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("Cloudflare API HTTP %d", resp.StatusCode)
		}
		return json.Unmarshal(raw, out)
	}

	var zoneID string
	for _, cand := range candidateParentZones(fqdn) {
		var zResp struct {
			Success bool `json:"success"`
			Result  []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"result"`
		}
		if err := doCF(http.MethodGet, "/zones?status=active&name="+url.QueryEscape(cand), nil, &zResp); err != nil {
			return err
		}
		if zResp.Success && len(zResp.Result) > 0 {
			zoneID = zResp.Result[0].ID
			break
		}
	}
	if zoneID == "" {
		return fmt.Errorf("Cloudflare zone not found for %s", fqdn)
	}

	var listResp struct {
		Success bool `json:"success"`
		Result  []struct {
			ID      string `json:"id"`
			Content string `json:"content"`
			Proxied bool   `json:"proxied"`
		} `json:"result"`
	}
	q := fmt.Sprintf("/zones/%s/dns_records?type=%s&name=%s", zoneID, url.QueryEscape(recordType), url.QueryEscape(fqdn))
	if err := doCF(http.MethodGet, q, nil, &listResp); err != nil {
		return err
	}
	payload := map[string]any{
		"type":    recordType,
		"name":    fqdn,
		"content": ip,
		"ttl":     120,
		"proxied": false,
	}
	var writeResp struct {
		Success bool `json:"success"`
		Errors  []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if len(listResp.Result) > 0 {
		existing := listResp.Result[0]
		if existing.Content == ip && !existing.Proxied {
			return nil
		}
		if err := doCF(http.MethodPut, fmt.Sprintf("/zones/%s/dns_records/%s", zoneID, existing.ID), payload, &writeResp); err != nil {
			return err
		}
	} else {
		if err := doCF(http.MethodPost, fmt.Sprintf("/zones/%s/dns_records", zoneID), payload, &writeResp); err != nil {
			return err
		}
	}
	if !writeResp.Success {
		if len(writeResp.Errors) > 0 {
			return errors.New("Cloudflare DNS update: " + writeResp.Errors[0].Message)
		}
		return errors.New("Cloudflare DNS update failed")
	}
	return nil
}

func aliPercentEncode(s string) string {
	esc := url.QueryEscape(s)
	esc = strings.ReplaceAll(esc, "+", "%20")
	esc = strings.ReplaceAll(esc, "*", "%2A")
	esc = strings.ReplaceAll(esc, "%7E", "~")
	return esc
}

func upsertAliDNSRecord(ctx context.Context, client *http.Client, baseURL, keyID, keySecret, fqdn, recordType, ip string) error {
	if keyID == "" || keySecret == "" {
		return errors.New("missing AliDNS access_key_id or access_key_secret")
	}
	callAli := func(action string, extra map[string]string, out any) error {
		nonce := make([]byte, 8)
		_, _ = rand.Read(nonce)
		params := map[string]string{
			"Action":           action,
			"Format":           "JSON",
			"Version":          "2015-01-09",
			"AccessKeyId":      keyID,
			"SignatureMethod":  "HMAC-SHA1",
			"Timestamp":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
			"SignatureVersion": "1.0",
			"SignatureNonce":   hex.EncodeToString(nonce),
		}
		for k, v := range extra {
			params[k] = v
		}
		keys := make([]string, 0, len(params))
		for k := range params {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, aliPercentEncode(k)+"="+aliPercentEncode(params[k]))
		}
		canonical := strings.Join(parts, "&")
		stringToSign := "GET&%2F&" + aliPercentEncode(canonical)
		mac := hmac.New(sha1.New, []byte(keySecret+"&"))
		mac.Write([]byte(stringToSign))
		sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		fullURL := baseURL + "?" + canonical + "&Signature=" + aliPercentEncode(sig)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("AliDNS HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		if out != nil {
			return json.Unmarshal(raw, out)
		}
		return nil
	}

	var zone string
	const aliPageSize = 500
	candidates := candidateParentZones(fqdn)
	for page := 1; page <= 20 && zone == ""; page++ {
		var domResp struct {
			Domains struct {
				Domain []struct {
					DomainName string `json:"DomainName"`
				} `json:"Domain"`
			} `json:"Domains"`
		}
		if err := callAli("DescribeDomains", map[string]string{
			"PageSize":   strconv.Itoa(aliPageSize),
			"PageNumber": strconv.Itoa(page),
		}, &domResp); err != nil {
			return err
		}
		for _, cand := range candidates {
			for _, d := range domResp.Domains.Domain {
				if strings.EqualFold(d.DomainName, cand) {
					zone = strings.ToLower(d.DomainName)
					break
				}
			}
			if zone != "" {
				break
			}
		}
		if len(domResp.Domains.Domain) < aliPageSize {
			break
		}
	}
	if zone == "" {
		return fmt.Errorf("AliDNS domain not found for %s", fqdn)
	}
	rr := splitRootAndRR(fqdn, zone)

	for page := 1; page <= 20; page++ {
		var recResp struct {
			DomainRecords struct {
				Record []struct {
					RecordId string `json:"RecordId"`
					RR       string `json:"RR"`
					Type     string `json:"Type"`
					Value    string `json:"Value"`
				} `json:"Record"`
			} `json:"DomainRecords"`
		}
		if err := callAli("DescribeDomainRecords", map[string]string{
			"DomainName": zone,
			"RRKeyWord":  rr,
			"Type":       recordType,
			"PageSize":   strconv.Itoa(aliPageSize),
			"PageNumber": strconv.Itoa(page),
		}, &recResp); err != nil {
			return err
		}
		for _, rec := range recResp.DomainRecords.Record {
			if strings.EqualFold(rec.RR, rr) && strings.EqualFold(rec.Type, recordType) {
				if rec.Value == ip {
					return nil
				}
				return callAli("UpdateDomainRecord", map[string]string{
					"RecordId": rec.RecordId,
					"RR":       rr,
					"Type":     recordType,
					"Value":    ip,
				}, nil)
			}
		}
		if len(recResp.DomainRecords.Record) < aliPageSize {
			break
		}
	}
	return callAli("AddDomainRecord", map[string]string{
		"DomainName": zone,
		"RR":         rr,
		"Type":       recordType,
		"Value":      ip,
	}, nil)
}

func upsertDNSPodRecord(ctx context.Context, client *http.Client, baseURL, loginToken, fqdn, recordType, ip string) error {
	if loginToken == "" {
		return errors.New("missing DNSPod login_token")
	}
	baseURL = strings.TrimRight(baseURL, "/")
	callPod := func(path string, extra map[string]string, out any) error {
		form := url.Values{}
		form.Set("login_token", loginToken)
		form.Set("format", "json")
		for k, v := range extra {
			form.Set(k, v)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, strings.NewReader(form.Encode()))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return err
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("DNSPod HTTP %d", resp.StatusCode)
		}
		return json.Unmarshal(raw, out)
	}

	var zone string
	const podPageSize = 3000
	candidates := candidateParentZones(fqdn)
	for offset := 0; offset < 30000 && zone == ""; offset += podPageSize {
		var domResp struct {
			Status struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"status"`
			Domains []struct {
				Name string `json:"name"`
			} `json:"domains"`
		}
		if err := callPod("/Domain.List", map[string]string{
			"offset": strconv.Itoa(offset),
			"length": strconv.Itoa(podPageSize),
		}, &domResp); err != nil {
			return err
		}
		if domResp.Status.Code != "1" {
			return errors.New("DNSPod Domain.List: " + domResp.Status.Message)
		}
		for _, cand := range candidates {
			for _, d := range domResp.Domains {
				if strings.EqualFold(d.Name, cand) {
					zone = strings.ToLower(d.Name)
					break
				}
			}
			if zone != "" {
				break
			}
		}
		if len(domResp.Domains) < podPageSize {
			break
		}
	}
	if zone == "" {
		return fmt.Errorf("DNSPod domain not found for %s", fqdn)
	}
	rr := splitRootAndRR(fqdn, zone)

	var listResp struct {
		Status struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"status"`
		Records []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"records"`
	}
	if err := callPod("/Record.List", map[string]string{
		"domain":      zone,
		"sub_domain":  rr,
		"record_type": recordType,
		"length":      strconv.Itoa(podPageSize),
	}, &listResp); err != nil {
		return err
	}
	// DNSPod returns code "10" when no records match the query.
	if listResp.Status.Code != "" && listResp.Status.Code != "1" && listResp.Status.Code != "10" {
		return errors.New("DNSPod Record.List: " + listResp.Status.Message)
	}

	var writeResp struct {
		Status struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"status"`
	}
	for _, rec := range listResp.Records {
		if strings.EqualFold(rec.Name, rr) && strings.EqualFold(rec.Type, recordType) {
			if rec.Value == ip {
				return nil
			}
			if err := callPod("/Record.Modify", map[string]string{
				"domain":      zone,
				"record_id":   rec.ID,
				"sub_domain":  rr,
				"record_type": recordType,
				"record_line": "默认",
				"value":       ip,
			}, &writeResp); err != nil {
				return err
			}
			if writeResp.Status.Code != "1" {
				return errors.New("DNSPod Record.Modify: " + writeResp.Status.Message)
			}
			return nil
		}
	}
	if err := callPod("/Record.Create", map[string]string{
		"domain":      zone,
		"sub_domain":  rr,
		"record_type": recordType,
		"record_line": "默认",
		"value":       ip,
	}, &writeResp); err != nil {
		return err
	}
	if writeResp.Status.Code != "1" {
		return errors.New("DNSPod Record.Create: " + writeResp.Status.Message)
	}
	return nil
}

func upsertPorkbunRecord(ctx context.Context, client *http.Client, baseURL, apiKey, secretKey, fqdn, recordType, ip string) error {
	if apiKey == "" || secretKey == "" {
		return errors.New("missing Porkbun api_key or secret_api_key")
	}
	baseURL = strings.TrimRight(baseURL, "/")
	callPB := func(path string, payload map[string]any, out any) error {
		payload["apikey"] = apiKey
		payload["secretapikey"] = secretKey
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
		if err != nil {
			return err
		}
		var status struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &status)
		if resp.StatusCode < 200 || resp.StatusCode >= 300 || !strings.EqualFold(status.Status, "SUCCESS") {
			if status.Message != "" {
				return fmt.Errorf("Porkbun API: %s", status.Message)
			}
			return fmt.Errorf("Porkbun API HTTP %d", resp.StatusCode)
		}
		if out != nil {
			return json.Unmarshal(body, out)
		}
		return nil
	}
	var lastErr error
	zones := candidateParentZones(fqdn)
	for i := len(zones) - 1; i >= 0; i-- {
		zone := zones[i]
		sub := strings.TrimSuffix(fqdn, "."+zone)
		if sub == fqdn {
			sub = ""
		}
		path := "/editByNameType/" + zone + "/" + recordType
		if sub != "" {
			path += "/" + sub
		}
		err := callPB(path, map[string]any{"content": ip, "ttl": "600"}, nil)
		if err == nil {
			return nil
		}
		errCreate := callPB("/create/"+zone, map[string]any{"name": sub, "type": recordType, "content": ip, "ttl": "600"}, nil)
		if errCreate == nil {
			return nil
		}
		lastErr = errCreate
	}
	if lastErr == nil {
		lastErr = errors.New("no valid zone found for Porkbun DDNS")
	}
	return lastErr
}

func upsertDESECRecord(ctx context.Context, client *http.Client, baseURL, token, fqdn, recordType, ip string) error {
	if token == "" {
		return errors.New("missing deSEC api_token")
	}
	baseURL = strings.TrimRight(baseURL, "/")
	var lastErr error
	zones := candidateParentZones(fqdn)
	for i := len(zones) - 1; i >= 0; i-- {
		zone := zones[i]
		sub := strings.TrimSuffix(fqdn, "."+zone)
		if sub == fqdn {
			sub = ""
		}
		raw, err := json.Marshal([]map[string]any{{
			"subname": sub,
			"type":    recordType,
			"ttl":     3600,
			"records": []string{ip},
		}})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, baseURL+"/"+zone+"/rrsets/", bytes.NewReader(raw))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Token "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 32<<10))
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		lastErr = fmt.Errorf("deSEC API HTTP %d", resp.StatusCode)
	}
	if lastErr == nil {
		lastErr = errors.New("no valid zone found for deSEC DDNS")
	}
	return lastErr
}
