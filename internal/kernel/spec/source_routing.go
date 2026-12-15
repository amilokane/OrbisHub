package spec

import (
	_ "embed"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/orbishub/orbishub/internal/model"
	"go4.org/netipx"
)

// CN entry from geoip.dat in the official Xray-core v26.11.9 Windows amd64
// release (SHA-256 283119b5c7679d3cc9a750e1b6da693ecfd42e5d5036b57f0c2d0505f76e36f4).
// Collapse adjacent prefixes per address family without expanding coverage.
// https://github.com/XTLS/Xray-core/releases/tag/v26.11.9
//
//go:embed cn.cidr
var mainlandCIDRs string

var mainlandSources = sync.OnceValues(func() (*netipx.IPSet, error) {
	var set netipx.IPSetBuilder
	for cidr := range strings.FieldsSeq(mainlandCIDRs) {
		prefix, err := netip.ParsePrefix(cidr)
		if err != nil {
			return nil, fmt.Errorf("embedded mainland CIDR: %w", err)
		}
		set.AddPrefix(prefix)
	}
	return set.IPSet()
})

// IsMainlandIP reports whether addr belongs to the embedded mainland China IP set.
func IsMainlandIP(addr netip.Addr) (bool, error) {
	if !addr.IsValid() {
		return false, nil
	}
	mainland, err := mainlandSources()
	if err != nil {
		return false, err
	}
	return mainland.Contains(addr.Unmap()), nil
}

var defaultMainlandRejectCIDRs = sync.OnceValues(func() ([]string, error) {
	mainland, err := mainlandSources()
	if err != nil {
		return nil, err
	}
	var allowed netipx.IPSetBuilder
	allowed.AddPrefix(netip.MustParsePrefix("127.0.0.0/8"))
	allowed.Add(netip.IPv6Loopback())
	allowedSet, err := allowed.IPSet()
	if err != nil {
		return nil, err
	}
	var set netipx.IPSetBuilder
	set.AddSet(mainland)
	set.RemoveSet(allowedSet)
	match, err := set.IPSet()
	if err != nil {
		return nil, err
	}
	prefixes := match.Prefixes()
	out := make([]string, len(prefixes))
	for i, p := range prefixes {
		out[i] = p.String()
	}
	return out, nil
})

// SourceRejectRule returns a source matcher for a reject action. Exceptions fall
// through to subsequent destination, relay and unlock rules.
func (ctx RenderContext) SourceRejectRule(kind string) (cidrs []string, invert bool, err error) {
	routing := ctx.RoutingConfig()
	if !routing.RelayWhitelistOnly && !routing.BlockCNInbound {
		return nil, false, nil
	}
	if !routing.RelayWhitelistOnly && len(routing.AllowedSourceCIDRs) == 0 && len(ctx.AllowedSourceCIDRs) == 0 {
		base, err := defaultMainlandRejectCIDRs()
		if err != nil {
			return nil, false, err
		}
		return slices.Clone(base), false, nil
	}
	var set netipx.IPSetBuilder
	set.AddPrefix(netip.MustParsePrefix("127.0.0.0/8"))
	set.Add(netip.IPv6Loopback())
	for _, sources := range [][]string{routing.AllowedSourceCIDRs, ctx.AllowedSourceCIDRs} {
		for _, raw := range sources {
			prefix, err := model.ParseSourcePrefix(raw)
			if err != nil {
				return nil, false, err
			}
			set.AddPrefix(prefix)
		}
	}
	switch {
	case !routing.RelayWhitelistOnly:
		allowed, err := set.IPSet()
		if err != nil {
			return nil, false, err
		}
		mainland, err := mainlandSources()
		if err != nil {
			return nil, false, err
		}
		set = netipx.IPSetBuilder{}
		set.AddSet(mainland)
		set.RemoveSet(allowed)
	case kind == TypeSingbox:
		invert = true
	default:
		set.Complement()
	}
	match, err := set.IPSet()
	if err != nil {
		return nil, false, err
	}
	for _, p := range match.Prefixes() {
		cidrs = append(cidrs, p.String())
	}
	return cidrs, invert, nil
}
