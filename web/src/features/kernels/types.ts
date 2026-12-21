export interface TransportCap {
  type: string;
  securities: string[];
}
export interface ProtocolCap {
  protocol: string;
  multi_user: boolean;
  multi_user_methods?: string[];
  networks: string[];
  transports: TransportCap[];
}
export interface KernelCapabilities {
  type: string;
  name: string;
  release_repo: string;
  protocols: ProtocolCap[];
}
export interface Inbound {
  restricted_relay_id?: number;
  restricted_unavailable?: boolean;
  id: number;
  node_id: number;
  kernel_type: string;
  name: string;
  protocol: string;
  listen: string;
  port: number;
  share_host: string;
  share_port: number;
  cert_id: number | null;
  config_json: string;
  enabled: boolean;
  sort_order: number;
  publish_status?:
    | "pending"
    | "syncing"
    | "published"
    | "failed"
    | "unverified"
    | string;
  isolated?: boolean;
  deployment_id?: number;
  deploy_error?: string;
  created_at: string;
  updated_at: string;
}
export interface InboundConfig {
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
  reality_dest?: string;
  reality_server_names?: string[];
  reality_private_key?: string;
  reality_public_key?: string;
  reality_short_ids?: string[];
  fingerprint?: string;
  flow?: string;
  ss_method?: string;
  server_password?: string;
  default_uuid?: string;
  hy2_up_mbps?: number;
  hy2_down_mbps?: number;
  hy2_obfs_pass?: string;
  hy2_hop_ports?: string;
  hy2_hop_interval?: number;
  tuic_congestion?: string;
  padding_scheme?: string[];
  sniff?: boolean;
  extra_json?: Record<string, unknown> | string;
}
export function readConfig(raw: string): InboundConfig {
  const data = JSON.parse(raw || "{}");
  if (!data || typeof data !== "object" || Array.isArray(data))
    throw new TypeError();
  return data;
}
export function displayJSON(raw: string) {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2);
  } catch {
    return raw;
  }
}
