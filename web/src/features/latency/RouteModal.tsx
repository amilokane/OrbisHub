import { useMutation, useQuery } from "@tanstack/react-query";
import { ChevronDown, RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import {
  type Node,
  type NodeRoute,
  type RoutePoint,
  api,
  client,
} from "../../api";
import { ErrorState } from "../../components/common";
import { Button, Dialog, Skeleton } from "../../components/ui";
import { routeLabel } from "./latencyModel";
import { targetDisplayName } from "./presets";
import "./latency.css";

const routes: Record<
  string,
  { carrier: "ct" | "cu" | "cm"; short: string; premium: boolean }
> = {
  "电信 CN2": { carrier: "ct", short: "CN2", premium: false },
  "电信 CN2 GIA": { carrier: "ct", short: "CN2 GIA", premium: true },
  "电信 CN2 GT": { carrier: "ct", short: "CN2 GT", premium: true },
  "电信 163": { carrier: "ct", short: "163", premium: false },
  "联通 9929": { carrier: "cu", short: "9929", premium: true },
  "联通 4837": { carrier: "cu", short: "4837", premium: false },
  "移动 CMIN2": { carrier: "cm", short: "CMIN2", premium: true },
  "移动 CMI": { carrier: "cm", short: "CMI", premium: false },
};

export function RouteTag({
  route,
  short = false,
}: { route?: string; short?: boolean }) {
  const { t } = useTranslation();
  if (!route) return null;
  const info = Object.hasOwn(routes, route) ? routes[route] : undefined;
  const full = info
    ? `${t(`latencySettings.carrier.${info.carrier}`)} ${info.short}`
    : route;
  return (
    <span
      className="routeTag"
      data-premium={info?.premium || undefined}
      title={t("latencyUI.route.tagTitle", { route: full })}
    >
      {t("latencyUI.route.estimate", {
        route: short && info ? info.short : full,
      })}
    </span>
  );
}

export function V6RouteTag({
  route,
  routeV6,
}: { route?: string; routeV6?: string }) {
  if (!routeV6 || routeV6 === route) return null;
  return (
    <span className="v6RouteTag">
      v6 <RouteTag route={routeV6} short />
    </span>
  );
}

function RouteLeg({
  name,
  family,
  leg,
}: { name: string; family?: string; leg: RoutePoint }) {
  const { t, i18n } = useTranslation();
  const hops = leg.hops ?? [];
  const label = routeLabel(leg.route, leg);
  const description = (
    <>
      <strong>{name}</strong>
      {family && <span className="routeFamily">{family}</span>}
      {leg.error ? (
        <span className="routeError">{leg.error}</span>
      ) : label ? (
        <RouteTag route={label} />
      ) : (
        <span className="routeMuted">{t("latencyUI.route.unrecognized")}</span>
      )}
    </>
  );
  if (!hops.length) {
    return <div className="routeLeg routeSummary">{description}</div>;
  }
  const replies = hops.filter((hop) => hop.ip).length;
  const ttl = hops.at(-1)?.ttl ?? 0;
  return (
    <details className="routeLeg">
      <summary className="routeSummary">
        {description}
        <span className="routeHopCount">
          {!leg.error && ttl > 0 && (
            <>
              <span className={leg.reached ? "routeReached" : "routePartial"}>
                {t(
                  leg.reached
                    ? "latencyUI.route.reached"
                    : "latencyUI.route.partial",
                )}
              </span>
              {t("latencyUI.route.responses", { replies, ttl })}
            </>
          )}
          <ChevronDown size={13} aria-hidden="true" />
        </span>
      </summary>
      <div className="routeHopDetails">
        <table
          className="routeHops"
          aria-label={[name, family].filter(Boolean).join(" · ")}
        >
          <thead>
            <tr>
              <th scope="col">TTL</th>
              <th scope="col">IP</th>
              <th scope="col">RTT</th>
            </tr>
          </thead>
          <tbody>
            {hops.map((hop) => (
              <tr key={hop.ttl}>
                <td>{hop.ttl}</td>
                <td>
                  {hop.ip || "*"}
                  {hop.net && (
                    <span
                      className="routeNet"
                      data-premium={
                        ["CN2", "9929", "CMIN2"].includes(hop.net) || undefined
                      }
                    >
                      {hop.net === "CT"
                        ? t("latencySettings.carrier.ct")
                        : hop.net}
                    </span>
                  )}
                </td>
                <td>
                  {!hop.ip || hop.rtt_ms == null
                    ? "—"
                    : t("latencyUI.ms", {
                        value: hop.rtt_ms.toLocaleString(i18n.language, {
                          maximumFractionDigits: 1,
                        }),
                      })}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {!leg.error && !leg.reached && (
          <p className="routeMuted">{t("latencyUI.route.unreached")}</p>
        )}
      </div>
    </details>
  );
}

export default function RouteModal({
  node,
  hasTargets,
  onClose,
}: { node: Node; hasTargets: boolean; onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const path = `nodes/${node.id}/route`;
  const queryKey = ["nodeRoute", node.id] as const;
  const query = useQuery({ queryKey, queryFn: () => api<NodeRoute>(path) });
  const probe = useMutation({
    mutationFn: () => api<NodeRoute>(`${path}/probe`, "POST"),
    onSuccess: async (route) => {
      await client.cancelQueries({ queryKey, exact: true });
      client.setQueryData(queryKey, route);
      await Promise.all([
        client.invalidateQueries({ queryKey: ["nodes"], exact: true }),
        client.invalidateQueries({
          queryKey: [`nodes/${node.id}`],
          exact: true,
        }),
      ]);
    },
  });
  const route = query.data;
  const checkedAt =
    route && route.checked_at > 0 ? new Date(route.checked_at * 1000) : null;
  const hint = !node.online
    ? t("latencyUI.route.offline")
    : !hasTargets
      ? t("latencyUI.route.noTargets")
      : undefined;
  return (
    <Dialog title={t("latencyUI.route.title")} onClose={onClose}>
      <div className="routeDialog">
        <p className="routeSubtitle">
          {t("latencyUI.toTargets", { name: node.name })}
          {checkedAt && (
            <>
              {" "}
              ·{" "}
              <time dateTime={checkedAt.toISOString()}>
                {t("latencyUI.route.lastChecked", {
                  time: checkedAt.toLocaleString(i18n.language, {
                    dateStyle: "short",
                    timeStyle: "short",
                  }),
                })}
              </time>
            </>
          )}
        </p>
        {query.error && (
          <ErrorState error={query.error} retry={query.refetch} />
        )}
        {query.isPending ? (
          <Skeleton />
        ) : (
          route &&
          (route.points?.length ? (
            <div className="routePoints">
              {route.points.map((point) => {
                const name = targetDisplayName(point.name, t);
                return (
                  <div key={point.name} className="routePoint">
                    <RouteLeg
                      name={name}
                      family={point.family ?? (point.ipv6 ? "IPv4" : undefined)}
                      leg={point}
                    />
                    {point.ipv6 && (
                      <RouteLeg
                        name={name}
                        family={point.ipv6.family ?? "IPv6"}
                        leg={point.ipv6}
                      />
                    )}
                  </div>
                );
              })}
            </div>
          ) : (
            <p className="routeEmpty">{t("latencyUI.route.empty")}</p>
          ))
        )}
        <p className="routeRule">{t("latencyUI.route.rule")}</p>
        {(hint || probe.isError) && (
          <div className="routeFeedback">
            {hint && <p className="routeMuted">{hint}</p>}
            {probe.isError && (
              <p role="alert" className="routeError">
                {t("latencyUI.route.probeError", {
                  error: probe.error.message,
                })}
              </p>
            )}
          </div>
        )}
        <footer className="latencyFooter">
          <Button
            className="primary"
            disabled={!!hint || probe.isPending}
            title={hint}
            onClick={() => probe.mutate()}
          >
            <RefreshCw
              size={14}
              className={probe.isPending ? "latencySpin" : undefined}
              aria-hidden="true"
            />
            {t(
              probe.isPending
                ? "latencyUI.route.probing"
                : "latencyUI.route.reprobe",
            )}
          </Button>
        </footer>
      </div>
    </Dialog>
  );
}
