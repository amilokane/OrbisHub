package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	"github.com/orbishub/orbishub/internal/version"
)

func (s *Server) testNotification(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	cfg := settings.Telegram
	var draft *struct {
		BotToken *string `json:"bot_token"`
		ChatID   *string `json:"chat_id"`
		APIBase  *string `json:"api_base"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := decoder.Decode(&draft); err != io.EOF {
		if err != nil || draft == nil || decoder.Decode(new(any)) != io.EOF {
			fail(w, 400, "invalid JSON")
			return
		}
		if draft.BotToken != nil && strings.TrimSpace(*draft.BotToken) != "" {
			cfg.BotToken = *draft.BotToken
		}
		if draft.ChatID != nil {
			cfg.ChatID = *draft.ChatID
		}
		if draft.APIBase != nil {
			cfg.APIBase = *draft.APIBase
		}
	}
	cfg.Enabled = true
	if err := cfg.Validate(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if s.notificationClient == nil {
		if err := notify.ValidatePublicAPIBase(cfg.APIBase); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	msg := notify.BuildTest(version.Version, settings.HubPublicURL, time.Now())
	sendErr, dbErr := s.sendNotification(r.Context(), cfg, model.NotificationLog{
		EventType: "test", TargetKey: "test", Title: msg.Title, Message: msg.Summary,
	}, msg.HTML, msg.Buttons)
	if dbErr != nil {
		result(w, nil, dbErr)
	} else if sendErr != nil {
		fail(w, 502, sendErr.Error())
	} else {
		reply(w, 200, ok)
	}
}

func (s *Server) previewNotifications(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	cfg := settings.Telegram
	q := r.URL.Query()
	if raw := strings.TrimSpace(q.Get("latency_threshold_ms")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 10 {
			cfg.LatencyThresholdMs = v
		}
	}
	if raw := strings.TrimSpace(q.Get("loss_threshold_pct")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 && v <= 100 {
			cfg.LossThresholdPct = v
		}
	}
	if raw := strings.TrimSpace(q.Get("quota_threshold_pct")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 && v <= 100 {
			cfg.QuotaThresholdPct = v
		}
	}
	reply(w, 200, notify.BuildPreviews(cfg, version.Version, settings.HubPublicURL, time.Now()))
}

func (s *Server) notificationLogs(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			fail(w, 400, "invalid limit")
			return
		}
		limit = min(value, 200)
	}
	rows, err := s.store.NotificationLogs(limit)
	result(w, rows, err)
}

func redactSecret(text, secret string) string {
	if secret == "" {
		return text
	}
	text = strings.ReplaceAll(text, secret, "[redacted]")
	if escaped := html.EscapeString(secret); escaped != secret {
		text = strings.ReplaceAll(text, escaped, "[redacted]")
	}
	return text
}

func (s *Server) sendNotification(ctx context.Context, cfg model.TelegramConfig, n model.NotificationLog, htmlBody string, buttons []notify.InlineButton) (sendErr, dbErr error) {
	n.Title = redactSecret(n.Title, cfg.BotToken)
	n.Message = redactSecret(n.Message, cfg.BotToken)
	htmlBody = redactSecret(htmlBody, cfg.BotToken)
	if strings.TrimSpace(htmlBody) == "" {
		htmlBody = notify.BuildGeneric(n.EventType, n.Title, n.Message, "", time.Now()).HTML
	}
	sendErr = notify.SendTelegramCard(ctx, s.notificationClient, cfg, htmlBody, buttons)
	n.CreatedAt = time.Now().Unix()
	n.Status = "sent"
	if sendErr != nil {
		n.Status, n.Error = "failed", sendErr.Error()
	}
	return sendErr, s.store.AddNotificationLog(n)
}

func eventFlagEnabled(e model.TelegramEvents, event string) bool {
	switch event {
	case "host_offline", "host_online":
		return e.HostOffline
	case "subscription_alert":
		return e.QuotaAlert || e.ExpiryAlert
	case "quota_alert":
		return e.QuotaAlert
	case "latency_alert":
		return e.LatencyAlert
	case "expiry_alert":
		return e.ExpiryAlert
	case "ddns_change", "ddns_error":
		return e.DDNSAlert
	case "cert_renew_failed":
		return e.CertAlert
	case "ip_burst_alert":
		return e.IPBurstAlert
	case "unlock_alert":
		return e.UnlockAlert
	}
	return false
}

func eventEnabled(c model.TelegramConfig, event string) bool {
	return c.Enabled && eventFlagEnabled(c.Events, event)
}

func (s *Server) testChannelNotification(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	var in struct {
		Channel string               `json:"channel"` // "webhook" | "bark"
		Webhook *model.WebhookConfig `json:"webhook,omitempty"`
		Bark    *model.BarkConfig    `json:"bark,omitempty"`
	}
	if !body(w, r, &in) {
		return
	}
	msg := notify.BuildTest(version.Version, settings.HubPublicURL, time.Now())
	switch in.Channel {
	case "webhook":
		cfg := settings.Webhook
		if in.Webhook != nil {
			if strings.TrimSpace(in.Webhook.URL) != "" {
				cfg.URL = in.Webhook.URL
			}
			if strings.TrimSpace(in.Webhook.Secret) != "" {
				cfg.Secret = in.Webhook.Secret
			}
		}
		cfg.Enabled = true
		if err := cfg.Validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if s.notificationClient == nil {
			if err := notify.ValidatePublicURL(cfg.URL, "Webhook"); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
		if err := notify.SendWebhook(r.Context(), s.notificationClient, cfg, "test", msg.Title, msg.Summary, time.Now()); err != nil {
			fail(w, 502, err.Error())
			return
		}
		reply(w, 200, ok)
	case "bark":
		cfg := settings.Bark
		if in.Bark != nil {
			if strings.TrimSpace(in.Bark.URL) != "" {
				cfg.URL = in.Bark.URL
			}
			if strings.TrimSpace(in.Bark.DeviceKey) != "" {
				cfg.DeviceKey = in.Bark.DeviceKey
			}
			if strings.TrimSpace(in.Bark.Group) != "" {
				cfg.Group = in.Bark.Group
			}
		}
		cfg.Enabled = true
		if err := cfg.Validate(); err != nil {
			fail(w, 400, err.Error())
			return
		}
		if s.notificationClient == nil {
			if err := notify.ValidatePublicURL(cfg.URL, "Bark"); err != nil {
				fail(w, 400, err.Error())
				return
			}
		}
		if err := notify.SendBark(r.Context(), s.notificationClient, cfg, msg.Title, msg.Summary, settings.HubPublicURL); err != nil {
			fail(w, 502, err.Error())
			return
		}
		reply(w, 200, ok)
	default:
		fail(w, 400, "channel must be webhook or bark")
	}
}

// A result is buffered so callers can ignore it unless a dependent event
// (host recovery) needs confirmation that Telegram accepted the first alert.
func (s *Server) notifyRendered(eventType, targetKey string, build func(settings model.SystemSettings, now time.Time) notify.Message, cooldown time.Duration) <-chan bool {
	done := make(chan bool, 1)
	key := [2]string{eventType, targetKey}
	if _, busy := s.notificationsInFlight.LoadOrStore(key, struct{}{}); busy {
		close(done)
		return done
	}
	s.goBackground(func() {
		var sent bool
		defer func() {
			s.notificationsInFlight.Delete(key)
			done <- sent
			close(done)
		}()
		cfg, err := s.cachedSettings()
		if err != nil {
			return
		}
		tgOn := eventEnabled(cfg.Telegram, eventType)
		webhookOn := cfg.Webhook.Enabled && eventFlagEnabled(cfg.Telegram.Events, eventType)
		barkOn := cfg.Bark.Enabled && eventFlagEnabled(cfg.Telegram.Events, eventType)
		if !tgOn && !webhookOn && !barkOn {
			return
		}
		if cooldown < 0 {
			cooldown = time.Duration(cfg.Telegram.CooldownMinutes) * time.Minute
		}
		now := time.Now()
		if cooldown > 0 {
			recent, err := s.store.RecentlyNotified(eventType, targetKey, now.Add(-cooldown).Unix())
			if err != nil || recent {
				return
			}
		}
		msg := build(cfg, now)
		var tgSent bool
		if tgOn {
			sendErr, dbErr := s.sendNotification(context.Background(), cfg.Telegram, model.NotificationLog{
				EventType: eventType, TargetKey: targetKey, Title: msg.Title, Message: msg.Summary,
			}, msg.HTML, msg.Buttons)
			if dbErr != nil {
				log.Printf("record notification: %v", dbErr)
			}
			tgSent = sendErr == nil
			sent = tgSent
		}
		var auxErrs []string
		if webhookOn {
			if err := notify.SendWebhook(context.Background(), s.notificationClient, cfg.Webhook, eventType, msg.Title, msg.Summary, now); err != nil {
				auxErrs = append(auxErrs, "webhook: "+err.Error())
			} else {
				sent = true
			}
		}
		if barkOn {
			link := cfg.HubPublicURL
			if len(msg.Buttons) > 0 {
				link = msg.Buttons[0].URL
			}
			if err := notify.SendBark(context.Background(), s.notificationClient, cfg.Bark, msg.Title, msg.Summary, link); err != nil {
				auxErrs = append(auxErrs, "bark: "+err.Error())
			} else {
				sent = true
			}
		}
		if (!tgOn && (webhookOn || barkOn)) || (tgOn && !tgSent && sent) {
			status := "sent"
			errStr := ""
			if len(auxErrs) > 0 {
				errStr = strings.Join(auxErrs, "; ")
				if !sent {
					status = "failed"
				}
			}
			_ = s.store.AddNotificationLog(model.NotificationLog{
				EventType: eventType, TargetKey: targetKey, Title: msg.Title, Message: msg.Summary,
				Status: status, Error: errStr, CreatedAt: now.Unix(),
			})
		} else if len(auxErrs) > 0 {
			log.Printf("secondary notification channel error (%s): %s", eventType, strings.Join(auxErrs, "; "))
		}
		if sent {
			s.recordUserAlertActivity(eventType, targetKey, msg.Summary)
		}
	})
	return done
}

func (s *Server) recordUserAlertActivity(eventType, targetKey, summary string) {
	if !strings.HasPrefix(targetKey, "user:") {
		return
	}
	rest := strings.TrimPrefix(targetKey, "user:")
	idPart, suffix, _ := strings.Cut(rest, ":")
	uid, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || uid < 1 {
		return
	}
	action := ""
	switch {
	case eventType == "quota_alert" && (suffix == "warn" || strings.HasSuffix(suffix, ":warn")):
		action = "quota_warn"
	case eventType == "expiry_alert":
		action = "expiry_remind"
	default:
		return
	}
	uname := ""
	if u, err := s.store.GetUser(uid); err == nil {
		uname = u.Username
	}
	s.recordUserActivity(nil, uid, uname, "system", action, summary)
}

func (s *Server) nodeAlertSuppressed(node model.Node, eventType string, nowUnix int64) bool {
	if node.IsAlertMuted(eventType, nowUnix) {
		return true
	}
	maint, err := s.store.ActiveMaintenanceForNode(node.ID, nowUnix)
	return err == nil && maint != nil && maint.PauseAlerts
}

type offlineAlert struct {
	timer     *time.Timer
	sent      <-chan bool
	offlineAt time.Time
	nodeName  string
	nodeHost  string
}

// Caller holds WS.mu. An outage is paired with recovery only after a successful send.
func (s *Server) scheduleOfflineLocked(id int64) {
	if old := s.offline[id]; old != nil {
		if old.timer == nil {
			return
		}
		old.timer.Stop()
	}
	alert := &offlineAlert{offlineAt: time.Now()}
	s.offline[id] = alert
	alert.timer = time.AfterFunc(s.offlineGrace, func() {
		s.gate.Lock()
		defer s.gate.Unlock()
		node, err := s.store.GetNode(id)
		suppressed := err == nil && s.nodeAlertSuppressed(node, "host_offline", time.Now().Unix())
		s.WS.mu.Lock()
		defer s.WS.mu.Unlock()
		if s.offline[id] != alert {
			return
		}
		if err != nil || !node.Enabled || s.WS.peers[id] != nil || suppressed || (node.LastSeenAt == nil && strings.TrimSpace(node.AgentVersion) == "") {
			delete(s.offline, id)
			return
		}
		alert.timer = nil
		alert.nodeName = node.Name
		alert.nodeHost = node.Host
		lastSeen := node.LastSeenAt
		nodeTags := append([]string(nil), node.Tags...)
		alert.sent = s.notifyRendered("host_offline", fmt.Sprintf("node:%d", id), func(settings model.SystemSettings, now time.Time) notify.Message {
			return notify.BuildHostOffline(id, node.Name, node.Host, nodeTags, lastSeen, settings.HubPublicURL, now)
		}, -1)
	})
}

func (s *Server) hostHelloLocked(id int64) {
	alert := s.offline[id]
	if alert == nil {
		return
	}
	delete(s.offline, id)
	if alert.timer != nil {
		alert.timer.Stop()
		return
	}
	nodeName, nodeHost, offlineAt := alert.nodeName, alert.nodeHost, alert.offlineAt
	s.goBackground(func() {
		if <-alert.sent {
			node, err := s.store.GetNodeConfig(id)
			if err != nil || s.nodeAlertSuppressed(node, "host_online", time.Now().Unix()) {
				return
			}
			downtime := time.Since(offlineAt)
			if nodeName == "" {
				nodeName, nodeHost = node.Name, node.Host
			}
			s.notifyRendered("host_online", fmt.Sprintf("node:%d", id), func(settings model.SystemSettings, now time.Time) notify.Message {
				return notify.BuildHostOnline(id, nodeName, nodeHost, downtime, settings.HubPublicURL, now)
			}, 0)
		}
	})
}

func (s *Server) resetOfflineAlerts() {
	s.WS.mu.Lock()
	defer s.WS.mu.Unlock()
	for id, alert := range s.offline {
		if alert.timer != nil {
			alert.timer.Stop()
		}
		delete(s.offline, id)
	}
}

func (s *Server) clearOfflineAlert(id int64) {
	s.WS.mu.Lock()
	defer s.WS.mu.Unlock()
	if alert := s.offline[id]; alert != nil {
		if alert.timer != nil {
			alert.timer.Stop()
		}
		delete(s.offline, id)
	}
}

func anyAlertChannelEnabled(settings model.SystemSettings) bool {
	return settings.Telegram.Enabled || settings.Webhook.Enabled || settings.Bark.Enabled
}

func (s *Server) checkLatencyAlert(node model.Node, res model.NodeLatency, settings model.SystemSettings) {
	cfg := settings.Telegram
	if !anyAlertChannelEnabled(settings) || !eventFlagEnabled(cfg.Events, "latency_alert") {
		return
	}
	if s.nodeAlertSuppressed(node, "latency_alert", time.Now().Unix()) {
		return
	}
	for _, point := range res.Points {
		if !point.OK || point.LatencyMs >= int64(cfg.LatencyThresholdMs) || point.LossPct >= float64(cfg.LossThresholdPct) {
			p := point
			s.notifyRendered("latency_alert", fmt.Sprintf("node:%d", node.ID), func(settings model.SystemSettings, now time.Time) notify.Message {
				return notify.BuildLatencyAlert(
					node.ID, node.Name, p.Name, p.OK, p.LatencyMs, p.LossPct,
					settings.Telegram.LatencyThresholdMs, settings.Telegram.LossThresholdPct,
					settings.HubPublicURL, now,
				)
			}, time.Duration(cfg.CooldownMinutes)*time.Minute)
			return
		}
	}
}

func (s *Server) checkScheduledAlerts(now time.Time, nodes []model.Node) error {
	settings, err := s.cachedSettings()
	if err != nil {
		return err
	}
	cfg := settings.Telegram
	riderNotifyOn := settings.FeatureTGRiderBind && cfg.Enabled && strings.TrimSpace(cfg.BotToken) != ""
	adminAlertsOn := anyAlertChannelEnabled(settings) && (cfg.Events.QuotaAlert || cfg.Events.ExpiryAlert)
	if !adminAlertsOn && !riderNotifyOn {
		return nil
	}
	if adminAlertsOn {
		sources, err := s.store.ListExternalSubscriptions()
		if err != nil {
			return err
		}
		for _, source := range sources {
			if source.Scope == "paused" {
				continue
			}
			send := func(kind, warning string) {
				s.notifyRendered("subscription_alert", fmt.Sprintf("airport:%d:%s:%d", source.ID, kind, source.ExpireAt), func(st model.SystemSettings, ts time.Time) notify.Message {
					return notify.BuildGeneric("subscription_alert", "机场订阅提醒", fmt.Sprintf("订阅源 #%d · %s", source.ID, warning), st.HubPublicURL, ts)
				}, 7*24*time.Hour)
			}
			if cfg.Events.QuotaAlert && source.TotalBytes > 0 && float64(source.UploadBytes)+float64(source.DownloadBytes) >= float64(source.TotalBytes)*0.9 {
				send("quota", "剩余流量不足 10%")
			}
			if cfg.Events.ExpiryAlert && source.ExpireAt > now.Unix() && source.ExpireAt <= now.Add(7*24*time.Hour).Unix() {
				if source.ExpireAt <= now.Add(24*time.Hour).Unix() {
					send("day", "将在 24 小时内到期")
				} else {
					send("week", "将在 7 天内到期")
				}
			}
		}
	}
	var bindings map[int64]model.RiderBinding
	if riderNotifyOn {
		bindings, err = s.store.AlertRiderBindings("telegram")
		if err != nil {
			return err
		}
	}
	quota := func(kind string, resourceID int64, sourceKey, name string, used, limit int64) {
		if limit <= 0 {
			return
		}
		// Round up the threshold in bytes without multiplying two large integers.
		pct := int64(cfg.QuotaThresholdPct)
		if pct <= 0 {
			pct = 80
		}
		threshold := limit/100*pct + (limit%100*pct+99)/100
		if used < threshold {
			return
		}
		key := fmt.Sprintf("%s:%d", kind, resourceID)
		if sourceKey != "" {
			key += ":" + sourceKey
		}
		level, exhausted := "warn", false
		if used >= limit {
			level, exhausted = "full", true
		}
		if adminAlertsOn && cfg.Events.QuotaAlert {
			s.notifyRendered("quota_alert", key+":"+level, func(st model.SystemSettings, ts time.Time) notify.Message {
				return notify.BuildQuotaAlert(kind, resourceID, name, used, limit, st.Telegram.QuotaThresholdPct, exhausted, st.HubPublicURL, ts)
			}, 24*time.Hour)
		}
		if kind == "user" && riderNotifyOn {
			s.notifyRiderQuota(settings, bindings[resourceID], resourceID, sourceKey, name, used, limit, exhausted, level)
		}
	}
	expiry := func(kind string, resourceID int64, sourceKey, name, extra string, at time.Time) {
		if at.After(now) && !at.After(now.Add(7*24*time.Hour)) {
			key := fmt.Sprintf("%s:%d", kind, resourceID)
			if sourceKey != "" {
				key += ":" + sourceKey
			}
			if adminAlertsOn && cfg.Events.ExpiryAlert {
				s.notifyRendered("expiry_alert", key, func(st model.SystemSettings, ts time.Time) notify.Message {
					return notify.BuildExpiryAlert(kind, resourceID, name, extra, at, st.HubPublicURL, ts)
				}, 24*time.Hour)
			}
			if kind == "user" && riderNotifyOn {
				s.notifyRiderExpiry(settings, bindings[resourceID], resourceID, sourceKey, name, at, now)
			}
		}
	}
	nowUnix := now.Unix()
	maintenance, err := s.store.ActiveMaintenanceMap(nowUnix)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if !n.Enabled || !adminAlertsOn || maintenance[n.ID].PauseAlerts {
			continue
		}
		if cfg.Events.QuotaAlert && n.TrafficLimit > 0 && !n.IsAlertMuted("quota_alert", nowUnix) {
			quota("node", n.ID, "", n.Name, n.TrafficUsed, n.TrafficLimit)
		}
		if cfg.Events.ExpiryAlert && n.ExpireAt != nil && !n.IsAlertMuted("expiry_alert", nowUnix) {
			expiry("node", n.ID, "", n.Name, n.Host, *n.ExpireAt)
		}
	}
	users, err := s.store.AlertUsers()
	if err != nil {
		return err
	}
	for _, u := range users {
		sources := model.UserEntitlementSources(u, u.Memberships, nowUnix)
		if len(sources) == 0 {
			status := u.Status(nowUnix)
			if status != "active" && status != "exhausted" {
				continue
			}
			quota("user", u.ID, "", u.Username, u.TrafficUsed, u.TrafficLimit)
			if status == "active" && u.ExpireAt > 0 {
				expiry("user", u.ID, "", u.Username, "", time.Unix(u.ExpireAt, 0))
			}
			continue
		}
		for _, src := range sources {
			if src.Status != model.MembershipStatusActive && src.Status != model.MembershipStatusGrace && src.Status != model.MembershipStatusExhausted {
				continue
			}
			sourceKey := ""
			label := u.Username
			switch src.Kind {
			case "group":
				if src.MembershipID > 0 {
					sourceKey = fmt.Sprintf("group:%d", src.MembershipID)
				} else if src.GroupID > 0 {
					sourceKey = fmt.Sprintf("group_id:%d", src.GroupID)
				}
				if src.GroupName != "" {
					label = fmt.Sprintf("%s (%s)", u.Username, src.GroupName)
				}
			case "node_quota":
				if src.NodeQuotaID > 0 {
					sourceKey = fmt.Sprintf("node_quota:%d", src.NodeQuotaID)
				} else if src.NodeID > 0 {
					sourceKey = fmt.Sprintf("node:%d", src.NodeID)
				}
				nodeLabel := strings.TrimSpace(src.NodeName)
				if nodeLabel == "" && src.NodeID > 0 {
					nodeLabel = fmt.Sprintf("#%d", src.NodeID)
				}
				if nodeLabel != "" {
					label = fmt.Sprintf("%s (%s)", u.Username, nodeLabel)
				}
			}
			if !src.QuotaUnlimited && src.TrafficLimit > 0 {
				quota("user", u.ID, sourceKey, label, src.TrafficUsed, src.TrafficLimit)
			}
			if src.Usable && src.ExpireAt > 0 {
				expiry("user", u.ID, sourceKey, label, "", time.Unix(src.ExpireAt, 0))
			}
		}
	}
	if !adminAlertsOn || !cfg.Events.ExpiryAlert {
		return nil
	}
	certs, err := s.store.ListCertificates()
	if err != nil {
		return err
	}
	for _, cert := range certs {
		expiry("cert", cert.ID, "", cert.Name, cert.Domain, time.Unix(cert.NotAfter, 0))
	}
	return nil
}

func (s *Server) notifyRiderQuota(settings model.SystemSettings, b model.RiderBinding, userID int64, sourceKey, label string, used, limit int64, exhausted bool, level string) {
	if !b.NotifyQuota || strings.TrimSpace(b.ExternalID) == "" {
		return
	}
	eventType := "rider_quota_alert"
	targetKey := fmt.Sprintf("rider:%d:%s", userID, level)
	if sourceKey != "" {
		targetKey = fmt.Sprintf("rider:%d:%s:%s", userID, sourceKey, level)
	}
	title := "流量提醒"
	var body string
	if exhausted {
		title = "流量已用尽"
		body = fmt.Sprintf(
			"<b>⚠️ 流量已用尽提醒</b>\n\n账号：<code>%s</code>\n当前已用：<code>%s / %s</code>\n\n如需继续使用，请联系车主增容或等待流量重置。",
			html.EscapeString(label), notify.FormatBytes(used), notify.FormatBytes(limit),
		)
	} else {
		pct := int64(0)
		if limit > 0 {
			pct = used * 100 / limit
		}
		body = fmt.Sprintf(
			"<b>📊 流量使用提醒</b>\n\n账号：<code>%s</code>\n当前已用：<code>%s / %s</code>（约 %d%%）\n\n可发送 <code>/me</code> 随时查看最新用量。",
			html.EscapeString(label), notify.FormatBytes(used), notify.FormatBytes(limit), pct,
		)
	}
	s.sendRiderTelegram(settings.Telegram, b.ExternalID, eventType, targetKey, title, label, body)
}

func (s *Server) notifyRiderExpiry(settings model.SystemSettings, b model.RiderBinding, userID int64, sourceKey, label string, at, now time.Time) {
	if !b.NotifyExpiry || strings.TrimSpace(b.ExternalID) == "" {
		return
	}
	days := int(at.Sub(now).Hours()/24) + 1
	if days < 1 {
		days = 1
	}
	eventType := "rider_expiry_alert"
	targetKey := fmt.Sprintf("rider:%d", userID)
	if sourceKey != "" {
		targetKey = fmt.Sprintf("rider:%d:%s", userID, sourceKey)
	}
	title := "到期提醒"
	body := fmt.Sprintf(
		"<b>⏳ 订阅即将到期提醒</b>\n\n账号：<code>%s</code>\n到期时间：<code>%s</code>（剩余约 %d 天）\n\n如需续期，请提前联系车主处理。",
		html.EscapeString(label), at.UTC().Format("2006-01-02"), days,
	)
	s.sendRiderTelegram(settings.Telegram, b.ExternalID, eventType, targetKey, title, label, body)
}

func (s *Server) sendRiderTelegram(baseCfg model.TelegramConfig, chatID, eventType, targetKey, title, summary, htmlBody string) {
	key := [2]string{eventType, targetKey}
	if _, busy := s.notificationsInFlight.LoadOrStore(key, struct{}{}); busy {
		return
	}
	s.goBackground(func() {
		defer s.notificationsInFlight.Delete(key)
		now := time.Now()
		recent, err := s.store.RecentlyNotified(eventType, targetKey, now.Add(-24*time.Hour).Unix())
		if err != nil || recent {
			return
		}
		cfg := baseCfg
		cfg.ChatID = chatID
		sendErr := notify.SendTelegramHTML(context.Background(), s.notificationClient, cfg, htmlBody)
		status := "sent"
		errText := ""
		if sendErr != nil {
			status = "failed"
			errText = redactSecret(sendErr.Error(), cfg.BotToken)
		}
		_ = s.store.AddNotificationLog(model.NotificationLog{
			EventType: eventType,
			TargetKey: targetKey,
			Title:     title,
			Message:   summary,
			Status:    status,
			Error:     errText,
			CreatedAt: now.Unix(),
		})
	})
}
