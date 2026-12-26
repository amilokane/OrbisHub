package protocol

import (
	"encoding/json"

	"github.com/orbishub/orbishub/internal/model"
)

type Envelope struct {
	Type      string          `json:"type"`
	RequestID string          `json:"request_id,omitempty"`
	Payload   json.RawMessage `json:"payload"`
}

func NewEnvelope(t, id string, v any) (Envelope, error) {
	b, e := json.Marshal(v)
	return Envelope{t, id, b}, e
}

const Hello = "hello"
const IdentityConfirm = "identity_confirm"
const Heartbeat = "heartbeat"
const PushKernelConfig = "push_kernel_config"
const ConfigAck = "config_ack"
const InstallKernel = "install_kernel"
const RestartKernel = "restart_kernel"
const StopNode = "stop_node"
const UpgradeAgent = "upgrade_agent"
const FetchLogs = "fetch_logs"
const LogsAck = "logs_ack"
const MaxAgentMessageBytes = 1 << 20
const AccessLogReceiptHeader = "Orbishub-Access-Log-Receipts"
const AccessLogCommitted = "access_log_committed"
const TrafficReport = "traffic_report"

// A distinct message type prevents older Hubs from booking retried reports twice.
const TrafficBatch = "traffic_batch"
const TrafficCommitted = "traffic_committed"
const AccessLogBatch = "access_log_batch"

type AccessLogEntry struct {
	KernelType     string `json:"kernel_type"`
	InboundTag     string `json:"inbound_tag"`
	UserID         int64  `json:"user_id,omitempty"`
	UserIdentifier string `json:"user_identifier,omitempty"`
	Protocol       string `json:"protocol,omitempty"`
	Network        string `json:"network,omitempty"`
	SourceIP       string `json:"source_ip,omitempty"`
	TargetHost     string `json:"target_host"`
	TargetPort     int    `json:"target_port,omitempty"`
	Outbound       string `json:"outbound,omitempty"`
	HitCount       int    `json:"hit_count,omitempty"`
	OccurredAt     int64  `json:"occurred_at"`
}

type AccessLogBatchPayload struct {
	Entries []AccessLogEntry `json:"entries"`
}

type TrafficBatchPayload struct {
	Stream   string                 `json:"stream"`
	Sequence int64                  `json:"sequence"`
	Entries  []TrafficReportPayload `json:"entries"`
}

const KickUser = "kick_user"
const CommandAck = "command_ack"
const Ping = "ping"
const Pong = "pong"
const ProbeLatency = "probe_latency"
const ProbeLatencyAck = "probe_latency_ack"
const ProbeRealitySNI = "probe_reality_sni"
const ProbeRealitySNIAck = "probe_reality_sni_ack"
const TraceRoute = "trace_route"
const TraceRouteAck = "trace_route_ack"
const ProbeUnlock = "probe_unlock"
const ProbeUnlockAck = "probe_unlock_ack"
const DetectPublicIP = "detect_public_ip"
const DetectPublicIPAck = "detect_public_ip_ack"

// These two outcomes allow the Hub to omit an unavailable secondary family.
const TraceNoIPv6Address = "target has no IPv6 address"
const TraceNoIPv6Route = "node has no IPv6 route"
const TraceNoRouterReplies = "no router replies"

type KernelRuntimeInfo struct {
	Installed         bool   `json:"installed"`
	Running           bool   `json:"running"`
	Version           string `json:"version"`
	Status            string `json:"status"`
	ConfigHash        string `json:"config_hash"`
	LastError         string `json:"last_error"`
	CollectorError    string `json:"collector_error,omitempty"`
	CollectorFailures int    `json:"collector_failures,omitempty"`
}
type HelloPayload struct {
	SupportsLinkTest    bool `json:"supports_link_test,omitempty"`
	SupportsPortHopping bool `json:"supports_port_hopping,omitempty"`
	LegacyHostService   bool `json:"legacy_host_service,omitempty"`
	// Older agents omit this field and accept at most 1 MiB per message.
	MaxConfigMessageBytes   int                          `json:"max_config_message_bytes,omitempty"`
	SupportsTrace           bool                         `json:"supports_trace,omitempty"`
	LegacyTuning            bool                         `json:"supports_tuning,omitempty"`
	SupportsStop            bool                         `json:"supports_stop,omitempty"`
	SupportsUpgrade         bool                         `json:"supports_upgrade,omitempty"`
	SupportsRealityProbe    bool                         `json:"supports_reality_probe,omitempty"`
	SupportsUnlockProbe     bool                         `json:"supports_unlock_probe,omitempty"`
	SupportsIPDetect        bool                         `json:"supports_ip_detect,omitempty"`
	SupportsAccessLog       bool                         `json:"supports_access_log,omitempty"`
	SupportsIdentityConfirm bool                         `json:"supports_identity_confirm,omitempty"`
	StartupID               string                       `json:"startup_id,omitempty"`
	Distro                  string                       `json:"distro,omitempty"`
	CPUCores                int                          `json:"cpu_cores,omitempty"`
	AgentVersion            string                       `json:"agent_version"`
	OS                      string                       `json:"os"`
	Arch                    string                       `json:"arch"`
	Hostname                string                       `json:"hostname"`
	Kernels                 map[string]KernelRuntimeInfo `json:"kernels"`
}

const (
	LegacyConfigMessageBytes = 1 << 20
	MaxConfigMessageBytes    = 16 << 20
)

type IdentityConfirmPayload struct {
	Stage            string `json:"stage"` // hello_confirmed | agent_ready
	NodeID           int64  `json:"node_id"`
	EnrollmentID     int64  `json:"enrollment_id,omitempty"`
	SessionID        string `json:"session_id"`
	StartupID        string `json:"startup_id,omitempty"`
	AgentVersion     string `json:"agent_version,omitempty"`
	TokenFingerprint string `json:"token_fingerprint,omitempty"`
}

type UpgradeAgentPayload struct {
	Version     string `json:"version"`
	GitHubProxy string `json:"github_proxy,omitempty"`
}
type AccessLogStats = model.AccessLogStats

type TrafficOutboxStats = model.TrafficOutboxStats

type HeartbeatPayload struct {
	TCPAlgorithm           string                       `json:"tcp_algorithm,omitempty"`
	AccessLogs             map[string]AccessLogStats    `json:"access_logs,omitempty"`
	TrafficOutbox          *TrafficOutboxStats          `json:"traffic_outbox,omitempty"`
	CPUPercent             float64                      `json:"cpu_percent"`
	MemUsed                uint64                       `json:"mem_used"`
	MemTotal               uint64                       `json:"mem_total"`
	DiskUsed               uint64                       `json:"disk_used"`
	DiskTotal              uint64                       `json:"disk_total"`
	UpRate                 int64                        `json:"up_rate"`
	DownRate               int64                        `json:"down_rate"`
	ActiveConnections      int                          `json:"active_connections"`
	ConnectionsUnavailable bool                         `json:"connections_unavailable,omitempty"`
	UptimeSec              int64                        `json:"uptime_sec"`
	Kernels                map[string]KernelRuntimeInfo `json:"kernels"`
}
type InstallKernelPayload struct {
	ReleaseRepo      string `json:"release_repo"`
	GitHubProxy      string `json:"github_proxy"`
	SHA256           string `json:"sha256,omitempty"`
	HubAssetURL      string `json:"hub_asset_url,omitempty"`
	AssetAuthToken   string `json:"asset_auth_token,omitempty"`
	DownloadStrategy string `json:"download_strategy,omitempty"` // auto | hub | official
	KernelType       string `json:"kernel_type"`
	Version          string `json:"version"`
}
type RestartKernelPayload struct {
	KernelType string `json:"kernel_type"`
}
type CertificateFiles struct {
	ID      int64  `json:"id"`
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
}
type PushKernelConfigPayload struct {
	// Per-inbound account IDs for local stats labels. Older agents use the
	// original names in Config and ignore this map.
	StatsUserIDs map[string]map[string]int64 `json:"stats_user_ids,omitempty"`
	Certificates []CertificateFiles          `json:"certificates,omitempty"`
	KernelType   string                      `json:"kernel_type"`
	Config       json.RawMessage             `json:"config"`
	ConfigHash   string                      `json:"config_hash"`
}
type CommandAckPayload struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}
type InstallAckPayload struct {
	CommandAckPayload
	Runtime KernelRuntimeInfo `json:"runtime"`
}
type ConfigAckPayload struct {
	CommandAckPayload
	ConfigHash string `json:"config_hash"`
}
type FetchLogsPayload struct {
	KernelType string `json:"kernel_type"`
	Lines      int    `json:"lines"`
}
type LogsAckPayload struct {
	Truncated bool `json:"truncated,omitempty"`
	CommandAckPayload
	Lines []string `json:"lines"`
}
type TrafficReportPayload struct {
	InboundTag     string `json:"inbound_tag,omitempty"`
	UserIdentifier string `json:"user_identifier,omitempty"`
	UserID         int64  `json:"user_id,omitempty"`
	CollectedAt    int64  `json:"collected_at_unix_nano,omitempty"`
	Upload         int64  `json:"upload"`
	Download       int64  `json:"download"`
}

// Older agents sent the account name (including numeric names) in user_id.
func (v *TrafficReportPayload) UnmarshalJSON(raw []byte) error {
	type report TrafficReportPayload
	var data struct {
		report
		ID       json.RawMessage `json:"user_id"`
		Username string          `json:"username"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	*v = TrafficReportPayload(data.report)
	if v.UserIdentifier == "" {
		v.UserIdentifier = data.Username
	}
	if len(data.ID) == 0 {
		return nil
	}
	if data.ID[0] == '"' {
		var name string
		if err := json.Unmarshal(data.ID, &name); err != nil {
			return err
		}
		if v.UserIdentifier == "" {
			v.UserIdentifier = name
		}
		return nil
	}
	return json.Unmarshal(data.ID, &v.UserID)
}

type KickUserPayload struct {
	Identifiers []string `json:"identifiers,omitempty"`
	All         bool     `json:"all,omitempty"`
	// Older agents expect user_id to be a string. They ignore the numeric
	// target fields and continue matching Identifiers.
	UserID   int64   `json:"target_user_id,omitempty"`
	UserIDs  []int64 `json:"target_user_ids,omitempty"`
	Username string  `json:"user_id,omitempty"`
}
type PingPayload struct{}
type PongPayload struct{}

type ProbeTarget struct {
	Name string `json:"name"`
	Host string `json:"host"`
	Port int    `json:"port"`
}

type ProbeLatencyPayload struct {
	Targets   []ProbeTarget `json:"targets"`
	Count     int           `json:"count"`
	TimeoutMs int           `json:"timeout_ms"`
}

type ProbeLatencyAckPayload struct {
	CommandAckPayload
	UpdatedAt int64                      `json:"updated_at"`
	Points    []model.LatencyPointResult `json:"points"`
}

type ProbeRealitySNIPayload struct {
	Domains       []string            `json:"domains,omitempty"`
	RegionalPools map[string][]string `json:"regional_pools,omitempty"`
	GlobalPool    []string            `json:"global_pool,omitempty"`
	DetectCountry bool                `json:"detect_country,omitempty"`
	CheckHTTP     bool                `json:"check_http,omitempty"`
	TimeoutMs     int                 `json:"timeout_ms,omitempty"`
}

type RealitySNIProbeResult struct {
	Domain       string `json:"domain"`
	Group        string `json:"group,omitempty"`
	OK           bool   `json:"ok"`
	RTTMs        int64  `json:"rtt_ms"`
	TLSVersion   string `json:"tls_version,omitempty"`
	ALPN         string `json:"alpn,omitempty"`
	HTTPStatus   int    `json:"http_status,omitempty"`
	IsCloudflare bool   `json:"is_cloudflare,omitempty"`
	IsRedirect   bool   `json:"is_redirect,omitempty"`
	ResolvedIP   string `json:"resolved_ip,omitempty"`
	Error        string `json:"error,omitempty"`
}

type ProbeRealitySNIAckPayload struct {
	CommandAckPayload
	Country  string                  `json:"country,omitempty"`
	Region   string                  `json:"region,omitempty"`
	ProbedAt int64                   `json:"probed_at"`
	Results  []RealitySNIProbeResult `json:"results"`
}

type TraceRoutePayload struct {
	Host    string `json:"host"`
	MaxHops int    `json:"max_hops"`
	Family  int    `json:"family"`
}

type TraceRouteHop struct {
	TTL   int     `json:"ttl"`
	IP    string  `json:"ip,omitempty"`
	RttMs float64 `json:"rtt_ms,omitempty"`
}

type TraceRouteAckPayload struct {
	CommandAckPayload
	Host    string          `json:"host"`
	IP      string          `json:"ip,omitempty"`
	Family  string          `json:"family,omitempty"`
	Reached bool            `json:"reached"`
	Hops    []TraceRouteHop `json:"hops"`
}

type ProbeUnlockPayload struct {
	Via       string `json:"via,omitempty"` // "direct" or "unlock"
	ProxyURL  string `json:"proxy_url,omitempty"`
	TimeoutMs int    `json:"timeout_ms,omitempty"`
}

type ProbeUnlockAckPayload struct {
	CommandAckPayload
	Result model.NodeUnlockProbe `json:"result"`
}

type DetectPublicIPPayload struct {
	Family    string `json:"family,omitempty"` // "ipv4", "ipv6", "dual"
	TimeoutMs int    `json:"timeout_ms,omitempty"`
}

type DetectPublicIPAckPayload struct {
	CommandAckPayload
	IPv4       string `json:"ipv4,omitempty"`
	IPv6       string `json:"ipv6,omitempty"`
	DetectedAt int64  `json:"detected_at"`
}
