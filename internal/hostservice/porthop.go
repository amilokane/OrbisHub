package hostservice

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/orbishub/orbishub/internal/kernel/spec"
	p "github.com/orbishub/orbishub/internal/protocol"
)

type portHopHost interface {
	portHopBackend() string
	syncPortHops(context.Context, []p.PortHopRule) error
}

// ValidatePortHopRules validates and canonicalizes port hopping rules before kernel/firewall writes.
func ValidatePortHopRules(rules []p.PortHopRule) ([]p.PortHopRule, error) {
	if len(rules) > 32 {
		return nil, errors.New("at most 32 port hopping rules are allowed")
	}
	seenListen := make(map[int]bool, len(rules))
	var allRanges []spec.PortHopRange
	out := make([]p.PortHopRule, 0, len(rules))
	for _, r := range rules {
		if r.ListenPort < 1 || r.ListenPort > 65535 {
			return nil, fmt.Errorf("invalid listen port %d", r.ListenPort)
		}
		if seenListen[r.ListenPort] {
			return nil, fmt.Errorf("duplicate listen port %d", r.ListenPort)
		}
		seenListen[r.ListenPort] = true
		joined := strings.Join(r.PortRanges, ",")
		parsed, normalized, err := spec.ParsePortHopRanges(joined)
		if err != nil {
			return nil, err
		}
		if len(parsed) == 0 {
			continue
		}
		allRanges = append(allRanges, parsed...)
		out = append(out, p.PortHopRule{
			ListenPort: r.ListenPort,
			PortRanges: strings.Split(normalized, ","),
		})
	}
	slices.SortFunc(allRanges, func(a, b spec.PortHopRange) int {
		if a.Start != b.Start {
			return a.Start - b.Start
		}
		return a.End - b.End
	})
	for i := 1; i < len(allRanges); i++ {
		if allRanges[i].Start <= allRanges[i-1].End {
			return nil, errors.New("port hopping ranges overlap across inbounds")
		}
	}
	for _, r := range out {
		parsed, _, err := spec.ParsePortHopRanges(strings.Join(r.PortRanges, ","))
		if err != nil {
			return nil, err
		}
		for _, other := range out {
			if other.ListenPort == r.ListenPort {
				continue
			}
			for _, pr := range parsed {
				if other.ListenPort >= pr.Start && other.ListenPort <= pr.End {
					return nil, fmt.Errorf("port hopping range %s conflicts with listen port %d", pr.String(), other.ListenPort)
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b p.PortHopRule) int { return a.ListenPort - b.ListenPort })
	return out, nil
}

// EqualPortHopRules compares normalized snapshots, treating nil as empty.
func EqualPortHopRules(a, b []p.PortHopRule) bool {
	return slices.EqualFunc(a, b, func(x, y p.PortHopRule) bool {
		return x.ListenPort == y.ListenPort && slices.Equal(x.PortRanges, y.PortRanges)
	})
}

// syncPortHopsWithFallback applies port hopping rules preferring nftables, and
// transparently falls back to iptables when nft is installed on a host whose
// kernel lacks nf_tables support.
func syncPortHopsWithFallback(
	ctx context.Context,
	hasNFT, hasIPT bool,
	applyNFT, applyIPT func(context.Context, []p.PortHopRule) error,
	rules []p.PortHopRule,
) (backend string, err error) {
	if hasNFT {
		nftErr := applyNFT(ctx, rules)
		if nftErr == nil {
			return "nftables", nil
		}
		if hasIPT {
			if iptErr := applyIPT(ctx, rules); iptErr == nil {
				return "iptables", nil
			} else {
				return "nftables", fmt.Errorf("nftables failed (%w); iptables fallback failed (%w)", nftErr, iptErr)
			}
		}
		return "nftables", nftErr
	}
	if hasIPT {
		return "iptables", applyIPT(ctx, rules)
	}
	if len(rules) == 0 {
		return "none", nil
	}
	return "none", errors.New("neither nft nor iptables is installed on host")
}
