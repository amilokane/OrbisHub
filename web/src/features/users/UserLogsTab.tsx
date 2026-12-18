import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import {
  Activity,
  Download,
  Globe,
  RefreshCw,
  ScrollText,
  X,
} from "lucide-react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type Node,
  type User,
  type UserAccessLogResponse,
  type UserActivityLogResponse,
  api,
  downloadUserLogs,
} from "../../api";
import { EmptyState, ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Card,
  Input,
  Select,
  Skeleton,
} from "../../components/ui";
import { useDebouncedValue } from "../../hooks/useDebouncedValue";
import { relativeTime } from "../../relativeTime";
import { detectClientLabel } from "../clientDetect";
import "../../components/common/management.css";
import "./user-logs.css";

const PAGE_SIZE = 50;

const activityCategories = ["", "admin", "sub", "system"] as const;
const activityRanges = ["24h", "7d", "30d", "all"] as const;
const accessRanges = ["1h", "24h", "7d"] as const;

export type UserLogView = "activity" | "access";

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

function ActivityLogsSection({
  users,
  userMap,
  selectedUserId,
  onSelectUserId,
  onOpenUser,
}: {
  users: User[];
  userMap: ReadonlyMap<number, User>;
  selectedUserId?: number;
  onSelectUserId: (id?: number) => void;
  onOpenUser: (user: User) => void;
}) {
  const { t, i18n } = useTranslation();
  const [category, setCategory] =
    useState<(typeof activityCategories)[number]>("");
  const [range, setRange] = useState<(typeof activityRanges)[number]>("7d");
  const [query, setQuery] = useState("");
  const [exporting, setExporting] = useState<"csv" | "json" | null>(null);
  const debouncedQuery = useDebouncedValue(query, 250);
  const buildParams = (
    extra?: Record<string, string>,
    searchQuery = debouncedQuery,
  ) => {
    const p = new URLSearchParams();
    if (selectedUserId) p.set("user_id", String(selectedUserId));
    if (category) p.set("category", category);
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
  const combined = logs.data?.pages.flatMap((page) => page.items) ?? [];
  const total = logs.data?.pages[0]?.total ?? combined.length;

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

  return (
    <div className="userLogsSection">
      <div className="userLogsToolbar">
        <fieldset
          className="segmented"
          aria-label={t("usersUI.logs.columns.category")}
        >
          {activityCategories.map((cat) => (
            <button
              type="button"
              key={cat || "all"}
              aria-pressed={category === cat}
              onClick={() => setCategory(cat)}
            >
              {t(`usersUI.logs.categories.${cat || "all"}`)}
            </button>
          ))}
        </fieldset>
        <Select
          aria-label={t("usersUI.logs.columns.user")}
          value={selectedUserId ? String(selectedUserId) : ""}
          onChange={(e) =>
            onSelectUserId(e.target.value ? Number(e.target.value) : undefined)
          }
        >
          <option value="">{t("usersUI.logs.allUsers")}</option>
          {users.map((u) => (
            <option key={u.id} value={u.id}>
              {u.username} (#{u.id})
            </option>
          ))}
        </Select>
        <Select
          aria-label={t("dashboard.range")}
          value={range}
          onChange={(e) =>
            setRange(e.target.value as (typeof activityRanges)[number])
          }
        >
          {activityRanges.map((r) => (
            <option key={r} value={r}>
              {t(`usersUI.logs.ranges.${r}`)}
            </option>
          ))}
        </Select>
        <Input
          className="userLogsSearch"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder={t("usersUI.logs.searchActivityPlaceholder")}
        />
        <div className="userLogsActions">
          <Button
            className="subtle sm"
            disabled={exporting !== null}
            onClick={() => void handleExport("csv")}
          >
            <Download size={14} aria-hidden="true" />
            {t("auditLogs.exportCsv")}
          </Button>
          <Button
            className="subtle sm"
            disabled={exporting !== null}
            onClick={() => void handleExport("json")}
          >
            <Download size={14} aria-hidden="true" />
            {t("auditLogs.exportJson")}
          </Button>
          <Button
            className="subtle sm"
            disabled={logs.isFetching}
            onClick={() => {
              void logs.refetch();
            }}
          >
            <RefreshCw size={14} aria-hidden="true" />
            {t("refresh")}
          </Button>
        </div>
      </div>

      {logs.error ? (
        <ErrorState error={logs.error} retry={logs.refetch} />
      ) : logs.isPending ? (
        <Skeleton />
      ) : !combined.length ? (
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
                  <th scope="col">{t("usersUI.logs.columns.category")}</th>
                  <th scope="col">{t("usersUI.logs.columns.event")}</th>
                  <th scope="col">{t("usersUI.logs.columns.detail")}</th>
                  <th scope="col">{t("usersUI.logs.columns.actorIp")}</th>
                </tr>
              </thead>
              <tbody>
                {combined.map((item) => {
                  const dt = new Date(item.created_at * 1000);
                  const liveUser = item.user_id
                    ? userMap.get(item.user_id)
                    : undefined;
                  const actionLabel = t(`usersUI.logs.actions.${item.action}`, {
                    defaultValue: item.action,
                  });
                  return (
                    <tr key={item.uid}>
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
                            onClick={() => onOpenUser(liveUser)}
                          >
                            {item.username || liveUser.username}
                          </button>
                        ) : (
                          <span className="userLogDeletedUser">
                            {item.username || `#${item.user_id}`}
                          </span>
                        )}
                      </td>
                      <td>
                        <Badge className={categoryBadgeClass(item.category)}>
                          {t(`usersUI.logs.categories.${item.category}`, {
                            defaultValue: item.category,
                          })}
                        </Badge>
                      </td>
                      <td>
                        <span className="userLogActionLabel">
                          {actionLabel}
                        </span>
                      </td>
                      <td className="userLogsDetailCell">
                        {item.action === "pull" && item.category === "sub" ? (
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
                        ) : (
                          <span>{item.detail || "—"}</span>
                        )}
                      </td>
                      <td className="userLogsActorCell">
                        {item.actor && <span>{item.actor}</span>}
                        {item.client_ip && (
                          <code className="font-mono">{item.client_ip}</code>
                        )}
                        {!item.actor && !item.client_ip && "—"}
                      </td>
                    </tr>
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
    </div>
  );
}

function AccessLogsSection({
  users,
  nodes,
  userMap,
  selectedUserId,
  onSelectUserId,
  onOpenUser,
}: {
  users: User[];
  nodes: Node[];
  userMap: ReadonlyMap<number, User>;
  selectedUserId?: number;
  onSelectUserId: (id?: number) => void;
  onOpenUser: (user: User) => void;
}) {
  const { t, i18n } = useTranslation();
  const [nodeId, setNodeId] = useState("");
  const [network, setNetwork] = useState("");
  const [range, setRange] = useState<(typeof accessRanges)[number]>("24h");
  const [query, setQuery] = useState("");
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
    if (range) p.set("range", range);
    if (searchQuery.trim()) p.set("q", searchQuery.trim());
    if (extra) {
      for (const [k, v] of Object.entries(extra)) p.set(k, v);
    }
    return p;
  };

  const filters = [selectedUserId ?? 0, nodeId, network, range, debouncedQuery];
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
  const combined = logs.data?.pages.flatMap((page) => page.items) ?? [];
  const latest = useQuery({
    queryKey: ["user-access-logs", "latest", ...filters],
    queryFn: () => fetchPage(0, 1),
    enabled: (logs.data?.pages.length ?? 0) > 1,
    refetchInterval: 15000,
  });
  const hasNewLogs =
    (latest.data?.items[0]?.id ?? 0) > (first?.items[0]?.id ?? 0);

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

  return (
    <div className="userLogsSection">
      {first && (
        <dl className="userAccessStats">
          <div>
            <dt>{t("usersUI.logs.stats.connections")}</dt>
            <dd>{first.total_connections.toLocaleString(i18n.language)}</dd>
          </div>
          <div>
            <dt>{t("usersUI.logs.stats.targets")}</dt>
            <dd>{first.unique_targets.toLocaleString(i18n.language)}</dd>
          </div>
          <div>
            <dt>{t("usersUI.logs.stats.sourceIps")}</dt>
            <dd>{first.unique_source_ips.toLocaleString(i18n.language)}</dd>
          </div>
        </dl>
      )}

      <div className="userLogsToolbar">
        <Select
          aria-label={t("usersUI.logs.columns.user")}
          value={selectedUserId ? String(selectedUserId) : ""}
          onChange={(e) =>
            onSelectUserId(e.target.value ? Number(e.target.value) : undefined)
          }
        >
          <option value="">{t("usersUI.logs.allUsers")}</option>
          {users.map((u) => (
            <option key={u.id} value={u.id}>
              {u.username} (#{u.id})
            </option>
          ))}
        </Select>
        <Select
          aria-label={t("usersUI.logs.allNodes")}
          value={nodeId}
          onChange={(e) => setNodeId(e.target.value)}
        >
          <option value="">{t("usersUI.logs.allNodes")}</option>
          {nodes.map((n) => (
            <option key={n.id} value={n.id}>
              {n.name}
            </option>
          ))}
        </Select>
        <Select
          aria-label={t("usersUI.logs.allNetworks")}
          value={network}
          onChange={(e) => setNetwork(e.target.value)}
        >
          <option value="">{t("usersUI.logs.allNetworks")}</option>
          <option value="tcp">TCP</option>
          <option value="udp">UDP</option>
        </Select>
        <Select
          aria-label={t("dashboard.range")}
          value={range}
          onChange={(e) =>
            setRange(e.target.value as (typeof accessRanges)[number])
          }
        >
          {accessRanges.map((r) => (
            <option key={r} value={r}>
              {t(`usersUI.logs.ranges.${r}`)}
            </option>
          ))}
        </Select>
        <Input
          className="userLogsSearch"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder={t("usersUI.logs.searchAccessPlaceholder")}
        />
        <div className="userLogsActions">
          <Button
            className="subtle sm"
            disabled={exporting !== null}
            onClick={() => void handleExport("csv")}
          >
            <Download size={14} aria-hidden="true" />
            {t("auditLogs.exportCsv")}
          </Button>
          <Button
            className="subtle sm"
            disabled={exporting !== null}
            onClick={() => void handleExport("json")}
          >
            <Download size={14} aria-hidden="true" />
            {t("auditLogs.exportJson")}
          </Button>
          <Button
            className="subtle sm"
            disabled={logs.isFetching}
            onClick={() => void logs.refetch()}
          >
            <RefreshCw size={14} aria-hidden="true" />
            {t(hasNewLogs ? "usersUI.logs.newAccess" : "refresh")}
          </Button>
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
                  <th scope="col">{t("usersUI.logs.columns.hits")}</th>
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
                  return (
                    <tr key={item.id}>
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
                            onClick={() => onOpenUser(liveUser)}
                          >
                            {item.username || liveUser.username}
                          </button>
                        ) : (
                          <span className="userLogDeletedUser">
                            {item.username || `#${item.user_id}`}
                          </span>
                        )}
                      </td>
                      <td className="font-mono userLogsIpCell">
                        {item.source_ip || "—"}
                      </td>
                      <td
                        className="font-mono userLogsTargetCell"
                        title={target}
                      >
                        {target}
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
                      <td className="tabular-nums">
                        <Badge>×{item.hit_count}</Badge>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          {logs.hasNextPage && (
            <div className="userLogsFooter">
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

  return (
    <div className="userLogsWrap">
      <div className="userLogsHeaderBar">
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
            <Activity size={13} aria-hidden="true" />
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
      </div>

      {view === "activity" ? (
        <ActivityLogsSection
          users={users}
          userMap={userMap}
          selectedUserId={selectedUserId}
          onSelectUserId={onSelectUserId}
          onOpenUser={onOpenUser}
        />
      ) : (
        <AccessLogsSection
          users={users}
          nodes={nodes}
          userMap={userMap}
          selectedUserId={selectedUserId}
          onSelectUserId={onSelectUserId}
          onOpenUser={onOpenUser}
        />
      )}
    </div>
  );
}
