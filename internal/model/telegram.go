package model

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

type TelegramEvents struct {
	HostOffline  bool `json:"host_offline"`
	LatencyAlert bool `json:"latency_alert"`
	QuotaAlert   bool `json:"quota_alert"`
	ExpiryAlert  bool `json:"expiry_alert"`
	DDNSAlert    bool `json:"ddns_alert"`
	CertAlert    bool `json:"cert_alert"`
	IPBurstAlert bool `json:"ip_burst_alert"`
	UnlockAlert  bool `json:"unlock_alert"`
}

type TelegramConfig struct {
	AdminUserIDs       []string       `json:"admin_user_ids,omitempty"`
	Enabled            bool           `json:"enabled"`
	BotToken           string         `json:"bot_token"`
	BotTokenConfigured bool           `json:"bot_token_configured,omitempty"`
	ChatID             string         `json:"chat_id"`
	APIBase            string         `json:"api_base"`
	BotCommandsEnabled bool           `json:"bot_commands_enabled,omitempty"`
	CooldownMinutes    int            `json:"cooldown_minutes"`
	LatencyThresholdMs int            `json:"latency_threshold_ms"`
	LossThresholdPct   int            `json:"loss_threshold_pct"`
	QuotaThresholdPct  int            `json:"quota_threshold_pct"`
	Events             TelegramEvents `json:"events"`
}

func DefaultTelegramConfig() TelegramConfig {
	return TelegramConfig{CooldownMinutes: 30, LatencyThresholdMs: 300, LossThresholdPct: 30, QuotaThresholdPct: 80,
		Events: TelegramEvents{HostOffline: true, LatencyAlert: true, QuotaAlert: true, ExpiryAlert: true, DDNSAlert: true, CertAlert: true, IPBurstAlert: true, UnlockAlert: true}}
}

func (c TelegramConfig) Validate() error {
	for _, id := range c.AdminUserIDs {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
			return errors.New("invalid Telegram administrator user ID")
		}
	}
	if c.APIBase != "" {
		u, err := url.Parse(c.APIBase)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
			strings.IndexFunc(c.APIBase, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return errors.New("invalid Telegram API base URL")
		}
	}
	switch {
	case c.Enabled && (strings.TrimSpace(c.BotToken) == "" || strings.TrimSpace(c.ChatID) == ""):
		return errors.New("Telegram bot_token and chat_id are required")
	case c.CooldownMinutes < 1 || c.CooldownMinutes > 1440:
		return errors.New("cooldown_minutes must be between 1 and 1440")
	case c.LatencyThresholdMs < 10:
		return errors.New("latency_threshold_ms must be at least 10")
	case c.LossThresholdPct < 1 || c.LossThresholdPct > 100:
		return errors.New("loss_threshold_pct must be between 1 and 100")
	case c.QuotaThresholdPct < 1 || c.QuotaThresholdPct > 100:
		return errors.New("quota_threshold_pct must be between 1 and 100")
	}
	return nil
}

type NotificationLog struct {
	ID        int64  `json:"id"`
	EventType string `json:"event_type"`
	TargetKey string `json:"target_key"`
	Title     string `json:"title"`
	Message   string `json:"message"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	CreatedAt int64  `json:"created_at"`
}
