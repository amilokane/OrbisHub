package notify

import (
	"fmt"
	"html"
	"math"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/orbishub/orbishub/internal/model"
)

// Message holds the plain-text summary (stored in notification_logs and shown in
// the web console), the rendered Telegram HTML card body, and optional inline URL buttons.
type Message struct {
	EventType string         `json:"event_type"`
	Badge     string         `json:"badge,omitempty"`
	Title     string         `json:"title"`
	Summary   string         `json:"summary"`
	HTML      string         `json:"html"`
	Buttons   []InlineButton `json:"buttons,omitempty"`
}

// PreviewItem represents a rendered sample notification for the Telegram settings preview UI.
type PreviewItem struct {
	EventType string         `json:"event_type"`
	Label     string         `json:"label"`
	Badge     string         `json:"badge,omitempty"`
	Title     string         `json:"title"`
	Summary   string         `json:"summary"`
	HTML      string         `json:"html"`
	Buttons   []InlineButton `json:"buttons,omitempty"`
}

type cardRow struct {
	Label string
	Value string // already HTML-escaped / formatted
}

func esc(s string) string {
	return html.EscapeString(s)
}

func code(s string) string {
	return "<code>" + esc(s) + "</code>"
}

func bold(s string) string {
	return "<b>" + esc(s) + "</b>"
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes-1 {
			break
		}
		b.WriteRune(r)
		count++
	}
	b.WriteRune('…')
	return b.String()
}

// FormatBytes formats a byte count into a concise human-readable string (e.g. "85.4 GB").
func FormatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	val := float64(n) / unit
	idx := 0
	for val >= unit && idx < len(units)-1 {
		val /= unit
		idx++
	}
	if val >= 100 {
		return fmt.Sprintf("%.1f %s", val, units[idx])
	}
	return fmt.Sprintf("%.2f %s", val, units[idx])
}

// FormatDurationCN formats a positive duration into concise Chinese text.
func FormatDurationCN(d time.Duration) string {
	if d <= 0 {
		return "不足 1 秒"
	}
	sec := int64(d.Round(time.Second).Seconds())
	if sec < 60 {
		return fmt.Sprintf("%d 秒", max(sec, 1))
	}
	days := sec / 86400
	hours := (sec % 86400) / 3600
	mins := (sec % 3600) / 60
	remSec := sec % 60
	switch {
	case days > 0 && hours > 0:
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	case days > 0:
		return fmt.Sprintf("%d 天", days)
	case hours > 0 && mins > 0:
		return fmt.Sprintf("%d 小时 %d 分", hours, mins)
	case hours > 0:
		return fmt.Sprintf("%d 小时", hours)
	case remSec > 0:
		return fmt.Sprintf("%d 分 %d 秒", mins, remSec)
	default:
		return fmt.Sprintf("%d 分", mins)
	}
}

// FormatRemainingCN formats the remaining time until target into concise Chinese text.
func FormatRemainingCN(target, now time.Time) string {
	diff := target.Sub(now)
	if diff <= 0 {
		return "已过期"
	}
	if diff < time.Hour {
		mins := max(int(math.Ceil(diff.Minutes())), 1)
		return fmt.Sprintf("剩余约 %d 分钟", mins)
	}
	if diff < 24*time.Hour {
		hours := int(diff.Hours())
		mins := int(diff.Minutes()) % 60
		if mins > 0 {
			return fmt.Sprintf("剩余 %d 小时 %d 分", hours, mins)
		}
		return fmt.Sprintf("剩余 %d 小时", hours)
	}
	days := int(diff.Hours()) / 24
	hours := int(diff.Hours()) % 24
	if hours > 0 {
		return fmt.Sprintf("剩余 %d 天 %d 小时", days, hours)
	}
	return fmt.Sprintf("剩余 %d 天", days)
}

// ProgressBar renders a sleek fixed-width visual progress bar with percentage.
func ProgressBar(pct float64, width int) string {
	if width <= 0 {
		width = 10
	}
	clamped := math.Max(0, math.Min(100, pct))
	filled := int(math.Round(clamped / 100 * float64(width)))
	filled = max(0, min(width, filled))
	return strings.Repeat("▰", filled) + strings.Repeat("▱", width-filled) + fmt.Sprintf(" %.1f%%", pct)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now()
	}
	return t.Format("2006-01-02 15:04")
}

// isValidTelegramButtonURL verifies that a URL is accepted by Telegram's inline_keyboard
// URL buttons (public http/https host, no localhost/private IPs or userinfo).
func isValidTelegramButtonURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return !IsBlockedOutboundAddr(addr)
	}
	return strings.Contains(host, ".")
}

func buildPanelButton(hubURL, relPath, text string) []InlineButton {
	raw := strings.TrimSpace(hubURL)
	if raw == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return nil
	}
	href := strings.TrimRight(u.String(), "/")
	if relPath != "" {
		href += "/" + strings.TrimLeft(relPath, "/")
	}
	if !isValidTelegramButtonURL(href) {
		return nil
	}
	return []InlineButton{{Text: truncateRunes(text, 48), URL: href}}
}

func formatTagsCode(tags []string) string {
	var clean []string
	for _, t := range tags {
		if s := strings.TrimSpace(t); s != "" {
			clean = append(clean, code(s))
		}
		if len(clean) >= 4 {
			break
		}
	}
	return strings.Join(clean, " · ")
}

const cardDivider = "┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈"

func renderCard(icon, header, badge, heroTitle, heroCode string, rows []cardRow) string {
	var b strings.Builder
	if icon != "" {
		b.WriteString(icon)
		b.WriteByte(' ')
	}
	b.WriteString(bold(header))
	if tag := strings.TrimSpace(badge); tag != "" {
		b.WriteString(" · ")
		b.WriteString(esc(tag))
	}
	if hero := strings.TrimSpace(heroTitle); hero != "" {
		b.WriteByte('\n')
		b.WriteString(bold(hero))
		if hc := strings.TrimSpace(heroCode); hc != "" {
			b.WriteString("  ")
			b.WriteString(code(hc))
		}
	}
	if len(rows) > 0 {
		b.WriteByte('\n')
		b.WriteString(cardDivider)
		for _, row := range rows {
			b.WriteString("\n▸ ")
			if row.Label != "" {
				b.WriteString(esc(row.Label))
				b.WriteString("：")
			}
			b.WriteString(row.Value)
		}
	}
	return b.String()
}

func BuildTest(appVersion, hubURL string, now time.Time) Message {
	_ = now
	ver := strings.TrimSpace(appVersion)
	if ver == "" {
		ver = "dev"
	}
	if !strings.HasPrefix(ver, "v") {
		ver = "v" + ver
	}
	badge := "连接正常"
	rows := []cardRow{
		{Label: "通道状态", Value: "Telegram Bot 推送正常"},
		{Label: "模板样式", Value: "移动端精简状态卡片"},
		{Label: "当前版本", Value: code(ver)},
	}
	return Message{
		EventType: "test",
		Badge:     badge,
		Title:     "OrbisHub 通知测试",
		Summary:   "Telegram 通知通道连接正常，已启用移动端精简状态卡片模板。",
		HTML:      renderCard("✨", "OrbisHub 通知测试", badge, "OrbisHub Control Hub", ver, rows),
		Buttons:   buildPanelButton(hubURL, "/settings?tab=notifications", "打开通知设置"),
	}
}

func BuildHostOffline(nodeID int64, name, host string, tags []string, lastSeen *time.Time, hubURL string, now time.Time) Message {
	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = fmt.Sprintf("主机 #%d", nodeID)
	}
	badge := "离线"
	rows := []cardRow{}
	if h := strings.TrimSpace(host); h != "" {
		rows = append(rows, cardRow{Label: "入口地址", Value: code(h)})
	}
	if tagStr := formatTagsCode(tags); tagStr != "" {
		rows = append(rows, cardRow{Label: "节点标签", Value: tagStr})
	}
	if lastSeen != nil && !lastSeen.IsZero() {
		rows = append(rows, cardRow{Label: "最后心跳", Value: code(formatTime(lastSeen.In(now.Location())))})
	}
	rows = append(rows, cardRow{Label: "连接状态", Value: code("Agent 已断开")})
	return Message{
		EventType: "host_offline",
		Badge:     badge,
		Title:     fmt.Sprintf("主机离线告警 · %s", displayName),
		Summary:   fmt.Sprintf("主机 %s (#%d) 已断开连接。", displayName, nodeID),
		HTML:      renderCard("🔴", "主机离线告警", badge, displayName, fmt.Sprintf("#%d", nodeID), rows),
		Buttons:   buildPanelButton(hubURL, fmt.Sprintf("/hosts/%d", nodeID), "查看 "+displayName),
	}
}

func BuildHostOnline(nodeID int64, name, host string, downtime time.Duration, hubURL string, now time.Time) Message {
	_ = now
	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = fmt.Sprintf("主机 #%d", nodeID)
	}
	badge := "已恢复"
	rows := []cardRow{}
	if h := strings.TrimSpace(host); h != "" {
		rows = append(rows, cardRow{Label: "入口地址", Value: code(h)})
	}
	if downtime > 0 {
		rows = append(rows, cardRow{Label: "离线时长", Value: code(FormatDurationCN(downtime))})
	}
	rows = append(rows, cardRow{Label: "当前状态", Value: code("Agent 已重新上线")})
	summary := fmt.Sprintf("主机 %s (#%d) 已恢复连接。", displayName, nodeID)
	if downtime > 0 {
		summary = fmt.Sprintf("主机 %s (#%d) 已恢复连接（离线 %s）。", displayName, nodeID, FormatDurationCN(downtime))
	}
	return Message{
		EventType: "host_online",
		Badge:     badge,
		Title:     fmt.Sprintf("主机恢复在线 · %s", displayName),
		Summary:   summary,
		HTML:      renderCard("🟢", "主机恢复在线", badge, displayName, fmt.Sprintf("#%d", nodeID), rows),
		Buttons:   buildPanelButton(hubURL, fmt.Sprintf("/hosts/%d", nodeID), "查看 "+displayName),
	}
}

func BuildLatencyAlert(nodeID int64, nodeName, probeName string, ok bool, latencyMs int64, lossPct float64, latThresholdMs, lossThresholdPct int, hubURL string, now time.Time) Message {
	_ = now
	displayName := strings.TrimSpace(nodeName)
	if displayName == "" {
		displayName = fmt.Sprintf("主机 #%d", nodeID)
	}
	statusText := "探测异常"
	badge := "线路异常"
	switch {
	case !ok:
		statusText, badge = "探测超时 / 不可达", "探针超时"
	case lossPct >= float64(lossThresholdPct) && latencyMs >= int64(latThresholdMs):
		statusText, badge = "高延迟且高丢包", "高延迟 / 丢包"
	case lossPct >= float64(lossThresholdPct):
		statusText, badge = "丢包率超限", "高丢包"
	case latencyMs >= int64(latThresholdMs):
		statusText, badge = "网络延迟超限", "高延迟"
	}
	latText := code(fmt.Sprintf("%d ms", latencyMs))
	if !ok {
		latText = code("超时")
	} else if latThresholdMs > 0 {
		latText += fmt.Sprintf("（阈值 %d ms）", latThresholdMs)
	}
	lossText := code(fmt.Sprintf("%.1f%%", lossPct))
	if lossThresholdPct > 0 {
		lossText += fmt.Sprintf("（阈值 %d%%）", lossThresholdPct)
	}
	rows := []cardRow{
		{Label: "探测目标", Value: code(probeName)},
		{Label: "当前延迟", Value: latText},
		{Label: "当前丢包", Value: lossText},
		{Label: "诊断状态", Value: code(statusText)},
	}
	summary := fmt.Sprintf("主机 %s 探测 %s 异常：%s（延迟 %d ms，丢包 %.1f%%）。", displayName, probeName, statusText, latencyMs, lossPct)
	if !ok {
		summary = fmt.Sprintf("主机 %s 探测 %s 超时不可达（丢包 %.1f%%）。", displayName, probeName, lossPct)
	}
	return Message{
		EventType: "latency_alert",
		Badge:     badge,
		Title:     fmt.Sprintf("网络质量波动 · %s", displayName),
		Summary:   summary,
		HTML:      renderCard("⚡", "网络质量波动", badge, displayName, fmt.Sprintf("#%d", nodeID), rows),
		Buttons:   buildPanelButton(hubURL, fmt.Sprintf("/hosts/%d", nodeID), "查看延迟与路由"),
	}
}

func BuildQuotaAlert(resourceKind string, resourceID int64, name string, used, limit int64, thresholdPct int, exhausted bool, hubURL string, now time.Time) Message {
	_ = now
	kindLabel, heroName, relPath, btnText, badge := "用户账号", "👤 "+name, "/users", "进入用户管理", "用户配额"
	if resourceKind == "node" {
		kindLabel, heroName, relPath, btnText, badge = "主机节点", name, fmt.Sprintf("/hosts/%d", resourceID), "查看 "+name, "主机配额"
	}
	pct := 0.0
	if limit > 0 {
		pct = float64(used) / float64(limit) * 100
	}
	icon, header, stateLabel, stateVal := "🟠", "流量配额预警", "触发条件", fmt.Sprintf("已达告警阈值 %s", code(fmt.Sprintf("%d%%", thresholdPct)))
	if exhausted {
		icon, header, stateLabel, stateVal, badge = "⛔", "流量配额耗尽", "当前状态", "已断开活跃连接并暂停代理访问", "已停用转发"
	}
	remain := max(limit-used, 0)
	rows := []cardRow{
		{Label: "已用配额", Value: fmt.Sprintf("%s / %s", code(FormatBytes(used)), code(FormatBytes(limit)))},
		{Label: "使用进度", Value: code(ProgressBar(pct, 10))},
		{Label: "剩余可用", Value: code(FormatBytes(remain))},
		{Label: stateLabel, Value: stateVal},
	}
	summary := fmt.Sprintf("%s %s (#%d) 已使用 %s / %s (%.1f%%)。", kindLabel, name, resourceID, FormatBytes(used), FormatBytes(limit), pct)
	return Message{
		EventType: "quota_alert",
		Badge:     badge,
		Title:     fmt.Sprintf("%s · %s", header, name),
		Summary:   summary,
		HTML:      renderCard(icon, header, badge, heroName, fmt.Sprintf("#%d", resourceID), rows),
		Buttons:   buildPanelButton(hubURL, relPath, btnText),
	}
}

func BuildExpiryAlert(resourceKind string, resourceID int64, name, extra string, expireAt time.Time, hubURL string, now time.Time) Message {
	kindLabel, heroName, relPath, btnText, badge := "用户账号", "👤 "+name, "/users", "进入用户管理", "用户到期"
	switch resourceKind {
	case "node":
		kindLabel, heroName, relPath, btnText, badge = "主机节点", name, fmt.Sprintf("/hosts/%d", resourceID), "查看 "+name, "主机到期"
	case "cert":
		kindLabel, heroName, relPath, btnText, badge = "TLS 证书", name, "/certificates", "打开证书管理", "证书到期"
	}
	remain := FormatRemainingCN(expireAt, now)
	expireStr := formatTime(expireAt.In(now.Location()))
	rows := []cardRow{}
	if strings.TrimSpace(extra) != "" {
		label := "关联信息"
		if resourceKind == "cert" {
			label = "证书域名"
		} else if resourceKind == "node" {
			label = "主机地址"
		}
		rows = append(rows, cardRow{Label: label, Value: code(extra)})
	}
	rows = append(rows,
		cardRow{Label: "到期时间", Value: code(expireStr)},
		cardRow{Label: "剩余时间", Value: bold(remain)},
	)
	return Message{
		EventType: "expiry_alert",
		Badge:     badge,
		Title:     fmt.Sprintf("即将到期提醒 · %s", name),
		Summary:   fmt.Sprintf("%s %s (#%d) 将于 %s 到期（%s）。", kindLabel, name, resourceID, expireStr, remain),
		HTML:      renderCard("⏳", "即将到期提醒", badge, heroName, fmt.Sprintf("#%d", resourceID), rows),
		Buttons:   buildPanelButton(hubURL, relPath, btnText),
	}
}

func BuildDDNSChange(nodeID int64, name string, oldV4, newV4, oldV6, newV6, recordDomain string, hubURL string, now time.Time) Message {
	_ = now
	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = fmt.Sprintf("主机 #%d", nodeID)
	}
	badge := "已同步"
	rows := []cardRow{}
	var parts []string
	if newV4 != "" && newV4 != oldV4 {
		if oldV4 != "" {
			rows = append(rows, cardRow{Label: "IPv4 变更", Value: fmt.Sprintf("%s → %s", code(oldV4), code(newV4))})
			parts = append(parts, fmt.Sprintf("IPv4 %s → %s", oldV4, newV4))
		} else {
			rows = append(rows, cardRow{Label: "IPv4 地址", Value: code(newV4)})
			parts = append(parts, fmt.Sprintf("IPv4 %s", newV4))
		}
	}
	if newV6 != "" && newV6 != oldV6 {
		if oldV6 != "" {
			rows = append(rows, cardRow{Label: "IPv6 变更", Value: fmt.Sprintf("%s → %s", code(oldV6), code(newV6))})
			parts = append(parts, fmt.Sprintf("IPv6 %s → %s", oldV6, newV6))
		} else {
			rows = append(rows, cardRow{Label: "IPv6 地址", Value: code(newV6)})
			parts = append(parts, fmt.Sprintf("IPv6 %s", newV6))
		}
	}
	summary := fmt.Sprintf("主机 %s (#%d) 公网 IP 已更新：%s。", displayName, nodeID, strings.Join(parts, "，"))
	if strings.TrimSpace(recordDomain) != "" {
		rows = append(rows,
			cardRow{Label: "同步域名", Value: code(recordDomain)},
			cardRow{Label: "解析状态", Value: "DNS 记录已自动更新"},
		)
		summary += fmt.Sprintf(" DNS 记录 %s 已同步。", recordDomain)
	}
	return Message{
		EventType: "ddns_change",
		Badge:     badge,
		Title:     fmt.Sprintf("DDNS IP 变更 · %s", displayName),
		Summary:   summary,
		HTML:      renderCard("🌐", "DDNS 公网 IP 变更", badge, displayName, fmt.Sprintf("#%d", nodeID), rows),
		Buttons:   buildPanelButton(hubURL, fmt.Sprintf("/hosts/%d", nodeID), "查看 "+displayName),
	}
}

func BuildDDNSError(nodeID int64, name, recordDomain, provider, reason string, hubURL string, now time.Time) Message {
	_ = now
	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = fmt.Sprintf("主机 #%d", nodeID)
	}
	cleanReason := truncateRunes(reason, 400)
	rows := []cardRow{}
	if strings.TrimSpace(recordDomain) != "" {
		rows = append(rows, cardRow{Label: "目标域名", Value: code(recordDomain)})
	}
	if strings.TrimSpace(provider) != "" {
		rows = append(rows, cardRow{Label: "DNS 服务商", Value: code(provider)})
	}
	rows = append(rows, cardRow{Label: "失败原因", Value: esc(cleanReason)})
	badge := "同步异常"
	if strings.TrimSpace(provider) != "" {
		badge = provider
	}
	return Message{
		EventType: "ddns_error",
		Badge:     badge,
		Title:     fmt.Sprintf("DDNS 同步失败 · %s", displayName),
		Summary:   fmt.Sprintf("主机 %s (#%d) DDNS 同步失败：%s", displayName, nodeID, cleanReason),
		HTML:      renderCard("⚠️", "DDNS 同步失败", badge, displayName, fmt.Sprintf("#%d", nodeID), rows),
		Buttons:   buildPanelButton(hubURL, fmt.Sprintf("/hosts/%d", nodeID), "检查 DDNS 设置"),
	}
}

func BuildCertRenewFailed(certID int64, name, domain, provider, reason string, hubURL string, now time.Time) Message {
	_ = now
	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = domain
	}
	badge := "续签失败"
	cleanReason := truncateRunes(reason, 400)
	rows := []cardRow{}
	if strings.TrimSpace(domain) != "" {
		rows = append(rows, cardRow{Label: "证书域名", Value: code(domain)})
	}
	if strings.TrimSpace(provider) != "" {
		rows = append(rows, cardRow{Label: "签发方式", Value: code(provider)})
	}
	rows = append(rows, cardRow{Label: "失败原因", Value: esc(cleanReason)})
	return Message{
		EventType: "cert_renew_failed",
		Badge:     badge,
		Title:     fmt.Sprintf("证书续签失败 · %s", displayName),
		Summary:   fmt.Sprintf("证书 %s (%s, #%d) 自动续签失败：%s", displayName, domain, certID, cleanReason),
		HTML:      renderCard("🔐", "证书自动续签失败", badge, displayName, fmt.Sprintf("#%d", certID), rows),
		Buttons:   buildPanelButton(hubURL, "/certificates", "打开证书管理"),
	}
}

// BuildGeneric wraps a plain title and message into the unified HTML card style.
func BuildGeneric(eventType, title, message, hubURL string, now time.Time) Message {
	_ = now
	icon := "🔔"
	switch eventType {
	case "host_offline":
		icon = "🔴"
	case "host_online":
		icon = "🟢"
	case "latency_alert":
		icon = "⚡"
	case "quota_alert":
		icon = "🟠"
	case "expiry_alert":
		icon = "⏳"
	case "ddns_change":
		icon = "🌐"
	case "ddns_error":
		icon = "⚠️"
	case "cert_renew_failed":
		icon = "🔐"
	case "test":
		icon = "✨"
	}
	rows := []cardRow{}
	if strings.TrimSpace(message) != "" {
		rows = append(rows, cardRow{Label: "事件详情", Value: esc(truncateRunes(message, 800))})
	}
	return Message{
		EventType: eventType,
		Title:     title,
		Summary:   message,
		HTML:      renderCard(icon, title, "", "", "", rows),
		Buttons:   buildPanelButton(hubURL, "", "打开控制台"),
	}
}

func BuildUserIPBurst(userID int64, username string, activeCount, limit int, ips []string, suspendedMinutes int, hubURL string, now time.Time) Message {
	_ = now
	badge := "多 IP 预警"
	actionText := "仅记录并告警"
	icon := "🛡️"
	if suspendedMinutes > 0 {
		badge = fmt.Sprintf("临时熔断 %dm", suspendedMinutes)
		actionText = fmt.Sprintf("已自动临时熔断 %d 分钟（订阅令牌不变）", suspendedMinutes)
		icon = "🚨"
	}
	preview := strings.Join(ips[:min(len(ips), 4)], ", ")
	if len(ips) > 4 {
		preview += fmt.Sprintf(" 等 %d 个", len(ips))
	}
	rows := []cardRow{
		{Label: "活跃源 IP", Value: fmt.Sprintf("%s / 阈值 %s", code(fmt.Sprintf("%d", activeCount)), code(fmt.Sprintf("%d", limit)))},
		{Label: "样本地址", Value: code(preview)},
		{Label: "风控动作", Value: actionText},
	}
	summary := fmt.Sprintf("用户 %s (#%d) 5 分钟内检测到 %d 个活跃源 IP（上限 %d）。%s", username, userID, activeCount, limit, actionText)
	return Message{
		EventType: "ip_burst_alert",
		Badge:     badge,
		Title:     fmt.Sprintf("并发 IP 超限 · %s", username),
		Summary:   summary,
		HTML:      renderCard(icon, "用户并发 IP 风控", badge, "👤 "+username, fmt.Sprintf("#%d", userID), rows),
		Buttons:   buildPanelButton(hubURL, fmt.Sprintf("/users?user=%d", userID), "查看用户详情"),
	}
}

func BuildUnlockDegraded(nodeID int64, name string, degraded []string, hubURL string, now time.Time) Message {
	_ = now
	displayName := strings.TrimSpace(name)
	if displayName == "" {
		displayName = fmt.Sprintf("主机 #%d", nodeID)
	}
	rows := []cardRow{
		{Label: "降级服务", Value: code(strings.Join(degraded, " · "))},
		{Label: "巡检状态", Value: "原解锁服务已不可用或降级，请检查出口 IP 质量"},
	}
	summary := fmt.Sprintf("主机 %s (#%d) 解锁状态降级：%s。", displayName, nodeID, strings.Join(degraded, ", "))
	return Message{
		EventType: "unlock_alert",
		Badge:     "解锁降级",
		Title:     fmt.Sprintf("解锁掉线告警 · %s", displayName),
		Summary:   summary,
		HTML:      renderCard("📺", "解锁巡检降级", "解锁降级", displayName, fmt.Sprintf("#%d", nodeID), rows),
		Buttons:   buildPanelButton(hubURL, fmt.Sprintf("/hosts/%d?tab=network", nodeID), "查看解锁详情"),
	}
}

// BuildPreviews returns sample rendered cards for every Telegram event type.
func BuildPreviews(cfg model.TelegramConfig, appVersion, hubURL string, now time.Time) []PreviewItem {
	lastSeen := now.Add(-35 * time.Second)
	quotaLimit := int64(200) << 30
	pct := max(cfg.QuotaThresholdPct, 1)
	quotaUsed := quotaLimit / 100 * int64(pct)
	latThreshold := max(cfg.LatencyThresholdMs, 10)
	lossThreshold := max(cfg.LossThresholdPct, 1)

	previewURL := hubURL
	if strings.TrimSpace(previewURL) == "" {
		previewURL = "https://hub.example.com"
	}

	samples := []struct {
		label string
		msg   Message
	}{
		{"主机离线", BuildHostOffline(3, "🇺🇸 US-LosAngeles", "us-la.example.com", []string{"美西", "CN2 GIA"}, &lastSeen, previewURL, now)},
		{"主机恢复", BuildHostOnline(3, "🇺🇸 US-LosAngeles", "us-la.example.com", 4*time.Minute+18*time.Second, previewURL, now)},
		{"延迟丢包", BuildLatencyAlert(5, "🇯🇵 JP-Tokyo-IIJ", "电信上海", true, int64(latThreshold+48), float64(lossThreshold)+5.0, latThreshold, lossThreshold, previewURL, now)},
		{"配额预警", BuildQuotaAlert("node", 2, "🇭🇰 HK-IEPL-01", quotaUsed, quotaLimit, pct, pct >= 100, previewURL, now)},
		{"到期提醒", BuildExpiryAlert("node", 3, "🇺🇸 US-LosAngeles", "us-la.example.com", now.Add(5*24*time.Hour+6*time.Hour), previewURL, now)},
		{"DDNS 变更", BuildDDNSChange(7, "🇹🇼 TW-Hinet-ISP", "198.51.100.12", "203.0.113.45", "", "", "tw-home.example.com", previewURL, now)},
		{"DDNS 异常", BuildDDNSError(7, "🇹🇼 TW-Hinet-ISP", "tw-home.example.com", "cloudflare", "Cloudflare API HTTP 503: upstream timeout", previewURL, now)},
		{"证书续签失败", BuildCertRenewFailed(4, "Edge Wildcard", "*.example.com", "acme / dns-01", "DNS propagation timeout waiting for TXT record", previewURL, now)},
		{"测试通知", BuildTest(appVersion, previewURL, now)},
	}
	out := make([]PreviewItem, 0, len(samples))
	for _, s := range samples {
		out = append(out, PreviewItem{
			EventType: s.msg.EventType,
			Label:     s.label,
			Badge:     s.msg.Badge,
			Title:     s.msg.Title,
			Summary:   s.msg.Summary,
			HTML:      s.msg.HTML,
			Buttons:   s.msg.Buttons,
		})
	}
	return out
}
