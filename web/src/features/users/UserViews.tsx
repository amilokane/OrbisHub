import {
  CalendarDays,
  ChevronDown,
  Clock3,
  History,
  Lock,
  RotateCcw,
  TriangleAlert,
} from "lucide-react";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  type AccessPolicy,
  type User,
  type UserNodeQuota,
  bytes,
} from "../../api";
import { TrafficBar } from "../../components/common";
import { Badge, Card } from "../../components/ui";
import { relativeTime } from "../../relativeTime";
import { MULTI_IP_ALERT_THRESHOLD, detectClientLabel } from "../clientDetect";
import { status } from "../subscription";
import { UserActions, type UserActionsProps } from "./UserActions";
import { hasExternalAccess } from "./userOperations";
import "./user-seat-v3.css";

type PolicyNames = {
  nodeNames: ReadonlyMap<number, string>;
  inboundNames: ReadonlyMap<number, string>;
  subNames: ReadonlyMap<number, string>;
};

type UserListProps = Omit<UserActionsProps, "user"> &
  PolicyNames & {
    users: User[];
    nodeOnline?: ReadonlyMap<number, boolean>;
    onResetNodeQuota?: (user: User, quota: UserNodeQuota) => void;
    selected: ReadonlySet<number>;
    onSelect: (id: number) => void;
    onSelectAll: () => void;
  };
type RowProps = UserActionsProps &
  PolicyNames &
  Pick<UserListProps, "onSelect" | "nodeOnline" | "onResetNodeQuota"> & {
    checked: boolean;
  };

function UserGroupBadges({ user }: { user: User }) {
  const { t } = useTranslation();
  const active = (user.memberships ?? []).filter((m) => m.status !== "left");
  if (!active.length || hasVisualSeats(user, collectVisualSeats(user)))
    return null;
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

type SeatVisualItem = {
  key: string;
  label: string;
  color?: string;
  used: number;
  limit: number;
  expireAt: number;
  status: string;
};

function collectVisualSeats(user: User): SeatVisualItem[] {
  const out: SeatVisualItem[] = [];
  for (const q of user.node_quotas ?? []) {
    out.push({
      key: `nq-${q.node_id}`,
      label: q.node_name || `#${q.node_id}`,
      used: q.traffic_used,
      limit: q.traffic_limit,
      expireAt: q.expire_at,
      status: q.effective_status || (q.enabled ? "active" : "disabled"),
    });
  }
  for (const m of (user.memberships ?? []).filter(
    (item) => item.status !== "left",
  )) {
    const base = m.quota_unlimited ? 0 : m.traffic_limit || 0;
    const limit =
      base > 0
        ? Math.max(base, m.traffic_used || 0) + (m.pack_remaining || 0)
        : 0;
    out.push({
      key: `gm-${m.id}`,
      label: m.group_name || `#${m.group_id}`,
      color: m.group_color || "var(--primary)",
      used: m.traffic_used,
      limit,
      expireAt: m.expire_at,
      status: m.effective_status || m.status,
    });
  }
  return out;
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

function hasVisualSeats(user: User, seats: SeatVisualItem[]) {
  return (
    seats.length > 0 && (user.personal_access_disabled || seats.length > 1)
  );
}

function displaySeatStatus(state: string, days: number | null) {
  if (state !== "active" || days === null) return state;
  if (days <= 0) return "expired";
  return days <= 14 ? "expiring" : state;
}

function UserTraffic({
  user,
  onToggle,
  expanded = false,
}: {
  user: User;
  onToggle: () => void;
  expanded?: boolean;
}) {
  const { t, i18n } = useTranslation();
  const seats = collectVisualSeats(user);
  if (hasVisualSeats(user, seats)) {
    const used = seats.reduce((n, x) => n + x.used, 0);
    const finite = seats.filter((x) => x.limit > 0);
    const limit = finite.reduce((n, x) => n + x.limit, 0);
    const finiteUsed = finite.reduce((n, x) => n + x.used, 0);
    const partial = finite.length < seats.length;
    const percent = limit
      ? (finiteUsed / limit).toLocaleString(i18n.language, {
          style: "percent",
          maximumFractionDigits: 0,
        })
      : "";
    return (
      <button
        type="button"
        className="userSeatSummary"
        onClick={onToggle}
        aria-expanded={expanded}
        title={seats
          .map(
            (x) =>
              `${x.label}: ${bytes(x.used)} / ${x.limit ? bytes(x.limit) : t("unlimited")}`,
          )
          .join("\n")}
      >
        <span className="userSeatSummaryTop">
          <strong>{bytes(used)}</strong>
          <span>
            {limit
              ? ` / ${bytes(limit)}${finite.length < seats.length ? " + ∞" : ""}`
              : ` · ${t("unlimited")}`}
          </span>
          <small title={partial ? t("nodeQuotas.finiteUsage") : undefined}>
            {percent}
          </small>
        </span>
        {limit > 0 && (
          <TrafficBar
            size="sm"
            value={finiteUsed}
            max={limit}
            label={t(partial ? "nodeQuotas.finiteUsage" : "quota")}
          />
        )}
      </button>
    );
  }
  const limited = user.traffic_limit > 0;
  const percent = limited
    ? (user.traffic_used / user.traffic_limit).toLocaleString(i18n.language, {
        style: "percent",
        maximumFractionDigits: 0,
      })
    : "";
  return (
    <div className="userTraffic">
      <div className="userTrafficHead">
        <span>
          <strong>{bytes(user.traffic_used)}</strong>
          <span className="userTrafficLimit">
            {limited
              ? ` / ${bytes(user.traffic_limit)}`
              : ` · ${t("unlimited")}`}
          </span>
        </span>
        <span className="userTrafficMeta">{percent}</span>
      </div>
      {limited && (
        <TrafficBar
          size="sm"
          value={user.traffic_used}
          max={user.traffic_limit}
          label={t("quota")}
        />
      )}
    </div>
  );
}
function UserExpiryCell({
  user,
  stacked = false,
}: { user: User; stacked?: boolean }) {
  const { t } = useTranslation();
  const seats = collectVisualSeats(user);
  if (hasVisualSeats(user, seats)) {
    const finite = seats
      .map((x) => x.expireAt)
      .filter((x) => x > 0)
      .sort((x, y) => x - y);
    if (!finite.length) return <span>{t("never")}</span>;
    const earliest = finite[0];
    const days = Math.ceil((earliest * 1000 - Date.now()) / 86400000);
    const date = formatIsoDate(new Date(earliest * 1000));
    return (
      <div
        className="userMultiExpiry"
        title={seats
          .map(
            (x) =>
              `${x.label}: ${x.expireAt ? formatIsoDate(new Date(x.expireAt * 1000)) : t("never")}`,
          )
          .join("\n")}
      >
        <time dateTime={new Date(earliest * 1000).toISOString()}>{date}</time>
        <small className={days <= 14 ? "isSoon" : ""}>
          {seats.some(
            (seat) =>
              !seat.expireAt ||
              formatIsoDate(new Date(seat.expireAt * 1000)) !== date,
          ) && `${t("nodeQuotas.earliest")} · `}
          {days <= 0
            ? t("expired")
            : t("usersUI.display.daysLeft", { count: days })}
        </small>
      </div>
    );
  }
  return (
    <Expiry seconds={user.next_expire_at || user.expire_at} stacked={stacked} />
  );
}
function UserPolicyCell({
  user,
  nodeNames,
  inboundNames,
  subNames,
  expanded,
  onToggle,
}: { user: User } & PolicyNames & {
    expanded?: boolean;
    onToggle?: () => void;
  }) {
  const { t } = useTranslation();
  const seats = collectVisualSeats(user);
  if (hasVisualSeats(user, seats)) {
    const bad = seats.some((x) =>
      ["exhausted", "suspended", "expired"].includes(x.status),
    );
    const warn =
      seats.some((x) => x.limit > 0 && x.used / x.limit >= 0.8) ||
      seats.some(
        (x) =>
          x.expireAt > 0 && (x.expireAt * 1000 - Date.now()) / 86400000 <= 14,
      );
    const preview =
      seats
        .slice(0, 2)
        .map((x) => x.label)
        .join(" · ") + (seats.length > 2 ? ` +${seats.length - 2}` : "");
    return (
      <div className="userSeatPolicy">
        <button
          type="button"
          className={`userSeatToggle${expanded ? " isOpen" : ""}`}
          onClick={onToggle}
          aria-expanded={expanded}
        >
          <i data-tone={bad ? "danger" : warn ? "warning" : "ok"} />
          {t(
            user.node_quotas?.length === seats.length
              ? "nodeQuotas.independentHostCount"
              : "nodeQuotas.seatCount",
            { count: seats.length },
          )}
          <ChevronDown size={13} aria-hidden="true" />
        </button>
        {!expanded && (
          <small title={seats.map((x) => x.label).join(" · ")}>{preview}</small>
        )}
      </div>
    );
  }
  return (
    <Policy
      policy={user.policy}
      nodeNames={nodeNames}
      inboundNames={inboundNames}
      subNames={subNames}
    />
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
  const [expanded, setExpanded] = useState(false);
  const seats = collectVisualSeats(user);
  const multi = hasVisualSeats(user, seats);
  const open = multi && expanded;
  return (
    <>
      <tr
        data-selected={props.checked}
        className={
          multi ? `userSeatParent${open ? " isExpanded" : ""}` : undefined
        }
      >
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
          <UserTraffic
            user={user}
            onToggle={() => setExpanded((v) => !v)}
            expanded={open}
          />
        </td>
        <td data-label={t("usersUI.display.expiry")}>
          <UserExpiryCell user={user} stacked />
        </td>
        <td data-label={t("usersUI.display.policy")}>
          <UserPolicyCell
            user={user}
            nodeNames={props.nodeNames}
            inboundNames={props.inboundNames}
            subNames={props.subNames}
            expanded={open}
            onToggle={() => setExpanded((v) => !v)}
          />
        </td>
        <td data-label={t("usersUI.display.audit")}>
          <AuditSummary user={user} onAudit={onAudit} />
        </td>
        <td>
          <UserActions placement="table" {...props} />
        </td>
      </tr>
      {open && <SeatRows {...props} />}
    </>
  );
}

function SeatRows(props: RowProps) {
  const { t, i18n } = useTranslation();
  const { user } = props;
  const quotas = user.node_quotas ?? [];
  const memberships = (user.memberships ?? []).filter(
    (m) => m.status !== "left",
  );
  const total = quotas.length + memberships.length;
  return (
    <>
      {quotas.map((q, index) => {
        const last = index === total - 1;
        const days = q.expire_at
          ? Math.ceil((q.expire_at * 1000 - Date.now()) / 86400000)
          : null;
        const day =
          q.effective_reset_day || q.reset_day || q.node_reset_day || 0;
        const st = displaySeatStatus(
          q.effective_status || (q.enabled ? "active" : "disabled"),
          days,
        );
        return (
          <tr
            key={`sub-${q.node_id}`}
            className="userSeatSubRow"
            data-last={last}
          >
            <td>
              <div className="treeSeat">
                <span
                  className={`treeGuide${last ? " last" : ""}`}
                  aria-hidden="true"
                />
                <i
                  className={
                    props.nodeOnline?.get(q.node_id)
                      ? "statusDot isOnline"
                      : "statusDot"
                  }
                />
                <strong>{q.node_name || `#${q.node_id}`}</strong>
              </div>
            </td>
            <td>
              <div className="seatQuota">
                <span className="seatQuotaHead">
                  <span>
                    <strong>{bytes(q.traffic_used)}</strong> /{" "}
                    {q.traffic_limit > 0
                      ? bytes(q.traffic_limit)
                      : t("unlimited")}
                  </span>
                  {q.traffic_limit > 0 && (
                    <small>
                      {(q.traffic_used / q.traffic_limit).toLocaleString(
                        i18n.language,
                        { style: "percent", maximumFractionDigits: 0 },
                      )}
                    </small>
                  )}
                </span>
                {q.traffic_limit > 0 && (
                  <TrafficBar
                    size="sm"
                    value={q.traffic_used}
                    max={q.traffic_limit}
                    label={q.node_name || `#${q.node_id}`}
                  />
                )}
              </div>
            </td>
            <td>
              <Expiry seconds={q.expire_at} stacked />
            </td>
            <td>
              {day
                ? t("usersUI.display.resetDay", { day })
                : t("usersUI.display.noReset")}
            </td>
            <td>
              <span className="seatStatus" data-state={st}>
                <i data-state={st} />
                {t(`usersUI.status.${st}`, st)}
              </span>
            </td>
            <td>
              <div className="seatActions">
                <button
                  type="button"
                  title={t("nodeQuotas.renewByTerm")}
                  disabled={!props.onRenewNodeQuotas}
                  onClick={() => props.onRenewNodeQuotas?.(user, q.node_id)}
                >
                  {t("nodeQuotas.renewSeat")}
                </button>
                <button
                  type="button"
                  title={t("reset-traffic")}
                  disabled={q.traffic_used <= 0 || !props.onResetNodeQuota}
                  onClick={() => props.onResetNodeQuota?.(user, q)}
                >
                  {t("nodeQuotas.clearSeatTraffic")}
                </button>
              </div>
            </td>
          </tr>
        );
      })}
      {memberships.map((m, index) => {
        const last = quotas.length + index === total - 1;
        const base = m.quota_unlimited ? 0 : m.traffic_limit || 0;
        const limit = base > 0 ? base + (m.pack_remaining || 0) : 0;
        const days = m.expire_at
          ? Math.ceil((m.expire_at * 1000 - Date.now()) / 86400000)
          : null;
        const st = displaySeatStatus(m.effective_status || m.status, days);
        return (
          <tr key={`group-${m.id}`} className="userSeatSubRow" data-last={last}>
            <td>
              <div className="treeSeat">
                <span
                  className={`treeGuide${last ? " last" : ""}`}
                  aria-hidden="true"
                />
                <i
                  className="groupColorDot sm"
                  style={{ backgroundColor: m.group_color || "var(--primary)" }}
                />
                <strong>{m.group_name || `#${m.group_id}`}</strong>
              </div>
            </td>
            <td>
              <div className="seatQuota">
                <span className="seatQuotaHead">
                  <span>
                    <strong>{bytes(m.traffic_used)}</strong> /{" "}
                    {limit > 0 ? bytes(limit) : t("unlimited")}
                  </span>
                  {limit > 0 && (
                    <small>
                      {(m.traffic_used / limit).toLocaleString(i18n.language, {
                        style: "percent",
                        maximumFractionDigits: 0,
                      })}
                    </small>
                  )}
                </span>
                {limit > 0 && (
                  <TrafficBar
                    size="sm"
                    value={m.traffic_used}
                    max={limit}
                    label={m.group_name || `#${m.group_id}`}
                  />
                )}
              </div>
            </td>
            <td>
              <Expiry seconds={m.expire_at} stacked />
            </td>
            <td>
              <ResetCycle day={m.reset_day} />
            </td>
            <td>
              <span className="seatStatus" data-state={st}>
                <i data-state={st} />
                {t(`usersUI.status.${st}`, st)}
              </span>
            </td>
            <td>
              <div className="seatActions">
                <button type="button" onClick={() => props.onEdit(user)}>
                  {t("edit")}
                </button>
              </div>
            </td>
          </tr>
        );
      })}
    </>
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
  const [open, setOpen] = useState(false);
  const toggle = () => setOpen((value) => !value);
  const seats = collectVisualSeats(user);
  const expanded = open && hasVisualSeats(user, seats);
  return (
    <Card className="userCard" data-selected={props.checked}>
      <header className="userCardHeader">
        <UserCheckbox {...props} />
        <Identity user={user} onTraffic={onTraffic} />
        <UserStatus user={user} />
        <UserActions placement="cardMenu" {...props} />
      </header>
      <div className="userCardBody">
        <UserTraffic user={user} expanded={expanded} onToggle={toggle} />
        <div className="userCardMeta">
          <div>
            <CalendarDays size={14} aria-hidden="true" />
            <span className="sr-only">{t("expire_at")} </span>
            <UserExpiryCell user={user} />
          </div>
          <div>
            <RotateCcw size={13} aria-hidden="true" />
            <ResetCycle day={user.reset_day} />
          </div>
        </div>
        <div className="userCardProperties">
          <div className="userCardPropRow">
            <UserPolicyCell
              user={user}
              nodeNames={props.nodeNames}
              inboundNames={props.inboundNames}
              subNames={props.subNames}
              expanded={expanded}
              onToggle={toggle}
            />
          </div>
          <div className="userCardPropRow">
            <AuditSummary user={user} onAudit={onAudit} />
          </div>
        </div>
      </div>
      {expanded && (
        <table
          className="userCardSeatTable"
          aria-label={t("nodeQuotas.seatCount", { count: seats.length })}
        >
          <tbody>
            <SeatRows {...props} />
          </tbody>
        </table>
      )}
      <footer className="userCardFooter">
        <UserActions placement="cardFooter" {...props} />
      </footer>
    </Card>
  );
}
