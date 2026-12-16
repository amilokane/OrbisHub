import {
  ArrowDown,
  ArrowUp,
  CalendarDays,
  Clock3,
  History,
  Lock,
  RotateCcw,
  TriangleAlert,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { type AccessPolicy, type User, bytes } from "../../api";
import { TrafficBar } from "../../components/common";
import { Badge, Card } from "../../components/ui";
import { relativeTime } from "../../relativeTime";
import { MULTI_IP_ALERT_THRESHOLD, detectClientLabel } from "../clientDetect";
import { status } from "../subscription";
import { UserActions, type UserActionsProps } from "./UserActions";
import { hasExternalAccess } from "./userOperations";

type PolicyNames = {
  nodeNames: ReadonlyMap<number, string>;
  inboundNames: ReadonlyMap<number, string>;
  subNames: ReadonlyMap<number, string>;
};

type UserListProps = Omit<UserActionsProps, "user"> &
  PolicyNames & {
    users: User[];
    selected: ReadonlySet<number>;
    onSelect: (id: number) => void;
    onSelectAll: () => void;
  };
type RowProps = UserActionsProps &
  PolicyNames &
  Pick<UserListProps, "onSelect"> & { checked: boolean };

function Identity({
  user,
  onTraffic,
}: Pick<UserActionsProps, "user" | "onTraffic">) {
  const { t } = useTranslation();
  const letters = Array.from(user.username.trim());
  const hash = letters.reduce(
    (seed, letter) => (Math.imul(seed, 31) + letter.charCodeAt(0)) >>> 0,
    0,
  );
  return (
    <div className="userIdentity">
      <span className="userAvatar" data-tone={hash % 5} aria-hidden="true">
        {letters[0]?.toUpperCase()}
      </span>
      <div className="userIdentityText">
        <button
          type="button"
          className="userName"
          title={user.username}
          aria-label={t("usersUI.actions.trafficNamed", {
            name: user.username,
          })}
          onClick={() => onTraffic(user)}
        >
          {user.username}
        </button>
        {user.remark && <p title={user.remark}>{user.remark}</p>}
      </div>
    </div>
  );
}

const statusTone = {
  active: "success",
  disabled: "",
  suspended: "danger",
  expired: "warning",
  exhausted: "danger",
};

export function UserStatus({ user }: { user: User }) {
  const { t } = useTranslation();
  const state = status(user);
  const onlineIPs = user.online_ips ?? 0;
  const maxIPs = user.policy?.max_online_ips ?? 0;
  return (
    <div className="row wrap">
      <Badge className={`userStatus ${statusTone[state]}`}>
        <b />
        {t(`usersUI.status.${state}`)}
      </Badge>
      {(onlineIPs > 0 || maxIPs > 0) && (
        <Badge
          className={maxIPs > 0 && onlineIPs > maxIPs ? "danger" : "info"}
          title={t("usersUI.ipGuard.onlineCountHint")}
        >
          {maxIPs > 0 ? `${onlineIPs}/${maxIPs} IP` : `${onlineIPs} IP`}
        </Badge>
      )}
    </div>
  );
}

function ResetCycle({ day }: { day: number }) {
  const { t } = useTranslation();
  return day
    ? t("usersUI.display.resetDay", { day })
    : t("usersUI.display.noReset");
}

function UserTraffic({
  user,
  withReset = false,
}: { user: User; withReset?: boolean }) {
  const { t, i18n } = useTranslation();
  const limited = user.traffic_limit > 0;
  return (
    <div className="userTraffic">
      <div className="userTrafficHead">
        <span title={t("exactBytes", { n: user.traffic_used })}>
          <strong>{bytes(user.traffic_used)}</strong>
          <span className="userTrafficLimit">
            {limited
              ? ` / ${bytes(user.traffic_limit)}`
              : ` · ${t("unlimited")}`}
          </span>
        </span>
        {limited && (
          <span className="userTrafficPercent">
            {(user.traffic_used / user.traffic_limit).toLocaleString(
              i18n.language,
              { style: "percent", maximumFractionDigits: 0 },
            )}
          </span>
        )}
      </div>
      <TrafficBar
        size="sm"
        value={user.traffic_used}
        max={user.traffic_limit}
        label={t("quota")}
      />
      <div className="userTrafficDetail">
        <span>
          <ArrowUp aria-hidden="true" />
          {t("upload")} {bytes(user.upload_used)}
        </span>
        <span>
          <ArrowDown aria-hidden="true" />
          {t("download")} {bytes(user.download_used)}
        </span>
        {withReset && (
          <span className="userTrafficCycle">
            <ResetCycle day={user.reset_day} />
          </span>
        )}
      </div>
    </div>
  );
}

export function Expiry({
  seconds,
  countdown = false,
}: { seconds: number; countdown?: boolean }) {
  const { t, i18n } = useTranslation();
  if (!seconds) return <span className="userNoExpiry">{t("never")}</span>;
  const date = new Date(seconds * 1000);
  const days = Math.ceil((date.getTime() - Date.now()) / 86400000);
  return (
    <div className="userExpiry">
      <time
        dateTime={date.toISOString()}
        title={date.toLocaleDateString(i18n.language)}
      >
        {date.toLocaleDateString(i18n.language, {
          year: "numeric",
          month: "short",
          day: "numeric",
        })}
      </time>
      {(countdown || days <= 14) && (
        <Badge className={days <= 0 ? "danger" : days <= 14 ? "warning" : ""}>
          {days <= 0
            ? t("expired")
            : t("usersUI.display.daysLeft", { count: days })}
        </Badge>
      )}
    </div>
  );
}

function ExternalPrivilegeBadge({
  policy,
  subNames,
}: {
  policy: AccessPolicy;
  subNames: ReadonlyMap<number, string>;
}) {
  const { t } = useTranslation();
  if (!hasExternalAccess(policy)) return null;
  if (policy.external_mode === "all") {
    return (
      <Badge
        className="userExternalGrant warning"
        title={t("usersUI.display.externalAllHint")}
      >
        <Lock size={11} aria-hidden="true" />
        {t("usersUI.display.externalAll")}
      </Badge>
    );
  }
  const ids = policy.external_sub_ids ?? [];
  const names = ids.map((id) => subNames.get(id) ?? `#${id}`).join(", ");
  return (
    <Badge
      className="userExternalGrant warning"
      title={`${t("externalNodes.subsTitle")} · ${names}`}
    >
      <Lock size={11} aria-hidden="true" />
      {t("usersUI.display.externalSubs", { count: ids.length })}
    </Badge>
  );
}

function Policy({
  policy,
  nodeNames,
  inboundNames,
  subNames,
}: { policy: AccessPolicy } & PolicyNames) {
  const { t } = useTranslation();
  const extBadge = (
    <ExternalPrivilegeBadge policy={policy} subNames={subNames} />
  );
  if (
    (!policy.mode || policy.mode === "all") &&
    !policy.deny_nodes?.length &&
    !policy.deny_inbounds?.length
  )
    return (
      <div className="userPolicy">
        <Badge className="userAllNodes info">
          {t("usersUI.form.allNodes")}
        </Badge>
        {extBadge}
      </div>
    );
  const names = (
    ids: number[] | undefined,
    labels: ReadonlyMap<number, string>,
  ) => (ids ?? []).map((id) => labels.get(id) ?? `#${id}`);
  const groups = (
    [
      { key: "hosts", values: names(policy.node_ids, nodeNames) },
      { key: "inbounds", values: names(policy.inbound_ids, inboundNames) },
      { key: "tags", values: policy.tags },
      { key: "protocols", values: policy.protocols },
      { key: "deniedHosts", values: names(policy.deny_nodes, nodeNames) },
      {
        key: "deniedInbounds",
        values: names(policy.deny_inbounds, inboundNames),
      },
    ] as const
  ).filter((group) => group.values?.length);
  const details = groups
    .map(
      ({ key, values }) =>
        `${t(`usersUI.display.${key}`, { count: values.length })} · ${values.join(", ")}`,
    )
    .join("\n");
  if (
    !groups.length ||
    (policy.mode === "filtered" &&
      ((policy.require_node_id &&
        !policy.node_ids?.length &&
        !policy.tags?.length) ||
        (policy.require_inbound_id && !policy.inbound_ids?.length)))
  )
    return (
      <div className="userPolicy">
        {!hasExternalAccess(policy) && (
          <Badge title={details}>{t("usersUI.display.noAccess")}</Badge>
        )}
        {extBadge}
      </div>
    );
  return (
    <div className="userPolicy" title={details}>
      {groups.slice(0, 2).map(({ key, values }) => (
        <Badge key={key}>
          {t(`usersUI.display.${key}`, { count: values.length })}
        </Badge>
      ))}
      {groups.length > 2 && <Badge title={details}>+{groups.length - 2}</Badge>}
      {extBadge}
    </div>
  );
}

function AuditChip({
  user,
  onAudit,
}: Pick<UserActionsProps, "user" | "onAudit">) {
  const { t } = useTranslation();
  const warning = user.unique_ips_24h >= MULTI_IP_ALERT_THRESHOLD;
  const summary =
    user.pull_count_24h || warning
      ? `${t("usersUI.display.pulls", { count: user.pull_count_24h })} · ${t("usersUI.display.ips", { count: user.unique_ips_24h })}`
      : t("usersUI.display.noPulls");
  const hint = t(warning ? "pullAudit.sharingHint" : "usersUI.actions.audit");
  const Icon = warning ? TriangleAlert : History;
  return (
    <button
      type="button"
      className={`badge userAuditChip ${warning ? "warning" : ""}`}
      data-empty={!user.pull_count_24h && !warning}
      aria-label={`${user.username} · ${t("usersUI.display.audit")} · ${summary} · ${hint}`}
      title={hint}
      onClick={() => onAudit(user)}
    >
      <Icon size={13} aria-hidden="true" />
      {summary}
    </button>
  );
}

function LastPull({ user }: Pick<RowProps, "user">) {
  const { t, i18n } = useTranslation();
  const raw = user.last_pull_at;
  const timestamp =
    typeof raw === "number" ? raw * 1000 : raw ? Date.parse(raw) : 0;
  const date = new Date(timestamp);
  if (!timestamp || !Number.isFinite(date.getTime()))
    return (
      <small className="userLastPull">{t("usersUI.display.neverPulled")}</small>
    );
  const relative = relativeTime(timestamp, i18n.language);
  return (
    <time
      className="userLastPull"
      dateTime={date.toISOString()}
      title={date.toLocaleString(i18n.language)}
    >
      <span className="userLastPullTime">
        <Clock3 size={11} aria-hidden="true" />
        {t("usersUI.display.lastPull", { time: relative })}
      </span>
      {user.last_pull_ua && (
        <Badge title={user.last_pull_ua}>
          {detectClientLabel(user.last_pull_ua, t)}
        </Badge>
      )}
    </time>
  );
}

function SelectAll({
  users,
  selected,
  busy,
  onSelectAll,
}: Pick<UserListProps, "users" | "selected" | "busy" | "onSelectAll">) {
  const { t } = useTranslation();
  const checkedCount = users.filter((user) => selected.has(user.id)).length;
  const all = users.length > 0 && checkedCount === users.length;
  return (
    <label className="userSelectAll">
      <input
        type="checkbox"
        className="userCheckbox"
        checked={all}
        disabled={busy}
        ref={(input) => {
          if (input) input.indeterminate = !all && checkedCount > 0;
        }}
        onChange={onSelectAll}
      />
      <span>{t("usersUI.batch.selectAll")}</span>
    </label>
  );
}

function UserCheckbox({
  user,
  checked,
  busy,
  onSelect,
}: Pick<RowProps, "user" | "checked" | "busy" | "onSelect">) {
  const { t } = useTranslation();
  return (
    <input
      type="checkbox"
      className="userCheckbox"
      checked={checked}
      disabled={busy}
      aria-label={t("usersUI.batch.selectNamed", { name: user.username })}
      onChange={() => onSelect(user.id)}
    />
  );
}

const tableColumns = [
  "usersUI.display.identity",
  "quota",
  "usersUI.display.expiry",
  "usersUI.display.policy",
  "usersUI.display.audit",
  "management.actions",
] as const;

export function UserTable({
  users,
  selected,
  onSelectAll,
  ...actions
}: UserListProps) {
  const { t } = useTranslation();
  return (
    <div className="managementTableWrap userTableWrap">
      <table className="managementTable userTable" aria-label={t("users")}>
        <thead>
          <tr>
            {tableColumns.map((key, index) => (
              <th key={key} scope="col">
                {index === 0 ? (
                  <div className="userTableIdentityHeader">
                    <SelectAll
                      users={users}
                      selected={selected}
                      onSelectAll={onSelectAll}
                      busy={actions.busy}
                    />
                    <span>{t(key)}</span>
                  </div>
                ) : (
                  t(key)
                )}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {users.map((user) => (
            <UserRow
              key={user.id}
              user={user}
              checked={selected.has(user.id)}
              {...actions}
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}

function UserRow(props: RowProps) {
  const { t } = useTranslation();
  const { user, onTraffic, onAudit } = props;
  return (
    <tr data-selected={props.checked}>
      <td>
        <div className="userAccount">
          <UserCheckbox {...props} />
          <Identity user={user} onTraffic={onTraffic} />
          <UserStatus user={user} />
        </div>
      </td>
      <td>
        <UserTraffic user={user} withReset />
      </td>
      <td data-label={t("usersUI.display.expiry")}>
        <Expiry seconds={user.expire_at} />
      </td>
      <td data-label={t("usersUI.display.policy")}>
        <Policy
          policy={user.policy}
          nodeNames={props.nodeNames}
          inboundNames={props.inboundNames}
          subNames={props.subNames}
        />
      </td>
      <td data-label={t("usersUI.display.audit")}>
        <AuditChip user={user} onAudit={onAudit} />
        <LastPull user={user} />
      </td>
      <td>
        <UserActions placement="table" {...props} />
      </td>
    </tr>
  );
}

export function UserCards({
  users,
  selected,
  onSelectAll,
  ...actions
}: UserListProps) {
  return (
    <>
      <SelectAll
        users={users}
        selected={selected}
        onSelectAll={onSelectAll}
        busy={actions.busy}
      />
      <div className="managementGrid usersGrid">
        {users.map((user) => (
          <UserCard
            key={user.id}
            user={user}
            checked={selected.has(user.id)}
            {...actions}
          />
        ))}
      </div>
    </>
  );
}

function UserCard(props: RowProps) {
  const { t } = useTranslation();
  const { user, onTraffic, onAudit } = props;
  return (
    <Card className="userCard" data-selected={props.checked}>
      <header className="userCardHeader">
        <UserCheckbox {...props} />
        <Identity user={user} onTraffic={onTraffic} />
        <UserStatus user={user} />
        <UserActions placement="cardMenu" {...props} />
      </header>
      <div className="userCardBody">
        <UserTraffic user={user} />
        <div className="userCardMeta">
          <div>
            <CalendarDays size={14} aria-hidden="true" />
            <span className="sr-only">{t("expire_at")} </span>
            <Expiry seconds={user.expire_at} />
          </div>
          <div>
            <RotateCcw size={13} aria-hidden="true" />
            <ResetCycle day={user.reset_day} />
          </div>
        </div>
        <div className="userCardProperties">
          <Policy
            policy={user.policy}
            nodeNames={props.nodeNames}
            inboundNames={props.inboundNames}
            subNames={props.subNames}
          />
          <AuditChip user={user} onAudit={onAudit} />
          <LastPull user={user} />
        </div>
      </div>
      <footer className="userCardFooter">
        <UserActions placement="cardFooter" {...props} />
      </footer>
    </Card>
  );
}
