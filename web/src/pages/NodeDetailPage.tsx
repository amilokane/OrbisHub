import { useMutation } from "@tanstack/react-query";
import {
  Boxes,
  LayoutGrid,
  Network,
  Route,
  SlidersHorizontal,
} from "lucide-react";
import { Suspense, lazy, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  Link,
  Navigate,
  useLocation,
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
import { kernelIssues, kernelTotals } from "../features/dashboard/health";
import { Deployment } from "../features/hosts/Deployment";
import type { HostAction } from "../features/hosts/HostActions";
import { HostCloneModal } from "../features/hosts/HostCloneModal";
import type { DDNSFormState } from "../features/hosts/HostDDNSCard";
import { HostDetailHeader } from "../features/hosts/HostDetailHeader";
import { HostImportConfigModal } from "../features/hosts/HostImportConfigModal";
import { HostMaintenanceModal } from "../features/hosts/HostMaintenanceModal";
import { HostOverviewTab } from "../features/hosts/HostOverviewTab";
import { HostRemoveDialog } from "../features/hosts/HostRemoveDialog";
import { HostTuningCard } from "../features/hosts/HostTuningCard";
import type { RoutingDraft } from "../features/hosts/routingModel";
import "../features/hosts/hosts.css";
import "../features/hosts/detail.css";
import { KernelCard } from "../features/kernels/KernelCard";
import type { Inbound, KernelCapabilities } from "../features/kernels/types";
import { LatencyTargetsModal } from "../features/latency/LatencyTargetsModal";
import {
  removeNodeCaches,
  updateNodeCaches,
} from "../features/latency/latencyModel";

const HostNetworkTab = lazy(() =>
  import("../features/hosts/HostNetworkTab").then((m) => ({
    default: m.HostNetworkTab,
  })),
);
const InboundManager = lazy(() =>
  import("../features/kernels/InboundManager").then((m) => ({
    default: m.InboundManager,
  })),
);

const tabs = [
  ["overview", LayoutGrid],
  ["inbounds", Network],
  ["kernels", Boxes],
  ["network", Route],
  ["system", SlidersHorizontal],
] as const;
type DetailTab = (typeof tabs)[number][0];

const legacyTabMap: Record<string, DetailTab> = {
  routing: "network",
  tuning: "system",
};

function tabLink(params: URLSearchParams, tab: DetailTab, hash?: string) {
  const next = new URLSearchParams(params);
  next.set("tab", tab);
  return hash ? { search: next.toString(), hash } : { search: next.toString() };
}

function HostTabs({
  node,
  active,
  inboundCount,
  kernels,
  networkDirty,
  stuck,
}: {
  node: Node;
  active: DetailTab;
  inboundCount: number;
  kernels?: KernelCapabilities[];
  networkDirty: boolean;
  stuck: boolean;
}) {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const { running, installed } = kernelTotals([node]);
  const totalKernels = installed > 0 ? installed : (kernels?.length ?? 0);
  const kernelAlert =
    (installed > 0 && running < installed) || kernelIssues(node).length > 0;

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
        {tabs.map(([tab, Icon]) => {
          const badge =
            tab === "inbounds"
              ? inboundCount
              : tab === "kernels" && totalKernels > 0
                ? `${running}/${totalKernels}`
                : undefined;
          const badgeWarn = tab === "kernels" && kernelAlert;
          const showDot = tab === "network" && networkDirty;
          return (
            <Link
              key={tab}
              id={`detail-tab-${tab}`}
              to={tabLink(params, tab)}
              preventScrollReset
              aria-current={active === tab ? "page" : undefined}
            >
              <Icon size={16} aria-hidden="true" />
              {t(`hostDetail.tabs.${tab}`)}
              {badge != null && (
                <span
                  className={`detailTabBadge${badgeWarn ? " isWarning" : ""}`}
                >
                  {badge}
                </span>
              )}
              {showDot && <span className="detailTabDot" aria-hidden="true" />}
            </Link>
          );
        })}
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
  const location = useLocation();
  const [params, setParams] = useSearchParams();
  const rawTab = params.get("tab") ?? "";
  const active = tabs.find(([key]) => key === rawTab)?.[0];
  const mappedLegacy = legacyTabMap[rawTab];
  const [modal, open] = useState<HostAction | null>(null);
  const linkedDeploy = params.get("action") === "deploy";
  const showDeployment =
    modal === "deploy" || modal === "check" || linkedDeploy;
  const path = `nodes/${id}`;
  const node = useResource<Node>(path, showDeployment ? undefined : 10000);
  const caps = useResource<KernelCapabilities[]>("kernels");
  const settings = useResource<Settings>("settings");
  const list = useResource<Inbound[]>(`${path}/inbounds`);
  const [routingDraftState, setRoutingDraftState] =
    useState<RoutingDraft | null>(null);
  const [ddnsDraftState, setDdnsDraftState] = useState<DDNSFormState | null>(
    null,
  );
  const networkDirty = routingDraftState !== null || ddnsDraftState !== null;
  const summaryRef = useRef<HTMLDivElement>(null);
  const [summaryOut, setSummaryOut] = useState(false);
  const n = node.data;

  useEffect(() => {
    if (!n?.id || !active) return;
    const el = summaryRef.current;
    if (!el || typeof IntersectionObserver === "undefined") return;
    const obs = new IntersectionObserver(
      ([entry]) => setSummaryOut(!entry.isIntersecting),
      { threshold: 0 },
    );
    obs.observe(el);
    return () => obs.disconnect();
  }, [n?.id, active]);

  async function saved(updated: Node) {
    await updateNodeCaches(updated, () => updated);
    void client.invalidateQueries({ queryKey: ["dashboard"] });
    open(
      modal === "reset" && updated.enabled && !updated.pending_action
        ? "deploy"
        : null,
    );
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

  if (!active) {
    return (
      <Navigate
        replace
        to={tabLink(params, mappedLegacy ?? "overview", location.hash)}
      />
    );
  }

  const inboundCount = list.data?.length ?? n?.inbound_count ?? 0;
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
      {node.error && (!n || !showDeployment) ? (
        <ErrorState error={node.error} retry={node.refetch} />
      ) : !n ? (
        <Skeleton />
      ) : (
        <>
          <div ref={summaryRef}>
            <Card className="hostDetailSummary">
              <HostDetailHeader
                node={n}
                caps={caps.data}
                tabTarget={(tab, hash) => tabLink(params, tab, hash)}
                onAction={open}
              />
            </Card>
          </div>
          <HostTabs
            node={n}
            active={active}
            inboundCount={inboundCount}
            kernels={caps.data}
            networkDirty={networkDirty}
            stuck={summaryOut}
          />
          <section
            className="detailWorkspace"
            aria-labelledby={`detail-tab-${active}`}
          >
            {active === "overview" && (
              <HostOverviewTab
                node={n}
                settings={settings.data}
                settingsError={settings.error}
                onRetrySettings={() => void settings.refetch()}
                onConfigureTargets={() => open("targets")}
              />
            )}
            {active === "inbounds" &&
              (list.error ? (
                <ErrorState error={list.error} retry={list.refetch} />
              ) : caps.error ? (
                <ErrorState error={caps.error} retry={caps.refetch} />
              ) : !list.data || !caps.data ? (
                <Skeleton />
              ) : (
                <Suspense fallback={<Skeleton />}>
                  <InboundManager
                    nodeId={id}
                    hosts={[n]}
                    kernels={caps.data}
                    records={list.data}
                  />
                </Suspense>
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
            {active === "network" && (
              <Suspense fallback={<Skeleton />}>
                <HostNetworkTab
                  node={n}
                  routingDraftState={routingDraftState}
                  setRoutingDraftState={setRoutingDraftState}
                  ddnsDraftState={ddnsDraftState}
                  setDdnsDraftState={setDdnsDraftState}
                />
              </Suspense>
            )}
            {active === "system" && <HostTuningCard key={n.id} node={n} />}
          </section>
          {showDeployment && (
            <Deployment
              node={n}
              check={modal === "check"}
              onClose={close}
              onKernels={() => {
                open(null);
                const next = new URLSearchParams(params);
                next.delete("action");
                next.set("tab", "kernels");
                setParams(next, { replace: linkedDeploy });
              }}
            />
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
          {modal === "maintenance" && (
            <HostMaintenanceModal node={n} onClose={close} />
          )}
          {modal === "importConfig" && (
            <HostImportConfigModal node={n} onClose={close} />
          )}
          {modal === "clone" && <HostCloneModal node={n} onClose={close} />}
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
