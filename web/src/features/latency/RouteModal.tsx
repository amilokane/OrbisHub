import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertCircle,
  CheckCircle2,
  ChevronDown,
  ChevronsDownUp,
  ChevronsUpDown,
  Clock,
  Copy,
  Info,
  RefreshCw,
  Route,
  TriangleAlert,
} from "lucide-react";
import { useId, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type Node,
  type NodeRoute,
  type RoutePoint,
  api,
  client,
} from "../../api";
import { copyText } from "../../clipboard";
import { ErrorState } from "../../components/common";
import { Button, Dialog, Skeleton } from "../../components/ui";
import { isDowngradedCN2, routeLabel } from "./latencyModel";
import { targetDisplayName } from "./presets";
import "./latency.css";

const routes: Record<
  string,
  {
    carrier: "ct" | "cu" | "cm";
    short: string;
    tier: "premium" | "cn2" | "standard";
  }
> = {
  "电信 CN2": { carrier: "ct", short: "CN2", tier: "cn2" },
  "电信 CN2 GIA": { carrier: "ct", short: "CN2 GIA", tier: "premium" },
  "电信 CN2 GT": { carrier: "ct", short: "CN2 GT", tier: "premium" },
  "电信 163": { carrier: "ct", short: "163", tier: "standard" },
  "联通 9929": { carrier: "cu", short: "9929", tier: "premium" },
  "联通 4837": { carrier: "cu", short: "4837", tier: "standard" },
  "移动 CMIN2": { carrier: "cm", short: "CMIN2", tier: "premium" },
  "移动 CMI": { carrier: "cm", short: "CMI", tier: "standard" },
};

const hopNetMeta: Record<
  string,
  { tier: "premium" | "standard"; asn: string }
> = {
  CN2: { tier: "premium", asn: "AS4809" },
  "9929": { tier: "premium", asn: "AS9929" },
  CMIN2: { tier: "premium", asn: "AS58807" },
  "163": { tier: "standard", asn: "AS4134" },
  CT: { tier: "standard", asn: "AS4134" },
  "4837": { tier: "standard", asn: "AS4837" },
  CMI: { tier: "standard", asn: "AS58453" },
};

function rttSeverity(rttMs: number): 0 | 1 | 2 {
  if (rttMs >= 300) return 2;
  if (rttMs >= 100) return 1;
  return 0;
}

export function RouteTag({
  route,
  short = false,
}: {
  route?: string;
  short?: boolean;
}) {
  const { t } = useTranslation();
  if (!route) return null;
  const info = Object.hasOwn(routes, route) ? routes[route] : undefined;
  const full = info
    ? `${t(`latencySettings.carrier.${info.carrier}`)} ${info.short}`
    : route;
  return (
    <span
      className="routeTag"
      data-tier={info?.tier}
      data-carrier={info?.carrier}
      data-premium={info?.tier === "premium" || undefined}
      title={t("latencyUI.route.tagTitle", { route: full })}
    >
      {short && info ? info.short : full}
    </span>
  );
}

export function V6RouteTag({
  route,
  routeV6,
}: {
  route?: string;
  routeV6?: string;
}) {
  if (!routeV6 || routeV6 === route) return null;
  return (
    <span className="v6RouteTag">
      v6 <RouteTag route={routeV6} short />
    </span>
  );
}

interface NormalizedLeg {
  key: string;
  targetName: string;
  family: string;
  leg: RoutePoint;
  label?: string;
  downgradedCN2: boolean;
  replies: number;
  ttl: number;
  lastRtt?: number;
  maxRtt: number;
  backbones: string[];
}

function buildLeg(
  key: string,
  targetName: string,
  family: string,
  leg: RoutePoint,
): NormalizedLeg {
  const hops = leg.hops ?? [];
  const replies = hops.filter((hop) => hop.ip).length;
  const ttl = hops.at(-1)?.ttl ?? 0;
  let lastRtt: number | undefined;
  let maxRtt = 0;
  const seenNets: string[] = [];
  for (const hop of hops) {
    if (hop.ip && hop.rtt_ms != null && Number.isFinite(hop.rtt_ms)) {
      lastRtt = hop.rtt_ms;
      if (hop.rtt_ms > maxRtt) maxRtt = hop.rtt_ms;
    }
    if (hop.net && !seenNets.includes(hop.net)) {
      seenNets.push(hop.net);
    }
  }
  return {
    key,
    targetName,
    family,
    leg,
    label: routeLabel(leg.route, leg),
    downgradedCN2: isDowngradedCN2(leg),
    replies,
    ttl,
    lastRtt,
    maxRtt,
    backbones: seenNets,
  };
}

function formatLegPlainText(
  nodeName: string,
  item: NormalizedLeg,
  unrecognizedText: string,
) {
  const summary = item.leg.error
    ? `ERROR: ${item.leg.error}`
    : item.label || unrecognizedText;
  const header = `${nodeName} → ${item.targetName} (${item.family}) · ${summary}`;
  const hops = item.leg.hops ?? [];
  if (!hops.length) return header;
  const lines = hops.map((hop) => {
    const ttl = String(hop.ttl).padStart(2, " ");
    const ip = (hop.ip || "*").padEnd(18, " ");
    const net = hop.net ? ` [${hop.net}]` : "";
    const rtt =
      hop.ip && hop.rtt_ms != null && Number.isFinite(hop.rtt_ms)
        ? `${hop.rtt_ms.toFixed(1)} ms`
        : "—";
    return `  ${ttl}  ${ip}  ${rtt}${net}`;
  });
  return [header, ...lines].join("\n");
}

function RouteLegCard({
  nodeName,
  item,
  expanded,
  onToggle,
}: {
  nodeName: string;
  item: NormalizedLeg;
  expanded: boolean;
  onToggle: () => void;
}) {
  const { t, i18n } = useTranslation();
  const panelId = useId();
  const { leg, targetName, family, label, replies, ttl, lastRtt, maxRtt } =
    item;
  const hops = leg.hops ?? [];
  const hasHops = hops.length > 0;
  const tone = leg.error ? "error" : leg.reached ? "reached" : "partial";

  async function copyValue(value: string) {
    try {
      if (await copyText(value)) toast.success(t("copied"));
      else toast.error(t("failed"));
    } catch {
      toast.error(t("failed"));
    }
  }

  const headContent = (
    <>
      <div className="routeLegMain">
        <span className={`routeStatusDot is-${tone}`} aria-hidden="true" />
        <strong className="routeTargetName">{targetName}</strong>
        <span className="routeFamily">{family}</span>
        {leg.error ? (
          <span className="routeErrorPill" title={leg.error}>
            <AlertCircle size={11} aria-hidden="true" />
            <span>{leg.error}</span>
          </span>
        ) : label ? (
          <RouteTag route={label} />
        ) : (
          <span className="routeMutedPill">
            {t("latencyUI.route.unrecognized")}
          </span>
        )}
      </div>
      <div className="routeLegMeta">
        {!leg.error && lastRtt != null && (
          <strong
            className="routeTerminalRtt tabular-nums"
            data-latency={rttSeverity(lastRtt)}
          >
            {t("latencyUI.ms", {
              value: lastRtt.toLocaleString(i18n.language, {
                maximumFractionDigits: 1,
              }),
            })}
          </strong>
        )}
        {!leg.error && ttl > 0 && (
          <span className="routeHopCount">
            <span className={leg.reached ? "routeReached" : "routePartial"}>
              {t(
                leg.reached
                  ? "latencyUI.route.reached"
                  : "latencyUI.route.partial",
              )}
            </span>
            <span className="routeRepliesRatio tabular-nums">
              {t("latencyUI.route.responses", { replies, ttl })}
            </span>
          </span>
        )}
        {hasHops && (
          <ChevronDown size={14} className="routeChevron" aria-hidden="true" />
        )}
      </div>
    </>
  );

  if (!hasHops) {
    return (
      <div className="routeLegCard" data-tone={tone}>
        <div className="routeLegHeader isStatic">{headContent}</div>
      </div>
    );
  }

  return (
    <div
      className="routeLegCard"
      data-tone={tone}
      data-open={expanded || undefined}
    >
      <button
        type="button"
        className="routeLegHeader"
        aria-expanded={expanded}
        aria-controls={panelId}
        onClick={onToggle}
      >
        {headContent}
      </button>
      {expanded && (
        <div id={panelId} className="routeHopDetails">
          <div className="routeHopSubhead">
            <div className="routeHopMetaChips">
              {item.backbones.length > 0 && (
                <span className="routeBackbonePath">
                  {t("latencyUI.route.backbones")}
                  {item.backbones.map((net) => {
                    const meta = hopNetMeta[net];
                    return (
                      <span
                        key={net}
                        className="routeNet"
                        data-tier={meta?.tier}
                        data-premium={meta?.tier === "premium" || undefined}
                        title={meta ? `${net} · ${meta.asn}` : net}
                      >
                        {net === "CT" ? t("latencySettings.carrier.ct") : net}
                      </span>
                    );
                  })}
                </span>
              )}
            </div>
            <Button
              className="sm ghost routeCopyBtn"
              onClick={() =>
                copyValue(
                  formatLegPlainText(
                    nodeName,
                    item,
                    t("latencyUI.route.unrecognized"),
                  ),
                )
              }
            >
              <Copy size={12} aria-hidden="true" />
              {t("latencyUI.route.copyTrace")}
            </Button>
          </div>

          <div className="routeHopTableWrap">
            <table
              className="routeHops"
              aria-label={[targetName, family].filter(Boolean).join(" · ")}
            >
              <thead>
                <tr>
                  <th scope="col">TTL</th>
                  <th scope="col">{t("latencyUI.route.hopColumn")}</th>
                  <th scope="col">RTT</th>
                </tr>
              </thead>
              <tbody>
                {hops.map((hop, index) => {
                  const silent = !hop.ip;
                  const meta = hop.net ? hopNetMeta[hop.net] : undefined;
                  const hasRtt =
                    !silent &&
                    hop.rtt_ms != null &&
                    Number.isFinite(hop.rtt_ms);
                  const rttPct =
                    hasRtt && maxRtt > 0
                      ? Math.max(
                          6,
                          Math.min(100, ((hop.rtt_ms ?? 0) / maxRtt) * 100),
                        )
                      : 0;
                  const isLast = index === hops.length - 1;
                  return (
                    <tr
                      key={hop.ttl}
                      className="routeHopRow"
                      data-silent={silent || undefined}
                      data-premium={meta?.tier === "premium" || undefined}
                      data-last={isLast || undefined}
                    >
                      <td className="routeTtlCell">
                        <span className="routeTtlTrack">
                          <span
                            className="routeTtlNode"
                            data-silent={silent || undefined}
                            data-tier={meta?.tier}
                          >
                            {hop.ttl}
                          </span>
                        </span>
                      </td>
                      <td className="routeIpCell">
                        {silent ? (
                          <span className="routeSilentHop">
                            <span>*</span>
                            <small>{t("latencyUI.route.noReply")}</small>
                          </span>
                        ) : (
                          <div className="routeIpLine">
                            <button
                              type="button"
                              className="routeIpCopy"
                              title={t("latencyUI.route.copyIp", {
                                ip: hop.ip,
                              })}
                              onClick={() => copyValue(hop.ip ?? "")}
                            >
                              <span>{hop.ip}</span>
                              <Copy size={11} aria-hidden="true" />
                            </button>
                            {hop.net && (
                              <span
                                className="routeNet"
                                data-tier={meta?.tier}
                                data-premium={
                                  meta?.tier === "premium" || undefined
                                }
                                title={
                                  meta ? `${hop.net} · ${meta.asn}` : hop.net
                                }
                              >
                                {hop.net === "CT"
                                  ? t("latencySettings.carrier.ct")
                                  : hop.net}
                              </span>
                            )}
                          </div>
                        )}
                      </td>
                      <td className="routeRttCell">
                        {hasRtt ? (
                          <div className="routeRttWrap">
                            <span
                              className="routeRttBarTrack"
                              aria-hidden="true"
                            >
                              <span
                                className="routeRttBarFill"
                                data-latency={rttSeverity(hop.rtt_ms ?? 0)}
                                style={{ width: `${rttPct}%` }}
                              />
                            </span>
                            <span
                              className="routeRttValue"
                              data-latency={rttSeverity(hop.rtt_ms ?? 0)}
                            >
                              {t("latencyUI.ms", {
                                value: (hop.rtt_ms ?? 0).toLocaleString(
                                  i18n.language,
                                  { maximumFractionDigits: 1 },
                                ),
                              })}
                            </span>
                          </div>
                        ) : (
                          <span className="routeRttDash">—</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          {!leg.error && !leg.reached && (
            <p className="routeNotice isWarning">
              <TriangleAlert size={13} aria-hidden="true" />
              <span>{t("latencyUI.route.unreached")}</span>
            </p>
          )}
          {item.downgradedCN2 && (
            <p className="routeNotice isInfo">
              <Info size={13} aria-hidden="true" />
              <span>{t("latencyUI.route.cn2ConservativeHint")}</span>
            </p>
          )}
        </div>
      )}
    </div>
  );
}

export default function RouteModal({
  node,
  hasTargets,
  onClose,
}: {
  node: Node;
  hasTargets: boolean;
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const path = `nodes/${node.id}/route`;
  const queryKey = ["nodeRoute", node.id] as const;
  const query = useQuery({ queryKey, queryFn: () => api<NodeRoute>(path) });
  const [familyFilter, setFamilyFilter] = useState<"all" | "IPv4" | "IPv6">(
    "all",
  );
  const [expandedKeys, setExpandedKeys] = useState<Set<string>>(
    () => new Set(),
  );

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

  const allLegs = useMemo<NormalizedLeg[]>(() => {
    if (!route?.points?.length) return [];
    const list: NormalizedLeg[] = [];
    for (const point of route.points) {
      const name = targetDisplayName(point.name, t);
      const primaryFamily = point.family ?? "IPv4";
      list.push(
        buildLeg(`${point.name}:${primaryFamily}`, name, primaryFamily, point),
      );
      if (point.ipv6) {
        const v6Family = point.ipv6.family ?? "IPv6";
        list.push(
          buildLeg(`${point.name}:${v6Family}`, name, v6Family, point.ipv6),
        );
      }
    }
    return list;
  }, [route, t]);

  const hasV4 = allLegs.some((item) => item.family === "IPv4");
  const hasV6 = allLegs.some((item) => item.family === "IPv6");
  const showFamilySwitch = hasV4 && hasV6;
  const effectiveFamily = showFamilySwitch ? familyFilter : "all";

  const visibleLegs = useMemo(
    () =>
      effectiveFamily === "all"
        ? allLegs
        : allLegs.filter((item) => item.family === effectiveFamily),
    [allLegs, effectiveFamily],
  );

  const expandableKeys = useMemo(
    () =>
      visibleLegs
        .filter((item) => (item.leg.hops?.length ?? 0) > 0)
        .map((item) => item.key),
    [visibleLegs],
  );
  const allExpanded =
    expandableKeys.length > 0 &&
    expandableKeys.every((key) => expandedKeys.has(key));

  const counts = useMemo(() => {
    let reached = 0;
    let partial = 0;
    let failed = 0;
    for (const item of visibleLegs) {
      if (item.leg.error) failed++;
      else if (item.leg.reached) reached++;
      else partial++;
    }
    return { reached, partial, failed };
  }, [visibleLegs]);

  function toggleOne(key: string) {
    setExpandedKeys((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }

  function toggleAll() {
    setExpandedKeys((prev) => {
      const next = new Set(prev);
      if (allExpanded) {
        for (const key of expandableKeys) next.delete(key);
      } else {
        for (const key of expandableKeys) next.add(key);
      }
      return next;
    });
  }

  async function copyAllTraces() {
    const text = visibleLegs
      .map((item) =>
        formatLegPlainText(node.name, item, t("latencyUI.route.unrecognized")),
      )
      .join("\n\n");
    try {
      if (await copyText(text)) toast.success(t("copied"));
      else toast.error(t("failed"));
    } catch {
      toast.error(t("failed"));
    }
  }

  return (
    <Dialog
      title={t("latencyUI.route.title")}
      size="lg"
      onClose={onClose}
      footer={
        <div className="routeDialogFooter">
          <div className="routeFooterStatus">
            {probe.isError ? (
              <span role="alert" className="routeError">
                {t("latencyUI.route.probeError", {
                  error: probe.error.message,
                })}
              </span>
            ) : hint ? (
              <span className="routeMuted">{hint}</span>
            ) : checkedAt ? (
              <span className="routeCheckedTime">
                <Clock size={12} aria-hidden="true" />
                <time dateTime={checkedAt.toISOString()}>
                  {t("latencyUI.route.lastChecked", {
                    time: checkedAt.toLocaleString(i18n.language, {
                      dateStyle: "short",
                      timeStyle: "short",
                    }),
                  })}
                </time>
              </span>
            ) : null}
          </div>
          <div className="routeFooterActions">
            {visibleLegs.length > 0 && (
              <Button className="sm subtle" onClick={copyAllTraces}>
                <Copy size={13} aria-hidden="true" />
                {t("latencyUI.route.copyAll")}
              </Button>
            )}
            <Button
              className="primary sm"
              disabled={!!hint || probe.isPending}
              title={hint}
              onClick={() => probe.mutate()}
            >
              <RefreshCw
                size={13}
                className={probe.isPending ? "latencySpin" : undefined}
                aria-hidden="true"
              />
              {t(
                probe.isPending
                  ? "latencyUI.route.probing"
                  : "latencyUI.route.reprobe",
              )}
            </Button>
          </div>
        </div>
      }
    >
      <div className="routeDialog">
        <header className="routeDialogHead">
          <div className="routeDirection">
            <span className="routeDirectionIcon" aria-hidden="true">
              <Route size={15} />
            </span>
            <p className="routeSubtitle">
              {t("latencyUI.toTargets", { name: node.name })}
            </p>
          </div>
          {allLegs.length > 0 && (
            <div className="routeOverviewStats tabular-nums">
              {counts.reached > 0 && (
                <span className="routeStatChip isReached">
                  <CheckCircle2 size={12} aria-hidden="true" />
                  {t("latencyUI.route.statReached", { count: counts.reached })}
                </span>
              )}
              {counts.partial > 0 && (
                <span className="routeStatChip isPartial">
                  <TriangleAlert size={12} aria-hidden="true" />
                  {t("latencyUI.route.statPartial", { count: counts.partial })}
                </span>
              )}
              {counts.failed > 0 && (
                <span className="routeStatChip isError">
                  <AlertCircle size={12} aria-hidden="true" />
                  {t("latencyUI.route.statFailed", { count: counts.failed })}
                </span>
              )}
            </div>
          )}
        </header>

        {query.error && (
          <ErrorState error={query.error} retry={query.refetch} />
        )}

        {query.isPending ? (
          <Skeleton />
        ) : route ? (
          allLegs.length > 0 ? (
            <>
              {(showFamilySwitch || expandableKeys.length > 0) && (
                <div className="routeToolbar">
                  {showFamilySwitch && (
                    <fieldset
                      className="segmented"
                      aria-label={t("latencyUI.route.familyFilter")}
                    >
                      {(["all", "IPv4", "IPv6"] as const).map((family) => (
                        <button
                          key={family}
                          type="button"
                          aria-pressed={effectiveFamily === family}
                          onClick={() => setFamilyFilter(family)}
                        >
                          {family === "all" ? t("management.all") : family}
                        </button>
                      ))}
                    </fieldset>
                  )}
                  {expandableKeys.length > 0 && (
                    <Button
                      className="sm ghost routeExpandAll"
                      onClick={toggleAll}
                    >
                      {allExpanded ? (
                        <ChevronsDownUp size={13} aria-hidden="true" />
                      ) : (
                        <ChevronsUpDown size={13} aria-hidden="true" />
                      )}
                      {t(
                        allExpanded
                          ? "latencyUI.route.collapseAll"
                          : "latencyUI.route.expandAll",
                      )}
                    </Button>
                  )}
                </div>
              )}

              <div className="routeList">
                {visibleLegs.map((item) => (
                  <RouteLegCard
                    key={item.key}
                    nodeName={node.name}
                    item={item}
                    expanded={expandedKeys.has(item.key)}
                    onToggle={() => toggleOne(item.key)}
                  />
                ))}
              </div>
            </>
          ) : (
            <div className="routeEmptyState">
              <Route size={22} aria-hidden="true" />
              <p>{t("latencyUI.route.empty")}</p>
            </div>
          )
        ) : null}

        <div className="routeRuleBox">
          <Info size={14} aria-hidden="true" />
          <p className="routeRule">{t("latencyUI.route.rule")}</p>
        </div>
      </div>
    </Dialog>
  );
}
