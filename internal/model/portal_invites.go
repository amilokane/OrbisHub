package model

import "time"

type AlertRecord struct {
	ID          int64  `json:"id"`
	NodeID      int64  `json:"node_id,omitempty"`
	RuleKey     string `json:"rule_key"`
	Severity    string `json:"severity"` // info | warning | critical
	Status      string `json:"status"`   // open | ack | resolving | resolved
	Title       string `json:"title"`
	Detail      string `json:"detail,omitempty"`
	MutedUntil  int64  `json:"muted_until,omitempty"`
	FiredAt     int64  `json:"fired_at"`
	ResolvedAt  int64  `json:"resolved_at,omitempty"`
	DurationSec int64  `json:"duration_sec,omitempty"`
	AckBy       string `json:"ack_by,omitempty"`
}

type DigestReport struct {
	Period        string `json:"period"` // daily | weekly
	Timezone      string `json:"timezone"`
	DigestKey     string `json:"digest_key"`
	GeneratedAt   int64  `json:"generated_at"`
	NodesOnline   int    `json:"nodes_online"`
	NodesTotal    int    `json:"nodes_total"`
	ActiveRiders  int    `json:"active_riders"`
	OccupiedSeats int    `json:"occupied_seats"`
	OpenAlerts    int    `json:"open_alerts"`
	ExpiringSoon  int    `json:"expiring_soon"`
}

type RiderPairingCode struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"user_id"`
	Code      string `json:"code,omitempty"` // returned ONCE
	ExpiresAt int64  `json:"expires_at"`
}

type RiderSession struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"user_id"`
	Token     string `json:"token,omitempty"`
	ExpiresAt int64  `json:"expires_at"`
}

type RiderBinding struct {
	ID                int64     `json:"id"`
	UserID            int64     `json:"user_id"`
	Channel           string    `json:"channel"` // telegram
	ExternalID        string    `json:"external_id"`
	ExternalHandle    string    `json:"external_handle,omitempty"`
	NotifyExpiry      bool      `json:"notify_expiry"`
	NotifyQuota       bool      `json:"notify_quota"`
	NotifyMaintenance bool      `json:"notify_maintenance"`
	NotifyRequests    bool      `json:"notify_requests"`
	CreatedAt         time.Time `json:"created_at"`
}
