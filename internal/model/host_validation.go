package model

import (
	"errors"
	"math"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
)

// NormalizeConnectHost validates and normalizes a client-connectable host
// (domain, IPv4, or bare IPv6). Empty input returns ("", nil) so callers can
// decide whether empty is permitted.
//
// Rejects URLs, paths, queries, fragments, userinfo, host:port, control/space
// characters, IPv6 zones, and unspecified wildcard addresses (0.0.0.0, ::).
// Bracketed IPv6 literals such as "[2001:db8::1]" are normalized to bare IPv6
// ("2001:db8::1") so URI serializers add at most one bracket layer.
func NormalizeConnectHost(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if len(s) > 255 {
		return "", errors.New("host exceeds maximum length")
	}
	if strings.Contains(s, "://") || strings.ContainsAny(s, "/?#@\\") {
		return "", errors.New("enter a bare domain, IPv4, or IPv6 address without scheme, path, query, or credentials")
	}
	if strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", errors.New("host must not contain whitespace or control characters")
	}
	// Bracketed IPv6 literal without port: [2001:db8::1]
	if strings.HasPrefix(s, "[") || strings.HasSuffix(s, "]") {
		if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
			return "", errors.New("invalid bracketed IPv6 address")
		}
		inner := s[1 : len(s)-1]
		if strings.ContainsAny(inner, "[]") {
			return "", errors.New("invalid bracketed IPv6 address")
		}
		addr, err := netip.ParseAddr(inner)
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", errors.New("invalid IPv6 address")
		}
		if addr.IsUnspecified() {
			return "", errors.New("wildcard address is not connectable by clients")
		}
		return addr.String(), nil
	}
	// Bare IPv4 or IPv6 literal.
	if addr, err := netip.ParseAddr(s); err == nil {
		if addr.Zone() != "" {
			return "", errors.New("IP address with zone identifier is not allowed")
		}
		addr = addr.Unmap()
		if addr.IsUnspecified() {
			return "", errors.New("wildcard address is not connectable by clients")
		}
		return addr.String(), nil
	}
	// Reject host:port or malformed IPv6 containing colons.
	if strings.Contains(s, ":") {
		return "", errors.New("host must not include a port or invalid IPv6 syntax")
	}
	// Reject partial/invalid dotted numeric IPv4 such as 999.1.1.1 or 1.2.3.
	if isNumericDotHost(s) {
		return "", errors.New("invalid IPv4 address")
	}
	host := strings.ToLower(strings.TrimSuffix(s, "."))
	if !isValidDomainName(host) {
		return "", errors.New("invalid domain name, IPv4, or IPv6 address")
	}
	return host, nil
}

// IsConnectableHost returns the canonical bare host and true when raw is a
// non-empty, client-connectable domain, IPv4, or bare IPv6 address.
func IsConnectableHost(raw string) (string, bool) {
	norm, err := NormalizeConnectHost(raw)
	if err != nil || norm == "" {
		return "", false
	}
	return norm, true
}

// ExtractHostCandidate attempts to extract a connectable hostname from a pasted
// URL or host:port string for UI assistance (never auto-mutated silently).
func ExtractHostCandidate(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			if norm, err := NormalizeConnectHost(u.Hostname()); err == nil {
				return norm
			}
		}
		return ""
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		if norm, err := NormalizeConnectHost(h); err == nil {
			return norm
		}
	}
	if norm, err := NormalizeConnectHost(s); err == nil {
		return norm
	}
	return ""
}

// NormalizeRealitySNI normalizes a single Reality SNI input (accepting clean
// domain names or extracting the host from a pasted URL/host:port) into a
// lowercase valid DNS domain name. Rejects IPs, empty strings, userinfo, and
// invalid labels so probing, server configs, and client URIs use the exact
// same canonical domain.
func NormalizeRealitySNI(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("enter a valid domain name such as www.sony.jp")
	}
	if strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return "", errors.New("enter a valid domain name such as www.sony.jp")
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.User != nil || u.Hostname() == "" {
			return "", errors.New("enter a valid domain name such as www.sony.jp")
		}
		s = u.Hostname()
	} else {
		if strings.Contains(s, "@") {
			return "", errors.New("enter a valid domain name such as www.sony.jp")
		}
		if i := strings.IndexAny(s, "/?#"); i >= 0 {
			s = s[:i]
		}
		if h, _, err := net.SplitHostPort(s); err == nil {
			s = h
		}
	}
	s = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "."))
	if s == "" || len(s) > 253 || net.ParseIP(s) != nil || !strings.Contains(s, ".") || isNumericDotHost(s) {
		return "", errors.New("enter a valid domain name such as www.sony.jp")
	}
	if !isValidDomainName(s) {
		return "", errors.New("enter a valid domain name such as www.sony.jp")
	}
	return s, nil
}

// NormalizeRealitySNIList validates, normalizes, and deduplicates a list of
// Reality SNI domains while preserving first-seen order.
func NormalizeRealitySNIList(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, raw := range list {
		for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' }) {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			domain, err := NormalizeRealitySNI(trimmed)
			if err != nil {
				return nil, err
			}
			if !seen[domain] {
				seen[domain] = true
				out = append(out, domain)
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("reality_server_names requires at least one valid domain")
	}
	return out, nil
}

// NormalizeTags trims whitespace, drops empty entries, and deduplicates tags
// while preserving first-seen order.
func NormalizeTags(tags []string) []string {
	if len(tags) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, raw := range tags {
		t := strings.TrimSpace(raw)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// EffectiveTrafficMultiplier maps legacy stored 0 multipliers to 1x to match
// actual traffic accounting semantics.
func EffectiveTrafficMultiplier(m float64) float64 {
	if math.IsNaN(m) || math.IsInf(m, 0) || m <= 0 {
		return 1
	}
	return m
}

func isNumericDotHost(s string) bool {
	if s == "" {
		return false
	}
	hasDigit := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			hasDigit = true
		} else if c != '.' {
			return false
		}
	}
	return hasDigit
}

func isValidDomainName(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	// Permit single-label "localhost" for local tests; all other domains need at least one dot.
	if s == "localhost" {
		return true
	}
	if !strings.Contains(s, ".") {
		return false
	}
	labels := strings.Split(s, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-') {
				return false
			}
		}
	}
	// Final TLD label cannot be all-numeric.
	tld := labels[len(labels)-1]
	allDigits := true
	for i := 0; i < len(tld); i++ {
		if tld[i] < '0' || tld[i] > '9' {
			allDigits = false
			break
		}
	}
	return !allDigits
}
