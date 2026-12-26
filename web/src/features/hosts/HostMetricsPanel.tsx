import { useState } from "react";
import { useTranslation } from "react-i18next";
import {
  type Node,
  type NodeEvent,
  type NodeMetricsReport,
  bytes,
  useResource,
} from "../../api";
import { ErrorState } from "../../components/common";
import { Badge, Skeleton } from "../../components/ui";
import { hasConnected } from "../dashboard/health";

const RANGES = ["1h", "24h", "7d", "30d"] as const;

function Sparkline({
  values,
  color,
  maxVal = 100,
}: {
  values: number[];
  color: string;
  maxVal?: number;
}) {
  if (values.length < 2) return null;
  const hi = Math.max(maxVal, ...values, 1);
  const pts = values
    .map((v, i) => {
      const x = (i / (values.length - 1)) * 240;
      const y = 44 - (Math.min(v, hi) / hi) * 40;
      return `${x.toFixed(1)},${y.toFixed(1)}`;
    })
    .join(" ");
  return (
    <svg viewBox="0 0 240 48" width="100%" height="48" aria-hidden="true">
      <polyline
        fill="none"
        stroke={color}
        strokeWidth="1.75"
        strokeLinejoin="round"
        points={pts}
      />
    </svg>
  );
}

export function HostMetricsPanel({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const [range, setRange] = useState<(typeof RANGES)[number]>("24h");
  const metricsQ = useResource<NodeMetricsReport>(
    `nodes/${node.id}/metrics?range=${range}`,
    { refetchInterval: 30_000 },
  );
  const eventsQ = useResource<NodeEvent[]>(`nodes/${node.id}/events?limit=25`, {
    refetchInterval: 30_000,
  });

  const m = metricsQ.data;
  const cpuSeries = (m?.samples ?? []).map((s) => s.cpu_percent);
  const memSeries = (m?.samples ?? []).map((s) => s.mem_pct);
  const events = eventsQ.data ?? [];

  const hasSlaSample = Boolean(
    hasConnected(node) && m?.sla.has_data && m.sla.coverage_pct > 0,
  );
  const slaTone = (pct?: number) => {
    if (pct == null) return "";
    if (pct >= 99) return "success";
    if (pct >= 95) return "warning";
    return "danger";
  };

  return (
    <div className="stack" style={{ gap: 16 }}>
      <div className="sectionBar">
        <div className="sectionTitleGroup">
          <h3>{t("metrics.title")}</h3>
          {m && <span className="countPill">{m.samples.length}</span>}
        </div>
        <fieldset className="segmented" aria-label={t("metrics.title")}>
          {RANGES.map((r) => (
            <button
              key={r}
              type="button"
              aria-pressed={range === r}
              onClick={() => setRange(r)}
            >
              {r}
            </button>
          ))}
        </fieldset>
      </div>

      {metricsQ.error ? (
        <ErrorState error={metricsQ.error} retry={metricsQ.refetch} />
      ) : !m ? (
        <Skeleton />
      ) : (
        <>
          <div className="metricStrip">
            <div className="metricCell">
              <span className="metricLabel">{t("metrics.rawSla")}</span>
              <span
                className={`metricValue ${hasSlaSample ? slaTone(m.sla.raw_uptime_pct) : ""}`}
              >
                {hasSlaSample
                  ? `${m.sla.raw_uptime_pct.toFixed(2)}%`
                  : t("metrics.noData")}
              </span>
              <span className="metricSub">
                {t("metrics.coverage")}: {m.sla.coverage_pct.toFixed(0)}%
              </span>
            </div>
            <div className="metricCell">
              <span className="metricLabel">{t("metrics.adjustedSla")}</span>
              <span
                className={`metricValue ${hasSlaSample ? slaTone(m.sla.adjusted_uptime_pct) : ""}`}
              >
                {hasSlaSample
                  ? `${m.sla.adjusted_uptime_pct.toFixed(2)}%`
                  : t("metrics.noData")}
              </span>
              <span className="metricSub">{m.granularity}</span>
            </div>
            <div className="metricCell">
              <span className="metricLabel">CPU / {t("memory")}</span>
              <span className="metricValue">
                {m.avg_cpu.toFixed(1)}% / {m.avg_mem.toFixed(1)}%
              </span>
              <span className="metricSub">
                Peak {m.peak_cpu.toFixed(0)}% / {m.peak_mem.toFixed(0)}%
              </span>
            </div>
            <div className="metricCell">
              <span className="metricLabel">{t("metrics.peakRate")}</span>
              <span className="metricValue">↓{bytes(m.peak_down_rate)}/s</span>
              <span className="metricSub">
                ↑{bytes(m.peak_up_rate)}/s · {t("metrics.kernelRestarts")}:{" "}
                {m.kernel_restarts}
              </span>
            </div>
          </div>

          <div className="grid2">
            <div className="panelBox">
              <div className="panelBoxHead">
                <span className="metricLabel">CPU</span>
                <span className="metricSub">
                  {t("metrics.avgPeak", {
                    avg: m.avg_cpu.toFixed(1),
                    peak: m.peak_cpu.toFixed(1),
                  })}
                </span>
              </div>
              <div className="panelBoxBody">
                <Sparkline values={cpuSeries} color="var(--info)" />
                <div className="telemetryBar">
                  <span style={{ width: `${Math.min(100, m.avg_cpu)}%` }} />
                </div>
              </div>
            </div>
            <div className="panelBox">
              <div className="panelBoxHead">
                <span className="metricLabel">{t("memory")}</span>
                <span className="metricSub">
                  {t("metrics.avgPeak", {
                    avg: m.avg_mem.toFixed(1),
                    peak: m.peak_mem.toFixed(1),
                  })}
                </span>
              </div>
              <div className="panelBoxBody">
                <Sparkline values={memSeries} color="var(--success)" />
                <div className="telemetryBar">
                  <span style={{ width: `${Math.min(100, m.avg_mem)}%` }} />
                </div>
              </div>
            </div>
          </div>
        </>
      )}

      <div className="sectionBar">
        <div className="sectionTitleGroup">
          <h3>{t("metrics.eventsTitle")}</h3>
          <span className="countPill">{events.length}</span>
        </div>
      </div>

      {eventsQ.error ? (
        <ErrorState error={eventsQ.error} retry={eventsQ.refetch} />
      ) : eventsQ.isLoading ? (
        <Skeleton />
      ) : events.length === 0 ? (
        <div className="panelMuted muted">{t("metrics.noEvents")}</div>
      ) : (
        <div className="tableWrap">
          <table>
            <thead>
              <tr>
                <th>{t("metrics.columns.time")}</th>
                <th>{t("metrics.columns.type")}</th>
                <th>{t("metrics.columns.summary")}</th>
                <th>{t("metrics.columns.detail")}</th>
              </tr>
            </thead>
            <tbody>
              {events.map((ev) => (
                <tr key={ev.id}>
                  <td className="mono">
                    {new Date(ev.created_at * 1000).toLocaleString(
                      i18n.language,
                    )}
                  </td>
                  <td>
                    <Badge
                      className={
                        ev.severity === "critical"
                          ? "danger"
                          : ev.severity === "warning"
                            ? "warning"
                            : "info"
                      }
                    >
                      {ev.type}
                    </Badge>
                  </td>
                  <td>
                    <strong>{ev.summary}</strong>
                  </td>
                  <td className="mono muted">{ev.detail || "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
