package model

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Older agents report kernel stats by name. Give an actual account called
// "default" a stable identity distinct from older standalone credentials.
const DefaultAccountStatsPrefix = "@orbishub-relay:account-"

func KernelStatsName(id int64, username string) string {
	if id > 0 && username == "default" {
		return DefaultAccountStatsPrefix + strconv.FormatInt(id, 10)
	}
	return username
}

type Admin struct {
	ID                     int64     `json:"id"`
	Username               string    `json:"username"`
	PasswordHash           string    `json:"-"`
	TOTPSecret             string    `json:"-"`
	TOTPEnabled            bool      `json:"totp_enabled"`
	TOTPRecoveryHashes     []string  `json:"-"`
	TOTPRecoveryHashesRaw  string    `json:"-"`
	TOTPLastStep           int64     `json:"-"`
	SessionVersion         int64     `json:"session_version,omitempty"`
	RecoveryCodesRemaining int       `json:"recovery_codes_remaining"`
	CreatedAt              time.Time `json:"created_at"`
}

type AuditLog struct {
	ID        int64  `json:"id"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	Target    string `json:"target"`
	ClientIP  string `json:"client_ip"`
	UserAgent string `json:"user_agent"`
	Status    string `json:"status"`
	Detail    string `json:"detail"`
	CreatedAt int64  `json:"created_at"`
}

type LatencyTarget struct {
	Name    string `json:"name"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	Enabled bool   `json:"enabled"`
}

type NodeLatencyTargets struct {
	Points []string `json:"points"`
}

type LatencyPointResult struct {
	Name      string  `json:"name"`
	Endpoint  string  `json:"endpoint,omitempty"` // Configured host:port at probe time, supplied by the Hub.
	OK        bool    `json:"ok"`
	LatencyMs int64   `json:"latency_ms"`
	LossPct   float64 `json:"loss_pct"`
	Error     string  `json:"error,omitempty"`
	Route     string  `json:"route,omitempty"`
	RouteV6   string  `json:"route_v6,omitempty"`
}

type NodeLatency struct {
	UpdatedAt int64                `json:"updated_at"` // Unix seconds.
	Points    []LatencyPointResult `json:"points"`
}

type RouteHop struct {
	TTL   int     `json:"ttl"`
	IP    string  `json:"ip,omitempty"`
	RttMs float64 `json:"rtt_ms,omitempty"`
	Net   string  `json:"net,omitempty"`
}

type RoutePoint struct {
	Name    string      `json:"name"`
	Route   string      `json:"route,omitempty"`
	Reached bool        `json:"reached"`
	Family  string      `json:"family,omitempty"`
	Hops    []RouteHop  `json:"hops,omitempty"`
	IPv6    *RoutePoint `json:"ipv6,omitempty"`
	Error   string      `json:"error,omitempty"`
}

type NodeRoute struct {
	CheckedAt int64        `json:"checked_at"` // Unix seconds.
	Points    []RoutePoint `json:"points"`
}

type EgressIPInfo struct {
	IP          string `json:"ip"`
	Country     string `json:"country,omitempty"`
	CountryCode string `json:"country_code,omitempty"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`
	ASN         string `json:"asn,omitempty"`
	ISP         string `json:"isp,omitempty"`
	Org         string `json:"org,omitempty"`
	IPType      string `json:"ip_type,omitempty"` // "isp", "hosting", "unknown"
}

type UnlockServiceResult struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	Status    string `json:"status"` // "unlocked", "originals", "blocked", "error"
	Region    string `json:"region,omitempty"`
	Detail    string `json:"detail,omitempty"`
	LatencyMs int64  `json:"latency_ms,omitempty"`
}

type NodeUnlockProbe struct {
	CheckedAt int64                 `json:"checked_at"`
	Via       string                `json:"via"` // "direct" or "unlock"
	IPv4      *EgressIPInfo         `json:"ipv4,omitempty"`
	IPv6      *EgressIPInfo         `json:"ipv6,omitempty"`
	Services  []UnlockServiceResult `json:"services"`
}

type NodeUnlockConfig struct {
	Name          string   `json:"name,omitempty"`
	Enabled       bool     `json:"enabled"`
	Type          string   `json:"type"`
	Mode          string   `json:"mode"`
	Server        string   `json:"server,omitempty"`
	Port          int      `json:"port,omitempty"`
	Username      string   `json:"username,omitempty"`
	Password      string   `json:"password,omitempty"`
	WGPrivateKey  string   `json:"wg_private_key,omitempty"`
	WGPeerPubKey  string   `json:"wg_peer_public_key,omitempty"`
	WGEndpoint    string   `json:"wg_endpoint,omitempty"`
	WGLocalAddrs  []string `json:"wg_local_addrs,omitempty"`
	WGReserved    []int    `json:"wg_reserved,omitempty"`
	WGMTU         int      `json:"wg_mtu,omitempty"`
	RulePresets   []string `json:"rule_presets,omitempty"`
	CustomDomains []string `json:"custom_domains,omitempty"`
}

type NodeRouting struct {
	BlockCNInbound     bool               `json:"block_cn_inbound,omitempty"`
	RelayWhitelistOnly bool               `json:"relay_whitelist_only,omitempty"`
	AllowedSourceCIDRs []string           `json:"allowed_source_cidrs,omitempty"`
	BlockBT            bool               `json:"block_bt"`
	BlockPrivate       bool               `json:"block_private"`
	IPStrategy         string             `json:"ip_strategy,omitempty"`
	CustomDNS          []string           `json:"custom_dns,omitempty"`
	BlockDomains       []string           `json:"block_domains,omitempty"`
	Unlock             *NodeUnlockConfig  `json:"unlock,omitempty"`
	ExtraUnlocks       []NodeUnlockConfig `json:"extra_unlocks,omitempty"`
}

type ExternalNode struct {
	Alias            string    `json:"alias,omitempty"`
	Favorite         bool      `json:"favorite,omitempty"`
	Hidden           bool      `json:"hidden,omitempty"`
	Region           string    `json:"region,omitempty"`
	Scope            string    `json:"scope"`
	OwnerID          int64     `json:"owner_id"`
	ID               int64     `json:"id"`
	SubscriptionID   *int64    `json:"subscription_id,omitempty"`
	SubscriptionName string    `json:"-"`
	Name             string    `json:"name"`
	Protocol         string    `json:"protocol"`
	Host             string    `json:"host"`
	Port             int       `json:"port"`
	ConfigJSON       string    `json:"config_json"`
	RawURI           string    `json:"raw_uri"`
	Tags             []string  `json:"tags"`
	Enabled          bool      `json:"enabled"`
	SortOrder        int       `json:"sort_order"`
	Remark           string    `json:"remark"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type ExternalSubscription struct {
	ReviewPending       bool      `json:"review_pending,omitempty"`
	Failures            int       `json:"failures,omitempty"`
	Scope               string    `json:"scope"`
	OwnerID             int64     `json:"owner_id"`
	ID                  int64     `json:"id"`
	Name                string    `json:"name"`
	URL                 string    `json:"url"`
	UserAgent           string    `json:"user_agent"`
	Tags                []string  `json:"tags"`
	FilterInfo          bool      `json:"filter_info"`
	ForceInsecure       bool      `json:"force_insecure"`
	Enabled             bool      `json:"enabled"`
	SyncIntervalMinutes int       `json:"sync_interval_minutes"`
	LastSyncedAt        int64     `json:"last_synced_at"`
	NodeCount           int       `json:"node_count"`
	LastError           string    `json:"last_error"`
	UploadBytes         int64     `json:"upload_bytes"`
	DownloadBytes       int64     `json:"download_bytes"`
	TotalBytes          int64     `json:"total_bytes"`
	ExpireAt            int64     `json:"expire_at"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type ExternalNodeConfig struct {
	UUID             string         `json:"uuid,omitempty"`
	Password         string         `json:"password,omitempty"`
	Transport        string         `json:"transport,omitempty"`
	WSPath           string         `json:"ws_path,omitempty"`
	WSHost           string         `json:"ws_host,omitempty"`
	GRPCServiceName  string         `json:"grpc_service_name,omitempty"`
	XHTTPPath        string         `json:"xhttp_path,omitempty"`
	XHTTPHost        string         `json:"xhttp_host,omitempty"`
	XHTTPMode        string         `json:"xhttp_mode,omitempty"`
	Security         string         `json:"security,omitempty"`
	SNI              string         `json:"sni,omitempty"`
	ALPN             []string       `json:"alpn,omitempty"`
	Insecure         bool           `json:"insecure,omitempty"`
	CertFingerprint  string         `json:"cert_fingerprint,omitempty"`
	RealityPublicKey string         `json:"reality_public_key,omitempty"`
	RealityShortID   string         `json:"reality_short_id,omitempty"`
	Fingerprint      string         `json:"fingerprint,omitempty"`
	Flow             string         `json:"flow,omitempty"`
	SSMethod         string         `json:"ss_method,omitempty"`
	Hy2UpMbps        int            `json:"hy2_up_mbps,omitempty"`
	Hy2DownMbps      int            `json:"hy2_down_mbps,omitempty"`
	Hy2ObfsType      string         `json:"hy2_obfs_type,omitempty"`
	Hy2ObfsPass      string         `json:"hy2_obfs_pass,omitempty"`
	Hy2HopPorts      string         `json:"hy2_hop_ports,omitempty"`
	Hy2HopInterval   int            `json:"hy2_hop_interval,omitempty"`
	TUICCongestion   string         `json:"tuic_congestion,omitempty"`
	ClashExtra       map[string]any `json:"clash_extra,omitempty"`
}

type Relay struct {
	ForwardStatus       string         `json:"forward_status,omitempty"`
	SkippedIncompatible bool           `json:"skipped_incompatible,omitempty"`
	ID                  int64          `json:"id"`
	Name                string         `json:"name"`
	Mode                string         `json:"mode"`
	EntryInboundID      int64          `json:"entry_inbound_id"`
	ListenPort          int            `json:"listen_port,omitempty"`
	ExitType            string         `json:"exit_type"`
	ExitInboundID       *int64         `json:"exit_inbound_id"`
	ExitExternalID      *int64         `json:"exit_external_id"`
	BackupExits         []RelayExitRef `json:"backup_exits,omitempty"`
	FailoverStrategy    string         `json:"failover_strategy,omitempty"`
	Tags                []string       `json:"tags"`
	Enabled             bool           `json:"enabled"`
	SortOrder           int            `json:"sort_order"`
	Remark              string         `json:"remark"`
	CreatedAt           time.Time      `json:"created_at"`
	UpdatedAt           time.Time      `json:"updated_at"`
}

type NodeDDNSConfig struct {
	Revision        uint64 `json:"revision,omitempty"`
	VerifiedIPv4    bool   `json:"verified_ipv4,omitempty"`
	VerifiedIPv6    bool   `json:"verified_ipv6,omitempty"`
	Enabled         bool   `json:"enabled"`
	Mode            string `json:"mode"`      // "host_only", "dns_record", "both"
	IPFamily        string `json:"ip_family"` // "ipv4", "ipv6", "dual"
	IntervalMinutes int    `json:"interval_minutes"`
	DNSProvider     string `json:"dns_provider,omitempty"`
	RecordDomain    string `json:"record_domain,omitempty"`
	CertID          *int64 `json:"cert_id,omitempty"`
	DNSConfigured   bool   `json:"dns_configured,omitempty"`
	LastIPv4        string `json:"last_ipv4,omitempty"`
	LastIPv6        string `json:"last_ipv6,omitempty"`
	LastCheckedAt   int64  `json:"last_checked_at,omitempty"`
	LastUpdatedAt   int64  `json:"last_updated_at,omitempty"`
	LastError       string `json:"last_error,omitempty"`
}

type AccessLogStats struct {
	DeliveryErrors uint64 `json:"delivery_errors,omitempty"`
	Queued         int    `json:"queued"`
	Dropped        uint64 `json:"dropped"`
}

// TrafficOutboxStats separates process-local losses from the durable overflow
// counters in traffic.db. Queued batches include the one awaiting confirmation.
type TrafficOutboxStats struct {
	QueuedBatches    int64  `json:"queued_batches,omitempty"`
	PendingSamples   int    `json:"pending_samples,omitempty"`
	PersistFailures  int64  `json:"persist_failures,omitempty"`
	LastPersistError string `json:"last_persist_error,omitempty"`
	DroppedSamples   int64  `json:"dropped_samples,omitempty"`
	DroppedUpload    int64  `json:"dropped_upload,omitempty"`
	DroppedDownload  int64  `json:"dropped_download,omitempty"`
	LastDroppedAt    int64  `json:"last_dropped_at,omitempty"`
	OverflowBatches  int64  `json:"overflow_batches,omitempty"`
	OverflowUpload   int64  `json:"overflow_upload,omitempty"`
	OverflowDownload int64  `json:"overflow_download,omitempty"`
	LastOverflowAt   int64  `json:"last_overflow_at,omitempty"`
}

type SyncResult struct {
	AttemptedAt int64  `json:"attempted_at"`
	Pending     bool   `json:"pending,omitempty"`
	Error       string `json:"error,omitempty"`
	RetryAt     int64  `json:"retry_at,omitempty"`
}

const (
	AlertMuteOff   = ""
	AlertMuteNoise = "noise"
	AlertMuteAll   = "all"
)

type NodeAlertMute struct {
	Mode  string `json:"mode"`
	Until int64  `json:"until,omitempty"`
}

func NormalizeNodeAlertMute(mute *NodeAlertMute) (*NodeAlertMute, error) {
	if mute == nil {
		return nil, nil
	}
	mode := strings.ToLower(strings.TrimSpace(mute.Mode))
	switch mode {
	case AlertMuteOff:
		return nil, nil
	case AlertMuteNoise, AlertMuteAll:
	default:
		return nil, errors.New("invalid alert_mute mode")
	}
	if mute.Until < 0 {
		return nil, errors.New("alert_mute until must be non-negative")
	}
	return &NodeAlertMute{Mode: mode, Until: mute.Until}, nil
}

func (mute *NodeAlertMute) Active(nowUnix int64) bool {
	return mute != nil && (mute.Mode == AlertMuteNoise || mute.Mode == AlertMuteAll) && (mute.Until == 0 || nowUnix < mute.Until)
}

func (mute *NodeAlertMute) EffectiveMode(nowUnix int64) string {
	if mute.Active(nowUnix) {
		return mute.Mode
	}
	return AlertMuteOff
}

func (node Node) IsAlertMuted(eventType string, nowUnix int64) bool {
	switch node.AlertMute.EffectiveMode(nowUnix) {
	case AlertMuteAll:
		return true
	case AlertMuteNoise:
		switch eventType {
		case "host_offline", "host_online", "latency_alert", "ddns_change", "ddns_error", "unlock_alert":
			return true
		}
	}
	return false
}

type Node struct {
	Provider               string                    `json:"provider,omitempty"`
	Country                string                    `json:"country,omitempty"`
	City                   string                    `json:"city,omitempty"`
	Datacenter             string                    `json:"datacenter,omitempty"`
	Plan                   string                    `json:"plan,omitempty"`
	UploadMbps             float64                   `json:"upload_mbps,omitempty"`
	DownloadMbps           float64                   `json:"download_mbps,omitempty"`
	LegacyHostService      bool                      `json:"legacy_host_service,omitempty"`
	SupportsLinkTest       bool                      `json:"supports_link_test,omitempty"`
	TCPAlgorithm           string                    `json:"tcp_algorithm,omitempty"`
	TCPSampledAt           int64                     `json:"tcp_sampled_at,omitempty"`
	AccessLogs             map[string]AccessLogStats `json:"access_logs,omitempty"`
	TrafficOutbox          *TrafficOutboxStats       `json:"traffic_outbox,omitempty"`
	SyncResults            map[string]SyncResult     `json:"sync_results,omitempty"`
	NodeRole               string                    `json:"node_role,omitempty"`
	AccessMode             string                    `json:"access_mode,omitempty"`
	MonitorOnly            bool                      `json:"monitor_only,omitempty"`
	ActiveEnrollmentID     int64                     `json:"-"`
	PendingAction          string                    `json:"pending_action,omitempty"`
	StopConfirmed          bool                      `json:"stop_confirmed,omitempty"`
	Routing                *NodeRouting              `json:"routing,omitempty"`
	DDNS                   *NodeDDNSConfig           `json:"ddns,omitempty"`
	AlertMute              *NodeAlertMute            `json:"alert_mute,omitempty"`
	LastResetMonth         string                    `json:"last_reset_month,omitempty"`
	LastResetAt            *time.Time                `json:"last_reset_at,omitempty"`
	ID                     int64                     `json:"id"`
	Name                   string                    `json:"name"`
	Host                   string                    `json:"host"`
	Tags                   []string                  `json:"tags"`
	Token                  string                    `json:"token"`
	Enabled                bool                      `json:"enabled"`
	TrafficLimit           int64                     `json:"traffic_limit"`
	TrafficUsed            int64                     `json:"traffic_used"`
	UploadUsed             int64                     `json:"upload_used"`
	DownloadUsed           int64                     `json:"download_used"`
	TrafficMultiplier      float64                   `json:"traffic_multiplier"`
	ResetDay               int                       `json:"reset_day"`
	ExpireAt               *time.Time                `json:"expire_at"`
	Remark                 string                    `json:"remark"`
	OS                     string                    `json:"os"`
	Arch                   string                    `json:"arch"`
	AgentVersion           string                    `json:"agent_version"`
	LastSeenAt             *time.Time                `json:"last_seen_at"`
	CreatedAt              time.Time                 `json:"created_at"`
	UpdatedAt              time.Time                 `json:"updated_at"`
	Online                 bool                      `json:"online"`
	CPUPercent             float64                   `json:"cpu_percent"`
	MemUsed                uint64                    `json:"mem_used"`
	MemTotal               uint64                    `json:"mem_total"`
	DiskUsed               uint64                    `json:"disk_used"`
	DiskTotal              uint64                    `json:"disk_total"`
	LatencyTargets         *NodeLatencyTargets       `json:"latency_targets"`
	Latency                *NodeLatency              `json:"latency,omitempty"`
	Route                  *NodeRoute                `json:"route,omitempty"`
	UnlockProbe            *NodeUnlockProbe          `json:"unlock_probe,omitempty"`
	UpRate                 int64                     `json:"up_rate"`
	DownRate               int64                     `json:"down_rate"`
	ActiveConnections      int                       `json:"active_connections"`
	ConnectionsUnavailable bool                      `json:"connections_unavailable,omitempty"`
	InboundCount           int                       `json:"inbound_count"`
	UptimeSec              int64                     `json:"uptime_sec"`
	Kernels                []NodeKernel              `json:"kernels"`
	Maintenance            *MaintenanceWindow        `json:"maintenance,omitempty"`
	ActiveTask             *NodeTaskSummary          `json:"active_task,omitempty"`
	Lifecycle              *HostLifecycleSummary     `json:"lifecycle,omitempty"`
	DeploymentSummary      *NodeDeploymentSummary    `json:"deployment_summary,omitempty"`
	Initialization         *NodeInitialization       `json:"initialization,omitempty"`
}
type NodeKernel struct {
	KernelType string `json:"kernel_type"`
	Enabled    bool   `json:"enabled"`
	Installed  bool   `json:"installed"`
	Running    bool   `json:"running"`
	Version    string `json:"version"`
	ConfigHash string `json:"config_hash"`
	Status     string `json:"status"`
	LastError  string `json:"last_error"`
}
type Inbound struct {
	RestrictedRelayID     int64     `json:"restricted_relay_id,omitempty"`
	RestrictedSourceID    int64     `json:"-"`
	RestrictedUnavailable bool      `json:"restricted_unavailable,omitempty"`
	ID                    int64     `json:"id"`
	NodeID                int64     `json:"node_id"`
	KernelType            string    `json:"kernel_type"`
	Name                  string    `json:"name"`
	Protocol              string    `json:"protocol"`
	Listen                string    `json:"listen"`
	Port                  int       `json:"port"`
	ShareHost             string    `json:"share_host"`
	SharePort             int       `json:"share_port"`
	CertID                *int64    `json:"cert_id"`
	ConfigJSON            string    `json:"config_json"`
	Enabled               bool      `json:"enabled"`
	SortOrder             int       `json:"sort_order"`
	PublishStatus         string    `json:"publish_status,omitempty"`
	DesiredRevision       int64     `json:"-"`
	Isolated              bool      `json:"isolated,omitempty"`
	DeploymentID          int64     `json:"deployment_id,omitempty"`
	DeployError           string    `json:"deploy_error,omitempty"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}
type Certificate struct {
	ID                   int64                  `json:"id"`
	Name                 string                 `json:"name"`
	Domain               string                 `json:"domain"`
	SANDomains           []string               `json:"san_domains"`
	Provider             string                 `json:"provider"`
	ACMEChallenge        string                 `json:"acme_challenge"`
	DNSProvider          string                 `json:"dns_provider,omitempty"`
	ACMEEmail            string                 `json:"-"`
	InUseCount           int                    `json:"in_use_count"`
	DNSConfigJSON        string                 `json:"-"`
	CertPEM              string                 `json:"-"`
	KeyPEM               string                 `json:"-"`
	NotBefore            int64                  `json:"not_before,omitempty"`
	NotAfter             int64                  `json:"not_after"`
	Status               string                 `json:"status,omitempty"`
	AutoRenew            bool                   `json:"auto_renew"`
	LastError            string                 `json:"last_error"`
	LastRenewalAttemptAt int64                  `json:"last_renewal_attempt_at"`
	LastRenewalSuccessAt int64                  `json:"last_renewal_success_at"`
	NextRenewalAt        int64                  `json:"next_renewal_at"`
	RenewalFailures      int                    `json:"renewal_failures"`
	LastSyncAt           int64                  `json:"last_sync_at"`
	SyncStatus           string                 `json:"sync_status"`
	SyncError            string                 `json:"sync_error,omitempty"`
	References           []CertificateReference `json:"references,omitempty"`
	CreatedAt            time.Time              `json:"created_at"`
	UpdatedAt            time.Time              `json:"updated_at"`
}

type CertificateReference struct {
	Kind       string `json:"kind"`
	ID         int64  `json:"id"`
	NodeID     int64  `json:"node_id"`
	NodeName   string `json:"node_name"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	SyncStatus string `json:"sync_status,omitempty"`
}
type User struct {
	LastPullUA             string            `json:"last_pull_ua,omitempty"`
	LastPullFormat         string            `json:"last_pull_format,omitempty"`
	LastPullAt             *int64            `json:"last_pull_at,omitempty"`
	PullCount24h           int               `json:"pull_count_24h"`
	UniqueIPs24h           int               `json:"unique_ips_24h"`
	ID                     int64             `json:"id"`
	Username               string            `json:"username"`
	SubToken               string            `json:"sub_token"`
	UUID                   string            `json:"uuid"`
	Password               string            `json:"password"`
	Enabled                bool              `json:"enabled"`
	TrafficLimit           int64             `json:"traffic_limit"`
	TrafficUsed            int64             `json:"traffic_used"`
	UploadUsed             int64             `json:"upload_used"`
	DownloadUsed           int64             `json:"download_used"`
	ResetDay               int               `json:"reset_day"`
	LastResetAt            *time.Time        `json:"last_reset_at"`
	ExpireAt               int64             `json:"expire_at"`
	SuspendedUntil         int64             `json:"suspended_until,omitempty"`
	PolicyGroupID          *int64            `json:"policy_group_id,omitempty"`
	PersonalAccessDisabled bool              `json:"personal_access_disabled,omitempty"`
	Memberships            []GroupMembership `json:"memberships,omitempty"`
	NodeQuotas             []UserNodeQuota   `json:"node_quotas,omitempty"`
	EffectiveStatus        string            `json:"effective_status,omitempty"`
	NextExpireAt           int64             `json:"next_expire_at,omitempty"`
	AttentionGroupCount    int               `json:"attention_group_count,omitempty"`
	OnlineIPs              int               `json:"online_ips,omitempty"`
	Policy                 AccessPolicy      `json:"policy"`
	Remark                 string            `json:"remark"`
	CreatedAt              time.Time         `json:"created_at"`
	UpdatedAt              time.Time         `json:"updated_at"`
}
type SubPullLog struct {
	ID            int64  `json:"id"`
	UserID        int64  `json:"user_id"`
	ClientIP      string `json:"client_ip"`
	UserAgent     string `json:"user_agent"`
	Format        string `json:"format"`
	EndpointCount int    `json:"endpoint_count"`
	PulledAt      int64  `json:"pulled_at"`
}

type AccessPolicy struct {
	Mode         string   `json:"mode"`
	Protocols    []string `json:"protocols"`
	NodeIDs      []int64  `json:"node_ids"`
	InboundIDs   []int64  `json:"inbound_ids"`
	Tags         []string `json:"tags"`
	DenyNodes    []int64  `json:"deny_nodes,omitempty"`
	DenyInbounds []int64  `json:"deny_inbounds,omitempty"`
	// Account-wide denies apply after taking the union of all personal/group grants.
	GlobalDenyNodes    []int64 `json:"global_deny_nodes,omitempty"`
	GlobalDenyInbounds []int64 `json:"global_deny_inbounds,omitempty"`
	// Legacy empty ID arrays mean no filter on that dimension. Remember
	// when pruning the last ID instead leaves a required filter empty.
	RequireNodeID    bool `json:"require_node_id,omitempty"`
	RequireInboundID bool `json:"require_inbound_id,omitempty"`
	// ExternalMode controls external / airport node visibility independently of
	// managed nodes: "" / "none" (default private isolation), "all", "subscriptions", or "nodes".
	ExternalMode      string           `json:"external_mode,omitempty"`
	ExternalSubIDs    []int64          `json:"external_sub_ids,omitempty"`
	SharedRelayIDs    []int64          `json:"shared_relay_ids,omitempty"`
	SharedExternalIDs []int64          `json:"shared_external_ids,omitempty"`
	DenyExternalSubs  []int64          `json:"deny_external_subs,omitempty"`
	ExternalNodeIDs   []int64          `json:"external_node_ids,omitempty"`
	RelayIDs          []int64          `json:"relay_ids,omitempty"`
	DenyRelays        []int64          `json:"deny_relays,omitempty"`
	RequireRelayID    bool             `json:"require_relay_id,omitempty"`
	MaxOnlineIPs      int              `json:"max_online_ips,omitempty"`
	IPBurstAction     string           `json:"ip_burst_action,omitempty"` // "" | "alert_only" | "temp_suspend"
	IPBurstMinutes    int              `json:"ip_burst_minutes,omitempty"`
	TemplateIDs       map[string]int64 `json:"template_ids,omitempty"`
}
type SubTemplate struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Format     string    `json:"format"`
	Content    string    `json:"content"`
	IsDefault  bool      `json:"is_default"`
	Revision   int64     `json:"revision"`
	RulesJSON  string    `json:"rules_json,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	InUseCount int       `json:"in_use_count"`
}
type RateSample struct {
	Ts                     int64 `json:"ts"`
	UpRate                 int64 `json:"up_rate"`
	DownRate               int64 `json:"down_rate"`
	ActiveConnections      int   `json:"active_connections"`
	ConnectionsUnavailable bool  `json:"connections_unavailable,omitempty"`
}
type DashboardRelay struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Mode         string `json:"mode"`
	Enabled      bool   `json:"enabled"`
	EntryNodeID  int64  `json:"entry_node_id"`
	EntryHost    string `json:"entry_host"`
	EntryInbound string `json:"entry_inbound"`
	EntryProto   string `json:"entry_protocol"`
	EntryEnabled bool   `json:"entry_enabled"`
	EntryOnline  bool   `json:"entry_online"`
	ExitType     string `json:"exit_type"`
	ExitNodeID   int64  `json:"exit_node_id,omitempty"`
	ExitHost     string `json:"exit_host"`
	ExitName     string `json:"exit_name"`
	ExitProto    string `json:"exit_protocol"`
	ExitExists   bool   `json:"-"`
	ExitEnabled  bool   `json:"exit_enabled"`
	ExitOnline   bool   `json:"exit_online"`
	Healthy      bool   `json:"healthy"`
	Issue        string `json:"issue,omitempty"`
}
type DashboardSummary struct {
	RecentPulls            []DashboardPullLog   `json:"recent_pulls"`
	RecentNotifications    []NotificationLog    `json:"recent_notifications"`
	Relays                 []DashboardRelay     `json:"relays"`
	RateSeries             []RateSample         `json:"rate_series"`
	NodesTotal             int                  `json:"nodes_total"`
	NodesOnline            int                  `json:"nodes_online"`
	NodesExpiring          int                  `json:"nodes_expiring"`
	InboundsTotal          int                  `json:"inbounds_total"`
	InboundsEnabled        int                  `json:"inbounds_enabled"`
	ExternalNodesTotal     int                  `json:"external_nodes_total"`
	ExternalNodesEnabled   int                  `json:"external_nodes_enabled"`
	RelaysTotal            int                  `json:"relays_total"`
	RelaysEnabled          int                  `json:"relays_enabled"`
	RelaysBroken           int                  `json:"relays_broken"`
	UsersTotal             int                  `json:"users_total"`
	UsersActive            int                  `json:"users_active"`
	ActiveRiders           int                  `json:"active_riders,omitempty"`
	OccupiedSeats          int                  `json:"occupied_seats,omitempty"`
	GroupsTotal            int                  `json:"groups_total,omitempty"`
	UsersExpiring          int                  `json:"users_expiring"`
	UsersExpiring14d       int                  `json:"users_expiring_14d"`
	UsersExhausted         int                  `json:"users_exhausted"`
	Pulls24h               int                  `json:"pulls_24h"`
	PullIPs24h             int                  `json:"pull_ips_24h"`
	CertsTotal             int                  `json:"certs_total"`
	CertsExpiring          int                  `json:"certs_expiring"`
	CertsExpiring14d       int                  `json:"certs_expiring_14d"`
	CertsFailed            int                  `json:"certs_failed"`
	TotalUpload            int64                `json:"total_upload"`
	TotalDownload          int64                `json:"total_download"`
	TotalUpRate            int64                `json:"total_up_rate"`
	TotalDownRate          int64                `json:"total_down_rate"`
	ActiveConnections      int                  `json:"active_connections"`
	ConnectionsUnavailable bool                 `json:"connections_unavailable,omitempty"`
	Nodes                  []Node               `json:"nodes"`
	TopUsers               []User               `json:"top_users"`
	AlertUsers             []DashboardAlertUser `json:"alert_users"`
	AlertCerts             []DashboardAlertCert `json:"alert_certs"`
}
type DashboardAlertUser struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	Enabled      bool   `json:"enabled"`
	ExpireAt     int64  `json:"expire_at"`
	TrafficLimit int64  `json:"traffic_limit"`
	TrafficUsed  int64  `json:"traffic_used"`
}
type DashboardAlertCert struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Domain    string `json:"domain"`
	NotAfter  int64  `json:"not_after"`
	LastError string `json:"last_error"`
}
type DashboardPullLog struct {
	SubPullLog
	Username     string `json:"username"`
	UniqueIPs24h int    `json:"unique_ips_24h"`
}
type InstallInfo struct {
	DockerManagedCmd string `json:"docker_managed_cmd,omitempty"`
	PlainDockerCmd   string `json:"plain_docker_cmd,omitempty"`
	TargetVersion    string `json:"target_version,omitempty"`
	AssetSource      string `json:"asset_source,omitempty"`
	HubURL           string `json:"hub_url"`
	NodeToken        string `json:"node_token"`
	BinaryCmd        string `json:"binary_cmd"`
	SystemdCmd       string `json:"systemd_cmd"`
	DockerRunCmd     string `json:"docker_run_cmd"`
	DockerCompose    string `json:"docker_compose"`
}
type SystemSettings struct {
	BackupPassphraseBase64   bool                 `json:"backup_passphrase_base64,omitempty"`
	Telegram                 TelegramConfig       `json:"telegram"`
	Webhook                  WebhookConfig        `json:"webhook"`
	Bark                     BarkConfig           `json:"bark"`
	BackupSchedule           BackupScheduleConfig `json:"backup_schedule"`
	HubPublicURL             string               `json:"hub_public_url"`
	SubPath                  string               `json:"sub_path"`
	SubAutoRegionGroups      bool                 `json:"sub_auto_region_groups"`
	UnlockProbeScheduleHours int                  `json:"unlock_probe_schedule_hours"`
	PortalAnnouncement       string               `json:"portal_announcement"`
	PortalAllowTokenReset    bool                 `json:"portal_allow_token_reset"`
	FeatureTGRiderBind       bool                 `json:"feature_tg_rider_bind"`
	FeaturePortal            bool                 `json:"feature_portal"`
	GitHubProxy              string               `json:"github_proxy"`
	DefaultTheme             string               `json:"default_theme"`
	TrafficRetentionDays     int                  `json:"traffic_retention_days"`
	LatencyTargets           []LatencyTarget      `json:"latency_targets"`
	Version                  string               `json:"version"`
}

func (s SystemSettings) MarshalJSON() ([]byte, error) {
	type plain SystemSettings
	if s.LatencyTargets == nil {
		s.LatencyTargets = []LatencyTarget{}
	}
	return json.Marshal(plain(s))
}

func (n ExternalNode) MarshalJSON() ([]byte, error) {
	type plain ExternalNode
	if n.Tags == nil {
		n.Tags = []string{}
	}
	return json.Marshal(plain(n))
}

func (s ExternalSubscription) MarshalJSON() ([]byte, error) {
	type plain ExternalSubscription
	if s.Tags == nil {
		s.Tags = []string{}
	}
	return json.Marshal(plain(s))
}

func (r Relay) MarshalJSON() ([]byte, error) {
	type plain Relay
	if r.Tags == nil {
		r.Tags = []string{}
	}
	return json.Marshal(plain(r))
}

func (n Node) MarshalJSON() ([]byte, error) {
	type plain Node
	if n.Tags == nil {
		n.Tags = []string{}
	}
	if n.Kernels == nil {
		n.Kernels = []NodeKernel{}
	}
	if n.LatencyTargets != nil && n.LatencyTargets.Points == nil {
		n.LatencyTargets = &NodeLatencyTargets{Points: []string{}}
	}
	return json.Marshal(plain(n))
}
func (p AccessPolicy) MarshalJSON() ([]byte, error) {
	type plain AccessPolicy
	if p.Mode == "" {
		p.Mode = "all"
	}
	if p.NodeIDs == nil {
		p.NodeIDs = []int64{}
	}
	if p.InboundIDs == nil {
		p.InboundIDs = []int64{}
	}
	if p.Tags == nil {
		p.Tags = []string{}
	}
	if p.Protocols == nil {
		p.Protocols = []string{}
	}
	if p.ExternalMode == "none" {
		p.ExternalMode = ""
	}
	if p.ExternalMode != "subscriptions" {
		p.ExternalSubIDs = nil
	}
	if p.ExternalMode != "nodes" && p.ExternalMode != "subscriptions" {
		p.ExternalNodeIDs = nil
	}
	return json.Marshal(plain(p))
}

func ValidExternalMode(mode string) bool {
	return mode == "" || mode == "none" || mode == "all" || mode == "subscriptions" || mode == "nodes"
}

func PolicyAllowsExternal(p AccessPolicy, n ExternalNode) bool {
	if !n.Enabled {
		return false
	}
	switch p.ExternalMode {
	case "all":
		return true
	case "subscriptions":
		return (n.SubscriptionID != nil && slices.Contains(p.ExternalSubIDs, *n.SubscriptionID)) ||
			slices.Contains(p.ExternalNodeIDs, n.ID)
	case "nodes":
		return slices.Contains(p.ExternalNodeIDs, n.ID)
	default:
		return false
	}
}

func PolicyAllowsRelay(p AccessPolicy, r Relay) bool {
	if !r.Enabled {
		return false
	}
	if slices.Contains(p.DenyRelays, r.ID) {
		return false
	}
	if p.RequireRelayID || len(p.RelayIDs) > 0 {
		return slices.Contains(p.RelayIDs, r.ID)
	}
	return true
}
func PolicyAllows(p AccessPolicy, n Node, i Inbound) bool {
	if slices.Contains(p.DenyNodes, n.ID) || slices.Contains(p.DenyInbounds, i.ID) {
		return false
	}
	if i.RestrictedRelayID != 0 {
		return !i.RestrictedUnavailable && slices.Contains(p.SharedRelayIDs, i.RestrictedRelayID) && !slices.Contains(p.DenyRelays, i.RestrictedRelayID)
	}
	if p.Mode == "" || p.Mode == "all" {
		return true
	}
	if p.Mode != "filtered" || len(p.NodeIDs)+len(p.Tags)+len(p.InboundIDs)+len(p.Protocols) == 0 {
		return false
	}
	node := !p.RequireNodeID && len(p.NodeIDs)+len(p.Tags) == 0 || slices.Contains(p.NodeIDs, n.ID) || slices.ContainsFunc(n.Tags, func(t string) bool { return slices.Contains(p.Tags, t) })
	inbound := !p.RequireInboundID && len(p.InboundIDs) == 0 || slices.Contains(p.InboundIDs, i.ID)
	return node && inbound && (len(p.Protocols) == 0 || slices.Contains(p.Protocols, i.Protocol))
}
func (u User) Status(now int64) string {
	switch {
	case !u.Enabled:
		return "disabled"
	case u.SuspendedUntil > now:
		return "suspended"
	case u.ExpireAt != 0 && u.ExpireAt <= now:
		return "expired"
	case u.TrafficLimit != 0 && u.TrafficUsed >= u.TrafficLimit:
		return "exhausted"
	}
	return "active"
}

// A supplied policy replaces the whole filter; omitted fields must not inherit
// stale grants from a previous policy during PUT.
func (p *AccessPolicy) UnmarshalJSON(b []byte) error {
	type plain AccessPolicy
	var v struct {
		plain
		AllowNodes    []int64 `json:"allow_nodes"`
		AllowInbounds []int64 `json:"allow_inbounds"`
	}
	if e := json.Unmarshal(b, &v); e != nil {
		return e
	}
	if len(v.AllowNodes) > 0 {
		if len(v.NodeIDs) > 0 && !slices.Equal(v.NodeIDs, v.AllowNodes) {
			return errors.New("conflicting node allowlists")
		}
		v.NodeIDs = v.AllowNodes
	}
	if len(v.AllowInbounds) > 0 {
		if len(v.InboundIDs) > 0 && !slices.Equal(v.InboundIDs, v.AllowInbounds) {
			return errors.New("conflicting inbound allowlists")
		}
		v.InboundIDs = v.AllowInbounds
	}
	if v.Mode == "" && (len(v.AllowNodes) > 0 || len(v.AllowInbounds) > 0) {
		v.Mode = "filtered"
	}
	*p = AccessPolicy(v.plain)
	if p.Mode == "" {
		p.Mode = "all"
	}
	if p.ExternalMode == "none" {
		p.ExternalMode = ""
	}
	if p.ExternalMode != "subscriptions" {
		p.ExternalSubIDs = nil
	}
	if p.ExternalMode != "nodes" && p.ExternalMode != "subscriptions" {
		p.ExternalNodeIDs = nil
	}
	return nil
}

func (u User) HasPersonalAccess() bool {
	return !u.PersonalAccessDisabled
}
