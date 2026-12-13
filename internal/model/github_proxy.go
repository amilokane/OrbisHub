package model

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var (
	cgnatProxyPrefix   = netip.MustParsePrefix("100.64.0.0/10")
	safeProxyPathRegex = regexp.MustCompile(`^(/[A-Za-z0-9._~%/-]*)?$`)
)

// IsBlockedPublicAddr reports whether addr is non-public (local, private, link-local,
// CGNAT, multicast, or unspecified).
func IsBlockedPublicAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	return !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast() ||
		cgnatProxyPrefix.Contains(addr)
}

// ValidGitHubProxy accepts an empty value for direct downloads.
func ValidGitHubProxy(raw string) bool {
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" ||
		strings.ContainsAny(raw, "\\?#'\"`$|;&<>(){}*!") ||
		strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 ||
		strings.HasSuffix(u.Host, ":") || !safeProxyPathRegex.MatchString(u.Path) {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil && IsBlockedPublicAddr(addr) {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		return err == nil && n != 0
	}
	return true
}

func ValidSHA256(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
