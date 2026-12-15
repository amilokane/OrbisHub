import { useQuery } from "@tanstack/react-query";
import { useCallback, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  type LatencyHistory,
  type LatencyHistoryPoint,
  type LatencyHistorySeries,
  type Node,
  api,
} from "../../api";
import { SvgTimeLineChart } from "../../components/charts/SvgCharts";
import { ErrorState } from "../../components/common";
import { Dialog, Skeleton } from "../../components/ui";
import { ChartTip, LegendDot } from "../dashboard/ChartFrame";
import "../dashboard/charts.css";
import { resultText } from "./latencyModel";
import { targetDisplayName } from "./presets";
import "./latency.css";

type Row = {
  ts: number;
  samples: (LatencyHistoryPoint | undefined)[];
  values: (number | null)[];
};

function historyRows(series: LatencyHistorySeries[]) {
  const byTime = new Map<number, Row>();
  for (const [index, target] of series.entries()) {
    for (const point of target.points) {
      const row: Row = byTime.get(point.ts) ?? {
        ts: point.ts * 1000,
        samples: [],
        values: [],
      };
      row.samples[index] = point;
      row.values[index] = point.ok ? point.latency_ms : null;
      byTime.set(point.ts, row);
    }
  }
  return Array.from(byTime.values()).sort((a, b) => a.ts - b.ts);
}

const color = (index: number) => `var(--chart-${1 + (index % 5)})`;
const dashPatterns = [undefined, "6 3", "2 2", "8 3 2 3", "3 5", "9 4 4 4"];
const ranges = [
  ["24h", "latencyUI.range24h"],
  ["3d", "latencyUI.range3d"],
  ["7d", "latencyUI.range7d"],
] as const;

function summarizeTarget({ points }: LatencyHistorySeries) {
  let successes = 0;
  let totalLatency = 0;
  let peak = 0;
  let totalLoss = 0;
  for (const point of points) {
    totalLoss += point.loss_pct;
    if (point.ok) {
      successes++;
      totalLatency += point.latency_ms;
      peak = Math.max(peak, point.latency_ms);
    }
  }
  return {
    average: successes ? totalLatency / successes : null,
    peak: successes ? peak : null,
    loss: points.length ? totalLoss / points.length : null,
  };
}

function TrendSummary({
  series,
  labels,
}: {
  series: LatencyHistorySeries[];
  labels: string[];
}) {
  const { t, i18n } = useTranslation();
  const summary = useMemo(() => series.map(summarizeTarget), [series]);
  const number = new Intl.NumberFormat(i18n.language, {
    maximumFractionDigits: 1,
  });
  const percent = new Intl.NumberFormat(i18n.language, {
    style: "percent",
    maximumFractionDigits: 1,
  });
  const formatLatency = (value: number | null) =>
    value === null
      ? t("hostsUI.unknown")
      : t("latencyUI.ms", { value: number.format(value) });
  return (
    <div className="latencySummary">
      <table>
        <thead>
          <tr>
            <th scope="col">{t("latencyUI.target")}</th>
            <th scope="col">{t("latencyUI.average")}</th>
            <th scope="col">{t("latencyUI.peak")}</th>
            <th scope="col">{t("latencyUI.averageLoss")}</th>
          </tr>
        </thead>
        <tbody>
          {summary.map(({ average, peak, loss }, i) => (
            <tr key={JSON.stringify([series[i].name, series[i].endpoint])}>
              <th scope="row">
                <span className="latencySummaryTarget">
                  <LegendDot color={color(i)} />
                  {labels[i]}
                </span>
              </th>
              <td>{formatLatency(average)}</td>
              <td>{formatLatency(peak)}</td>
              <td
                className={
                  loss !== null && loss >= 5 ? "latencySummaryLoss" : undefined
                }
              >
                {loss === null
                  ? t("hostsUI.unknown")
                  : percent.format(loss / 100)}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

export default function LatencyTrendModal({
  node,
  onClose,
}: { node: Node; onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const [range, setRange] = useState<LatencyHistory["range"]>("24h");
  const history = useQuery({
    queryKey: ["latencyHistory", node.id, range],
    queryFn: () =>
      api<LatencyHistory>(`nodes/${node.id}/latency/history?range=${range}`),
  });
  const series = history.data?.series;
  const nameCounts = new Map<string, number>();
  for (const { name } of series ?? []) {
    nameCounts.set(name, (nameCounts.get(name) ?? 0) + 1);
  }
  const labels = (series ?? []).map(({ name, endpoint }) => {
    const displayName = targetDisplayName(name, t);
    return nameCounts.get(name) === 1
      ? displayName
      : `${displayName} (${endpoint ?? t("hostsUI.unknown")})`;
  });
  const data = useMemo(() => historyRows(series ?? []), [series]);
  const date = new Intl.DateTimeFormat(i18n.language, {
    dateStyle: "short",
    timeStyle: "medium",
  });
  const ticks = new Intl.DateTimeFormat(
    i18n.language,
    range === "24h"
      ? { hour: "2-digit", minute: "2-digit" }
      : { month: "short", day: "numeric" },
  );
  const valueAt = useCallback(
    (row: Row, seriesIndex: number) => row.values[seriesIndex] ?? null,
    [],
  );
  const lineSeries = useMemo(
    () =>
      (series ?? []).map((target, i) => ({
        key: JSON.stringify([target.name, target.endpoint]),
        label: labels[i],
        color: color(i),
        dash: dashPatterns[Math.floor(i / 5)],
      })),
    [series, labels],
  );
  return (
    <Dialog title={t("latencyUI.trend")} onClose={onClose}>
      <div className="latencyTrend">
        <header>
          <p className="latencyTrendSubtitle">
            {t("latencyUI.toTargets", { name: node.name })}
          </p>
          <fieldset className="segmented" aria-label={t("latencyUI.range")}>
            {ranges.map(([period, label]) => (
              <button
                key={period}
                type="button"
                aria-pressed={range === period}
                onClick={() => setRange(period)}
              >
                {t(label)}
              </button>
            ))}
          </fieldset>
        </header>
        {history.error ? (
          <ErrorState error={history.error} retry={history.refetch} />
        ) : history.isPending ? (
          <Skeleton />
        ) : !series || !data.length ? (
          <p className="latencyTrendEmpty">{t("latencyUI.emptyHistory")}</p>
        ) : (
          <>
            <div className="latencyPlot">
              <SvgTimeLineChart
                data={data}
                series={lineSeries}
                title={t("latencyUI.trend")}
                valueAt={valueAt}
                yWidth={65}
                xFormat={(value) => ticks.format(value)}
                yFormat={(value) => t("latencyUI.ms", { value })}
                renderTooltip={(row) => (
                  <ChartTip
                    title={date.format(row.ts)}
                    rows={series.map((_, i) => {
                      const point = row.samples[i];
                      return {
                        label: labels[i],
                        color: color(i),
                        value: point
                          ? t("latencyUI.sample", {
                              result: resultText(t, point),
                              loss: t("latencyUI.loss", {
                                value: point.loss_pct.toLocaleString(
                                  i18n.language,
                                ),
                              }),
                            })
                          : t("hostsUI.unknown"),
                      };
                    })}
                  />
                )}
              />
            </div>
            <TrendSummary series={series} labels={labels} />
          </>
        )}
      </div>
    </Dialog>
  );
}
