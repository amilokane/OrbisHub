import assert from "node:assert/strict";
import test from "node:test";
import {
  buildNodeQuotasPayload,
  buildPerNodeUserBody,
  fromLocalDateString,
  initialNodeQuotaDrafts,
  mergeRenewedNodeQuotas,
} from "../src/features/users/nodeQuotaDraft.ts";

const sampleQuota = {
  id: 11,
  user_id: 7,
  node_id: 3,
  node_name: "HK-Edge",
  enabled: true,
  traffic_limit: 200 * 1024 ** 3,
  traffic_used: 5 * 1024 ** 3,
  upload_used: 2 * 1024 ** 3,
  download_used: 3 * 1024 ** 3,
  reset_day: 5,
  // Exact mid-day timestamp (not 23:59:59 local time)
  expire_at: 1751371200, // 2025-07-01T12:00:00Z
  remark: "VIP dedicated seat",
  created_at: "2025-06-01T00:00:00Z",
  updated_at: "2025-06-01T00:00:00Z",
};

test("buildNodeQuotasPayload preserves remark and exact expire_at when date is unchanged", () => {
  const drafts = initialNodeQuotaDrafts([sampleQuota]);
  drafts[3].limitGb = "300";

  const payload = buildNodeQuotasPayload(drafts);
  assert.equal(payload.length, 1);
  assert.equal(payload[0].node_id, 3);
  assert.equal(payload[0].traffic_limit, 300 * 1024 ** 3);
  assert.equal(payload[0].expire_at, sampleQuota.expire_at);
  assert.equal(payload[0].remark, "VIP dedicated seat");
});

test("renewal preserves unsaved limits, resets, dates and node selection", () => {
  const other = { ...sampleQuota, node_id: 4 };
  const drafts = initialNodeQuotaDrafts([sampleQuota, other]);
  drafts[3].limitGb = "300";
  drafts[3].resetTraffic = true;
  drafts[4].expiry = "2027-01-10";
  const renewed = { ...sampleQuota, expire_at: sampleQuota.expire_at + 86400 };
  const next = mergeRenewedNodeQuotas(drafts, [
    renewed,
    other,
    { ...sampleQuota, node_id: 5 },
  ]);
  const payload = buildNodeQuotasPayload(next);
  assert.equal(payload.length, 2);
  assert.equal(payload[0].traffic_limit, 300 * 1024 ** 3);
  assert.equal(payload[0].reset_traffic, true);
  assert.equal(payload[0].expire_at, renewed.expire_at);
  assert.equal(payload[1].expire_at, fromLocalDateString("2027-01-10"));
  assert.equal(drafts[3].originalExpireAt, sampleQuota.expire_at);
});

test("buildNodeQuotasPayload updates expire_at only when user edits the date", () => {
  const drafts = initialNodeQuotaDrafts([sampleQuota]);
  drafts[3].expiry = "2025-08-15";

  const payload = buildNodeQuotasPayload(drafts);
  assert.equal(payload[0].expire_at, fromLocalDateString("2025-08-15"));
  assert.equal(payload[0].remark, "VIP dedicated seat");

  drafts[3].expiry = "";
  const cleared = buildNodeQuotasPayload(drafts);
  assert.equal(cleared[0].expire_at, 0);
});

test("buildPerNodeUserBody omits personal_access_disabled and node_quotas when editing profile of hybrid user", () => {
  const hybridUser = {
    username: "hybrid",
    enabled: true,
    remark: "old remark",
    personal_access_disabled: false,
    node_quotas: [sampleQuota],
  };
  const policy = {
    mode: "all" as const,
    tags: [],
    protocols: [],
    deny_external_subs: [],
    max_online_ips: 0,
    ip_burst_action: "" as const,
    ip_burst_minutes: 0,
  };
  const drafts = initialNodeQuotaDrafts(hybridUser.node_quotas);

  const body = buildPerNodeUserBody({
    currentUser: hybridUser,
    initialUpdate: "2025-06-01T00:00:00Z",
    trimmedName: "hybrid-renamed",
    enabled: true,
    remark: "new remark",
    nodeDrafts: drafts,
    policy,
    initialPolicy: policy,
  });

  assert.equal(body.username, "hybrid-renamed");
  assert.equal(body.remark, "new remark");
  assert.equal(body.enabled, undefined);
  assert.equal(body.personal_access_disabled, undefined);
  assert.equal(body.node_quotas, undefined);
  assert.equal(body.account_controls, undefined);
});

test("buildPerNodeUserBody preserves personal access when editing quota of hybrid user", () => {
  const hybridUser = {
    username: "hybrid",
    enabled: true,
    remark: "keep",
    personal_access_disabled: false,
    node_quotas: [sampleQuota],
  };
  const policy = {
    mode: "all" as const,
    tags: [],
    protocols: [],
    deny_external_subs: [],
    max_online_ips: 0,
    ip_burst_action: "" as const,
    ip_burst_minutes: 0,
  };
  const drafts = initialNodeQuotaDrafts(hybridUser.node_quotas);
  drafts[3].limitGb = "500";

  const body = buildPerNodeUserBody({
    currentUser: hybridUser,
    initialUpdate: "2025-06-01T00:00:00Z",
    trimmedName: "hybrid",
    enabled: true,
    remark: "keep",
    nodeDrafts: drafts,
    policy,
    initialPolicy: policy,
  });

  assert.equal(body.personal_access_disabled, undefined);
  assert.ok(Array.isArray(body.node_quotas));
  assert.equal(body.node_quotas[0].traffic_limit, 500 * 1024 ** 3);
  assert.equal(body.node_quotas[0].expire_at, sampleQuota.expire_at);
  assert.equal(body.node_quotas[0].remark, "VIP dedicated seat");
});

test("buildPerNodeUserBody sets personal_access_disabled when creating new per-node user or migrating pooled user", () => {
  const policy = {
    mode: "all" as const,
    tags: [],
    protocols: [],
    deny_external_subs: [],
    max_online_ips: 0,
    ip_burst_action: "" as const,
    ip_burst_minutes: 0,
  };
  const drafts = initialNodeQuotaDrafts([sampleQuota]);

  const created = buildPerNodeUserBody({
    trimmedName: "fresh",
    enabled: true,
    remark: "",
    nodeDrafts: drafts,
    policy,
  });
  assert.equal(created.personal_access_disabled, true);
  assert.equal(created.node_quotas?.length, 1);

  const migrated = buildPerNodeUserBody({
    currentUser: {
      username: "pooled",
      enabled: true,
      remark: "",
      personal_access_disabled: false,
      node_quotas: [],
    },
    initialUpdate: "2025-06-01T00:00:00Z",
    trimmedName: "pooled",
    enabled: true,
    remark: "",
    nodeDrafts: drafts,
    policy,
    initialPolicy: policy,
  });
  assert.equal(migrated.personal_access_disabled, true);
  assert.equal(migrated.node_quotas?.length, 1);
});
