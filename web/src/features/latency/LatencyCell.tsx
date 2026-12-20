import { useMutation } from "@tanstack/react-query";
import {
  Activity,
  ChartNoAxesCombined,
  RefreshCw,
  Route,
  Settings2,
} from "lucide-react";
import {
  type ReactNode,
  Suspense,
  lazy,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { createPortal } from "react-dom";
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
import { Button, Dialog, Skeleton } from "../../components/ui";
import { LatencyTargetsModal } from "./LatencyTargetsModal";
import RouteModal, { RouteTag, V6RouteTag } from "./RouteModal";
import {
  currentLatencyPoints,
  effectiveTargets,
  resultText,
  severity,
  updateNodeCaches,
  worstPoint,
} from "./latencyModel";
import { targetDisplayName } from "./presets";
import "./latency.css";

const LatencyTrendModal = lazy(() => import("./LatencyTrendModal"));
type LatencyDialog = "trend" | "route" | "targets";

export function LatencyCell({
  node,
  targets,
  triggerContent,
  triggerClassName,
  triggerAriaLabel,
}: {
  node: Node;
  targets: LatencyTarget[];
  triggerContent?: ReactNode;
  triggerClassName?: string;
  triggerAriaLabel?: string;
}) {
  const { t, i18n } = useTranslation();
  const trigger = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLElement>(null);
  const id = useId();
  const [open, setOpen] = useState(false);
  const [modal, setModal] = useState<LatencyDialog | null>(null);
  const active = effectiveTargets(node, targets);
  const results = currentLatencyPoints(node, active);
  const worst = worstPoint(results);
  const disabled = node.latency_targets?.points.length === 0;
  const emptyLabel = disabled
    ? "latencyUI.disabled"
    : !active.length
      ? "latencyUI.unconfigured"
      : node.online
        ? "latencyUI.pending"
        : "latencyUI.unavailable";
  const probe = useMutation({
    mutationFn: () => api<NodeLatency>(`nodes/${node.id}/probe`, "POST"),
    onSuccess: async (latency) => {
      await updateNodeCaches(node, (current) => ({ ...current, latency }));
      void client.invalidateQueries({ queryKey: ["latencyHistory", node.id] });
      toast.success(t("latencyUI.probed"));
    },
    onError: () => toast.error(t("latencyUI.probeError")),
  });

  useLayoutEffect(() => {
    if (!open) return;
    const anchor = trigger.current;
    const popover = panel.current;
    if (!anchor || !popover) return;
    const position = () => {
      const rect = anchor.getBoundingClientRect();
      const { width, height } = popover.getBoundingClientRect();
      const above = rect.top - height - 5;
      const below = rect.bottom + 5;
      popover.style.left = `${Math.max(8, Math.min(window.innerWidth - width - 8, rect.right - width))}px`;
      popover.style.top = `${Math.max(8, below + height <= window.innerHeight - 8 ? below : above)}px`;
    };
    position();
    const observer = new ResizeObserver(position);
    observer.observe(popover);
    window.addEventListener("resize", position);
    window.addEventListener("scroll", position, true);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", position);
      window.removeEventListener("scroll", position, true);
    };
  }, [open]);

  function openModal(value: LatencyDialog) {
    panel.current?.hidePopover();
    trigger.current?.focus();
    setModal(value);
  }
  const closeModal = () => setModal(null);

  return (
    <>
      <button
        className={triggerClassName ?? "latencyTrigger"}
        ref={trigger}
        type="button"
        popoverTarget={id}
        aria-expanded={open}
        aria-label={triggerAriaLabel}
        title={triggerContent ? undefined : t("latencyUI.details")}
        onClick={(e) => e.stopPropagation()}
        onKeyDown={(e) => e.stopPropagation()}
      >
        {triggerContent ??
          (worst ? (
            <>
              <span className="latencyName">
                {targetDisplayName(worst.name, t)}
              </span>
              <b data-latency={severity(worst)}>{resultText(t, worst)}</b>
              {active.length > 1 && (
                <span className="latencyMore">
                  {t("latencyUI.more", { value: active.length - 1 })}
                </span>
              )}
            </>
          ) : (
            <>
              <Activity size={12} aria-hidden="true" />
              {t(emptyLabel)}
            </>
          ))}
      </button>
      <section
        ref={panel}
        id={id}
        popover="auto"
        className="latencyPanel"
        aria-label={t("latencyUI.details")}
        onToggle={(e) => setOpen(e.currentTarget.matches(":popover-open"))}
        onBlur={(e) => {
          if (
            e.relatedTarget &&
            e.relatedTarget !== trigger.current &&
            !e.currentTarget.contains(e.relatedTarget)
          )
            e.currentTarget.hidePopover();
        }}
      >
        <header>
          <strong>{t("latencyUI.details")}</strong>
          {results.length > 0 &&
            node.latency &&
            node.latency.updated_at > 0 && (
              <small>
                {t("latencyUI.lastProbe", {
                  time: new Date(node.latency.updated_at * 1000).toLocaleString(
                    i18n.language,
                    { dateStyle: "short", timeStyle: "short" },
                  ),
                })}
              </small>
            )}
        </header>
        {active.length ? (
          <ul className="latencyResults">
            {active.map((target) => {
              const point = results.find((p) => p.name === target.name);
              return (
                <li key={target.name}>
                  <span className="latencyResultTarget">
                    <span>{targetDisplayName(target.name, t)}</span>
                    <RouteTag short route={point?.route} />
                    <V6RouteTag
                      route={point?.route}
                      routeV6={point?.route_v6}
                    />
                  </span>
                  {point ? (
                    <>
                      <b data-latency={severity(point)}>
                        {resultText(t, point)}
                      </b>
                      <small>
                        {t("latencyUI.loss", {
                          value: point.loss_pct.toLocaleString(i18n.language),
                        })}
                      </small>
                    </>
                  ) : (
                    <small className="latencyNoResult">{t(emptyLabel)}</small>
                  )}
                </li>
              );
            })}
          </ul>
        ) : (
          <p className="latencyEmpty">{t(emptyLabel)}</p>
        )}
        {!targets.length && (
          <Link className="latencySettingsLink" to="/settings?tab=latency">
            {t("latencyUI.openSettings")}
          </Link>
        )}
        <footer>
          <Button
            className="ghost"
            onClick={() => probe.mutate()}
            disabled={probe.isPending || !node.online || !active.length}
          >
            <RefreshCw
              size={13}
              aria-hidden="true"
              className={probe.isPending ? "latencySpin" : undefined}
            />
            {t(
              probe.isPending
                ? "latencyUI.probing"
                : "latencyUI.actions.retest",
            )}
          </Button>
          <Button className="ghost" onClick={() => openModal("trend")}>
            <ChartNoAxesCombined size={13} aria-hidden="true" />
            {t("latencyUI.actions.trend")}
          </Button>
          <Button className="ghost" onClick={() => openModal("route")}>
            <Route size={13} aria-hidden="true" />
            {t("latencyUI.actions.route")}
          </Button>
          <Button className="ghost" onClick={() => openModal("targets")}>
            <Settings2 size={13} aria-hidden="true" />
            {t("latencyUI.actions.targets")}
          </Button>
        </footer>
      </section>
      {modal &&
        createPortal(
          <>
            {modal === "targets" && (
              <LatencyTargetsModal
                node={node}
                targets={targets}
                onClose={closeModal}
              />
            )}
            {modal === "route" && (
              <RouteModal
                node={node}
                hasTargets={active.length > 0}
                onClose={closeModal}
              />
            )}
            {modal === "trend" && (
              <Suspense
                fallback={
                  <Dialog title={t("latencyUI.trend")} onClose={closeModal}>
                    <Skeleton />
                  </Dialog>
                }
              >
                <LatencyTrendModal node={node} onClose={closeModal} />
              </Suspense>
            )}
          </>,
          document.body,
        )}
    </>
  );
}
