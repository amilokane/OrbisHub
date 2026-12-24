import type { AccessPolicy, User, UserNodeQuota } from "../../api";

export interface NodeQuotaDraft {
  enabled: boolean;
  limitGb: string;
  expiry: string;
  initialExpiry?: string;
  originalExpireAt?: number;
  remark?: string;
  resetDay: string;
  resetTraffic: boolean;
  usedBytes: number;
  inheritsDefaultLimit?: boolean;
  inheritsDefaultExpiry?: boolean;
}

export interface NodeQuotaPayloadItem {
  node_id: number;
  enabled: boolean;
  traffic_limit: number;
  reset_day: number;
  expire_at: number;
  remark?: string;
  reset_traffic?: boolean;
}

export function toLocalDateString(seconds: number): string {
  if (!seconds) return "";
  const d = new Date(seconds * 1000);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 10);
}

export function fromLocalDateString(value: string): number {
  if (!value) return 0;
  const [y, m, d] = value.split("-").map(Number);
  return Math.floor(new Date(y, m - 1, d, 23, 59, 59).getTime() / 1000);
}

export function initialNodeQuotaDrafts(
  quotas: UserNodeQuota[] | undefined,
): Record<number, NodeQuotaDraft> {
  const out: Record<number, NodeQuotaDraft> = {};
  for (const q of quotas ?? []) {
    const expiry = toLocalDateString(q.expire_at);
    out[q.node_id] = {
      enabled: q.enabled,
      limitGb: String(q.traffic_limit / 1024 ** 3),
      expiry,
      initialExpiry: expiry,
      originalExpireAt: q.expire_at,
      remark: q.remark,
      resetDay: q.reset_day ? String(q.reset_day) : "",
      resetTraffic: false,
      usedBytes: q.traffic_used,
    };
  }
  return out;
}

// Renewal commits immediately while the rest of the form is still a draft.
export function mergeRenewedNodeQuotas(
  drafts: Record<number, NodeQuotaDraft>,
  quotas: UserNodeQuota[] | undefined,
): Record<number, NodeQuotaDraft> {
  const next = { ...drafts };
  for (const q of quotas ?? []) {
    const draft = drafts[q.node_id];
    if (!draft) continue;
    const updated = { ...draft, usedBytes: q.traffic_used };
    if (draft.originalExpireAt !== q.expire_at) {
      updated.expiry = toLocalDateString(q.expire_at);
      updated.initialExpiry = updated.expiry;
      updated.originalExpireAt = q.expire_at;
      updated.inheritsDefaultExpiry = false;
    }
    next[q.node_id] = updated;
  }
  return next;
}

export function buildNodeQuotasPayload(
  drafts: Record<number, NodeQuotaDraft>,
): NodeQuotaPayloadItem[] {
  return Object.entries(drafts)
    .sort(([a], [b]) => Number(a) - Number(b))
    .map(([idStr, d]) => {
      const limitNum = Number(d.limitGb.trim());
      const validLimit =
        d.limitGb.trim() !== "" && Number.isFinite(limitNum) && limitNum >= 0
          ? limitNum
          : 0;
      const dayNum = Number(d.resetDay.trim());
      const validReset =
        d.resetDay.trim() !== "" &&
        Number.isInteger(dayNum) &&
        dayNum >= 0 &&
        dayNum <= 31
          ? dayNum
          : 0;
      const expireAt =
        d.originalExpireAt !== undefined && d.expiry === (d.initialExpiry ?? "")
          ? d.originalExpireAt
          : fromLocalDateString(d.expiry);
      return {
        node_id: Number(idStr),
        enabled: d.enabled,
        traffic_limit: Math.round(validLimit * 1024 ** 3),
        reset_day: validReset,
        expire_at: expireAt,
        ...(d.remark !== undefined ? { remark: d.remark } : {}),
        ...(d.resetTraffic ? { reset_traffic: true } : {}),
      };
    });
}

export interface PerNodePatchArgs {
  currentUser?: Pick<
    User,
    | "username"
    | "enabled"
    | "remark"
    | "node_quotas"
    | "personal_access_disabled"
  >;
  initialUpdate?: string;
  trimmedName: string;
  enabled: boolean;
  remark: string;
  nodeDrafts: Record<number, NodeQuotaDraft>;
  policy: AccessPolicy;
  initialPolicy?: AccessPolicy;
}

function accountControlsOf(p?: AccessPolicy) {
  return {
    deny_external_subs: p?.deny_external_subs ?? [],
    max_online_ips: p?.max_online_ips ?? 0,
    ip_burst_action: p?.ip_burst_action ?? "",
    ip_burst_minutes: p?.ip_burst_minutes ?? 0,
  };
}

export function buildPerNodeUserBody({
  currentUser,
  initialUpdate,
  trimmedName,
  enabled,
  remark,
  nodeDrafts,
  policy,
  initialPolicy,
}: PerNodePatchArgs) {
  const existingNodeQuotas = currentUser?.node_quotas ?? [];
  const startedWithNodeQuotas =
    Boolean(currentUser) && existingNodeQuotas.length > 0;
  const nextQuotas = buildNodeQuotasPayload(nodeDrafts);
  const initialQuotas = buildNodeQuotasPayload(
    initialNodeQuotaDrafts(existingNodeQuotas),
  );
  const quotasChanged =
    !startedWithNodeQuotas ||
    JSON.stringify(nextQuotas) !== JSON.stringify(initialQuotas);
  const nextControls = accountControlsOf(policy);
  const controlsChanged =
    !currentUser ||
    JSON.stringify(nextControls) !==
      JSON.stringify(accountControlsOf(initialPolicy));

  return {
    expected_updated_at: initialUpdate,
    username: trimmedName !== currentUser?.username ? trimmedName : undefined,
    enabled: enabled !== currentUser?.enabled ? enabled : undefined,
    remark:
      !currentUser || remark !== (currentUser.remark ?? "")
        ? remark
        : undefined,
    // Only disable personal access when creating a new per-node user or explicitly
    // migrating a pooled-only account (0 existing node quotas) to per-node mode.
    // Preserves existing mixed (personal + per-node) grants on profile/quota edits.
    personal_access_disabled:
      !currentUser || !startedWithNodeQuotas ? true : undefined,
    node_quotas: !currentUser || quotasChanged ? nextQuotas : undefined,
    account_controls: controlsChanged ? nextControls : undefined,
  };
}
