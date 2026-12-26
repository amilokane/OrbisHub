import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Download,
  ExternalLink,
  Globe,
  Layers,
  ListFilter,
  RefreshCw,
  ScrollText,
  Server,
  User as UserIcon,
  X,
} from "lucide-react";
import {
  Fragment,
  type KeyboardEvent,
  type ReactNode,
  useMemo,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type Node,
  type User,
  type UserAccessLog,
  type UserAccessLogResponse,
  type UserActivityLog,
  type UserActivityLogResponse,
  api,
  downloadUserLogs,
} from "../../api";
import { copyText } from "../../clipboard";
import { EmptyState, ErrorState } from "../../components/common";
import {
  ActionMenu,
  type ActionMenuItem,
  SearchBox,
} from "../../components/common/ManagementTools";
import { Badge, Button, Card, Skeleton } from "../../components/ui";
import { SlideDrawer } from "../../components/ui/SlideDrawer";
import { useDebouncedValue } from "../../hooks/useDebouncedValue";
import { relativeTime } from "../../relativeTime";
import { detectClientLabel } from "../clientDetect";
import "../../components/common/management.css";
import "./user-logs.css";

const PAGE_SIZE = 50;

const activityRanges = ["24h", "7d", "30d", "all"] as const;
const accessRanges = ["1h", "24h", "7d"] as const;
const accessOutboundGroups = [
  "",
  "direct",
  "unlock",
  "relay",
  "block",
] as const;

const activityActionList = [
  "ip_burst",
  "quota_exhausted",
  "quota_warn",
  "delete",
  "disable",
  "reset_credentials",
  "reset_token",
  "self_reset_token",
  "create",
  "update",
  "enable",
  "unsuspend",
  "renew",
  "add_traffic",
  "reset_traffic",
  "node_quota_update",
  "node_quota_remove",
  "node_quota_renew",
  "policy",
  "policy_group_apply",
  "group_member_add",
  "group_member_update",
  "group_member_leave",
  "tg_reset",
  "monthly_reset",
  "expiry_remind",
  "pull",
] as const;

const riskActionSet = new Set([
  "ip_burst",
  "quota_exhausted",
  "delete",
  "reset_credentials",
  "disable",
  "quota_warn",
]);

export type UserLogView = "activity" | "access";
type ActivityCategory = "" | "admin" | "sub" | "system" | "risk";
type OutboundGroup = (typeof accessOutboundGroups)[number];
type AccessMode = "raw" | "target" | "source_ip";

type DiffPair = {
  field: string;
  oldValue?: string;
  newValue: string;
};

type ActivityDisplayRow =
  | { kind: "single"; dayKey: string; item: UserActivityLog }
  | {
      kind: "fold";
      uid: string;
      dayKey: string;
      item: UserActivityLog;
      group: UserActivityLog[];
      ips: string[];
    };

function actionDotClass(action: string, category: string) {
  if (
    action === "ip_burst" ||
    action === "quota_exhausted" ||
    action === "delete"
  ) {
    return "statusDot isDanger";
  }
  if (
    action === "disable" ||
    action === "reset_credentials" ||
    action === "reset_token" ||
    action === "self_reset_token" ||
    action === "quota_warn" ||
    action === "expiry_remind" ||
    category === "system"
  ) {
    return "statusDot isWarning";
  }
  if (action === "create" || action === "enable" || action === "unsuspend") {
    return "statusDot isOnline";
  }
  if (category === "admin") {
    return "statusDot userLogsDotInfo";
  }
  return "statusDot";
}

function actionBadgeTone(action: string, category: string) {
  if (
    action === "ip_burst" ||
    action === "quota_exhausted" ||
    action === "delete"
  ) {
    return "danger";
  }
  if (
    action === "disable" ||
    action === "reset_credentials" ||
    action === "reset_token" ||
    action === "self_reset_token" ||
    action === "quota_warn" ||
    category === "system"
  ) {
    return "warning";
  }
  if (action === "create" || action === "enable" || action === "unsuspend") {
    return "success";
  }
  if (category === "admin") {
    return "info";
  }
  return "";
}

function categoryBadgeClass(cat: string) {
  if (cat === "admin") return "info";
  if (cat === "system") return "warning";
  return "";
}

function outboundBadgeClass(outbound: string) {
  const lower = outbound.toLowerCase();
  if (!lower || lower === "direct") return "";
  if (lower === "block" || lower === "reject") return "danger";
  if (lower.startsWith("unlock")) return "success";
  if (lower.startsWith("relay")) return "info";
  return "warning";
}

function localDayKey(unixSec: number) {
  const d = new Date(unixSec * 1000);
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

function formatDayLabel(
  dayKey: string,
  unixSec: number,
  locale: string,
  todayLabel: string,
  yesterdayLabel: string,
) {
  const nowSec = Math.floor(Date.now() / 1000);
  const todayKey = localDayKey(nowSec);
  const yesterdayKey = localDayKey(nowSec - 86400);
  const dateText = new Date(unixSec * 1000).toLocaleDateString(locale, {
    month: "short",
    day: "numeric",
  });
  if (dayKey === todayKey) return `${todayLabel} · ${dateText}`;
  if (dayKey === yesterdayKey) return `${yesterdayLabel} · ${dateText}`;
  return new Date(unixSec * 1000).toLocaleDateString(locale, {
    year: "numeric",
    month: "short",
    day: "numeric",
  });
}

function parseDetailDiffs(
  detail: string,
  translateField: (key: string) => string,
): DiffPair[] | null {
  if (!detail || !detail.includes("→")) return null;
  const segments = detail
    .split(/;\s*/)
    .map((s) => s.trim())
    .filter(Boolean);
  if (!segments.length) return null;
  const pairs: DiffPair[] = [];
  for (const seg of segments) {
    const arrowIdx = seg.indexOf("→");
    if (arrowIdx === -1) {
      pairs.push({ field: "", newValue: seg });
      continue;
    }
    const left = seg.slice(0, arrowIdx).trim();
    const right = seg.slice(arrowIdx + 1).trim();
    const match = left.match(
      /^(quota|expiry|reset day|username|status|policy|renew)\s*(.*)$/i,
    );
    if (match) {
      const rawKey = match[1].toLowerCase().replace(/\s+/g, "_");
      const oldPart = match[2].trim();
      pairs.push({
        field: translateField(rawKey),
        oldValue: oldPart || undefined,
        newValue: right,
      });
    } else {
      pairs.push({ field: "", oldValue: left, newValue: right });
    }
  }
  return pairs.length ? pairs : null;
}

const SPARK_SLOTS = ["b0", "b1", "b2", "b3", "b4", "b5", "b6"] as const;

function handleRowKeyDown(
  event: KeyboardEvent<HTMLTableRowElement>,
  action: () => void,
) {
  if (
    event.target === event.currentTarget &&
    (event.key === "Enter" || event.key === " ")
  ) {
    event.preventDefault();
    action();
  }
}

function Sparkline({ buckets }: { buckets?: number[] }) {
  const data = buckets?.length ? buckets : [0, 0, 0, 0, 0, 0, 0];
  const max = Math.max(...data, 1);
  return (
    <svg
      width="48"
      height="22"
      viewBox="0 0 48 22"
      className="userLogsSpark"
      aria-hidden="true"
    >
      {SPARK_SLOTS.map((slot, i) => {
        const v = data[i] ?? 0;
        const h = v > 0 ? Math.max(3, Math.round((v / max) * 20)) : 2;
        const opacity =
          i === SPARK_SLOTS.length - 1 ? 0.85 : v > 0 ? 0.32 : 0.14;
        return (
          <rect
            key={slot}
            x={i * 7}
            y={22 - h}
            width="4.5"
            height={h}
            rx="1.5"
            fill="currentColor"
            opacity={opacity}
          />
        );
      })}
    </svg>
  );
}

function ActivityLogsSection({
  headerLeft,
  users,
  userMap,
  selectedUserId,
  onSelectUserId,
  onOpenUser,
  onJumpAccess,
}: {
  headerLeft: ReactNode;
  users: User[];
  userMap: ReadonlyMap<number, User>;
  selectedUserId?: number;
  onSelectUserId: (id?: number) => void;
  onOpenUser: (user: User) => void;
  onJumpAccess: (userId: number) => void;
}) {
  const { t, i18n } = useTranslation();
  const [category, setCategory] = useState<ActivityCategory>("");
  const [action, setAction] = useState("");
  const [range, setRange] = useState<(typeof activityRanges)[number]>("7d");
  const [query, setQuery] = useState("");
  const [foldPulls, setFoldPulls] = useState(true);
  const [expandedFolds, setExpandedFolds] = useState<Set<string>>(
    () => new Set(),
  );
  const [inspected, setInspected] = useState<UserActivityLog | null>(null);
  const [exporting, setExporting] = useState<"csv" | "json" | null>(null);
  const debouncedQuery = useDebouncedValue(query, 250);

  const buildParams = (
    extra?: Record<string, string>,
    searchQuery = debouncedQuery,
  ) => {
    const p = new URLSearchParams();
    if (selectedUserId) p.set("user_id", String(selectedUserId));
    if (category) p.set("category", category);
    if (action) p.set("action", action);
    if (range) p.set("range", range);
    if (searchQuery.trim()) p.set("q", searchQuery.trim());
    if (extra) {
      for (const [k, v] of Object.entries(extra)) p.set(k, v);
    }
    return p;
  };

  const logs = useInfiniteQuery({
    queryKey: [
      "user-activity-logs",
      selectedUserId ?? 0,
      category,
      action,
      range,
      debouncedQuery,
    ],
    initialPageParam: null as { uid: string; created_at: number } | null,
    queryFn: ({ pageParam }) => {
      const q = buildParams({ limit: String(PAGE_SIZE) });
      if (pageParam) {
        q.set("before_time", String(pageParam.created_at));
        q.set("before_uid", pageParam.uid);
      }
      return api<UserActivityLogResponse>(
        `users/logs/activity?${q.toString()}`,
      );
    },
    getNextPageParam: (page) => (page.has_more ? page.items.at(-1) : undefined),
    staleTime: 10000,
  });

  const firstPage = logs.data?.pages[0];
  const summary = firstPage?.summary;
  const combined = useMemo(
    () => logs.data?.pages.flatMap((page) => page.items) ?? [],
    [logs.data],
  );
  const total = firstPage?.total ?? combined.length;

  const displayRows = useMemo<ActivityDisplayRow[]>(() => {
    if (!foldPulls) {
      return combined.map((item) => ({
        kind: "single",
        dayKey: localDayKey(item.created_at),
        item,
      }));
    }
    const out: ActivityDisplayRow[] = [];
    let i = 0;
    while (i < combined.length) {
      const cur = combined[i];
      const dayKey = localDayKey(cur.created_at);
      if (cur.category === "sub" && cur.action === "pull") {
        const group = [cur];
        let j = i + 1;
        while (
          j < combined.length &&
          combined[j].category === "sub" &&
          combined[j].action === "pull" &&
          combined[j].user_id === cur.user_id &&
          localDayKey(combined[j].created_at) === dayKey
        ) {
          group.push(combined[j]);
          j++;
        }
        if (group.length > 1) {
          const ips = Array.from(
            new Set(group.map((g) => g.client_ip).filter(Boolean)),
          );
          out.push({
            kind: "fold",
            uid: `fold:${cur.uid}:${group.length}`,
            dayKey,
            item: cur,
            group,
            ips,
          });
        } else {
          out.push({ kind: "single", dayKey, item: cur });
        }
        i = j;
      } else {
        out.push({ kind: "single", dayKey, item: cur });
        i++;
      }
    }
    return out;
  }, [combined, foldPulls]);

  const foldedCount = combined.length - displayRows.length;
  const hasFilters = Boolean(category || action || selectedUserId || query);
  const selectedUser = selectedUserId ? userMap.get(selectedUserId) : undefined;

  async function handleExport(format: "csv" | "json") {
    if (exporting) return;
    setExporting(format);
    try {
      const count = await downloadUserLogs(
        "activity",
        buildParams({ format, all: "1" }, query),
      );
      toast.success(
        count === null
          ? t("usersUI.logs.exported")
          : t("auditLogs.exportCount", { count }),
      );
    } catch (error) {
      toast.error((error as Error).message);
    } finally {
      setExporting(null);
    }
  }

  function translateDiffField(key: string) {
    return t(`usersUI.logs.diffFields.${key}`, { defaultValue: key });
  }

  function renderDetailCell(item: UserActivityLog) {
    if (item.action === "pull" && item.category === "sub") {
      return (
        <div className="userLogSubDetail">
          <Badge>{item.format || "sub"}</Badge>
          <span>
            {t("usersUI.logs.subPullSummary", {
              format: item.format || "auto",
              count: item.endpoint_count ?? 0,
            })}
          </span>
          {item.user_agent && (
            <Badge title={item.user_agent}>
              {detectClientLabel(item.user_agent, t)}
            </Badge>
          )}
        </div>
      );
    }
    const diffs = parseDetailDiffs(item.detail, translateDiffField);
    if (diffs) {
      return (
        <div className="userLogsDiffList">
          {diffs.map((d, idx) => (
            <span key={`${d.field}-${idx}`} className="userLogsDiffItem">
              {d.field && <span className="userLogsDiffKey">{d.field}</span>}
              {d.oldValue && (
                <>
                  <span className="userLogsDiffOld">{d.oldValue}</span>
                  <span>→</span>
                </>
              )}
              <span className="userLogsDiffNew">{d.newValue}</span>
            </span>
          ))}
        </div>
      );
    }
    return <span>{item.detail || "—"}</span>;
  }

  const userMenuGroups: ActionMenuItem[][] = [
    [
      {
        id: "all",
        label: t("usersUI.logs.allUsers"),
        icon: !selectedUserId ? <Check size={14} /> : undefined,
        onSelect: () => onSelectUserId(undefined),
      },
    ],
    users.map((u) => ({
      id: String(u.id),
      label: `${u.username} (#${u.id})`,
      icon: selectedUserId === u.id ? <Check size={14} /> : undefined,
      onSelect: () => onSelectUserId(u.id),
    })),
  ];

  const actionMenuGroups: ActionMenuItem[][] = [
    [
      {
        id: "all",
        label: t("usersUI.logs.allActions"),
        icon: !action ? <Check size={14} /> : undefined,
        onSelect: () => setAction(""),
      },
    ],
    activityActionList.map((act) => ({
      id: act,
      label: t(`usersUI.logs.actions.${act}`, { defaultValue: act }),
      icon: action === act ? <Check size={14} /> : undefined,
      danger: act === "delete" || act === "ip_burst",
      onSelect: () => setAction(act),
    })),
  ];

  const pillDefs: {
    value: ActivityCategory;
    label: string;
    dot?: string;
    count?: number;
  }[] = [
    {
      value: "",
      label: t("usersUI.logs.categories.all"),
      count: summary?.all,
    },
    {
      value: "admin",
      label: t("usersUI.logs.categories.admin"),
      dot: "statusDot userLogsDotInfo",
      count: summary?.admin,
    },
    {
      value: "sub",
      label: t("usersUI.logs.categories.sub"),
      count: summary?.sub,
    },
    {
      value: "system",
      label: t("usersUI.logs.categories.system"),
      dot: "statusDot isWarning",
      count: summary?.system,
    },
  ];
  if ((summary?.risk ?? 0) > 0 || category === "risk") {
    pillDefs.push({
      value: "risk",
      label: t("usersUI.logs.categories.risk"),
      dot: "statusDot isDanger",
      count: summary?.risk,
    });
  }

  let lastDayKey = "";

  return (
    <div className="userLogsSection">
      <div className="userLogsHeaderBar">
        <div className="userLogsHeaderLeft">{headerLeft}</div>
        <div className="userLogsHeaderRight">
          <fieldset className="userLogsRange" aria-label={t("dashboard.range")}>
            {activityRanges.map((r) => (
              <button
                type="button"
                key={r}
                aria-pressed={range === r}
                onClick={() => setRange(r)}
              >
                {t(`usersUI.logs.shortRanges.${r}`, {
                  defaultValue: t(`usersUI.logs.ranges.${r}`),
                })}
              </button>
            ))}
          </fieldset>
          <ActionMenu
            aria-label={t("usersUI.logs.export")}
            triggerClassName="subtle"
            trigger={
              <>
                <Download size={13} aria-hidden="true" />
                {t("usersUI.logs.export")}
                <ChevronDown size={12} aria-hidden="true" />
              </>
            }
            groups={[
              [
                {
                  id: "csv",
                  label: t("auditLogs.exportCsv"),
                  disabled: exporting !== null,
                  onSelect: () => void handleExport("csv"),
                },
                {
                  id: "json",
                  label: t("auditLogs.exportJson"),
                  disabled: exporting !== null,
                  onSelect: () => void handleExport("json"),
                },
              ],
            ]}
          />
          <Button
            className="subtle iconBtn"
            aria-label={t("refresh")}
            title={t("refresh")}
            disabled={logs.isFetching}
            onClick={() => void logs.refetch()}
          >
            <RefreshCw
              size={14}
              aria-hidden="true"
              className={logs.isFetching ? "userLogsSpin" : undefined}
            />
          </Button>
        </div>
      </div>

      {summary && (
        <div className="userLogsStatStrip">
          <button
            type="button"
            className="userLogsStatBox"
            aria-pressed={category === ""}
            onClick={() => setCategory("")}
          >
            <span className="userLogsStatLabel">
              <span>{t("usersUI.logs.stats.totalActivity")}</span>
              <code>{range}</code>
            </span>
            <span className="userLogsStatRow">
              <span className="userLogsStatVal">
                {summary.all.toLocaleString(i18n.language)}
              </span>
              <Sparkline buckets={summary.buckets} />
            </span>
          </button>
          <button
            type="button"
            className="userLogsStatBox"
            aria-pressed={category === "admin"}
            onClick={() => setCategory("admin")}
          >
            <span className="userLogsStatLabel">
              <span>{t("usersUI.logs.categories.admin")}</span>
              <span className="statusDot userLogsDotInfo" aria-hidden="true" />
            </span>
            <span className="userLogsStatRow">
              <span className="userLogsStatVal">
                {summary.admin.toLocaleString(i18n.language)}
              </span>
              <span className="userLogsStatMeta">
                {t("usersUI.logs.stats.actors", {
                  count: summary.unique_actors,
                })}
              </span>
            </span>
          </button>
          <button
            type="button"
            className="userLogsStatBox"
            aria-pressed={category === "sub"}
            onClick={() => setCategory("sub")}
          >
            <span className="userLogsStatLabel">
              <span>{t("usersUI.logs.categories.sub")}</span>
              <span className="statusDot" aria-hidden="true" />
            </span>
            <span className="userLogsStatRow">
              <span className="userLogsStatVal">
                {summary.sub.toLocaleString(i18n.language)}
              </span>
              <span className="userLogsStatMeta">
                {t("usersUI.logs.stats.subIps", {
                  count: summary.unique_sub_ips,
                })}
              </span>
            </span>
          </button>
          <button
            type="button"
            className="userLogsStatBox"
            aria-pressed={category === "risk"}
            onClick={() => setCategory("risk")}
          >
            <span className="userLogsStatLabel">
              <span>{t("usersUI.logs.stats.riskEvents")}</span>
              {summary.risk > 0 && (
                <span className="statusDot isDanger" aria-hidden="true" />
              )}
            </span>
            <span className="userLogsStatRow">
              <span
                className="userLogsStatVal"
                data-tone={summary.risk > 0 ? "danger" : undefined}
              >
                {summary.risk.toLocaleString(i18n.language)}
              </span>
              <span className="userLogsStatMeta">
                {t("usersUI.logs.stats.riskHint")}
              </span>
            </span>
          </button>
        </div>
      )}

      <div className="managementToolbar userLogsToolbar">
        <fieldset
          className="hostPills"
          aria-label={t("usersUI.logs.columns.category")}
        >
          {pillDefs.map((p) => (
            <button
              type="button"
              key={p.value || "all"}
              aria-pressed={category === p.value}
              onClick={() => setCategory(p.value)}
            >
              {p.dot && <span className={p.dot} aria-hidden="true" />}
              <span>{p.label}</span>
              {p.count !== undefined && (
                <span className="pillCount">
                  {p.count.toLocaleString(i18n.language)}
                </span>
              )}
            </button>
          ))}
        </fieldset>

        <div className="toolbarGroup userLogsToolbarControls">
          <SearchBox
            label={t("usersUI.logs.searchActivityPlaceholder")}
            value={query}
            onChange={setQuery}
          />
          <ActionMenu
            aria-label={t("usersUI.logs.columns.user")}
            trigger={
              <>
                <UserIcon size={13} aria-hidden="true" />
                {selectedUser?.username ??
                  (selectedUserId
                    ? `#${selectedUserId}`
                    : t("usersUI.logs.allUsers"))}
                <ChevronDown size={12} aria-hidden="true" />
              </>
            }
            groups={userMenuGroups}
          />
          <ActionMenu
            aria-label={t("usersUI.logs.columns.event")}
            trigger={
              <>
                <ListFilter size={13} aria-hidden="true" />
                {action
                  ? t(`usersUI.logs.actions.${action}`, {
                      defaultValue: action,
                    })
                  : t("usersUI.logs.allActions")}
                <ChevronDown size={12} aria-hidden="true" />
              </>
            }
            groups={actionMenuGroups}
          />
          <button
            type="button"
            className="btn sm userLogsToggleBtn"
            aria-pressed={foldPulls}
            title={t("usersUI.logs.foldPullsHint")}
            onClick={() => {
              setFoldPulls((v) => !v);
              setExpandedFolds(new Set());
            }}
          >
            <Layers size={13} aria-hidden="true" />
            {t("usersUI.logs.foldPulls")}
          </button>
          {hasFilters && (
            <Button
              className="ghost sm"
              onClick={() => {
                setCategory("");
                setAction("");
                setQuery("");
                onSelectUserId(undefined);
              }}
            >
              <X size={13} aria-hidden="true" />
              {t("usersUI.clear")}
            </Button>
          )}
        </div>
      </div>

      {logs.error ? (
        <ErrorState error={logs.error} retry={logs.refetch} />
      ) : logs.isPending ? (
        <Skeleton />
      ) : !displayRows.length ? (
        <Card className="userLogsEmptyCard">
          <EmptyState
            title={t("usersUI.logs.emptyActivity")}
            desc={t("usersUI.logs.emptyActivityHint")}
          />
        </Card>
      ) : (
        <>
          <div className="managementTableWrap userLogsTableWrap">
            <table
              className="managementTable userLogsTable"
              aria-label={t("usersUI.logs.activityTab")}
            >
              <thead>
                <tr>
                  <th scope="col">{t("usersUI.logs.columns.time")}</th>
                  <th scope="col">{t("usersUI.logs.columns.user")}</th>
                  <th scope="col">{t("usersUI.logs.columns.eventCategory")}</th>
                  <th scope="col">{t("usersUI.logs.columns.detail")}</th>
                  <th scope="col">{t("usersUI.logs.columns.actorIp")}</th>
                  <th scope="col" className="userLogsChevronCol" />
                </tr>
              </thead>
              <tbody>
                {displayRows.map((row) => {
                  const showDay = row.dayKey !== lastDayKey;
                  if (showDay) lastDayKey = row.dayKey;

                  const dayDivider = showDay ? (
                    <tr key={`day-${row.dayKey}`} className="userLogsDayRow">
                      <td colSpan={6}>
                        {formatDayLabel(
                          row.dayKey,
                          row.item.created_at,
                          i18n.language,
                          t("usersUI.logs.today"),
                          t("usersUI.logs.yesterday"),
                        )}
                      </td>
                    </tr>
                  ) : null;

                  if (row.kind === "fold") {
                    const expanded = expandedFolds.has(row.uid);
                    const multiIp = row.ips.length >= 3;
                    const dt = new Date(row.item.created_at * 1000);
                    const liveUser = row.item.user_id
                      ? userMap.get(row.item.user_id)
                      : undefined;
                    return (
                      <Fragment key={row.uid}>
                        {dayDivider}
                        <tr
                          className="userLogsRow"
                          tabIndex={0}
                          onClick={() =>
                            setExpandedFolds((cur) => {
                              const next = new Set(cur);
                              if (next.has(row.uid)) next.delete(row.uid);
                              else next.add(row.uid);
                              return next;
                            })
                          }
                          onKeyDown={(e) =>
                            handleRowKeyDown(e, () =>
                              setExpandedFolds((cur) => {
                                const next = new Set(cur);
                                if (next.has(row.uid)) next.delete(row.uid);
                                else next.add(row.uid);
                                return next;
                              }),
                            )
                          }
                        >
                          <td className="tabular-nums userLogsTimeCell">
                            <span className="userLogsFoldTime">
                              <ChevronRight
                                size={12}
                                aria-hidden="true"
                                className={
                                  expanded
                                    ? "userLogsFoldCaret isOpen"
                                    : "userLogsFoldCaret"
                                }
                              />
                              <time
                                dateTime={dt.toISOString()}
                                title={dt.toLocaleString(i18n.language)}
                              >
                                {dt.toLocaleTimeString(i18n.language, {
                                  hour: "2-digit",
                                  minute: "2-digit",
                                  second: "2-digit",
                                })}
                              </time>
                            </span>
                            <small className="userLogsFoldSubTime">
                              {relativeTime(dt.getTime(), i18n.language)}
                            </small>
                          </td>
                          <td>
                            {liveUser ? (
                              <button
                                type="button"
                                className="userLogUserLink"
                                onClick={(e) => {
                                  e.stopPropagation();
                                  onSelectUserId(liveUser.id);
                                }}
                              >
                                {row.item.username || liveUser.username}
                              </button>
                            ) : (
                              <span className="userLogDeletedUser">
                                {row.item.username || `#${row.item.user_id}`}
                              </span>
                            )}
                          </td>
                          <td className="userLogsEventCell">
                            <span className="userLogsEventMain">
                              <span
                                className={
                                  multiIp ? "statusDot isWarning" : "statusDot"
                                }
                                aria-hidden="true"
                              />
                              {t("usersUI.logs.foldedPulls", {
                                count: row.group.length,
                              })}
                            </span>
                            <span className="userLogsEventSub">
                              {t(
                                expanded
                                  ? "usersUI.logs.clickCollapse"
                                  : "usersUI.logs.clickExpand",
                              )}
                            </span>
                          </td>
                          <td className="userLogsDetailCell">
                            <div className="userLogSubDetail">
                              <Badge>{row.item.format || "sub"}</Badge>
                              <span>
                                {t("usersUI.logs.subPullSummary", {
                                  format: row.item.format || "auto",
                                  count: row.item.endpoint_count ?? 0,
                                })}
                              </span>
                              {row.item.user_agent && (
                                <Badge title={row.item.user_agent}>
                                  {detectClientLabel(row.item.user_agent, t)}
                                </Badge>
                              )}
                              {multiIp && (
                                <Badge className="warning">
                                  {t("usersUI.logs.multiIpCount", {
                                    count: row.ips.length,
                                  })}
                                </Badge>
                              )}
                            </div>
                          </td>
                          <td className="userLogsActorCell">
                            {row.ips[0] ? (
                              <button
                                type="button"
                                className="userLogsIpBtn"
                                title={t("usersUI.logs.filterByIp")}
                                onClick={(e) => {
                                  e.stopPropagation();
                                  setQuery(row.ips[0]);
                                }}
                              >
                                {row.ips[0]}
                              </button>
                            ) : (
                              "—"
                            )}
                            {row.ips.length > 1 && (
                              <span className="userLogsEventSub">
                                {t("usersUI.logs.ipCountSummary", {
                                  count: row.ips.length,
                                })}
                              </span>
                            )}
                          </td>
                          <td className="userLogsChevronCol">
                            <span className="userLogsChevron">
                              <ChevronRight size={13} aria-hidden="true" />
                            </span>
                          </td>
                        </tr>
                        {expanded &&
                          row.group.map((sub) => {
                            const subDt = new Date(sub.created_at * 1000);
                            const isSelected = inspected?.uid === sub.uid;
                            return (
                              <tr
                                key={sub.uid}
                                tabIndex={0}
                                className={
                                  isSelected
                                    ? "userLogsSubRow isSelected"
                                    : "userLogsSubRow"
                                }
                                onClick={() => setInspected(sub)}
                                onKeyDown={(e) =>
                                  handleRowKeyDown(e, () => setInspected(sub))
                                }
                              >
                                <td className="tabular-nums userLogsTimeCell">
                                  <time
                                    dateTime={subDt.toISOString()}
                                    title={subDt.toLocaleString(i18n.language)}
                                  >
                                    {subDt.toLocaleTimeString(i18n.language, {
                                      hour: "2-digit",
                                      minute: "2-digit",
                                      second: "2-digit",
                                    })}
                                  </time>
                                </td>
                                <td className="userLogDeletedUser">
                                  {sub.username || `#${sub.user_id}`}
                                </td>
                                <td className="userLogDeletedUser">
                                  {t("usersUI.logs.actions.pull")}
                                </td>
                                <td className="userLogsDetailCell">
                                  {renderDetailCell(sub)}
                                </td>
                                <td className="userLogsActorCell">
                                  {sub.client_ip ? (
                                    <button
                                      type="button"
                                      className="userLogsIpBtn"
                                      title={t("usersUI.logs.filterByIp")}
                                      onClick={(e) => {
                                        e.stopPropagation();
                                        setQuery(sub.client_ip);
                                      }}
                                    >
                                      {sub.client_ip}
                                    </button>
                                  ) : (
                                    "—"
                                  )}
                                </td>
                                <td className="userLogsChevronCol">
                                  <span className="userLogsChevron">
                                    <ChevronRight
                                      size={13}
                                      aria-hidden="true"
                                    />
                                  </span>
                                </td>
                              </tr>
                            );
                          })}
                      </Fragment>
                    );
                  }

                  const item = row.item;
                  const dt = new Date(item.created_at * 1000);
                  const liveUser = item.user_id
                    ? userMap.get(item.user_id)
                    : undefined;
                  const actionLabel = t(`usersUI.logs.actions.${item.action}`, {
                    defaultValue: item.action,
                  });
                  const catLabel = t(
                    `usersUI.logs.categories.${item.category}`,
                    { defaultValue: item.category },
                  );
                  const isSelected = inspected?.uid === item.uid;
                  return (
                    <Fragment key={item.uid}>
                      {dayDivider}
                      <tr
                        tabIndex={0}
                        className={
                          isSelected ? "userLogsRow isSelected" : "userLogsRow"
                        }
                        onClick={() => setInspected(item)}
                        onKeyDown={(e) =>
                          handleRowKeyDown(e, () => setInspected(item))
                        }
                      >
                        <td className="tabular-nums userLogsTimeCell">
                          <time
                            dateTime={dt.toISOString()}
                            title={dt.toLocaleString(i18n.language)}
                          >
                            {dt.toLocaleTimeString(i18n.language, {
                              hour: "2-digit",
                              minute: "2-digit",
                              second: "2-digit",
                            })}
                          </time>
                          <small>
                            {relativeTime(dt.getTime(), i18n.language)}
                          </small>
                        </td>
                        <td>
                          {liveUser ? (
                            <button
                              type="button"
                              className="userLogUserLink"
                              title={t("usersUI.logs.filterByUser")}
                              onClick={(e) => {
                                e.stopPropagation();
                                onSelectUserId(liveUser.id);
                              }}
                            >
                              {item.username || liveUser.username}
                            </button>
                          ) : (
                            <span className="userLogDeletedUser">
                              {item.username || `#${item.user_id}`}
                            </span>
                          )}
                        </td>
                        <td className="userLogsEventCell">
                          <span className="userLogsEventMain">
                            <span
                              className={actionDotClass(
                                item.action,
                                item.category,
                              )}
                              aria-hidden="true"
                            />
                            {actionLabel}
                          </span>
                          <span className="userLogsEventSub">{catLabel}</span>
                        </td>
                        <td className="userLogsDetailCell">
                          {renderDetailCell(item)}
                        </td>
                        <td className="userLogsActorCell">
                          {item.actor && <span>{item.actor}</span>}
                          {item.client_ip && (
                            <button
                              type="button"
                              className="userLogsIpBtn"
                              title={t("usersUI.logs.filterByIp")}
                              onClick={(e) => {
                                e.stopPropagation();
                                setQuery(item.client_ip);
                              }}
                            >
                              {item.client_ip}
                            </button>
                          )}
                          {!item.actor && !item.client_ip && "—"}
                        </td>
                        <td className="userLogsChevronCol">
                          <span className="userLogsChevron">
                            <ChevronRight size={13} aria-hidden="true" />
                          </span>
                        </td>
                      </tr>
                    </Fragment>
                  );
                })}
              </tbody>
            </table>
          </div>
          <div className="userLogsFooter">
            <span className="muted">
              {t("usersUI.logs.showing", {
                shown: combined.length.toLocaleString(i18n.language),
                total: total.toLocaleString(i18n.language),
              })}
              {foldPulls && foldedCount > 0
                ? ` · ${t("usersUI.logs.foldedSummary", { count: foldedCount })}`
                : ""}
            </span>
            {logs.hasNextPage && (
              <Button
                className="subtle sm"
                disabled={logs.isFetching}
                onClick={() =>
                  void logs.fetchNextPage({ cancelRefetch: false })
                }
              >
                {t(
                  logs.isFetchingNextPage ? "loading" : "usersUI.logs.loadMore",
                )}
              </Button>
            )}
          </div>
        </>
      )}

      {inspected && (
        <SlideDrawer
          width={460}
          title={`${inspected.username || `#${inspected.user_id}`} · ${t(
            `usersUI.logs.actions.${inspected.action}`,
            { defaultValue: inspected.action },
          )}`}
          subtitle={`${inspected.uid} · ${new Date(inspected.created_at * 1000).toLocaleString(i18n.language)}`}
          onClose={() => setInspected(null)}
          footer={
            <div className="userLogsDrawerFoot">
              {inspected.user_id > 0 && (
                <Button
                  className="sm"
                  onClick={() => {
                    onSelectUserId(inspected.user_id);
                    setInspected(null);
                  }}
                >
                  {t("usersUI.logs.onlyThisUser")}
                </Button>
              )}
              {inspected.user_id > 0 && (
                <Button
                  className="sm"
                  onClick={() => {
                    onJumpAccess(inspected.user_id);
                    setInspected(null);
                  }}
                >
                  <Globe size={13} aria-hidden="true" />
                  {t("usersUI.logs.viewUserAccess")}
                </Button>
              )}
              {inspected.user_id > 0 && userMap.has(inspected.user_id) && (
                <Button
                  className="sm subtle"
                  onClick={() => {
                    const u = userMap.get(inspected.user_id);
                    if (u) {
                      setInspected(null);
                      onOpenUser(u);
                    }
                  }}
                >
                  <ExternalLink size={13} aria-hidden="true" />
                  {t("usersUI.logs.openUserDetail")}
                </Button>
              )}
              <Button
                className="sm subtle userLogsDrawerFootEnd"
                onClick={() => {
                  void copyText(JSON.stringify(inspected, null, 2)).then(
                    (ok) => {
                      if (ok) toast.success(t("copied"));
                    },
                  );
                }}
              >
                <Copy size={13} aria-hidden="true" />
                {t("usersUI.logs.copyJson")}
              </Button>
            </div>
          }
        >
          <div className="userLogsDrawerBadges">
            <Badge
              className={actionBadgeTone(inspected.action, inspected.category)}
            >
              <b />
              {t(`usersUI.logs.actions.${inspected.action}`, {
                defaultValue: inspected.action,
              })}
            </Badge>
            <Badge className={categoryBadgeClass(inspected.category)}>
              {t(`usersUI.logs.categories.${inspected.category}`, {
                defaultValue: inspected.category,
              })}
            </Badge>
            {riskActionSet.has(inspected.action) && (
              <Badge className="danger">
                {t("usersUI.logs.categories.risk")}
              </Badge>
            )}
          </div>

          <dl className="userLogsKvList">
            <div>
              <dt>{t("usersUI.logs.columns.user")}</dt>
              <dd className="font-mono">
                {inspected.username || "—"}
                {inspected.user_id > 0 ? ` (#${inspected.user_id})` : ""}
              </dd>
            </div>
            <div>
              <dt>{t("usersUI.logs.drawer.actor")}</dt>
              <dd>{inspected.actor || "—"}</dd>
            </div>
            <div>
              <dt>{t("usersUI.logs.columns.sourceIp")}</dt>
              <dd className="font-mono">{inspected.client_ip || "—"}</dd>
            </div>
            {inspected.format && (
              <div>
                <dt>{t("pullAudit.format")}</dt>
                <dd className="font-mono">
                  {inspected.format} · {inspected.endpoint_count ?? 0}
                </dd>
              </div>
            )}
            {inspected.user_agent && (
              <div>
                <dt>{t("pullAudit.client")}</dt>
                <dd>{detectClientLabel(inspected.user_agent, t)}</dd>
              </div>
            )}
          </dl>

          {(() => {
            const diffs = parseDetailDiffs(
              inspected.detail,
              translateDiffField,
            );
            if (!diffs) return null;
            return (
              <section className="userLogsDrawerSection">
                <h3>{t("usersUI.logs.drawer.changes")}</h3>
                <dl className="userLogsKvList">
                  {diffs.map((d, idx) => (
                    <div key={`${d.field}-${idx}`}>
                      <dt>{d.field || "—"}</dt>
                      <dd className="font-mono">
                        {d.oldValue && (
                          <>
                            <span className="userLogsDiffOld">
                              {d.oldValue}
                            </span>{" "}
                            →{" "}
                          </>
                        )}
                        <span className="userLogsDiffNew">{d.newValue}</span>
                      </dd>
                    </div>
                  ))}
                </dl>
              </section>
            );
          })()}

          {(inspected.user_agent || inspected.detail) && (
            <section className="userLogsDrawerSection">
              <h3>
                {inspected.user_agent
                  ? t("usersUI.logs.drawer.rawUa")
                  : t("usersUI.logs.drawer.rawDetail")}
              </h3>
              <pre className="userLogsRawBlock">
                {inspected.user_agent || inspected.detail}
              </pre>
            </section>
          )}
        </SlideDrawer>
      )}
    </div>
  );
}

function AccessLogsSection({
  headerLeft,
  users,
  nodes,
  userMap,
  selectedUserId,
  onSelectUserId,
  onOpenUser,
  onJumpActivity,
}: {
  headerLeft: ReactNode;
  users: User[];
  nodes: Node[];
  userMap: ReadonlyMap<number, User>;
  selectedUserId?: number;
  onSelectUserId: (id?: number) => void;
  onOpenUser: (user: User) => void;
  onJumpActivity: (userId: number) => void;
}) {
  const { t, i18n } = useTranslation();
  const [nodeId, setNodeId] = useState("");
  const [network, setNetwork] = useState("");
  const [outboundGroup, setOutboundGroup] = useState<OutboundGroup>("");
  const [range, setRange] = useState<(typeof accessRanges)[number]>("24h");
  const [query, setQuery] = useState("");
  const [mode, setMode] = useState<AccessMode>("raw");
  const [inspected, setInspected] = useState<UserAccessLog | null>(null);
  const [exporting, setExporting] = useState<"csv" | "json" | null>(null);
  const debouncedQuery = useDebouncedValue(query, 250);

  const buildParams = (
    extra?: Record<string, string>,
    searchQuery = debouncedQuery,
  ) => {
    const p = new URLSearchParams();
    if (selectedUserId) p.set("user_id", String(selectedUserId));
    if (nodeId) p.set("node_id", nodeId);
    if (network) p.set("network", network);
    if (outboundGroup) p.set("outbound_group", outboundGroup);
    if (range) p.set("range", range);
    if (searchQuery.trim()) p.set("q", searchQuery.trim());
    if (extra) {
      for (const [k, v] of Object.entries(extra)) p.set(k, v);
    }
    return p;
  };

  const filters = [
    selectedUserId ?? 0,
    nodeId,
    network,
    outboundGroup,
    range,
    debouncedQuery,
  ];
  function fetchPage(before: number, limit = PAGE_SIZE) {
    const q = buildParams({ limit: String(limit) });
    if (before) q.set("before_id", String(before));
    if (limit === 1) q.set("skip_totals", "1");
    return api<UserAccessLogResponse>(`users/logs/access?${q}`);
  }
  const logs = useInfiniteQuery({
    queryKey: ["user-access-logs", ...filters],
    initialPageParam: 0,
    queryFn: ({ pageParam }) => fetchPage(pageParam),
    getNextPageParam: (page) =>
      page.has_more ? page.items.at(-1)?.id : undefined,
    refetchInterval: (q) =>
      (q.state.data?.pages.length ?? 0) > 1 ? false : 15000,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    staleTime: 5000,
  });
  const first = logs.data?.pages[0];
  const combined = useMemo(
    () => logs.data?.pages.flatMap((page) => page.items) ?? [],
    [logs.data],
  );
  const latest = useQuery({
    queryKey: ["user-access-logs", "latest", ...filters],
    queryFn: () => fetchPage(0, 1),
    enabled: (logs.data?.pages.length ?? 0) > 1,
    refetchInterval: 15000,
  });
  const hasNewLogs =
    (latest.data?.items[0]?.id ?? 0) > (first?.items[0]?.id ?? 0);

  const byTarget = useMemo(() => {
    if (mode !== "target") return [];
    const map = new Map<
      string,
      {
        host: string;
        hits: number;
        users: Set<string>;
        nodes: Set<string>;
        outbounds: Set<string>;
      }
    >();
    for (const item of combined) {
      const rec = map.get(item.target_host) ?? {
        host: item.target_host,
        hits: 0,
        users: new Set<string>(),
        nodes: new Set<string>(),
        outbounds: new Set<string>(),
      };
      rec.hits += item.hit_count;
      rec.users.add(item.username || `#${item.user_id}`);
      rec.nodes.add(item.node_name || `#${item.node_id}`);
      if (item.outbound) rec.outbounds.add(item.outbound);
      map.set(item.target_host, rec);
    }
    return Array.from(map.values()).sort((a, b) => b.hits - a.hits);
  }, [combined, mode]);

  const bySourceIp = useMemo(() => {
    if (mode !== "source_ip") return [];
    const map = new Map<
      string,
      {
        ip: string;
        hits: number;
        users: Set<string>;
        targets: Set<string>;
      }
    >();
    for (const item of combined) {
      const ip = item.source_ip || "—";
      const rec = map.get(ip) ?? {
        ip,
        hits: 0,
        users: new Set<string>(),
        targets: new Set<string>(),
      };
      rec.hits += item.hit_count;
      rec.users.add(item.username || `#${item.user_id}`);
      rec.targets.add(item.target_host);
      map.set(ip, rec);
    }
    return Array.from(map.values()).sort((a, b) => b.hits - a.hits);
  }, [combined, mode]);

  async function handleExport(format: "csv" | "json") {
    if (exporting) return;
    setExporting(format);
    try {
      const count = await downloadUserLogs(
        "access",
        buildParams({ format, all: "1" }, query),
      );
      toast.success(
        count === null
          ? t("usersUI.logs.exported")
          : t("auditLogs.exportCount", { count }),
      );
    } catch (error) {
      toast.error((error as Error).message);
    } finally {
      setExporting(null);
    }
  }

  const ob = first?.outbound_summary;
  const obHitsTotal = ob
    ? Math.max(
        ob.direct_hits + ob.unlock_hits + ob.relay_hits + ob.block_hits,
        1,
      )
    : 1;
  const tcpPct =
    first && first.total_connections > 0
      ? Math.round(
          ((first.tcp_connections ?? 0) / first.total_connections) * 100,
        )
      : 0;
  const hasFilters = Boolean(
    selectedUserId || nodeId || network || outboundGroup || query,
  );
  const selectedUser = selectedUserId ? userMap.get(selectedUserId) : undefined;
  const selectedNode = nodeId
    ? nodes.find((n) => String(n.id) === nodeId)
    : undefined;

  const userMenuGroups: ActionMenuItem[][] = [
    [
      {
        id: "all",
        label: t("usersUI.logs.allUsers"),
        icon: !selectedUserId ? <Check size={14} /> : undefined,
        onSelect: () => onSelectUserId(undefined),
      },
    ],
    users.map((u) => ({
      id: String(u.id),
      label: `${u.username} (#${u.id})`,
      icon: selectedUserId === u.id ? <Check size={14} /> : undefined,
      onSelect: () => onSelectUserId(u.id),
    })),
  ];

  const nodeMenuGroups: ActionMenuItem[][] = [
    [
      {
        id: "all",
        label: t("usersUI.logs.allNodes"),
        icon: !nodeId ? <Check size={14} /> : undefined,
        onSelect: () => setNodeId(""),
      },
    ],
    nodes.map((n) => ({
      id: String(n.id),
      label: n.name,
      icon: nodeId === String(n.id) ? <Check size={14} /> : undefined,
      onSelect: () => setNodeId(String(n.id)),
    })),
  ];

  const networkMenuGroups: ActionMenuItem[][] = [
    [
      {
        id: "all",
        label: t("usersUI.logs.allNetworks"),
        icon: !network ? <Check size={14} /> : undefined,
        onSelect: () => setNetwork(""),
      },
      {
        id: "tcp",
        label: "TCP",
        icon: network === "tcp" ? <Check size={14} /> : undefined,
        onSelect: () => setNetwork("tcp"),
      },
      {
        id: "udp",
        label: "UDP",
        icon: network === "udp" ? <Check size={14} /> : undefined,
        onSelect: () => setNetwork("udp"),
      },
    ],
  ];

  const outboundPillCounts: Record<OutboundGroup, number | undefined> = {
    "": ob?.all_rows,
    direct: ob?.direct_rows,
    unlock: ob?.unlock_rows,
    relay: ob?.relay_rows,
    block: ob?.block_rows,
  };

  return (
    <div className="userLogsSection">
      <div className="userLogsHeaderBar">
        <div className="userLogsHeaderLeft">{headerLeft}</div>
        <div className="userLogsHeaderRight">
          {(logs.data?.pages.length ?? 0) <= 1 && !hasNewLogs && (
            <span className="userLogsLive">{t("usersUI.logs.liveSync")}</span>
          )}
          <fieldset className="userLogsRange" aria-label={t("dashboard.range")}>
            {accessRanges.map((r) => (
              <button
                type="button"
                key={r}
                aria-pressed={range === r}
                onClick={() => setRange(r)}
              >
                {t(`usersUI.logs.shortRanges.${r}`, {
                  defaultValue: t(`usersUI.logs.ranges.${r}`),
                })}
              </button>
            ))}
          </fieldset>
          <ActionMenu
            aria-label={t("usersUI.logs.export")}
            triggerClassName="subtle"
            trigger={
              <>
                <Download size={13} aria-hidden="true" />
                {t("usersUI.logs.export")}
                <ChevronDown size={12} aria-hidden="true" />
              </>
            }
            groups={[
              [
                {
                  id: "csv",
                  label: t("auditLogs.exportCsv"),
                  disabled: exporting !== null,
                  onSelect: () => void handleExport("csv"),
                },
                {
                  id: "json",
                  label: t("auditLogs.exportJson"),
                  disabled: exporting !== null,
                  onSelect: () => void handleExport("json"),
                },
              ],
            ]}
          />
          {hasNewLogs ? (
            <Button
              className="subtle sm"
              disabled={logs.isFetching}
              onClick={() => void logs.refetch()}
            >
              <RefreshCw size={13} aria-hidden="true" />
              {t("usersUI.logs.newAccess")}
            </Button>
          ) : (
            <Button
              className="subtle iconBtn"
              aria-label={t("refresh")}
              title={t("refresh")}
              disabled={logs.isFetching}
              onClick={() => void logs.refetch()}
            >
              <RefreshCw
                size={14}
                aria-hidden="true"
                className={logs.isFetching ? "userLogsSpin" : undefined}
              />
            </Button>
          )}
        </div>
      </div>

      {first && (
        <div className="userLogsStatStrip">
          <button
            type="button"
            className="userLogsStatBox"
            aria-pressed={mode === "raw"}
            onClick={() => setMode("raw")}
          >
            <span className="userLogsStatLabel">
              <span>{t("usersUI.logs.stats.connections")}</span>
              <code>{range}</code>
            </span>
            <span className="userLogsStatRow">
              <span className="userLogsStatVal">
                {first.total_connections.toLocaleString(i18n.language)}
              </span>
              <span className="userLogsStatMeta font-mono">TCP {tcpPct}%</span>
            </span>
          </button>
          <button
            type="button"
            className="userLogsStatBox"
            aria-pressed={mode === "target"}
            onClick={() => setMode("target")}
          >
            <span className="userLogsStatLabel">
              <span>{t("usersUI.logs.stats.targets")}</span>
            </span>
            <span className="userLogsStatRow">
              <span className="userLogsStatVal">
                {first.unique_targets.toLocaleString(i18n.language)}
              </span>
              <span
                className="userLogsStatMeta font-mono"
                title={first.top_target}
              >
                {first.top_target || t("usersUI.logs.modes.target")}
              </span>
            </span>
          </button>
          <button
            type="button"
            className="userLogsStatBox"
            aria-pressed={mode === "source_ip"}
            onClick={() => setMode("source_ip")}
          >
            <span className="userLogsStatLabel">
              <span>{t("usersUI.logs.stats.sourceIps")}</span>
              {first.unique_source_ips >= 4 && (
                <span className="statusDot isWarning" aria-hidden="true" />
              )}
            </span>
            <span className="userLogsStatRow">
              <span className="userLogsStatVal">
                {first.unique_source_ips.toLocaleString(i18n.language)}
              </span>
              <span className="userLogsStatMeta">
                {t("usersUI.logs.modes.source_ip")}
              </span>
            </span>
          </button>
          <div className="userLogsStatBox">
            <span className="userLogsStatLabel">
              <span>{t("usersUI.logs.stats.outboundSplit")}</span>
              {ob && (
                <code>
                  {Math.round((ob.unlock_hits / obHitsTotal) * 100)}%{" "}
                  {t("usersUI.logs.outbounds.unlock")}
                </code>
              )}
            </span>
            <div className="userLogsRouteDist">
              <div className="userLogsRouteBar" aria-hidden="true">
                {ob && ob.direct_hits > 0 && (
                  <span
                    data-seg="direct"
                    style={{
                      width: `${(ob.direct_hits / obHitsTotal) * 100}%`,
                    }}
                  />
                )}
                {ob && ob.unlock_hits > 0 && (
                  <span
                    data-seg="unlock"
                    style={{
                      width: `${(ob.unlock_hits / obHitsTotal) * 100}%`,
                    }}
                  />
                )}
                {ob && ob.relay_hits > 0 && (
                  <span
                    data-seg="relay"
                    style={{
                      width: `${(ob.relay_hits / obHitsTotal) * 100}%`,
                    }}
                  />
                )}
                {ob && ob.block_hits > 0 && (
                  <span
                    data-seg="block"
                    style={{
                      width: `${(ob.block_hits / obHitsTotal) * 100}%`,
                    }}
                  />
                )}
              </div>
              {ob && (
                <div className="userLogsRouteLegend">
                  <span>
                    {t("usersUI.logs.outbounds.unlock")}{" "}
                    {ob.unlock_hits.toLocaleString(i18n.language)}
                  </span>
                  <span>
                    {t("usersUI.logs.outbounds.block")}{" "}
                    {ob.block_hits.toLocaleString(i18n.language)}
                  </span>
                </div>
              )}
            </div>
          </div>
        </div>
      )}

      <div className="managementToolbar userLogsToolbar">
        <fieldset
          className="hostPills"
          aria-label={t("usersUI.logs.columns.route")}
        >
          {accessOutboundGroups.map((grp) => {
            const dotClass =
              grp === "unlock"
                ? "statusDot isOnline"
                : grp === "relay"
                  ? "statusDot userLogsDotInfo"
                  : grp === "block"
                    ? "statusDot isDanger"
                    : "";
            const cnt = outboundPillCounts[grp];
            return (
              <button
                type="button"
                key={grp || "all"}
                aria-pressed={outboundGroup === grp}
                onClick={() => setOutboundGroup(grp)}
              >
                {dotClass && <span className={dotClass} aria-hidden="true" />}
                <span>{t(`usersUI.logs.outbounds.${grp || "all"}`)}</span>
                {cnt !== undefined && (
                  <span className="pillCount">
                    {cnt.toLocaleString(i18n.language)}
                  </span>
                )}
              </button>
            );
          })}
        </fieldset>

        <div className="toolbarGroup userLogsToolbarControls">
          <SearchBox
            label={t("usersUI.logs.searchAccessPlaceholder")}
            value={query}
            onChange={setQuery}
          />
          <ActionMenu
            aria-label={t("usersUI.logs.columns.user")}
            trigger={
              <>
                <UserIcon size={13} aria-hidden="true" />
                {selectedUser?.username ??
                  (selectedUserId
                    ? `#${selectedUserId}`
                    : t("usersUI.logs.allUsers"))}
                <ChevronDown size={12} aria-hidden="true" />
              </>
            }
            groups={userMenuGroups}
          />
          <ActionMenu
            aria-label={t("usersUI.logs.allNodes")}
            trigger={
              <>
                <Server size={13} aria-hidden="true" />
                {selectedNode?.name ?? t("usersUI.logs.allNodes")}
                <ChevronDown size={12} aria-hidden="true" />
              </>
            }
            groups={nodeMenuGroups}
          />
          <ActionMenu
            aria-label={t("usersUI.logs.allNetworks")}
            trigger={
              <>
                <ListFilter size={13} aria-hidden="true" />
                {network
                  ? network.toUpperCase()
                  : t("usersUI.logs.allNetworks")}
                <ChevronDown size={12} aria-hidden="true" />
              </>
            }
            groups={networkMenuGroups}
          />
          <fieldset
            className="userLogsRange"
            aria-label={t("usersUI.logs.groupByLabel")}
          >
            {(["raw", "target", "source_ip"] as const).map((m) => (
              <button
                type="button"
                key={m}
                aria-pressed={mode === m}
                onClick={() => setMode(m)}
              >
                {t(`usersUI.logs.modes.${m}`)}
              </button>
            ))}
          </fieldset>
          {hasFilters && (
            <Button
              className="ghost sm"
              onClick={() => {
                setNodeId("");
                setNetwork("");
                setOutboundGroup("");
                setQuery("");
                onSelectUserId(undefined);
              }}
            >
              <X size={13} aria-hidden="true" />
              {t("usersUI.clear")}
            </Button>
          )}
        </div>
      </div>

      {logs.error && <ErrorState error={logs.error} retry={logs.refetch} />}
      {logs.isPending ? (
        <Skeleton />
      ) : !logs.data ? null : !combined.length ? (
        <Card className="userLogsEmptyCard">
          <EmptyState
            title={t("usersUI.logs.emptyAccess")}
            desc={t("usersUI.logs.emptyAccessHint")}
          />
        </Card>
      ) : mode === "target" ? (
        <div className="managementTableWrap userLogsTableWrap">
          <table
            className="managementTable userAccessTable"
            aria-label={t("usersUI.logs.modes.target")}
          >
            <thead>
              <tr>
                <th scope="col">{t("usersUI.logs.columns.target")}</th>
                <th scope="col">{t("usersUI.logs.columns.user")}</th>
                <th scope="col">{t("usersUI.logs.columns.nodeInbound")}</th>
                <th scope="col">{t("usersUI.logs.columns.route")}</th>
                <th scope="col" className="userLogsHitsCol">
                  {t("usersUI.logs.columns.hits")}
                </th>
              </tr>
            </thead>
            <tbody>
              {byTarget.map((row) => (
                <tr
                  key={row.host}
                  tabIndex={0}
                  className="userLogsRow"
                  onClick={() => {
                    setQuery(row.host);
                    setMode("raw");
                  }}
                  onKeyDown={(e) =>
                    handleRowKeyDown(e, () => {
                      setQuery(row.host);
                      setMode("raw");
                    })
                  }
                >
                  <td className="font-mono userLogsTargetCell">{row.host}</td>
                  <td>{Array.from(row.users).join(", ")}</td>
                  <td className="userLogDeletedUser">
                    {Array.from(row.nodes).join(", ")}
                  </td>
                  <td>
                    <div className="userLogsRouteBadges">
                      {Array.from(row.outbounds).map((o) => (
                        <Badge key={o} className={outboundBadgeClass(o)}>
                          {o}
                        </Badge>
                      ))}
                    </div>
                  </td>
                  <td className="tabular-nums userLogsHitsCol">
                    <Badge>×{row.hits.toLocaleString(i18n.language)}</Badge>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : mode === "source_ip" ? (
        <div className="managementTableWrap userLogsTableWrap">
          <table
            className="managementTable userAccessTable"
            aria-label={t("usersUI.logs.modes.source_ip")}
          >
            <thead>
              <tr>
                <th scope="col">{t("usersUI.logs.columns.sourceIp")}</th>
                <th scope="col">{t("usersUI.logs.columns.user")}</th>
                <th scope="col">{t("usersUI.logs.stats.targets")}</th>
                <th scope="col" className="userLogsHitsCol">
                  {t("usersUI.logs.columns.hits")}
                </th>
              </tr>
            </thead>
            <tbody>
              {bySourceIp.map((row) => (
                <tr
                  key={row.ip}
                  tabIndex={0}
                  className="userLogsRow"
                  onClick={() => {
                    if (row.ip !== "—") setQuery(row.ip);
                    setMode("raw");
                  }}
                  onKeyDown={(e) =>
                    handleRowKeyDown(e, () => {
                      if (row.ip !== "—") setQuery(row.ip);
                      setMode("raw");
                    })
                  }
                >
                  <td className="font-mono">{row.ip}</td>
                  <td>{Array.from(row.users).join(", ")}</td>
                  <td className="tabular-nums userLogDeletedUser">
                    {row.targets.size.toLocaleString(i18n.language)}
                  </td>
                  <td className="tabular-nums userLogsHitsCol">
                    <Badge>×{row.hits.toLocaleString(i18n.language)}</Badge>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <>
          <div className="managementTableWrap userLogsTableWrap">
            <table
              className="managementTable userAccessTable"
              aria-label={t("usersUI.logs.accessTab")}
            >
              <thead>
                <tr>
                  <th scope="col">{t("usersUI.logs.columns.time")}</th>
                  <th scope="col">{t("usersUI.logs.columns.user")}</th>
                  <th scope="col">{t("usersUI.logs.columns.sourceIp")}</th>
                  <th scope="col">{t("usersUI.logs.columns.target")}</th>
                  <th scope="col">{t("usersUI.logs.columns.nodeInbound")}</th>
                  <th scope="col">{t("usersUI.logs.columns.route")}</th>
                  <th scope="col" className="userLogsHitsCol">
                    {t("usersUI.logs.columns.hits")}
                  </th>
                  <th scope="col" className="userLogsChevronCol" />
                </tr>
              </thead>
              <tbody>
                {combined.map((item) => {
                  const dt = new Date(item.occurred_at * 1000);
                  const liveUser = item.user_id
                    ? userMap.get(item.user_id)
                    : undefined;
                  const target =
                    item.target_port > 0
                      ? `${item.target_host}:${item.target_port}`
                      : item.target_host;
                  const isSelected = inspected?.id === item.id;
                  return (
                    <tr
                      key={item.id}
                      tabIndex={0}
                      className={
                        isSelected ? "userLogsRow isSelected" : "userLogsRow"
                      }
                      onClick={() => setInspected(item)}
                      onKeyDown={(e) =>
                        handleRowKeyDown(e, () => setInspected(item))
                      }
                    >
                      <td className="tabular-nums userLogsTimeCell">
                        <time
                          dateTime={dt.toISOString()}
                          title={dt.toLocaleString(i18n.language)}
                        >
                          {dt.toLocaleString(i18n.language, {
                            month: "2-digit",
                            day: "2-digit",
                            hour: "2-digit",
                            minute: "2-digit",
                            second: "2-digit",
                          })}
                        </time>
                        <small>
                          {relativeTime(dt.getTime(), i18n.language)}
                        </small>
                      </td>
                      <td>
                        {liveUser ? (
                          <button
                            type="button"
                            className="userLogUserLink"
                            title={t("usersUI.logs.filterByUser")}
                            onClick={(e) => {
                              e.stopPropagation();
                              onSelectUserId(liveUser.id);
                            }}
                          >
                            {item.username || liveUser.username}
                          </button>
                        ) : (
                          <span className="userLogDeletedUser">
                            {item.username || `#${item.user_id}`}
                          </span>
                        )}
                      </td>
                      <td className="font-mono">
                        {item.source_ip ? (
                          <button
                            type="button"
                            className="userLogsIpBtn"
                            title={t("usersUI.logs.filterByIp")}
                            onClick={(e) => {
                              e.stopPropagation();
                              setQuery(item.source_ip);
                            }}
                          >
                            {item.source_ip}
                          </button>
                        ) : (
                          "—"
                        )}
                      </td>
                      <td
                        className="font-mono userLogsTargetCell"
                        title={target}
                      >
                        <button
                          type="button"
                          className="userLogsTargetBtn"
                          onClick={(e) => {
                            e.stopPropagation();
                            setQuery(item.target_host);
                          }}
                        >
                          {target}
                        </button>
                      </td>
                      <td className="userLogsNodeCell">
                        <strong>{item.node_name || `#${item.node_id}`}</strong>
                        <small>
                          {item.inbound_name || `#${item.inbound_id}`}
                          {item.protocol ? ` · ${item.protocol}` : ""}
                        </small>
                      </td>
                      <td>
                        <div className="userLogsRouteBadges">
                          <Badge>{item.network.toUpperCase()}</Badge>
                          {item.outbound && (
                            <Badge
                              className={outboundBadgeClass(item.outbound)}
                            >
                              {item.outbound}
                            </Badge>
                          )}
                        </div>
                      </td>
                      <td className="tabular-nums userLogsHitsCol">
                        <Badge>×{item.hit_count}</Badge>
                      </td>
                      <td className="userLogsChevronCol">
                        <span className="userLogsChevron">
                          <ChevronRight size={13} aria-hidden="true" />
                        </span>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          {logs.hasNextPage && (
            <div className="userLogsFooter">
              <span className="muted">
                {t("usersUI.logs.loadedRows", {
                  count: combined.length,
                })}
              </span>
              <Button
                className="subtle sm"
                disabled={logs.isFetching}
                onClick={() =>
                  void logs.fetchNextPage({ cancelRefetch: false })
                }
              >
                {t(
                  logs.isFetchingNextPage ? "loading" : "usersUI.logs.loadMore",
                )}
              </Button>
            </div>
          )}
        </>
      )}

      {inspected && (
        <SlideDrawer
          width={460}
          title={
            inspected.target_port > 0
              ? `${inspected.target_host}:${inspected.target_port}`
              : inspected.target_host
          }
          subtitle={`#${inspected.id} · ${new Date(inspected.occurred_at * 1000).toLocaleString(i18n.language)}`}
          onClose={() => setInspected(null)}
          footer={
            <div className="userLogsDrawerFoot">
              {inspected.user_id > 0 && (
                <Button
                  className="sm"
                  onClick={() => {
                    onJumpActivity(inspected.user_id);
                    setInspected(null);
                  }}
                >
                  <ScrollText size={13} aria-hidden="true" />
                  {t("usersUI.logs.viewUserActivity")}
                </Button>
              )}
              {inspected.user_id > 0 && userMap.has(inspected.user_id) && (
                <Button
                  className="sm subtle"
                  onClick={() => {
                    const u = userMap.get(inspected.user_id);
                    if (u) {
                      setInspected(null);
                      onOpenUser(u);
                    }
                  }}
                >
                  <ExternalLink size={13} aria-hidden="true" />
                  {t("usersUI.logs.openUserDetail")}
                </Button>
              )}
              <Button
                className="sm subtle userLogsDrawerFootEnd"
                onClick={() => {
                  void copyText(JSON.stringify(inspected, null, 2)).then(
                    (ok) => {
                      if (ok) toast.success(t("copied"));
                    },
                  );
                }}
              >
                <Copy size={13} aria-hidden="true" />
                {t("usersUI.logs.copyJson")}
              </Button>
            </div>
          }
        >
          <dl className="userLogsKvList">
            <div>
              <dt>{t("usersUI.logs.columns.user")}</dt>
              <dd className="font-mono">
                {inspected.username || "—"}
                {inspected.user_id > 0 ? ` (#${inspected.user_id})` : ""}
              </dd>
            </div>
            <div>
              <dt>{t("usersUI.logs.columns.sourceIp")}</dt>
              <dd className="font-mono">{inspected.source_ip || "—"}</dd>
            </div>
            <div>
              <dt>{t("usersUI.logs.columns.nodeInbound")}</dt>
              <dd>
                {inspected.node_name || `#${inspected.node_id}`} /{" "}
                {inspected.inbound_name || `#${inspected.inbound_id}`}
              </dd>
            </div>
            <div>
              <dt>{t("usersUI.logs.columns.route")}</dt>
              <dd>
                <div className="userLogsRouteBadges">
                  {inspected.kernel_type && (
                    <Badge>{inspected.kernel_type}</Badge>
                  )}
                  {inspected.protocol && <Badge>{inspected.protocol}</Badge>}
                  <Badge>{inspected.network.toUpperCase()}</Badge>
                  {inspected.outbound && (
                    <Badge className={outboundBadgeClass(inspected.outbound)}>
                      {inspected.outbound}
                    </Badge>
                  )}
                </div>
              </dd>
            </div>
            <div>
              <dt>{t("usersUI.logs.columns.hits")}</dt>
              <dd className="font-mono">×{inspected.hit_count}</dd>
            </div>
          </dl>
        </SlideDrawer>
      )}
    </div>
  );
}

export function UserLogsTab({
  users,
  nodes,
  view,
  onViewChange,
  selectedUserId,
  onSelectUserId,
  onOpenUser,
}: {
  users: User[];
  nodes: Node[];
  view: UserLogView;
  onViewChange: (view: UserLogView) => void;
  selectedUserId?: number;
  onSelectUserId: (id?: number) => void;
  onOpenUser: (user: User) => void;
}) {
  const { t } = useTranslation();
  const userMap = useMemo(() => new Map(users.map((u) => [u.id, u])), [users]);
  const activeUser = selectedUserId ? userMap.get(selectedUserId) : undefined;

  const headerLeft = (
    <>
      <fieldset className="segmented" aria-label={t("usersUI.tabs.logs")}>
        <button
          type="button"
          aria-pressed={view === "activity"}
          onClick={() => onViewChange("activity")}
        >
          <ScrollText size={14} aria-hidden="true" />
          {t("usersUI.logs.activityTab")}
        </button>
        <button
          type="button"
          aria-pressed={view === "access"}
          onClick={() => onViewChange("access")}
        >
          <Globe size={14} aria-hidden="true" />
          {t("usersUI.logs.accessTab")}
        </button>
      </fieldset>
      {selectedUserId && (
        <div className="userLogsActiveFilter">
          <span className="statusDot userLogsDotInfo" aria-hidden="true" />
          <span>
            {t("usersUI.logs.filteredUser", {
              name: activeUser?.username ?? `#${selectedUserId}`,
            })}
          </span>
          <button
            type="button"
            aria-label={t("usersUI.clear")}
            onClick={() => onSelectUserId(undefined)}
          >
            <X size={13} aria-hidden="true" />
          </button>
        </div>
      )}
    </>
  );

  return (
    <div className="userLogsWrap">
      {view === "activity" ? (
        <ActivityLogsSection
          headerLeft={headerLeft}
          users={users}
          userMap={userMap}
          selectedUserId={selectedUserId}
          onSelectUserId={onSelectUserId}
          onOpenUser={onOpenUser}
          onJumpAccess={(uid) => {
            onSelectUserId(uid);
            onViewChange("access");
          }}
        />
      ) : (
        <AccessLogsSection
          headerLeft={headerLeft}
          users={users}
          nodes={nodes}
          userMap={userMap}
          selectedUserId={selectedUserId}
          onSelectUserId={onSelectUserId}
          onOpenUser={onOpenUser}
          onJumpActivity={(uid) => {
            onSelectUserId(uid);
            onViewChange("activity");
          }}
        />
      )}
    </div>
  );
}
