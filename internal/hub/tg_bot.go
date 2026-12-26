package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
)

type tgUpdate struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		From struct {
			ID        int64  `json:"id"`
			IsBot     bool   `json:"is_bot"`
			Username  string `json:"username"`
			FirstName string `json:"first_name"`
		} `json:"from"`
		Chat struct {
			Type string `json:"type"`
			ID   int64  `json:"id"`
		} `json:"chat"`
		Text string `json:"text"`
	} `json:"message"`
}

var defaultTGPollClient = func() *http.Client {
	c := notify.SafeHTTPClient()
	c.Timeout = 35 * time.Second
	return c
}()

func (s *Server) runTelegramBotLoop(ctx context.Context) {
	var offset int64
	var lastToken string
	for ctx.Err() == nil {
		settings, err := s.cachedSettings()
		if err != nil {
			if !sleepCtx(ctx, 10*time.Second) {
				return
			}
			continue
		}
		cfg := settings.Telegram
		adminBotOn := cfg.BotCommandsEnabled && len(cfg.AdminUserIDs) > 0
		riderBotOn := settings.FeatureTGRiderBind
		if !cfg.Enabled || strings.TrimSpace(cfg.BotToken) == "" || (!adminBotOn && !riderBotOn) {
			if !sleepCtx(ctx, 10*time.Second) {
				return
			}
			continue
		}
		if cfg.BotToken != lastToken {
			offset = 0
			lastToken = cfg.BotToken
		}
		updates, nextOffset, err := s.pollTelegramUpdates(ctx, cfg, offset)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("telegram bot poll error: %v", err)
			if !sleepCtx(ctx, 10*time.Second) {
				return
			}
			continue
		}
		if nextOffset > offset {
			offset = nextOffset
		}
		for _, upd := range updates {
			s.processTelegramUpdate(ctx, cfg, upd)
		}
	}
}

type telegramAdmin struct {
	id            string
	bot           model.TelegramConfig
	epoch         uint64
	backupTargets []string
}

func (a *telegramAdmin) authorized(cfg model.TelegramConfig) bool {
	return cfg.Enabled && cfg.BotCommandsEnabled && cfg.BotToken != "" && a.bot.BotToken == cfg.BotToken && a.bot.APIBase == cfg.APIBase && slices.Contains(cfg.AdminUserIDs, a.id)
}

func (s *Server) cachedTelegramBotUsername(ctx context.Context, cfg model.TelegramConfig) string {
	token := strings.TrimSpace(cfg.BotToken)
	if token == "" {
		return ""
	}
	s.tgBotMu.Lock()
	if s.tgBotTokenCached == token && s.tgBotUsernameCached != "" {
		name := s.tgBotUsernameCached
		s.tgBotMu.Unlock()
		return name
	}
	s.tgBotMu.Unlock()

	base := strings.TrimRight(cfg.APIBase, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	u := fmt.Sprintf("%s/bot%s/getMe", base, url.PathEscape(token))
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u, nil)
	if err != nil {
		return ""
	}
	client := s.notificationClient
	if client == nil {
		client = defaultTGPollClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	var parsed struct {
		OK     bool `json:"ok"`
		Result struct {
			Username string `json:"username"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&parsed); err != nil || !parsed.OK {
		return ""
	}
	name := strings.TrimSpace(parsed.Result.Username)
	if name != "" {
		s.tgBotMu.Lock()
		s.tgBotTokenCached = token
		s.tgBotUsernameCached = name
		s.tgBotMu.Unlock()
	}
	return name
}

func (s *Server) handleRiderTelegramCommand(settings model.SystemSettings, chatID, handle, cmd, arg string) (string, bool) {
	if !settings.FeatureTGRiderBind {
		return "", false
	}
	bindCode := ""
	switch {
	case cmd == "/start" && strings.HasPrefix(arg, "bind_"):
		bindCode = strings.TrimSpace(strings.TrimPrefix(arg, "bind_"))
	case cmd == "/bind":
		bindCode = strings.TrimSpace(arg)
	}
	if bindCode != "" {
		userID, err := s.store.ConsumeRiderPairingCode(bindCode)
		if err != nil {
			return "❌ 绑定码无效、已使用或已过期，请返回自助门户重新生成。", true
		}
		u, err := s.store.GetUser(userID)
		if err != nil {
			return "❌ 未找到对应订阅账号。", true
		}
		if _, err := s.store.UpsertRiderBinding(model.RiderBinding{
			UserID:            u.ID,
			Channel:           "telegram",
			ExternalID:        chatID,
			ExternalHandle:    handle,
			NotifyExpiry:      true,
			NotifyQuota:       true,
			NotifyMaintenance: true,
			NotifyRequests:    true,
		}); err != nil {
			return "⚠️ 绑定保存失败，请稍后重试。", true
		}
		return fmt.Sprintf(
			"✅ <b>Telegram 绑定成功</b>\n\n账号：<code>%s</code>\n\n流量达到阈值或账号即将到期时，机器人会自动向你发送提醒。\n\n可用指令：\n• <code>/me</code> — 查看剩余流量与到期时间\n• <code>/unbind</code> — 解除绑定",
			html.EscapeString(u.Username),
		), true
	}
	switch cmd {
	case "/bind":
		return "用法：<code>/bind &lt;绑定码&gt;</code>\n请在自助门户点击「绑定 Telegram」获取绑定码。", true
	case "/me":
		b, err := s.store.GetRiderBindingByExternalID("telegram", chatID)
		if err != nil {
			return "尚未绑定订阅账号，请先在自助门户点击「绑定 Telegram」完成绑定。", true
		}
		u, err := s.store.GetUser(b.UserID)
		if err != nil {
			return "⚠️ 查询账号失败，请联系管理员。", true
		}
		now := time.Now()
		nowUnix := now.Unix()
		up, down, total, exp := model.UserSubscriptionUserinfo(u, u.Memberships, nowUnix)
		used := up + down
		quota := notify.FormatBytes(used)
		if total > 0 {
			remain := total - used
			if remain < 0 {
				remain = 0
			}
			quota += fmt.Sprintf(" / %s（剩余 %s）", notify.FormatBytes(total), notify.FormatBytes(remain))
		} else {
			quota += " / 不限"
		}
		var out strings.Builder
		fmt.Fprintf(&out,
			"<b>👤 %s</b>（<code>%s</code>）\n\n流量：<code>%s</code>\n到期：<code>%s</code>",
			html.EscapeString(u.Username),
			html.EscapeString(model.UserEffectiveStatus(u, u.Memberships, nowUnix)),
			quota,
			formatExpirySummary(exp),
		)
		s.appendTelegramQuotaBreakdown(&out, u, settings, now, true)
		return out.String(), true
	case "/unbind":
		b, err := s.store.GetRiderBindingByExternalID("telegram", chatID)
		if err != nil {
			return "当前未绑定任何订阅账号。", true
		}
		if err := s.store.DeleteRiderBinding(b.UserID, "telegram"); err != nil {
			return "⚠️ 解除绑定失败，请稍后重试。", true
		}
		return "✅ 已解除 Telegram 绑定，你将不再收到到期与流量提醒。", true
	case "/start", "/help":
		return "<b>OrbisHub 订阅助手</b>\n\n• 请在你的自助门户页面点击「绑定 Telegram」一键绑定，或发送 <code>/bind &lt;绑定码&gt;</code>\n• <code>/me</code> — 查看自己的流量与到期时间\n• <code>/unbind</code> — 解除当前绑定", true
	default:
		return "", false
	}
}

func (s *Server) processTelegramUpdate(ctx context.Context, source model.TelegramConfig, upd tgUpdate) {
	msg := upd.Message
	if msg == nil || msg.From.ID <= 0 || msg.From.IsBot || msg.Chat.Type != "private" || msg.Chat.ID != msg.From.ID {
		return
	}
	chatID := strconv.FormatInt(msg.From.ID, 10)
	handle := strings.TrimSpace(msg.From.Username)
	if handle != "" {
		handle = "@" + strings.TrimPrefix(handle, "@")
	} else {
		handle = strings.TrimSpace(msg.From.FirstName)
	}
	admin := &telegramAdmin{id: chatID, bot: source, epoch: s.restoreEpoch.Load()}
	// A long poll may finish after the bot was disabled, replaced or an admin revoked.
	settings, err := s.cachedSettings()
	if err != nil {
		return
	}
	cfg := settings.Telegram
	if !cfg.Enabled || cfg.BotToken == "" || source.BotToken != cfg.BotToken || source.APIBase != cfg.APIBase {
		return
	}
	cmd, arg := telegramCommand(msg.Text)
	if cmd == "" {
		return
	}
	isAdmin := admin.authorized(cfg)
	// Always allow explicit rider commands (/start bind_xxx, /bind, /me, /unbind) even for admins testing binding.
	isExplicitRiderCmd := (cmd == "/start" && strings.HasPrefix(arg, "bind_")) || cmd == "/bind" || cmd == "/me" || cmd == "/unbind"
	if isExplicitRiderCmd || !isAdmin {
		replyText, handled := s.handleRiderTelegramCommand(settings, chatID, handle, cmd, arg)
		if !handled {
			return
		}
		if replyText != "" {
			cfg.ChatID = chatID
			if err := notify.SendTelegramHTML(ctx, s.notificationClient, cfg, replyText); err != nil {
				log.Printf("telegram rider reply failed: %s", redactSecret(err.Error(), cfg.BotToken))
			}
		}
		return
	}
	reply, success := s.handleTelegramCommand(ctx, cmd, arg, admin)
	s.restoreMu.RLock()
	if s.restoreEpoch.Load() != admin.epoch {
		s.restoreMu.RUnlock()
		return
	}
	switch cmd {
	case "/user", "/reset", "/backup", "/status", "/nodes", "/mute", "/unmute":
		entry := model.AuditLog{Actor: "telegram:" + admin.id, Action: "telegram_" + strings.TrimPrefix(cmd, "/"), Status: "ok"}
		if cmd == "/user" || cmd == "/reset" || cmd == "/mute" || cmd == "/unmute" {
			entry.Target = arg
		} else if cmd == "/backup" {
			entry.Target = strings.Join(admin.backupTargets, ",")
		}
		if !success {
			entry.Status = "failed"
		}
		if err := s.store.AddAuditLog(entry); err != nil {
			log.Printf("telegram command audit failed: %v", err)
		}
	}
	s.restoreMu.RUnlock()
	latest, err := s.cachedSettings()
	if err != nil || !admin.authorized(latest.Telegram) {
		return
	}
	cfg.ChatID = admin.id
	if reply != "" {
		if err := notify.SendTelegramHTML(ctx, s.notificationClient, cfg, reply); err != nil {
			log.Printf("telegram bot reply failed: %s", redactSecret(err.Error(), cfg.BotToken))
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (s *Server) pollTelegramUpdates(ctx context.Context, cfg model.TelegramConfig, offset int64) ([]tgUpdate, int64, error) {
	base := strings.TrimRight(cfg.APIBase, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	u := fmt.Sprintf("%s/bot%s/getUpdates?timeout=25&allowed_updates=%s", base, url.PathEscape(cfg.BotToken), url.QueryEscape(`["message"]`))
	if offset > 0 {
		u += fmt.Sprintf("&offset=%d", offset)
	}
	pollCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pollCtx, http.MethodGet, u, nil)
	if err != nil {
		return nil, offset, fmt.Errorf("build telegram getUpdates request failed")
	}
	client := s.notificationClient
	if client == nil {
		client = defaultTGPollClient
	}
	resp, err := client.Do(req)
	if err != nil {
		// Never return raw *url.Error because its message embeds the request URL containing BotToken.
		return nil, offset, fmt.Errorf("telegram getUpdates transport failed")
	}
	defer resp.Body.Close()
	var parsed struct {
		OK     bool       `json:"ok"`
		Result []tgUpdate `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&parsed); err != nil {
		return nil, offset, err
	}
	if !parsed.OK {
		return nil, offset, fmt.Errorf("telegram getUpdates HTTP %d", resp.StatusCode)
	}
	next := offset
	for _, item := range parsed.Result {
		if item.UpdateID+1 > next {
			next = item.UpdateID + 1
		}
	}
	return parsed.Result, next, nil
}

func telegramCommand(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "/") {
		return "", ""
	}
	command := strings.Fields(raw)[0]
	cmd, _, _ := strings.Cut(strings.ToLower(command), "@")
	return cmd, strings.TrimSpace(raw[len(command):])
}

// handleTelegramCommand processes authorized admin ChatOps commands.
func (s *Server) handleTelegramCommand(ctx context.Context, cmd, arg string, admin *telegramAdmin) (string, bool) {
	switch cmd {
	case "/start", "/help":
		return "<b>OrbisHub 控制台指令</b>\n\n" +
			"• <code>/status</code> — 查看机群概览与实时速率\n" +
			"• <code>/nodes</code> — 查看主机 ID、在线状态、流量与静音状态\n" +
			"• " + telegramMuteUsage + " — 默认永久静音波动，保留流量及到期提醒；all 静音全部主机告警。例：<code>/mute 3 24h all</code>\n" +
			"• <code>/unmute &lt;主机ID或名称&gt;</code> — 恢复主机通知\n" +
			"• <code>/user &lt;用户名&gt;</code> — 查看用户配额、到期与活跃 IP\n" +
			"• <code>/reset &lt;用户名&gt;</code> — 重置用户流量并解除临时熔断\n" +
			"• <code>/backup</code> — 立即备份到已配置的目标", true
	case "/status":
		sum, err := s.store.DashboardCounts()
		if err != nil {
			return "⚠️ 获取状态失败：" + html.EscapeString(err.Error()), false
		}
		ns, err := s.store.ListNodes()
		if err != nil {
			return "⚠️ 获取主机状态失败", false
		}
		var online int
		var up, down int64
		for i := range ns {
			s.WS.merge(&ns[i])
			if ns[i].Online {
				online++
				up += ns[i].UpRate
				down += ns[i].DownRate
			}
		}
		return fmt.Sprintf(
			"<b>📊 OrbisHub 运行总览</b>\n\n"+
				"主机在线：<code>%d / %d</code>\n"+
				"活跃用户：<code>%d / %d</code>（超额 %d · 临期 %d）\n"+
				"实时速率：↑<code>%s/s</code> · ↓<code>%s/s</code>\n"+
				"证书状态：共 <code>%d</code> 张（异常 %d · 临期 %d）",
			online, len(ns),
			sum.UsersActive, sum.UsersTotal, sum.UsersExhausted, sum.UsersExpiring14d,
			notify.FormatBytes(up), notify.FormatBytes(down),
			sum.CertsTotal, sum.CertsFailed, sum.CertsExpiring14d,
		), true
	case "/nodes":
		ns, err := s.store.ListNodes()
		if err != nil {
			return "⚠️ 查询主机失败", false
		}
		if len(ns) == 0 {
			return "暂无主机节点。", true
		}
		var b strings.Builder
		b.WriteString("<b>🖥 主机列表</b>\n")
		nowUnix := time.Now().Unix()
		for i := range ns {
			s.WS.merge(&ns[i])
			dot := "⚪"
			if ns[i].Online {
				dot = "🟢"
			} else if ns[i].Enabled {
				dot = "🔴"
			}
			quota := notify.FormatBytes(ns[i].TrafficUsed)
			if ns[i].TrafficLimit > 0 {
				quota += " / " + notify.FormatBytes(ns[i].TrafficLimit)
			}
			fmt.Fprintf(&b, "\n%s #%d <b>%s</b> · <code>%s</code>", dot, ns[i].ID, html.EscapeString(ns[i].Name), quota)
			if ns[i].AlertMute.Active(nowUnix) {
				b.WriteString(" · 🔕 " + telegramMuteLabel(ns[i].AlertMute))
			}
		}
		return b.String(), true
	case "/mute", "/unmute":
		return s.telegramNodeMute(cmd, arg, admin)
	case "/user", "/reset":
		if arg == "" {
			return "用法：<code>" + cmd + " &lt;用户名&gt;</code>", false
		}
		epoch := admin.epoch
		u, err := s.store.UserByName(arg)
		if errors.Is(err, sql.ErrNoRows) {
			return "未找到用户：<code>" + html.EscapeString(arg) + "</code>", false
		}
		if err != nil {
			return "⚠️ 查询用户失败", false
		}
		if cmd == "/user" {
			now := time.Now()
			nowUnix := now.Unix()
			up, down, total, exp := model.UserSubscriptionUserinfo(u, u.Memberships, nowUnix)
			quota := notify.FormatBytes(up + down)
			if total > 0 {
				quota += " / " + notify.FormatBytes(total)
			}
			ips := 0
			if s.ipGuard != nil {
				ips = len(s.ipGuard.listForUser(u.ID, nowUnix))
			}
			extra := ""
			if len(u.Memberships) > 0 {
				names := make([]string, 0, len(u.Memberships))
				for _, m := range u.Memberships {
					if m.Status != model.MembershipStatusLeft {
						names = append(names, fmt.Sprintf("%s(%s)", html.EscapeString(m.GroupName), html.EscapeString(model.MembershipEffectiveStatus(u, m, nowUnix))))
					}
				}
				if len(names) > 0 {
					extra = "\n用户组：<code>" + strings.Join(names, ", ") + "</code>"
				}
			}
			var out strings.Builder
			fmt.Fprintf(&out,
				"<b>👤 %s</b>（<code>%s</code>）\n\n流量：<code>%s</code>\n活跃源 IP：<code>%d</code>\n到期：<code>%s</code>%s",
				html.EscapeString(u.Username), html.EscapeString(model.UserEffectiveStatus(u, u.Memberships, nowUnix)),
				quota, ips, formatExpirySummary(exp), extra,
			)
			if len(u.NodeQuotas) > 0 {
				s.appendTelegramQuotaBreakdown(&out, u, model.SystemSettings{}, now, false)
			}
			return out.String(), true
		}
		s.gate.Lock()
		if s.restoreEpoch.Load() != epoch {
			s.gate.Unlock()
			return "⚠️ 数据已恢复，请重新查询", false
		}
		current, err := s.cachedSettings()
		if err != nil || !admin.authorized(current.Telegram) {
			s.gate.Unlock()
			return "", false
		}
		cur, err := s.store.UserByName(arg)
		if err != nil || cur.ID != u.ID {
			s.gate.Unlock()
			return "⚠️ 用户已变更，请重新查询", false
		}
		if ambiguousAccountTarget(cur) {
			s.gate.Unlock()
			return "⚠️ 请在控制台选择具体的分组或节点配额进行重置。", false
		}
		next, err := resetAccountQuota(s.store, cur, true)
		if err != nil {
			s.gate.Unlock()
			return "⚠️ 重置失败", false
		}
		if s.ipGuard != nil {
			s.ipGuard.clearUser(cur.ID)
		}

		s.recordUserActivity(nil, cur.ID, cur.Username, "admin", "tg_reset", "traffic reset & unsuspended via Telegram Bot")
		s.gate.Unlock()
		s.goBackground(func() { s.syncUser(cur, next, true, epoch) })
		return fmt.Sprintf("✅ 已重置用户 <b>%s</b> 的已用流量并解除临时熔断。", html.EscapeString(cur.Username)), true
	case "/backup":
		res, err := s.executeScheduledBackup(ctx, true, admin)
		if err != nil {
			return "❌ 备份失败，请查看控制台的备份记录。", false
		}
		return fmt.Sprintf("✅ 备份已完成：<code>%s</code>", html.EscapeString(fmt.Sprint(res["filename"]))), true
	default:
		return "未知指令，请发送 <code>/help</code> 查看支持的命令。", false
	}
}

const telegramMuteUsage = "<code>/mute &lt;主机ID或名称&gt; [30m|1h|6h|24h|7d|forever] [noise|all]</code>"

func telegramMuteLabel(mute *model.NodeAlertMute) string {
	label := "静音波动"
	if mute.Mode == model.AlertMuteAll {
		label = "全部静音"
	}
	if mute.Until == 0 {
		return label + "（永久）"
	}
	return label + "（至 " + time.Unix(mute.Until, 0).Format("2006-01-02 15:04:05 MST") + "）"
}

func parseTelegramMute(arg string) (string, string, time.Duration, bool) {
	target := strings.TrimSpace(arg)
	fields := strings.Fields(target)
	mode := model.AlertMuteOff
	var duration time.Duration
	hasDuration := false
options:
	for len(fields) > 1 {
		last := fields[len(fields)-1]
		token := strings.ToLower(last)
		switch token {
		case "noise", "波动", "all", "全部":
			if mode != model.AlertMuteOff {
				return "", "", 0, false
			}
			mode = model.AlertMuteNoise
			if token == "all" || token == "全部" {
				mode = model.AlertMuteAll
			}
		case "forever", "永久":
			if hasDuration {
				return "", "", 0, false
			}
			hasDuration = true
		default:
			if len(token) < 2 || token[0] < '0' || token[0] > '9' {
				break options
			}
			unit := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}[token[len(token)-1]]
			if unit == 0 {
				break options
			}
			count, err := strconv.ParseUint(token[:len(token)-1], 10, 32)
			if hasDuration || err != nil || count == 0 || count > uint64(365*24*time.Hour/unit) {
				return "", "", 0, false
			}
			duration = time.Duration(count) * unit
			hasDuration = true
		}
		target = strings.TrimSpace(strings.TrimSuffix(target, last))
		fields = fields[:len(fields)-1]
	}
	if mode == model.AlertMuteOff {
		mode = model.AlertMuteNoise
	}
	return target, mode, duration, target != ""
}

func (s *Server) telegramNodeID(target string) (int64, string) {
	if id, err := strconv.ParseInt(strings.TrimPrefix(target, "#"), 10, 64); err == nil {
		return id, ""
	}
	nodes, err := s.store.ListNodes()
	if err != nil {
		return 0, "⚠️ 查询主机失败"
	}
	var exact, folded []int64
	for _, node := range nodes {
		if node.Name == target {
			exact = append(exact, node.ID)
		} else if strings.EqualFold(node.Name, target) {
			folded = append(folded, node.ID)
		}
	}
	if len(exact) == 0 {
		exact = folded
	}
	switch len(exact) {
	case 0:
		return 0, "未找到主机：<code>" + html.EscapeString(target) + "</code>。请检查参数，或用 /nodes 查看主机 ID。"
	case 1:
		return exact[0], ""
	default:
		return 0, "匹配到多台同名主机，请用 /nodes 查看主机 ID 后重试。"
	}
}

func (s *Server) telegramNodeMute(cmd, arg string, admin *telegramAdmin) (string, bool) {
	target := strings.TrimSpace(arg)
	var mode string
	var duration time.Duration
	if cmd == "/mute" {
		var valid bool
		target, mode, duration, valid = parseTelegramMute(arg)
		if !valid {
			return "用法：" + telegramMuteUsage + "。时长为 1 分钟至 365 天的整数分钟、小时或天，或永久。", false
		}
	} else if target == "" {
		return "用法：<code>/unmute &lt;主机ID或名称&gt;</code>", false
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != admin.epoch {
		return "⚠️ 数据已恢复，请重新查询", false
	}
	current, err := s.cachedSettings()
	if err != nil || !admin.authorized(current.Telegram) {
		return "", false
	}
	id, message := s.telegramNodeID(target)
	if message != "" {
		return message, false
	}
	cur, err := s.store.GetNode(id)
	if errors.Is(err, sql.ErrNoRows) {
		return "未找到主机：<code>" + html.EscapeString(target) + "</code>。请用 /nodes 查看主机 ID。", false
	}
	if err != nil {
		return "⚠️ 查询主机失败", false
	}
	now := time.Now()
	name := fmt.Sprintf("<b>%s</b> (#%d)", html.EscapeString(cur.Name), cur.ID)
	wasMuted := cur.AlertMute.Active(now.Unix())
	if cmd == "/unmute" {
		if cur.AlertMute == nil {
			return name + " 当前未静音。", true
		}
		cur.AlertMute = nil
	} else {
		cur.AlertMute = &model.NodeAlertMute{Mode: mode}
		if duration > 0 {
			cur.AlertMute.Until = now.Add(duration).Unix()
		}
	}
	if err := s.store.UpdateNode(cur); err != nil {
		return "⚠️ 更新主机静音设置失败", false
	}
	if cur.AlertMute == nil && !wasMuted {
		return name + " 当前未静音。", true
	}
	s.clearOfflineAlert(cur.ID)
	if cur.AlertMute == nil {
		return "🔔 " + name + " 已取消静音，恢复通知。", true
	}
	return fmt.Sprintf("🔕 %s 已设置%s。\n恢复通知：<code>/unmute %d</code>", name, telegramMuteLabel(cur.AlertMute), cur.ID), true
}

func telegramStatusDot(status string, expireAt, nowUnix int64) string {
	switch status {
	case model.MembershipStatusExhausted, model.MembershipStatusExpired, model.MembershipStatusDisabled:
		return "🔴"
	case model.MembershipStatusSuspended, model.MembershipStatusGrace, model.MembershipStatusPendingPayment:
		return "🟡"
	}
	if expireAt > 0 && expireAt > nowUnix && expireAt-nowUnix <= 7*86400 {
		return "🟡"
	}
	return "🟢"
}

func formatTelegramSeatLine(name, status string, used, limit int64, unlimited bool, resetDay int, expireAt, nowUnix int64) string {
	dot := telegramStatusDot(status, expireAt, nowUnix)
	quota := notify.FormatBytes(used)
	var stateNote string
	switch {
	case status == model.MembershipStatusExhausted:
		if limit > 0 {
			quota += " / " + notify.FormatBytes(limit)
		}
		stateNote = "已用尽"
	case status == model.MembershipStatusExpired:
		if !unlimited && limit > 0 {
			quota += " / " + notify.FormatBytes(limit)
		}
		stateNote = "已到期"
	case status == model.MembershipStatusDisabled:
		if !unlimited && limit > 0 {
			quota += " / " + notify.FormatBytes(limit)
		}
		stateNote = "已停用"
	case status == model.MembershipStatusSuspended:
		if !unlimited && limit > 0 {
			quota += " / " + notify.FormatBytes(limit)
		}
		stateNote = "已暂停"
	case !unlimited && limit > 0:
		quota += " / " + notify.FormatBytes(limit)
		remain := max(int64(0), limit-used)
		stateNote = "剩 " + notify.FormatBytes(remain)
	default:
		quota += " / 不限"
	}
	var notes []string
	if stateNote != "" {
		notes = append(notes, stateNote)
	}
	if resetDay >= 1 && resetDay <= 31 {
		notes = append(notes, fmt.Sprintf("%d日重置", resetDay))
	}
	if expireAt > 0 {
		notes = append(notes, time.Unix(expireAt, 0).UTC().Format("01-02")+"到期")
	}
	suffix := ""
	if len(notes) > 0 {
		suffix = "（" + strings.Join(notes, " · ") + "）"
	}
	return fmt.Sprintf("\n• %s %s：<code>%s</code>%s", dot, html.EscapeString(name), quota, suffix)
}

func (s *Server) appendTelegramQuotaBreakdown(out *strings.Builder, u model.User, settings model.SystemSettings, now time.Time, includeSharedUsage bool) {
	nowUnix := now.Unix()
	var enabledQuotas []model.UserNodeQuota
	for _, q := range u.NodeQuotas {
		if q.Enabled {
			enabledQuotas = append(enabledQuotas, q)
		}
	}
	if len(enabledQuotas) > 0 {
		out.WriteString("\n\n<b>🖥 分机配额</b>")
		for _, q := range enabledQuotas {
			name := strings.TrimSpace(q.NodeName)
			if name == "" {
				name = fmt.Sprintf("#%d", q.NodeID)
			}
			st := model.NodeQuotaEffectiveStatus(u, q, nowUnix)
			out.WriteString(formatTelegramSeatLine(name, st, q.TrafficUsed, q.TrafficLimit, q.TrafficLimit == 0, model.NodeQuotaEffectiveResetDay(q), q.ExpireAt, nowUnix))
		}
	}
	if !includeSharedUsage {
		return
	}
	var activeMems []model.GroupMembership
	for _, m := range u.Memberships {
		if m.Status != model.MembershipStatusLeft {
			activeMems = append(activeMems, m)
		}
	}
	if len(activeMems) >= 2 || (len(activeMems) > 0 && len(enabledQuotas) > 0) {
		out.WriteString("\n\n<b>📦 车位配额</b>")
		for _, m := range activeMems {
			name := strings.TrimSpace(m.GroupName)
			if name == "" {
				name = fmt.Sprintf("#%d", m.GroupID)
			}
			unlimited, limit, used, _, _ := m.EffectiveQuota(u)
			st := model.MembershipEffectiveStatus(u, m, nowUnix)
			out.WriteString(formatTelegramSeatLine(name, st, used, limit, unlimited, m.ResetDay, m.ExpireAt, nowUnix))
		}
	}
	if len(enabledQuotas) == 0 {
		usage := s.portalUserNodeUsage(u, settings, now)
		if len(usage.Items) >= 2 {
			heading := "本周期主机消耗"
			if usage.IsPartialWindow && usage.RetentionDays > 0 {
				heading = fmt.Sprintf("近 %d 天主机消耗", usage.RetentionDays)
			}
			out.WriteString("\n\n<b>📊 " + heading + "</b>")
			limit := min(5, len(usage.Items))
			for _, item := range usage.Items[:limit] {
				rate := ""
				if item.TrafficMultiplier != 1 {
					rate = fmt.Sprintf(" (%gx)", item.TrafficMultiplier)
				}
				fmt.Fprintf(out, "\n• %s%s：<code>%s</code>", html.EscapeString(item.NodeName), rate, notify.FormatBytes(item.TrafficUsed))
			}
		}
	}
}
