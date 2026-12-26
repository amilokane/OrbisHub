import { Activity, ArrowRight, Cable, PieChart as PieIcon } from "lucide-react";
import { type CSSProperties, type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  type Dashboard,
  type DashboardRelay,
  type TrafficPoint,
  type TrafficSummary,
  bytes,
} from "../../api";
import {
  SvgDonutChart,
  SvgStackedAreaChart,
} from "../../components/charts/SvgCharts";
import { TrafficBar } from "../../components/common";
import { Card } from "../../components/ui";
import { stackLabel } from "../kernels/stackLabels";
import {
  ChartPlaceholder,
  ChartTip,
  LegendDot,
  type Metric,
  MetricSwitch,
  TrafficTip,
  colors,
  directions,
  metricValue,
} from "./ChartFrame";
import { kernelShareSummary, topologyBreakdown } from "./health";

type Range = TrafficSummary["range"];
const hour = 3600;
const day = 24 * hour;

export function bucketTrafficSeries(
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
  const buckets = new Map<number, TrafficPoint>();
  for (let time = bucket(first); time <= last; time += step) {
    buckets.set(time, { hour: time, upload: 0, download: 0 });
  }
  for (const point of series) {
    const row = buckets.get(bucket(point.hour));
    if (row) {
      row.download += point.download;
      row.upload += point.upload;
    }
  }
  return Array.from(buckets.values());
}

function HostContributionBars({
  summary,
  metric,
  selectedTotal,
}: {
  summary: TrafficSummary;
  metric: Metric;
  selectedTotal: number;
}) {
  const { t, i18n } = useTranslation();
  const rows = (summary.by_node ?? [])
    .map((node) => ({
      id: node.node_id,
      name: node.node_name || t("charts.hostId", { id: node.node_id }),
      upload: node.upload,
      download: node.download,
      value: metricValue(node, metric),
    }))
    .filter((row) => row.value > 0)
    .sort((a, b) => b.value - a.value || a.id - b.id)
    .slice(0, 6);

  if (!rows.length || selectedTotal <= 0) {
    return (
      <ChartPlaceholder icon={Activity}>
        <span>{t("dashboard.emptyTraffic")}</span>
      </ChartPlaceholder>
    );
  }

  const maxRow = Math.max(1, rows[0].value);
  return (
    <ul className="hostContributionList">
      {rows.map((row) => {
        const share = (row.value / selectedTotal).toLocaleString(
          i18n.language,
          {
            style: "percent",
            maximumFractionDigits: 1,
          },
        );
        const downPct = metric === "upload" ? 0 : (100 * row.download) / maxRow;
        const upPct = metric === "download" ? 0 : (100 * row.upload) / maxRow;
        return (
          <li key={row.id}>
            <Link to={`/hosts/${row.id}`} className="hostContributionRow">
              <div className="hostContributionTop">
                <strong>{row.name}</strong>
                <span>
                  {bytes(row.value)} <small>· {share}</small>
                </span>
              </div>
              <div className="dualMeterTrack" aria-hidden="true">
                {downPct > 0 && (
                  <span
                    style={{
                      width: `${downPct}%`,
                      background: "var(--chart-1)",
                    }}
                  />
                )}
                {upPct > 0 && (
                  <span
                    style={{
                      width: `${upPct}%`,
                      background: "var(--chart-2)",
                    }}
                  />
                )}
              </div>
            </Link>
          </li>
        );
      })}
    </ul>
  );
}

export function ObservatoryCard({
  summary,
  range,
  status,
}: {
  summary?: TrafficSummary;
  range: Range;
  status?: ReactNode;
}) {
  const { t, i18n } = useTranslation();
  const [view, setView] = useState<"trend" | "hosts">("trend");
  const [metric, setMetric] = useState<Metric>("total");

  const totals = {
    download: summary?.total_download ?? 0,
    upload: summary?.total_upload ?? 0,
  };
  const total = metricValue(totals, "total");
  const selectedTotal = metricValue(totals, metric);

  const hourly =
    range === "24h" ||
    (range === "all" &&
      !!summary?.series?.length &&
      summary.series[summary.series.length - 1].hour - summary.series[0].hour <=
        3 * day);
  const bucketed = useMemo(
    () =>
      bucketTrafficSeries(
        summary?.series ?? [],
        hourly ? hour : day,
        summary?.window_start,
        summary?.window_end,
      ),
    [summary?.series, summary?.window_start, summary?.window_end, hourly],
  );
  const peakBucket = useMemo(() => {
    let best: TrafficPoint | undefined;
    for (const pt of bucketed) {
      if (!best || metricValue(pt, metric) > metricValue(best, metric)) {
        best = pt;
      }
    }
    return best;
  }, [bucketed, metric]);

  const avgPerBucket =
    bucketed.length > 0 ? Math.round(selectedTotal / bucketed.length) : 0;
  const downShare =
    total > 0
      ? (totals.download / total).toLocaleString(i18n.language, {
          style: "percent",
          maximumFractionDigits: 1,
        })
      : "—";

  let content: ReactNode;
  if (status || !summary) {
    content = (
      <ChartPlaceholder icon={Activity}>
        <span>{status || t("loading")}</span>
      </ChartPlaceholder>
    );
  } else if (total === 0) {
    content = (
      <ChartPlaceholder icon={Activity}>
        <span>{t("dashboard.emptyTraffic")}</span>
        <Link className="overviewViewAll" to="/hosts">
          {t("dashboard.manageHosts")}{" "}
          <ArrowRight size={13} aria-hidden="true" />
        </Link>
      </ChartPlaceholder>
    );
  } else if (view === "hosts") {
    content = (
      <HostContributionBars
        summary={summary}
        metric={metric}
        selectedTotal={selectedTotal}
      />
    );
  } else if (selectedTotal > 0 && summary.series?.length) {
    content = <TrafficTrend summary={summary} metric={metric} />;
  } else {
    content = (
      <ChartPlaceholder icon={Activity}>
        <span>
          {selectedTotal
            ? t("charts.unreported")
            : t("charts.noDirectionTraffic", {
                direction: t(`charts.${metric}`),
              })}
        </span>
      </ChartPlaceholder>
    );
  }

  const isEmpty = Boolean(status || !summary || total === 0);

  return (
    <Card
      className="overviewPanel trafficCanvas"
      data-empty={isEmpty || undefined}
      aria-label={t("dashboard.observatoryTitle")}
    >
      <header className="overviewPanelHeader trafficCanvasHeader">
        <fieldset
          className="overviewUnderlineTabs"
          aria-label={t("dashboard.observatoryTitle")}
        >
          {(["trend", "hosts"] as const).map((mode) => (
            <button
              type="button"
              key={mode}
              aria-pressed={view === mode}
              onClick={() => setView(mode)}
            >
              {t(
                mode === "trend"
                  ? "charts.trend"
                  : "dashboard.hostContribution",
              )}
            </button>
          ))}
        </fieldset>
        {view === "trend" && (
          <MetricSwitch
            value={metric}
            onChange={setMetric}
            label={t("charts.direction")}
          />
        )}
      </header>
      <div className="panelBodyGrow">{content}</div>
      <footer className="panelFooter">
        <div className="panelLegendInline">
          <span>
            <LegendDot color={colors.download} />
            {t("charts.download")} {total > 0 && `(${downShare})`}
          </span>
          <span>
            <LegendDot color={colors.upload} />
            {t("charts.upload")}
          </span>
        </div>
        {total > 0 && peakBucket && (
          <span className="panelStatReadout">
            {t("dashboard.peakAndAvg", {
              peak: bytes(metricValue(peakBucket, metric)),
              avg: bytes(avgPerBucket),
              unit: t(hourly ? "dashboard.perHour" : "dashboard.perDay"),
            })}
          </span>
        )}
      </footer>
    </Card>
  );
}

function RelayPipelineList({ relays }: { relays: DashboardRelay[] }) {
  const { t } = useTranslation();
  if (!relays.length) {
    return (
      <div className="topoEmpty">
        <Cable size={16} aria-hidden="true" />
        <span>{t("dashboard.noRelaysHint")}</span>
        <Link to="/inbounds?tab=relays" className="overviewViewAll">
          {t("relayUI.create")}
          <ArrowRight size={13} aria-hidden="true" />
        </Link>
      </div>
    );
  }

  const sorted = [...relays].sort(
    (a, b) =>
      Number(Boolean(b.enabled && !b.healthy)) -
        Number(Boolean(a.enabled && !a.healthy)) ||
      Number(b.enabled) - Number(a.enabled) ||
      a.id - b.id,
  );

  return (
    <ul className="topoLinkList">
      {sorted.slice(0, 4).map((rel) => {
        const exitLabel =
          rel.exit_name || rel.exit_host || t("relayUI.unknown");
        const broken = rel.enabled && !rel.healthy;
        const tone = !rel.enabled ? "muted" : broken ? "critical" : "healthy";
        const badgeLabel = !rel.enabled
          ? t("disabled")
          : broken && rel.issue
            ? t(`dashboard.relayIssuesShort.${rel.issue}`)
            : t(
                rel.mode === "server_detour"
                  ? "relayUI.shortServer"
                  : rel.mode === "port_forward"
                    ? "relayUI.port_forward"
                    : "relayUI.client_chain",
              );
        return (
          <li key={rel.id}>
            <Link to="/inbounds?tab=relays" className="topoLinkRow">
              <span
                className="topoStatusDot"
                data-tone={tone}
                aria-hidden="true"
              />
              <div className="topoHops">
                <strong>{rel.entry_host || rel.entry_inbound}</strong>
                <span className="topoArrow">→</span>
                <span>{exitLabel}</span>
                {rel.exit_protocol && (
                  <small>{stackLabel(rel.exit_protocol, t)}</small>
                )}
              </div>
              <span className="topoBadge" data-tone={tone}>
                {badgeLabel}
              </span>
            </Link>
          </li>
        );
      })}
    </ul>
  );
}

export function TopologyProtocolCard({
  data,
  summary,
  status,
}: {
  data: Dashboard;
  summary?: TrafficSummary;
  status?: ReactNode;
}) {
  const { t } = useTranslation();
  const [tab, setTab] = useState<"protocol" | "topology">("protocol");
  const total = (summary?.total_upload ?? 0) + (summary?.total_download ?? 0);
  const kernelShare = kernelShareSummary(summary);
  const roles = topologyBreakdown(data.nodes ?? []);
  const relays = data.relays ?? [];
  const brokenRelays = data.relays_broken ?? 0;
  const serverDetourCount = relays.filter(
    (r) => r.enabled && r.mode === "server_detour",
  ).length;
  const clientChainCount = relays.filter(
    (r) => r.enabled && r.mode === "client_chain",
  ).length;
  const portForwardCount = relays.filter(
    (r) => r.enabled && r.mode === "port_forward",
  ).length;
  const extEnabled = data.external_nodes_enabled ?? 0;

  const isProtoEmpty =
    tab === "protocol" && Boolean(status || !summary || total === 0);

  return (
    <Card
      className="overviewPanel trafficCanvas"
      data-empty={isProtoEmpty || undefined}
      aria-label={t("dashboard.stackTopologyTitle")}
    >
      <header className="overviewPanelHeader">
        <fieldset
          className="overviewUnderlineTabs"
          aria-label={t("dashboard.stackTopologyTitle")}
        >
          <button
            type="button"
            aria-pressed={tab === "protocol"}
            onClick={() => setTab("protocol")}
          >
            {t("charts.protocol")}
          </button>
          <button
            type="button"
            aria-pressed={tab === "topology"}
            onClick={() => setTab("topology")}
          >
            {t("dashboard.topologyTab")}
            {brokenRelays > 0 && <b className="todoCount">{brokenRelays}</b>}
          </button>
        </fieldset>
      </header>

      <div className="panelBodyGrow">
        {tab === "protocol" ? (
          status || !summary ? (
            <ChartPlaceholder icon={PieIcon}>
              <span>{status || t("loading")}</span>
            </ChartPlaceholder>
          ) : total === 0 ? (
            <ChartPlaceholder icon={PieIcon}>
              <span>{t("dashboard.emptyProtocol")}</span>
            </ChartPlaceholder>
          ) : (
            <ProtocolBreakdown summary={summary} metric="total" total={total} />
          )
        ) : (
          <div className="topologyStudio">
            <div className="topoStageGrid">
              <div className="topoStageCard">
                <span className="topoStageLabel">
                  {t("dashboard.topoEntryStage")}
                </span>
                <strong>{roles.relay + roles.direct}</strong>
                <small>
                  {t("dashboard.topoEntryDetail", {
                    relay: roles.relay,
                    direct: roles.direct,
                  })}
                </small>
              </div>
              <div className="topoStageCard">
                <span className="topoStageLabel">
                  {t("dashboard.topoRelayStage")}
                </span>
                <strong>{data.relays_enabled ?? 0}</strong>
                <small>
                  {t("dashboard.topoRelayDetail", {
                    detour: serverDetourCount,
                    chain: clientChainCount,
                  })}
                  {portForwardCount > 0
                    ? ` · ${portForwardCount} ${t("relayUI.port_forward")}`
                    : ""}
                </small>
              </div>
              <div className="topoStageCard">
                <span className="topoStageLabel">
                  {t("dashboard.topoExitStage")}
                </span>
                <strong>{roles.residential + extEnabled}</strong>
                <small>
                  {t("dashboard.topoExitDetail", {
                    res: roles.residential,
                    ext: extEnabled,
                    unlock: roles.unlock,
                  })}
                </small>
              </div>
            </div>
            <RelayPipelineList relays={relays} />
          </div>
        )}
      </div>

      <footer className="panelFooter">
        <span className="panelStatReadout">
          {kernelShare
            ? t("dashboard.kernelShareLine", kernelShare)
            : t("dashboard.activeInboundsCount", {
                count: data.inbounds_enabled,
              })}
        </span>
        <Link
          className="overviewViewAll"
          to={tab === "topology" ? "/inbounds?tab=relays" : "/inbounds"}
        >
          {t(
            tab === "topology"
              ? "dashboard.manageRelays"
              : "dashboard.manageInbounds",
          )}
          <ArrowRight size={13} aria-hidden="true" />
        </Link>
      </footer>
    </Card>
  );
}

export function TrafficTrend({
  summary,
  metric,
}: { summary: TrafficSummary; metric: Metric }) {
  const { t, i18n } = useTranslation();
  const { range, series, window_start, window_end } = summary;
  const hourly =
    range === "24h" ||
    (range === "all" &&
      series.length > 0 &&
      series[series.length - 1].hour - series[0].hour <= 3 * day);
  const data = useMemo(
    () =>
      bucketTrafficSeries(
        series,
        hourly ? hour : day,
        window_start,
        window_end,
      ),
    [series, hourly, window_start, window_end],
  );
  const multipleYears =
    data.length > 0 &&
    new Date(data[0].hour * 1000).getUTCFullYear() !==
      new Date(data[data.length - 1].hour * 1000).getUTCFullYear();
  const tickDate = new Intl.DateTimeFormat(
    i18n.language,
    hourly
      ? { hour: "2-digit", minute: "2-digit", hour12: false }
      : {
          month: "short",
          day: "numeric",
          year: multipleYears ? "2-digit" : undefined,
          timeZone: "UTC",
        },
  );
  const fullDate = new Intl.DateTimeFormat(i18n.language, {
    dateStyle: "medium",
    timeStyle: hourly ? "short" : undefined,
    timeZone: hourly ? undefined : "UTC",
  });
  const visible = useMemo(
    () =>
      directions
        .filter((key) => metric === "total" || key === metric)
        .map((key) => ({
          key,
          color: colors[key],
          value: (row: TrafficPoint) => row[key],
        })),
    [metric],
  );
  const title = `${t("charts.trend")} · ${t(hourly ? "charts.hourly" : "charts.daily")}`;
  return (
    <div className="dashPlot">
      <SvgStackedAreaChart
        data={data}
        series={visible}
        title={title}
        binaryY
        yWidth={58}
        xLabel={(row) => tickDate.format(row.hour * 1000)}
        yFormat={bytes}
        renderTooltip={(row) => (
          <TrafficTip
            title={fullDate.format(row.hour * 1000)}
            row={row}
            metric={metric}
          />
        )}
      />
    </div>
  );
}

export function ProtocolBreakdown({
  summary,
  metric,
  total,
  barsOnly = false,
}: {
  summary: TrafficSummary;
  metric: Metric;
  total: number;
  barsOnly?: boolean;
}) {
  const { t, i18n } = useTranslation();
  const data = (summary.by_protocol ?? [])
    .map((row, index) => ({
      name: row.protocol,
      kernel: row.kernel_type,
      value: metricValue(row, metric),
      fill: `var(--chart-${1 + (index % 5)})`,
    }))
    .filter((row) => row.value > 0);

  const attributed = data.reduce((sum, row) => sum + row.value, 0);
  if (total > attributed) {
    data.push({
      name: t("charts.unattributed"),
      kernel: "",
      value: total - attributed,
      fill: "var(--muted-foreground)",
    });
  }
  data.sort((a, b) => b.value - a.value);
  const share = (value: number) =>
    (value / total).toLocaleString(i18n.language, {
      style: "percent",
      maximumFractionDigits: 1,
    });
  return (
    <div className={barsOnly ? "protocolBars" : "protocolBreakdown"}>
      {!barsOnly && (
        <div className="protocolRing">
          <SvgDonutChart
            slices={data.map((row) => ({
              ...row,
              key: `${row.name}/${row.kernel}`,
            }))}
            title={t("charts.protocol")}
            renderTooltip={(row) => (
              <ChartTip
                title={[row.name, row.kernel].filter(Boolean).join(" · ")}
                rows={[
                  {
                    label: t(`charts.${metric}`),
                    value: t("exactBytes", {
                      n: row.value.toLocaleString(i18n.language),
                    }),
                    color: row.fill,
                  },
                  { label: t("charts.share"), value: share(row.value) },
                ]}
              />
            )}
          />
          <div className="protocolCenter">
            <strong>{bytes(total)}</strong>
            <small>
              {t(
                metric === "total" ? "charts.periodTotal" : `charts.${metric}`,
              )}
            </small>
          </div>
        </div>
      )}
      <ul className="protocolLegend">
        {data.map((row) => {
          const isUnattributed =
            !row.kernel && row.name === t("charts.unattributed");
          const inner = (
            <>
              <div className="protocolLegendLine">
                <LegendDot color={row.fill} />
                <span className="protocolName">
                  <strong>{row.name}</strong>
                  {row.kernel && <small>{row.kernel}</small>}
                </span>
                <span
                  className="protocolAmount"
                  title={t("exactBytes", {
                    n: row.value.toLocaleString(i18n.language),
                  })}
                >
                  {bytes(row.value)}
                </span>
                <small className="protocolShare">{share(row.value)}</small>
              </div>
              <div
                className="protocolTrack"
                style={{ "--meter-color": row.fill } as CSSProperties}
              >
                <TrafficBar
                  size="sm"
                  level="normal"
                  value={row.value}
                  max={total}
                  label={[row.name, row.kernel].filter(Boolean).join(" · ")}
                />
              </div>
            </>
          );
          return (
            <li key={`${row.name}/${row.kernel}`}>
              {isUnattributed ? (
                inner
              ) : (
                <Link to="/inbounds" className="protocolLegendLink">
                  {inner}
                </Link>
              )}
            </li>
          );
        })}
      </ul>
    </div>
  );
}
