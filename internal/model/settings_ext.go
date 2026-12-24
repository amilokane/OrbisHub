package model

import (
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type BackupScheduleConfig struct {
	Enabled                  bool   `json:"enabled"`
	Interval                 string `json:"interval"`  // "daily" | "weekly"
	Retention                int    `json:"retention"` // local snapshots to keep (1..90)
	Passphrase               string `json:"passphrase,omitempty"`
	PassphraseConfigured     bool   `json:"passphrase_configured,omitempty"`
	TargetLocal              bool   `json:"target_local"`
	TargetTelegram           bool   `json:"target_telegram"`
	TargetWebDAV             bool   `json:"target_webdav"`
	WebDAVURL                string `json:"webdav_url,omitempty"`
	WebDAVUsername           string `json:"webdav_username,omitempty"`
	WebDAVPassword           string `json:"webdav_password,omitempty"`
	WebDAVPasswordConfigured bool   `json:"webdav_password_configured,omitempty"`
	BackupRunState
}

type BackupRunState struct {
	LastCapacity      BackupCapacity `json:"last_capacity,omitzero"`
	LastSuccessAt     int64          `json:"last_success_at,omitempty"`
	LastFullAttemptAt int64          `json:"last_full_attempt_at,omitempty"`
	NextRetryAt       int64          `json:"next_retry_at,omitempty"`
	RetryTargets      string         `json:"retry_targets,omitempty"`
	LastRunAt         int64          `json:"last_run_at,omitempty"`
	LastStatus        string         `json:"last_status,omitempty"`
	LastError         string         `json:"last_error,omitempty"`
}

// BackupCapacity measures the JSON before encryption and base64 expansion.
type BackupCapacity struct {
	JSONBytes         int64  `json:"json_bytes,omitempty"`
	LargestTable      string `json:"largest_table,omitempty"`
	LargestTableBytes int64  `json:"largest_table_bytes,omitempty"`
	LimitExceeded     bool   `json:"limit_exceeded,omitempty"`
}

func DefaultBackupScheduleConfig() BackupScheduleConfig {
	return BackupScheduleConfig{
		Interval:    "daily",
		Retention:   7,
		TargetLocal: true,
	}
}

func validOutboundHTTPSURL(raw string, allowHTTP, allowQuery bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	if !allowQuery && (u.RawQuery != "" || u.ForceQuery) {
		return false
	}
	if strings.IndexFunc(raw, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	return allowHTTP && u.Scheme == "http"
}

func (c BackupScheduleConfig) Validate() error {
	switch c.Interval {
	case "", "daily", "weekly":
	default:
		return errors.New("backup interval must be daily or weekly")
	}
	if c.Retention < 1 || c.Retention > 90 {
		return errors.New("backup retention must be between 1 and 90")
	}
	if c.TargetWebDAV {
		if strings.TrimSpace(c.WebDAVURL) == "" || !validOutboundHTTPSURL(c.WebDAVURL, true, false) {
			return errors.New("valid WebDAV URL is required")
		}
	} else if c.WebDAVURL != "" && !validOutboundHTTPSURL(c.WebDAVURL, true, false) {
		return errors.New("invalid WebDAV URL")
	}
	if c.Enabled && !c.TargetLocal && !c.TargetTelegram && !c.TargetWebDAV {
		return errors.New("select at least one backup target")
	}
	return nil
}

type WebhookConfig struct {
	Enabled          bool   `json:"enabled"`
	URL              string `json:"url,omitempty"`
	Secret           string `json:"secret,omitempty"`
	SecretConfigured bool   `json:"secret_configured,omitempty"`
}

func (c WebhookConfig) Validate() error {
	if c.URL != "" && !validOutboundHTTPSURL(c.URL, true, true) {
		return errors.New("invalid webhook URL")
	}
	if c.Enabled && strings.TrimSpace(c.URL) == "" {
		return errors.New("webhook URL is required when enabled")
	}
	return nil
}

type BarkConfig struct {
	Enabled             bool   `json:"enabled"`
	URL                 string `json:"url,omitempty"`
	DeviceKey           string `json:"device_key,omitempty"`
	DeviceKeyConfigured bool   `json:"device_key_configured,omitempty"`
	Group               string `json:"group,omitempty"`
}

func DefaultBarkConfig() BarkConfig {
	return BarkConfig{URL: "https://api.day.app", Group: "OrbisHub"}
}

func (c BarkConfig) Validate() error {
	if c.URL != "" && !validOutboundHTTPSURL(c.URL, true, false) {
		return errors.New("invalid Bark server URL")
	}
	if c.Enabled && strings.TrimSpace(c.DeviceKey) == "" {
		return errors.New("Bark device_key is required when enabled")
	}
	return nil
}

type RelayExitRef struct {
	ExitType       string `json:"exit_type"`
	ExitInboundID  *int64 `json:"exit_inbound_id,omitempty"`
	ExitExternalID *int64 `json:"exit_external_id,omitempty"`
}

type PolicyGroup struct {
	ID            int64        `json:"id"`
	Name          string       `json:"name"`
	Description   string       `json:"description"`
	Color         string       `json:"color,omitempty"`
	Policy        AccessPolicy `json:"policy"`
	TrafficLimit  int64        `json:"traffic_limit"`
	ResetDay      int          `json:"reset_day"`
	MaxMembers    int          `json:"max_members"`
	GraceDays     int          `json:"grace_days"`
	QuotaMode     string       `json:"quota_mode"`
	Archived      bool         `json:"archived"`
	Revision      int64        `json:"revision"`
	UserCount     int          `json:"user_count"`
	OccupiedSeats int          `json:"occupied_seats"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

type OnlineIPEntry struct {
	Key      string `json:"key"`
	RawIP    string `json:"raw_ip"`
	NodeID   int64  `json:"node_id"`
	NodeName string `json:"node_name"`
	LastSeen int64  `json:"last_seen"`
}

type BackupSnapshot struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Encrypted bool   `json:"encrypted"`
	CreatedAt int64  `json:"created_at"`
}
