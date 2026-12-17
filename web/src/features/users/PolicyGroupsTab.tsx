import { useMutation } from "@tanstack/react-query";
import { Layers, Pencil, Plus, RefreshCw, Trash2, Users } from "lucide-react";
import { useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { type PolicyGroup, api, bytes, client, useResource } from "../../api";
import { ConfirmDialog, EmptyState, ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Card,
  Dialog,
  Input,
  Label,
  Skeleton,
  Switch,
} from "../../components/ui";
import { PolicyFields, policyDraft } from "./UserForm";
import { invalidateUserData } from "./userOperations";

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
  const [limitGb, setLimitGb] = useState(() =>
    String((group?.traffic_limit ?? 0) / 1024 ** 3),
  );
  const [resetDay, setResetDay] = useState(() => String(group?.reset_day ?? 1));
  const [policy, setPolicy] = useState(() => policyDraft(group?.policy));

  const save = useMutation({
    mutationFn: () =>
      api<PolicyGroup>(
        group ? `policy-groups/${group.id}` : "policy-groups",
        group ? "PUT" : "POST",
        {
          name: name.trim(),
          description: description.trim(),
          traffic_limit: Math.round(Number(limitGb) * 1024 ** 3),
          reset_day: Number(resetDay) || 0,
          policy,
        },
      ),
    onSuccess: async () => {
      await client.invalidateQueries({ queryKey: ["policy-groups"] });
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
        </div>
      </form>
    </Dialog>
  );
}

export function PolicyGroupsTab() {
  const { t } = useTranslation();
  const groups = useResource<PolicyGroup[]>("policy-groups");
  const [editing, setEditing] = useState<PolicyGroup | "new" | null>(null);
  const [deleting, setDeleting] = useState<PolicyGroup | null>(null);

  const [applying, setApplying] = useState<PolicyGroup | null>(null);
  const [includeQuota, setIncludeQuota] = useState(false);
  const applyAll = useMutation({
    mutationFn: (id: number) =>
      api<{ updated: number }>(`policy-groups/${id}/apply`, "POST", {
        include_quota: includeQuota,
      }),
    onSuccess: async (res) => {
      setApplying(null);
      await Promise.all([
        invalidateUserData(),
        client.invalidateQueries({ queryKey: ["policy-groups"] }),
      ]);
      toast.success(t("policyGroups.applied", { count: res.updated }));
    },
    onError: (e) => toast.error(e.message),
  });

  const remove = useMutation({
    mutationFn: (id: number) => api(`policy-groups/${id}`, "DELETE"),
    onSuccess: async () => {
      setDeleting(null);
      await Promise.all([
        invalidateUserData(),
        client.invalidateQueries({ queryKey: ["policy-groups"] }),
      ]);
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
        <Button className="primary sm" onClick={() => setEditing("new")}>
          <Plus size={14} aria-hidden="true" />
          {t("policyGroups.create")}
        </Button>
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
          {groups.data.map((pg) => (
            <Card key={pg.id} className="policyGroupCard">
              <header className="row spread wrap">
                <div className="row wrap">
                  <Layers size={16} aria-hidden="true" />
                  <strong>{pg.name}</strong>
                </div>
                <Badge className="info">
                  <Users size={11} aria-hidden="true" />
                  {t("policyGroups.members", { count: pg.user_count ?? 0 })}
                </Badge>
              </header>
              {pg.description && <p className="muted">{pg.description}</p>}
              <div className="row wrap">
                <Badge>
                  {pg.traffic_limit > 0
                    ? bytes(pg.traffic_limit)
                    : t("unlimited")}
                </Badge>
                <Badge>
                  {pg.policy.mode === "filtered"
                    ? t("usersUI.form.filtered")
                    : t("usersUI.form.allNodes")}
                </Badge>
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
                  className="subtle sm"
                  disabled={applyAll.isPending || !(pg.user_count ?? 0)}
                  onClick={() => {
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
                <Button className="danger sm" onClick={() => setDeleting(pg)}>
                  <Trash2 size={13} aria-hidden="true" />
                  {t("delete")}
                </Button>
              </footer>
            </Card>
          ))}
        </div>
      )}

      {editing && (
        <PolicyGroupFormModal
          group={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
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
          onClose={() => setApplying(null)}
          onConfirm={() => applyAll.mutate(applying.id)}
        >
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
