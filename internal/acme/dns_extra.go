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
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

func (d *desecProvider) Present(domain, token, keyAuth string) error {
	return d.changeTXT(domain, keyAuth, true)
}

func (d *desecProvider) CleanUp(domain, token, keyAuth string) error {
	return d.changeTXT(domain, keyAuth, false)
}

func (d *desecProvider) changeTXT(domain, keyAuth string, add bool) error {
	info := dns01.GetChallengeInfo(domain, keyAuth)
	fqdn := strings.ToLower(strings.TrimSuffix(info.EffectiveFQDN, "."))
	return d.updateRRSet(fqdn, fmt.Sprintf("%q", info.Value), add)
}

func (d *desecProvider) updateRRSet(fqdn, quoted string, add bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, zone := range candidateZones(fqdn) {
		sub := strings.TrimSuffix(fqdn, "."+zone)
		subPath := sub
		if sub == fqdn {
			sub, subPath = "", "@"
		}
		var existing struct {
			Records []string `json:"records"`
			TTL     int      `json:"ttl"`
		}
		status, err := d.requestJSON(http.MethodGet, "/"+zone+"/rrsets/"+subPath+"/TXT/", nil, &existing)
		if status == http.StatusNotFound {
			if !add {
				continue
			}
			existing.TTL = 3600
		} else if err != nil {
			return fmt.Errorf("deSEC read TXT %s: %w", fqdn, err)
		} else if existing.Records == nil || existing.TTL <= 0 {
			return fmt.Errorf("deSEC invalid TXT RRset for %s", fqdn)
		}
		records := make([]string, 0, len(existing.Records)+1)
		for _, record := range existing.Records {
			if record != quoted {
				records = append(records, record)
			}
		}
		if add {
			records = append(records, quoted)
		} else if len(records) == len(existing.Records) {
			return nil
		}
		status, err = d.requestJSON(http.MethodPut, "/"+zone+"/rrsets/", []map[string]any{{"subname": sub, "type": "TXT", "ttl": existing.TTL, "records": records}}, nil)
		if status != http.StatusNotFound {
			return err
		}
	}
	if add {
		return fmt.Errorf("deSEC no zone for %s", fqdn)
	}
	return nil
}
