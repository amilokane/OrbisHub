import { type AccessPolicy, type User, client } from "../../api";
import { status } from "../subscription";

export function effectiveExpiry(user: User) {
  return user.next_expire_at || user.expire_at || 0;
}

export function userQuotaSummary(user: User) {
  const groups = (user.memberships ?? []).filter(
    (member) => member.status !== "left",
  );
  const sources: Pick<
    User,
    "traffic_limit" | "traffic_used" | "upload_used" | "download_used"
  >[] = [...(user.node_quotas ?? [])];
  const hasPersonal =
    !user.personal_access_disabled &&
    !groups.some((member) => member.quota_source === "legacy_user");
  if (hasPersonal) sources.push(user);
  for (const member of groups) {
    sources.push({
      ...member,
      traffic_limit:
        member.quota_unlimited || !member.traffic_limit
          ? 0
          : Math.max(member.traffic_limit, member.traffic_used) +
            (member.pack_remaining ?? 0),
    });
  }
  if (!sources.length) sources.push(user);
  const totals = {
    hasPersonal,
    finiteUsed: 0,
    finiteLimit: 0,
    traffic_limit: 0,
    traffic_used: 0,
    upload_used: 0,
    download_used: 0,
  };
  for (const source of sources) {
    if (source.traffic_limit > 0) {
      totals.finiteLimit += source.traffic_limit;
      totals.finiteUsed += source.traffic_used;
    }
    totals.traffic_used += source.traffic_used;
    totals.upload_used += source.upload_used;
    totals.download_used += source.download_used;
  }
  if (sources.every((source) => source.traffic_limit > 0))
    totals.traffic_limit = totals.finiteLimit;
  return totals;
}

export function isUserExpiring(user: User, now = Date.now()): boolean {
  const expiry = effectiveExpiry(user);
  return (
    status(user) === "active" &&
    expiry * 1000 > now &&
    expiry * 1000 <= now + 14 * 86400000
  );
}

export function invalidateUserData() {
  return Promise.all([
    client.invalidateQueries({ queryKey: ["users"] }),
    client.invalidateQueries({ queryKey: ["dashboard"] }),
    client.invalidateQueries({ queryKey: ["policy-groups"] }),
    client.invalidateQueries({
      queryKey: ["policy-groups?include_archived=1"],
    }),
    client.invalidateQueries({ queryKey: ["user-activity-logs"] }),
  ]);
}

export const renewalTerms = ["plus30", "plus90", "plusYear"] as const;
export type RenewalTerm = (typeof renewalTerms)[number];
export type QuickChange = RenewalTerm | "capacity";

export const policyFilters = [
  "any",
  "allNodes",
  "restricted",
  "external",
  "exclusions",
] as const;
export type PolicyFilter = (typeof policyFilters)[number];

export function hasExternalAccess(policy: AccessPolicy): boolean {
  return (
    policy.external_mode === "all" ||
    (policy.external_mode === "subscriptions" &&
      Boolean(policy.external_sub_ids?.length)) ||
    Boolean(
      policy.external_node_ids?.length ||
        policy.shared_external_ids?.length ||
        policy.shared_relay_ids?.length,
    )
  );
}

export function matchesPolicy(policy: AccessPolicy, filter: PolicyFilter) {
  const excluded = Boolean(
    policy.deny_inbounds?.length || policy.deny_nodes?.length,
  );
  const restricted = policy.mode === "filtered" || excluded;
  switch (filter) {
    case "allNodes":
      return !restricted;
    case "restricted":
      return restricted;
    case "external":
      return hasExternalAccess(policy);
    case "exclusions":
      return excluded;
    default:
      return true;
  }
}
