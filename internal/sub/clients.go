package sub

import (
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

const residentialGroup = "Residential"

type clientNode struct {
	endpoint Endpoint
	config   obj
	line     string
}

func (e Endpoint) clientNode(format string) clientNode {
	node := clientNode{endpoint: e}
	if e.Hy2ObfsType == "gecko" {
		return node
	}
	switch format {
	case "mihomo":
		node.config = e.proxy(true)
	case "singbox":
		if e.Config.Transport != "xhttp" {
			node.config = e.proxy(false)
		}
	case "egern":
		node.config = e.egernProxy()
	case "surge", "loon":
		node.line = e.profileLine(format)
	}
	return node
}

type proxyGroups struct {
	selector, auto, residential []string
	sources                     []regionGroup
}

// Keep legacy profiles intact. On personal profiles only favorites participate
// in Auto, while all authorized routes remain available for manual selection.
func (g *proxyGroups) selectFavorites(nodes []clientNode) {
	var favorites []string
	used := make(map[string]bool)
	bySource := make(map[string][]string)
	var order []string
	hasScoped := false
	for _, node := range nodes {
		ep := node.endpoint
		used[ep.Name] = true
		if ep.RelayRequired || ep.NodeRole == "residential" && ep.DialerProxy != "" {
			continue
		}
		hasScoped = hasScoped || ep.ScopedExternal
		label := "自建"
		if ep.Source == "external" {
			label = "外部节点"
			if ep.SubscriptionName != "" {
				label = "机场 · " + ep.SubscriptionName
			}
			if ep.Favorite {
				favorites = append(favorites, ep.Name)
			}
		} else if ep.Source == "relay" {
			label = "中转"
		}
		if len(bySource[label]) == 0 {
			order = append(order, label)
		}
		bySource[label] = append(bySource[label], ep.Name)
	}
	if !hasScoped {
		return
	}
	selector := make([]string, 0, len(g.selector)+len(order))
	if len(favorites) > 0 {
		selector = append(selector, "Auto")
	}
	if len(order) > 1 {
		for _, label := range order {
			name := label
			for i := 2; used[name]; i++ {
				name = fmt.Sprintf("%s-%d", label, i)
			}
			used[name] = true
			g.sources = append(g.sources, regionGroup{Name: name, Members: bySource[label]})
			selector = append(selector, name)
		}
	}
	g.auto = favorites
	// A scoped non-residential endpoint always puts Auto first in clientNodes.
	g.selector = append(selector, g.selector[1:]...)
}

// ClientNames returns the supported routes in download order, without credentials.
func ClientNames(format string, eps []Endpoint) []string {
	names := make([]string, 0, len(eps))
	if format == "uri" || format == "base64" {
		for _, e := range eps {
			if e.DialerProxy == "" {
				names = append(names, e.Name)
			}
		}
	} else {
		nodes, _ := clientNodes(format, eps)
		for _, node := range nodes {
			names = append(names, node.endpoint.Name)
		}
	}
	return names
}

func clientNodes(format string, eps []Endpoint) ([]clientNode, proxyGroups) {
	nodes := make([]clientNode, len(eps))
	byName := make(map[string]int, len(eps))
	for i, e := range eps {
		nodes[i] = e.clientNode(format)
		byName[e.Name] = i
	}
	// A chain is usable only when each local hop can be rendered. A name
	// outside the subscription can refer to the user's existing policy.
	const (
		visiting = 1
		usable   = 2
		omitted  = 3
	)
	state := make([]int, len(eps))
	var available func(int) bool
	available = func(i int) bool {
		if state[i] != 0 {
			return state[i] == usable
		}
		state[i] = visiting
		node := nodes[i]
		ok := node.config != nil || node.line != ""
		if hop, exists := byName[node.endpoint.DialerProxy]; ok && exists && node.endpoint.DialerProxy != "" {
			ok = ok && available(hop)
			// Loon supports gRPC for standalone nodes but not chain hops.
			if format == "loon" && eps[hop].Config.Transport == "grpc" {
				ok = false
			}
		}
		if ok {
			state[i] = usable
		} else {
			state[i] = omitted
		}
		return ok
	}
	selected := make([]clientNode, 0, len(nodes))
	var g proxyGroups
	for i, node := range nodes {
		if !available(i) {
			continue
		}
		selected = append(selected, node)
		e := node.endpoint
		if e.RelayRequired || e.NodeRole == "residential" && e.DialerProxy != "" {
			g.residential = append(g.residential, e.Name)
		} else {
			g.auto = append(g.auto, e.Name)
		}
	}
	if len(g.auto) > 0 {
		g.selector = append([]string{"Auto"}, g.auto...)
	}
	if len(g.residential) > 0 {
		g.selector = append(g.selector, residentialGroup)
	}
	if len(g.auto) == 0 {
		direct := "DIRECT"
		if format == "singbox" {
			direct = "direct"
		}
		g.auto = []string{direct}
		if len(selected) == 0 {
			g.selector = []string{"Auto", direct}
		}
	}
	return selected, g
}

func (e Endpoint) Snippets() map[string]string {
	e = e.WithRelay("<你的前置中转名称>")
	snippets := make(map[string]string)
	for _, format := range []string{"mihomo", "egern", "singbox", "surge", "loon"} {
		node := e.clientNode(format)
		switch {
		case node.line != "":
			snippets[format] = profileNodes(format, []clientNode{node})
		case node.config != nil:
			var data []byte
			if format == "singbox" {
				var b strings.Builder
				encoder := json.NewEncoder(&b)
				encoder.SetEscapeHTML(false)
				encoder.SetIndent("", "  ")
				_ = encoder.Encode(node.config)
				snippets[format] = strings.TrimSpace(b.String())
				continue
			} else {
				data, _ = yaml.Marshal([]obj{node.config})
			}
			snippets[format] = strings.TrimSpace(string(data))
		}
	}
	return snippets
}

// Loon names a chain separately from its last hop. Keep the public endpoint
// name for the chain and generate a collision-free local name for that hop.
func profileParts(format string, nodes []clientNode) (proxyLines, chainLines string) {
	var proxies, chains strings.Builder
	used := make(map[string]bool)
	for _, node := range nodes {
		used[node.endpoint.Name] = true
		used[node.endpoint.DialerProxy] = true
	}
	for _, node := range nodes {
		e := node.endpoint
		name := e.Name
		if format == "loon" && e.DialerProxy != "" {
			base := e.Name + " (exit)"
			name = base
			for i := 2; used[name]; i++ {
				name = fmt.Sprintf("%s-%d", base, i)
			}
			used[name] = true
			fmt.Fprintf(&chains, "%s = %s, %s, udp=true\n", e.Name, profileValue(e.DialerProxy), profileValue(name))
		}
		fmt.Fprintf(&proxies, "%s = %s\n", name, node.line)
	}
	return proxies.String(), chains.String()
}

func profileNodes(format string, nodes []clientNode) string {
	proxyLines, chainLines := profileParts(format, nodes)
	var b strings.Builder
	b.WriteString("[Proxy]\n")
	b.WriteString(proxyLines)
	if chainLines != "" {
		b.WriteString("\n[Proxy Chain]\n")
		b.WriteString(chainLines)
	}
	return b.String()
}

func renderProfileWithTemplate(format string, nodes []clientNode, regions []regionGroup, tmpl string) []byte {
	names := make([]string, 0, len(nodes))
	for _, node := range nodes {
		names = append(names, profileValue(node.endpoint.Name))
	}
	var groupsBlock strings.Builder
	selectorItems := make([]string, 0, len(regions)+len(names))
	for _, rg := range regions {
		selectorItems = append(selectorItems, profileValue(rg.Name))
	}
	selectorItems = append(selectorItems, names...)
	if len(selectorItems) == 0 {
		selectorItems = append(selectorItems, "DIRECT")
	}
	groupsBlock.WriteString("PROXY = select, " + strings.Join(selectorItems, ", ") + "\n")
	for _, rg := range regions {
		members := make([]string, len(rg.Members))
		for i, m := range rg.Members {
			members[i] = profileValue(m)
		}
		groupsBlock.WriteString(fmt.Sprintf("%s = url-test, %s, url=https://www.gstatic.com/generate_204, interval=300\n", rg.Name, strings.Join(members, ", ")))
	}
	proxyLines, chainLines := profileParts(format, nodes)
	proxiesText := profileNodes(format, nodes)
	if strings.TrimSpace(tmpl) == "" {
		return []byte(proxiesText + "\n[Proxy Group]\n" + groupsBlock.String() + "\n[Rule]\nFINAL,PROXY\n")
	}
	out := tmpl
	hasProxiesPlaceholder := strings.Contains(out, "{{PROXIES}}")
	hasGroupsPlaceholder := strings.Contains(out, "{{PROXY_GROUPS}}")
	hasProxyNamesPlaceholder := strings.Contains(out, "{{PROXY_NAMES}}")
	hasProxyGroupSection := strings.Contains(strings.ToLower(out), "[proxy group]")
	if hasProxyNamesPlaceholder {
		namesJoined := strings.Join(names, ", ")
		if namesJoined == "" {
			namesJoined = "DIRECT"
		}
		out = strings.ReplaceAll(out, "{{PROXY_NAMES}}", namesJoined)
	}
	if hasProxiesPlaceholder {
		// Avoid duplicating [Proxy] or splitting subsequent template [Proxy] lines with [Proxy Chain].
		if strings.Contains(strings.ToLower(out), "[proxy]") {
			out = strings.ReplaceAll(out, "{{PROXIES}}", strings.TrimSpace(proxyLines))
			if chainLines != "" {
				lower := strings.ToLower(out)
				if idx := strings.Index(lower, "[proxy chain]"); idx >= 0 {
					eol := strings.IndexByte(out[idx:], '\n')
					if eol < 0 {
						out = out + "\n" + strings.TrimSpace(chainLines) + "\n"
					} else {
						pos := idx + eol + 1
						out = out[:pos] + strings.TrimSpace(chainLines) + "\n" + out[pos:]
					}
				} else {
					out = strings.TrimRight(out, "\r\n") + "\n\n[Proxy Chain]\n" + strings.TrimSpace(chainLines) + "\n"
				}
			}
		} else {
			out = strings.ReplaceAll(out, "{{PROXIES}}", strings.TrimSpace(proxiesText))
		}
	}
	if hasGroupsPlaceholder {
		out = strings.ReplaceAll(out, "{{PROXY_GROUPS}}", strings.TrimSpace(groupsBlock.String()))
	}
	if !hasProxiesPlaceholder {
		if !hasGroupsPlaceholder && !hasProxyNamesPlaceholder && !hasProxyGroupSection {
			out = proxiesText + "\n[Proxy Group]\n" + groupsBlock.String() + "\n" + strings.TrimSpace(out) + "\n"
		} else {
			out = proxiesText + "\n" + out
		}
	}
	return []byte(out)
}
