import { useMutation } from "@tanstack/react-query";
import { CalendarPlus, Check, RotateCcw } from "lucide-react";
import { type ReactNode, useId, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type Node,
  type User,
  type UserNodeQuota,
  api,
  bytes,
} from "../../api";
import { Badge, Button, Dialog, Input } from "../../components/ui";
import {
  type RenewalTerm,
  invalidateUserData,
  renewalTerms,
} from "./userOperations";

const seatQuotaPresets = [100, 200, 500, 0] as const;

export interface NodeQuotaDraft {
  enabled: boolean;
  limitGb: string;
  expiry: string;
  resetDay: string;
  resetTraffic: boolean;
  usedBytes: number;
  inheritsDefaultLimit?: boolean;
  inheritsDefaultExpiry?: boolean;
}

export type NodeQuotaHost = Pick<Node, "id" | "name" | "online"> &
  Partial<Pick<Node, "traffic_limit" | "reset_day">>;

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

export function addTermToLocalDate(
  current: string,
  preset: RenewalTerm,
): string {
  const today = new Date();
  today.setHours(0, 0, 0, 0);
  const base = current ? new Date(`${current}T00:00:00`) : today;
  const date = new Date(Math.max(today.getTime(), base.getTime()));
  if (preset === "plusYear") {
    const month = date.getMonth();
    date.setFullYear(date.getFullYear() + 1);
    if (date.getMonth() !== month) date.setDate(0);
  } else {
    date.setDate(date.getDate() + (preset === "plus30" ? 30 : 90));
  }
  return toLocalDateString(date.getTime() / 1000);
}

export function initialNodeQuotaDrafts(
  quotas: UserNodeQuota[] | undefined,
): Record<number, NodeQuotaDraft> {
  const out: Record<number, NodeQuotaDraft> = {};
  for (const q of quotas ?? []) {
    out[q.node_id] = {
      enabled: q.enabled,
      limitGb: String(q.traffic_limit / 1024 ** 3),
      expiry: toLocalDateString(q.expire_at),
      resetDay: q.reset_day ? String(q.reset_day) : "",
      resetTraffic: false,
      usedBytes: q.traffic_used,
    };
  }
  return out;
}

export function buildNodeQuotasPayload(drafts: Record<number, NodeQuotaDraft>) {
  return Object.entries(drafts).map(([idStr, d]) => {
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
    return {
      node_id: Number(idStr),
      enabled: d.enabled,
      traffic_limit: Math.round(validLimit * 1024 ** 3),
      reset_day: validReset,
      expire_at: fromLocalDateString(d.expiry),
      reset_traffic: d.resetTraffic || undefined,
    };
  });
}

export function UserQuotaPresets({
  limitGb,
  onLimitChange,
  expiry,
  onExpiryChange,
  perHost = false,
  expiryAction,
}: {
  limitGb: string;
  onLimitChange: (value: string) => void;
  expiry: string;
  onExpiryChange: (value: string) => void;
  perHost?: boolean;
  expiryAction?: ReactNode;
}) {
  const { t } = useTranslation();
  const id = useId();
  return (
    <div className="omGrid2 userQuotaPresets">
      <div className="omField">
        <div className="omFieldLabel">
          <label htmlFor={`${id}-limit`}>
            {perHost ? t("nodeQuotas.defaultGb") : t("usersUI.form.limitShort")}
          </label>
          <span className="omFieldMeta">0 = {t("unlimited")}</span>
        </div>
        <div className="omInputGroup">
          <input
            id={`${id}-limit`}
            type="number"
            min="0"
            step="any"
            value={limitGb}
            onChange={(e) => onLimitChange(e.target.value)}
          />
          <span className="omInputAddonTag">GB</span>
        </div>
        <div className="userChipRow4">
          {(perHost ? seatQuotaPresets : [0, 200, 500, 1024]).map((gb) => (
            <button
              key={gb}
              type="button"
              className="omChip"
              aria-pressed={limitGb.trim() !== "" && Number(limitGb) === gb}
              onClick={() => onLimitChange(String(gb))}
            >
              {gb === 0 ? t("unlimited") : gb === 1024 ? "1 TB" : `${gb} GB`}
            </button>
          ))}
        </div>
      </div>

      <div className="omField">
        <div className="omFieldLabel">
          <label htmlFor={`${id}-expiry`}>
            {perHost ? t("nodeQuotas.defaultExpiry") : t("expire_at")}
          </label>
          {expiryAction ??
            (!perHost && (
              <span className="omFieldMeta">
                {t("usersUI.form.expiryOptionalHint")}
              </span>
            ))}
        </div>
        <Input
          id={`${id}-expiry`}
          type="date"
          value={expiry}
          onChange={(e) => onExpiryChange(e.target.value)}
        />
        <div className="userChipRow4">
          {renewalTerms.map((preset) => (
            <button
              key={preset}
              type="button"
              className="omChip"
              onClick={() => onExpiryChange(addTermToLocalDate(expiry, preset))}
            >
              {t(`usersUI.form.${preset}`)}
            </button>
          ))}
          <button
            type="button"
            className="omChip"
            aria-pressed={!expiry}
            onClick={() => onExpiryChange("")}
          >
            {t("never")}
          </button>
        </div>
      </div>
    </div>
  );
}

export function NodeQuotaEditor({
  nodes,
  drafts,
  onToggleNode,
  onSelectAll,
  onClear,
  onUpdateDraft,
  defaultLimitGb,
  onDefaultLimitChange,
  sharedExpiry,
  onSharedExpiryChange,
  onApplySharedToAll,
}: {
  nodes: NodeQuotaHost[];
  drafts: Record<number, NodeQuotaDraft>;
  onToggleNode: (node: NodeQuotaHost) => void;
  onSelectAll: () => void;
  onClear: () => void;
  onUpdateDraft: (nodeId: number, patch: Partial<NodeQuotaDraft>) => void;
  defaultLimitGb: string;
  onDefaultLimitChange: (value: string) => void;
  sharedExpiry: string;
  onSharedExpiryChange: (value: string) => void;
  onApplySharedToAll: () => void;
}) {
  const { t } = useTranslation();
  const selectedCount = Object.keys(drafts).length;

  return (
    <div className="hostPickWrap">
      <UserQuotaPresets
        perHost
        limitGb={defaultLimitGb}
        onLimitChange={onDefaultLimitChange}
        expiry={sharedExpiry}
        onExpiryChange={onSharedExpiryChange}
        expiryAction={
          <button
            type="button"
            className="omFieldMetaBtn"
            onClick={onApplySharedToAll}
          >
            {t("nodeQuotas.applyExpiryToCount", { count: selectedCount })}
          </button>
        }
      />
      <div className="hostPickHead">
        <strong>
          {t("nodeQuotas.authorizationCount", {
            selected: selectedCount,
            total: nodes.length,
          })}
        </strong>
        <div className="hostPickActions">
          <button
            type="button"
            className="omFieldMetaBtn"
            disabled={nodes.every((node) => drafts[node.id])}
            onClick={onSelectAll}
          >
            {t("nodeQuotas.selectAllHosts")}
          </button>
          <button
            type="button"
            className="omFieldMetaBtn"
            disabled={selectedCount === 0}
            onClick={onClear}
          >
            {t("nodeQuotas.clearSelection")}
          </button>
        </div>
      </div>

      <div className="hostPickList userModalScroll">
        {nodes.length === 0 && (
          <p className="hostPickEmpty">{t("nodeQuotas.noHosts")}</p>
        )}
        {nodes.map((node) => {
          const draft = drafts[node.id];
          const followDay = node.reset_day || 1;
          const resetUsedLabel = draft?.usedBytes
            ? t("nodeQuotas.resetUsedWithAmount", {
                used: bytes(draft.usedBytes),
              })
            : "";
          return (
            <div className="hostPickItem" key={node.id}>
              <div className={`hostPickRow${draft ? " selected" : ""}`}>
                <label className="hostPickLeft" title={node.name}>
                  <input
                    type="checkbox"
                    className="userCheckbox"
                    checked={Boolean(draft)}
                    onChange={() => onToggleNode(node)}
                  />
                  <span
                    className={`statusDot${node.online ? " isOnline" : ""}`}
                    aria-hidden="true"
                  />
                  <span className="hostPickName">{node.name}</span>
                </label>
                {draft ? (
                  <div className="hostInlineControls">
                    <span className="hostInlinePill">
                      <input
                        aria-label={`${node.name} · ${t("nodeQuotas.hostLimit")}`}
                        type="number"
                        min="0"
                        step="any"
                        value={draft.limitGb}
                        onChange={(e) =>
                          onUpdateDraft(node.id, {
                            limitGb: e.target.value,
                            inheritsDefaultLimit: false,
                          })
                        }
                      />
                      <span aria-hidden="true">GB</span>
                    </span>
                    <span className="hostInlinePill">
                      <input
                        aria-label={`${node.name} · ${t("expire_at")}`}
                        type="date"
                        value={draft.expiry}
                        onChange={(e) =>
                          onUpdateDraft(node.id, {
                            expiry: e.target.value,
                            inheritsDefaultExpiry: false,
                          })
                        }
                      />
                    </span>
                    {draft.usedBytes > 0 && (
                      <button
                        type="button"
                        className="hostResetUsedBtn"
                        aria-pressed={draft.resetTraffic}
                        aria-label={resetUsedLabel}
                        title={resetUsedLabel}
                        onClick={() =>
                          onUpdateDraft(node.id, {
                            resetTraffic: !draft.resetTraffic,
                          })
                        }
                      >
                        <RotateCcw size={13} aria-hidden="true" />
                      </button>
                    )}
                  </div>
                ) : (
                  <span className="hostQuietCap">
                    {t("nodeQuotas.hostMeta", {
                      limit: node.traffic_limit
                        ? bytes(node.traffic_limit)
                        : t("unlimited"),
                      day: followDay,
                    })}
                  </span>
                )}
              </div>
            </div>
          );
        })}
      </div>
    </div>
  );
}

function previewRenewedSec(
  currentExpire: number,
  term: RenewalTerm,
  nowSec: number,
): number {
  const baseSec = Math.max(nowSec, currentExpire || 0);
  const next = new Date(baseSec * 1000);
  if (term === "plus30") {
    next.setUTCDate(next.getUTCDate() + 30);
  } else if (term === "plus90") {
    next.setUTCDate(next.getUTCDate() + 90);
  } else {
    const month = next.getUTCMonth();
    next.setUTCFullYear(next.getUTCFullYear() + 1);
    if (next.getUTCMonth() !== month) next.setUTCDate(0);
  }
  return Math.floor(next.getTime() / 1000);
}

function quotaStatusTone(st?: string): string {
  switch (st) {
    case "active":
      return "success";
    case "expired":
      return "warning";
    case "exhausted":
    case "suspended":
      return "danger";
    default:
      return "";
  }
}

export function UserNodeRenewModal({
  user,
  onClose,
  onRenewed,
  initialNodeId,
}: {
  user: User;
  onClose: () => void;
  onRenewed?: (updated: User) => void;
  initialNodeId?: number;
}) {
  const { t } = useTranslation();
  const quotas = useMemo(() => user.node_quotas ?? [], [user.node_quotas]);
  const [selectedNodeIds, setSelectedNodeIds] = useState<Set<number>>(() => {
    if (
      initialNodeId !== undefined &&
      quotas.some((q) => q.node_id === initialNodeId)
    ) {
      return new Set([initialNodeId]);
    }
    const finite = quotas.filter((q) => q.expire_at > 0);
    const initial = finite.length > 0 ? finite : quotas;
    return new Set(initial.map((q) => q.node_id));
  });
  const [mode, setMode] = useState<"term" | "date">("term");
  const [term, setTerm] = useState<RenewalTerm>("plus30");
  const [explicitDate, setExplicitDate] = useState(() =>
    addTermToLocalDate("", "plus30"),
  );
  const nowSec = Math.floor(Date.now() / 1000);
  const allSelected =
    quotas.length > 0 && selectedNodeIds.size === quotas.length;

  function toggleOne(nodeId: number) {
    setSelectedNodeIds((prev) => {
      const next = new Set(prev);
      if (next.has(nodeId)) next.delete(nodeId);
      else next.add(nodeId);
      return next;
    });
  }

  function toggleAll() {
    if (allSelected) setSelectedNodeIds(new Set());
    else setSelectedNodeIds(new Set(quotas.map((q) => q.node_id)));
  }

  const renew = useMutation({
    mutationFn: () =>
      api<{ user: User; updated: number }>(
        `users/${user.id}/node-quotas/renew`,
        "POST",
        {
          node_ids: Array.from(selectedNodeIds),
          ...(mode === "term"
            ? { term }
            : { expire_at: fromLocalDateString(explicitDate) }),
        },
      ),
    onSuccess: async (res) => {
      await invalidateUserData();
      toast.success(
        t("nodeQuotas.renewSuccess", {
          name: user.username,
          count: res.updated,
        }),
      );
      onRenewed?.(res.user);
      onClose();
    },
    onError: (err) => toast.error(err.message),
  });

  function nextExpiryLabel(q: UserNodeQuota) {
    if (mode === "date") return explicitDate || t("never");
    return toLocalDateString(previewRenewedSec(q.expire_at, term, nowSec));
  }

  return (
    <Dialog
      variant="modal"
      size="md"
      title={t("nodeQuotas.renewTitle", { name: user.username })}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button
            className="primary"
            disabled={selectedNodeIds.size === 0 || renew.isPending}
            onClick={() => renew.mutate()}
          >
            <CalendarPlus size={14} aria-hidden="true" />
            {t("nodeQuotas.renewConfirm", { count: selectedNodeIds.size })}
          </Button>
        </>
      }
    >
      <div className="nqModalBody">
        <div className="nqModeRow">
          <fieldset
            className="segmented"
            aria-label={t("nodeQuotas.renewByTerm")}
          >
            <button
              type="button"
              aria-pressed={mode === "term"}
              onClick={() => setMode("term")}
            >
              {t("nodeQuotas.renewByTerm")}
            </button>
            <button
              type="button"
              aria-pressed={mode === "date"}
              onClick={() => setMode("date")}
            >
              {t("nodeQuotas.renewByDate")}
            </button>
          </fieldset>
        </div>

        {mode === "term" ? (
          <div className="nqTermGrid">
            {renewalTerms.map((preset) => (
              <button
                key={preset}
                type="button"
                className={`nqTermBtn${term === preset ? " active" : ""}`}
                aria-pressed={term === preset}
                onClick={() => setTerm(preset)}
              >
                {term === preset && <Check size={14} aria-hidden="true" />}
                {t(`usersUI.form.${preset}`)}
              </button>
            ))}
          </div>
        ) : (
          <div className="omField">
            <div className="omFieldLabel">
              <label htmlFor="nq-renew-date">{t("expire_at")}</label>
              <span className="omFieldMeta">
                {t("nodeQuotas.renewDateHint")}
              </span>
            </div>
            <Input
              id="nq-renew-date"
              type="date"
              value={explicitDate}
              onChange={(e) => setExplicitDate(e.target.value)}
            />
            <div className="userChipRow4">
              {renewalTerms.map((preset) => (
                <button
                  key={preset}
                  type="button"
                  className="omChip"
                  onClick={() =>
                    setExplicitDate(addTermToLocalDate(explicitDate, preset))
                  }
                >
                  {t(`usersUI.form.${preset}`)}
                </button>
              ))}
              <button
                type="button"
                className="omChip"
                aria-pressed={!explicitDate}
                onClick={() => setExplicitDate("")}
              >
                {t("never")}
              </button>
            </div>
          </div>
        )}

        <div className="nqHeader">
          <strong>
            {t("nodeQuotas.selectHostsToRenew", {
              selected: selectedNodeIds.size,
              total: quotas.length,
            })}
          </strong>
          <button type="button" className="omFieldMetaBtn" onClick={toggleAll}>
            {allSelected
              ? t("nodeQuotas.deselectAll")
              : t("nodeQuotas.selectAll")}
          </button>
        </div>

        <div className="nqList">
          {quotas.map((q) => {
            const checked = selectedNodeIds.has(q.node_id);
            const st =
              q.effective_status || (q.enabled ? "active" : "disabled");
            const curExp = q.expire_at
              ? toLocalDateString(q.expire_at)
              : t("never");
            return (
              <label
                key={q.node_id}
                className={`nqSeatItem${checked ? " selected" : ""}`}
              >
                <input
                  type="checkbox"
                  className="userCheckbox"
                  checked={checked}
                  onChange={() => toggleOne(q.node_id)}
                />
                <div className="nqRowMain">
                  <div className="nqRowTop">
                    <strong>{q.node_name || `#${q.node_id}`}</strong>
                    <Badge className={quotaStatusTone(st)}>
                      {t(`usersUI.status.${st}`, st)}
                    </Badge>
                  </div>
                  <div className="nqRowMeta">
                    <span>
                      {bytes(q.traffic_used)} /{" "}
                      {q.traffic_limit > 0 ? bytes(q.traffic_limit) : "∞"}
                    </span>
                    <span>·</span>
                    <span>
                      {curExp}
                      {checked && (
                        <>
                          {" → "}
                          <strong className="nqNextDate">
                            {nextExpiryLabel(q)}
                          </strong>
                        </>
                      )}
                    </span>
                  </div>
                </div>
              </label>
            );
          })}
        </div>
      </div>
    </Dialog>
  );
}
