package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
)

type tgUpdate struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		Chat struct {
			ID int64 `json:"id"`
		} `json:"chat"`
		Text string `json:"text"`
	} `json:"message"`
}

func (s *Server) runTelegramBotLoop(ctx context.Context) {
	var offset int64
	for ctx.Err() == nil {
		settings, err := s.cachedSettings()
		if err != nil {
			if !sleepCtx(ctx, 10*time.Second) {
				return
			}
			continue
		}
		cfg := settings.Telegram
		if !cfg.Enabled || !cfg.BotCommandsEnabled || strings.TrimSpace(cfg.BotToken) == "" || strings.TrimSpace(cfg.ChatID) == "" {
			if !sleepCtx(ctx, 10*time.Second) {
				return
			}
			continue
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
		expectedChat := strings.TrimSpace(cfg.ChatID)
		for _, upd := range updates {
			if upd.Message == nil || strings.TrimSpace(upd.Message.Text) == "" {
				continue
			}
			// Strictly authenticate incoming commands to the configured administrator ChatID.
			if strconv.FormatInt(upd.Message.Chat.ID, 10) != expectedChat {
				continue
			}
			replyHTML := s.handleTelegramCommand(ctx, settings, strings.TrimSpace(upd.Message.Text))
			if replyHTML != "" {
				if err := notify.SendTelegramHTML(ctx, s.notificationClient, cfg, replyHTML); err != nil {
					log.Printf("telegram bot reply failed: %v", err)
				}
			}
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
	u := fmt.Sprintf("%s/bot%s/getUpdates?timeout=25&allowed_updates=[\"message\"]", base, url.PathEscape(cfg.BotToken))
	if offset > 0 {
		u += fmt.Sprintf("&offset=%d", offset)
	}
	pollCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pollCtx, http.MethodGet, u, nil)
	if err != nil {
		return nil, offset, err
	}
	client := s.notificationClient
	if client == nil {
		client = notify.SafeHTTPClient()
		client.Timeout = 35 * time.Second
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, offset, err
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

// handleTelegramCommand processes authorized admin ChatOps commands.
func (s *Server) handleTelegramCommand(ctx context.Context, settings model.SystemSettings, raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "/") {
		return ""
	}
	cmd, _, _ := strings.Cut(strings.ToLower(fields[0]), "@")
	arg := ""
	if len(fields) > 1 {
		arg = strings.TrimSpace(fields[1])
	}
	switch cmd {
	case "/start", "/help":
		return "<b>OrbisHub 控制台指令</b>\n\n" +
			"• <code>/status</code> — 查看机群概览与实时速率\n" +
			"• <code>/nodes</code> — 列出各主机在线状态与流量\n" +
			"• <code>/user &lt;用户名&gt;</code> — 查看用户配额、到期与活跃 IP\n" +
			"• <code>/reset &lt;用户名&gt;</code> — 重置用户流量并解除临时熔断\n" +
			"• <code>/backup</code> — 立即执行备份并推送文件"
	case "/status":
		sum, err := s.store.DashboardCounts()
		if err != nil {
			return "⚠️ 获取状态失败：" + html.EscapeString(err.Error())
		}
		ns, _ := s.store.ListNodes()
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
		)
	case "/nodes":
		ns, err := s.store.ListNodes()
		if err != nil {
			return "⚠️ 查询主机失败"
		}
		if len(ns) == 0 {
			return "暂无主机节点。"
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
		return b.String()
	case "/user":
		if arg == "" {
			return "用法：<code>/user &lt;用户名&gt;</code>"
		}
		users, err := s.store.ListUsers()
		if err != nil {
			return "⚠️ 查询用户失败"
		}
		for _, u := range users {
			if strings.EqualFold(u.Username, arg) {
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
				)
			}
		}
		return "未找到用户：<code>" + html.EscapeString(arg) + "</code>"
	case "/reset":
		if arg == "" {
			return "用法：<code>/reset &lt;用户名&gt;</code>"
		}
		users, err := s.store.ListUsers()
		if err != nil {
			return "⚠️ 查询用户失败"
		}
		for _, u := range users {
			if strings.EqualFold(u.Username, arg) {
				epoch := s.restoreEpoch.Load()
				if err := s.store.ResetUserTraffic(u.ID); err != nil {
					return "⚠️ 重置失败：" + html.EscapeString(err.Error())
				}
				_ = s.store.SetUserSuspendedUntil(u.ID, 0)
				if s.ipGuard != nil {
					s.ipGuard.clearUser(u.ID)
				}
				next, _ := s.store.GetUser(u.ID)
				s.recordUserActivity(nil, u.ID, u.Username, "admin", "tg_reset", "traffic reset & unsuspended via Telegram Bot")
				s.goBackground(func() { s.syncUser(u, next, true, epoch) })
				return fmt.Sprintf("✅ 已重置用户 <b>%s</b> 的已用流量并解除临时熔断。", html.EscapeString(u.Username))
			}
		}
		return "未找到用户：<code>" + html.EscapeString(arg) + "</code>"
	case "/backup":
		res, err := s.executeScheduledBackup(ctx, true)
		if err != nil {
			return "❌ 备份失败：" + html.EscapeString(err.Error())
		}
		if !settings.BackupSchedule.TargetTelegram && settings.Telegram.Enabled && strings.TrimSpace(settings.Telegram.BotToken) != "" && strings.TrimSpace(settings.Telegram.ChatID) != "" {
			// Always deliver directly when explicitly requested via /backup command.
			data, name, _, berr := s.buildBackupPayload(ctx, settings.BackupSchedule.Passphrase)
			if berr == nil {
				_ = notify.SendTelegramDocument(ctx, s.notificationClient, settings.Telegram, name, data, "OrbisHub 手动指令备份 · "+name)
			}
		}
		return fmt.Sprintf("✅ 备份已完成：<code>%s</code>", html.EscapeString(fmt.Sprint(res["filename"])))
	default:
		return "未知指令，请发送 <code>/help</code> 查看支持的命令。"
	}
}
