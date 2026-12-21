import { useMutation } from "@tanstack/react-query";
import {
  ChartNoAxesCombined,
  ChevronRight,
  Gauge,
  RefreshCw,
  Route,
  Settings2,
} from "lucide-react";
import { Suspense, lazy, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import {
  type LatencyTarget,
  type Node,
  type NodeLatency,
  api,
  client,
} from "../../api";
import { SectionCard } from "../../components/common";
import { ActionMenu } from "../../components/common/ManagementTools";
import { Badge, Button, Dialog, Skeleton } from "../../components/ui";
import RouteModal, { RouteTag, V6RouteTag } from "../latency/RouteModal";
import {
  currentLatencyPoints,
  effectiveTargets,
  resultText,
  severity,
  updateNodeCaches,
} from "../latency/latencyModel";
import { targetDisplayName } from "../latency/presets";
import { LinkTest } from "./LinkTest";
import "../latency/latency.css";

const LatencyTrendModal = lazy(() => import("../latency/LatencyTrendModal"));

export function HostLatencyCard({
  node,
  targets,
  targetsReady,
  onConfigure,
}: {
  node: Node;
  targets: LatencyTarget[];
  targetsReady: boolean;
  onConfigure: () => void;
}) {
  const { t, i18n } = useTranslation();
  const [modal, setModal] = useState<
    | { kind: "route" | "linkTest" }
    | { kind: "trend"; target: string | null }
    | null
  >(null);
  const active = effectiveTargets(node, targets);
  const results = new Map(
    currentLatencyPoints(node, active).map((point) => [point.name, point]),
  );
  const updated = node.latency?.updated_at;
  const lastProbe = updated && updated > 0 ? new Date(updated * 1000) : null;
  const probe = useMutation({
    mutationFn: () => api<NodeLatency>(`nodes/${node.id}/probe`, "POST"),
    onSuccess: async (latency) => {
      await updateNodeCaches(node, (current) => ({ ...current, latency }));
      void client.invalidateQueries({ queryKey: ["latencyHistory", node.id] });
      toast.success(t("latencyUI.probed"));
    },
    onError: () => toast.error(t("latencyUI.probeError")),
  });

  return (
    <>
      <SectionCard
        compact
        icon={<Gauge size={16} />}
        title={t("hostDetail.latency")}
        description={
          lastProbe &&
          results.size > 0 && (
            <time
              dateTime={lastProbe.toISOString()}
              title={lastProbe.toLocaleString(i18n.language)}
            >
              {t("latencyUI.lastProbe", {
                time: lastProbe.toLocaleTimeString(i18n.language, {
                  hour: "2-digit",
                  minute: "2-digit",
                  hour12: false,
                }),
              })}
            </time>
          )
        }
        className="overviewLatencyCard"
        actions={
          <>
            <Button
              className="sm subtle"
              disabled={probe.isPending || !node.online || !active.length}
              onClick={() => probe.mutate()}
            >
              <RefreshCw
                size={13}
                aria-hidden="true"
                className={probe.isPending ? "latencySpin" : undefined}
              />
              {t(probe.isPending ? "latencyUI.probing" : "latencyUI.probe")}
            </Button>
            <ActionMenu
              aria-label={t("hostDetail.overview.moreActions")}
              groups={[
                [
                  {
                    id: "trend",
                    label: t("hostDetail.overview.viewTrend"),
                    icon: <ChartNoAxesCombined size={14} />,
                    onSelect: () => setModal({ kind: "trend", target: null }),
                  },
                  {
                    id: "route",
                    label: t("latencyUI.route.title"),
                    icon: <Route size={14} />,
                    onSelect: () => setModal({ kind: "route" }),
                  },
                  {
                    id: "linkTest",
                    label: t("linkTest.linkTitle"),
                    icon: <Gauge size={14} />,
                    onSelect: () => setModal({ kind: "linkTest" }),
                  },
                  {
                    id: "targets",
                    label: t("hostDetail.targets"),
                    icon: <Settings2 size={14} />,
                    disabled: !targetsReady,
                    onSelect: onConfigure,
                  },
                ],
              ]}
            />
          </>
        }
      >
        {active.length > 0 ? (
          <>
            <ul className="overviewLatencyList tabular-nums">
              {active.map((target) => {
                const point = results.get(target.name);
                const name = targetDisplayName(target.name, t);
                const value = point
                  ? resultText(t, point)
                  : t(
                      node.online
                        ? "latencyUI.pending"
                        : "latencyUI.unavailable",
                    );
                const loss =
                  point &&
                  t("latencyUI.loss", {
                    value: point.loss_pct.toLocaleString(i18n.language),
                  });
                const address = t("latencyUI.address", {
                  host: target.host.includes(":")
                    ? `[${target.host}]`
                    : target.host,
                  port: target.port,
                });
                return (
                  <li key={target.name}>
                    <button
                      type="button"
                      className="overviewLatencyRow"
                      aria-label={t("hostDetail.overview.clickTargetTrend", {
                        name,
                      })}
                      title={[name, address, value, loss, point?.error]
                        .filter(Boolean)
                        .join(" · ")}
                      onClick={() =>
                        setModal({ kind: "trend", target: target.name })
                      }
                    >
                      <span className="overviewLatencyName">{name}</span>
                      <span className="overviewLatencyRoutes">
                        <RouteTag short route={point?.route} />
                        <V6RouteTag
                          route={point?.route}
                          routeV6={point?.route_v6}
                        />
                      </span>
                      <strong
                        className="overviewLatencyVal"
                        data-latency={point ? severity(point) : undefined}
                      >
                        {value}
                      </strong>
                      <span className="overviewLatencyLoss">
                        {point && (
                          <Badge
                            className={
                              !point.ok
                                ? "issue"
                                : point.loss_pct > 0
                                  ? "warning"
                                  : ""
                            }
                          >
                            {loss}
                          </Badge>
                        )}
                      </span>
                      <ChevronRight
                        size={14}
                        className="overviewLatencyChevron"
                        aria-hidden="true"
                      />
                    </button>
                  </li>
                );
              })}
            </ul>
            <button
              type="button"
              className="overviewRouteAction"
              onClick={() => setModal({ kind: "route" })}
            >
              <Route size={14} aria-hidden="true" />
              {t("latencyUI.route.title")}
              <ChevronRight size={13} aria-hidden="true" />
            </button>
          </>
        ) : (
          <p className="detailLatencyEmpty">
            {t(
              targets.length ? "latencyUI.disabled" : "latencyUI.unconfigured",
            )}
            {!targets.length && (
              <Link to="/settings?tab=latency">
                {t("latencyUI.openSettings")}
              </Link>
            )}
          </p>
        )}
      </SectionCard>

      {modal?.kind === "linkTest" && (
        <Dialog
          title={t("linkTest.linkTitle")}
          size="lg"
          onClose={() => setModal(null)}
        >
          <LinkTest node={node} />
        </Dialog>
      )}
      {modal?.kind === "route" && (
        <RouteModal
          node={node}
          hasTargets={active.length > 0}
          onClose={() => setModal(null)}
        />
      )}
      {modal?.kind === "trend" && (
        <Suspense
          fallback={
            <Dialog title={t("latencyUI.trend")} onClose={() => setModal(null)}>
              <Skeleton />
            </Dialog>
          }
        >
          <LatencyTrendModal
            node={node}
            initialTarget={modal.target}
            onClose={() => setModal(null)}
          />
        </Suspense>
      )}
    </>
  );
}
