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
			ID    int64 `json:"id"`
			IsBot bool  `json:"is_bot"`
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
		if !cfg.Enabled || !cfg.BotCommandsEnabled || strings.TrimSpace(cfg.BotToken) == "" || len(cfg.AdminUserIDs) == 0 {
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

func (s *Server) processTelegramUpdate(ctx context.Context, source model.TelegramConfig, upd tgUpdate) {
	msg := upd.Message
	if msg == nil || msg.From.ID <= 0 || msg.From.IsBot || msg.Chat.Type != "private" || msg.Chat.ID != msg.From.ID {
		return
	}
	admin := &telegramAdmin{id: strconv.FormatInt(msg.From.ID, 10), bot: source, epoch: s.restoreEpoch.Load()}
	// A long poll may finish after the bot was disabled, replaced or an admin revoked.
	settings, err := s.cachedSettings()
	if err != nil {
		return
	}
	cfg := settings.Telegram
	if !admin.authorized(cfg) {
		return
	}
	cmd, arg := telegramCommand(msg.Text)
	if cmd == "" {
		return
	}
	reply, success := s.handleTelegramCommand(ctx, cmd, arg, admin)
	s.restoreMu.RLock()
	if s.restoreEpoch.Load() != admin.epoch {
		s.restoreMu.RUnlock()
		return
	}
	switch cmd {
	case "/user", "/reset", "/backup", "/status", "/nodes":
		entry := model.AuditLog{Actor: "telegram:" + admin.id, Action: "telegram_" + strings.TrimPrefix(cmd, "/"), Status: "ok"}
		if cmd == "/user" || cmd == "/reset" {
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
			"• <code>/nodes</code> — 列出各主机在线状态与流量\n" +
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
			fmt.Fprintf(&b, "\n%s <b>%s</b> · <code>%s</code>", dot, html.EscapeString(ns[i].Name), quota)
		}
		return b.String(), true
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
			quota := notify.FormatBytes(u.TrafficUsed)
			if u.TrafficLimit > 0 {
				quota += " / " + notify.FormatBytes(u.TrafficLimit)
			}
			ips := 0
			if s.ipGuard != nil {
				ips = len(s.ipGuard.listForUser(u.ID, time.Now().Unix()))
			}
			return fmt.Sprintf(
				"<b>👤 %s</b>（<code>%s</code>）\n\n流量：<code>%s</code>\n活跃源 IP：<code>%d</code>\n到期：<code>%s</code>",
				html.EscapeString(u.Username), html.EscapeString(u.Status(time.Now().Unix())),
				quota, ips, formatExpirySummary(u.ExpireAt),
			), true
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
		if err = s.store.ResetAndUnsuspendUser(cur.ID, arg); err != nil {
			s.gate.Unlock()
			return "⚠️ 重置失败", false
		}
		if s.ipGuard != nil {
			s.ipGuard.clearUser(cur.ID)
		}
		next := cur
		next.TrafficUsed, next.UploadUsed, next.DownloadUsed, next.SuspendedUntil = 0, 0, 0, 0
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
