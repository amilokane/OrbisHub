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
	case eventType == "quota_alert" && suffix == "warn":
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

func (s *Server) notifyEvent(eventType, targetKey, title, message string, cooldown time.Duration) <-chan bool {
	return s.notifyRendered(eventType, targetKey, func(settings model.SystemSettings, now time.Time) notify.Message {
		return notify.BuildGeneric(eventType, title, message, settings.HubPublicURL, now)
	}, cooldown)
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
		s.WS.mu.Lock()
		defer s.WS.mu.Unlock()
		if s.offline[id] != alert {
			return
		}
		if err != nil || !node.Enabled || s.WS.peers[id] != nil {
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
			downtime := time.Since(offlineAt)
			if nodeName == "" {
				if n, err := s.store.GetNode(id); err == nil {
					nodeName, nodeHost = n.Name, n.Host
				}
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
	if !anyAlertChannelEnabled(settings) || (!cfg.Events.QuotaAlert && !cfg.Events.ExpiryAlert) {
		return nil
	}
	quota := func(kind string, resourceID int64, name string, used, limit int64) {
		if !cfg.Events.QuotaAlert || limit <= 0 {
			return
		}
		// Round up the threshold in bytes without multiplying two large integers.
		pct := int64(cfg.QuotaThresholdPct)
		threshold := limit/100*pct + (limit%100*pct+99)/100
		if used < threshold {
			return
		}
		key := fmt.Sprintf("%s:%d", kind, resourceID)
		level, exhausted := "warn", false
		if used >= limit {
			level, exhausted = "full", true
		}
		s.notifyRendered("quota_alert", key+":"+level, func(st model.SystemSettings, ts time.Time) notify.Message {
			return notify.BuildQuotaAlert(kind, resourceID, name, used, limit, st.Telegram.QuotaThresholdPct, exhausted, st.HubPublicURL, ts)
		}, 24*time.Hour)
	}
	expiry := func(kind string, resourceID int64, name, extra string, at time.Time) {
		if cfg.Events.ExpiryAlert && at.After(now) && !at.After(now.Add(7*24*time.Hour)) {
			key := fmt.Sprintf("%s:%d", kind, resourceID)
			s.notifyRendered("expiry_alert", key, func(st model.SystemSettings, ts time.Time) notify.Message {
				return notify.BuildExpiryAlert(kind, resourceID, name, extra, at, st.HubPublicURL, ts)
			}, 24*time.Hour)
		}
	}
	for _, n := range nodes {
		if !n.Enabled {
			continue
		}
		quota("node", n.ID, n.Name, n.TrafficUsed, n.TrafficLimit)
		if n.ExpireAt != nil {
			expiry("node", n.ID, n.Name, n.Host, *n.ExpireAt)
		}
	}
	users, err := s.store.AlertUsers()
	if err != nil {
		return err
	}
	for _, u := range users {
		status := u.Status(now.Unix())
		if status != "active" && status != "exhausted" {
			continue
		}
		quota("user", u.ID, u.Username, u.TrafficUsed, u.TrafficLimit)
		if status == "active" && u.ExpireAt > 0 {
			expiry("user", u.ID, u.Username, "", time.Unix(u.ExpireAt, 0))
		}
	}
	if !cfg.Events.ExpiryAlert {
		return nil
	}
	certs, err := s.store.ListCertificates()
	if err != nil {
		return err
	}
	for _, cert := range certs {
		expiry("cert", cert.ID, cert.Name, cert.Domain, time.Unix(cert.NotAfter, 0))
	}
	return nil
}
