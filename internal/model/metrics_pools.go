package model

import "time"

type NodeMetricSample struct {
	TS             int64   `json:"ts"`
	Online         bool    `json:"online"`
	CPUPercent     float64 `json:"cpu_percent"`
	MemPct         float64 `json:"mem_pct"`
	DiskPct        float64 `json:"disk_pct"`
	UpRate         uint64  `json:"up_rate"`
	DownRate       uint64  `json:"down_rate"`
	ActiveConns    int     `json:"active_connections"`
	KernelRestarts int     `json:"kernel_restarts"`
}

type NodeSLASummary struct {
	HasData           bool    `json:"has_data"`
	RawUptimePct      float64 `json:"raw_uptime_pct"`
	AdjustedUptimePct float64 `json:"adjusted_uptime_pct"`
	CoveragePct       float64 `json:"coverage_pct"`
	ObservedSec       int64   `json:"observed_sec"`
	OnlineSec         int64   `json:"online_sec"`
	MaintenanceSec    int64   `json:"maintenance_sec"`
}

type NodeMetricsReport struct {
	NodeID         int64              `json:"node_id"`
	Range          string             `json:"range"` // 1h | 24h | 7d | 30d
	Granularity    string             `json:"granularity"`
	Samples        []NodeMetricSample `json:"samples"`
	AvgCPU         float64            `json:"avg_cpu"`
	PeakCPU        float64            `json:"peak_cpu"`
	AvgMem         float64            `json:"avg_mem"`
	PeakMem        float64            `json:"peak_mem"`
	PeakUpRate     uint64             `json:"peak_up_rate"`
	PeakDownRate   uint64             `json:"peak_down_rate"`
	KernelRestarts int                `json:"kernel_restarts"`
	SLA            NodeSLASummary     `json:"sla"`
}

type NodeEvent struct {
	ID        int64  `json:"id"`
	NodeID    int64  `json:"node_id"`
	Type      string `json:"type"`     // online | offline | restart | upgrade | maintenance_start | maintenance_end | alert | recovery
	Severity  string `json:"severity"` // info | warning | critical
	Summary   string `json:"summary"`
	Detail    string `json:"detail,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

type TrafficPack struct {
	ID             int64     `json:"id"`
	MembershipID   int64     `json:"membership_id"`
	UserID         int64     `json:"user_id"`
	GroupID        int64     `json:"group_id"`
	TotalBytes     int64     `json:"total_bytes"`
	UsedBytes      int64     `json:"used_bytes"`
	RemainingBytes int64     `json:"remaining_bytes"`
	Source         string    `json:"source"`          // grant | purchase | promo
	CapacityOrigin string    `json:"capacity_origin"` // outside_pool | from_pool
	ExpireAt       int64     `json:"expire_at"`       // 0 = never expires
	Note           string    `json:"note,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

type MemberUsageRank struct {
	MembershipID   int64  `json:"membership_id"`
	UserID         int64  `json:"user_id"`
	Username       string `json:"username"`
	BaseLimit      int64  `json:"base_limit"`
	BaseUsed       int64  `json:"base_used"`
	PackRemaining  int64  `json:"pack_remaining"`
	TotalCycleUsed int64  `json:"total_cycle_used"`
}

type GroupUsageReport struct {
	GroupID            int64             `json:"group_id"`
	GroupName          string            `json:"group_name"`
	OccupiedSeats      int               `json:"occupied_seats"`
	CommittedBaseBytes int64             `json:"committed_base_bytes"`
	TotalCycleUsed     int64             `json:"total_cycle_used"`
	UnattributedBytes  int64             `json:"unattributed_bytes"`
	Rankings           []MemberUsageRank `json:"rankings"`
}
