import { useMutation } from "@tanstack/react-query";
import {
  AlertTriangle,
  Check,
  Eye,
  Pencil,
  Sparkles,
  UserMinus,
  UserPlus,
  Users,
} from "lucide-react";
import { useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type GroupMembership,
  type MembershipChangePreview,
  type PolicyGroup,
  type User,
  api,
  bytes,
  client,
  useResource,
} from "../../api";
import { ConfirmDialog, EmptyState, ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Dialog,
  Input,
  Label,
  Select,
  Skeleton,
  Switch,
} from "../../components/ui";
import { Expiry } from "./UserViews";
import { invalidateUserData } from "./userOperations";

import { PolicyFields, policyDraft } from "./PolicyFields";
function toLocalDate(seconds: number): string {
  if (!seconds) return "";
  const d = new Date(seconds * 1000);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 10);
}

function fromLocalDate(value: string): number {
  if (!value) return 0;
  const [y, m, d] = value.split("-").map(Number);
  return Math.floor(new Date(y, m - 1, d, 23, 59, 59).getTime() / 1000);
}

function addDaysToDate(current: string, days: number): string {
  const today = new Date();
  today.setHours(0, 0, 0, 0);
  const base = current ? new Date(`${current}T00:00:00`) : today;
  const next = new Date(Math.max(today.getTime(), base.getTime()));
  next.setDate(next.getDate() + days);
  return toLocalDate(next.getTime() / 1000);
}

function membershipTone(st?: string): string {
  switch (st) {
    case "active":
      return "success";
    case "grace":
    case "expired":
      return "warning";
    case "exhausted":
    case "suspended":
      return "danger";
    default:
      return "";
  }
}

function PreviewSummary({ preview }: { preview: MembershipChangePreview }) {
  const { t } = useTranslation();
  return (
    <section className="groupPreviewBox" aria-live="polite">
      <div className="row spread wrap">
        <strong className="row">
          <Sparkles size={14} aria-hidden="true" />
          {t("policyGroups.previewTitle")}
        </strong>
        <div className="row wrap">
          <Badge>
            {t("policyGroups.previewCount", {
              before: preview.before_count,
              after: preview.after_count,
            })}
          </Badge>
          {preview.added_resources.length > 0 && (
            <Badge className="success">+{preview.added_resources.length}</Badge>
          )}
          {preview.removed_resources.length > 0 && (
            <Badge className="danger">
              -{preview.removed_resources.length}
            </Badge>
          )}
        </div>
      </div>

      {preview.group_full && (
        <p className="groupPreviewWarn">
          <AlertTriangle size={14} aria-hidden="true" />
          {t("policyGroups.groupFullHint")}
        </p>
      )}

      {preview.sources.length > 0 && (
        <div className="groupPreviewSection">
          <small className="muted">{t("policyGroups.sourcesAfter")}</small>
          <div className="row wrap">
            {preview.sources.map((src) => (
              <Badge
                key={`${src.kind}-${src.membership_id}-${src.group_id}`}
                className={src.usable ? "info" : "warning"}
              >
                {src.kind === "personal"
                  ? t("policyGroups.personalSource")
                  : src.group_name || `#${src.group_id}`}{" "}
                · {t(`usersUI.status.${src.status}`, src.status)}
              </Badge>
            ))}
          </div>
        </div>
      )}

      {preview.duplicate_routes.length > 0 && (
        <div className="groupPreviewSection">
          <small className="groupPreviewWarn">
            <AlertTriangle size={13} aria-hidden="true" />
            {t("policyGroups.duplicateRoutesHint", {
              count: preview.duplicate_routes.length,
            })}
          </small>
          <ul className="groupDuplicateList">
            {preview.duplicate_routes.map((dup) => (
              <li key={dup.inbound_id}>
                <span>
                  {dup.node_name} / {dup.inbound_name} ({dup.protocol})
                </span>
                <Badge className="info">
                  {t("policyGroups.attributedTo", {
                    source:
                      dup.attribution_source === "personal"
                        ? t("policyGroups.personalSource")
                        : dup.attribution_source,
                  })}
                </Badge>
              </li>
            ))}
          </ul>
        </div>
      )}
    </section>
  );
}

export function EditMembershipModal({
  membership,
  onClose,
  onSaved,
}: {
  membership: GroupMembership;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation();
  const [policy, setPolicy] = useState(() => policyDraft(membership.policy));
  const [original] = useState(membership);
  const [statusVal, setStatusVal] = useState(membership.status);
  const [holdSeat, setHoldSeat] = useState(membership.hold_seat);
  const [expiry, setExpiry] = useState(() => toLocalDate(membership.expire_at));
  const [quotaUnlimited, setQuotaUnlimited] = useState(
    membership.quota_unlimited,
  );
  const [limitGb, setLimitGb] = useState(() =>
    String(membership.traffic_limit / 1024 ** 3),
  );
  const [priority, setPriority] = useState(() =>
    String(membership.priority || 100),
  );
  const [note, setNote] = useState(membership.note ?? "");
  const [resetTraffic, setResetTraffic] = useState(false);
  const [preview, setPreview] = useState<MembershipChangePreview | null>(null);

  const buildPayload = () => ({
    expected_revision: original.revision,
    policy:
      JSON.stringify(policy) !== JSON.stringify(policyDraft(membership.policy))
        ? policy
        : undefined,
    status: statusVal === membership.status ? undefined : statusVal,
    hold_seat: holdSeat === membership.hold_seat ? undefined : holdSeat,
    expire_at:
      expiry === toLocalDate(membership.expire_at)
        ? undefined
        : fromLocalDate(expiry),
    quota_unlimited:
      quotaUnlimited === membership.quota_unlimited
        ? undefined
        : quotaUnlimited,
    traffic_limit:
      quotaUnlimited ||
      (quotaUnlimited === membership.quota_unlimited &&
        Number(limitGb) === membership.traffic_limit / 1024 ** 3)
        ? undefined
        : Math.max(0, Math.round(Number(limitGb) * 1024 ** 3)),
    priority: Math.max(1, Math.min(10000, Number(priority) || 100)),
    reset_traffic: resetTraffic,
    note: note.trim(),
  });

  const runPreview = useMutation({
    mutationFn: () =>
      api<MembershipChangePreview>(
        `memberships/${membership.id}/preview`,
        "POST",
        buildPayload(),
      ),
    onSuccess: setPreview,
    onError: (e) => toast.error(e.message),
  });

  const save = useMutation({
    mutationFn: () =>
      api<GroupMembership>(
        `memberships/${membership.id}`,
        "PUT",
        buildPayload(),
      ),
    onSuccess: async () => {
      await invalidateUserData();
      toast.success(t("saved"));
      onSaved();
      onClose();
    },
    onError: (e) => toast.error(e.message),
  });

  return (
    <Dialog
      variant="modal"
      size="md"
      title={t("policyGroups.editMemberTitle", {
        name: [
          membership.username || `#${membership.user_id}`,
          membership.group_name,
        ]
          .filter(Boolean)
          .join(" · "),
      })}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button
            className="subtle"
            disabled={runPreview.isPending}
            onClick={() => runPreview.mutate()}
          >
            <Eye size={14} aria-hidden="true" />
            {t("policyGroups.previewAction")}
          </Button>
          <Button
            className="primary"
            disabled={
              save.isPending || original.revision !== membership.revision
            }
            onClick={() => save.mutate()}
          >
            {t("save")}
          </Button>
        </>
      }
    >
      <div className="stack" onChange={() => setPreview(null)}>
        {original.revision !== membership.revision && (
          <p role="alert">{t("usersUI.form.memberConflict")}</p>
        )}
        <div className="formGrid">
          <Label>
            {t("policyGroups.memberStatus")}
            <Select
              value={statusVal}
              onChange={(e) => setStatusVal(e.target.value)}
            >
              {membership.status === "pending_payment" && (
                <option value="pending_payment">
                  {t("usersUI.status.pending_payment")}
                </option>
              )}
              <option value="active">{t("usersUI.status.active")}</option>
              <option value="suspended">{t("usersUI.status.suspended")}</option>
            </Select>
          </Label>
          <Label>
            {t("policyGroups.priority")}
            <Input
              type="number"
              min={1}
              max={10000}
              value={priority}
              onChange={(e) => setPriority(e.target.value)}
            />
          </Label>
        </div>

        {statusVal === "suspended" && (
          <Label className="row wrap">
            <Switch
              checked={holdSeat}
              onChange={(e) => setHoldSeat(e.target.checked)}
            />
            {t("policyGroups.holdSeat")}
          </Label>
        )}

        <div className="stack">
          <Label>
            {t("expire_at")}
            <Input
              type="date"
              value={expiry}
              onChange={(e) => setExpiry(e.target.value)}
            />
          </Label>
          <div className="row wrap">
            <Button
              type="button"
              className="sm subtle"
              onClick={() => setExpiry(addDaysToDate(expiry, 30))}
            >
              +30d
            </Button>
            <Button
              type="button"
              className="sm subtle"
              onClick={() => setExpiry(addDaysToDate(expiry, 90))}
            >
              +90d
            </Button>
            <Button
              type="button"
              className="sm subtle"
              onClick={() => setExpiry(addDaysToDate(expiry, 365))}
            >
              +1y
            </Button>
            {expiry && (
              <Button
                type="button"
                className="sm ghost"
                onClick={() => setExpiry("")}
              >
                {t("never")}
              </Button>
            )}
          </div>
        </div>

        <div className="formGrid">
          <Label className="row wrap">
            <Switch
              checked={quotaUnlimited}
              onChange={(e) => setQuotaUnlimited(e.target.checked)}
            />
            {t("unlimited")}
          </Label>
          {!quotaUnlimited && (
            <Label>
              {t("usersUI.form.limit")}
              <Input
                type="number"
                min={0}
                step="any"
                value={limitGb}
                onChange={(e) => setLimitGb(e.target.value)}
              />
            </Label>
          )}
        </div>

        <Label className="row wrap">
          <Switch
            checked={resetTraffic}
            onChange={(e) => setResetTraffic(e.target.checked)}
          />
          {t("policyGroups.resetMemberTraffic", {
            used: bytes(membership.traffic_used),
          })}
        </Label>

        <Label>
          {t("remark")}
          <Input value={note} onChange={(e) => setNote(e.target.value)} />
        </Label>

        <details className="userPolicyExclusions">
          <summary>{t("usersUI.form.tabs.policyGuard")}</summary>
          <section className="userFormSection">
            <PolicyFields
              policy={policy}
              set={(p) => {
                setPolicy(p);
                setPreview(null);
              }}
            />
          </section>
        </details>
        {preview && <PreviewSummary preview={preview} />}
      </div>
    </Dialog>
  );
}

export function GroupMembersModal({
  group,
  onClose,
}: {
  group: PolicyGroup;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const [includeLeft, setIncludeLeft] = useState(false);
  const membersKey = `policy-groups/${group.id}/members${includeLeft ? "?include_left=1" : ""}`;
  const members = useResource<GroupMembership[]>(membersKey);
  const users = useResource<User[]>("users");

  const [selectedUserId, setSelectedUserId] = useState("");
  const [expiry, setExpiry] = useState("");
  const [priority, setPriority] = useState("100");
  const [personalAction, setPersonalAction] = useState<"transfer" | "keep">(
    "transfer",
  );
  const [transferUsage, setTransferUsage] = useState(true);
  const [preview, setPreview] = useState<MembershipChangePreview | null>(null);
  const [editingMember, setEditingMember] = useState<GroupMembership | null>(
    null,
  );
  const [removingMember, setRemovingMember] = useState<GroupMembership | null>(
    null,
  );
  const addRequestId = useRef("");

  const resetDraftPreview = () => {
    setPreview(null);
    addRequestId.current = "";
  };

  const currentMemberUserIDs = useMemo(
    () =>
      new Set(
        (members.data ?? [])
          .filter((m) => m.status !== "left")
          .map((m) => m.user_id),
      ),
    [members.data],
  );

  const availableUsers = useMemo(
    () => (users.data ?? []).filter((u) => !currentMemberUserIDs.has(u.id)),
    [users.data, currentMemberUserIDs],
  );

  const selectedUser = useMemo(
    () => availableUsers.find((u) => String(u.id) === selectedUserId),
    [availableUsers, selectedUserId],
  );

  const selectedHasPersonal = Boolean(
    selectedUser && !selectedUser.personal_access_disabled,
  );

  const buildAddPayload = () => ({
    user_id: Number(selectedUserId),
    personal_access_action: selectedHasPersonal ? personalAction : "transfer",
    transfer_usage:
      selectedHasPersonal && personalAction === "transfer" && transferUsage,
    expire_at: expiry ? fromLocalDate(expiry) : 0,
    priority: Math.max(1, Math.min(10000, Number(priority) || 100)),
  });

  const previewAdd = useMutation({
    mutationFn: () =>
      api<MembershipChangePreview>(
        `policy-groups/${group.id}/members/preview`,
        "POST",
        buildAddPayload(),
      ),
    onSuccess: setPreview,
    onError: (e) => toast.error(e.message),
  });

  const refreshAll = async () => {
    await Promise.all([
      invalidateUserData(),
      client.invalidateQueries({ queryKey: [membersKey] }),
      client.invalidateQueries({
        queryKey: [`policy-groups/${group.id}/members`],
      }),
      client.invalidateQueries({
        queryKey: [`policy-groups/${group.id}/members?include_left=1`],
      }),
    ]);
  };

  const addMember = useMutation({
    mutationFn: () => {
      if (!addRequestId.current) {
        addRequestId.current =
          typeof crypto !== "undefined" && "randomUUID" in crypto
            ? crypto.randomUUID()
            : `add-${group.id}-${selectedUserId}-${Date.now()}`;
      }
      return api<GroupMembership>(`policy-groups/${group.id}/members`, "POST", {
        ...buildAddPayload(),
        request_id: addRequestId.current,
      });
    },
    onSuccess: async () => {
      setSelectedUserId("");
      setExpiry("");
      setPriority("100");
      setPreview(null);
      addRequestId.current = "";
      await refreshAll();
      toast.success(t("policyGroups.memberAdded"));
    },
    onError: (e) => toast.error(e.message),
  });

  const removeMember = useMutation({
    mutationFn: (m: GroupMembership) =>
      api(`memberships/${m.id}?expected_revision=${m.revision}`, "DELETE"),
    onSuccess: async () => {
      setRemovingMember(null);
      await refreshAll();
      toast.success(t("policyGroups.memberRemoved"));
    },
    onError: (e) => toast.error(e.message),
  });

  const occupied =
    (members.data ?? []).filter((m) => m.status !== "left" && m.occupies_seat)
      .length ||
    group.occupied_seats ||
    0;
  const maxMembers = group.max_members ?? 0;
  const full = maxMembers > 0 && occupied >= maxMembers;

  return (
    <Dialog
      variant="modal"
      size="lg"
      className="userModalDialog"
      title={t("policyGroups.manageMembersTitle", { name: group.name })}
      onClose={onClose}
      footer={<Button onClick={onClose}>{t("close")}</Button>}
    >
      <div className="stack">
        <div className="row spread wrap">
          <div className="row wrap">
            <Badge className={full ? "danger" : "info"}>
              <Users size={12} aria-hidden="true" />
              {maxMembers > 0
                ? t("policyGroups.seatsUsed", {
                    occupied,
                    max: maxMembers,
                  })
                : t("policyGroups.members", {
                    count:
                      members.data?.filter((m) => m.status !== "left").length ??
                      group.user_count ??
                      0,
                  })}
            </Badge>
            {group.archived && (
              <Badge className="warning">{t("policyGroups.archived")}</Badge>
            )}
          </div>
          <Label className="row">
            <Switch
              checked={includeLeft}
              onChange={(e) => setIncludeLeft(e.target.checked)}
            />
            {t("policyGroups.showLeftHistory")}
          </Label>
        </div>

        {!group.archived && (
          <section className="groupAddMemberCard">
            <h3 className="row">
              <UserPlus size={15} aria-hidden="true" />
              {t("policyGroups.addExistingUser")}
            </h3>
            <div className="formGrid">
              <Label>
                {t("policyGroups.selectUser")}
                <Select
                  value={selectedUserId}
                  disabled={full || addMember.isPending}
                  onChange={(e) => {
                    setSelectedUserId(e.target.value);
                    resetDraftPreview();
                  }}
                >
                  <option value="">
                    {availableUsers.length
                      ? t("policyGroups.chooseUserPlaceholder")
                      : t("policyGroups.noAvailableUsers")}
                  </option>
                  {availableUsers.map((u) => (
                    <option key={u.id} value={String(u.id)}>
                      {u.username}
                      {u.memberships?.length
                        ? ` (${u.memberships.map((m) => m.group_name).join(", ")})`
                        : ""}
                    </option>
                  ))}
                </Select>
              </Label>
              <Label>
                {t("expire_at")}
                <Input
                  type="date"
                  value={expiry}
                  disabled={!selectedUserId || full}
                  onChange={(e) => {
                    setExpiry(e.target.value);
                    resetDraftPreview();
                  }}
                />
              </Label>
              <Label>
                {t("policyGroups.priority")}
                <Input
                  type="number"
                  min={1}
                  max={10000}
                  value={priority}
                  disabled={!selectedUserId || full}
                  onChange={(e) => {
                    setPriority(e.target.value);
                    resetDraftPreview();
                  }}
                />
              </Label>
            </div>

            {selectedHasPersonal && (
              <div className="groupPersonalChoice">
                <Label>
                  {t("policyGroups.personalAccessHandling")}
                  <Select
                    value={personalAction}
                    onChange={(e) => {
                      setPersonalAction(e.target.value as "transfer" | "keep");
                      resetDraftPreview();
                    }}
                  >
                    <option value="transfer">
                      {t("policyGroups.personalTransfer")}
                    </option>
                    <option value="keep">
                      {t("policyGroups.personalKeep")}
                    </option>
                  </Select>
                </Label>
                {personalAction === "transfer" && (
                  <Label className="row wrap">
                    <Switch
                      checked={transferUsage}
                      onChange={(e) => {
                        setTransferUsage(e.target.checked);
                        resetDraftPreview();
                      }}
                    />
                    {t("policyGroups.transferUsage")}
                  </Label>
                )}
              </div>
            )}

            <div className="row wrap">
              <Button
                className="subtle sm"
                disabled={!selectedUserId || previewAdd.isPending}
                onClick={() => previewAdd.mutate()}
              >
                <Eye size={13} aria-hidden="true" />
                {t("policyGroups.previewAction")}
              </Button>
              <Button
                className="primary sm"
                disabled={!selectedUserId || full || addMember.isPending}
                onClick={() => addMember.mutate()}
              >
                <Check size={13} aria-hidden="true" />
                {t("policyGroups.confirmAddMember")}
              </Button>
            </div>

            {preview && <PreviewSummary preview={preview} />}
          </section>
        )}

        {members.error ? (
          <ErrorState error={members.error} retry={members.refetch} />
        ) : !members.data ? (
          <Skeleton />
        ) : members.data.length === 0 ? (
          <EmptyState
            title={t("policyGroups.emptyMembers")}
            desc={t("policyGroups.emptyMembersHint")}
          />
        ) : (
          <div className="groupMembersList">
            {members.data.map((m) => {
              const eff = m.effective_status || m.status;
              const isLeft = m.status === "left";
              return (
                <div
                  key={m.id}
                  className={`groupMemberRow${isLeft ? " isLeft" : ""}`}
                >
                  <div className="groupMemberMain">
                    <div className="row wrap">
                      <strong>{m.username || `#${m.user_id}`}</strong>
                      <Badge className={membershipTone(eff)}>
                        {t(`usersUI.status.${eff}`, eff)}
                      </Badge>
                      {m.source === "legacy_compat" && (
                        <Badge>{t("policyGroups.compatBadge")}</Badge>
                      )}
                      {(m.policy_customized || m.quota_customized) && (
                        <Badge className="warning">
                          {t("policyGroups.customOverride")}
                        </Badge>
                      )}
                    </div>
                    <div className="groupMemberMeta muted">
                      <span>
                        {bytes(m.traffic_used)} /{" "}
                        {m.quota_unlimited
                          ? t("unlimited")
                          : bytes(m.traffic_limit)}
                      </span>
                      <span>·</span>
                      <Expiry seconds={m.expire_at} />
                      <span>·</span>
                      <span>
                        {t("policyGroups.priorityShort", {
                          priority: m.priority,
                        })}
                      </span>
                    </div>
                  </div>
                  {!isLeft && (
                    <div className="row wrap">
                      <Button
                        className="sm"
                        onClick={() => setEditingMember(m)}
                      >
                        <Pencil size={13} aria-hidden="true" />
                        {t("edit")}
                      </Button>
                      <Button
                        className="sm danger"
                        onClick={() => setRemovingMember(m)}
                      >
                        <UserMinus size={13} aria-hidden="true" />
                        {t("policyGroups.removeMember")}
                      </Button>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {editingMember && (
        <EditMembershipModal
          membership={editingMember}
          onClose={() => setEditingMember(null)}
          onSaved={() => void refreshAll()}
        />
      )}
      {removingMember && (
        <ConfirmDialog
          variant="danger"
          title={t("policyGroups.removeMember")}
          confirmLabel={t("policyGroups.removeMember")}
          message={t("policyGroups.confirmRemoveMember", {
            user: removingMember.username || `#${removingMember.user_id}`,
            group: group.name,
          })}
          busy={removeMember.isPending}
          onClose={() => setRemovingMember(null)}
          onConfirm={() => removeMember.mutate(removingMember)}
        />
      )}
    </Dialog>
  );
}
