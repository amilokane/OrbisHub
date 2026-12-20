import type { TFunction } from "i18next";
import {
  type LatencyPointResult,
  type LatencyTarget,
  type Node,
  type RoutePoint,
  client,
} from "../../api";

export function effectiveTargets(node: Node, targets: LatencyTarget[]) {
  const custom = node.latency_targets;
  return targets.filter((target) =>
    custom ? custom.points.includes(target.name) : target.enabled,
  );
}

// The Hub can infer a CN2 product label from a single hop.
// Only show the finer estimate when the visible transit path supports it.
export function routeLabel(route?: string, leg?: RoutePoint) {
  if (leg?.error) return undefined;
  const label = route?.trim();
  if (!label || label === "未识别") return undefined;
  if (label !== "电信 CN2 GIA" && label !== "电信 CN2 GT") return label;
  const hops = leg?.hops ?? [];
  if (!leg?.reached || hops.some((hop, i) => !hop.ip || hop.ttl !== i + 1)) {
    return "电信 CN2";
  }
  const transit = hops.slice(0, -1);
  const cn2 = new Set(
    transit.filter((hop) => hop.net === "CN2").map((hop) => hop.ip),
  );
  const mixed = transit.some((hop) => hop.net === "163" || hop.net === "CT");
  if (label === "电信 CN2 GIA")
    return cn2.size >= 2 && !mixed ? label : "电信 CN2";
  return cn2.size > 0 && mixed ? label : "电信 CN2";
}

export function isDowngradedCN2(leg?: RoutePoint) {
  if (!leg || leg.error) return false;
  const raw = leg.route?.trim();
  return (
    (raw === "电信 CN2 GIA" || raw === "电信 CN2 GT") &&
    routeLabel(raw, leg) === "电信 CN2"
  );
}

export function routeLabels(point?: RoutePoint, fallback?: LatencyPointResult) {
  if (!point)
    return {
      route: routeLabel(fallback?.route),
      route_v6: routeLabel(fallback?.route_v6),
    };
  if (point.family === "IPv6")
    return { route: undefined, route_v6: routeLabel(point.route, point) };
  return {
    route: routeLabel(point.route, point),
    route_v6: routeLabel(point.ipv6?.route, point.ipv6),
  };
}

export function currentLatencyPoints(node: Node, targets: LatencyTarget[]) {
  const endpoints = new Map(
    targets.map(({ name, host, port }) => [
      name,
      `${host.includes(":") ? `[${host}]` : host}:${port}`,
    ]),
  );
  const traces = new Map(node.route?.points?.map((leg) => [leg.name, leg]));
  return (node.latency?.points ?? [])
    .filter(
      (point) => point.endpoint && endpoints.get(point.name) === point.endpoint,
    )
    .map((point) => ({
      ...point,
      ...routeLabels(traces.get(point.name), node.route ? undefined : point),
    }));
}

export function severity(point: LatencyPointResult) {
  if (!point.ok || point.loss_pct >= 50) return 3;
  if (point.latency_ms >= 300 || point.loss_pct > 0) return 2;
  if (point.latency_ms >= 100) return 1;
  return 0;
}

export function worstPoint(points: LatencyPointResult[]) {
  return points.reduce<LatencyPointResult | undefined>((worst, point) => {
    if (!worst) return point;
    const order =
      severity(point) - severity(worst) || point.latency_ms - worst.latency_ms;
    return order > 0 ? point : worst;
  }, undefined);
}

export function resultText(
  t: TFunction,
  point: Pick<LatencyPointResult, "ok" | "latency_ms">,
) {
  return point.ok && Number.isFinite(point.latency_ms) && point.latency_ms >= 0
    ? t("latencyUI.ms", { value: Math.round(point.latency_ms) })
    : t("latencyUI.unreachable");
}

export async function updateNodeCaches(
  node: Node,
  update: (current: Node) => Node,
  { insertIfMissing = false } = {},
) {
  const detail = [`nodes/${node.id}`];
  await Promise.all([
    client.cancelQueries({ queryKey: ["nodes"], exact: true }),
    client.cancelQueries({ queryKey: detail, exact: true }),
  ]);
  client.setQueryData<Node[]>(["nodes"], (list) => {
    if (insertIfMissing && !list?.some((item) => item.id === node.id)) {
      return [...(list ?? []), update(node)];
    }
    return list?.map((item) => (item.id === node.id ? update(item) : item));
  });
  client.setQueryData<Node>(detail, (current) => update(current ?? node));
}

export async function removeNodeCaches(id: number) {
  const path = `nodes/${id}`;
  await client.cancelQueries({ queryKey: ["nodes"], exact: true });
  client.setQueryData<Node[]>(["nodes"], (list) =>
    list?.filter((item) => item.id !== id),
  );
  client.removeQueries({
    predicate: ({ queryKey: [key, owner] }) =>
      key === path ||
      (typeof key === "string" && key.startsWith(`${path}/`)) ||
      (key === "latencyHistory" && owner === id),
  });
  void client.invalidateQueries({ queryKey: ["inbounds"] });
}
