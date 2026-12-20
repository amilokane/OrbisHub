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
import type { ReactNode } from "react";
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

function UserGroupBadges({ user }: { user: User }) {
  const { t } = useTranslation();
  const active = (user.memberships ?? []).filter((m) => m.status !== "left");
  if (active.length === 0) return null;
  const first = active[0];
  const rest = active.length - 1;
  const attention = user.attention_group_count ?? 0;
  const allTitles = active
    .map(
      (m) =>
        `${m.group_name || `#${m.group_id}`} · ${t(`usersUI.status.${m.effective_status || m.status}`, m.effective_status || m.status)}`,
    )
    .join("\n");
  return (
    <div className="userGroupBadges" title={allTitles}>
      <Badge
        className={
          first.effective_status === "expired" ||
          first.effective_status === "exhausted" ||
          first.effective_status === "suspended"
            ? "warning"
            : "info"
        }
      >
        <span
          className="groupColorDot sm"
          style={{ backgroundColor: first.group_color || "var(--primary)" }}
          aria-hidden="true"
        />
        <span className="userBadgeEllipsis">
          {first.group_name || `#${first.group_id}`}
        </span>
      </Badge>
      {rest > 0 && <Badge>+{rest}</Badge>}
      {attention > 0 && (
        <Badge className="danger">
          {t("policyGroups.attentionCount", { count: attention })}
        </Badge>
      )}
    </div>
  );
}

function Identity({
  user,
  onTraffic,
  leadingNode,
  statusNode,
}: Pick<UserActionsProps, "user" | "onTraffic"> & {
  leadingNode?: ReactNode;
  statusNode?: ReactNode;
}) {
  const { t } = useTranslation();
  return (
    <div className="userIdentity">
      <div className="userIdentityText">
        <div className="userIdentityLine">
          {leadingNode}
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
          {statusNode}
        </div>
        <UserGroupBadges user={user} />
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

function UserStatusDot({ user }: { user: User }) {
  const { t } = useTranslation();
  const state = status(user);
  const label = t(`usersUI.status.${state}`);
  return (
    <span
      className="userStateDot"
      data-state={state}
      role="img"
      aria-label={label}
      title={label}
    />
  );
}

export function UserStatus({
  user,
  compact = false,
}: {
  user: User;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  const state = status(user);
  const onlineIPs = user.online_ips ?? 0;
  const maxIPs = user.policy?.max_online_ips ?? 0;
  const ipOver = maxIPs > 0 && onlineIPs > maxIPs;
  const showStateBadge = !compact || state !== "active";
  const showIpBadge = onlineIPs > 0 || maxIPs > 0;
  if (!showStateBadge && !showIpBadge) return null;
  const ipLabel =
    maxIPs > 0
      ? t("usersUI.ipGuard.onlineLimitBadge", {
          online: onlineIPs,
          max: maxIPs,
        })
      : t("usersUI.ipGuard.onlineBadge", { count: onlineIPs });
  return (
    <div className="userStatusGroup">
      {showStateBadge && (
        <Badge className={`userStatus ${statusTone[state]}`}>
          <b />
          {t(`usersUI.status.${state}`)}
        </Badge>
      )}
      {showIpBadge && (
        <Badge
          className={ipOver ? "userIpBadge danger" : "userIpBadge"}
          title={t("usersUI.ipGuard.onlineCountHint")}
        >
          {ipLabel}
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
  compact = false,
}: { user: User; compact?: boolean }) {
  const { t, i18n } = useTranslation();
  const limited = user.traffic_limit > 0;
  const percent = limited
    ? (user.traffic_used / user.traffic_limit).toLocaleString(i18n.language, {
        style: "percent",
        maximumFractionDigits: 0,
      })
    : "";
  const tooltip = [
    `${t("upload")} ${bytes(user.upload_used)}`,
    `${t("download")} ${bytes(user.download_used)}`,
    user.reset_day
      ? t("usersUI.display.resetDay", { day: user.reset_day })
      : t("usersUI.display.noReset"),
  ].join(t("management.separator"));
  return (
    <div className="userTraffic" title={tooltip}>
      <div className="userTrafficHead">
        <span>
          <strong>{bytes(user.traffic_used)}</strong>
          <span className="userTrafficLimit">
            {limited
              ? ` / ${bytes(user.traffic_limit)}`
              : ` · ${t("unlimited")}`}
          </span>
        </span>
        <span className="userTrafficMeta">
          {limited && <span className="userTrafficPercent">{percent}</span>}
        </span>
      </div>
      {limited && (
        <TrafficBar
          size="sm"
          value={user.traffic_used}
          max={user.traffic_limit}
          label={t("quota")}
        />
      )}
      {!compact && (
        <div className="userTrafficDetail">
          <span>
            <ArrowUp aria-hidden="true" />
            {t("upload")} {bytes(user.upload_used)}
          </span>
          <span>
            <ArrowDown aria-hidden="true" />
            {t("download")} {bytes(user.download_used)}
          </span>
        </div>
      )}
    </div>
  );
}

function formatIsoDate(date: Date) {
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, "0");
  const d = String(date.getDate()).padStart(2, "0");
  return `${y}-${m}-${d}`;
}

export function Expiry({
  seconds,
  countdown = false,
  stacked = false,
}: {
  seconds: number;
  countdown?: boolean;
  stacked?: boolean;
}) {
  const { t, i18n } = useTranslation();
  if (!seconds) return <span className="userNoExpiry">{t("never")}</span>;
  const date = new Date(seconds * 1000);
  const days = Math.ceil((date.getTime() - Date.now()) / 86400000);
  const urgent = days <= 14;
  return (
    <div className={stacked ? "userExpiry isStacked" : "userExpiry"}>
      <time
        dateTime={date.toISOString()}
        title={date.toLocaleDateString(i18n.language)}
      >
        {formatIsoDate(date)}
      </time>
      {countdown || urgent ? (
        <Badge className={days <= 0 ? "danger" : urgent ? "warning" : ""}>
          {days <= 0
            ? t("expired")
            : t("usersUI.display.daysLeft", { count: days })}
        </Badge>
      ) : stacked ? (
        <small className="userExpirySub">
          {t("usersUI.display.daysLeft", { count: days })}
        </small>
      ) : null}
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
        className="userExternalGrant"
        title={t("usersUI.display.externalAllHint")}
      >
        <Lock size={11} aria-hidden="true" />
        {t("usersUI.display.externalAll")}
      </Badge>
    );
  }
  const ids = policy.external_sub_ids ?? [];
  const lines =
    (policy.external_node_ids?.length ?? 0) +
    (policy.shared_external_ids?.length ?? 0) +
    (policy.shared_relay_ids?.length ?? 0);
  const names = ids.map((id) => subNames.get(id) ?? `#${id}`).join(", ");
  return (
    <Badge
      className="userExternalGrant"
      title={`${t("externalNodes.subsTitle")} · ${names}`}
    >
      <Lock size={11} aria-hidden="true" />
      {lines
        ? t("usersUI.form.exactLines", { n: lines })
        : t("usersUI.display.externalSubs", { count: ids.length })}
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
        <Badge className="userAllNodes">{t("usersUI.form.allNodes")}</Badge>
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
  const hasExt = hasExternalAccess(policy);
  const extDetail = hasExt
    ? policy.external_mode === "all"
      ? t("usersUI.display.externalAll")
      : `${t("externalNodes.subsTitle")} · ${(policy.external_sub_ids ?? [])
          .map((id) => subNames.get(id) ?? `#${id}`)
          .join(", ")}`
    : "";
  const exact =
    (policy.external_node_ids?.length ?? 0) +
    (policy.shared_external_ids?.length ?? 0) +
    (policy.shared_relay_ids?.length ?? 0);
  const fullDetails = [
    details,
    extDetail,
    exact ? t("usersUI.form.exactLines", { n: exact }) : "",
  ]
    .filter(Boolean)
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
      <div className="userPolicy" title={fullDetails || undefined}>
        {!hasExt && <Badge>{t("usersUI.display.noAccess")}</Badge>}
        {extBadge}
      </div>
    );
  const primary = groups[0];
  const overflowCount = groups.length - 1 + (hasExt ? 1 : 0);
  return (
    <div className="userPolicy" title={fullDetails}>
      <Badge key={primary.key}>
        <span className="userBadgeEllipsis">
          {t(`usersUI.display.${primary.key}`, {
            count: primary.values.length,
          })}
        </span>
      </Badge>
      {overflowCount > 0 && (
        <Badge className="userPolicyMore">+{overflowCount}</Badge>
      )}
    </div>
  );
}

function AuditSummary({
  user,
  onAudit,
}: Pick<UserActionsProps, "user" | "onAudit">) {
  const { t, i18n } = useTranslation();
  const warning = user.unique_ips_24h >= MULTI_IP_ALERT_THRESHOLD;
  const hasPulls = Boolean(user.pull_count_24h || warning);
  const pullsText = t("usersUI.display.pulls", { count: user.pull_count_24h });
  const ipsText = t("usersUI.display.ips", { count: user.unique_ips_24h });
  const summary = hasPulls
    ? `${pullsText} · ${ipsText}`
    : t("usersUI.display.noPulls");
  const hint = t(warning ? "pullAudit.sharingHint" : "usersUI.actions.audit");
  const raw = user.last_pull_at;
  const timestamp =
    typeof raw === "number" ? raw * 1000 : raw ? Date.parse(raw) : 0;
  const date = new Date(timestamp);
  const validTime = Boolean(timestamp && Number.isFinite(date.getTime()));
  const relative = validTime ? relativeTime(timestamp, i18n.language) : "";

  return (
    <div className="userActivityCell">
      <div className="userActivityPrimary">
        {validTime ? (
          <time
            className="userLastPullTime"
            dateTime={date.toISOString()}
            title={date.toLocaleString(i18n.language)}
          >
            <Clock3 size={11} aria-hidden="true" />
            {relative}
          </time>
        ) : (
          <small className="userLastPullTime">
            {t("usersUI.display.neverPulled")}
          </small>
        )}
        {user.last_pull_ua && (
          <>
            <span className="userClientSep" aria-hidden="true">
              ·
            </span>
            <span className="userClientName" title={user.last_pull_ua}>
              {detectClientLabel(user.last_pull_ua, t)}
            </span>
          </>
        )}
      </div>
      {(hasPulls || warning) && (
        <button
          type="button"
          className={warning ? "userAuditLink isWarning" : "userAuditLink"}
          aria-label={`${user.username} · ${t("usersUI.display.audit")} · ${summary} · ${hint}`}
          title={hint}
          onClick={() => onAudit(user)}
        >
          {warning ? (
            <>
              <TriangleAlert
                size={11}
                className="userAuditWarnIcon"
                aria-hidden="true"
              />
              <span>{pullsText}</span>
              <span className="userAuditSep" aria-hidden="true">
                ·
              </span>
              <span className="userAuditIpAlert">{ipsText}</span>
            </>
          ) : (
            <>
              <History size={11} aria-hidden="true" />
              <span>{summary}</span>
            </>
          )}
        </button>
      )}
    </div>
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
          <Identity
            user={user}
            onTraffic={onTraffic}
            leadingNode={<UserStatusDot user={user} />}
            statusNode={<UserStatus user={user} compact />}
          />
        </div>
      </td>
      <td>
        <UserTraffic user={user} compact />
      </td>
      <td data-label={t("usersUI.display.expiry")}>
        <Expiry seconds={user.next_expire_at || user.expire_at} stacked />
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
        <AuditSummary user={user} onAudit={onAudit} />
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
            <Expiry seconds={user.next_expire_at || user.expire_at} />
          </div>
          <div>
            <RotateCcw size={13} aria-hidden="true" />
            <ResetCycle day={user.reset_day} />
          </div>
        </div>
        <div className="userCardProperties">
          <div className="userCardPropRow">
            <Policy
              policy={user.policy}
              nodeNames={props.nodeNames}
              inboundNames={props.inboundNames}
              subNames={props.subNames}
            />
          </div>
          <div className="userCardPropRow">
            <AuditSummary user={user} onAudit={onAudit} />
          </div>
        </div>
      </div>
      <footer className="userCardFooter">
        <UserActions placement="cardFooter" {...props} />
      </footer>
    </Card>
  );
}
