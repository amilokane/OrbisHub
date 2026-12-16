package acme

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/orbishub/orbishub/internal/model"
)

// Both the form's environment-style names and the older API names refer to
// the same credentials. Normalize before merging so that either can rotate one key.
var dnsAliases = map[string]string{
	"CF_DNS_API_TOKEN":       "api_token",
	"ALICLOUD_ACCESS_KEY":    "access_key_id",
	"ALICLOUD_SECRET_KEY":    "access_key_secret",
	"DNSPOD_API_KEY":         "login_token",
	"PORKBUN_API_KEY":        "api_key",
	"PORKBUN_SECRET_API_KEY": "secret_api_key",
	"DESEC_TOKEN":            "api_token",
}

func credentialMap(input map[string]string) map[string]string {
	out := make(map[string]string)
	for k, v := range input {
		if strings.TrimSpace(v) != "" {
			out[k] = v
		}
	}
	for alias, name := range dnsAliases {
		if v, ok := out[alias]; ok {
			if out[name] == "" {
				out[name] = v
			}
			delete(out, alias)
		}
	}
	return out
}

func providerName(challenge string, credentials map[string]string) string {
	if challenge == "dns-01" {
		return credentials["provider"]
	}
	return challenge
}

// MergeDNSConfig validates credentials on metadata-only edits as well as issuance.
func MergeDNSConfig(old model.Certificate, next *model.Certificate, patch map[string]string) error {
	var previous map[string]string
	if old.DNSConfigJSON != "" && json.Unmarshal([]byte(old.DNSConfigJSON), &previous) != nil {
		return errors.New("invalid stored DNS configuration")
	}
	previous = credentialMap(previous)
	patch = credentialMap(patch)
	oldKind := providerName(old.ACMEChallenge, previous)
	kind := providerName(next.ACMEChallenge, patch)
	if next.ACMEChallenge == "dns-01" && kind == "" && oldKind != "http-01" {
		kind = oldKind
	}
	merged := map[string]string{}
	if next.Provider == old.Provider && kind == oldKind {
		merged = previous
	}
	for k, v := range patch {
		merged[k] = v
	}
	if next.Provider == "acme" {
		var required []string
		switch kind {
		case "http-01":
			if next.ACMEChallenge == "dns-01" {
				return errors.New("unsupported DNS provider")
			}
		case "alidns":
			required = []string{"access_key_id", "access_key_secret"}
		case "cloudflare":
			required = []string{"api_token"}
		case "dnspod":
			required = []string{"login_token"}
		case "porkbun":
			required = []string{"api_key", "secret_api_key"}
		case "desec":
			required = []string{"api_token"}
		default:
			return errors.New("unsupported DNS provider or ACME challenge")
		}
		for _, k := range required {
			if merged[k] == "" {
				return fmt.Errorf("%s requires DNS credential %s", kind, k)
			}
		}
		if next.ACMEChallenge == "dns-01" {
			merged["provider"] = kind
		}
	}
	raw, err := json.Marshal(merged)
	next.DNSConfigJSON = string(raw)
	return err
}
