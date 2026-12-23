import { useMutation } from "@tanstack/react-query";
import { CalendarPlus, Eye, EyeOff } from "lucide-react";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type GroupMembership,
  type Node,
  type PolicyGroup,
  type User,
  api,
  bytes,
  client,
  useResource,
} from "../../api";
import { CopyButton } from "../../components/common";
import {
  Badge,
  Button,
  Dialog,
  Input,
  Select,
  Switch,
} from "../../components/ui";
import "../hosts/access.css";
import "./user-modal-v3.css";
import { useWrite } from "../subscription";
import { EditMembershipModal } from "./GroupMembersModal";
import {
  type NodeQuotaDraft,
  NodeQuotaEditor,
  UserNodeRenewModal,
  UserQuotaPresets,
  addTermToLocalDate,
  buildNodeQuotasPayload,
  initialNodeQuotaDrafts,
} from "./NodeQuotaEditor";
import {
  AirportExclusions,
  PolicyFields,
  policyDraft,
  useMatchedRoutePreview,
} from "./PolicyFields";
import { UserShareModal } from "./UserShareModal";
import { invalidateUserData } from "./userOperations";

function localDate(seconds: number) {
  if (!seconds) return "";
  const date = new Date(seconds * 1000);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 10);
}

function Credentials({
  user,
  onUpdated,
  onShare,
}: {
  user: User;
  onUpdated: (time: string) => void;
  onShare: () => void;
}) {
  const { t } = useTranslation();
  const [updatedCredentials, setUpdatedCredentials] =
    useState<Pick<User, "uuid" | "password">>();
  const [showUUID, setShowUUID] = useState(false);
  const [showPassword, setShowPassword] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const reset = useMutation({
    mutationFn: () => api<User>(`users/${user.id}/reset-credentials`, "POST"),
    onError: (error) => toast.error(error.message),
    onSuccess: async (updated) => {
      setUpdatedCredentials({ uuid: updated.uuid, password: updated.password });
      setShowPassword(false);
      setShowUUID(false);
      onUpdated(updated.updated_at);
      setConfirming(false);
      client.setQueryData<User[]>(["users"], (users) =>
        users?.map((entry) => (entry.id === updated.id ? updated : entry)),
      );
      toast.success(
        t("usersUI.form.credentialsReset", {
          name: updated.username,
          defaultValue: "Connection credentials reset for {{name}}.",
        }),
      );
      await invalidateUserData();
    },
  });
  const credentials = updatedCredentials ?? user;
  return (
    <section className="omSection userModalTightSection">
      <div className="omSectionHead">
        <h3>{t("usersUI.form.credentials", "Connection credentials")}</h3>
        <button type="button" className="omChip" onClick={onShare}>
          {t("usersUI.form.linkQR")}
        </button>
      </div>
      <div className="omGrid2">
        <div className="omField">
          <div className="omFieldLabel">
            <label htmlFor="user-uuid">{t("externalNodes.uuid")}</label>
          </div>
          <div className="userCredentialRow">
            <Input
              id="user-uuid"
              type={showUUID ? "text" : "password"}
              autoComplete="off"
              value={credentials.uuid}
              readOnly
            />
            <Button
              type="button"
              className="iconBtn"
              aria-label={t(showUUID ? "routingCard.hide" : "routingCard.show")}
              aria-pressed={showUUID}
              onClick={() => setShowUUID(!showUUID)}
            >
              {showUUID ? <EyeOff size={15} /> : <Eye size={15} />}
            </Button>
            <CopyButton
              value={credentials.uuid}
              aria-label={t("usersUI.form.copyUuid", "Copy UUID")}
            />
          </div>
        </div>
        <div className="omField">
          <div className="omFieldLabel">
            <label htmlFor="user-password">{t("password")}</label>
          </div>
          <div className="userCredentialRow">
            <Input
              id="user-password"
              type={showPassword ? "text" : "password"}
              autoComplete="off"
              value={credentials.password}
              readOnly
            />
            <Button
              type="button"
              className="iconBtn"
              aria-label={t(
                showPassword ? "routingCard.hide" : "routingCard.show",
              )}
              aria-pressed={showPassword}
              onClick={() => setShowPassword(!showPassword)}
            >
              {showPassword ? <EyeOff size={15} /> : <Eye size={15} />}
            </Button>
            <CopyButton
              value={credentials.password}
              aria-label={t("usersUI.form.copyPassword", "Copy password")}
            />
          </div>
        </div>
      </div>
      {confirming && (
        <p className="omFieldMeta isDanger">
          {t("confirmResetCredentials", {
            name: user.username,
            defaultValue:
              "Reset the UUID and password for {{name}}? Existing connections will be disconnected. Clients must refresh their subscriptions.",
          })}
        </p>
      )}
      <div className="row" style={{ gap: 8 }}>
        {confirming && (
          <Button
            type="button"
            className="sm"
            disabled={reset.isPending}
            onClick={() => setConfirming(false)}
          >
            {t("cancel")}
          </Button>
        )}
        <Button
          type="button"
          className={confirming ? "danger sm" : "sm"}
          disabled={reset.isPending}
          onClick={() => (confirming ? reset.mutate() : setConfirming(true))}
        >
          {t("reset-credentials", "Reset connection credentials")}
        </Button>
      </div>
    </section>
  );
}

function revealPreview(element: HTMLElement | null) {
  element?.scrollIntoView({ block: "center" });
}

export default function UserForm({
  user: u,
  onClose,
}: { user?: User; onClose: () => void }) {
  const { t } = useTranslation();
  const formId = useId();
  const nameRef = useRef<HTMLInputElement>(null);
  const [activeTab, setActiveTab] = useState<
    "basic" | "policy" | "credentials"
  >("basic");
  const write = useWrite("users", () => {
    void invalidateUserData();
    void client.invalidateQueries({
      predicate: (q) =>
        typeof q.queryKey[0] === "string" &&
        q.queryKey[0].endsWith("/allocations"),
    });
    onClose();
  });
  const groups = useResource<PolicyGroup[]>("policy-groups");
  const nodesRes = useResource<Node[]>("nodes");
  const proxyNodes = useMemo(
    () => (nodesRes.data ?? []).filter((n) => !n.monitor_only),
    [nodesRes.data],
  );
  const [liveUser, setLiveUser] = useState<User | undefined>(u);
  useEffect(() => {
    setLiveUser(u);
  }, [u]);
  const currentUser = liveUser ?? u;
  const [username, setUsername] = useState(u?.username ?? "");
  const [enabled, setEnabled] = useState(u?.enabled ?? true);
  const [remark, setRemark] = useState(u?.remark ?? "");
  const [initialDate] = useState(() => localDate(u?.expire_at ?? 0));
  const [expiry, setExpiry] = useState(initialDate);
  const [limitGb, setLimitGb] = useState(() =>
    String((u?.traffic_limit ?? 0) / 1024 ** 3),
  );
  const [resetDay, setResetDay] = useState(() => String(u?.reset_day ?? 1));
  const [policyGroupId, setPolicyGroupId] = useState<string>(() =>
    u?.policy_group_id ? String(u.policy_group_id) : "",
  );
  const memberships =
    currentUser?.memberships?.filter((m) => m.status !== "left") ?? [];
  const existingNodeQuotas = currentUser?.node_quotas ?? [];
  const [billingMode, setBillingMode] = useState<"per_node" | "pooled">(() => {
    if (!u) return "pooled";
    if ((u.node_quotas?.length ?? 0) > 0) return "per_node";
    return "pooled";
  });
  const [defaultNodeGb, setDefaultNodeGb] = useState("200");
  const [sharedNodeExpiry, setSharedNodeExpiry] = useState(() =>
    addTermToLocalDate("", "plus30"),
  );
  const [nodeDrafts, setNodeDrafts] = useState<Record<number, NodeQuotaDraft>>(
    () => initialNodeQuotaDrafts(u?.node_quotas),
  );
  const [renewingNodes, setRenewingNodes] = useState(false);

  const legacy =
    memberships.length === 1 && memberships[0].quota_source === "legacy_user";
  const personal = !currentUser?.personal_access_disabled;
  const hasGroupOnly =
    memberships.length > 0 && !personal && existingNodeQuotas.length === 0;
  const effectiveBillingMode: "per_node" | "pooled" = hasGroupOnly
    ? "pooled"
    : billingMode === "per_node" &&
        (proxyNodes.length > 0 || existingNodeQuotas.length > 0)
      ? "per_node"
      : "pooled";
  const isPerNodeMode = effectiveBillingMode === "per_node";
  const canEditQuota = !isPerNodeMode && (personal || legacy);
  const [editing, setEditing] = useState<number>();
  const member = memberships.find((m) => m.id === editing);
  const [sharing, setSharing] = useState(false);
  const [initialPolicy] = useState(u?.policy);
  const [initialUpdate, setInitialUpdate] = useState(u?.updated_at);
  const [policy, set] = useState(() =>
    u ? policyDraft(initialPolicy) : { ...policyDraft(), mode: "all" as const },
  );
  const [format, setFormat] = useState("mihomo");
  const preview = useMutation({
    mutationFn: (payload: object) =>
      api<{ before: string[]; after: string[] }>(
        `users/${currentUser?.id}/preview`,
        "POST",
        payload,
      ),
  });

  function handleDefaultNodeGbChange(nextGb: string) {
    setDefaultNodeGb(nextGb);
    setNodeDrafts((prev) => {
      const updated: Record<number, NodeQuotaDraft> = {};
      for (const [id, d] of Object.entries(prev)) {
        updated[Number(id)] = d.inheritsDefaultLimit
          ? { ...d, limitGb: nextGb }
          : d;
      }
      return updated;
    });
  }

  function handleSharedNodeExpiryChange(nextDate: string) {
    setSharedNodeExpiry(nextDate);
    setNodeDrafts((prev) => {
      const updated: Record<number, NodeQuotaDraft> = {};
      for (const [id, d] of Object.entries(prev)) {
        updated[Number(id)] = d.inheritsDefaultExpiry
          ? { ...d, expiry: nextDate }
          : d;
      }
      return updated;
    });
  }

  function applySharedExpiryToAllNodes() {
    setNodeDrafts((prev) => {
      const updated: Record<number, NodeQuotaDraft> = {};
      for (const [id, d] of Object.entries(prev)) {
        updated[Number(id)] = {
          ...d,
          expiry: sharedNodeExpiry,
          inheritsDefaultExpiry: true,
        };
      }
      return updated;
    });
  }

  function toggleNodeQuota(n: Pick<Node, "id">) {
    preview.reset();
    setNodeDrafts((prev) => {
      const next = { ...prev };
      if (next[n.id]) {
        delete next[n.id];
      } else {
        const existing = existingNodeQuotas.find((q) => q.node_id === n.id);
        next[n.id] = existing
          ? {
              enabled: existing.enabled,
              limitGb:
                existing.traffic_limit > 0
                  ? String(
                      Math.round((existing.traffic_limit / 1024 ** 3) * 100) /
                        100,
                    )
                  : "0",
              expiry: localDate(existing.expire_at),
              resetDay: existing.reset_day ? String(existing.reset_day) : "",
              resetTraffic: false,
              usedBytes: existing.traffic_used,
            }
          : {
              enabled: true,
              limitGb: defaultNodeGb,
              expiry: sharedNodeExpiry,
              inheritsDefaultLimit: true,
              inheritsDefaultExpiry: true,
              resetDay: "",
              resetTraffic: false,
              usedBytes: 0,
            };
      }
      return next;
    });
  }

  function updateNodeDraft(nodeId: number, patch: Partial<NodeQuotaDraft>) {
    preview.reset();
    setNodeDrafts((prev) =>
      prev[nodeId]
        ? { ...prev, [nodeId]: { ...prev[nodeId], ...patch } }
        : prev,
    );
  }

  useEffect(() => {
    if (!u) {
      nameRef.current?.focus();
    }
  }, [u]);

  const routePreview = useMatchedRoutePreview(
    policy,
    personal ? u?.id : undefined,
  );

  function draftBody() {
    const trimmedName = username.trim();
    if (!trimmedName) {
      setActiveTab("basic");
      toast.error(t("validation.username"));
      return;
    }
    if (isPerNodeMode) {
      const maxLimitGb = Number.MAX_SAFE_INTEGER / 1024 ** 3;
      const invalidNodeQuota = Object.values(nodeDrafts).some((draft) => {
        const limit = Number(draft.limitGb.trim());
        const day = Number(draft.resetDay.trim());
        return (
          draft.limitGb.trim() === "" ||
          !Number.isFinite(limit) ||
          limit < 0 ||
          limit > maxLimitGb ||
          (draft.resetDay.trim() !== "" &&
            (!Number.isInteger(day) || day < 0 || day > 31))
        );
      });
      if (invalidNodeQuota) {
        setActiveTab("basic");
        toast.error(t("invalid"));
        return;
      }
      const nodeQuotas = buildNodeQuotasPayload(nodeDrafts);
      if (nodeQuotas.length === 0) {
        setActiveTab("basic");
        toast.error(t("nodeQuotas.selectAtLeastOneHost"));
        return;
      }
      return {
        expected_updated_at: initialUpdate,
        username:
          trimmedName !== currentUser?.username ? trimmedName : undefined,
        enabled: enabled !== currentUser?.enabled ? enabled : undefined,
        remark:
          !currentUser || remark !== (currentUser.remark ?? "")
            ? remark
            : undefined,
        personal_access_disabled: true,
        node_quotas: nodeQuotas,
        account_controls: {
          deny_external_subs: policy.deny_external_subs,
          max_online_ips: policy.max_online_ips,
          ip_burst_action: policy.ip_burst_action,
          ip_burst_minutes: policy.ip_burst_minutes,
        },
      };
    }
    const limitNum = Number(limitGb);
    const dayNum = Number(resetDay);
    if (
      limitGb.trim() === "" ||
      !Number.isFinite(limitNum) ||
      limitNum < 0 ||
      !Number.isInteger(dayNum) ||
      dayNum < 0 ||
      dayNum > 31
    ) {
      setActiveTab("basic");
      toast.error(t("invalid"));
      return;
    }
    let expireAt = u ? undefined : 0;
    if (expiry !== initialDate) {
      const [year, month, day] = expiry.split("-").map(Number);
      expireAt = expiry
        ? Math.floor(
            new Date(year, month - 1, day, 23, 59, 59).getTime() / 1000,
          )
        : 0;
    }
    const switchingFromPerNode =
      Boolean(currentUser) && existingNodeQuotas.length > 0;
    const policyChanged =
      !u ||
      switchingFromPerNode ||
      JSON.stringify(policy) !== JSON.stringify(policyDraft(initialPolicy));
    return {
      expected_updated_at: initialUpdate,
      username: trimmedName !== u?.username ? trimmedName : undefined,
      enabled: enabled !== u?.enabled ? enabled : undefined,
      traffic_limit:
        switchingFromPerNode ||
        Math.round(limitNum * 1024 ** 3) !== u?.traffic_limit
          ? Math.round(limitNum * 1024 ** 3)
          : undefined,
      reset_day:
        switchingFromPerNode || dayNum !== u?.reset_day ? dayNum : undefined,
      expire_at: expireAt,
      ...(switchingFromPerNode
        ? { personal_access_disabled: false, node_quotas: [] }
        : {}),
      ...(!u || Number(policyGroupId) !== (u.policy_group_id ?? 0)
        ? {
            policy_group_id: Number(policyGroupId),
            clear_policy_group: !policyGroupId,
          }
        : {}),
      remark: !u || remark !== (u.remark ?? "") ? remark : undefined,
      policy:
        (canEditQuota || switchingFromPerNode) && policyChanged
          ? policy
          : undefined,
      account_controls:
        !canEditQuota && !switchingFromPerNode && policyChanged
          ? {
              deny_external_subs: policy.deny_external_subs,
              max_online_ips: policy.max_online_ips,
              ip_burst_action: policy.ip_burst_action,
              ip_burst_minutes: policy.ip_burst_minutes,
            }
          : undefined,
    };
  }

  const diff = preview.data;
  const before = new Set(diff?.before);
  const after = new Set(diff?.after);
  const added = diff?.after.filter((name) => !before.has(name)) ?? [];
  const removed = diff?.before.filter((name) => !after.has(name)) ?? [];

  const routeTabPill = routePreview
    ? policy.mode === "all"
      ? t("usersUI.form.routePillAll", { count: routePreview.total })
      : t("usersUI.form.routePillFiltered", { count: routePreview.total })
    : policy.mode === "all"
      ? t("usersUI.form.allRoutesShort")
      : t("usersUI.form.filteredShort");

  const ipTabPill =
    (policy.max_online_ips ?? 0) > 0
      ? t("usersUI.form.ipLimitShort", { count: policy.max_online_ips })
      : t("usersUI.form.ipUnlimitedShort");

  const limitNumDisplay = Number(limitGb);
  const quotaHeaderSummary = u
    ? `${bytes(u.traffic_used)} / ${u.traffic_limit ? bytes(u.traffic_limit) : "∞"}`
    : `${
        !limitNumDisplay || limitNumDisplay <= 0
          ? t("unlimited")
          : limitNumDisplay === 1024
            ? "1 TB"
            : `${limitNumDisplay} GB`
      } · ${expiry || t("never")}`;

  const selectedNodeDrafts = Object.values(nodeDrafts);
  const perNodeTotalGb = selectedNodeDrafts.reduce(
    (sum, draft) => sum + (Number(draft.limitGb.trim()) || 0),
    0,
  );
  const perNodeHasUnlimited = selectedNodeDrafts.some(
    (draft) => (Number(draft.limitGb.trim()) || 0) <= 0,
  );
  const perNodeFooterSummary =
    selectedNodeDrafts.length === 0
      ? t("nodeQuotas.footerSummaryPickHost")
      : t("nodeQuotas.footerSummaryPerNode", {
          count: selectedNodeDrafts.length,
          total: perNodeHasUnlimited
            ? t("nodeQuotas.footerSummaryUnlimited")
            : perNodeTotalGb >= 1024 && perNodeTotalGb % 1024 === 0
              ? `${perNodeTotalGb / 1024} TB`
              : `${Math.round(perNodeTotalGb * 100) / 100} GB`,
        });

  return (
    <Dialog
      variant="modal"
      size="lg"
      className="userModalDialog"
      title={u ? [t("editUser"), u.username].join(" · ") : t("newUser")}
      onClose={onClose}
      footer={
        <>
          <span className="userModalFooterSummary">
            {isPerNodeMode ? perNodeFooterSummary : quotaHeaderSummary}
          </span>
          {u && (
            <Button
              disabled={preview.isPending}
              onClick={() => {
                const body = draftBody();
                if (body) preview.mutate({ ...body, format });
              }}
            >
              {t("usersUI.form.preview")}
            </Button>
          )}
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button
            type="submit"
            form={formId}
            className="primary"
            disabled={write.isPending}
          >
            {u ? t("save") : t("usersUI.form.createUserBtn")}
          </Button>
        </>
      }
    >
      <div className="omModalTabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === "basic"}
          onClick={() => setActiveTab("basic")}
        >
          {t("usersUI.form.tabs.basicQuota")}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === "policy"}
          onClick={() => setActiveTab("policy")}
        >
          {t("usersUI.form.tabs.policyGuard")}
          <span className="omTabPill">
            {isPerNodeMode
              ? t("nodeQuotas.selectedHostsPill", {
                  count: Object.keys(nodeDrafts).length,
                })
              : routeTabPill}
          </span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === "credentials"}
          onClick={() => setActiveTab("credentials")}
        >
          {t("usersUI.form.tabs.subscription")}
          <span className="omTabPill">{ipTabPill}</span>
        </button>
      </div>
      <form
        id={formId}
        onChange={() => preview.reset()}
        noValidate
        className="userForm"
        onSubmit={(e) => {
          e.preventDefault();
          const body = draftBody();
          if (!body) return;
          write.mutate({
            method: u ? "PUT" : "POST",
            suffix: u ? `/${u.id}` : "",
            body,
          });
        }}
      >
        <div
          className="omModalBody"
          data-hosts={
            activeTab === "basic" && isPerNodeMode && !diff && !preview.error
              ? "true"
              : undefined
          }
        >
          {currentUser && (
            <div className="accountSummary">
              <Badge>
                {t(
                  `usersUI.status.${currentUser.effective_status ?? (currentUser.enabled ? "active" : "disabled")}`,
                  currentUser.effective_status ?? "",
                )}
              </Badge>
              <span>
                {[
                  personal ? t("policyGroups.personalSource") : "",
                  ...existingNodeQuotas.map(
                    (q) => q.node_name || `#${q.node_id}`,
                  ),
                  ...memberships.map((m) => m.group_name),
                ]
                  .filter(Boolean)
                  .join(" + ")}
              </span>
              {currentUser.next_expire_at ? (
                <small>
                  {t("expire_at")} {localDate(currentUser.next_expire_at)}
                </small>
              ) : null}
              {existingNodeQuotas.length > 0 && (
                <Button
                  type="button"
                  className="sm subtle"
                  onClick={() => setRenewingNodes(true)}
                >
                  <CalendarPlus size={13} aria-hidden="true" />
                  {t("nodeQuotas.renewBtn")}
                </Button>
              )}
              <Select
                aria-label={t("usersUI.form.previewFormat")}
                className="omInlineSelect"
                value={format}
                onChange={(e) => setFormat(e.target.value)}
              >
                {[
                  "mihomo",
                  "singbox",
                  "uri",
                  "base64",
                  "egern",
                  "surge",
                  "loon",
                ].map((f) => (
                  <option key={f} value={f}>
                    {f}
                  </option>
                ))}
              </Select>
            </div>
          )}
          {preview.error && (
            <p
              role="alert"
              ref={revealPreview}
              className="omFieldMeta isDanger"
            >
              {preview.error.message}
            </p>
          )}
          {diff && (
            <details className="userPolicyExclusions" open ref={revealPreview}>
              <summary>
                {t("usersUI.form.diff", {
                  from: diff.before.length,
                  to: diff.after.length,
                  added: added.length,
                  removed: removed.length,
                })}
              </summary>
              <div className="previewList">
                {removed.map((n) => (
                  <div key={n}>− {n}</div>
                ))}
                {diff.after.map((n) => (
                  <div key={n}>
                    {before.has(n) ? "" : "+ "}
                    {n}
                  </div>
                ))}
              </div>
            </details>
          )}

          {/* TAB 1: 账户与额度 */}
          <div className="omTabPane" hidden={activeTab !== "basic"}>
            <section className="omSection userModalTightSection">
              <div className="omSectionHead">
                <h3>{t("usersUI.form.basic")}</h3>
                <div className="userStatusSwitch">
                  <span>
                    {enabled
                      ? t("usersUI.form.enabledNow")
                      : t("usersUI.form.disabledNow")}
                  </span>
                  <Switch
                    id={`${formId}-enabled`}
                    name="enabled"
                    checked={enabled}
                    onChange={(e) => setEnabled(e.target.checked)}
                  />
                </div>
              </div>

              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-username`}>
                      {t("username")} *
                    </label>
                  </div>
                  <Input
                    ref={nameRef}
                    id={`${formId}-username`}
                    required
                    pattern=".*\S.*"
                    name="username"
                    placeholder="alice"
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-remark`}>{t("remark")}</label>
                    <span className="omFieldMeta">
                      {t("hostForm.optional")}
                    </span>
                  </div>
                  <Input
                    id={`${formId}-remark`}
                    name="remark"
                    value={remark}
                    onChange={(e) => setRemark(e.target.value)}
                  />
                </div>
              </div>
            </section>

            {!hasGroupOnly && (
              <section
                className={`omSection userModalTightSection${isPerNodeMode ? " isFlex" : ""}`}
              >
                <div className="omSectionHead">
                  <h3>{t("usersUI.form.quota")}</h3>
                  {(proxyNodes.length > 0 || existingNodeQuotas.length > 0) && (
                    <fieldset
                      className="userBillingSegment"
                      aria-label={t("nodeQuotas.billingModeTitle")}
                    >
                      <button
                        type="button"
                        aria-pressed={!isPerNodeMode}
                        onClick={() => setBillingMode("pooled")}
                      >
                        {t("nodeQuotas.modePooledShort")}
                      </button>
                      <button
                        type="button"
                        aria-pressed={isPerNodeMode}
                        onClick={() => setBillingMode("per_node")}
                      >
                        {t("nodeQuotas.modePerHostShort")}
                      </button>
                    </fieldset>
                  )}
                </div>
                {isPerNodeMode ? (
                  <NodeQuotaEditor
                    nodes={proxyNodes}
                    drafts={nodeDrafts}
                    onToggleNode={toggleNodeQuota}
                    onSelectAll={() => {
                      setNodeDrafts((prev) => {
                        const next = { ...prev };
                        for (const node of proxyNodes) {
                          if (next[node.id]) continue;
                          const q = existingNodeQuotas.find(
                            (item) => item.node_id === node.id,
                          );
                          next[node.id] = q
                            ? initialNodeQuotaDrafts([q])[q.node_id]
                            : {
                                enabled: true,
                                limitGb: defaultNodeGb,
                                expiry: sharedNodeExpiry,
                                inheritsDefaultLimit: true,
                                inheritsDefaultExpiry: true,
                                resetDay: "",
                                resetTraffic: false,
                                usedBytes: 0,
                              };
                        }
                        return next;
                      });
                    }}
                    onClear={() => setNodeDrafts({})}
                    onUpdateDraft={updateNodeDraft}
                    defaultLimitGb={defaultNodeGb}
                    onDefaultLimitChange={handleDefaultNodeGbChange}
                    sharedExpiry={sharedNodeExpiry}
                    onSharedExpiryChange={handleSharedNodeExpiryChange}
                    onApplySharedToAll={applySharedExpiryToAllNodes}
                  />
                ) : (
                  <>
                    <UserQuotaPresets
                      limitGb={limitGb}
                      onLimitChange={(value) => {
                        preview.reset();
                        setLimitGb(value);
                      }}
                      expiry={expiry}
                      onExpiryChange={(value) => {
                        preview.reset();
                        setExpiry(value);
                      }}
                    />
                    <div className="omGrid2">
                      <div className="omField">
                        <div className="omFieldLabel">
                          <label htmlFor={`${formId}-reset`}>
                            {t("usersUI.form.resetDay")}
                          </label>
                          <span className="omFieldMeta">
                            {t("usersUI.form.resetHint")}
                          </span>
                        </div>
                        <Input
                          id={`${formId}-reset`}
                          name="day"
                          type="number"
                          required
                          min="0"
                          max="31"
                          value={resetDay}
                          onChange={(e) => setResetDay(e.target.value)}
                        />
                      </div>
                      {(!memberships.length || legacy) &&
                        (groups.data?.length ?? 0) > 0 && (
                          <div className="omField">
                            <div className="omFieldLabel">
                              <label htmlFor={`${formId}-group`}>
                                {t("policyGroups.assignShort")}
                              </label>
                              <span className="omFieldMeta">
                                {t("hostForm.optional")}
                              </span>
                            </div>
                            <Select
                              id={`${formId}-group`}
                              aria-label={t("policyGroups.assignLabel")}
                              value={policyGroupId}
                              onChange={(e) => {
                                const val = e.target.value;
                                setPolicyGroupId(val);
                                const pg = groups.data?.find(
                                  (g) => String(g.id) === val,
                                );
                                if (pg && !u) {
                                  setLimitGb(
                                    String(pg.traffic_limit / 1024 ** 3),
                                  );
                                  setResetDay(String(pg.reset_day));
                                  set(policyDraft(pg.policy));
                                }
                              }}
                            >
                              <option value="">{t("policyGroups.none")}</option>
                              {groups.data?.map((pg) => (
                                <option key={pg.id} value={String(pg.id)}>
                                  {pg.name}
                                </option>
                              ))}
                            </Select>
                          </div>
                        )}
                    </div>
                  </>
                )}
              </section>
            )}

            {memberships.length > 0 && (
              <MembershipRows memberships={memberships} edit={setEditing} />
            )}

            {(canEditQuota ||
              (!isPerNodeMode && existingNodeQuotas.length > 0)) && (
              <section className="omSection userModalTightSection">
                <div className="omSectionHead">
                  <h3>{t("usersUI.form.routeAccessTitle")}</h3>
                  <button
                    type="button"
                    className="omFieldMetaBtn"
                    onClick={() => setActiveTab("policy")}
                  >
                    {t("usersUI.form.configureRoutesLink")} →
                  </button>
                </div>

                <div className="omGrid2">
                  <button
                    type="button"
                    className="omInitTile"
                    aria-pressed={policy.mode === "all"}
                    onClick={() => {
                      preview.reset();
                      set({ ...policy, mode: "all" });
                    }}
                  >
                    <strong>{t("usersUI.form.allNodes")}</strong>
                    <small>{t("usersUI.form.allRoutesTileSub")}</small>
                  </button>

                  <button
                    type="button"
                    className="omInitTile"
                    aria-pressed={policy.mode === "filtered"}
                    onClick={() => {
                      preview.reset();
                      set({ ...policy, mode: "filtered" });
                    }}
                  >
                    <strong>{t("usersUI.form.filtered")}</strong>
                    <small>{t("usersUI.form.filteredTileSub")}</small>
                  </button>
                </div>
              </section>
            )}
          </div>

          {/* TAB 2: 可用线路 */}
          <div className="omTabPane" hidden={activeTab !== "policy"}>
            {isPerNodeMode && (
              <section className="omSection userModalTightSection">
                <p className="muted" style={{ margin: 0 }}>
                  {t("nodeQuotas.routesManagedHint")}
                </p>
              </section>
            )}
            {memberships.length > 0 && (
              <MembershipRows memberships={memberships} edit={setEditing} />
            )}
            {(!canEditQuota || isPerNodeMode) && (
              <section className="omSection userModalTightSection">
                <AirportExclusions
                  compact
                  policy={policy}
                  set={(p) => {
                    preview.reset();
                    set(p);
                  }}
                />
              </section>
            )}
            {(canEditQuota ||
              (!isPerNodeMode && existingNodeQuotas.length > 0)) && (
              <PolicyFields
                layout="tabbed"
                account
                section="routes"
                ownerId={personal ? currentUser?.id : undefined}
                policy={policy}
                set={(p) => {
                  preview.reset();
                  set(p);
                }}
              />
            )}
          </div>

          {/* TAB 3: 订阅与安全 */}
          <div className="omTabPane" hidden={activeTab !== "credentials"}>
            <PolicyFields
              layout="tabbed"
              section="subscription"
              groupOnly={isPerNodeMode || !canEditQuota}
              policy={policy}
              set={(p) => {
                preview.reset();
                set(p);
              }}
            />
            {currentUser && (
              <Credentials
                key={currentUser.id}
                user={currentUser}
                onUpdated={setInitialUpdate}
                onShare={() => setSharing(true)}
              />
            )}
          </div>
        </div>
      </form>
      {member && currentUser && (
        <EditMembershipModal
          key={member.id}
          membership={{ ...member, username: currentUser.username }}
          onClose={() => setEditing(undefined)}
          onSaved={() => preview.reset()}
        />
      )}
      {renewingNodes && currentUser && (
        <UserNodeRenewModal
          user={currentUser}
          onClose={() => setRenewingNodes(false)}
          onRenewed={(fresh) => {
            setLiveUser(fresh);
            setInitialUpdate(fresh.updated_at);
            setNodeDrafts(initialNodeQuotaDrafts(fresh.node_quotas));
            preview.reset();
          }}
        />
      )}
      {sharing && currentUser && (
        <UserShareModal user={currentUser} onClose={() => setSharing(false)} />
      )}
    </Dialog>
  );
}

function MembershipRows({
  memberships,
  edit,
}: { memberships: GroupMembership[]; edit: (id: number) => void }) {
  const { t } = useTranslation();
  return (
    <section className="omSection userModalTightSection">
      {memberships.map((m) => (
        <div className="memberSummary" key={m.id}>
          <div>
            <strong>{m.group_name || `#${m.group_id}`}</strong> ·{" "}
            {t(`usersUI.status.${m.effective_status || m.status}`, m.status)}
            <small>
              {m.quota_source === "legacy_user"
                ? t("usersUI.form.legacyQuota")
                : `${bytes(m.traffic_used)} / ${m.quota_unlimited ? "∞" : bytes(m.traffic_limit)}`}{" "}
              · {m.expire_at ? localDate(m.expire_at) : t("never")} ·{" "}
              {t(
                m.policy_customized || m.quota_customized
                  ? "usersUI.form.custom"
                  : "usersUI.form.inherited",
              )}
            </small>
            {m.reset_day > 0 && (
              <small>{t("usersUI.form.monthly", { day: m.reset_day })}</small>
            )}
            {!!m.pack_remaining && (
              <small>
                {t("usersUI.form.packs", { amount: bytes(m.pack_remaining) })}
              </small>
            )}
          </div>
          {m.quota_source !== "legacy_user" && (
            <Button type="button" className="sm" onClick={() => edit(m.id)}>
              {t("usersUI.form.editSource")}
            </Button>
          )}
        </div>
      ))}
    </section>
  );
}
