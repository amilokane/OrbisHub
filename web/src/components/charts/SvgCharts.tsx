import {
  type PointerEvent,
  type ReactNode,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";

interface Size {
  width: number;
  height: number;
}

function useContainerSize(fallbackW = 480, fallbackH = 220) {
  const ref = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState<Size>({
    width: fallbackW,
    height: fallbackH,
  });

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => {
      const rect = el.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) {
        setSize((prev) =>
          Math.abs(prev.width - rect.width) < 1 &&
          Math.abs(prev.height - rect.height) < 1
            ? prev
            : { width: rect.width, height: rect.height },
        );
      }
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  return { ref, size };
}

function niceTicks(maxVal: number, count = 5, binary = false): number[] {
  const safeMax = Number.isFinite(maxVal) && maxVal > 0 ? maxVal : 1;
  const intervals = Math.max(1, count - 1);
  const rawStep = safeMax / intervals;
  let step: number;
  if (binary) {
    const unitExp = Math.max(0, Math.floor(Math.log(rawStep) / Math.log(1024)));
    const unit = 1024 ** unitExp;
    const norm = rawStep / unit;
    const mag = 10 ** Math.floor(Math.log10(Math.max(norm, 1e-6)));
    const frac = norm / mag;
    const nice = frac <= 1 ? 1 : frac <= 2 ? 2 : frac <= 5 ? 5 : 10;
    step = nice * mag * unit;
  } else {
    const mag = 10 ** Math.floor(Math.log10(Math.max(rawStep, 1e-6)));
    const frac = rawStep / mag;
    const nice = frac <= 1 ? 1 : frac <= 2 ? 2 : frac <= 5 ? 5 : 10;
    step = nice * mag;
  }
  const top = Math.ceil(safeMax / step) * step;
  const steps = Math.max(1, Math.round(top / step));
  const out: number[] = [];
  for (let i = 0; i <= steps; i++) {
    out.push(Math.round(i * step * 1e6) / 1e6);
  }
  return out;
}

interface Point2D {
  x: number;
  y: number;
}

// Fritsch-Carlson monotone cubic Hermite spline (matches Recharts "monotone").
function monotoneLinePath(points: Point2D[]): string {
  const n = points.length;
  if (n === 0) return "";
  if (n === 1) return `M${points[0].x.toFixed(2)},${points[0].y.toFixed(2)}`;
  if (n === 2) {
    return `M${points[0].x.toFixed(2)},${points[0].y.toFixed(2)}L${points[1].x.toFixed(2)},${points[1].y.toFixed(2)}`;
  }

  const dx: number[] = [];
  const dy: number[] = [];
  const slopes: number[] = [];
  for (let i = 0; i < n - 1; i++) {
    const dxi = points[i + 1].x - points[i].x;
    const dyi = points[i + 1].y - points[i].y;
    dx.push(dxi);
    dy.push(dyi);
    slopes.push(dxi === 0 ? 0 : dyi / dxi);
  }

  const tangents = new Array<number>(n).fill(0);
  tangents[0] = slopes[0];
  tangents[n - 1] = slopes[n - 2];
  for (let i = 1; i < n - 1; i++) {
    if (slopes[i - 1] * slopes[i] <= 0) {
      tangents[i] = 0;
    } else {
      const w1 = 2 * dx[i] + dx[i - 1];
      const w2 = dx[i] + 2 * dx[i - 1];
      tangents[i] = (w1 + w2) / (w1 / slopes[i - 1] + w2 / slopes[i]);
    }
  }

  let d = `M${points[0].x.toFixed(2)},${points[0].y.toFixed(2)}`;
  for (let i = 0; i < n - 1; i++) {
    const h = dx[i] / 3;
    const cp1x = points[i].x + h;
    const cp1y = points[i].y + tangents[i] * h;
    const cp2x = points[i + 1].x - h;
    const cp2y = points[i + 1].y - tangents[i + 1] * h;
    d += `C${cp1x.toFixed(2)},${cp1y.toFixed(2)},${cp2x.toFixed(2)},${cp2y.toFixed(2)},${points[i + 1].x.toFixed(2)},${points[i + 1].y.toFixed(2)}`;
  }
  return d;
}

function monotoneAreaPath(top: Point2D[], bottom: Point2D[]): string {
  if (!top.length || !bottom.length) return "";
  const upper = monotoneLinePath(top);
  const revBottom = [...bottom].reverse();
  const lowerFull = monotoneLinePath(revBottom);
  const lower = lowerFull.replace(/^M[^LMC]+/, "");
  const lastBottom = revBottom[0];
  return `${upper}L${lastBottom.x.toFixed(2)},${lastBottom.y.toFixed(2)}${lower}Z`;
}

export interface StackedAreaSeries<T> {
  key: string;
  color: string;
  value: (row: T) => number;
}

export function SvgStackedAreaChart<T>({
  data,
  series,
  title,
  xLabel,
  yFormat,
  yWidth = 58,
  binaryY = false,
  renderTooltip,
}: {
  data: T[];
  series: StackedAreaSeries<T>[];
  title: string;
  xLabel: (row: T) => string;
  yFormat: (value: number) => string;
  yWidth?: number;
  binaryY?: boolean;
  renderTooltip: (row: T) => ReactNode;
}) {
  const gradPrefix = useId();
  const { ref, size } = useContainerSize(520, 220);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const margin = { top: 8, right: 12, bottom: 24, left: yWidth };
  const plotW = Math.max(40, size.width - margin.left - margin.right);
  const plotH = Math.max(40, size.height - margin.top - margin.bottom);

  const { stacks, ticks, yMax } = useMemo(() => {
    const n = data.length;
    const cumulative = new Array<number>(n).fill(0);
    const layers = series.map((s) => {
      const base = [...cumulative];
      const top = new Array<number>(n);
      for (let i = 0; i < n; i++) {
        const v = Math.max(0, s.value(data[i]));
        cumulative[i] += v;
        top[i] = cumulative[i];
      }
      return { series: s, base, top };
    });
    const maxTotal = cumulative.reduce((m, v) => Math.max(m, v), 0);
    const yTicks = niceTicks(maxTotal, 5, binaryY);
    const topTick = yTicks[yTicks.length - 1] || 1;
    return { stacks: layers, ticks: yTicks, yMax: topTick };
  }, [data, series, binaryY]);

  const xAt = (i: number) =>
    data.length <= 1
      ? margin.left + plotW / 2
      : margin.left + (i / (data.length - 1)) * plotW;
  const yAt = (v: number) => margin.top + plotH - (v / yMax) * plotH;

  const renderedStacks = useMemo(() => {
    const n = data.length;
    const xPos = (i: number) =>
      n <= 1 ? margin.left + plotW / 2 : margin.left + (i / (n - 1)) * plotW;
    const yPos = (v: number) => margin.top + plotH - (v / yMax) * plotH;
    return stacks.map(({ series: s, base, top }) => {
      const topPts = top.map((v, i) => ({ x: xPos(i), y: yPos(v) }));
      const botPts = base.map((v, i) => ({ x: xPos(i), y: yPos(v) }));
      return {
        series: s,
        areaD: n > 1 ? monotoneAreaPath(topPts, botPts) : "",
        lineD: n > 1 ? monotoneLinePath(topPts) : "",
        firstPt: topPts[0],
      };
    });
  }, [stacks, data.length, margin.left, margin.top, plotW, plotH, yMax]);

  const xTickIndices = useMemo(() => {
    const n = data.length;
    if (n === 0) return [];
    if (n === 1) return [0];
    const maxTicks = Math.max(2, Math.floor(plotW / 68));
    const step = Math.max(1, Math.ceil((n - 1) / (maxTicks - 1)));
    const out: number[] = [];
    for (let i = 0; i < n; i += step) out.push(i);
    const lastIdx = out[out.length - 1];
    const lastRelX = (lastIdx / (n - 1)) * plotW;
    if (lastIdx !== n - 1 && plotW - lastRelX > 42) {
      out.push(n - 1);
    }
    return out;
  }, [data.length, plotW]);

  function onPointerMove(e: PointerEvent<SVGSVGElement>) {
    if (!data.length) return;
    const rect = e.currentTarget.getBoundingClientRect();
    const relX = e.clientX - rect.left - margin.left;
    if (relX < -8 || relX > plotW + 8) {
      setHoverIdx(null);
      return;
    }
    const idx =
      data.length === 1
        ? 0
        : Math.max(
            0,
            Math.min(
              data.length - 1,
              Math.round((relX / plotW) * (data.length - 1)),
            ),
          );
    setHoverIdx(idx);
  }

  const activeIdx =
    hoverIdx !== null && hoverIdx < data.length ? hoverIdx : null;
  const activeX = activeIdx !== null ? xAt(activeIdx) : 0;
  const flipLeft = activeX > margin.left + plotW * 0.58;

  return (
    <div className="svgChartHost" ref={ref}>
      <svg
        width={size.width}
        height={size.height}
        role="img"
        aria-label={title}
        onPointerMove={onPointerMove}
        onPointerLeave={() => setHoverIdx(null)}
      >
        <title>{title}</title>
        <defs>
          {series.map((s) => (
            <linearGradient
              key={s.key}
              id={`${gradPrefix}-${s.key}`}
              x1="0"
              y1="0"
              x2="0"
              y2="1"
            >
              <stop offset="0%" stopColor={s.color} stopOpacity={0.28} />
              <stop offset="100%" stopColor={s.color} stopOpacity={0.015} />
            </linearGradient>
          ))}
        </defs>
        {ticks.map((v) => {
          const y = yAt(v);
          return (
            <g key={v}>
              <line
                x1={margin.left}
                x2={margin.left + plotW}
                y1={y}
                y2={y}
                stroke="var(--border)"
                strokeDasharray="3 4"
              />
              <text
                x={margin.left - 8}
                y={y + 3.5}
                textAnchor="end"
                className="svgAxisTick"
              >
                {yFormat(v)}
              </text>
            </g>
          );
        })}
        {xTickIndices.map((idx) => (
          <text
            key={idx}
            x={xAt(idx)}
            y={size.height - 6}
            textAnchor={
              idx === 0 ? "start" : idx === data.length - 1 ? "end" : "middle"
            }
            className="svgAxisTick"
          >
            {xLabel(data[idx])}
          </text>
        ))}
        {renderedStacks.map(({ series: s, areaD, lineD, firstPt }) => (
          <g key={s.key}>
            {data.length > 1 && (
              <>
                <path d={areaD} fill={`url(#${gradPrefix}-${s.key})`} />
                <path
                  d={lineD}
                  fill="none"
                  stroke={s.color}
                  strokeWidth={2}
                  strokeLinejoin="round"
                />
              </>
            )}
            {data.length === 1 && firstPt && (
              <circle cx={firstPt.x} cy={firstPt.y} r={3.5} fill={s.color} />
            )}
          </g>
        ))}
        {activeIdx !== null && (
          <g className="svgChartOverlay">
            <line
              x1={activeX}
              x2={activeX}
              y1={margin.top}
              y2={margin.top + plotH}
              stroke="var(--muted-foreground)"
              strokeDasharray="3 3"
            />
            {stacks.map(({ series: s, top }) => (
              <circle
                key={s.key}
                cx={activeX}
                cy={yAt(top[activeIdx])}
                r={3.5}
                fill={s.color}
                stroke="var(--card)"
                strokeWidth={1.5}
              />
            ))}
          </g>
        )}
      </svg>
      {activeIdx !== null && (
        <div
          className="svgTooltipAnchor"
          style={{
            left: flipLeft
              ? undefined
              : `${Math.min(size.width - 12, activeX + 12)}px`,
            right: flipLeft
              ? `${Math.max(12, size.width - activeX + 12)}px`
              : undefined,
            top: `${margin.top + 4}px`,
          }}
        >
          {renderTooltip(data[activeIdx])}
        </div>
      )}
    </div>
  );
}

export interface DonutSlice {
  key: string;
  value: number;
  fill: string;
}

function donutArcPath(
  cx: number,
  cy: number,
  rOuter: number,
  rInner: number,
  startDeg: number,
  endDeg: number,
): string {
  const rad = (deg: number) => (deg * Math.PI) / 180;
  const x1 = cx + rOuter * Math.cos(rad(startDeg));
  const y1 = cy + rOuter * Math.sin(rad(startDeg));
  const x2 = cx + rOuter * Math.cos(rad(endDeg));
  const y2 = cy + rOuter * Math.sin(rad(endDeg));
  const x3 = cx + rInner * Math.cos(rad(endDeg));
  const y3 = cy + rInner * Math.sin(rad(endDeg));
  const x4 = cx + rInner * Math.cos(rad(startDeg));
  const y4 = cy + rInner * Math.sin(rad(startDeg));
  const largeArc = Math.abs(endDeg - startDeg) > 180 ? 1 : 0;
  return [
    `M${x1.toFixed(2)},${y1.toFixed(2)}`,
    `A${rOuter.toFixed(2)},${rOuter.toFixed(2)} 0 ${largeArc} 1 ${x2.toFixed(2)},${y2.toFixed(2)}`,
    `L${x3.toFixed(2)},${y3.toFixed(2)}`,
    `A${rInner.toFixed(2)},${rInner.toFixed(2)} 0 ${largeArc} 0 ${x4.toFixed(2)},${y4.toFixed(2)}`,
    "Z",
  ].join("");
}

export function SvgDonutChart<T extends DonutSlice>({
  slices,
  title,
  renderTooltip,
}: {
  slices: T[];
  title: string;
  renderTooltip: (slice: T) => ReactNode;
}) {
  const { ref, size } = useContainerSize(168, 168);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const dim = Math.max(80, Math.min(size.width, size.height));
  const cx = dim / 2;
  const cy = dim / 2;
  const rOuter = dim * 0.475;
  const rInner = dim * 0.39;
  const total = slices.reduce((sum, s) => sum + Math.max(0, s.value), 0);

  const arcs = useMemo(() => {
    if (total <= 0) return [];
    const maxPad = slices.length > 1 ? 1.5 : 0;
    let cursor = -90;
    return slices.map((slice) => {
      const sweep = (Math.max(0, slice.value) / total) * 360;
      const pad = Math.min(maxPad, sweep * 0.4);
      const start = cursor + pad / 2;
      const end = cursor + Math.max(pad / 2 + 0.2, sweep - pad / 2);
      cursor += sweep;
      return { slice, start, end, sweep };
    });
  }, [slices, total]);

  const active =
    hoverIdx !== null && hoverIdx < slices.length ? slices[hoverIdx] : null;

  return (
    <div className="svgChartHost svgDonutHost" ref={ref}>
      <svg
        width={dim}
        height={dim}
        viewBox={`0 0 ${dim} ${dim}`}
        role="img"
        aria-label={title}
        onPointerLeave={() => setHoverIdx(null)}
      >
        <title>{title}</title>
        {slices.length === 1 && total > 0 ? (
          <circle
            cx={cx}
            cy={cy}
            r={(rOuter + rInner) / 2}
            fill="none"
            stroke={slices[0].fill}
            strokeWidth={rOuter - rInner}
            onPointerEnter={() => setHoverIdx(0)}
          />
        ) : (
          arcs.map(({ slice, start, end }, idx) => (
            <path
              key={slice.key}
              d={donutArcPath(cx, cy, rOuter, rInner, start, end)}
              fill={slice.fill}
              stroke="var(--card)"
              strokeWidth={1}
              opacity={hoverIdx === null || hoverIdx === idx ? 1 : 0.65}
              onPointerEnter={() => setHoverIdx(idx)}
            />
          ))
        )}
      </svg>
      {active && (
        <div className="svgTooltipAnchor svgDonutTooltip">
          {renderTooltip(active)}
        </div>
      )}
    </div>
  );
}

export interface TimeLineSeries {
  key: string;
  label: string;
  color: string;
  dash?: string;
}

export function SvgTimeLineChart<T extends { ts: number }>({
  data,
  series,
  title,
  valueAt,
  xFormat,
  yFormat,
  yWidth = 65,
  renderTooltip,
}: {
  data: T[];
  series: TimeLineSeries[];
  title: string;
  valueAt: (row: T, seriesIndex: number) => number | null;
  xFormat: (ts: number) => string;
  yFormat: (value: number) => string;
  yWidth?: number;
  renderTooltip: (row: T) => ReactNode;
}) {
  const { ref, size } = useContainerSize(620, 260);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const margin = { top: 12, right: 16, bottom: 26, left: yWidth };
  const plotW = Math.max(40, size.width - margin.left - margin.right);
  const plotH = Math.max(40, size.height - margin.top - margin.bottom);

  const { minTs, maxTs, ticks, yMax } = useMemo(() => {
    const first = data[0]?.ts ?? 0;
    const last = data[data.length - 1]?.ts ?? first + 1;
    let peak = 0;
    for (const row of data) {
      for (let i = 0; i < series.length; i++) {
        const v = valueAt(row, i);
        if (v !== null && v > peak) peak = v;
      }
    }
    const yTicks = niceTicks(peak || 10, 5, false);
    return {
      minTs: first,
      maxTs: last > first ? last : first + 1,
      ticks: yTicks,
      yMax: yTicks[yTicks.length - 1] || 10,
    };
  }, [data, series.length, valueAt]);

  const xAt = (ts: number) =>
    data.length <= 1
      ? margin.left + plotW / 2
      : margin.left + ((ts - minTs) / (maxTs - minTs)) * plotW;
  const yAt = (v: number) => margin.top + plotH - (v / yMax) * plotH;

  const renderedSeries = useMemo(() => {
    const xPos = (ts: number) =>
      data.length <= 1
        ? margin.left + plotW / 2
        : margin.left + ((ts - minTs) / (maxTs - minTs)) * plotW;
    const yPos = (v: number) => margin.top + plotH - (v / yMax) * plotH;
    return series.map((s, si) => {
      const segments: { d: string; single?: Point2D; pts: Point2D[] }[] = [];
      let current: Point2D[] = [];
      const flush = () => {
        if (!current.length) return;
        segments.push({
          d:
            current.length > 1
              ? current
                  .map(
                    (pt, j) =>
                      `${j === 0 ? "M" : "L"}${pt.x.toFixed(2)},${pt.y.toFixed(2)}`,
                  )
                  .join("")
              : "",
          single: current.length === 1 ? current[0] : undefined,
          pts: current,
        });
        current = [];
      };
      for (const row of data) {
        const v = valueAt(row, si);
        if (v === null) {
          flush();
        } else {
          current.push({ x: xPos(row.ts), y: yPos(v) });
        }
      }
      flush();
      return { series: s, segments, allPts: segments.flatMap((g) => g.pts) };
    });
  }, [
    data,
    series,
    valueAt,
    minTs,
    maxTs,
    margin.left,
    margin.top,
    plotW,
    plotH,
    yMax,
  ]);

  const xTicks = useMemo(() => {
    const count = Math.max(2, Math.min(7, Math.floor(plotW / 84)));
    if (data.length <= 1) return data.length ? [data[0].ts] : [];
    const out: number[] = [];
    for (let i = 0; i < count; i++) {
      out.push(minTs + ((maxTs - minTs) * i) / (count - 1));
    }
    return out;
  }, [data, minTs, maxTs, plotW]);

  function onPointerMove(e: PointerEvent<SVGSVGElement>) {
    if (!data.length) return;
    const rect = e.currentTarget.getBoundingClientRect();
    const relX = e.clientX - rect.left - margin.left;
    if (relX < -8 || relX > plotW + 8) {
      setHoverIdx(null);
      return;
    }
    const targetTs =
      minTs + (Math.max(0, Math.min(plotW, relX)) / plotW) * (maxTs - minTs);
    let best = 0;
    let bestDist = Number.POSITIVE_INFINITY;
    for (let i = 0; i < data.length; i++) {
      const dist = Math.abs(data[i].ts - targetTs);
      if (dist < bestDist) {
        bestDist = dist;
        best = i;
      }
    }
    setHoverIdx(best);
  }

  const activeIdx =
    hoverIdx !== null && hoverIdx < data.length ? hoverIdx : null;
  const activeX = activeIdx !== null ? xAt(data[activeIdx].ts) : 0;
  const flipLeft = activeX > margin.left + plotW * 0.56;
  const showDots = data.length < 40;

  return (
    <div className="svgTimeLineWrap">
      <div className="svgChartHost svgTimeLineCanvas" ref={ref}>
        <svg
          width={size.width}
          height={size.height}
          role="img"
          aria-label={title}
          onPointerMove={onPointerMove}
          onPointerLeave={() => setHoverIdx(null)}
        >
          <title>{title}</title>
          {ticks.map((v) => {
            const y = yAt(v);
            return (
              <g key={v}>
                <line
                  x1={margin.left}
                  x2={margin.left + plotW}
                  y1={y}
                  y2={y}
                  stroke="var(--border)"
                  strokeDasharray="3 4"
                />
                <text
                  x={margin.left - 8}
                  y={y + 3.5}
                  textAnchor="end"
                  className="svgAxisTick"
                >
                  {yFormat(v)}
                </text>
              </g>
            );
          })}
          {xTicks.map((ts, i) => (
            <text
              key={ts}
              x={xAt(ts)}
              y={size.height - 6}
              textAnchor={
                i === 0 ? "start" : i === xTicks.length - 1 ? "end" : "middle"
              }
              className="svgAxisTick"
            >
              {xFormat(ts)}
            </text>
          ))}
          {renderedSeries.map(({ series: s, segments, allPts }) => (
            <g key={s.key}>
              {segments.map((seg, idx) =>
                seg.d ? (
                  <path
                    key={`${s.key}-${idx}`}
                    d={seg.d}
                    fill="none"
                    stroke={s.color}
                    strokeWidth={2}
                    strokeDasharray={s.dash}
                    strokeLinejoin="round"
                  />
                ) : seg.single ? (
                  <circle
                    key={`${s.key}-${idx}`}
                    cx={seg.single.x}
                    cy={seg.single.y}
                    r={2.5}
                    fill={s.color}
                  />
                ) : null,
              )}
              {showDots &&
                allPts.map((pt, idx) => (
                  <circle
                    key={`${s.key}-d-${idx}`}
                    cx={pt.x}
                    cy={pt.y}
                    r={2}
                    fill={s.color}
                  />
                ))}
            </g>
          ))}
          {activeIdx !== null && (
            <g className="svgChartOverlay">
              <line
                x1={activeX}
                x2={activeX}
                y1={margin.top}
                y2={margin.top + plotH}
                stroke="var(--muted-foreground)"
                strokeDasharray="3 3"
              />
              {series.map((s, si) => {
                const v = valueAt(data[activeIdx], si);
                if (v === null) return null;
                return (
                  <circle
                    key={s.key}
                    cx={activeX}
                    cy={yAt(v)}
                    r={4}
                    fill={s.color}
                    stroke="var(--card)"
                    strokeWidth={1.5}
                  />
                );
              })}
            </g>
          )}
        </svg>
        {activeIdx !== null && (
          <div
            className="svgTooltipAnchor"
            style={{
              left: flipLeft
                ? undefined
                : `${Math.min(size.width - 12, activeX + 12)}px`,
              right: flipLeft
                ? `${Math.max(12, size.width - activeX + 12)}px`
                : undefined,
              top: `${margin.top + 4}px`,
            }}
          >
            {renderTooltip(data[activeIdx])}
          </div>
        )}
      </div>
      {series.length > 0 && (
        <ul className="svgLineLegend" aria-label={title}>
          {series.map((s) => (
            <li key={s.key}>
              <svg width="16" height="8" aria-hidden="true">
                <line
                  x1="0"
                  y1="4"
                  x2="16"
                  y2="4"
                  stroke={s.color}
                  strokeWidth="2"
                  strokeDasharray={s.dash}
                />
              </svg>
              <span>{s.label}</span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
