import { useMutation, useQuery } from "@tanstack/react-query";
import { Boxes, Network, Radar, Route, SlidersHorizontal } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Link,
  Navigate,
  useNavigate,
  useParams,
  useSearchParams,
} from "react-router-dom";
import { toast } from "sonner";
import {
  type Node,
  type Settings,
  api,
  bytes,
  client,
  useResource,
} from "../api";
import { NodeForm } from "../components/NodeForm";
import { ConfirmDialog, ErrorState } from "../components/common";
import { Card, Dialog, Skeleton } from "../components/ui";
import { Deployment } from "../features/hosts/Deployment";
import type { HostAction } from "../features/hosts/HostActions";
import { HostDDNSCard } from "../features/hosts/HostDDNSCard";
import { HostDetailHeader } from "../features/hosts/HostDetailHeader";
import { HostDetailTelemetry } from "../features/hosts/HostDetailTelemetry";
import { HostLatencyStrip } from "../features/hosts/HostLatencyStrip";
import { HostRemoveDialog } from "../features/hosts/HostRemoveDialog";
import { HostRoutingCard } from "../features/hosts/HostRoutingCard";
import {
  HostTuningCard,
  hostTuningStatusOptions,
} from "../features/hosts/HostTuningCard";
import { HostUnlockProbeCard } from "../features/hosts/HostUnlockProbeCard";
import "../features/hosts/hosts.css";
import "../features/hosts/detail.css";
import { InboundManager } from "../features/kernels/InboundManager";
import { KernelCard } from "../features/kernels/KernelCard";
import type { Inbound, KernelCapabilities } from "../features/kernels/types";
import { LatencyTargetsModal } from "../features/latency/LatencyTargetsModal";
import {
  removeNodeCaches,
  updateNodeCaches,
} from "../features/latency/latencyModel";

const tabs = [
  ["inbounds", Network],
  ["kernels", Boxes],
  ["routing", Route],
  ["network", Radar],
  ["tuning", SlidersHorizontal],
] as const;
type DetailTab = (typeof tabs)[number][0];
function tabLink(params: URLSearchParams, tab: DetailTab) {
  const next = new URLSearchParams(params);
  next.set("tab", tab);
  return { search: next.toString() };
}

function HostTabs({
  node,
  active,
  inboundCount,
  kernels,
  stuck,
}: {
  node: Node;
  active: DetailTab;
  inboundCount: number;
  kernels?: KernelCapabilities[];
  stuck: boolean;
}) {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const status = useQuery(hostTuningStatusOptions(node));
  const congestion =
    status.isEnabled && !status.error
      ? status.data?.snapshot?.congestion
      : undefined;
  const unlock = node.routing?.unlock;
  const running = node.online
    ? kernels?.filter((cap) =>
        node.kernels?.some((k) => k.kernel_type === cap.type && k.running),
      ).length
    : 0;
  const badges = {
    inbounds: inboundCount,
    kernels: kernels?.length ? `${running}/${kernels.length}` : undefined,
    routing:
      unlock?.enabled && unlock.type
        ? unlock.type === "wireguard"
          ? "WireGuard"
          : unlock.type.toUpperCase()
        : t("hostDetail.direct"),
    network: node.ddns?.enabled
      ? "DDNS"
      : node.unlock_probe?.ipv4?.country_code || undefined,
    tuning:
      congestion?.toLowerCase() === "bbr" ? "BBR" : congestion || undefined,
  };
  return (
    <div className={`hostDetailTabsBar${stuck ? " isStuck" : ""}`}>
      {stuck && (
        <div className="detailStickyIdentity" title={node.host || node.name}>
          <span
            className={node.online ? "statusDot isOnline" : "statusDot"}
            aria-hidden="true"
          />
          <strong>{node.name}</strong>
          {node.online && (
            <small className="tabular-nums">
              ↑{bytes(node.up_rate ?? 0)}/s · ↓{bytes(node.down_rate ?? 0)}/s
            </small>
          )}
        </div>
      )}
      <nav
        className="hostTabs hostDetailTabs"
        aria-label={t("hostDetail.sections")}
      >
        {tabs.map(([tab, Icon]) => (
          <Link
            key={tab}
            id={`detail-tab-${tab}`}
            to={tabLink(params, tab)}
            preventScrollReset
            aria-current={active === tab ? "page" : undefined}
          >
            <Icon size={16} aria-hidden="true" />
            {t(`hostDetail.tabs.${tab}`)}
            {badges[tab] != null && (
              <span className="detailTabBadge">{badges[tab]}</span>
            )}
          </Link>
        ))}
      </nav>
    </div>
  );
}

export default function NodeDetailPage() {
  const { id } = useParams();
  return <Detail key={id} id={Number(id)} />;
}

function Detail({ id }: { id: number }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const active = tabs.find(([key]) => key === params.get("tab"))?.[0];
  const path = `nodes/${id}`;
  const node = useResource<Node>(path, 10000);
  const caps = useResource<KernelCapabilities[]>("kernels");
  const settings = useResource<Settings>("settings");
  const list = useResource<Inbound[]>(`${path}/inbounds`);
  const [modal, open] = useState<HostAction | null>(null);
  const summaryRef = useRef<HTMLDivElement>(null);
  const [summaryOut, setSummaryOut] = useState(false);
  const n = node.data;
  useEffect(() => {
    if (!n?.id) return;
    const el = summaryRef.current;
    if (!el || typeof IntersectionObserver === "undefined") return;
    const obs = new IntersectionObserver(
      ([entry]) => setSummaryOut(!entry.isIntersecting),
      { threshold: 0 },
    );
    obs.observe(el);
    return () => obs.disconnect();
  }, [n?.id]);
  async function saved(updated: Node) {
    await updateNodeCaches(updated, () => updated);
    void client.invalidateQueries({ queryKey: ["dashboard"] });
    open(null);
    toast.success(t("saved"));
  }
  const mutation = useMutation({
    mutationFn: async ({
      action,
      force,
    }: { action: "reset" | "remove"; force?: boolean }) => {
      if (action === "reset") {
        const updated = await api<Node>(`${path}/reset-token`, "POST");
        client.removeQueries({ queryKey: [`${path}/install`] });
        await saved(updated);
        return;
      }
      const result = await api<Node | { status: string }>(
        force ? `${path}?force=1` : path,
        "DELETE",
      );
      if ("pending_action" in result && result.pending_action === "delete") {
        await updateNodeCaches(result, () => result);
        void client.invalidateQueries({ queryKey: ["dashboard"] });
        open(null);
        toast.info(t("pendingDeleteNotice"));
        return;
      }
      await removeNodeCaches(id);
      void client.invalidateQueries({ queryKey: ["dashboard"] });
      open(null);
      toast.success(t("hostDetail.deleted"));
      navigate("/hosts", { replace: true });
    },
    onError: (error) => toast.error(error.message),
  });
  if (!active) return <Navigate replace to={tabLink(params, "inbounds")} />;
  const inboundCount = list.data?.length ?? n?.inbound_count ?? 0;
  const linkedDeploy = params.get("action") === "deploy";
  const close = () => {
    open(null);
    if (linkedDeploy) {
      const next = new URLSearchParams(params);
      next.delete("action");
      setParams(next, { replace: true });
    }
  };
  return (
    <div className="hostDetail">
      <nav className="detailBreadcrumb" aria-label={t("hostDetail.breadcrumb")}>
        <Link to="/hosts">{t("hosts")}</Link>
        {n && (
          <>
            <span aria-hidden="true">/</span>
            <span aria-current="page" title={n.name}>
              {n.name}
            </span>
          </>
        )}
      </nav>
      {node.error ? (
        <ErrorState error={node.error} retry={node.refetch} />
      ) : !n ? (
        <Skeleton />
      ) : (
        <>
          <div ref={summaryRef}>
            <Card className="hostDetailSummary">
              <HostDetailHeader
                node={n}
                targetsReady={!!settings.data}
                onAction={open}
              />
              <HostDetailTelemetry node={n} inboundCount={inboundCount} />
              {settings.data ? (
                <HostLatencyStrip
                  node={n}
                  targets={settings.data.latency_targets ?? []}
                  onConfigure={() => open("targets")}
                />
              ) : (
                <div className="detailLatencyFallback">
                  {settings.error ? (
                    <ErrorState
                      error={settings.error}
                      retry={settings.refetch}
                    />
                  ) : (
                    <Skeleton />
                  )}
                </div>
              )}
            </Card>
          </div>
          <HostTabs
            node={n}
            active={active}
            inboundCount={inboundCount}
            kernels={caps.data}
            stuck={summaryOut}
          />
          <section
            className="detailWorkspace"
            aria-labelledby={`detail-tab-${active}`}
          >
            {active === "inbounds" &&
              (list.error ? (
                <ErrorState error={list.error} retry={list.refetch} />
              ) : caps.error ? (
                <ErrorState error={caps.error} retry={caps.refetch} />
              ) : !list.data || !caps.data ? (
                <Skeleton />
              ) : (
                <InboundManager
                  nodeId={id}
                  hosts={[n]}
                  kernels={caps.data}
                  records={list.data}
                />
              ))}
            {active === "kernels" &&
              (caps.error ? (
                <ErrorState error={caps.error} retry={caps.refetch} />
              ) : !caps.data ? (
                <Skeleton />
              ) : (
                <div className="hostDetailKernels">
                  {caps.data.map((cap) => (
                    <KernelCard key={cap.type} cap={cap} node={n} />
                  ))}
                </div>
              ))}
            <div hidden={active !== "routing"}>
              <HostRoutingCard node={n} />
            </div>
            {active === "network" && (
              <div className="hostRouting">
                <HostUnlockProbeCard node={n} />
                <HostDDNSCard node={n} />
              </div>
            )}
            {active === "tuning" && <HostTuningCard node={n} />}
          </section>
          {(modal === "deploy" || linkedDeploy) && (
            <Dialog title={t("hostDetail.deploy")} onClose={close}>
              <Deployment id={id} />
            </Dialog>
          )}
          {modal === "edit" && (
            <Dialog title={t("edit")} onClose={close}>
              <NodeForm node={n} done={saved} onCancel={close} />
            </Dialog>
          )}
          {modal === "targets" && settings.data && (
            <LatencyTargetsModal
              node={n}
              targets={settings.data.latency_targets ?? []}
              onClose={close}
            />
          )}
          {modal === "reset" && (
            <ConfirmDialog
              variant="danger"
              title={t("hostDetail.resetToken")}
              confirmLabel={t("hostDetail.resetToken")}
              message={t("resetDesc")}
              detail={<strong>{n.name}</strong>}
              onClose={close}
              busy={mutation.isPending}
              onConfirm={() => mutation.mutate({ action: "reset" })}
            />
          )}
          {modal === "remove" && (
            <HostRemoveDialog
              key={`${n.id}-${n.pending_action ?? ""}`}
              node={n}
              busy={mutation.isPending}
              onClose={close}
              onConfirm={(force) =>
                mutation.mutate({ action: "remove", force })
              }
            />
          )}
        </>
      )}
    </div>
  );
}
