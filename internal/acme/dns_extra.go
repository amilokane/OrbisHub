package acme

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/challenge/dns01"
)

// porkbunProvider implements lego's challenge.Provider for Porkbun DNS-01 using Go stdlib.
type porkbunProvider struct {
	apiKey       string
	secretAPIKey string
	baseURL      string
	client       *http.Client
	mu           sync.Mutex
	recordIDs    map[string]string
}

func newPorkbunProvider(apiKey, secretAPIKey string) (*porkbunProvider, error) {
	if strings.TrimSpace(apiKey) == "" || strings.TrimSpace(secretAPIKey) == "" {
		return nil, errors.New("porkbun requires api_key and secret_api_key")
	}
	return &porkbunProvider{
		apiKey:       strings.TrimSpace(apiKey),
		secretAPIKey: strings.TrimSpace(secretAPIKey),
		baseURL:      "https://api.porkbun.com/api/json/v3/dns",
		client:       &http.Client{Timeout: 20 * time.Second},
		recordIDs:    make(map[string]string),
	}, nil
}

func (p *porkbunProvider) post(path string, payload map[string]any, out any) error {
	payload["apikey"] = p.apiKey
	payload["secretapikey"] = p.secretAPIKey
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	resp, err := p.client.Post(strings.TrimRight(p.baseURL, "/")+path, "application/json", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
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
			return fmt.Errorf("porkbun API error: %s", status.Message)
		}
		return fmt.Errorf("porkbun API HTTP %d", resp.StatusCode)
	}
	if out != nil {
		return json.Unmarshal(body, out)
	}
	return nil
}

func candidateZones(fqdn string) []string {
	clean := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(fqdn), "."))
	parts := strings.Split(clean, ".")
	if len(parts) < 2 {
		return nil
	}
	zones := make([]string, 0, len(parts)-1)
	for i := len(parts) - 2; i >= 0; i-- {
		zones = append(zones, strings.Join(parts[i:], "."))
	}
	return zones
}

func (p *porkbunProvider) Present(domain, token, keyAuth string) error {
	info := dns01.GetChallengeInfo(domain, keyAuth)
	fqdn := strings.ToLower(strings.TrimSuffix(info.EffectiveFQDN, "."))
	var lastErr error
	for _, zone := range candidateZones(fqdn) {
		sub := strings.TrimSuffix(fqdn, "."+zone)
		if sub == fqdn {
			sub = ""
		}
		var res struct {
			ID json.Number `json:"id"`
		}
		err := p.post("/create/"+zone, map[string]any{
			"name":    sub,
			"type":    "TXT",
			"content": info.Value,
			"ttl":     "600",
		}, &res)
		if err == nil {
			p.mu.Lock()
			p.recordIDs[fqdn+"|"+info.Value] = zone + "|" + res.ID.String()
			p.mu.Unlock()
			return nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("invalid domain")
	}
	return fmt.Errorf("porkbun present TXT %s: %w", fqdn, lastErr)
}

func (p *porkbunProvider) CleanUp(domain, token, keyAuth string) error {
	info := dns01.GetChallengeInfo(domain, keyAuth)
	fqdn := strings.ToLower(strings.TrimSuffix(info.EffectiveFQDN, "."))
	key := fqdn + "|" + info.Value
	p.mu.Lock()
	saved := p.recordIDs[key]
	delete(p.recordIDs, key)
	p.mu.Unlock()
	if saved == "" {
		return nil
	}
	zone, id, ok := strings.Cut(saved, "|")
	if !ok || zone == "" || id == "" {
		return nil
	}
	return p.post("/delete/"+zone+"/"+id, map[string]any{}, nil)
}

// desecProvider implements lego's challenge.Provider for deSEC DNS-01 using Go stdlib.
type desecProvider struct {
	token   string
	baseURL string
	client  *http.Client
	mu      sync.Mutex
}

func newDESECProvider(token string) (*desecProvider, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("desec requires api_token")
	}
	return &desecProvider{
		token:   strings.TrimSpace(token),
		baseURL: "https://desec.io/api/v1/domains",
		client:  &http.Client{Timeout: 20 * time.Second},
	}, nil
}

func (d *desecProvider) requestJSON(method, path string, payload, out any) (int, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, strings.TrimRight(d.baseURL, "/")+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Token "+d.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("deSEC API HTTP %d", resp.StatusCode)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

func (d *desecProvider) Present(domain, token, keyAuth string) error {
	info := dns01.GetChallengeInfo(domain, keyAuth)
	fqdn := strings.ToLower(strings.TrimSuffix(info.EffectiveFQDN, "."))
	quoted := fmt.Sprintf("%q", info.Value)
	d.mu.Lock()
	defer d.mu.Unlock()
	var lastErr error
	for _, zone := range candidateZones(fqdn) {
		sub := strings.TrimSuffix(fqdn, "."+zone)
		if sub == fqdn {
			sub = ""
		}
		subPath := sub
		if subPath == "" {
			subPath = "@"
		}
		records := []string{quoted}
		var existing struct {
			Records []string `json:"records"`
		}
		status, getErr := d.requestJSON(http.MethodGet, "/"+zone+"/rrsets/"+subPath+"/TXT/", nil, &existing)
		if getErr == nil {
			records = append([]string(nil), existing.Records...)
			found := false
			for _, r := range records {
				if r == quoted {
					found = true
					break
				}
			}
			if !found {
				records = append(records, quoted)
			}
		} else if status != http.StatusNotFound && status != 0 {
			lastErr = getErr
			continue
		}
		_, err := d.requestJSON(http.MethodPut, "/"+zone+"/rrsets/", []map[string]any{{
			"subname": sub,
			"type":    "TXT",
			"ttl":     3600,
			"records": records,
		}}, nil)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("invalid domain")
	}
	return fmt.Errorf("deSEC present TXT %s: %w", fqdn, lastErr)
}

func (d *desecProvider) CleanUp(domain, token, keyAuth string) error {
	info := dns01.GetChallengeInfo(domain, keyAuth)
	fqdn := strings.ToLower(strings.TrimSuffix(info.EffectiveFQDN, "."))
	quoted := fmt.Sprintf("%q", info.Value)
	d.mu.Lock()
	defer d.mu.Unlock()
	var lastErr error
	for _, zone := range candidateZones(fqdn) {
		sub := strings.TrimSuffix(fqdn, "."+zone)
		if sub == fqdn {
			sub = ""
		}
		subPath := sub
		if subPath == "" {
			subPath = "@"
		}
		var existing struct {
			Records []string `json:"records"`
		}
		status, getErr := d.requestJSON(http.MethodGet, "/"+zone+"/rrsets/"+subPath+"/TXT/", nil, &existing)
		if getErr != nil {
			if status != http.StatusNotFound {
				lastErr = getErr
			}
			continue
		}
		remaining := make([]string, 0, len(existing.Records))
		for _, r := range existing.Records {
			if r != quoted {
				remaining = append(remaining, r)
			}
		}
		_, err := d.requestJSON(http.MethodPut, "/"+zone+"/rrsets/", []map[string]any{{
			"subname": sub,
			"type":    "TXT",
			"ttl":     3600,
			"records": remaining,
		}}, nil)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}
