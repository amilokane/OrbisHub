//go:build linux

package hostservice

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/orbishub/orbishub/internal/kernel/spec"
	p "github.com/orbishub/orbishub/internal/protocol"
)

const (
	nftTableName       = "orbishub_hy2"
	legacyNFTTableName = "nodahub_hy2"
	iptChainName       = "ORBISHUB_HY2_HOP"
	legacyIPTChainName = "NODAHUB_HY2_HOP"
)

type linuxHost struct{}

// The service selects its runtime directory before accepting requests.
var xtablesLockEnv string
var activePortHopBackend atomic.Value

func findTrustedTool(name string) (string, bool) {
	for _, dir := range []string{"/usr/sbin/", "/sbin/", "/usr/bin/", "/bin/"} {
		full := dir + name
		if st, err := os.Stat(full); err == nil && st.Mode().IsRegular() {
			return full, true
		}
	}
	return "", false
}

func (linuxHost) portHopBackend() string {
	if v, ok := activePortHopBackend.Load().(string); ok && v != "" {
		return v
	}
	if _, ok := findTrustedTool("nft"); ok {
		return "nftables"
	}
	if _, ok := findTrustedTool("iptables"); ok {
		return "iptables"
	}
	return "none"
}

func (h linuxHost) syncPortHops(ctx context.Context, rules []p.PortHopRule) error {
	_, hasNFT := findTrustedTool("nft")
	_, hasIPT := findTrustedTool("iptables")
	active, _ := activePortHopBackend.Load().(string)
	// A backend switch could leave the previously managed rules live.
	switch active {
	case "iptables":
		return applyPortHopsIPTables(ctx, rules)
	case "nftables":
		return applyPortHopsNFT(ctx, rules)
	}
	backend, err := syncPortHopsWithFallback(ctx, hasNFT, hasIPT, applyPortHopsNFT, applyPortHopsIPTables, rules)
	if err == nil && backend != "none" {
		activePortHopBackend.Store(backend)
	}
	return err
}

func buildNFTPortHopScript(rules []p.PortHopRule) (string, error) {
	var b strings.Builder
	b.WriteString("table inet " + legacyNFTTableName + "\n")
	b.WriteString("delete table inet " + legacyNFTTableName + "\n")
	b.WriteString("table inet " + nftTableName + "\n")
	b.WriteString("delete table inet " + nftTableName + "\n")
	if len(rules) == 0 {
		return b.String(), nil
	}
	b.WriteString("table inet " + nftTableName + " {\n")
	b.WriteString("  chain prerouting {\n")
	b.WriteString("    type nat hook prerouting priority dstnat; policy accept;\n")
	for _, r := range rules {
		parsed, _, err := spec.ParsePortHopRanges(strings.Join(r.PortRanges, ","))
		if err != nil {
			return "", err
		}
		if len(parsed) == 0 {
			continue
		}
		elems := make([]string, len(parsed))
		for i, pr := range parsed {
			elems[i] = pr.String()
		}
		fmt.Fprintf(&b, "    udp dport { %s } redirect to :%d\n", strings.Join(elems, ", "), r.ListenPort)
	}
	b.WriteString("  }\n}\n")
	return b.String(), nil
}

func applyPortHopsNFT(ctx context.Context, rules []p.PortHopRule) error {
	nftBin, ok := findTrustedTool("nft")
	if !ok {
		return fmt.Errorf("required program nft is unavailable")
	}
	script, err := buildNFTPortHopScript(rules)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, nftBin, "-f", "-")
	cmd.Stdin = strings.NewReader(script)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return err
		}
		return fmt.Errorf("nftables port hopping: %s", msg)
	}
	return nil
}

func applyPortHopsIPTables(ctx context.Context, rules []p.PortHopRule) error {
	iptBin, ok := findTrustedTool("iptables")
	if !ok {
		return fmt.Errorf("required program iptables is unavailable")
	}
	type target struct {
		name string
		path string
	}
	bins := []target{{name: "iptables", path: iptBin}}
	if ip6Bin, ok := findTrustedTool("ip6tables"); ok {
		bins = append(bins, target{name: "ip6tables", path: ip6Bin})
	}
	for _, bin := range bins {
		if err := syncIPTablesBin(ctx, bin.name, bin.path, rules); err != nil {
			return err
		}
	}
	return nil
}

func listIPTablesNAT(ctx context.Context, binName, binPath string) ([]string, error) {
	cmd := exec.CommandContext(ctx, binPath, "-w", "5", "-t", "nat", "-S")
	cmd.Env = append(os.Environ(), xtablesLockEnv, "LC_ALL=C")
	listing, err := cmd.CombinedOutput()
	if err != nil {
		if binName == "ip6tables" && bytes.Contains(listing, []byte("Table does not exist")) {
			return nil, nil
		}
		return nil, fmt.Errorf("inspect %s NAT rules: %w", binName, err)
	}
	return strings.Split(string(listing), "\n"), nil
}

// Old journals only contain the rules. If nft is also installed, a previous
// fallback to iptables must be identified before replaying or clearing them.
func restorePortHopBackend(ctx context.Context, state diskState) {
	if len(state.PortHops) == 0 {
		return
	}
	if state.PortHopBackend == "iptables" || state.PortHopBackend == "nftables" {
		activePortHopBackend.Store(state.PortHopBackend)
		return
	}
	if bin, ok := findTrustedTool("iptables"); ok {
		lines, err := listIPTablesNAT(ctx, "iptables", bin)
		if err == nil && (slices.Contains(lines, "-N "+iptChainName) || slices.Contains(lines, "-N "+legacyIPTChainName)) {
			activePortHopBackend.Store("iptables")
		}
	}
}

func syncIPTablesBin(ctx context.Context, binName, binPath string, rules []p.PortHopRule) error {
	run := func(args ...string) error {
		fullArgs := append([]string{"-w", "5"}, args...)
		cmd := exec.CommandContext(ctx, binPath, fullArgs...)
		cmd.Env = append(os.Environ(), xtablesLockEnv)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return fmt.Errorf("%s %s: %s", binName, strings.Join(args, " "), msg)
			}
			return err
		}
		return nil
	}
	if len(rules) == 0 {
		// A missing chain is already clean. A failed inspection or removal must
		// leave the durable rules intact for a later retry.
		lines, err := listIPTablesNAT(ctx, binName, binPath)
		if err != nil {
			return err
		}
		for _, chain := range []string{iptChainName, legacyIPTChainName} {
			if !slices.Contains(lines, "-N "+chain) {
				continue
			}
			for _, line := range lines {
				if line == "-A PREROUTING -j "+chain {
					if err := run("-t", "nat", "-D", "PREROUTING", "-j", chain); err != nil {
						return err
					}
				}
			}
			if err := run("-t", "nat", "-F", chain); err != nil {
				return err
			}
			if err := run("-t", "nat", "-X", chain); err != nil {
				return err
			}
		}
		return nil
	}
	if binName == "ip6tables" {
		lines, err := listIPTablesNAT(ctx, binName, binPath)
		if err != nil || lines == nil {
			return err // IPv6 NAT may be absent on this kernel.
		}
	}
	// Best-effort cleanup of legacy NodaHub chain after upgrade.
	_ = run("-t", "nat", "-D", "PREROUTING", "-j", legacyIPTChainName)
	_ = run("-t", "nat", "-F", legacyIPTChainName)
	_ = run("-t", "nat", "-X", legacyIPTChainName)

	if restorePath, ok := findTrustedTool(binName + "-restore"); ok {
		var script strings.Builder
		script.WriteString("*nat\n")
		script.WriteString(":" + iptChainName + " - [0:0]\n")
		script.WriteString("-F " + iptChainName + "\n")
		for _, r := range rules {
			parsed, _, err := spec.ParsePortHopRanges(strings.Join(r.PortRanges, ","))
			if err != nil {
				return err
			}
			for _, pr := range parsed {
				specPort := strconv.Itoa(pr.Start)
				if pr.Start != pr.End {
					specPort = pr.ColonString()
				}
				fmt.Fprintf(&script, "-A %s -p udp --dport %s -j REDIRECT --to-ports %d\n", iptChainName, specPort, r.ListenPort)
			}
		}
		script.WriteString("COMMIT\n")
		cmd := exec.CommandContext(ctx, restorePath, "--noflush", "-w", "5")
		cmd.Env = append(os.Environ(), xtablesLockEnv)
		cmd.Stdin = strings.NewReader(script.String())
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return fmt.Errorf("%s-restore: %s", binName, msg)
			}
			return err
		}
		if err := run("-t", "nat", "-C", "PREROUTING", "-j", iptChainName); err != nil {
			if err := run("-t", "nat", "-I", "PREROUTING", "1", "-j", iptChainName); err != nil {
				return err
			}
		}
		return nil
	}
	_ = run("-t", "nat", "-N", iptChainName)
	if err := run("-t", "nat", "-F", iptChainName); err != nil {
		return err
	}
	for _, r := range rules {
		parsed, _, err := spec.ParsePortHopRanges(strings.Join(r.PortRanges, ","))
		if err != nil {
			return err
		}
		for _, pr := range parsed {
			specPort := strconv.Itoa(pr.Start)
			if pr.Start != pr.End {
				specPort = pr.ColonString()
			}
			if err := run("-t", "nat", "-A", iptChainName, "-p", "udp", "--dport", specPort, "-j", "REDIRECT", "--to-ports", strconv.Itoa(r.ListenPort)); err != nil {
				return err
			}
		}
	}
	if err := run("-t", "nat", "-C", "PREROUTING", "-j", iptChainName); err != nil {
		if err := run("-t", "nat", "-I", "PREROUTING", "1", "-j", iptChainName); err != nil {
			return err
		}
	}
	return nil
}
