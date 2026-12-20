package sub

import (
	"slices"
	"strings"
)

type RenderOptions struct {
	AutoRegionGroups bool
	visualGroups     bool
}

type regionSpec struct {
	label    string
	flags    []string
	keywords []string
}

var regionCatalog = []regionSpec{
	{label: "🇭🇰 香港", flags: []string{"🇭🇰"}, keywords: []string{"香港", "hong kong", "hongkong", "hkt", "hkbn", "hk"}},
	{label: "🇹🇼 台湾", flags: []string{"🇹🇼"}, keywords: []string{"台湾", "台灣", "taiwan", "hinet", "tw"}},
	{label: "🇯🇵 日本", flags: []string{"🇯🇵"}, keywords: []string{"日本", "东京", "大阪", "tokyo", "osaka", "japan", "jp"}},
	{label: "🇸🇬 新加坡", flags: []string{"🇸🇬"}, keywords: []string{"新加坡", "狮城", "singapore", "sg"}},
	{label: "🇺🇸 美国", flags: []string{"🇺🇸"}, keywords: []string{"美国", "美國", "洛杉矶", "圣何塞", "西雅图", "united states", "usa", "los angeles", "san jose", "us"}},
	{label: "🇰🇷 韩国", flags: []string{"🇰🇷"}, keywords: []string{"韩国", "首尔", "korea", "seoul", "kr"}},
	{label: "🇬🇧 英国", flags: []string{"🇬🇧"}, keywords: []string{"英国", "伦敦", "united kingdom", "london", "uk", "gb"}},
	{label: "🇩🇪 德国", flags: []string{"🇩🇪"}, keywords: []string{"德国", "法兰克福", "germany", "frankfurt", "de"}},
	{label: "🇳🇱 荷兰", flags: []string{"🇳🇱"}, keywords: []string{"荷兰", "阿姆斯特丹", "netherlands", "amsterdam", "nl"}},
	{label: "🇫🇷 法国", flags: []string{"🇫🇷"}, keywords: []string{"法国", "巴黎", "france", "paris", "fr"}},
	{label: "🇨🇦 加拿大", flags: []string{"🇨🇦"}, keywords: []string{"加拿大", "canada", "ca"}},
	{label: "🇦🇺 澳大利亚", flags: []string{"🇦🇺"}, keywords: []string{"澳大利亚", "澳洲", "悉尼", "australia", "sydney", "au"}},
}

func wordMatch(haystack, kw string) bool {
	if len(kw) <= 2 && kw[0] < 128 {
		// Short ISO code like "hk", "us", "jp": require token boundary so "custom" != "us".
		for i := 0; i <= len(haystack)-len(kw); i++ {
			if haystack[i:i+len(kw)] != kw {
				continue
			}
			leftOK := i == 0 || !isASCIILetter(haystack[i-1])
			rightOK := i+len(kw) == len(haystack) || !isASCIILetter(haystack[i+len(kw)])
			if leftOK && rightOK {
				return true
			}
		}
		return false
	}
	return strings.Contains(haystack, kw)
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// DetectRegion maps an endpoint's name and node tags to a canonical region group label.
func DetectRegion(name string, tags []string) string {
	for _, r := range regionCatalog {
		for _, f := range r.flags {
			if strings.Contains(name, f) {
				return r.label
			}
		}
	}
	joined := strings.ToLower(name + " " + strings.Join(tags, " "))
	for _, r := range regionCatalog {
		for _, kw := range r.keywords {
			if wordMatch(joined, kw) {
				return r.label
			}
		}
	}
	return ""
}

type regionGroup struct {
	Name    string
	Members []string
}

func buildRegionGroups(nodes []clientNode) []regionGroup {
	byRegion := make(map[string][]string)
	var order []string
	for _, node := range nodes {
		e := node.endpoint
		if e.RelayRequired || (e.NodeRole == "residential" && e.DialerProxy != "") {
			continue
		}
		label := DetectRegion(e.Name, e.Node.Tags)
		if label == "" {
			continue
		}
		if _, exists := byRegion[label]; !exists {
			order = append(order, label)
		}
		if !slices.Contains(byRegion[label], e.Name) {
			byRegion[label] = append(byRegion[label], e.Name)
		}
	}
	if len(order) < 2 {
		return nil
	}
	out := make([]regionGroup, 0, len(order))
	for _, label := range order {
		out = append(out, regionGroup{Name: label, Members: byRegion[label]})
	}
	return out
}
