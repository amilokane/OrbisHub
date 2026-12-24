package model

import "encoding/json"

// --- Batch A / D / E / F: Host Lifecycle, Preview, Templates & Initialization ---

type HostLifecycleSummary struct {
	State           string `json:"state"` // disabling | deleting | disabled | pending_deploy | deploying | offline | connected | pending_config | initializing | running | error
	DeployState     string `json:"deploy_state,omitempty"`
	HasConnected    bool   `json:"has_connected"`
	MonitorOnly     bool   `json:"monitor_only,omitempty"`
	NeedsDeploy     bool   `json:"needs_deploy,omitempty"`
	InitStatus      string `json:"init_status,omitempty"`
	PendingInbounds int    `json:"pending_inbounds,omitempty"`
	FailedInbounds  int    `json:"failed_inbounds,omitempty"`
}

type NodeDeploymentSummary struct {
	EnrollmentID int64  `json:"enrollment_id,omitempty"`
	Status       string `json:"status,omitempty"`
	DeployMethod string `json:"deploy_method,omitempty"`
	AgentReady   bool   `json:"agent_ready,omitempty"`
	CurrentStep  string `json:"current_step,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	UpdatedAt    int64  `json:"updated_at,omitempty"`
}

type NodeInitializationSpec struct {
	Mode               string            `json:"mode"` // agent_only | kernels | blueprint | template | clone
	Kernels            []string          `json:"kernels,omitempty"`
	KernelVersions     map[string]string `json:"kernel_versions,omitempty"`
	BlueprintID        string            `json:"blueprint_id,omitempty"`
	BlueprintOptions   json.RawMessage   `json:"blueprint_options,omitempty"`
	TemplateID         int64             `json:"template_id,omitempty"`
	SourceNodeID       int64             `json:"source_node_id,omitempty"`
	SourceRevision     string            `json:"source_revision,omitempty"`
	SelectedItems      []string          `json:"selected_items,omitempty"` // role | access_mode | tags | quota | profile | initialization | inbounds | routing | latency_targets
	ConflictMode       string            `json:"conflict_mode,omitempty"`  // fail | skip
	TargetAgentVersion string            `json:"target_agent_version,omitempty"`
	AutoStart          bool              `json:"auto_start,omitempty"`
}

type NodeInitProgress struct {
	CurrentStage     string            `json:"current_stage,omitempty"`
	InstalledKernels map[string]string `json:"installed_kernels,omitempty"`
	FailedKernels    map[string]string `json:"failed_kernels,omitempty"`
	CreatedInbounds  []int64           `json:"created_inbound_ids,omitempty"`
	MissingFields    []string          `json:"missing_fields,omitempty"`
	TaskIDs          []int64           `json:"task_ids,omitempty"`
	DeploymentID     int64             `json:"deployment_id,omitempty"`
	AppliedRouting   bool              `json:"applied_routing,omitempty"`
	AppliedLatency   bool              `json:"applied_latency,omitempty"`
	Notes            []string          `json:"notes,omitempty"`
}

type NodeInitialization struct {
	ID           int64                  `json:"id"`
	NodeID       int64                  `json:"node_id"`
	Version      int                    `json:"version"`
	Mode         string                 `json:"mode"`
	Status       string                 `json:"status"` // draft | waiting_agent | waiting_input | running | verifying | completed | failed | cancelled | unverified
	EnrollmentID int64                  `json:"enrollment_id,omitempty"`
	ExecutionID  string                 `json:"execution_id,omitempty"`
	SessionID    string                 `json:"session_id,omitempty"`
	Spec         NodeInitializationSpec `json:"spec"`
	Progress     NodeInitProgress       `json:"progress"`
	FailedStage  string                 `json:"failed_stage,omitempty"`
	LastError    string                 `json:"last_error,omitempty"`
	CreatedAt    int64                  `json:"created_at"`
	UpdatedAt    int64                  `json:"updated_at"`
}

type HostTemplateProfile struct {
	NodeRole          string                  `json:"node_role,omitempty"`
	AccessMode        string                  `json:"access_mode,omitempty"`
	MonitorOnly       bool                    `json:"monitor_only,omitempty"`
	Tags              []string                `json:"tags,omitempty"`
	TrafficLimit      int64                   `json:"traffic_limit,omitempty"`
	TrafficMultiplier float64                 `json:"traffic_multiplier,omitempty"`
	ResetDay          int                     `json:"reset_day,omitempty"`
	Provider          string                  `json:"provider,omitempty"`
	Country           string                  `json:"country,omitempty"`
	City              string                  `json:"city,omitempty"`
	Datacenter        string                  `json:"datacenter,omitempty"`
	Plan              string                  `json:"plan,omitempty"`
	UploadMbps        float64                 `json:"upload_mbps,omitempty"`
	DownloadMbps      float64                 `json:"download_mbps,omitempty"`
	Initialization    *NodeInitializationSpec `json:"initialization,omitempty"`
}

type HostTemplateSummary struct {
	InboundCount     int      `json:"inbound_count"`
	RequiredKernels  []string `json:"required_kernels"`
	RequiresCert     bool     `json:"requires_cert"`
	HasRouting       bool     `json:"has_routing"`
	HasLatencyTarget bool     `json:"has_latency_targets"`
	HasProfile       bool     `json:"has_profile"`
	Protocols        []string `json:"protocols,omitempty"`
}

type DuplicateNodeRef struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	MatchBy string `json:"match_by"` // name | host
}

type NodePreviewItem struct {
	Kind       string `json:"kind"` // profile | inbound | routing | latency | kernel | blueprint
	Name       string `json:"name"`
	KernelType string `json:"kernel_type,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	Port       int    `json:"port,omitempty"`
	Action     string `json:"action"` // create | regenerate | select | skip | conflict | apply
	Reason     string `json:"reason,omitempty"`
}

type NodePreviewResponse struct {
	Valid            bool                  `json:"valid"`
	NormalizedHost   string                `json:"normalized_host"`
	ExtractedHost    string                `json:"extracted_host,omitempty"`
	NormalizedTags   []string              `json:"normalized_tags"`
	Duplicates       []DuplicateNodeRef    `json:"duplicates,omitempty"`
	SourceRevision   string                `json:"source_revision,omitempty"`
	RequiredKernels  []string              `json:"required_kernels,omitempty"`
	MatchedPolicies  []string              `json:"matched_policies,omitempty"`
	RelayImpact      []string              `json:"relay_impact,omitempty"`
	MissingItems     []string              `json:"missing_items,omitempty"`
	Conflicts        []string              `json:"conflicts,omitempty"`
	Warnings         []string              `json:"warnings,omitempty"`
	Errors           []InboundPreviewIssue `json:"errors,omitempty"`
	Items            []NodePreviewItem     `json:"items,omitempty"`
	SuggestedProfile *HostTemplateProfile  `json:"suggested_profile,omitempty"`
}

type DetectedAddressResult struct {
	NodeID      int64         `json:"node_id"`
	IPv4        string        `json:"ipv4,omitempty"`
	IPv6        string        `json:"ipv6,omitempty"`
	Source      string        `json:"source,omitempty"`
	DetectedAt  int64         `json:"detected_at"`
	EgressIPv4  *EgressIPInfo `json:"egress_ipv4,omitempty"`
	EgressIPv6  *EgressIPInfo `json:"egress_ipv6,omitempty"`
	CurrentHost string        `json:"current_host,omitempty"`
	DDNSEnabled bool          `json:"ddns_enabled,omitempty"`
	Error       string        `json:"error,omitempty"`
}

// --- Batch G: Install Events & Hub Asset Cache ---

type InstallEvent struct {
	ID           int64  `json:"id"`
	EnrollmentID int64  `json:"enrollment_id"`
	NodeID       int64  `json:"node_id"`
	Seq          int    `json:"seq"`
	Stage        string `json:"stage"`  // preflight | download | verify | start
	Result       string `json:"result"` // started | done | failed
	ErrorCode    string `json:"error_code,omitempty"`
	DurationMs   int64  `json:"duration_ms,omitempty"`
	Detail       string `json:"detail,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

type CachedAssetInfo struct {
	Component  string `json:"component"` // orbishub | singbox | xray
	Version    string `json:"version"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	Filename   string `json:"filename"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
	VerifiedAt int64  `json:"verified_at"`
	Source     string `json:"source,omitempty"`
}

// --- Batch H / I / J: Inbound Publish Gate, Runtime Auth Snapshot & Deployments ---

const (
	PublishStatusPending    = "pending"
	PublishStatusSyncing    = "syncing"
	PublishStatusPublished  = "published"
	PublishStatusFailed     = "failed"
	PublishStatusUnverified = "unverified"
)

type InboundPublishState struct {
	InboundID       int64  `json:"inbound_id"`
	NodeID          int64  `json:"node_id"`
	KernelType      string `json:"kernel_type"`
	PublishStatus   string `json:"publish_status"`
	Isolated        bool   `json:"isolated,omitempty"`
	DeploymentID    int64  `json:"deployment_id,omitempty"`
	DesiredRevision int64  `json:"desired_revision,omitempty"`
	ExpectedHash    string `json:"expected_hash,omitempty"`
	ConfirmedHash   string `json:"confirmed_hash,omitempty"`
	CertFingerprint string `json:"cert_fingerprint,omitempty"`
	LastError       string `json:"last_error,omitempty"`
	UpdatedAt       int64  `json:"updated_at"`
}

type RuntimeAuthSnapshot struct {
	NodeID           int64                      `json:"node_id"`
	KernelType       string                     `json:"kernel_type"`
	ConfirmedHash    string                     `json:"confirmed_hash"`
	SessionID        string                     `json:"session_id,omitempty"`
	ConfirmedAt      int64                      `json:"confirmed_at"`
	InboundIDs       []int64                    `json:"inbound_ids"`
	Grants           map[int64]map[int64]string `json:"grants"` // inboundID -> userID (0 = default credential) -> fingerprint
	InboundRevisions map[int64]int64            `json:"inbound_revisions,omitempty"`
	CertFingerprints map[int64]string           `json:"cert_fingerprints,omitempty"`
}

type InboundPreviewIssue struct {
	Field         string `json:"field,omitempty"`
	Code          string `json:"code"`
	Message       string `json:"message"`
	ConflictOwner string `json:"conflict_owner,omitempty"`
	SuggestedPort int    `json:"suggested_port,omitempty"`
	Action        string `json:"action,omitempty"`
}

type InboundPreviewItem struct {
	Key             string   `json:"key,omitempty"`
	Name            string   `json:"name"`
	NodeID          int64    `json:"node_id"`
	NodeName        string   `json:"node_name,omitempty"`
	KernelType      string   `json:"kernel_type"`
	Protocol        string   `json:"protocol"`
	Transport       string   `json:"transport,omitempty"`
	Security        string   `json:"security,omitempty"`
	Listen          string   `json:"listen"`
	Port            int      `json:"port"`
	SuggestedPort   int      `json:"suggested_port,omitempty"`
	Networks        []string `json:"networks,omitempty"`
	ConnectHost     string   `json:"connect_host,omitempty"`
	ConnectPort     int      `json:"connect_port,omitempty"`
	CertID          *int64   `json:"cert_id,omitempty"`
	CertStatus      string   `json:"cert_status,omitempty"` // ok | missing | expired | not_yet_valid | mismatch | invalid | not_required
	CertName        string   `json:"cert_name,omitempty"`
	CertNotAfter    int64    `json:"cert_not_after,omitempty"`
	KernelInstalled bool     `json:"kernel_installed"`
	KernelRunning   bool     `json:"kernel_running"`
	KernelVersion   string   `json:"kernel_version,omitempty"`
	AuthorizedUsers int      `json:"authorized_users"`
	AccessScope     string   `json:"access_scope,omitempty"` // direct | relay_only | no_users | disabled_host
	Action          string   `json:"action"`                 // create | update | skip | conflict
	Reason          string   `json:"reason,omitempty"`
	EffectiveSNI    string   `json:"effective_sni,omitempty"`
}

type InboundPreviewResponse struct {
	Valid             bool                  `json:"valid"`
	Revision          string                `json:"revision"`
	NodeID            int64                 `json:"node_id"`
	NodeName          string                `json:"node_name,omitempty"`
	NodeOnline        bool                  `json:"node_online"`
	NodeEnabled       bool                  `json:"node_enabled"`
	MonitorOnly       bool                  `json:"monitor_only,omitempty"`
	RecommendedAction string                `json:"recommended_action,omitempty"` // deploy | install_and_deploy | queue_offline | deploy_agent | save_only | fix_errors
	RequiredKernels   []string              `json:"required_kernels,omitempty"`
	MissingKernels    []string              `json:"missing_kernels,omitempty"`
	Items             []InboundPreviewItem  `json:"items"`
	Errors            []InboundPreviewIssue `json:"errors,omitempty"`
	Warnings          []InboundPreviewIssue `json:"warnings,omitempty"`
}

type InboundDeployment struct {
	ID          int64                   `json:"id"`
	NodeID      int64                   `json:"node_id"`
	NodeName    string                  `json:"node_name,omitempty"`
	Kind        string                  `json:"kind"` // single | blueprint | init
	BlueprintID string                  `json:"blueprint_id,omitempty"`
	Status      string                  `json:"status"` // saved | waiting_host | installing_kernel | syncing | verifying | deployed | partial_failed | failed | cancelled | unverified
	ExecutionID string                  `json:"execution_id,omitempty"`
	TaskID      int64                   `json:"task_id,omitempty"`
	DeployedCnt int                     `json:"deployed_count"`
	WaitingCnt  int                     `json:"waiting_count"`
	SkippedCnt  int                     `json:"skipped_count"`
	FailedCnt   int                     `json:"failed_count"`
	LastError   string                  `json:"last_error,omitempty"`
	CreatedAt   int64                   `json:"created_at"`
	UpdatedAt   int64                   `json:"updated_at"`
	Items       []InboundDeploymentItem `json:"items"`
}

type InboundDeploymentItem struct {
	ID              int64  `json:"id"`
	DeploymentID    int64  `json:"deployment_id"`
	NodeID          int64  `json:"node_id"`
	InboundID       int64  `json:"inbound_id,omitempty"`
	ItemKey         string `json:"item_key,omitempty"`
	Name            string `json:"name"`
	KernelType      string `json:"kernel_type"`
	Protocol        string `json:"protocol"`
	Port            int    `json:"port,omitempty"`
	Status          string `json:"status"` // saved | waiting | syncing | verifying | deployed | skipped | failed | cancelled | unverified
	PublishStatus   string `json:"publish_status,omitempty"`
	ExpectedHash    string `json:"expected_hash,omitempty"`
	CertFingerprint string `json:"cert_fingerprint,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Error           string `json:"error,omitempty"`
	UpdatedAt       int64  `json:"updated_at"`
}
