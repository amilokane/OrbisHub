import { useMutation } from "@tanstack/react-query";
import { Eye, EyeOff } from "lucide-react";
import { useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type GroupMembership,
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
  Label,
  Select,
  Switch,
} from "../../components/ui";
import { useWrite } from "../subscription";
import { EditMembershipModal } from "./GroupMembersModal";
import { AirportExclusions, PolicyFields, policyDraft } from "./PolicyFields";
import { UserShareModal } from "./UserShareModal";
import {
  type RenewalTerm,
  invalidateUserData,
  renewalTerms,
} from "./userOperations";

const quotaPresets = [0, 100, 200, 500, 1024] as const;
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
}: { user: User; onUpdated: (time: string) => void }) {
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
    <section className="userFormSection">
      <h3>{t("usersUI.form.credentials", "Connection credentials")}</h3>
      <div className="userFormField">
        <label htmlFor="user-uuid">{t("externalNodes.uuid")}</label>
        <div className="userCredentialRow">
          <input
            id="user-uuid"
            type={showUUID ? "text" : "password"}
            autoComplete="off"
            value={credentials.uuid}
            readOnly
          />
          <Button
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
      <div className="userFormField">
        <label htmlFor="user-password">{t("password")}</label>
        <div className="userCredentialRow">
          <input
            id="user-password"
            type={showPassword ? "text" : "password"}
            autoComplete="off"
            value={credentials.password}
            readOnly
          />
          <Button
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
      {confirming && (
        <p>
          {t("confirmResetCredentials", {
            name: user.username,
            defaultValue:
              "Reset the UUID and password for {{name}}? Existing connections will be disconnected. Clients must refresh their subscriptions.",
          })}
        </p>
      )}
      <div className="row">
        {confirming && (
          <Button
            disabled={reset.isPending}
            onClick={() => setConfirming(false)}
          >
            {t("cancel")}
          </Button>
        )}
        <Button
          className={confirming ? "danger" : "sm"}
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
  const [activeTab, setActiveTab] = useState<
    "basic" | "policy" | "credentials"
  >("basic");
  const write = useWrite("users", () => {
    void invalidateUserData();
    onClose();
  });
  const groups = useResource<PolicyGroup[]>("policy-groups");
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
  const memberships = u?.memberships?.filter((m) => m.status !== "left") ?? [];
  const legacy =
    memberships.length === 1 && memberships[0].quota_source === "legacy_user";
  const personal = !u?.personal_access_disabled;
  const canEditQuota = personal || legacy;
  const [editing, setEditing] = useState<number>();
  const member = memberships.find((m) => m.id === editing);
  const [sharing, setSharing] = useState(false);
  const [initialPolicy] = useState(u?.policy);
  const [initialUpdate, setInitialUpdate] = useState(u?.updated_at);
  const [policy, set] = useState(() =>
    u
      ? policyDraft(initialPolicy)
      : { ...policyDraft(), mode: "filtered" as const },
  );
  const [format, setFormat] = useState("mihomo");
  const preview = useMutation({
    mutationFn: (payload: object) =>
      api<{ before: string[]; after: string[] }>(
        `users/${u?.id}/preview`,
        "POST",
        payload,
      ),
  });
  function applyExpiry(preset: RenewalTerm) {
    const today = new Date();
    today.setHours(0, 0, 0, 0);
    const draft = expiry ? new Date(`${expiry}T00:00:00`) : today;
    const date = new Date(Math.max(today.getTime(), draft.getTime()));
    if (preset === "plusYear") {
      const month = date.getMonth();
      date.setFullYear(date.getFullYear() + 1);
      if (date.getMonth() !== month) date.setDate(0);
    } else {
      date.setDate(date.getDate() + (preset === "plus30" ? 30 : 90));
    }
    preview.reset();
    setExpiry(localDate(date.getTime() / 1000));
  }
  function draftBody() {
    const trimmedName = username.trim();
    if (!trimmedName) {
      setActiveTab("basic");
      toast.error(t("validation.username"));
      return;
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
    const policyChanged =
      !u ||
      JSON.stringify(policy) !== JSON.stringify(policyDraft(initialPolicy));
    return {
      expected_updated_at: initialUpdate,
      username: trimmedName !== u?.username ? trimmedName : undefined,
      enabled: enabled !== u?.enabled ? enabled : undefined,
      traffic_limit:
        Math.round(limitNum * 1024 ** 3) !== u?.traffic_limit
          ? Math.round(limitNum * 1024 ** 3)
          : undefined,
      reset_day: dayNum !== u?.reset_day ? dayNum : undefined,
      expire_at: expireAt,
      ...(!u || Number(policyGroupId) !== (u.policy_group_id ?? 0)
        ? {
            policy_group_id: Number(policyGroupId),
            clear_policy_group: !policyGroupId,
          }
        : {}),
      remark: !u || remark !== (u.remark ?? "") ? remark : undefined,
      policy: canEditQuota && policyChanged ? policy : undefined,
      account_controls:
        !canEditQuota && policyChanged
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
  const modalTabs = [
    { id: "basic" as const, label: t("usersUI.form.tabs.basicQuota") },
    { id: "policy" as const, label: t("usersUI.form.tabs.policyGuard") },
    { id: "credentials" as const, label: t("usersUI.form.tabs.subscription") },
  ];
  return (
    <Dialog
      variant="modal"
      size="lg"
      className="userModalDialog"
      title={u ? [t("editUser"), u.username].join(" · ") : t("newUser")}
      onClose={onClose}
      footer={
        <>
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
            {t("save")}
          </Button>
        </>
      }
    >
      <div className="userModalTabs" role="tablist">
        {modalTabs.map((tab) => (
          <button
            key={tab.id}
            type="button"
            role="tab"
            aria-selected={activeTab === tab.id}
            onClick={() => setActiveTab(tab.id)}
          >
            {tab.label}
          </button>
        ))}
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
        <div className="userFormBody">
          {u && (
            <div className="accountSummary">
              <Badge>
                {t(
                  `usersUI.status.${u.effective_status ?? (u.enabled ? "active" : "disabled")}`,
                  u.effective_status ?? "",
                )}
              </Badge>
              <span>
                {[
                  personal ? t("policyGroups.personalSource") : "",
                  ...memberships.map((m) => m.group_name),
                ]
                  .filter(Boolean)
                  .join(" + ")}
              </span>
              {u.next_expire_at ? (
                <small>
                  {t("expire_at")} {localDate(u.next_expire_at)}
                </small>
              ) : null}
              <Select
                aria-label={t("usersUI.form.previewFormat")}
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
            <p role="alert" ref={revealPreview}>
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
          {activeTab === "basic" && (
            <>
              <section className="userFormSection">
                <h3>{t("usersUI.form.basic")}</h3>
                <div className="userFormIdentity">
                  <label>
                    {t("username")}
                    <input
                      required
                      pattern=".*\S.*"
                      name="username"
                      value={username}
                      onChange={(e) => setUsername(e.target.value)}
                    />
                  </label>
                  <label className="userFormSwitch" htmlFor="user-enabled">
                    {t("enabled")}
                    <Switch
                      id="user-enabled"
                      name="enabled"
                      checked={enabled}
                      onChange={(e) => setEnabled(e.target.checked)}
                    />
                  </label>
                </div>
                <label>
                  {t("remark")}
                  <input
                    name="remark"
                    value={remark}
                    onChange={(e) => setRemark(e.target.value)}
                  />
                </label>
                {(!memberships.length || legacy) &&
                  (groups.data?.length ?? 0) > 0 && (
                    <div className="userFormField">
                      <Label>
                        {t("policyGroups.assignLabel")}
                        <Select
                          value={policyGroupId}
                          onChange={(e) => {
                            const val = e.target.value;
                            setPolicyGroupId(val);
                            const pg = groups.data?.find(
                              (g) => String(g.id) === val,
                            );
                            if (pg && !u) {
                              setLimitGb(String(pg.traffic_limit / 1024 ** 3));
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
                      </Label>
                    </div>
                  )}
              </section>
              {memberships.length > 0 && (
                <MembershipRows memberships={memberships} edit={setEditing} />
              )}
              {canEditQuota && (
                <section className="userFormSection">
                  <h3>
                    {t("usersUI.form.quota")}{" "}
                    {u && (
                      <small>
                        {bytes(u.traffic_used)} /{" "}
                        {u.traffic_limit ? bytes(u.traffic_limit) : "∞"}
                      </small>
                    )}
                  </h3>
                  <div className="formGrid">
                    <div className="userFormField">
                      <label>
                        {t("usersUI.form.limit")}
                        <input
                          name="limit"
                          type="number"
                          required
                          min="0"
                          step="any"
                          value={limitGb}
                          onChange={(e) => setLimitGb(e.target.value)}
                          aria-describedby="user-limit-help"
                        />
                      </label>
                      <div className="userFormChips userFormPresets">
                        {quotaPresets.map((gb) => (
                          <button
                            key={gb}
                            type="button"
                            aria-pressed={
                              limitGb.trim() !== "" && Number(limitGb) === gb
                            }
                            onClick={() => {
                              preview.reset();
                              setLimitGb(String(gb));
                            }}
                          >
                            {gb === 0
                              ? t("unlimited")
                              : gb === 1024
                                ? "1 TB"
                                : `${gb} GB`}
                          </button>
                        ))}
                      </div>
                      <small id="user-limit-help">
                        {t("usersUI.form.limitHint")}
                      </small>
                    </div>
                    <div className="userFormField">
                      <label>
                        {t("usersUI.form.resetDay")}
                        <input
                          name="day"
                          type="number"
                          required
                          min="0"
                          max="31"
                          value={resetDay}
                          onChange={(e) => setResetDay(e.target.value)}
                          aria-describedby="user-day-help"
                        />
                      </label>
                      <small id="user-day-help">
                        {t("usersUI.form.resetHint")}
                      </small>
                    </div>
                  </div>
                  <div className="userFormField">
                    <label>
                      {t("expire_at")}
                      <input
                        name="expiry"
                        type="date"
                        value={expiry}
                        onChange={(e) => setExpiry(e.target.value)}
                      />
                    </label>
                    <div className="userFormChips userFormPresets">
                      {renewalTerms.map((preset) => (
                        <button
                          key={preset}
                          type="button"
                          onClick={() => applyExpiry(preset)}
                        >
                          {t(`usersUI.form.${preset}`)}
                        </button>
                      ))}
                      <button
                        type="button"
                        onClick={() => {
                          preview.reset();
                          setExpiry("");
                        }}
                      >
                        {t("never")}
                      </button>
                    </div>
                  </div>
                </section>
              )}
            </>
          )}
          {activeTab === "policy" && (
            <section className="userFormSection">
              {memberships.length > 0 && (
                <MembershipRows memberships={memberships} edit={setEditing} />
              )}
              {!canEditQuota && (
                <AirportExclusions
                  policy={policy}
                  set={(p) => {
                    preview.reset();
                    set(p);
                  }}
                />
              )}
              {canEditQuota && (
                <>
                  <h3>
                    {t(
                      legacy
                        ? "usersUI.form.legacyQuota"
                        : "policyGroups.personalSource",
                    )}
                  </h3>
                  <PolicyFields
                    account
                    section="routes"
                    ownerId={personal ? u?.id : undefined}
                    policy={policy}
                    set={(p) => {
                      preview.reset();
                      set(p);
                    }}
                  />
                </>
              )}
            </section>
          )}
          {activeTab === "credentials" && (
            <>
              {u && (
                <Button onClick={() => setSharing(true)}>
                  {t("usersUI.form.linkQR")}
                </Button>
              )}
              <section className="userFormSection">
                <PolicyFields
                  section="subscription"
                  groupOnly={!canEditQuota}
                  policy={policy}
                  set={(p) => {
                    preview.reset();
                    set(p);
                  }}
                />
              </section>
              {u && (
                <Credentials key={u.id} user={u} onUpdated={setInitialUpdate} />
              )}
            </>
          )}
        </div>
      </form>
      {member && u && (
        <EditMembershipModal
          key={member.id}
          membership={{ ...member, username: u.username }}
          onClose={() => setEditing(undefined)}
          onSaved={() => preview.reset()}
        />
      )}
      {sharing && u && (
        <UserShareModal user={u} onClose={() => setSharing(false)} />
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
    <section className="userFormSection">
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
            <Button onClick={() => edit(m.id)}>
              {t("usersUI.form.editSource")}
            </Button>
          )}
        </div>
      ))}
    </section>
  );
}
