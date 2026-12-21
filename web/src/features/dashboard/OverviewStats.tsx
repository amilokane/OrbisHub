import {
  Activity,
  ArrowDown,
  ArrowUp,
  Layers,
  TrendingDown,
  TrendingUp,
  Users,
  Zap,
} from "lucide-react";
import { useId } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import {
  type Dashboard,
  type RateSample,
  type TrafficSummary,
  bytes,
} from "../../api";
import { TrafficBar } from "../../components/common";
import {
  clusterQuotaPool,
  hasConnected,
  isPendingDeploy,
  kernelIssues,
  kernelTotals,
} from "./health";

export function formatRate(bytesPerSecond: number) {
  return `${bytes(bytesPerSecond)}/s`;
}

function LiveWaveform({
  samples,
  upNow,
  downNow,
}: {
  samples: RateSample[];
  upNow: number;
  downNow: number;
}) {
  const gradId = useId();
  const series =
    samples.length >= 2
      ? samples.slice(-30)
      : [
          { ts: 0, up_rate: upNow, down_rate: downNow, active_connections: 0 },
          { ts: 1, up_rate: upNow, down_rate: downNow, active_connections: 0 },
        ];
  const totals = series.map((item) => item.up_rate + item.down_rate);
  const peak = Math.max(0, ...totals);
  const w = 112;
  const h = 42;

  if (peak <= 0) {
    return (
      <svg
        viewBox={`0 0 ${w} ${h}`}
        width={w}
        height={h}
        className="kpiWaveform"
        data-empty="true"
        aria-hidden="true"
      >
        <line
          x1="2"
          y1="35"
          x2={w - 2}
          y2="35"
          stroke="currentColor"
          strokeWidth="1.5"
          strokeDasharray="3 3"
        />
      </svg>
    );
  }

  const pointLine = (getter: (s: RateSample) => number) =>
    series
      .map((item, idx) => {
        const x = 2 + (idx * (w - 4)) / Math.max(1, series.length - 1);
        const y = h - 4 - ((h - 10) * getter(item)) / peak;
        return `${x.toFixed(1)},${y.toFixed(1)}`;
      })
      .join(" ");

  const downPoints = pointLine((s) => s.down_rate + s.up_rate);
  const upPoints = pointLine((s) => s.up_rate);
  const areaPoints = `2,${h - 2} ${downPoints} ${w - 2},${h - 2}`;

  return (
    <svg
      viewBox={`0 0 ${w} ${h}`}
      width={w}
      height={h}
      className="kpiWaveform"
      aria-hidden="true"
    >
      <defs>
        <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stopColor="var(--chart-1)" stopOpacity={0.28} />
          <stop offset="100%" stopColor="var(--chart-1)" stopOpacity={0.02} />
        </linearGradient>
      </defs>
      <polygon points={areaPoints} fill={`url(#${gradId})`} />
      <polyline
        points={downPoints}
        fill="none"
        stroke="var(--chart-1)"
        strokeWidth="1.85"
        strokeLinejoin="round"
        strokeLinecap="round"
      />
      <polyline
        points={upPoints}
        fill="none"
        stroke="var(--chart-2)"
        strokeWidth="1.5"
        strokeLinejoin="round"
        strokeLinecap="round"
      />
    </svg>
  );
}

function Measurement({ text }: { text: string }) {
  const split = text.lastIndexOf(" ");
  if (split < 0) return <>{text}</>;
  return (
    <>
      {text.slice(0, split)} <small>{text.slice(split + 1)}</small>
    </>
  );
}

function Directions({ up, down }: { up: string; down: string }) {
  const { t } = useTranslation();
  return (
    <div className="kpiDirections">
      <span>
        <ArrowUp
          size={12}
          className="overviewUpload"
          aria-label={t("charts.upload")}
        />
        {up}
      </span>
      <span>
        <ArrowDown
          size={12}
          className="overviewDownload"
          aria-label={t("charts.download")}
        />
        {down}
      </span>
    </div>
  );
}

function PeriodDelta({
  summary,
  range,
}: {
  summary?: TrafficSummary;
  range: TrafficSummary["range"];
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
    <span className="kpiPill" data-tone={up ? "info" : "neutral"}>
      <Icon size={11} aria-hidden="true" />
      {up ? `+${formatted}` : `-${formatted}`}
    </span>
  );
}

export function OverviewStats({
  data,
  summary,
  range,
}: {
  data: Dashboard;
  summary?: TrafficSummary;
  range: TrafficSummary["range"];
}) {
  const { t, i18n } = useTranslation();
  const number = new Intl.NumberFormat(i18n.language);
  const percent = new Intl.NumberFormat(i18n.language, {
    style: "percent",
    maximumFractionDigits: 0,
  });

  const hosts = data.nodes ?? [];
  const enabledHosts = hosts.filter((n) => n.enabled && !n.pending_action);
  const pendingDeployCount = enabledHosts.filter((n) =>
    isPendingDeploy(n),
  ).length;
  const offlineCount = enabledHosts.filter(
    (n) => !n.online && hasConnected(n),
  ).length;
  const kernelErrCount = hosts.filter(
    (n) => n.online && !n.monitor_only && kernelIssues(n).length > 0,
  ).length;
  const kernels = kernelTotals(hosts);
  const quotaPool = clusterQuotaPool(hosts);

  const relaysEnabled = data.relays_enabled ?? 0;
  const relaysBroken = data.relays_broken ?? 0;
  const relaysHealthy = Math.max(0, relaysEnabled - relaysBroken);
  const extEnabled = data.external_nodes_enabled ?? 0;

  const certsFailed = data.certs_failed ?? 0;
  const certsDue = data.certs_expiring_14d ?? 0;

  const usersExpiring = data.users_expiring_14d ?? 0;
  const usersExhausted = data.users_exhausted ?? 0;
  const userAttention = usersExpiring + usersExhausted;
  const userRatio =
    data.users_total > 0 ? data.users_active / data.users_total : 0;

  const totalHostDenom = Math.max(1, data.nodes_total);
  const healthyOnline = Math.max(0, data.nodes_online - kernelErrCount);
  const degradedOnline = Math.min(data.nodes_online, kernelErrCount);

  return (
    <section className="bentoKpiGrid" aria-label={t("home")}>
      {/* 1. Live Network Throughput */}
      <div className="kpiCard">
        <div className="kpiHead">
          <span className="kpiTitle">
            <Zap size={13} aria-hidden="true" />
            {t("dashboard.rate")}
          </span>
          <span className="kpiTag">
            {data.connections_unavailable
              ? t("dashboard.connectionsUnavailable")
              : t("dashboard.connections", { count: data.active_connections })}
          </span>
        </div>
        <div className="kpiPulseBody">
          <div className="kpiMainCol">
            <strong className="kpiValue">
              <Measurement
                text={formatRate(data.total_up_rate + data.total_down_rate)}
              />
            </strong>
            <Directions
              up={formatRate(data.total_up_rate)}
              down={formatRate(data.total_down_rate)}
            />
          </div>
          <LiveWaveform
            samples={data.rate_series ?? []}
            upNow={data.total_up_rate}
            downNow={data.total_down_rate}
          />
        </div>
      </div>

      {/* 2. Period Traffic & Monthly Quota Pool */}
      <div className="kpiCard">
        <div className="kpiHead">
          <span className="kpiTitle">
            <Activity size={13} aria-hidden="true" />
            {t("dashboard.trafficServices")}
          </span>
          <div className="kpiHeadRight">
            <PeriodDelta summary={summary} range={range} />
            <span className="kpiTag">{t(`dashboard.ranges.${range}`)}</span>
          </div>
        </div>
        <div className="kpiStackBody">
          <div className="kpiValueRow">
            <strong className="kpiValue">
              {summary ? (
                <Measurement
                  text={bytes(summary.total_upload + summary.total_download)}
                />
              ) : (
                "—"
              )}
            </strong>
            <Directions
              up={summary ? bytes(summary.total_upload) : "—"}
              down={summary ? bytes(summary.total_download) : "—"}
            />
          </div>
          <div className="kpiMeterBlock">
            {quotaPool.limit > 0 && (
              <TrafficBar
                size="sm"
                label={t("dashboard.monthlyQuota")}
                value={quotaPool.used}
                max={quotaPool.limit}
              />
            )}
            <div className="kpiMeterLabels">
              <span>
                {quotaPool.limit > 0
                  ? t("dashboard.quotaPoolRatio", {
                      used: bytes(quotaPool.used),
                      limit: bytes(quotaPool.limit),
                    })
                  : t("dashboard.quotaPoolUnlimited", {
                      used: bytes(quotaPool.totalUsed),
                    })}
              </span>
              {quotaPool.limit > 0 && (
                <strong>
                  {percent.format(
                    Math.min(1, quotaPool.used / quotaPool.limit),
                  )}
                </strong>
              )}
            </div>
          </div>
        </div>
      </div>

      {/* 3. Infrastructure, Kernels & Topology */}
      <div className="kpiCard">
        <div className="kpiHead">
          <Link to="/hosts" className="kpiTitle kpiTitleLink">
            <Layers size={13} aria-hidden="true" />
            {t("dashboard.infraTopology")}
          </Link>
          <Link
            to="/hosts?tab=kernels"
            className="kpiTag"
            data-tone={kernelErrCount > 0 ? "critical" : undefined}
            title={t("dashboard.kernelRatioTitle")}
          >
            {t("dashboard.kernelRatio", kernels)}
          </Link>
        </div>
        <div className="kpiStackBody">
          <div className="kpiValueRow">
            <Link to="/hosts" className="kpiValueLink">
              <strong className="kpiValue">
                {number.format(data.nodes_online)}{" "}
                <small>/ {number.format(data.nodes_total)}</small>
              </strong>
            </Link>
            <Link to="/inbounds" className="kpiSubCount">
              {number.format(data.inbounds_enabled)}{" "}
              {t("dashboard.activeInbounds", { count: data.inbounds_enabled })}
            </Link>
          </div>
          <div className="kpiSegmentTrack" aria-hidden="true">
            {data.nodes_total > 0 && (
              <>
                <span
                  style={{
                    width: `${(100 * healthyOnline) / totalHostDenom}%`,
                    background: "var(--success)",
                  }}
                />
                <span
                  style={{
                    width: `${(100 * degradedOnline) / totalHostDenom}%`,
                    background: "var(--warning)",
                  }}
                />
                <span
                  style={{
                    width: `${(100 * offlineCount) / totalHostDenom}%`,
                    background: "var(--destructive)",
                  }}
                />
                {pendingDeployCount > 0 && (
                  <span
                    style={{
                      width: `${(100 * pendingDeployCount) / totalHostDenom}%`,
                      background: "var(--info)",
                    }}
                  />
                )}
              </>
            )}
          </div>
          <div className="kpiMetaLinks">
            {pendingDeployCount > 0 && (
              <Link to="/hosts">
                {t("dashboard.pendingDeployShort", {
                  count: pendingDeployCount,
                })}
              </Link>
            )}
            <Link
              to="/inbounds?tab=relays"
              data-tone={relaysBroken > 0 ? "critical" : undefined}
            >
              {relaysBroken > 0
                ? t("dashboard.relayBrokenShort", {
                    broken: relaysBroken,
                    total: relaysEnabled,
                  })
                : t("dashboard.relayHealthyShort", {
                    healthy: relaysHealthy,
                    total: relaysEnabled,
                  })}
            </Link>
            {extEnabled > 0 && (
              <Link to="/inbounds?tab=external">
                {t("dashboard.externalCount", { count: extEnabled })}
              </Link>
            )}
            <Link
              to="/certificates"
              data-tone={
                certsFailed ? "critical" : certsDue ? "warning" : undefined
              }
            >
              {certsFailed
                ? t("dashboard.failedCerts", { count: certsFailed })
                : certsDue
                  ? t("dashboard.expiringCerts", { count: certsDue })
                  : t("dashboard.certificateCount", {
                      count: data.certs_total,
                    })}
            </Link>
          </div>
        </div>
      </div>

      {/* 4. Active Users & Subscription Delivery */}
      <div className="kpiCard">
        <div className="kpiHead">
          <Link to="/users" className="kpiTitle kpiTitleLink">
            <Users size={13} aria-hidden="true" />
            {t("dashboard.usersDelivery")}
          </Link>
          {userAttention > 0 ? (
            <span
              className="kpiTag"
              data-tone={usersExhausted > 0 ? "critical" : "warning"}
            >
              {t("dashboard.needsAttention", { count: userAttention })}
            </span>
          ) : (
            <span className="kpiTag" data-tone="healthy">
              {data.users_total > 0 ? percent.format(userRatio) : "—"}
            </span>
          )}
        </div>
        <div className="kpiStackBody">
          <div className="kpiValueRow">
            <Link to="/users" className="kpiValueLink">
              <strong className="kpiValue">
                {number.format(data.users_active)}{" "}
                <small>/ {number.format(data.users_total)}</small>
              </strong>
            </Link>
            <span className="kpiSubCount">{t("dashboard.activeUsers")}</span>
          </div>
          <TrafficBar
            size="sm"
            level="normal"
            label={t("dashboard.activeUsers")}
            value={data.users_active}
            max={Math.max(1, data.users_total)}
          />
          <div className="kpiMetaLinks">
            <span>
              {t("dashboard.pulls24hSummary", {
                pulls: data.pulls_24h ?? 0,
                ips: data.pull_ips_24h ?? 0,
              })}
            </span>
            {usersExpiring > 0 && (
              <Link to="/users?status=expiring" data-tone="warning">
                {t("dashboard.expiringUsersShort", { count: usersExpiring })}
              </Link>
            )}
            {usersExhausted > 0 && (
              <Link to="/users?status=exhausted" data-tone="critical">
                {t("dashboard.exhaustedUsersShort", { count: usersExhausted })}
              </Link>
            )}
          </div>
        </div>
      </div>
    </section>
  );
}
