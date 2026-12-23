import { useMutation } from "@tanstack/react-query";
import {
  Activity,
  ArrowDown,
  ArrowUp,
  CalendarPlus,
  ChevronDown,
  ChevronUp,
  DatabaseZap,
  History,
  Pencil,
  ScrollText,
  ShieldCheck,
  TrendingDown,
  TrendingUp,
  Wifi,
} from "lucide-react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import {
  type TrafficPoint,
  type TrafficSummary,
  type User,
  type UserOnlineIPsResponse,
  api,
  bytes,
  client,
  useResource,
} from "../../api";
import { ErrorState } from "../../components/common";
import { ActionMenu } from "../../components/common/ManagementTools";
import { Badge, Button, Dialog, Skeleton } from "../../components/ui";
import { relativeTime } from "../../relativeTime";
import {
  ChartPlaceholder,
  LegendDot,
  type Metric,
  MetricSwitch,
  colors,
  metricValue,
} from "../dashboard/ChartFrame";
import { ProtocolBreakdown, TrafficTrend } from "../dashboard/TrafficCharts";
import { status } from "../subscription";
import type { UserActionsProps } from "./UserActions";
import { Expiry, UserStatus } from "./UserViews";
import { invalidateUserData } from "./userOperations";
import "../dashboard/charts.css";
import "./user-details.css";

const periods = ["24h", "7d", "30d", "all"] as const;
type Period = (typeof periods)[number];
type DrawerTab = "trend" | "nodes" | "protocols" | "online";

const HOUR_SEC = 3600;
const DAY_SEC = 24 * HOUR_SEC;

function bucketSeries(
  series: TrafficPoint[],
  step: number,
  start?: number,
  end?: number,
) {
  if (!series.length) return [];
  const first = start ?? series[0].hour;
  const last = end ?? series[series.length - 1].hour;
  const origin = start ?? 0;
  const bucket = (time: number) =>
    origin + Math.floor((time - origin) / step) * step;
  const map = new Map<number, TrafficPoint>();
  for (let time = bucket(first); time <= last; time += step) {
    map.set(time, { hour: time, upload: 0, download: 0 });
  }
  for (const pt of series) {
    const row = map.get(bucket(pt.hour));
    if (row) {
      row.upload += pt.upload;
      row.download += pt.download;
    }
  }
  return Array.from(map.values());
}

function PeriodDeltaBadge({
  summary,
  range,
}: {
  summary?: TrafficSummary;
  range: Period;
}) {
  const { i18n } = useTranslation();
  if (!summary || range === "all") return null;
  const current = summary.total_upload + summary.total_download;
  const previous = (summary.prev_upload ?? 0) + (summary.prev_download ?? 0);
  if (previous <= 0) return null;
  const delta = (current - previous) / previous;
  const up = delta >= 0;
  const Icon = up ? TrendingUp : TrendingDown;
  const formatted = Math.abs(delta).toLocaleString(i18n.language, {
    style: "percent",
    maximumFractionDigits: 1,
  });
  return (
    <span className="userTrafficDelta" data-tone={up ? "up" : "down"}>
      <Icon size={11} aria-hidden="true" />
      {up ? `+${formatted}` : `-${formatted}`}
    </span>
  );
}

function QuotaForecastBadge({
  user,
  summary,
  range,
}: {
  user: User;
  summary?: TrafficSummary;
  range: Period;
}) {
  const { t } = useTranslation();
  if (!summary || range === "all" || user.traffic_limit <= 0) return null;
  const remaining = user.traffic_limit - user.traffic_used;
  if (remaining <= 0) return null;
  const periodTotal = summary.total_upload + summary.total_download;
  if (periodTotal <= 0) return null;
  const days = range === "24h" ? 1 : range === "7d" ? 7 : 30;
  const dailyAvg = periodTotal / days;
  if (dailyAvg <= 0) return null;
  const estDays = Math.floor(remaining / dailyAvg);
  if (estDays < 1) {
    return (
      <span className="userForecastPill" data-tone="danger">
        {t("userDetails.forecastSoon")}
      </span>
    );
  }
  if (estDays <= 7) {
    return (
      <span
        className="userForecastPill"
        data-tone={estDays <= 3 ? "danger" : "warning"}
      >
        {t("userDetails.forecastDays", { days: estDays })}
      </span>
    );
  }
  return (
    <span className="userForecastPill" data-tone="healthy">
      {t("userDetails.forecastHealthy")}
    </span>
  );
}

function TrendTabPanel({
  data,
  range,
  metric,
  onMetricChange,
  onSwitchTab,
}: {
  data: TrafficSummary;
  range: Period;
  metric: Metric;
  onMetricChange: (m: Metric) => void;
  onSwitchTab: (tab: DrawerTab) => void;
}) {
  const { t, i18n } = useTranslation();
  const total = data.total_upload + data.total_download;
  const selectedTotal = metricValue(
    { upload: data.total_upload, download: data.total_download },
    metric,
  );

  const hourly =
    range === "24h" ||
    (range === "all" &&
      data.series.length > 0 &&
      data.series[data.series.length - 1].hour - data.series[0].hour <=
        3 * DAY_SEC);

  const { peakVal, avgVal } = useMemo(() => {
    const buckets = bucketSeries(
      data.series ?? [],
      hourly ? HOUR_SEC : DAY_SEC,
      data.window_start,
      data.window_end,
    );
    if (!buckets.length) return { peakVal: 0, avgVal: 0 };
    let peak = 0;
    for (const pt of buckets) {
      const val = metricValue(pt, metric);
      if (val > peak) peak = val;
    }
    return {
      peakVal: peak,
      avgVal: Math.round(selectedTotal / buckets.length),
    };
  }, [
    data.series,
    data.window_start,
    data.window_end,
    hourly,
    metric,
    selectedTotal,
  ]);

  const topNode = useMemo(() => {
    const sorted = (data.by_node ?? [])
      .map((n) => ({
        name: n.node_name || t("charts.hostId", { id: n.node_id }),
        value: n.upload + n.download,
      }))
      .filter((n) => n.value > 0)
      .sort((a, b) => b.value - a.value);
    return sorted[0];
  }, [data.by_node, t]);

  const topProto = useMemo(() => {
    const sorted = (data.by_protocol ?? [])
      .map((p) => ({
        name: p.protocol,
        value: p.upload + p.download,
      }))
      .filter((p) => p.value > 0)
      .sort((a, b) => b.value - a.value);
    return sorted[0];
  }, [data.by_protocol]);

  const fmtPct = (v: number) =>
    total > 0
      ? (v / total).toLocaleString(i18n.language, {
          style: "percent",
          maximumFractionDigits: 0,
        })
      : "0%";

  return (
    <div className="userTrafficPanel">
      <div className="userTrafficStatsBar">
        <div className="userTrafficStatNumbers">
          <div className="userTrafficMainMetric">
            <span className="userTrafficMetricLabel">{t("charts.total")}</span>
            <strong
              title={t("exactBytes", {
                n: total.toLocaleString(i18n.language),
              })}
            >
              {bytes(total)}
            </strong>
            <PeriodDeltaBadge summary={data} range={range} />
          </div>
          <span
            className="userTrafficDirMetric"
            title={t("exactBytes", {
              n: data.total_download.toLocaleString(i18n.language),
            })}
          >
            <LegendDot color={colors.download} />
            <span>{bytes(data.total_download)}</span>
          </span>
          <span
            className="userTrafficDirMetric"
            title={t("exactBytes", {
              n: data.total_upload.toLocaleString(i18n.language),
            })}
          >
            <LegendDot color={colors.upload} />
            <span>{bytes(data.total_upload)}</span>
          </span>
        </div>
        <MetricSwitch
          value={metric}
          onChange={onMetricChange}
          label={t("charts.direction")}
        />
      </div>

      {total > 0 ? (
        selectedTotal > 0 && data.series.length > 0 ? (
          <div className="userTrafficChartBox">
            <TrafficTrend metric={metric} summary={data} />
          </div>
        ) : (
          <ChartPlaceholder icon={Activity}>
            {selectedTotal
              ? t("charts.unreported")
              : t("charts.noDirectionTraffic", {
                  direction: t(`charts.${metric}`),
                })}
          </ChartPlaceholder>
        )
      ) : (
        <ChartPlaceholder icon={Activity}>{t("trafficEmpty")}</ChartPlaceholder>
      )}

      {total > 0 && (
        <div className="userTrafficInsightFoot">
          <span className="userTrafficPeakText">
            {t("dashboard.peakAndAvg", {
              peak: bytes(peakVal),
              avg: bytes(avgVal),
              unit: t(hourly ? "dashboard.perHour" : "dashboard.perDay"),
            })}
          </span>
          <div className="userTrafficQuickJumps">
            {topNode && (
              <button
                type="button"
                className="userTrafficJumpBtn"
                onClick={() => onSwitchTab("nodes")}
              >
                {t("userDetails.topNode", {
                  name: topNode.name,
                  share: fmtPct(topNode.value),
                })}
              </button>
            )}
            {topProto && (
              <button
                type="button"
                className="userTrafficJumpBtn"
                onClick={() => onSwitchTab("protocols")}
              >
                {t("userDetails.topProtocol", {
                  name: topProto.name,
                  share: fmtPct(topProto.value),
                })}
              </button>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

function NodesTabPanel({
  data,
  onClose,
}: {
  data: TrafficSummary;
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const rows = (data.by_node ?? [])
    .map((node) => ({
      id: node.node_id,
      name: node.node_name || t("charts.hostId", { id: node.node_id }),
      upload: node.upload,
      download: node.download,
      total: node.upload + node.download,
    }))
    .filter((row) => row.total > 0)
    .sort((a, b) => b.total - a.total || a.id - b.id);

  if (!rows.length) {
    return (
      <ChartPlaceholder icon={Activity}>{t("trafficEmpty")}</ChartPlaceholder>
    );
  }

  const grandTotal = Math.max(
    1,
    data.total_upload + data.total_download ||
      rows.reduce((s, r) => s + r.total, 0),
  );
  const maxVal = Math.max(1, rows[0].total);

  return (
    <div className="userTrafficPanel">
      <div className="userTrafficSubHead">
        <span>{t("userDetails.nodeSplitHint")}</span>
        <span className="userTrafficLegendInline">
          <span>
            <LegendDot color={colors.download} />
            {t("charts.download")}
          </span>
          <span>
            <LegendDot color={colors.upload} />
            {t("charts.upload")}
          </span>
        </span>
      </div>
      <ol className="userTrafficRanking">
        {rows.map((row) => {
          const share = (row.total / grandTotal).toLocaleString(i18n.language, {
            style: "percent",
            maximumFractionDigits: 1,
          });
          const downPct = (100 * row.download) / maxVal;
          const upPct = (100 * row.upload) / maxVal;
          return (
            <li key={row.id}>
              <Link
                to={`/hosts/${row.id}`}
                className="userTrafficNodeRow"
                onClick={onClose}
              >
                <div className="userTrafficNodeTop">
                  <span className="userTrafficNodeName" title={row.name}>
                    {row.name}
                  </span>
                  <span className="userTrafficNodeStats">
                    <small className="userTrafficNodeSplit">
                      <ArrowDown size={10} aria-hidden="true" />
                      {bytes(row.download)}
                      <ArrowUp size={10} aria-hidden="true" />
                      {bytes(row.upload)}
                    </small>
                    <strong>{bytes(row.total)}</strong>
                    <small className="userTrafficNodeShare">{share}</small>
                  </span>
                </div>
                <div className="userTrafficDualTrack" aria-hidden="true">
                  {downPct > 0 && (
                    <span
                      style={{
                        width: `${downPct}%`,
                        background: colors.download,
                      }}
                    />
                  )}
                  {upPct > 0 && (
                    <span
                      style={{
                        width: `${upPct}%`,
                        background: colors.upload,
                      }}
                    />
                  )}
                </div>
              </Link>
            </li>
          );
        })}
      </ol>
    </div>
  );
}

export function UserTrafficDrawer({
  user,
  busy,
  onEdit,
  onQuickChange,
  onAudit,
  onLogs,
  onClose,
}: Pick<
  UserActionsProps,
  "user" | "busy" | "onEdit" | "onQuickChange" | "onAudit" | "onLogs"
> & {
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const [tab, setTab] = useState<DrawerTab>("trend");
  const [range, setRange] = useState<Period>("24h");
  const [metric, setMetric] = useState<Metric>("total");
  const [groupsOpen, setGroupsOpen] = useState(false);

  const traffic = useResource<TrafficSummary>(
    `traffic/summary?range=${range}&user_id=${user.id}`,
  );
  const onlineIPs = useResource<UserOnlineIPsResponse>(
    `users/${user.id}/online-ips`,
    { refetchInterval: 10000 },
  );
  const unsuspend = useMutation({
    mutationFn: () => api(`users/${user.id}/unsuspend`, "POST"),
    onSuccess: async () => {
      await Promise.all([
        invalidateUserData(),
        client.invalidateQueries({ queryKey: [`users/${user.id}/online-ips`] }),
      ]);
      toast.success(t("usersUI.ipGuard.unsuspended"));
    },
    onError: (e) => toast.error(e.message),
  });

  const isSuspended = status(user) === "suspended";
  const onlineCount = onlineIPs.data?.online_ips.length ?? user.online_ips ?? 0;
  const maxOnline =
    onlineIPs.data?.max_online_ips ?? user.policy?.max_online_ips ?? 0;
  const ipOverLimit = maxOnline > 0 && onlineCount > maxOnline;

  const limited = user.traffic_limit > 0;
  const usedRatio = limited
    ? Math.min(1, Math.max(0, user.traffic_used / user.traffic_limit))
    : 0;
  const downRatio = limited
    ? Math.min(1, Math.max(0, user.download_used / user.traffic_limit))
    : 0;
  const upRatio = limited
    ? Math.min(
        Math.max(0, 1 - downRatio),
        Math.max(0, user.upload_used / user.traffic_limit),
      )
    : 0;
  const quotaPct = limited
    ? usedRatio.toLocaleString(i18n.language, {
        style: "percent",
        maximumFractionDigits: 1,
      })
    : "";

  const memberships = (user.memberships ?? []).filter(
    (m) => m.status !== "left",
  );
  const trafficTotal = traffic.data
    ? traffic.data.total_upload + traffic.data.total_download
    : 0;
  const selectedTotal = traffic.data
    ? metricValue(
        {
          upload: traffic.data.total_upload,
          download: traffic.data.total_download,
        },
        metric,
      )
    : 0;

  return (
    <Dialog
      variant="modal"
      size="md"
      className="userTrafficModal"
      title={t("userDetails.trafficTitle", { name: user.username })}
      onClose={onClose}
    >
      <div className="userTrafficDrawer">
        {/* Compact Account Meta + Actions Strip */}
        <div className="userTrafficTopRow">
          <div className="userTrafficMetaCluster">
            <UserStatus user={user} />
            <span className="userTrafficExpiryWrap">
              <Expiry
                seconds={user.next_expire_at || user.expire_at}
                countdown
              />
            </span>
          </div>
          <div className="userTrafficCompactActions">
            {isSuspended && (
              <Button
                className="primary sm"
                disabled={busy || unsuspend.isPending}
                onClick={() => unsuspend.mutate()}
              >
                <ShieldCheck size={13} aria-hidden="true" />
                {t("usersUI.ipGuard.unsuspend")}
              </Button>
            )}
            <Button
              className="sm"
              disabled={busy}
              onClick={() => onQuickChange(user, "plus30")}
            >
              <CalendarPlus size={13} aria-hidden="true" />
              {t("usersUI.form.plus30")}
            </Button>
            <Button
              className="sm"
              disabled={busy}
              onClick={() => onQuickChange(user, "capacity")}
            >
              <DatabaseZap size={13} aria-hidden="true" />
              {t("userDetails.quickCapacity")}
            </Button>
            <ActionMenu
              aria-label={t("userDetails.moreActions")}
              triggerClassName="sm"
              trigger={
                <>
                  {t("userDetails.moreActions")}
                  <ChevronDown size={12} aria-hidden="true" />
                </>
              }
              groups={[
                [
                  {
                    id: "edit",
                    label: t("usersUI.actions.edit"),
                    icon: <Pencil size={14} />,
                    disabled: busy,
                    onSelect: () => onEdit(user),
                  },
                  {
                    id: "audit",
                    label: t("usersUI.actions.audit"),
                    icon: <History size={14} />,
                    onSelect: () => onAudit(user),
                  },
                  {
                    id: "logs",
                    label: t("usersUI.actions.logs"),
                    icon: <ScrollText size={14} />,
                    onSelect: () => onLogs(user),
                  },
                ],
              ]}
            />
          </div>
        </div>

        {/* Slim Quota & Forecast Bar (with collapsible Policy Groups) */}
        <div className="userTrafficQuotaStrip">
          <div className="userTrafficQuotaHead">
            <div className="userTrafficQuotaNums">
              <span className="muted">{t("quota")}</span>
              <strong>{bytes(user.traffic_used)}</strong>
              <span className="muted">
                / {limited ? bytes(user.traffic_limit) : t("unlimited")}
              </span>
              {quotaPct && <small className="muted">({quotaPct})</small>}
            </div>
            <div className="userTrafficQuotaRight">
              <QuotaForecastBadge
                user={user}
                summary={traffic.data}
                range={range}
              />
              {memberships.length > 0 && (
                <button
                  type="button"
                  className="userTrafficGroupsToggle"
                  aria-expanded={groupsOpen}
                  onClick={() => setGroupsOpen((v) => !v)}
                >
                  {t("userDetails.groupsCount", { count: memberships.length })}
                  {groupsOpen ? (
                    <ChevronUp size={12} aria-hidden="true" />
                  ) : (
                    <ChevronDown size={12} aria-hidden="true" />
                  )}
                </button>
              )}
            </div>
          </div>

          {limited ? (
            <div
              className="userTrafficQuotaTrack"
              title={`${t("download")} ${bytes(user.download_used)} · ${t("upload")} ${bytes(user.upload_used)}`}
              aria-hidden="true"
            >
              {downRatio > 0 && (
                <span
                  style={{
                    width: `${(downRatio * 100).toFixed(2)}%`,
                    background: colors.download,
                  }}
                />
              )}
              {upRatio > 0 && (
                <span
                  style={{
                    width: `${(upRatio * 100).toFixed(2)}%`,
                    background: colors.upload,
                  }}
                />
              )}
            </div>
          ) : (
            <div className="userTrafficBreakdown">
              <span>
                <ArrowDown size={11} aria-hidden="true" />
                {bytes(user.download_used)}
              </span>
              <span>
                <ArrowUp size={11} aria-hidden="true" />
                {bytes(user.upload_used)}
              </span>
            </div>
          )}

          {groupsOpen && memberships.length > 0 && (
            <div className="userTrafficGroupsGrid">
              {memberships.map((m) => (
                <div key={m.id} className="userTrafficGroupChip">
                  <span className="userTrafficGroupLabel">
                    <span
                      className="groupColorDot sm"
                      style={{
                        backgroundColor: m.group_color || "var(--primary)",
                      }}
                      aria-hidden="true"
                    />
                    <span className="userTrafficGroupName">
                      {m.group_name || `#${m.group_id}`}
                    </span>
                  </span>
                  <small className="muted">
                    {bytes(m.traffic_used)} /{" "}
                    {m.quota_unlimited
                      ? t("unlimited")
                      : bytes(m.traffic_limit)}
                  </small>
                </div>
              ))}
            </div>
          )}
        </div>

        {/* Single-Row Tabs + Range Switcher */}
        <div className="userTrafficNavRow">
          <div className="userTrafficTabs" role="tablist">
            {(["trend", "nodes", "protocols", "online"] as const).map(
              (item) => (
                <button
                  key={item}
                  type="button"
                  role="tab"
                  aria-selected={tab === item}
                  onClick={() => setTab(item)}
                >
                  {t(`userDetails.tabs.${item}`)}
                  {item === "online" && (onlineCount > 0 || maxOnline > 0) && (
                    <span
                      className="userTrafficTabPill"
                      data-danger={ipOverLimit || undefined}
                    >
                      {maxOnline > 0
                        ? `${onlineCount}/${maxOnline}`
                        : onlineCount}
                    </span>
                  )}
                </button>
              ),
            )}
          </div>
          <fieldset
            className="segmented userTrafficRange"
            aria-label={t("dashboard.range")}
            disabled={tab === "online"}
          >
            {periods.map((period) => (
              <button
                type="button"
                key={period}
                aria-pressed={range === period}
                onClick={() => setRange(period)}
              >
                {t(`dashboard.ranges.${period}`)}
              </button>
            ))}
          </fieldset>
        </div>

        {/* Active Tab Content */}
        {tab === "online" ? (
          <div className="userTrafficPanel">
            {isSuspended && ipOverLimit && (
              <div className="userTrafficAlertStrip">
                <span>
                  {t("userDetails.onlineOverLimitAlert", {
                    online: onlineCount,
                    max: maxOnline,
                  })}
                </span>
                <Button
                  className="primary sm"
                  disabled={busy || unsuspend.isPending}
                  onClick={() => unsuspend.mutate()}
                >
                  {t("usersUI.ipGuard.unsuspend")}
                </Button>
              </div>
            )}
            <div className="userTrafficSubHead">
              <span className="userTrafficOnlineHeading">
                <Wifi size={13} aria-hidden="true" />
                {t("usersUI.ipGuard.onlineListTitle")}
                <Badge className={ipOverLimit ? "danger" : "info"}>
                  {onlineCount}
                  {maxOnline > 0 ? ` / ${maxOnline}` : ""}
                </Badge>
              </span>
              <button
                type="button"
                className="userTrafficJumpBtn"
                onClick={() => onAudit(user)}
              >
                {t("userDetails.pull24hSummary", {
                  pulls: t("usersUI.display.pulls", {
                    count: user.pull_count_24h,
                  }),
                  ips: t("usersUI.display.ips", { count: user.unique_ips_24h }),
                })}
              </button>
            </div>
            {onlineIPs.error ? (
              <ErrorState error={onlineIPs.error} retry={onlineIPs.refetch} />
            ) : !onlineIPs.data ? (
              <Skeleton />
            ) : onlineIPs.data.online_ips.length > 0 ? (
              <div className="userOnlineIpsWrap">
                <table className="userOnlineIpsTable">
                  <thead>
                    <tr>
                      <th scope="col">{t("userDetails.colIp")}</th>
                      <th scope="col">{t("userDetails.colNode")}</th>
                      <th scope="col">{t("userDetails.colLastSeen")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {onlineIPs.data.online_ips.map((entry) => (
                      <tr key={entry.key}>
                        <td>
                          <code className="font-mono">{entry.key}</code>
                        </td>
                        <td className="muted">{entry.node_name}</td>
                        <td className="muted">
                          {relativeTime(entry.last_seen * 1000, i18n.language)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <ChartPlaceholder icon={Wifi}>
                {t("usersUI.ipGuard.noActiveIps")}
              </ChartPlaceholder>
            )}
          </div>
        ) : traffic.error ? (
          <ErrorState error={traffic.error} retry={traffic.refetch} />
        ) : !traffic.data ? (
          <Skeleton />
        ) : tab === "trend" ? (
          <TrendTabPanel
            data={traffic.data}
            range={range}
            metric={metric}
            onMetricChange={setMetric}
            onSwitchTab={setTab}
          />
        ) : tab === "nodes" ? (
          <NodesTabPanel data={traffic.data} onClose={onClose} />
        ) : (
          <div className="userTrafficPanel trafficCanvas userTrafficProtocols">
            {trafficTotal > 0 ? (
              <ProtocolBreakdown
                summary={traffic.data}
                metric={metric}
                total={selectedTotal > 0 ? selectedTotal : trafficTotal}
              />
            ) : (
              <ChartPlaceholder icon={Activity}>
                {t("trafficEmpty")}
              </ChartPlaceholder>
            )}
          </div>
        )}
      </div>
    </Dialog>
  );
}
