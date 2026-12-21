import type { TFunction } from "i18next";
import type {
  DashboardAlertCert,
  DashboardAlertUser,
  DashboardRelay,
  Node,
  TrafficSummary,
} from "../../api";

const day = 86400000;

export function dueDays(stamp: number, now = Date.now()) {
  if (!Number.isFinite(stamp) || stamp <= 0 || stamp > now + 14 * day)
    return null;
  return Math.ceil((stamp - now) / day);
}

export function kernelIssues(node: Node) {
  return (node.kernels ?? []).filter((kernel) => kernel.last_error?.trim());
}

export function kernelTotals(nodes: Node[], types?: ReadonlySet<string>) {
  let running = 0;
  let installed = 0;
  for (const node of nodes) {
    for (const kernel of node.kernels ?? []) {
      if (types && !types.has(kernel.kernel_type)) continue;
      if (kernel.installed || kernel.running) installed++;
      if (node.online && kernel.running) running++;
    }
  }
  return { running, installed };
}

export function clusterQuotaPool(nodes: Node[]) {
  let used = 0;
  let limit = 0;
  let totalUsed = 0;
  let cappedCount = 0;
  for (const node of nodes) {
    if (!node.enabled) continue;
    totalUsed += node.traffic_used ?? 0;
    if (node.traffic_limit > 0) {
      cappedCount++;
      used += node.traffic_used ?? 0;
      limit += node.traffic_limit;
    }
  }
  return { used, limit, totalUsed, cappedCount };
}

export function hasNodeUnlock(node: Node): boolean {
  return Boolean(
    node.routing?.unlock?.enabled ||
      node.routing?.extra_unlocks?.some((u) => u.enabled),
  );
}

export function topologyBreakdown(nodes: Node[]) {
  let direct = 0;
  let relay = 0;
  let residential = 0;
  let unlock = 0;
  for (const node of nodes) {
    if (!node.enabled) continue;
    if (node.node_role === "relay") relay++;
    else if (node.node_role === "residential") residential++;
    else direct++;
    if (hasNodeUnlock(node)) unlock++;
  }
  return { direct, relay, residential, unlock };
}

export function kernelShareSummary(summary?: TrafficSummary) {
  let singbox = 0;
  let xray = 0;
  for (const row of summary?.by_protocol ?? []) {
    const vol = row.upload + row.download;
    if (row.kernel_type === "singbox") singbox += vol;
    else if (row.kernel_type === "xray") xray += vol;
  }
  const total = singbox + xray;
  if (!total) return null;
  return {
    singboxPct: Math.round((100 * singbox) / total),
    xrayPct: Math.round((100 * xray) / total),
  };
}

export function hasConnected(node: Node) {
  if (node.lifecycle) return node.lifecycle.has_connected;
  return Boolean(node.online || node.last_seen_at || node.agent_version);
}

export function hostLifecycleState(node: Node): string {
  if (node.lifecycle?.state) return node.lifecycle.state;
  if (node.pending_action === "delete") return "deleting";
  if (node.pending_action === "disable") return "disabling";
  if (!node.enabled) return "disabled";
  if (!hasConnected(node)) return "pending_deploy";
  if (!node.online) return "offline";
  if (node.monitor_only) return "running";
  if (kernelIssues(node).length > 0) return "error";
  if ((node.kernels ?? []).some((k) => k.running)) return "running";
  return "connected";
}

export function isPendingDeploy(node: Node): boolean {
  const st = hostLifecycleState(node);
  return st === "pending_deploy" || st === "deploying";
}

export function hostIssues(node: Node, now = Date.now()) {
  const issues: (
    | "offline"
    | "pending_deploy"
    | "kernel"
    | "disable"
    | "delete"
    | "due"
    | "expired"
  )[] = [];
  if (node.enabled && !node.online && !node.pending_action) {
    if (hasConnected(node)) issues.push("offline");
    else issues.push("pending_deploy");
  }
  if (!node.monitor_only && kernelIssues(node).length) issues.push("kernel");
  if (node.pending_action) issues.push(node.pending_action);
  const days = dueDays(Date.parse(node.expire_at ?? ""), now);
  if (node.enabled && days !== null) issues.push(days <= 0 ? "expired" : "due");
  return issues;
}

export interface Todo {
  id: string;
  name: string;
  reasons: string[];
  to: string;
  critical: boolean;
}

export function dashboardTodos(
  nodes: Node[],
  users: DashboardAlertUser[],
  certs: DashboardAlertCert[],
  relays: DashboardRelay[],
  t: TFunction,
): Todo[] {
  const items: Todo[] = [];
  const now = Date.now();
  for (const node of nodes) {
    const issues = hostIssues(node, now);
    if (!issues.length) continue;
    const deploy =
      node.enabled && !node.pending_action && isPendingDeploy(node);
    const tab = deploy
      ? "?tab=overview&action=deploy"
      : issues.includes("kernel")
        ? "?tab=kernels"
        : "";
    items.push({
      id: `host-${node.id}`,
      name: node.name,
      to: `/hosts/${node.id}${tab}`,
      critical: issues.some(
        (issue) =>
          issue === "offline" || issue === "kernel" || issue === "expired",
      ),
      reasons: issues.map((issue) => t(`dashboard.issues.${issue}`)),
    });
  }
  for (const relay of relays) {
    if (!relay.enabled || relay.healthy || !relay.issue) continue;
    items.push({
      id: `relay-${relay.id}`,
      name: relay.name,
      to: "/inbounds?tab=relays",
      critical:
        relay.issue === "entry_offline" ||
        relay.issue === "exit_offline" ||
        relay.issue === "exit_missing",
      reasons: [t(`dashboard.relayIssues.${relay.issue}`)],
    });
  }
  for (const cert of certs) {
    const days = dueDays(cert.not_after * 1000, now);
    const failed = !!cert.last_error || cert.not_after * 1000 <= now;
    if (!failed && days === null) continue;
    const reasons: string[] = [];
    if (cert.last_error) reasons.push(t("dashboard.issues.certFailed"));
    if (cert.not_after * 1000 <= now)
      reasons.push(t("dashboard.issues.certExpired"));
    else if (days !== null) reasons.push(t("dashboard.issues.certDue"));
    items.push({
      id: `cert-${cert.id}`,
      name: cert.name || cert.domain,
      to: `/certificates?certificate=${cert.id}`,
      reasons,
      critical: failed,
    });
  }
  for (const user of users) {
    if (!user.enabled) continue;
    const expired = user.expire_at > 0 && user.expire_at * 1000 <= now;
    if (expired) continue;
    const exhausted =
      user.traffic_limit > 0 && user.traffic_used >= user.traffic_limit;
    const days = dueDays(user.expire_at * 1000, now);
    if (!exhausted && (days === null || days <= 0)) continue;
    const reasons: string[] = [];
    if (exhausted) reasons.push(t("dashboard.issues.userExhausted"));
    if (days !== null && days > 0) reasons.push(t("dashboard.issues.userDue"));
    items.push({
      id: `user-${user.id}`,
      name: user.username,
      to: `/users?edit=${user.id}`,
      reasons,
      critical: false,
    });
  }
  return items.sort((a, b) => Number(b.critical) - Number(a.critical));
}
