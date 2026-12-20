import { type AccessPolicy, type User, client } from "../../api";
import { status } from "../subscription";

export function isUserExpiring(user: User, now = Date.now()): boolean {
  return (
    status(user) === "active" &&
    user.expire_at > 0 &&
    user.expire_at * 1000 <= now + 14 * 86400000
  );
}

export function invalidateUserData() {
  return Promise.all([
    client.invalidateQueries({ queryKey: ["users"] }),
    client.invalidateQueries({ queryKey: ["dashboard"] }),
    client.invalidateQueries({ queryKey: ["policy-groups"] }),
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
