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
  colorIndices,
  selectedTarget,
  onSelectTarget,
}: {
  series: LatencyHistorySeries[];
  labels: string[];
  colorIndices: number[];
  selectedTarget: string | null;
  onSelectTarget: (targetName: string | null) => void;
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
          {summary.map(({ average, peak, loss }, i) => {
            const targetName = series[i].name;
            const focused = selectedTarget === targetName;
            return (
              <tr
                key={JSON.stringify([series[i].name, series[i].endpoint])}
                className={focused ? "isFocused" : undefined}
              >
                <th scope="row">
                  <button
                    type="button"
                    className="latencySummaryTarget latencySummaryBtn"
                    aria-pressed={focused}
                    onClick={() => onSelectTarget(focused ? null : targetName)}
                  >
                    <LegendDot color={color(colorIndices[i])} />
                    {labels[i]}
                  </button>
                </th>
                <td>{formatLatency(average)}</td>
                <td>{formatLatency(peak)}</td>
                <td
                  className={
                    loss !== null && loss >= 5
                      ? "latencySummaryLoss"
                      : undefined
                  }
                >
                  {loss === null
                    ? t("hostsUI.unknown")
                    : percent.format(loss / 100)}
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}

const emptySeries: LatencyHistorySeries[] = [];

export default function LatencyTrendModal({
  node,
  initialTarget = null,
  onClose,
}: {
  node: Node;
  initialTarget?: string | null;
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const [range, setRange] = useState<LatencyHistory["range"]>("24h");
  const [selectedTarget, setSelectedTarget] = useState<string | null>(
    initialTarget,
  );
  const history = useQuery({
    queryKey: ["latencyHistory", node.id, range],
    queryFn: () =>
      api<LatencyHistory>(`nodes/${node.id}/latency/history?range=${range}`),
  });
  const allSeries = history.data?.series ?? emptySeries;
  const allLabels = useMemo(() => {
    const nameCounts = new Map<string, number>();
    for (const { name } of allSeries) {
      nameCounts.set(name, (nameCounts.get(name) ?? 0) + 1);
    }
    return allSeries.map(({ name, endpoint }) => {
      const displayName = targetDisplayName(name, t);
      return nameCounts.get(name) === 1
        ? displayName
        : `${displayName} (${endpoint ?? t("hostsUI.unknown")})`;
    });
  }, [allSeries, t]);
  const allColorIndices = useMemo(
    () => allSeries.map((_, i) => i),
    [allSeries],
  );
  const distinctTargets = useMemo(() => {
    const seen = new Set<string>();
    const list: { name: string; label: string; colorIndex: number }[] = [];
    allSeries.forEach((item, index) => {
      if (seen.has(item.name)) return;
      seen.add(item.name);
      list.push({
        name: item.name,
        label: targetDisplayName(item.name, t),
        colorIndex: index,
      });
    });
    return list;
  }, [allSeries, t]);

  const effectiveTarget =
    selectedTarget && distinctTargets.some((x) => x.name === selectedTarget)
      ? selectedTarget
      : null;

  const visibleEntries = useMemo(() => {
    return allSeries
      .map((item, originalIndex) => ({
        item,
        label: allLabels[originalIndex],
        originalIndex,
      }))
      .filter(
        (entry) => !effectiveTarget || entry.item.name === effectiveTarget,
      );
  }, [allSeries, allLabels, effectiveTarget]);

  const visibleSeries = useMemo(
    () => visibleEntries.map((e) => e.item),
    [visibleEntries],
  );
  const visibleLabels = useMemo(
    () => visibleEntries.map((e) => e.label),
    [visibleEntries],
  );
  const visibleColorIndices = useMemo(
    () => visibleEntries.map((e) => e.originalIndex),
    [visibleEntries],
  );
  const data = useMemo(() => historyRows(visibleSeries), [visibleSeries]);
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
      visibleEntries.map(({ item, label, originalIndex }) => ({
        key: JSON.stringify([item.name, item.endpoint]),
        label,
        color: color(originalIndex),
        dash: dashPatterns[Math.floor(originalIndex / 5)],
      })),
    [visibleEntries],
  );
  return (
    <Dialog title={t("latencyUI.trend")} onClose={onClose}>
      <div className="latencyTrend">
        <header>
          <p className="latencyTrendSubtitle">
            {t("latencyUI.toTargets", { name: node.name })}
            <br />
            <small>{t("latencyUI.tcpMethod")}</small>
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
        {!history.isPending && !history.error && distinctTargets.length > 1 && (
          <fieldset
            className="latencyTargetPills"
            aria-label={t("latencyUI.targetFilter")}
          >
            <button
              type="button"
              aria-pressed={effectiveTarget === null}
              onClick={() => setSelectedTarget(null)}
            >
              {t("latencyUI.allTargets")}
            </button>
            {distinctTargets.map((target) => (
              <button
                key={target.name}
                type="button"
                aria-pressed={effectiveTarget === target.name}
                onClick={() =>
                  setSelectedTarget(
                    effectiveTarget === target.name ? null : target.name,
                  )
                }
              >
                <LegendDot color={color(target.colorIndex)} />
                {target.label}
              </button>
            ))}
          </fieldset>
        )}
        {history.error ? (
          <ErrorState error={history.error} retry={history.refetch} />
        ) : history.isPending ? (
          <Skeleton />
        ) : !allSeries.length || !data.length ? (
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
                    rows={visibleSeries.map((_, i) => {
                      const point = row.samples[i];
                      return {
                        label: visibleLabels[i],
                        color: color(visibleColorIndices[i]),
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
            <TrendSummary
              series={allSeries}
              labels={allLabels}
              colorIndices={allColorIndices}
              selectedTarget={effectiveTarget}
              onSelectTarget={setSelectedTarget}
            />
          </>
        )}
      </div>
    </Dialog>
  );
}
