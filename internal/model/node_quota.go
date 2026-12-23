package model

import "time"

type UserNodeQuota struct {
	ID                int64      `json:"id"`
	UserID            int64      `json:"user_id"`
	Username          string     `json:"username,omitempty"`
	NodeID            int64      `json:"node_id"`
	NodeName          string     `json:"node_name,omitempty"`
	NodeResetDay      int        `json:"node_reset_day,omitempty"`
	Enabled           bool       `json:"enabled"`
	TrafficLimit      int64      `json:"traffic_limit"`
	TrafficUsed       int64      `json:"traffic_used"`
	UploadUsed        int64      `json:"upload_used"`
	DownloadUsed      int64      `json:"download_used"`
	ResetDay          int        `json:"reset_day"`
	EffectiveResetDay int        `json:"effective_reset_day,omitempty"`
	LastResetAt       *time.Time `json:"last_reset_at"`
	ExpireAt          int64      `json:"expire_at"`
	EffectiveStatus   string     `json:"effective_status,omitempty"`
	Remark            string     `json:"remark,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

type NodeAllocationsSummary struct {
	NodeID           int64           `json:"node_id"`
	NodeName         string          `json:"node_name"`
	NodeTrafficLimit int64           `json:"node_traffic_limit"`
	NodeTrafficUsed  int64           `json:"node_traffic_used"`
	NodeResetDay     int             `json:"node_reset_day"`
	AllocatedUsers   int             `json:"allocated_users"`
	ActiveUsers      int             `json:"active_users"`
	CommittedBytes   int64           `json:"committed_bytes"`
	RemainingBytes   int64           `json:"remaining_bytes"`
	UnlimitedUsers   int             `json:"unlimited_users"`
	Items            []UserNodeQuota `json:"items"`
}

func NodeQuotaEffectiveResetDay(q UserNodeQuota) int {
	if q.ResetDay >= 1 && q.ResetDay <= 31 {
		return q.ResetDay
	}
	if q.NodeResetDay >= 1 && q.NodeResetDay <= 31 {
		return q.NodeResetDay
	}
	return 1
}

func NodeQuotaEffectiveStatus(u User, q UserNodeQuota, now int64) string {
	if !u.Enabled || !q.Enabled {
		return MembershipStatusDisabled
	}
	if u.SuspendedUntil > now {
		return MembershipStatusSuspended
	}
	if q.ExpireAt > 0 && q.ExpireAt <= now {
		return MembershipStatusExpired
	}
	if q.TrafficLimit > 0 && q.TrafficUsed >= q.TrafficLimit {
		return MembershipStatusExhausted
	}
	return MembershipStatusActive
}
