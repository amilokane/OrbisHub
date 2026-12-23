package sub

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/orbishub/orbishub/internal/model"
	"gopkg.in/yaml.v3"
)

func ParseVisualRules(raw string) (rules model.SubVisualRules, err error) {
	if raw == "" {
		return rules, nil
	}
	if err = json.Unmarshal([]byte(raw), &rules); err != nil {
		return rules, err
	}
	return rules, ValidateVisualRules(rules)
}
func ValidateVisualRules(rules model.SubVisualRules) error {
	seen := map[string]bool{}
	groupMap := map[string]model.VisualProxyGroupRule{}
	for _, g := range rules.Groups {
		name := strings.TrimSpace(g.Name)
		if name == "" {
			return errors.New("proxy group name cannot be empty")
		}
		if seen[name] {
			return fmt.Errorf("duplicate proxy group name %q", name)
		}
		seen[name] = true
		switch g.Type {
		case "", "select", "url-test", "fallback", "load-balance":
		default:
			return fmt.Errorf("unsupported proxy group type %q", g.Type)
		}
		groupMap[name] = g
	}
	// Validate child group references & cycle detection via DFS.
	for _, g := range rules.Groups {
		for _, child := range g.ChildGroups {
			if child == "DIRECT" || child == "REJECT" {
				continue
			}
			if !seen[child] {
				return fmt.Errorf("proxy group %q references unknown child group %q", g.Name, child)
			}
		}
	}
	state := map[string]int{} // 0=unvisited, 1=visiting, 2=done
	var visit func(name string) error
	visit = func(name string) error {
		state[name] = 1
		for _, child := range groupMap[name].ChildGroups {
			if child == "DIRECT" || child == "REJECT" {
				continue
			}
			if state[child] == 1 {
				return fmt.Errorf("cycle detected in proxy group references involving %q -> %q", name, child)
			}
			if state[child] == 0 {
				if err := visit(child); err != nil {
					return err
				}
			}
		}
		state[name] = 2
		return nil
	}
	for _, g := range rules.Groups {
		if state[g.Name] == 0 {
			if err := visit(g.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func endpointSourceKind(ep Endpoint) string {
	if ep.Source == "relay" || ep.DialerProxy != "" {
		return "relay"
	}
	if ep.Source == "external" {
		return "external"
	}
	return "managed"
}

func OrderEndpoints(eps []Endpoint, rules model.SubVisualRules) []Endpoint {
	out := slices.Clone(eps)
	switch rules.OrderMode {
	case "name":
		sort.SliceStable(out, func(i, j int) bool {
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		})
	case "region":
		sort.SliceStable(out, func(i, j int) bool {
			ri := detectRegion(out[i].Name)
			rj := detectRegion(out[j].Name)
			if ri != rj {
				return ri < rj
			}
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		})
	case "self_hosted_first":
		sort.SliceStable(out, func(i, j int) bool {
			ei := out[i].Source == "external"
			ej := out[j].Source == "external"
			if ei != ej {
				return !ei
			}
			return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
		})
	case "manual":
		pos := make(map[string]int, len(rules.ManualOrder))
		for idx, name := range rules.ManualOrder {
			pos[name] = idx
		}
		sort.SliceStable(out, func(i, j int) bool {
			pi, oki := pos[out[i].Name]
			pj, okj := pos[out[j].Name]
			if oki && okj {
				return pi < pj
			}
			if oki != okj {
				return oki
			}
			return false
		})
	}
	return out
}

func detectRegion(name string) string {
	upper := strings.ToUpper(name)
	for _, code := range []string{"HK", "JP", "SG", "TW", "US", "UK", "DE", "KR", "FR", "CA", "AU"} {
		if strings.Contains(upper, code) {
			return code
		}
	}
	return "ZZ"
}

func matchEndpointRule(ep Endpoint, g model.VisualProxyGroupRule) bool {
	if slices.Contains(g.ManualExclude, ep.Name) {
		return false
	}
	if slices.Contains(g.ManualInclude, ep.Name) {
		return true
	}
	hasFilter := len(g.Protocols) > 0 || len(g.Sources) > 0 || len(g.Regions) > 0 || len(g.Tags) > 0
	if !hasFilter {
		return g.IncludeAutoNew
	}
	if len(g.Protocols) > 0 && !slices.Contains(g.Protocols, strings.ToLower(ep.Protocol)) {
		return false
	}
	if len(g.Sources) > 0 && !slices.Contains(g.Sources, endpointSourceKind(ep)) {
		return false
	}
	if len(g.Regions) > 0 {
		reg := detectRegion(ep.Name)
		if !slices.Contains(g.Regions, reg) {
			return false
		}
	}
	if len(g.Tags) > 0 {
		matchedTag := false
		for _, want := range g.Tags {
			if slices.Contains(ep.Node.Tags, want) {
				matchedTag = true
				break
			}
		}
		if !matchedTag {
			return false
		}
	}
	return true
}

func FormatCapabilityDiff(format string) model.SubFormatCapabilityDiff {
	f := strings.ToLower(strings.TrimSpace(format))
	switch f {
	case "mihomo", "clash":
		return model.SubFormatCapabilityDiff{
			Format:            f,
			SupportedFeatures: []string{"visual_proxy_groups", "node_ordering", "url_test", "fallback", "load_balance", "child_groups"},
		}
	case "singbox":
		return model.SubFormatCapabilityDiff{
			Format:              f,
			SupportedFeatures:   []string{"visual_proxy_groups", "node_ordering", "selector", "urltest", "child_groups"},
			UnsupportedFeatures: []string{"load_balance (mapped to urltest)"},
		}
	case "surge", "egern", "loon":
		return model.SubFormatCapabilityDiff{
			Format:              f,
			SupportedFeatures:   []string{"node_ordering", "base_template"},
			UnsupportedFeatures: []string{"visual_proxy_groups_auto_inject (edit raw template for custom groups)"},
		}
	default:
		return model.SubFormatCapabilityDiff{
			Format:              f,
			SupportedFeatures:   []string{"node_ordering"},
			UnsupportedFeatures: []string{"proxy_groups (URI/Base64 is a flat node list)"},
		}
	}
}

func RenderWithVisualRules(format string, eps []Endpoint, baseContent string, rules model.SubVisualRules, opts RenderOptions) ([]byte, []string, map[string]int, model.SubFormatCapabilityDiff, error) {
	rendered, orderedNames, groupCounts, _, diff, err := RenderWithVisualRulesDetailed(format, eps, baseContent, rules, opts)
	return rendered, orderedNames, groupCounts, diff, err
}

func RenderWithVisualRulesDetailed(format string, eps []Endpoint, baseContent string, rules model.SubVisualRules, opts RenderOptions) (rendered []byte, orderedNames []string, groupCounts map[string]int, groupNodes map[string][]string, diff model.SubFormatCapabilityDiff, err error) {
	if err = ValidateVisualRules(rules); err != nil {
		return nil, nil, nil, nil, FormatCapabilityDiff(format), err
	}
	ordered := OrderEndpoints(eps, rules)
	orderedNames = ClientNames(format, ordered)
	available := make(map[string]bool, len(orderedNames))
	for _, name := range orderedNames {
		available[name] = true
	}
	groupCounts = make(map[string]int, len(rules.Groups))
	groupNodes = make(map[string][]string, len(rules.Groups))
	groupProxies := make(map[string][]string, len(rules.Groups))
	byName := make(map[string]model.VisualProxyGroupRule, len(rules.Groups))
	for _, g := range rules.Groups {
		byName[g.Name] = g
	}
	// ValidateVisualRules rejects cycles. Resolve children first so an empty
	// nested group cannot turn into an implicit direct route.
	var resolve func(string) []string
	resolve = func(name string) []string {
		if members, ok := groupProxies[name]; ok {
			return members
		}
		g := byName[name]
		var members []string
		nodes := make([]string, 0)
		for _, child := range g.ChildGroups {
			switch child {
			case "DIRECT":
				if format == "singbox" {
					child = "direct"
				}
			case "REJECT":
				if format == "singbox" {
					continue
				}
			default:
				if len(resolve(child)) == 0 {
					continue
				}
				nodes = append(nodes, groupNodes[child]...)
			}
			members = append(members, child)
		}
		for _, ep := range ordered {
			if available[ep.Name] && matchEndpointRule(ep, g) {
				members = append(members, ep.Name)
				nodes = append(nodes, ep.Name)
			}
		}
		groupCounts[name] = len(members)
		groupNodes[name] = nodes
		groupProxies[name] = members
		return members
	}
	active := make([]model.VisualProxyGroupRule, 0, len(rules.Groups))
	for _, group := range rules.Groups {
		if len(resolve(group.Name)) > 0 {
			active = append(active, group)
		}
	}
	opts.visualGroups = len(rules.Groups) > 0
	diff = FormatCapabilityDiff(format)
	raw, _, err := RenderWithOptions(format, ordered, baseContent, opts)
	if err != nil {
		return nil, orderedNames, groupCounts, groupNodes, diff, err
	}
	if len(active) == 0 {
		return raw, orderedNames, groupCounts, groupNodes, diff, nil
	}

	f := strings.ToLower(strings.TrimSpace(format))
	switch f {
	case "mihomo", "clash":
		var doc map[string]any
		if uerr := yaml.Unmarshal(raw, &doc); uerr == nil && doc != nil {
			var visualGroups []map[string]any
			for _, g := range active {
				gType := g.Type
				if gType == "" {
					gType = "select"
				}
				entry := map[string]any{
					"name":    g.Name,
					"type":    gType,
					"proxies": groupProxies[g.Name],
				}
				if gType == "url-test" || gType == "fallback" || gType == "load-balance" {
					u := g.URL
					if u == "" {
						u = "http://www.gstatic.com/generate_204"
					}
					iv := g.Interval
					if iv <= 0 {
						iv = 300
					}
					entry["url"] = u
					entry["interval"] = iv
				}
				visualGroups = append(visualGroups, entry)
			}
			doc["proxy-groups"] = mergeNamed(visualGroups, doc["proxy-groups"], "name")
			if out, merr := yaml.Marshal(doc); merr == nil {
				return out, orderedNames, groupCounts, groupNodes, diff, nil
			}
		}
	case "singbox":
		var doc map[string]any
		if uerr := json.Unmarshal(raw, &doc); uerr == nil && doc != nil {
			var prepended []obj
			for _, g := range active {
				sbType := "selector"
				if g.Type == "url-test" || g.Type == "fallback" || g.Type == "load-balance" {
					sbType = "urltest"
				}
				entry := map[string]any{
					"type":      sbType,
					"tag":       g.Name,
					"outbounds": groupProxies[g.Name],
				}
				if sbType == "urltest" {
					u := g.URL
					if u == "" {
						u = "http://www.gstatic.com/generate_204"
					}
					iv := g.Interval
					if iv <= 0 {
						iv = 300
					}
					entry["url"] = u
					entry["interval"] = fmt.Sprintf("%ds", iv)
				}
				prepended = append(prepended, entry)
			}
			doc["outbounds"] = mergeNamed(prepended, doc["outbounds"], "tag")
			if out, merr := json.MarshalIndent(doc, "", "  "); merr == nil {
				return out, orderedNames, groupCounts, groupNodes, diff, nil
			}
		}
	}
	return raw, orderedNames, groupCounts, groupNodes, diff, nil
}
