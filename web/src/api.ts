import { QueryClient, useQuery } from "@tanstack/react-query";
import { appBase, appPath } from "./appPath";
import i18n from "./i18n";
export const client = new QueryClient({
  defaultOptions: { queries: { retry: 1, staleTime: 3000 } },
});
export interface NodeKernel {
  kernel_type: string;
  enabled: boolean;
  installed: boolean;
  running: boolean;
  version: string;
  config_hash: string;
  status: string;
  last_error: string;
}
export interface LatencyTarget {
  name: string;
  host: string;
  port: number;
  enabled: boolean;
}
export interface NodeLatencyTargets {
  points: string[];
}
export interface LatencyPointResult {
  name: string;
  endpoint?: string;
  ok: boolean;
  latency_ms: number;
  loss_pct: number;
  error?: string;
  route?: string;
  route_v6?: string;
}
export interface RouteHop {
  ttl: number;
  ip?: string;
  rtt_ms?: number;
  net?: string;
}
export interface RoutePoint {
  name: string;
  route?: string;
  reached: boolean;
  family?: string;
  hops?: RouteHop[];
  ipv6?: RoutePoint;
  error?: string;
}
export interface NodeRoute {
  checked_at: number;
  points: RoutePoint[];
}
export interface EgressIPInfo {
  ip: string;
  country?: string;
  country_code?: string;
  region?: string;
  city?: string;
  asn?: string;
  isp?: string;
  org?: string;
  ip_type?: "isp" | "hosting" | "unknown" | string;
}
export interface UnlockServiceResult {
  key: string;
  name: string;
  status: "unlocked" | "originals" | "blocked" | "error" | string;
  region?: string;
  detail?: string;
  latency_ms?: number;
}
export interface NodeUnlockProbe {
  checked_at: number;
  via: "direct" | "unlock" | string;
  ipv4?: EgressIPInfo | null;
  ipv6?: EgressIPInfo | null;
  services: UnlockServiceResult[];
}
export interface NodeDDNSConfig {
  enabled: boolean;
  mode: "host_only" | "dns_record" | "both";
  ip_family: "ipv4" | "ipv6" | "dual";
  interval_minutes: number;
  dns_provider?: "" | "cloudflare" | "alidns" | "dnspod" | "porkbun" | "desec";
  record_domain?: string;
  cert_id?: number | null;
  dns_configured?: boolean;
  last_ipv4?: string;
  last_ipv6?: string;
  last_checked_at?: number;
  last_updated_at?: number;
  last_error?: string;
}
export interface NodeLatency {
  updated_at: number;
  points: LatencyPointResult[];
}
export interface LatencyHistoryPoint {
  ts: number;
  ok: boolean;
  latency_ms: number;
  loss_pct: number;
}
export interface LatencyHistorySeries {
  name: string;
  endpoint?: string;
  points: LatencyHistoryPoint[];
}
export interface LatencyHistory {
  node_id: number;
  range: "24h" | "3d" | "7d";
  series: LatencyHistorySeries[];
}
export interface TelegramEvents {
  host_offline: boolean;
  latency_alert: boolean;
  quota_alert: boolean;
  expiry_alert: boolean;
  ddns_alert?: boolean;
  cert_alert?: boolean;
  ip_burst_alert?: boolean;
  unlock_alert?: boolean;
}
export interface TelegramConfig {
  enabled: boolean;
  bot_token: string;
  bot_token_configured?: boolean;
  chat_id: string;
  api_base: string;
  bot_commands_enabled?: boolean;
  admin_user_ids?: string[];
  cooldown_minutes: number;
  latency_threshold_ms: number;
  loss_threshold_pct: number;
  quota_threshold_pct: number;
  events: TelegramEvents;
}
export interface WebhookConfig {
  enabled: boolean;
  url: string;
  secret: string;
  secret_configured?: boolean;
}
export interface BarkConfig {
  enabled: boolean;
  url: string;
  device_key: string;
  device_key_configured?: boolean;
  group: string;
}
export interface BackupCapacity {
  json_bytes?: number;
  largest_table?: string;
  largest_table_bytes?: number;
  limit_exceeded?: boolean;
}
export interface BackupScheduleConfig {
  enabled: boolean;
  interval: "daily" | "weekly";
  retention: number;
  passphrase: string;
  passphrase_configured?: boolean;
  target_local: boolean;
  target_telegram: boolean;
  target_webdav: boolean;
  webdav_url: string;
  webdav_username: string;
  webdav_password: string;
  webdav_password_configured?: boolean;
  last_capacity?: BackupCapacity;
  last_run_at?: number;
  last_success_at?: number;
  next_retry_at?: number;
  last_status?: string;
  last_error?: string;
}
export interface BackupSnapshot {
  name: string;
  size: number;
  encrypted: boolean;
  created_at: number;
}
export interface NotificationLog {
  id: number;
  event_type: string;
  target_key: string;
  title: string;
  message: string;
  status: "sent" | "failed";
  error: string;
  created_at: number;
}
export interface UserActivityLog {
  uid: string;
  id: number;
  user_id: number;
  username: string;
  category: "admin" | "sub" | "system" | string;
  action: string;
  actor: string;
  client_ip: string;
  detail: string;
  user_agent?: string;
  format?: string;
  endpoint_count?: number;
  created_at: number;
}
export interface UserActivitySummary {
  all: number;
  admin: number;
  sub: number;
  system: number;
  risk: number;
  unique_actors: number;
  unique_sub_ips: number;
  buckets?: number[];
}
export interface UserActivityLogResponse {
  total: number;
  has_more: boolean;
  summary?: UserActivitySummary;
  items: UserActivityLog[];
}
export interface UserAccessLog {
  id: number;
  user_id: number;
  username: string;
  node_id: number;
  node_name: string;
  inbound_id: number;
  inbound_name: string;
  kernel_type: string;
  protocol: string;
  network: "tcp" | "udp" | string;
  source_ip: string;
  target_host: string;
  target_port: number;
  outbound: string;
  hit_count: number;
  occurred_at: number;
}
export interface AccessOutboundSummary {
  all_rows: number;
  direct_rows: number;
  unlock_rows: number;
  relay_rows: number;
  block_rows: number;
  direct_hits: number;
  unlock_hits: number;
  relay_hits: number;
  block_hits: number;
}
export interface UserAccessLogResponse {
  total_connections: number;
  tcp_connections?: number;
  unique_targets: number;
  unique_source_ips: number;
  top_target?: string;
  outbound_summary?: AccessOutboundSummary;
  has_more: boolean;
  items: UserAccessLog[];
}
export interface SubPullLog {
  id: number;
  user_id: number;
  client_ip: string;
  user_agent: string;
  format: string;
  endpoint_count: number;
  pulled_at: number;
}
export interface SubPullHistory {
  user_id: number;
  range: "24h" | "7d";
  total_pulls: number;
  unique_ips: number;
  logs: SubPullLog[];
}
export interface DashboardPullLog extends SubPullLog {
  username: string;
  unique_ips_24h?: number;
}
export interface RateSample {
  ts: number;
  up_rate: number;
  down_rate: number;
  active_connections: number;
  connections_unavailable?: boolean;
}
export interface DashboardRelay {
  id: number;
  name: string;
  mode: "client_chain" | "server_detour" | "port_forward";
  enabled: boolean;
  entry_node_id: number;
  entry_host: string;
  entry_inbound: string;
  entry_protocol: string;
  entry_enabled: boolean;
  entry_online: boolean;
  exit_type: "inbound" | "external";
  exit_node_id?: number;
  exit_host: string;
  exit_name: string;
  exit_protocol: string;
  exit_enabled: boolean;
  exit_online: boolean;
  healthy: boolean;
  issue?:
    | ""
    | "entry_offline"
    | "entry_disabled"
    | "exit_missing"
    | "exit_offline"
    | "exit_disabled";
}
export interface NodeUnlockConfig {
  name?: string;
  enabled: boolean;
  type: "" | "socks5" | "http" | "wireguard";
  mode: "all" | "rules";
  server?: string;
  port?: number;
  username?: string;
  password?: string;
  wg_private_key?: string;
  wg_peer_public_key?: string;
  wg_endpoint?: string;
  wg_local_addrs?: string[];
  wg_reserved?: number[];
  wg_mtu?: number;
  rule_presets?: string[];
  custom_domains?: string[];
}
export interface NodeRouting {
  block_cn_inbound?: boolean;
  relay_whitelist_only?: boolean;
  allowed_source_cidrs?: string[];
  block_bt: boolean;
  block_private: boolean;
  ip_strategy?: "" | "prefer_ipv4" | "prefer_ipv6" | "ipv4_only" | "ipv6_only";
  custom_dns?: string[];
  block_domains?: string[];
  unlock?: NodeUnlockConfig | null;
  extra_unlocks?: NodeUnlockConfig[];
}
export interface ExternalNodeConfig {
  uuid?: string;
  password?: string;
  transport?: string;
  ws_path?: string;
  ws_host?: string;
  grpc_service_name?: string;
  xhttp_path?: string;
  xhttp_host?: string;
  xhttp_mode?: string;
  security?: string;
  sni?: string;
  alpn?: string[];
  insecure?: boolean;
  reality_public_key?: string;
  reality_short_id?: string;
  fingerprint?: string;
  flow?: string;
  ss_method?: string;
  hy2_up_mbps?: number;
  hy2_down_mbps?: number;
  hy2_obfs_pass?: string;
  hy2_hop_ports?: string;
  hy2_hop_interval?: number;
  tuic_congestion?: string;
}
export interface ExternalAccess {
  scope: "" | "private" | "shared" | "paused";
  owner_id: number;
}
export interface ExternalNode extends ExternalAccess {
  alias?: string;
  favorite?: boolean;
  hidden?: boolean;
  region?: string;
  id: number;
  subscription_id?: number;
  name: string;
  protocol: string;
  host: string;
  port: number;
  config_json: string;
  raw_uri: string;
  tags: string[];
  enabled: boolean;
  sort_order: number;
  remark: string;
  created_at: string;
  updated_at: string;
}
export interface ExternalSubscription extends ExternalAccess {
  review_pending?: boolean;
  id: number;
  name: string;
  url: string;
  user_agent: string;
  tags: string[];
  filter_info: boolean;
  force_insecure: boolean;
  enabled: boolean;
  sync_interval_minutes: number;
  last_synced_at: number;
  node_count: number;
  last_error: string;
  upload_bytes: number;
  download_bytes: number;
  total_bytes: number;
  expire_at: number;
  created_at: string;
  updated_at: string;
}
export interface ExternalSubscriptionSyncResult {
  preview_token?: string;
  changes?: {
    blocked?: boolean;
    added: number;
    modified: number;
    unchanged: number;
    removed: string[];
    relays: string[];
  };
  subscription: ExternalSubscription;
  synced: number;
  filtered_info: number;
  errors: string[];
  sync_error?: string;
}
export interface RelayExitRef {
  exit_type: "inbound" | "external";
  exit_inbound_id?: number | null;
  exit_external_id?: number | null;
}
export interface Relay {
  forward_status?: "unavailable" | "primary" | "backup";
  skipped_incompatible?: boolean;
  id: number;
  name: string;
  mode: "client_chain" | "server_detour" | "port_forward";
  entry_inbound_id: number;
  listen_port?: number;
  exit_type: "inbound" | "external";
  exit_inbound_id: number | null;
  exit_external_id: number | null;
  backup_exits?: RelayExitRef[];
  failover_strategy?: "" | "failover" | "url_test";
  tags: string[];
  enabled: boolean;
  sort_order: number;
  remark: string;
  created_at: string;
  updated_at: string;
}
export interface RelayProbeResult {
  relay_id: number;
  ok: boolean;
  latency_ms: number;
  loss_pct: number;
  error?: string;
  target_host: string;
  target_port: number;
  checked_at: number;
}
export interface PolicyGroup {
  id: number;
  name: string;
  description: string;
  color?: string;
  traffic_limit: number;
  reset_day: number;
  max_members?: number;
  grace_days?: number;
  quota_mode?: string;
  archived?: boolean;
  revision?: number;
  policy: AccessPolicy;
  user_count?: number;
  occupied_seats?: number;
  created_at: string;
  updated_at: string;
}
export interface GroupMembership {
  pack_remaining?: number;
  id: number;
  user_id: number;
  username?: string;
  group_id: number;
  group_name?: string;
  group_color?: string;
  source: "legacy_compat" | "group" | "invite" | string;
  status: string;
  effective_status?: string;
  occupies_seat: boolean;
  hold_seat: boolean;
  priority: number;
  started_at: number;
  expire_at: number;
  grace_until: number;
  traffic_mode: string;
  quota_source: "legacy_user" | "membership" | string;
  quota_unlimited: boolean;
  traffic_limit: number;
  traffic_used: number;
  upload_used: number;
  download_used: number;
  reset_day: number;
  last_reset_at?: string | null;
  policy: AccessPolicy;
  policy_customized: boolean;
  quota_customized: boolean;
  note?: string;
  revision: number;
  left_at?: number;
  created_at: string;
  updated_at: string;
}
export interface EntitlementSource {
  membership_id: number;
  group_id: number;
  group_name?: string;
  kind: "personal" | "group" | string;
  source: string;
  status: string;
  usable: boolean;
  priority: number;
  expire_at: number;
  grace_until: number;
  quota_source: string;
  quota_unlimited: boolean;
  traffic_limit: number;
  traffic_used: number;
  upload_used: number;
  download_used: number;
  reset_day: number;
  policy: AccessPolicy;
}
export interface ResourcePreviewItem {
  type: "inbound" | "external" | "relay" | string;
  id: number;
  node_id?: number;
  node_name?: string;
  name: string;
  protocol?: string;
  sources?: string[];
  attribution_source?: string;
}
export interface DuplicateRoutePreview {
  inbound_id: number;
  node_id: number;
  node_name: string;
  inbound_name: string;
  protocol: string;
  matched_sources: string[];
  attribution_source: string;
}
export interface MembershipChangePreview {
  user_id: number;
  username: string;
  group_id?: number;
  group_name?: string;
  already_member?: boolean;
  has_personal_access: boolean;
  personal_access_action?: string;
  max_members: number;
  occupied_seats: number;
  remaining_seats: number;
  group_full: boolean;
  current_revision?: number;
  sources: EntitlementSource[];
  before_count: number;
  after_count: number;
  added_resources: ResourcePreviewItem[];
  removed_resources: ResourcePreviewItem[];
  effective_resources: ResourcePreviewItem[];
  duplicate_routes: DuplicateRoutePreview[];
  affected_node_ids: number[];
}
export interface GroupApplyPreview {
  group_id: number;
  group_name: string;
  scope: "all" | "inherited" | string;
  include_quota: boolean;
  total_members: number;
  affected_members: number;
  skipped_overrides: number;
  member_diffs: {
    membership_id: number;
    user_id: number;
    username: string;
    policy_customized: boolean;
    quota_customized: boolean;
    will_update_policy: boolean;
    will_update_quota: boolean;
    before_count: number;
    after_count: number;
  }[];
  sample_managed_count: number;
  sample_external_count: number;
  sample_relay_count: number;
}
export interface PolicyGroupAccessPreview {
  group_id: number;
  group_name: string;
  managed_count: number;
  external_count: number;
  relay_count: number;
  total_count: number;
  resources: ResourcePreviewItem[];
}
export interface OnlineIPEntry {
  key: string;
  raw_ip: string;
  node_id: number;
  node_name: string;
  last_seen: number;
}
export interface UserOnlineIPsResponse {
  user_id: number;
  username: string;
  max_online_ips: number;
  ip_burst_action: string;
  suspended_until: number;
  online_ips: OnlineIPEntry[];
  window_seconds: number;
}
export interface Node {
  provider?: string;
  country?: string;
  city?: string;
  datacenter?: string;
  plan?: string;
  upload_mbps?: number;
  download_mbps?: number;
  access_logs?: Record<
    string,
    { queued: number; dropped: number; delivery_errors?: number }
  >;
  traffic_outbox?: {
    queued_batches?: number;
    pending_samples?: number;
    persist_failures?: number;
    last_persist_error?: "full" | "readonly" | "busy" | "io" | "write";
    dropped_samples?: number;
    dropped_upload?: number;
    dropped_download?: number;
    last_dropped_at?: number;
    overflow_batches?: number;
    overflow_upload?: number;
    overflow_download?: number;
    last_overflow_at?: number;
  };
  sync_results?: Record<
    string,
    {
      attempted_at: number;
      pending?: boolean;
      error?:
        | "render"
        | "delivery"
        | "ack"
        | "timeout"
        | "rejected"
        | "size"
        | "persist";
      retry_at?: number;
    }
  >;
  node_role?: NodeRole;
  access_mode?: AccessMode;
  monitor_only?: boolean;
  active_enrollment_id?: number;
  pending_action?: "delete" | "disable";
  routing?: NodeRouting | null;
  ddns?: NodeDDNSConfig | null;
  unlock_probe?: NodeUnlockProbe | null;
  maintenance?: MaintenanceWindow | null;
  active_task?: NodeTaskSummary | null;
  lifecycle?: HostLifecycleSummary | null;
  deployment_summary?: NodeDeploymentSummary | null;
  initialization?: NodeInitialization | null;
  id: number;
  name: string;
  host: string;
  tags: string[];
  token: string;
  enabled: boolean;
  traffic_limit: number;
  traffic_used: number;
  upload_used: number;
  download_used: number;
  traffic_multiplier: number;
  reset_day: number;
  expire_at: string | null;
  remark: string;
  os: string;
  arch: string;
  supports_link_test?: boolean;
  legacy_host_service?: boolean;
  tcp_algorithm?: string;
  tcp_sampled_at?: number;
  agent_version: string;
  last_seen_at: string | null;
  created_at: string;
  updated_at: string;
  online: boolean;
  cpu_percent: number;
  mem_used: number;
  mem_total: number;
  disk_used: number;
  disk_total: number;
  latency_targets: NodeLatencyTargets | null;
  latency?: NodeLatency;
  route?: NodeRoute;
  up_rate: number;
  down_rate: number;
  active_connections: number;
  connections_unavailable?: boolean;
  inbound_count: number;
  uptime_sec: number;
  kernels: NodeKernel[];
}
export interface Dashboard {
  recent_pulls: DashboardPullLog[];
  recent_notifications?: NotificationLog[];
  relays?: DashboardRelay[];
  rate_series?: RateSample[];
  nodes_total: number;
  nodes_online: number;
  nodes_expiring: number;
  inbounds_total: number;
  inbounds_enabled: number;
  external_nodes_total?: number;
  external_nodes_enabled?: number;
  relays_total?: number;
  relays_enabled?: number;
  relays_broken?: number;
  users_total: number;
  users_active: number;
  active_riders?: number;
  occupied_seats?: number;
  groups_total?: number;
  users_expiring: number;
  users_expiring_14d?: number;
  users_exhausted?: number;
  pulls_24h?: number;
  pull_ips_24h?: number;
  certs_total: number;
  certs_expiring: number;
  certs_expiring_14d?: number;
  certs_failed?: number;
  total_upload: number;
  total_download: number;
  total_up_rate: number;
  total_down_rate: number;
  active_connections: number;
  connections_unavailable?: boolean;
  nodes: Node[];
  top_users: User[];
  alert_users?: DashboardAlertUser[];
  alert_certs?: DashboardAlertCert[];
}
export interface HostLifecycleSummary {
  state:
    | "disabling"
    | "deleting"
    | "disabled"
    | "pending_deploy"
    | "deploying"
    | "offline"
    | "connected"
    | "pending_config"
    | "initializing"
    | "running"
    | "error"
    | string;
  deploy_state?: string;
  has_connected: boolean;
  monitor_only?: boolean;
  needs_deploy?: boolean;
  init_status?: string;
  pending_inbounds?: number;
  failed_inbounds?: number;
}
export interface NodeDeploymentSummary {
  enrollment_id?: number;
  status?: string;
  deploy_method?: string;
  agent_ready?: boolean;
  current_step?: string;
  error_code?: string;
  updated_at?: number;
}
export interface NodeInitializationSpec {
  mode: "agent_only" | "kernels" | "blueprint" | "template" | "clone" | string;
  kernels?: string[];
  kernel_versions?: Record<string, string>;
  blueprint_id?: string;
  blueprint_options?: Record<string, unknown>;
  template_id?: number;
  source_node_id?: number;
  source_revision?: string;
  selected_items?: string[];
  conflict_mode?: "fail" | "skip" | string;
  target_agent_version?: string;
  auto_start?: boolean;
}
export interface NodeInitProgress {
  current_stage?: string;
  installed_kernels?: Record<string, string>;
  failed_kernels?: Record<string, string>;
  created_inbound_ids?: number[];
  missing_fields?: string[];
  task_ids?: number[];
  deployment_id?: number;
  applied_routing?: boolean;
  applied_latency?: boolean;
  notes?: string[];
}
export interface NodeInitialization {
  id: number;
  node_id: number;
  version: number;
  mode: string;
  status: string;
  enrollment_id?: number;
  execution_id?: string;
  session_id?: string;
  spec: NodeInitializationSpec;
  progress: NodeInitProgress;
  failed_stage?: string;
  last_error?: string;
  created_at: number;
  updated_at: number;
}
export interface HostTemplateProfile {
  node_role?: NodeRole;
  access_mode?: AccessMode;
  monitor_only?: boolean;
  tags?: string[];
  traffic_limit?: number;
  traffic_multiplier?: number;
  reset_day?: number;
  provider?: string;
  country?: string;
  city?: string;
  datacenter?: string;
  plan?: string;
  upload_mbps?: number;
  download_mbps?: number;
  initialization?: NodeInitializationSpec | null;
}
export interface HostTemplateSummary {
  inbound_count: number;
  required_kernels: string[];
  requires_cert: boolean;
  has_routing: boolean;
  has_latency_targets: boolean;
  has_profile: boolean;
  protocols?: string[];
}
export interface HostTemplate {
  id: number;
  name: string;
  description?: string;
  source_node_id?: number;
  schema_version?: number;
  revision?: string;
  profile_json?: string;
  routing_json?: string;
  inbounds_json?: string;
  latency_targets_json?: string;
  summary?: HostTemplateSummary;
  created_at: string;
  updated_at: string;
}
export interface DuplicateNodeRef {
  id: number;
  name: string;
  host: string;
  match_by: "name" | "host" | "both" | string;
}
export interface InboundPreviewIssue {
  field?: string;
  code: string;
  message: string;
  suggested_port?: number;
  conflict_owner?: string;
}
export interface NodePreviewItem {
  kind: string;
  name: string;
  kernel_type?: string;
  protocol?: string;
  port?: number;
  action: string;
  reason?: string;
}
export interface NodePreviewResponse {
  valid: boolean;
  normalized_host: string;
  extracted_host?: string;
  normalized_tags: string[];
  duplicates?: DuplicateNodeRef[];
  source_revision?: string;
  required_kernels?: string[];
  matched_policies?: string[];
  relay_impact?: string[];
  missing_items?: string[];
  conflicts?: string[];
  warnings?: string[];
  errors?: InboundPreviewIssue[];
  items?: NodePreviewItem[];
  suggested_profile?: HostTemplateProfile | null;
}
export interface DetectedAddressResult {
  node_id: number;
  ipv4?: string;
  ipv6?: string;
  source?: string;
  detected_at: number;
  egress_ipv4?: EgressIPInfo | null;
  egress_ipv6?: EgressIPInfo | null;
  current_host?: string;
  ddns_enabled?: boolean;
  error?: string;
}
export interface InstallEvent {
  id: number;
  enrollment_id: number;
  node_id: number;
  seq: number;
  stage: string;
  result: string;
  error_code?: string;
  duration_ms?: number;
  detail?: string;
  created_at: number;
}
export interface CachedAssetInfo {
  component: string;
  version: string;
  os: string;
  arch: string;
  filename: string;
  sha256: string;
  size: number;
  verified_at: number;
  source?: string;
}
export interface InboundPreviewItem {
  key?: string;
  name: string;
  node_id?: number;
  node_name?: string;
  kernel_type: string;
  protocol: string;
  transport?: string;
  security?: string;
  listen?: string;
  port: number;
  suggested_port?: number;
  networks?: string[];
  connect_host?: string;
  connect_port?: number;
  action: string;
  cert_status?: string;
  cert_id?: number | null;
  cert_name?: string;
  cert_not_after?: number;
  kernel_installed?: boolean;
  kernel_running?: boolean;
  kernel_version?: string;
  authorized_users?: number;
  access_scope?: string;
  effective_sni?: string;
  reason?: string;
}
export interface InboundPreviewResponse {
  valid: boolean;
  revision: string;
  node_id: number;
  node_name?: string;
  node_online: boolean;
  node_enabled: boolean;
  monitor_only?: boolean;
  recommended_action: string;
  required_kernels?: string[];
  missing_kernels?: string[];
  items?: InboundPreviewItem[];
  warnings?: InboundPreviewIssue[];
  errors?: InboundPreviewIssue[];
}
export interface InboundDeploymentItem {
  id: number;
  deployment_id: number;
  node_id: number;
  inbound_id?: number;
  item_key?: string;
  name: string;
  kernel_type: string;
  protocol: string;
  port: number;
  status: string;
  publish_status?: string;
  expected_hash?: string;
  reason?: string;
  error?: string;
  updated_at: number;
}
export interface InboundDeployment {
  id: number;
  node_id: number;
  node_name?: string;
  kind: string;
  blueprint_id?: string;
  status: string;
  execution_id?: string;
  task_id?: number;
  deployed_count?: number;
  waiting_count?: number;
  skipped_count?: number;
  failed_count?: number;
  last_error?: string;
  created_at: number;
  updated_at: number;
  items?: InboundDeploymentItem[];
}
export interface AgentEnrollment {
  id: number;
  node_id: number;
  deploy_method: string;
  status: string;
  expires_at: number;
  copied_at?: number;
  consumed_at?: number;
  verified_at?: number;
  heartbeat_at?: number;
  ready_at?: number;
  session_id?: string;
  session_before?: string;
  agent_version?: string;
  target_version?: string;
  error_code?: string;
  last_error?: string;
  created_at: string;
  enroll_code?: string;
  install?: Install;
}
export interface DeploymentStep {
  key: string;
  status: "pending" | "active" | "done" | "error" | string;
  at?: number;
  detail?: string;
}
export interface DeploymentStatus {
  node_id: number;
  online: boolean;
  session_id?: string;
  connected_at?: number;
  hello_at?: number;
  last_heartbeat_at?: number;
  heartbeat_count: number;
  agent_version?: string;
  os?: string;
  arch?: string;
  ready_for_kernels: boolean;
  enrollment_confirmed?: boolean;
  agent_ready?: boolean;
  current_step?: string;
  error_code?: string;
  tracked_enrollment_id?: number;
  superseded?: boolean;
  wait_seconds: number;
  slow_warning: boolean;
  deploy_method: string;
  troubleshooting?: string[];
  latest_enrollment?: AgentEnrollment | null;
  steps: DeploymentStep[];
  install_events?: InstallEvent[];
  initialization?: NodeInitialization | null;
  actions?: string[];
}
export interface MaintenanceWindow {
  id: number;
  node_id: number;
  node_name?: string;
  reason: string;
  starts_at: number;
  ends_at: number;
  pause_alerts: boolean;
  pause_probes: boolean;
  exclude_from_sub: boolean;
  status: "scheduled" | "active" | "ended" | string;
  affected_groups: string[];
  affected_user_count: number;
  ended_at?: number;
  created_by?: string;
  created_at: string;
  updated_at: string;
}
export interface MaintenanceImpactPreview {
  node_id: number;
  node_name: string;
  affected_groups: string[];
  affected_user_ids: number[];
  affected_user_count: number;
}
export interface ImportedInboundCandidate {
  name: string;
  kernel_type: string;
  protocol: string;
  listen: string;
  port: number;
  config_json: string;
  conflict?: string;
}
export interface ConfigImportPreview {
  kernel_type: string;
  supported: ImportedInboundCandidate[];
  conflicts: ImportedInboundCandidate[];
  ignored: string[];
  total_found: number;
}
export interface NodeTaskSummary {
  task_id: number;
  task_type: string;
  status: string;
  target_version?: string;
  error?: string;
  updated_at: number;
}
export interface TaskItem {
  id: number;
  task_id: number;
  node_id: number;
  node_name: string;
  status: string;
  attempt: number;
  execution_id: string;
  session_id_before?: string;
  session_id_after?: string;
  from_version?: string;
  target_version?: string;
  actual_version?: string;
  error?: string;
  detail?: string;
  started_at?: number;
  updated_at: number;
  finished_at?: number;
}
export interface BackgroundTask {
  id: number;
  type: string;
  status: string;
  initiator: string;
  idempotency_key?: string;
  target_version?: string;
  kernel_type?: string;
  total_items: number;
  completed_items: number;
  failed_items: number;
  pending_verify_items: number;
  skipped_items: number;
  cancelled_items: number;
  created_at: string;
  updated_at: string;
  finished_at?: string | null;
  items?: TaskItem[];
}
export interface AutoUpdatePolicy {
  enabled: boolean;
  channel: "stable" | "pinned";
  target_version?: string;
  window_start?: string;
  window_end?: string;
  timezone?: string;
  target_tags: string[];
  canary_count: number;
  concurrency: number;
  pause_on_failure: boolean;
  paused_reason?: string;
  last_run_at?: number;
}
export interface NodeMetricSample {
  ts: number;
  online: boolean;
  cpu_percent: number;
  mem_pct: number;
  disk_pct: number;
  up_rate: number;
  down_rate: number;
  active_connections: number;
  kernel_restarts: number;
}
export interface NodeSLASummary {
  has_data: boolean;
  raw_uptime_pct: number;
  adjusted_uptime_pct: number;
  coverage_pct: number;
  observed_sec: number;
  online_sec: number;
  maintenance_sec: number;
}
export interface NodeMetricsReport {
  node_id: number;
  range: "1h" | "24h" | "7d" | "30d" | string;
  granularity: string;
  samples: NodeMetricSample[];
  avg_cpu: number;
  peak_cpu: number;
  avg_mem: number;
  peak_mem: number;
  peak_up_rate: number;
  peak_down_rate: number;
  kernel_restarts: number;
  sla: NodeSLASummary;
}
export interface NodeEvent {
  id: number;
  node_id: number;
  type: string;
  severity: "info" | "warning" | "critical" | string;
  summary: string;
  detail?: string;
  created_at: number;
}
export interface ConfigRevision {
  id: number;
  object_type: string;
  object_id: number;
  revision: number;
  actor: string;
  source: string;
  summary: string;
  snapshot_json: string;
  affected_summary?: string;
  created_at: string;
}
export interface RevisionDiffEntry {
  field: string;
  before: string;
  after: string;
}
export interface RevisionRestorePreview {
  revision_id: number;
  object_type: string;
  object_id: number;
  target_revision: number;
  current_revision: number;
  valid: boolean;
  warnings?: string[];
  errors?: string[];
  diff: RevisionDiffEntry[];
}
export interface DashboardAlertUser {
  id: number;
  username: string;
  enabled: boolean;
  expire_at: number;
  traffic_limit: number;
  traffic_used: number;
}
export interface DashboardAlertCert {
  id: number;
  name: string;
  domain: string;
  not_after: number;
  last_error: string;
}
export interface Admin {
  id: number;
  username: string;
  totp_enabled?: boolean;
  recovery_codes_remaining?: number;
  session_version?: number;
  created_at: string;
}
export interface AuditLog {
  id: number;
  actor: string;
  action: string;
  target: string;
  client_ip: string;
  user_agent: string;
  status: "ok" | "failed" | string;
  detail: string;
  created_at: number;
}
export interface InboundBlueprintItem {
  key: string;
  name_suffix: string;
  kernel_type: string;
  protocol: string;
  transport: string;
  security: string;
  preferred_port: number;
  requires_cert: boolean;
  supports_hop?: boolean;
}
export interface InboundBlueprint {
  id: string;
  name: string;
  description: string;
  requires_cert: boolean;
  items: InboundBlueprintItem[];
}
export interface FleetOpResult {
  node_id: number;
  node_name: string;
  kernel_type?: string;
  status: "ok" | "skipped" | "failed" | "partial";
  message?: string;
  version?: string;
}
export interface Settings {
  backup_passphrase_base64?: boolean;
  telegram: TelegramConfig;
  webhook?: WebhookConfig;
  bark?: BarkConfig;
  backup_schedule?: BackupScheduleConfig;
  hub_public_url: string;
  sub_path: string;
  sub_auto_region_groups?: boolean;
  unlock_probe_schedule_hours?: number;
  portal_announcement?: string;
  portal_allow_token_reset?: boolean;
  feature_tg_rider_bind?: boolean;
  feature_portal?: boolean;
  github_proxy: string;
  default_theme: string;
  traffic_retention_days: number;
  latency_targets: LatencyTarget[];
  version: string;
}
export interface Install {
  hub_url: string;
  node_token: string;
  systemd_cmd: string;
  plain_docker_cmd?: string;
  docker_managed_cmd?: string;
  docker_run_cmd: string;
  binary_cmd: string;
  docker_compose: string;
  target_version?: string;
  asset_source?: string;
}
export function safeReturnPath(raw?: string | null): string {
  if (
    !raw?.startsWith("/") ||
    raw.startsWith("//") ||
    raw.includes("\\") ||
    raw.trim() !== raw
  )
    return "/";
  if (Array.from(raw).some((char) => char.charCodeAt(0) < 32)) return "/";
  try {
    const { pathname } = new URL(raw, location.origin);
    const decoded = decodeURIComponent(pathname);
    if (
      decoded.startsWith("//") ||
      decoded.includes("\\") ||
      /^\/login\/*$/i.test(decoded)
    )
      return "/";
    return raw;
  } catch {
    return "/";
  }
}

export function logout(preserveReturn = false) {
  localStorage.removeItem("token");
  client.clear();
  const next = safeReturnPath(
    (location.pathname.slice(appBase.length) || "/") +
      location.search +
      location.hash,
  );
  location.replace(
    appPath(
      preserveReturn && next !== "/"
        ? `/login?next=${encodeURIComponent(next)}`
        : "/login",
    ),
  );
}
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly code?: string,
  ) {
    super(message);
  }
}
export function createIdempotencyKey(): string {
  if (
    typeof crypto !== "undefined" &&
    typeof crypto.randomUUID === "function"
  ) {
    return crypto.randomUUID();
  }
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}
async function authenticatedFetch(path: string, init?: RequestInit) {
  const token = localStorage.getItem("token");
  const headers = new Headers(init?.headers);
  if (token) headers.set("Authorization", `Bearer ${token}`);
  const res = await fetch(appPath(`/api/${path}`), { ...init, headers });
  if (res.status === 401 && token === localStorage.getItem("token")) {
    localStorage.removeItem("token");
    if (location.pathname !== appPath("/login")) logout(true);
  }
  if (!res.ok) {
    const err = await res.json().catch(() => ({}));
    throw new ApiError(res.status, err.error || i18n.t("failed"), err.code);
  }
  return res;
}
export interface ApiRequestOptions {
  headers?: Record<string, string>;
  idempotencyKey?: string;
}
export async function api<T>(
  path: string,
  method = "GET",
  body?: unknown,
  options?: ApiRequestOptions,
): Promise<T> {
  const headers: Record<string, string> = { ...(options?.headers ?? {}) };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (options?.idempotencyKey) {
    headers["Idempotency-Key"] = options.idempotencyKey;
  }
  const res = await authenticatedFetch(path, {
    method,
    headers: Object.keys(headers).length ? headers : undefined,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  });
  return res.json();
}
function backupHeaders(
  passphrase?: string,
  supportsBase64?: boolean,
): Record<string, string> {
  const value = passphrase?.trim();
  if (!value) return {};
  if (!supportsBase64) {
    if (/[^\x20-\x7e]/.test(value))
      throw new Error(i18n.t("backupSettings.upgradeRequired"));
    return { "X-Backup-Passphrase": value };
  }
  const bytes = new TextEncoder().encode(value);
  return {
    "X-Backup-Passphrase-Base64": btoa(
      Array.from(bytes, (b) => String.fromCharCode(b)).join(""),
    ),
  };
}
export async function downloadBackup(
  passphrase?: string,
  supportsBase64?: boolean,
): Promise<BackupCapacity> {
  const headers = backupHeaders(passphrase, supportsBase64);
  const encrypted = Boolean(passphrase?.trim());
  const res = await authenticatedFetch(
    encrypted ? "backup/export?encrypted=1" : "backup/export",
    { headers },
  );
  const disposition = res.headers.get("Content-Disposition") ?? "";
  const filename = /filename\s*=\s*(?:"([^"]+)"|([^;\s]+))/i.exec(disposition);
  if (
    encrypted &&
    (supportsBase64
      ? res.headers.get("X-Backup-Encrypted") !== "1"
      : !disposition.includes(".enc.json"))
  )
    throw new Error(i18n.t("backupSettings.encryptionFailed"));
  const link = document.createElement("a");
  link.download = filename?.[1] ?? filename?.[2] ?? "orbishub-backup.json";
  link.href = URL.createObjectURL(await res.blob());
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  return {
    json_bytes: Number(res.headers.get("X-Backup-JSON-Bytes")),
    largest_table: res.headers.get("X-Backup-Largest-Table") ?? undefined,
    largest_table_bytes: Number(
      res.headers.get("X-Backup-Largest-Table-Bytes"),
    ),
  };
}
export async function downloadBackupSnapshot(name: string) {
  const res = await authenticatedFetch(
    `backup/snapshots/${encodeURIComponent(name)}`,
  );
  const link = document.createElement("a");
  link.download = name;
  link.href = URL.createObjectURL(await res.blob());
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}
export async function downloadAuditLogs(params: URLSearchParams) {
  const format = params.get("format") === "json" ? "json" : "csv";
  const res = await authenticatedFetch(
    `audit-logs/export?${params.toString()}`,
  );
  const disposition = res.headers.get("Content-Disposition") ?? "";
  const filename = /filename\s*=\s*(?:"([^"]+)"|([^;\s]+))/i.exec(disposition);
  const link = document.createElement("a");
  link.download =
    filename?.[1] ?? filename?.[2] ?? `orbishub-audit-logs.${format}`;
  link.href = URL.createObjectURL(await res.blob());
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  const count = res.headers.get("X-Export-Count");
  return count === null ? null : Number(count);
}
export async function downloadUserLogs(
  kind: "activity" | "access",
  params: URLSearchParams,
) {
  const format = params.get("format") === "json" ? "json" : "csv";
  const res = await authenticatedFetch(
    `users/logs/${kind}/export?${params.toString()}`,
  );
  const disposition = res.headers.get("Content-Disposition") ?? "";
  const filename = /filename\s*=\s*(?:"([^"]+)"|([^;\s]+))/i.exec(disposition);
  const link = document.createElement("a");
  link.download =
    filename?.[1] ?? filename?.[2] ?? `orbishub-user-${kind}.${format}`;
  link.href = URL.createObjectURL(await res.blob());
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  const count = res.headers.get("X-Export-Count");
  return count === null ? null : Number(count);
}
export async function restoreBackup(
  file: File,
  passphrase?: string,
  supportsBase64?: boolean,
  preview = false,
): Promise<{
  hub_public_url?: string;
  app_version?: string;
  exported_at?: string;
  counts: Record<string, number>;
  missing?: string[];
  overwritten?: Record<string, number>;
}> {
  // Preserve the original bytes for 64-bit counters and IDs.
  const res = await authenticatedFetch(
    preview ? "backup/restore?preview=1" : "backup/restore",
    {
      method: "POST",
      headers: {
        "Content-Type": "application/json",
        ...backupHeaders(passphrase, supportsBase64),
      },
      body: file,
    },
  );
  return res.json();
}
export interface ResourceOptions {
  refetchInterval?: number;
  staleTime?: number;
  enabled?: boolean;
}
function defaultStaleTime(path: string): number | undefined {
  if (path === "kernels") return Number.POSITIVE_INFINITY;
  if (path === "settings" || path === "auth/me") return 60_000;
  return undefined;
}
export function useResource<T>(
  path: string,
  intervalOrOptions?: number | ResourceOptions,
) {
  const opts: ResourceOptions =
    typeof intervalOrOptions === "number"
      ? { refetchInterval: intervalOrOptions }
      : (intervalOrOptions ?? {});
  return useQuery({
    queryKey: [path],
    queryFn: () => api<T>(path),
    refetchInterval: opts.refetchInterval,
    staleTime: opts.staleTime ?? defaultStaleTime(path),
    enabled: opts.enabled,
  });
}
const byteFormatters = new Map<string, Intl.NumberFormat>();
function getByteFormatter(lang: string) {
  const key = lang || "en-US";
  let fmt = byteFormatters.get(key);
  if (!fmt) {
    fmt = new Intl.NumberFormat(key, { maximumFractionDigits: 1 });
    byteFormatters.set(key, fmt);
  }
  return fmt;
}
export function bytes(n: number) {
  const units = ["B", "KB", "MB", "GB", "TB", "PB"];
  const i = Math.min(
    units.length - 1,
    Math.max(0, Math.floor(Math.log(Math.max(1, n)) / Math.log(1024))),
  );
  return `${getByteFormatter(i18n.language).format(n / 1024 ** i)} ${units[i]}`;
}
export interface Certificate {
  id: number;
  name: string;
  domain: string;
  san_domains: string[];
  provider: "acme" | "self_signed" | "manual";
  acme_challenge: string;
  dns_provider?: string;
  auto_renew: boolean;
  not_before?: number;
  not_after: number;
  status?:
    | "valid"
    | "expiring"
    | "expired"
    | "not_yet_valid"
    | "invalid"
    | "missing"
    | string;
  last_error: string;
  in_use_count: number;
  last_renewal_attempt_at: number;
  last_renewal_success_at: number;
  next_renewal_at: number;
  renewal_failures: number;
  last_sync_at: number;
  sync_status:
    | "unknown"
    | "not_required"
    | "pending"
    | "applied"
    | "partial"
    | "failed"
    | string;
  sync_error?: string;
  references?: CertificateReference[];
  created_at: string;
  updated_at: string;
}
export interface CertificateReference {
  kind: "inbound" | "ddns";
  id: number;
  node_id: number;
  node_name: string;
  name: string;
  enabled: boolean;
  sync_status?: string;
}
export interface TrafficPoint {
  hour: number;
  upload: number;
  download: number;
}
export interface NodeTraffic {
  node_id: number;
  node_name: string;
  upload: number;
  download: number;
}
export interface UserTraffic {
  user_id: number;
  username: string;
  upload: number;
  download: number;
}
export interface TrafficSummary {
  window_start?: number;
  window_end?: number;
  range: "24h" | "7d" | "30d" | "all";
  total_upload: number;
  total_download: number;
  prev_upload?: number;
  prev_download?: number;
  series: TrafficPoint[];
  by_node: NodeTraffic[];
  by_user: UserTraffic[];
  by_protocol: {
    protocol: string;
    kernel_type: string;
    upload: number;
    download: number;
  }[];
}
export interface AccessPolicy {
  mode: "all" | "filtered";
  node_ids: number[];
  inbound_ids: number[];
  require_node_id?: boolean;
  require_inbound_id?: boolean;
  deny_nodes?: number[];
  deny_inbounds?: number[];
  global_deny_nodes?: number[];
  global_deny_inbounds?: number[];
  tags: string[];
  protocols: string[];
  external_mode?: "" | "none" | "all" | "subscriptions" | "nodes";
  external_sub_ids?: number[];
  external_node_ids?: number[];
  shared_external_ids?: number[];
  shared_relay_ids?: number[];
  deny_external_subs?: number[];
  relay_ids?: number[];
  deny_relays?: number[];
  require_relay_id?: boolean;
  max_online_ips?: number;
  ip_burst_action?: "" | "alert_only" | "temp_suspend";
  ip_burst_minutes?: number;
  template_ids?: Partial<Record<StructuredSubFormat, number>>;
}
interface Quota {
  traffic_limit: number;
  traffic_used: number;
  upload_used: number;
  download_used: number;
  reset_day: number;
  expire_at: number;
}
export interface UserNodeQuota {
  id: number;
  user_id: number;
  username?: string;
  node_id: number;
  node_name?: string;
  node_reset_day?: number;
  enabled: boolean;
  traffic_limit: number;
  traffic_used: number;
  upload_used: number;
  download_used: number;
  reset_day: number;
  effective_reset_day?: number;
  last_reset_at?: string | null;
  expire_at: number;
  effective_status?: PublicSubInfo["status"] | string;
  remark?: string;
  created_at: string;
  updated_at: string;
}

export interface User extends Quota {
  last_pull_ua?: string;
  last_pull_format?: string;
  last_pull_at?: number | string | null;
  pull_count_24h: number;
  unique_ips_24h: number;
  online_ips?: number;
  suspended_until?: number;
  policy_group_id?: number | null;
  personal_access_disabled?: boolean;
  memberships?: GroupMembership[];
  node_quotas?: UserNodeQuota[];
  effective_status?: PublicSubInfo["status"];
  next_expire_at?: number;
  attention_group_count?: number;
  id: number;
  username: string;
  sub_token: string;
  uuid: string;
  password: string;
  enabled: boolean;
  policy: AccessPolicy;
  remark: string;
  created_at: string;
  updated_at: string;
}
export interface SubTemplate {
  id: number;
  name: string;
  format: StructuredSubFormat;
  content: string;
  is_default: boolean;
  in_use_count: number;
  revision?: number;
  rules_json?: string;
  created_at: string;
  updated_at: string;
}
export type NodeRole = "" | "direct" | "relay" | "residential";
export type AccessMode = "" | "direct" | "byo_relay" | "managed_relay_only";
export type StructuredSubFormat =
  | "mihomo"
  | "singbox"
  | "egern"
  | "surge"
  | "loon";
export interface PublicEndpoint {
  node_role: NodeRole;
  access_mode: AccessMode;
  relay_required: boolean;
  block_cn_inbound: boolean;
  snippets?: Partial<Record<StructuredSubFormat, string>>;
  source?: string;
  subscription_name?: string;
  dialer_proxy?: string;
  name: string;
  node_name?: string;
  traffic_multiplier?: number;
  tags: string[];
  kernel_type?: string;
  protocol: string;
  transport: string;
  security: string;
  online: boolean | null;
  uri: string;
}
export interface PortalDailyTraffic {
  day: string;
  upload: number;
  download: number;
}
export interface PortalNodeQuota {
  node_name: string;
  online: boolean;
  status: PublicSubInfo["status"] | string;
  traffic_limit: number;
  traffic_used: number;
  upload_used: number;
  download_used: number;
  traffic_multiplier?: number;
  reset_day: number;
  expire_at: number;
}
export interface PortalNodeUsageItem {
  node_name: string;
  online: boolean;
  traffic_multiplier?: number;
  upload_used: number;
  download_used: number;
  traffic_used: number;
}
export interface PortalNodeUsage {
  window_start: number;
  is_partial_window: boolean;
  retention_days: number;
  items: PortalNodeUsageItem[];
}
export interface PublicSubInfo extends Quota {
  username: string;
  status: "active" | "disabled" | "suspended" | "expired" | "exhausted";
  suspended_until?: number;
  next_expire_at?: number;
  personal_access_enabled?: boolean;
  memberships?: {
    id: number;
    group_id: number;
    group_name: string;
    group_color?: string;
    status: string;
    quota_unlimited: boolean;
    traffic_limit: number;
    traffic_used: number;
    upload_used: number;
    download_used: number;
    reset_day: number;
    expire_at: number;
    grace_until: number;
  }[];
  node_quotas?: PortalNodeQuota[];
  node_usage?: PortalNodeUsage;
  announcement?: string;
  allow_token_reset?: boolean;
  tg_bind_enabled?: boolean;
  tg_bot_ready?: boolean;
  tg_binding?: {
    external_handle: string;
    notify_expiry: boolean;
    notify_quota: boolean;
    notify_maintenance: boolean;
    created_at: number;
  } | null;
  daily_traffic?: PortalDailyTraffic[];
  sub_url: string;
  urls: Record<"auto" | StructuredSubFormat | "uri" | "base64", string>;
  endpoints: PublicEndpoint[];
}
export interface RealitySNICandidate {
  domain: string;
  label_zh?: string;
  label_en?: string;
  group: "regional" | "global" | "custom";
  probed: boolean;
  ok: boolean;
  clean: boolean;
  rtt_ms: number;
  tls_version?: string;
  alpn?: string;
  http_status?: number;
  is_cloudflare?: boolean;
  is_redirect?: boolean;
  warnings?: string[];
  error?: string;
}
export interface RealitySNIProbeResponse {
  node_id: number;
  probed: boolean;
  source: "agent" | "preset";
  fallback_reason?: "offline" | "agent_outdated";
  country?: string;
  region?: string;
  probed_at?: number;
  recommended?: string;
  candidates: RealitySNICandidate[];
}
export interface RealityCheckItem {
  status: "pass" | "warn" | "fail" | "skipped";
  detail?: string;
  ip?: string;
  reachable?: number;
  total?: number;
}
export interface RealitySNIVerifyResponse {
  domain: string;
  source: "agent" | "hub";
  overall: "pass" | "warn" | "fail";
  rtt_ms: number;
  tls_version?: string;
  alpn?: string;
  http_status?: number;
  is_redirect?: boolean;
  resolved_ip?: string;
  checks: {
    tls13_h2: RealityCheckItem;
    non_cf: RealityCheckItem;
    no_cn_cdn: RealityCheckItem;
    cn_reachable: RealityCheckItem;
  };
  error?: string;
}
