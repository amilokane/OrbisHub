package model

import "time"

type AgentEnrollment struct {
	ID            int64        `json:"id"`
	NodeID        int64        `json:"node_id"`
	DeployMethod  string       `json:"deploy_method"`
	Status        string       `json:"status"` // issued | copied | consumed | verified | expired | revoked
	ExpiresAt     int64        `json:"expires_at"`
	CopiedAt      int64        `json:"copied_at,omitempty"`
	ConsumedAt    int64        `json:"consumed_at,omitempty"`
	VerifiedAt    int64        `json:"verified_at,omitempty"`
	HeartbeatAt   int64        `json:"heartbeat_at,omitempty"`
	ReadyAt       int64        `json:"ready_at,omitempty"`
	SessionID     string       `json:"session_id,omitempty"`
	SessionBefore string       `json:"session_before,omitempty"`
	AgentVersion  string       `json:"agent_version,omitempty"`
	TargetVersion string       `json:"target_version,omitempty"`
	ErrorCode     string       `json:"error_code,omitempty"`
	LastError     string       `json:"last_error,omitempty"`
	CreatedAt     time.Time    `json:"created_at"`
	EnrollCode    string       `json:"enroll_code,omitempty"` // returned ONCE on issuance
	EventToken    string       `json:"-"`
	DownloadToken string       `json:"-"`
	InstallInfo   *InstallInfo `json:"install,omitempty"`
}

type DeploymentStep struct {
	Key    string `json:"key"`
	Status string `json:"status"` // pending | active | done | error
	At     int64  `json:"at,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type DeploymentStatus struct {
	NodeID              int64               `json:"node_id"`
	Online              bool                `json:"online"`
	SessionID           string              `json:"session_id,omitempty"`
	ConnectedAt         int64               `json:"connected_at,omitempty"`
	HelloAt             int64               `json:"hello_at,omitempty"`
	LastHeartbeatAt     int64               `json:"last_heartbeat_at,omitempty"`
	HeartbeatCount      int64               `json:"heartbeat_count"`
	AgentVersion        string              `json:"agent_version,omitempty"`
	OS                  string              `json:"os,omitempty"`
	Arch                string              `json:"arch,omitempty"`
	ReadyForKernels     bool                `json:"ready_for_kernels"`
	EnrollmentConfirmed bool                `json:"enrollment_confirmed"`
	AgentReady          bool                `json:"agent_ready"`
	CurrentStep         string              `json:"current_step,omitempty"`
	ErrorCode           string              `json:"error_code,omitempty"`
	TrackedEnrollmentID int64               `json:"tracked_enrollment_id,omitempty"`
	Superseded          bool                `json:"superseded,omitempty"`
	WaitSeconds         int64               `json:"wait_seconds"`
	SlowWarning         bool                `json:"slow_warning"`
	DeployMethod        string              `json:"deploy_method"`
	Troubleshooting     []string            `json:"troubleshooting,omitempty"`
	LatestEnrollment    *AgentEnrollment    `json:"latest_enrollment,omitempty"`
	InstallEvents       []InstallEvent      `json:"install_events,omitempty"`
	Initialization      *NodeInitialization `json:"initialization,omitempty"`
	Actions             []string            `json:"actions,omitempty"`
	Steps               []DeploymentStep    `json:"steps"`
}

type MaintenanceWindow struct {
	ID                int64     `json:"id"`
	NodeID            int64     `json:"node_id"`
	NodeName          string    `json:"node_name,omitempty"`
	Reason            string    `json:"reason"`
	StartsAt          int64     `json:"starts_at"`
	EndsAt            int64     `json:"ends_at"`
	PauseAlerts       bool      `json:"pause_alerts"`
	PauseProbes       bool      `json:"pause_probes"`
	ExcludeFromSub    bool      `json:"exclude_from_sub"`
	Status            string    `json:"status"` // scheduled | active | ended
	AffectedGroups    []string  `json:"affected_groups"`
	AffectedUserCount int       `json:"affected_user_count"`
	EndedAt           int64     `json:"ended_at,omitempty"`
	CreatedBy         string    `json:"created_by,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type MaintenanceImpactPreview struct {
	NodeID            int64    `json:"node_id"`
	NodeName          string   `json:"node_name"`
	AffectedGroups    []string `json:"affected_groups"`
	AffectedUserIDs   []int64  `json:"affected_user_ids"`
	AffectedUserCount int      `json:"affected_user_count"`
}

type ImportedInboundCandidate struct {
	Name       string `json:"name"`
	KernelType string `json:"kernel_type"`
	Protocol   string `json:"protocol"`
	Listen     string `json:"listen"`
	Port       int    `json:"port"`
	ConfigJSON string `json:"config_json"`
	Conflict   string `json:"conflict,omitempty"`
}

type ConfigImportPreview struct {
	KernelType string                     `json:"kernel_type"`
	Supported  []ImportedInboundCandidate `json:"supported"`
	Conflicts  []ImportedInboundCandidate `json:"conflicts"`
	Ignored    []string                   `json:"ignored"`
	TotalFound int                        `json:"total_found"`
}
