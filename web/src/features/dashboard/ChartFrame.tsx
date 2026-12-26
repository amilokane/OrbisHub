import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import "./charts.css";

export type Metric = "total" | "download" | "upload";
export type Traffic = { upload: number; download: number };
export const directions = ["download", "upload"] as const;
export const colors = {
  download: "var(--chart-1)",
  upload: "var(--chart-2)",
  total: "var(--chart-3)",
};

export function metricValue(row: Traffic, metric: Metric) {
  return metric === "total" ? row.upload + row.download : row[metric];
}

export function MetricSwitch({
  value,
  onChange,
  label,
}: {
  value: Metric;
  onChange: (value: Metric) => void;
  label: string;
}) {
  const { t } = useTranslation();
  return (
    <fieldset className="overviewTabs trafficMetric" aria-label={label}>
      {(["total", ...directions] as const).map((metric) => (
        <button
          type="button"
          key={metric}
          aria-pressed={value === metric}
          onClick={() => onChange(metric)}
        >
          {t(`charts.${metric}`)}
        </button>
      ))}
    </fieldset>
  );
}

export function LegendDot({ color }: { color: string }) {
  return (
    <span
      aria-hidden="true"
      className="chartDot"
      style={{ backgroundColor: color }}
    />
  );
}

export function ChartPlaceholder({
  icon: Icon,
  children,
}: {
  icon: LucideIcon;
  children: ReactNode;
}) {
  return (
    <div className="chartPlaceholder">
      <div className="trafficBaselines" aria-hidden="true">
        <i />
        <i />
        <i />
      </div>
      <div className="trafficPlaceholderContent">
        <Icon size={23} strokeWidth={1.25} aria-hidden="true" />
        <div className="trafficPlaceholderText">{children}</div>
      </div>
    </div>
  );
}

type Detail = { label: string; value: string; color?: string };
export function ChartTip({ title, rows }: { title: string; rows: Detail[] }) {
  return (
    <div className="dashTip">
      <strong>{title}</strong>
      <dl>
        {rows.map(({ label, value, color }) => (
          <div key={label}>
            <dt>
              {color && <LegendDot color={color} />}
              {label}
            </dt>
            <dd>{value}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}

export function TrafficTip({
  title,
  row,
  metric = "total",
}: { title: string; row: Traffic; metric?: Metric }) {
  const { t, i18n } = useTranslation();
  const keys =
    metric === "total" ? [...directions, "total" as const] : [metric];
  return (
    <ChartTip
      title={title}
      rows={keys.map((key) => ({
        label: t(`charts.${key}`),
        color: colors[key],
        value: t("exactBytes", {
          n: metricValue(row, key).toLocaleString(i18n.language),
        }),
      }))}
    />
  );
}
