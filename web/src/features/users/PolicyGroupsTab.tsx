import { useMutation, useQuery } from "@tanstack/react-query";
import {
  Archive,
  ArchiveRestore,
  Eye,
  Layers,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
  Users,
} from "lucide-react";
import { useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type GroupApplyPreview,
  type PolicyGroup,
  type PolicyGroupAccessPreview,
  api,
  bytes,
  client,
  useResource,
} from "../../api";
import { ConfirmDialog, EmptyState, ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Card,
  Dialog,
  Input,
  Label,
  Select,
  Skeleton,
  Switch,
} from "../../components/ui";
import { ConfigHistoryModal } from "../revisions/ConfigHistoryModal";
import { GroupMembersModal } from "./GroupMembersModal";
import { PolicyFields, policyDraft } from "./PolicyFields";
import { invalidateUserData } from "./userOperations";

const GROUP_COLORS = [
  "#2563eb",
  "#16a34a",
  "#d97706",
  "#dc2626",
  "#7c3aed",
  "#0891b2",
  "#db2777",
] as const;

function PolicyGroupFormModal({
  group,
  onClose,
}: {
  group?: PolicyGroup;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const formId = useId();
  const [activeTab, setActiveTab] = useState<"basic" | "policy">("basic");
  const [name, setName] = useState(group?.name ?? "");
  const [description, setDescription] = useState(group?.description ?? "");
  const [color, setColor] = useState(group?.color ?? GROUP_COLORS[0]);
  const [maxMembers, setMaxMembers] = useState(() =>
    String(group?.max_members ?? 0),
  );
  const [graceDays, setGraceDays] = useState(() =>
    String(group?.grace_days ?? 0),
  );
  const [limitGb, setLimitGb] = useState(() =>
    String((group?.traffic_limit ?? 0) / 1024 ** 3),
  );
  const [resetDay, setResetDay] = useState(() => String(group?.reset_day ?? 1));
  const [policy, setPolicy] = useState(() => policyDraft(group?.policy));
  const [accessPreview, setAccessPreview] =
    useState<PolicyGroupAccessPreview | null>(null);

  const previewAccess = useMutation({
    mutationFn: () =>
      api<PolicyGroupAccessPreview>(
        `policy-groups/${group?.id}/preview-access`,
        "POST",
        { policy },
      ),
    onSuccess: setAccessPreview,
    onError: (e) => toast.error(e.message),
  });

  const save = useMutation({
    mutationFn: () =>
      api<PolicyGroup>(
        group ? `policy-groups/${group.id}` : "policy-groups",
        group ? "PUT" : "POST",
        {
          name: name.trim(),
          description: description.trim(),
          color,
          max_members: Math.max(0, Number(maxMembers) || 0),
          grace_days: Math.max(0, Math.min(365, Number(graceDays) || 0)),
          traffic_limit: Math.round(Number(limitGb) * 1024 ** 3),
          reset_day: Number(resetDay) || 0,
          expected_revision: group?.revision,
          policy,
        },
      ),
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ["policy-groups"] }),
        client.invalidateQueries({
          queryKey: ["policy-groups?include_archived=1"],
        }),
      ]);
      toast.success(t("saved"));
      onClose();
    },
    onError: (e) => toast.error(e.message),
  });

  return (
    <Dialog
      variant="modal"
      size="lg"
      className="userModalDialog"
      title={t(group ? "policyGroups.edit" : "policyGroups.create")}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("cancel")}</Button>
          {group && (
            <Button
              className="subtle"
              disabled={previewAccess.isPending}
              onClick={() => previewAccess.mutate()}
            >
              <Eye size={14} aria-hidden="true" />
              {t("policyGroups.previewSample")}
            </Button>
          )}
          <Button
            type="submit"
            form={formId}
            className="primary"
            disabled={!name.trim() || save.isPending}
          >
            {t("save")}
          </Button>
        </>
      }
    >
      <div className="userModalTabs" role="tablist">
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
        </button>
      </div>
      <form
        id={formId}
        noValidate
        className="userForm"
        onSubmit={(e) => {
          e.preventDefault();
          if (!name.trim()) {
            setActiveTab("basic");
            toast.error(t("validation.name"));
            return;
          }
          save.mutate();
        }}
      >
        <div className="userFormBody">
          {activeTab === "basic" ? (
            <>
              <section className="userFormSection">
                <h3>{t("usersUI.form.basic")}</h3>
                <Label>
                  {t("name")}
                  <Input
                    required
                    value={name}
                    placeholder={t("policyGroups.namePlaceholder")}
                    onChange={(e) => setName(e.target.value)}
                  />
                </Label>
                <Label>
                  {t("remark")}
                  <Input
                    value={description}
                    placeholder={t("policyGroups.descPlaceholder")}
                    onChange={(e) => setDescription(e.target.value)}
                  />
                </Label>
                <div className="formGrid">
                  <Label>
                    {t("policyGroups.maxMembers")}
                    <Input
                      type="number"
                      min={0}
                      value={maxMembers}
                      onChange={(e) => setMaxMembers(e.target.value)}
                    />
                  </Label>
                  <Label>
                    {t("policyGroups.graceDays")}
                    <Input
                      type="number"
                      min={0}
                      max={365}
                      value={graceDays}
                      onChange={(e) => setGraceDays(e.target.value)}
                    />
                  </Label>
                </div>
                <div className="groupColorPicker">
                  <span className="muted">{t("policyGroups.color")}</span>
                  <div className="row wrap">
                    {GROUP_COLORS.map((c) => (
                      <button
                        key={c}
                        type="button"
                        className={`groupColorSwatch${color === c ? " active" : ""}`}
                        style={{ backgroundColor: c }}
                        aria-label={c}
                        aria-pressed={color === c}
                        onClick={() => setColor(c)}
                      />
                    ))}
                  </div>
                </div>
              </section>
              <section className="userFormSection">
                <h3>{t("usersUI.form.quota")}</h3>
                <div className="formGrid">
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
                  <Label>
                    {t("usersUI.form.resetDay")}
                    <Input
                      type="number"
                      min={0}
                      max={31}
                      value={resetDay}
                      onChange={(e) => setResetDay(e.target.value)}
                    />
                  </Label>
                </div>
              </section>
            </>
          ) : (
            <section className="userFormSection">
              <PolicyFields policy={policy} set={setPolicy} />
            </section>
          )}
          {accessPreview && (
            <div className="groupPreviewBox">
              <strong>
                {t("policyGroups.sampleAccessResult", {
                  total: accessPreview.total_count,
                  managed: accessPreview.managed_count,
                  external: accessPreview.external_count,
                  relays: accessPreview.relay_count,
                })}
              </strong>
            </div>
          )}
        </div>
      </form>
    </Dialog>
  );
}

export function PolicyGroupsTab() {
  const { t } = useTranslation();
  const [showArchived, setShowArchived] = useState(false);
  const queryKey = showArchived
    ? "policy-groups?include_archived=1"
    : "policy-groups";
  const groups = useResource<PolicyGroup[]>(queryKey);
  const [editing, setEditing] = useState<PolicyGroup | "new" | null>(null);
  const [managingMembers, setManagingMembers] = useState<PolicyGroup | null>(
    null,
  );
  const [historyGroup, setHistoryGroup] = useState<PolicyGroup | null>(null);
  const [deleting, setDeleting] = useState<PolicyGroup | null>(null);

  const [applying, setApplying] = useState<PolicyGroup | null>(null);
  const [applyScope, setApplyScope] = useState<"inherited" | "all">(
    "inherited",
  );
  const [includeQuota, setIncludeQuota] = useState(false);
  const applyOptions = { scope: applyScope, include_quota: includeQuota };
  const impact = useQuery({
    queryKey: ["group-apply-preview", applying?.id, applyScope, includeQuota],
    enabled: !!applying,
    gcTime: 0,
    retry: false,
    queryFn: async () => {
      const result = await api<GroupApplyPreview>(
        `policy-groups/${applying?.id}/apply/preview`,
        "POST",
        applyOptions,
      );
      if (
        result.group_id !== applying?.id ||
        result.scope !== applyScope ||
        result.include_quota !== includeQuota
      ) {
        throw new Error(t("failed"));
      }
      return result;
    },
  });
  const applyPreview =
    impact.isSuccess && !impact.isFetching ? impact.data : undefined;

  const applyAll = useMutation({
    mutationFn: (reviewed: GroupApplyPreview) =>
      api<{ updated: number }>(
        `policy-groups/${reviewed.group_id}/apply`,
        "POST",
        {
          scope: reviewed.scope,
          include_quota: reviewed.include_quota,
        },
      ),
    onSuccess: async (res) => {
      setApplying(null);
      await invalidateUserData();
      toast.success(t("policyGroups.applied", { count: res.updated }));
    },
    onError: (e) => toast.error(e.message),
  });

  const archiveToggle = useMutation({
    mutationFn: (pg: PolicyGroup) =>
      api<PolicyGroup>(`policy-groups/${pg.id}/archive`, "POST", {
        archived: !pg.archived,
      }),
    onSuccess: async () => {
      await invalidateUserData();
      toast.success(t("saved"));
    },
    onError: (e) => toast.error(e.message),
  });

  const remove = useMutation({
    mutationFn: (id: number) => api(`policy-groups/${id}`, "DELETE"),
    onSuccess: async () => {
      setDeleting(null);
      await invalidateUserData();
      toast.success(t("deleted"));
    },
    onError: (e) => toast.error(e.message),
  });

  if (groups.error)
    return <ErrorState error={groups.error} retry={groups.refetch} />;
  if (!groups.data) return <Skeleton />;

  return (
    <div className="stack">
      <div className="row spread wrap">
        <p className="muted">{t("policyGroups.subtitle")}</p>
        <div className="row wrap">
          <Label className="row">
            <Switch
              checked={showArchived}
              onChange={(e) => setShowArchived(e.target.checked)}
            />
            {t("policyGroups.showArchived")}
          </Label>
          <Button className="primary sm" onClick={() => setEditing("new")}>
            <Plus size={14} aria-hidden="true" />
            {t("policyGroups.create")}
          </Button>
        </div>
      </div>

      {groups.data.length === 0 ? (
        <EmptyState
          title={t("policyGroups.empty")}
          desc={t("policyGroups.emptyHint")}
        >
          <Button className="primary" onClick={() => setEditing("new")}>
            <Plus size={14} aria-hidden="true" />
            {t("policyGroups.create")}
          </Button>
        </EmptyState>
      ) : (
        <div className="managementGrid usersGrid">
          {groups.data.map((pg) => {
            const occupied = pg.occupied_seats ?? pg.user_count ?? 0;
            const maxMembers = pg.max_members ?? 0;
            const remaining =
              maxMembers > 0 ? Math.max(0, maxMembers - occupied) : null;
            return (
              <Card key={pg.id} className="policyGroupCard">
                <header className="row spread wrap">
                  <div className="row wrap">
                    <span
                      className="groupColorDot"
                      style={{ backgroundColor: pg.color || "var(--primary)" }}
                      aria-hidden="true"
                    />
                    <Layers size={15} aria-hidden="true" />
                    <strong>{pg.name}</strong>
                    {pg.archived && (
                      <Badge className="warning">
                        {t("policyGroups.archived")}
                      </Badge>
                    )}
                  </div>
                  <Badge
                    className={
                      remaining === 0 && maxMembers > 0 ? "danger" : "info"
                    }
                  >
                    <Users size={11} aria-hidden="true" />
                    {maxMembers > 0
                      ? t("policyGroups.seatsUsed", {
                          occupied,
                          max: maxMembers,
                        })
                      : t("policyGroups.members", {
                          count: pg.user_count ?? 0,
                        })}
                  </Badge>
                </header>
                {pg.description && <p className="muted">{pg.description}</p>}
                <div className="row wrap">
                  {remaining !== null && (
                    <Badge className={remaining === 0 ? "danger" : "success"}>
                      {t("policyGroups.seatsRemaining", { count: remaining })}
                    </Badge>
                  )}
                  <Badge>
                    {pg.traffic_limit > 0
                      ? bytes(pg.traffic_limit)
                      : t("unlimited")}
                  </Badge>
                  <Badge>
                    {pg.reset_day
                      ? t("usersUI.display.resetDay", { day: pg.reset_day })
                      : t("usersUI.display.noReset")}
                  </Badge>
                  <Badge>
                    {pg.policy.mode === "filtered"
                      ? t("usersUI.form.filtered")
                      : t("usersUI.form.allNodes")}
                  </Badge>
                  {(pg.grace_days ?? 0) > 0 && (
                    <Badge>
                      {t("policyGroups.graceDaysBadge", {
                        days: pg.grace_days,
                      })}
                    </Badge>
                  )}
                  {(pg.policy.max_online_ips ?? 0) > 0 && (
                    <Badge className="warning">
                      {t("usersUI.ipGuard.limitBadge", {
                        count: pg.policy.max_online_ips,
                      })}
                    </Badge>
                  )}
                </div>
                <footer className="row wrap">
                  <Button
                    className="primary sm"
                    onClick={() => setManagingMembers(pg)}
                  >
                    <Users size={13} aria-hidden="true" />
                    {t("policyGroups.manageMembers")}
                  </Button>
                  <Button className="sm" onClick={() => setHistoryGroup(pg)}>
                    {t("revisions.action")}
                  </Button>
                  <Button
                    className="subtle sm"
                    disabled={applyAll.isPending || !(pg.user_count ?? 0)}
                    onClick={() => {
                      setApplyScope("inherited");
                      setIncludeQuota(false);
                      setApplying(pg);
                    }}
                  >
                    <RefreshCw size={13} aria-hidden="true" />
                    {t("policyGroups.syncMembers")}
                  </Button>
                  <Button className="sm" onClick={() => setEditing(pg)}>
                    <Pencil size={13} aria-hidden="true" />
                    {t("edit")}
                  </Button>
                  <Button
                    className="sm"
                    disabled={archiveToggle.isPending}
                    onClick={() => archiveToggle.mutate(pg)}
                  >
                    {pg.archived ? (
                      <ArchiveRestore size={13} aria-hidden="true" />
                    ) : (
                      <Archive size={13} aria-hidden="true" />
                    )}
                    {t(
                      pg.archived
                        ? "policyGroups.unarchive"
                        : "policyGroups.archive",
                    )}
                  </Button>
                  <Button className="danger sm" onClick={() => setDeleting(pg)}>
                    <Trash2 size={13} aria-hidden="true" />
                    {t("delete")}
                  </Button>
                </footer>
              </Card>
            );
          })}
        </div>
      )}

      {editing && (
        <PolicyGroupFormModal
          group={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
        />
      )}
      {managingMembers && (
        <GroupMembersModal
          group={managingMembers}
          onClose={() => setManagingMembers(null)}
        />
      )}
      {historyGroup && (
        <ConfigHistoryModal
          objectType="policy_group"
          objectId={historyGroup.id}
          title={historyGroup.name}
          invalidateKeys={["policy-groups"]}
          onClose={() => setHistoryGroup(null)}
        />
      )}
      {applying && (
        <ConfirmDialog
          title={t("policyGroups.syncMembers")}
          message={t("policyGroups.confirmSync", {
            name: applying.name,
            count: applying.user_count ?? 0,
          })}
          confirmLabel={t("policyGroups.syncMembers")}
          busy={applyAll.isPending}
          disabled={!applyPreview}
          onClose={() => setApplying(null)}
          onConfirm={() => applyPreview && applyAll.mutate(applyPreview)}
        >
          <div className="stack">
            <Label>
              {t("policyGroups.syncScopeLabel")}
              <Select
                value={applyScope}
                disabled={applyAll.isPending}
                onChange={(e) =>
                  setApplyScope(e.target.value as "inherited" | "all")
                }
              >
                <option value="inherited">
                  {t("policyGroups.syncScopeInherited")}
                </option>
                <option value="all">{t("policyGroups.syncScopeAll")}</option>
              </Select>
            </Label>
            <Label className="row wrap">
              <Switch
                disabled={applyAll.isPending}
                checked={includeQuota}
                onChange={(e) => setIncludeQuota(e.target.checked)}
              />
              {t("policyGroups.includeQuota", {
                quota: applying.traffic_limit
                  ? bytes(applying.traffic_limit)
                  : t("unlimited"),
                day: applying.reset_day || t("disabled"),
              })}
            </Label>
            {impact.error && (
              <ErrorState error={impact.error} retry={impact.refetch} />
            )}
            {impact.isFetching && <Skeleton />}
            {applyPreview && (
              <div className="groupPreviewBox">
                <small>
                  {t("policyGroups.syncPreviewSummary", {
                    affected: applyPreview.affected_members,
                    skipped: applyPreview.skipped_overrides,
                  })}
                </small>
              </div>
            )}
          </div>
        </ConfirmDialog>
      )}
      {deleting && (
        <ConfirmDialog
          variant="danger"
          title={t("delete")}
          confirmLabel={t("delete")}
          message={t("confirmAction", {
            action: t("delete"),
            name: deleting.name,
          })}
          busy={remove.isPending}
          onClose={() => setDeleting(null)}
          onConfirm={() => remove.mutate(deleting.id)}
        />
      )}
    </div>
  );
}
