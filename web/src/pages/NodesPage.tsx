import { useMutation } from "@tanstack/react-query";
import {
  ArrowDownWideNarrow,
  Boxes,
  Check,
  ChevronDown,
  Layers,
  Plus,
  Server,
  Tag,
  X,
} from "lucide-react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { toast } from "sonner";
import {
  type Node,
  type Settings,
  api,
  bytes,
  client,
  useResource,
} from "../api";
import { NodeForm, type NodeFormAction } from "../components/NodeForm";
import {
  ConfirmDialog,
  EmptyState,
  ErrorState,
  PageHeader,
} from "../components/common";
import {
  ActionMenu,
  type ListView,
  SearchBox,
  ViewSwitch,
  useNarrowViewport,
} from "../components/common/ManagementTools";
import { Button, Skeleton } from "../components/ui";
import { hasConnected, isPendingDeploy } from "../features/dashboard/health";
import { Deployment } from "../features/hosts/Deployment";
import { FleetModal } from "../features/hosts/FleetModal";
import { type HostAction, HostActions } from "../features/hosts/HostActions";
import { HostCard } from "../features/hosts/HostCard";
import { HostCloneModal } from "../features/hosts/HostCloneModal";
import { HostImportConfigModal } from "../features/hosts/HostImportConfigModal";
import { HostMaintenanceModal } from "../features/hosts/HostMaintenanceModal";
import { HostMuteBadge, HostMuteModal } from "../features/hosts/HostMuteModal";
import { HostRemoveDialog } from "../features/hosts/HostRemoveDialog";
import {
  HostBilling,
  HostIdentity,
  HostLoad,
  HostMetadata,
  HostTraffic,
} from "../features/hosts/HostSummary";
import { KernelsOverviewTab } from "../features/kernels/KernelsOverviewTab";
import { LatencyCell } from "../features/latency/LatencyCell";
import { LatencyTargetsModal } from "../features/latency/LatencyTargetsModal";
import {
  removeNodeCaches,
  updateNodeCaches,
} from "../features/latency/latencyModel";
import "../features/hosts/hosts.css";

const storageKey = "orbishub.hosts.view";
const pinnedKey = "orbishub.hosts.pinned";
const hostSorts = [
  "default",
  "rate",
  "traffic",
  "expiry",
  "latency",
  "cpu",
] as const;
type HostSort = (typeof hostSorts)[number];

function avgLatencyMs(node: Node): number {
  if (!node.online || !node.latency?.points?.length) {
    return Number.POSITIVE_INFINITY;
  }
  const ok = node.latency.points.filter((p) => p.ok && p.latency_ms > 0);
  if (!ok.length) return Number.POSITIVE_INFINITY;
  return ok.reduce((sum, p) => sum + p.latency_ms, 0) / ok.length;
}

function compareNodes(a: Node, b: Node, sort: HostSort): number {
  switch (sort) {
    case "rate": {
      if (a.online !== b.online) return a.online ? -1 : 1;
      const diff =
        (b.up_rate ?? 0) +
        (b.down_rate ?? 0) -
        ((a.up_rate ?? 0) + (a.down_rate ?? 0));
      return diff || a.id - b.id;
    }
    case "traffic": {
      const diff = (b.traffic_used ?? 0) - (a.traffic_used ?? 0);
      return diff || a.id - b.id;
    }
    case "expiry": {
      const ta = a.expire_at
        ? Date.parse(a.expire_at)
        : Number.POSITIVE_INFINITY;
      const tb = b.expire_at
        ? Date.parse(b.expire_at)
        : Number.POSITIVE_INFINITY;
      return ta - tb || a.id - b.id;
    }
    case "latency": {
      const diff = avgLatencyMs(a) - avgLatencyMs(b);
      return diff || a.id - b.id;
    }
    case "cpu": {
      if (a.online !== b.online) return a.online ? -1 : 1;
      const diff = (b.cpu_percent ?? 0) - (a.cpu_percent ?? 0);
      return diff || a.id - b.id;
    }
    default:
      return 0;
  }
}

export default function NodesPage() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const q = useResource<Node[]>("nodes", 10000);
  const settings = useResource<Settings>("settings");
  const [params, setParams] = useSearchParams();
  const tab = params.get("tab") === "kernels" ? "kernels" : "hosts";
  const [search, find] = useState("");
  const [status, filter] = useState<
    "all" | "online" | "pending_deploy" | "offline"
  >("all");
  const sort =
    hostSorts.find((value) => value === params.get("sort")) ?? "default";
  const activeTag = params.get("tag")?.trim() ?? "";
  const [localModal, setLocalModal] = useState<{
    action: HostAction | "create" | "fleet";
    id?: number;
  } | null>(null);
  const modal =
    localModal ??
    (params.get("create") === "1"
      ? { action: "create" as const, id: undefined }
      : params.get("fleet") === "1"
        ? { action: "fleet" as const, id: undefined }
        : null);
  function open(next: typeof localModal) {
    setLocalModal(next);
    if (params.has("create") || params.has("fleet")) {
      const updated = new URLSearchParams(params);
      updated.delete("create");
      updated.delete("fleet");
      setParams(updated, { replace: true });
    }
  }
  function updateParam(key: string, value: string) {
    const next = new URLSearchParams(params);
    if (value) next.set(key, value);
    else next.delete(key);
    setParams(next, { replace: true });
  }
  const [view, setView] = useState<ListView>(() =>
    localStorage.getItem(storageKey) === "table" ? "table" : "cards",
  );
  const [pinnedIds] = useState<Set<number>>(() => {
    try {
      const raw = JSON.parse(localStorage.getItem(pinnedKey) || "[]");
      return new Set(
        Array.isArray(raw) ? raw.map(Number).filter(Number.isFinite) : [],
      );
    } catch {
      return new Set();
    }
  });
  const narrow = useNarrowViewport();
  const effectiveView: ListView = narrow ? "cards" : view;
  const chooseView = (next: ListView) => {
    setView(next);
    localStorage.setItem(storageKey, next);
  };
  const hosts = q.data ?? [];
  const targets = settings.data?.latency_targets ?? [];
  const online = hosts.filter((n) => n.online).length;
  const pendingDeploy = hosts.filter(
    (n) => !n.online && isPendingDeploy(n),
  ).length;
  const offline = hosts.filter((n) => !n.online && hasConnected(n)).length;
  const counts = {
    all: hosts.length,
    online,
    pending_deploy: pendingDeploy,
    offline,
  };
  const tagCounts = useMemo(() => {
    const map = new Map<string, number>();
    for (const h of hosts) {
      for (const raw of h.tags ?? []) {
        const tag = raw.trim();
        if (tag) map.set(tag, (map.get(tag) ?? 0) + 1);
      }
    }
    return Array.from(map.entries()).sort(
      (a, b) => b[1] - a[1] || a[0].localeCompare(b[0]),
    );
  }, [hosts]);
  const onAction = (action: HostAction, id: number) => open({ action, id });
  const node = hosts.find((n) => n.id === modal?.id);
  const query = search.trim().toLowerCase();
  const matchesStatus = (n: Node) => {
    if (status === "all") return true;
    if (status === "online") return n.online;
    if (status === "pending_deploy") return !n.online && isPendingDeploy(n);
    return !n.online && hasConnected(n);
  };
  const visible = useMemo(() => {
    const filtered = hosts.filter(
      (n) =>
        (!params.has("node") || String(n.id) === params.get("node")) &&
        (status === "all" ||
          (status === "online"
            ? n.online
            : status === "pending_deploy"
              ? !n.online && isPendingDeploy(n)
              : !n.online && hasConnected(n))) &&
        (!activeTag ||
          (n.tags ?? []).some((tag) => tag.trim() === activeTag)) &&
        [
          n.name,
          n.host,
          n.provider,
          n.country,
          n.city,
          n.datacenter,
          n.plan,
          ...(n.tags ?? []),
        ]
          .join(" ")
          .toLowerCase()
          .includes(query),
    );
    const sorted = [...filtered].sort((a, b) => {
      const pa = pinnedIds.has(a.id) ? 0 : 1;
      const pb = pinnedIds.has(b.id) ? 0 : 1;
      if (pa !== pb) return pa - pb;
      if (sort === "default") return 0;
      return compareNodes(a, b, sort);
    });
    return sorted;
  }, [hosts, params, status, activeTag, query, sort, pinnedIds]);
  const totals = hosts.reduce(
    (sum, n) => ({
      up: sum.up + (n.online ? (n.up_rate ?? 0) : 0),
      down: sum.down + (n.online ? (n.down_rate ?? 0) : 0),
      total: sum.total + (n.upload_used ?? 0) + (n.download_used ?? 0),
    }),
    { up: 0, down: 0, total: 0 },
  );

  async function saved(n: Node, action?: NodeFormAction) {
    await updateNodeCaches(n, () => n, { insertIfMissing: true });
    void client.invalidateQueries({ queryKey: ["dashboard"] });
    const hiddenByFilter =
      (params.has("node") && String(n.id) !== params.get("node")) ||
      !matchesStatus(n) ||
      (!!activeTag &&
        !(n.tags ?? []).some((tag) => tag.trim() === activeTag)) ||
      (!!query &&
        ![
          n.name,
          n.host,
          n.provider,
          n.country,
          n.city,
          n.datacenter,
          n.plan,
          ...(n.tags ?? []),
        ]
          .join(" ")
          .toLowerCase()
          .includes(query));

    if (action === "continue") {
      // Keep create modal open for batch creation
    } else if (
      n.enabled &&
      !n.pending_action &&
      (action === "deploy" || modal?.action === "reset")
    ) {
      open({ action: "deploy", id: n.id });
    } else {
      open(null);
    }
    if (hiddenByFilter && modal?.action === "create") {
      toast.success(t("hostForm.createdHiddenHint"), {
        action: {
          label: t("hostForm.viewHost"),
          onClick: () => navigate(`/hosts/${n.id}`),
        },
      });
    } else {
      toast.success(t("saved"));
    }
  }
  const mutation = useMutation({
    mutationFn: async ({
      action,
      id,
      force,
    }: { action: "reset" | "remove"; id: number; force?: boolean }) => {
      if (action === "reset") {
        const n = await api<Node>(`nodes/${id}/reset-token`, "POST");
        client.removeQueries({ queryKey: [`nodes/${id}/install`] });
        await saved(n);
      } else {
        const result = await api<Node | { status: string }>(
          force ? `nodes/${id}?force=1` : `nodes/${id}`,
          "DELETE",
        );
        if ("pending_action" in result && result.pending_action === "delete") {
          await updateNodeCaches(result, () => result, {
            insertIfMissing: true,
          });
          void client.invalidateQueries({ queryKey: ["dashboard"] });
          open(null);
          toast.info(t("pendingDeleteNotice"));
          return;
        }
        await removeNodeCaches(id);
        void client.invalidateQueries({ queryKey: ["dashboard"] });
        open(null);
        toast.success(t("hostDetail.deleted"));
      }
    },
    onError: (e) => toast.error(e.message),
  });
  return (
    <>
      <PageHeader title={t("hosts")} desc={t("nodesDesc")}>
        {hosts.length > 0 && (
          <Button className="subtle" onClick={() => open({ action: "fleet" })}>
            <Layers size={15} aria-hidden="true" /> {t("fleet.button")}
          </Button>
        )}
        <Button className="primary" onClick={() => open({ action: "create" })}>
          <Plus size={15} aria-hidden="true" /> {t("create")}
        </Button>
      </PageHeader>
      <nav className="hostTabs" aria-label={t("hostViews.tabs")}>
        {(["hosts", "kernels"] as const).map((kind) => {
          const next = new URLSearchParams(params);
          if (kind === "hosts") next.delete("tab");
          else next.set("tab", "kernels");
          const Icon = kind === "hosts" ? Server : Boxes;
          return (
            <Link
              key={kind}
              aria-current={tab === kind ? "page" : undefined}
              to={{ search: next.toString() }}
            >
              <Icon size={15} aria-hidden="true" /> {t(`hostViews.${kind}`)}
            </Link>
          );
        })}
      </nav>
      {tab === "hosts" && (
        <>
          <div className="managementToolbar hostToolbar">
            <SearchBox
              label={t("hostsUI.search")}
              value={search}
              onChange={find}
            />
            <div className="toolbarGroup hostToolbarControls">
              <ActionMenu
                aria-label={t("hostsUI.sortLabel")}
                trigger={
                  <>
                    <ArrowDownWideNarrow size={15} />
                    {t(`hostsUI.sort.${sort}`)}
                    <ChevronDown size={12} />
                  </>
                }
                groups={[
                  hostSorts.map((value) => ({
                    id: value,
                    label: t(`hostsUI.sort.${value}`),
                    icon: sort === value ? <Check size={14} /> : undefined,
                    onSelect: () =>
                      updateParam("sort", value === "default" ? "" : value),
                  })),
                ]}
              />
              {!narrow && (
                <ViewSwitch value={view} onChange={chooseView} cardsFirst />
              )}
            </div>
          </div>
          <div className="hostFilters">
            <fieldset
              className="hostPills"
              aria-label={t("hostsUI.statusFilter")}
            >
              {(["all", "online", "pending_deploy", "offline"] as const).map(
                (value) => (
                  <button
                    type="button"
                    key={value}
                    onClick={() => filter(value)}
                    aria-pressed={value === status}
                  >
                    {(value === "online" || value === "offline") && (
                      <span
                        className={
                          value === "online"
                            ? "statusDot isOnline"
                            : "statusDot"
                        }
                      />
                    )}
                    {value === "all"
                      ? t("hostsUI.all")
                      : value === "pending_deploy"
                        ? t("hostLifecycle.pending_deploy")
                        : t(value)}
                    <span className="pillCount">{counts[value]}</span>
                  </button>
                ),
              )}
              {params.has("node") && (
                <button
                  type="button"
                  aria-label={t("hostsUI.clearHostFilter")}
                  onClick={() => updateParam("node", "")}
                >
                  {t("charts.hostId", { id: params.get("node") })}
                  <X size={12} aria-hidden="true" />
                </button>
              )}
            </fieldset>
            <small className="hostTelemetry tabular-nums">
              {t("hostViews.summary", {
                up: bytes(totals.up),
                down: bytes(totals.down),
                total: bytes(totals.total),
              })}
            </small>
          </div>
          {tagCounts.length > 0 && (
            <fieldset
              className="hostPills hostTagFilters"
              aria-label={t("hostsUI.tagFilter")}
            >
              <span className="hostTagFilterIcon" aria-hidden="true">
                <Tag size={13} />
              </span>
              {tagCounts.map(([tag, count]) => (
                <button
                  type="button"
                  key={tag}
                  aria-pressed={activeTag === tag}
                  onClick={() =>
                    updateParam("tag", activeTag === tag ? "" : tag)
                  }
                >
                  <span>{tag}</span>
                  <span className="pillCount">{count}</span>
                </button>
              ))}
              {activeTag && (
                <button
                  type="button"
                  className="hostTagClear"
                  aria-label={t("hostsUI.clearTagFilter")}
                  onClick={() => updateParam("tag", "")}
                >
                  <X size={12} aria-hidden="true" />
                  {t("usersUI.clear")}
                </button>
              )}
            </fieldset>
          )}
        </>
      )}
      {q.error ? (
        <ErrorState error={q.error} retry={q.refetch} />
      ) : tab === "hosts" && settings.error && !settings.data ? (
        <ErrorState error={settings.error} retry={settings.refetch} />
      ) : q.isPending || (tab === "hosts" && settings.isPending) ? (
        <Skeleton />
      ) : tab === "kernels" ? (
        <KernelsOverviewTab nodes={hosts} />
      ) : !visible.length ? (
        <EmptyState title={t("empty")} desc={t("emptyDesc")}>
          {hosts.length > 0 && (
            <Button
              onClick={() => {
                find("");
                filter("all");
                const next = new URLSearchParams(params);
                next.delete("node");
                next.delete("tag");
                setParams(next);
              }}
            >
              {t("usersUI.clear")}
            </Button>
          )}
        </EmptyState>
      ) : effectiveView === "cards" ? (
        <div className="managementGrid hostGrid">
          {visible.map((n) => (
            <HostCard
              key={n.id}
              node={n}
              targets={targets}
              onAction={onAction}
            />
          ))}
        </div>
      ) : (
        <div className="managementTableWrap">
          <table aria-label={t("hosts")} className="managementTable hostTable">
            <thead>
              <tr>
                {(
                  [
                    "host",
                    "hostViews.load",
                    "hostsUI.traffic",
                    "hostsUI.rate",
                    "hostsUI.billing",
                    "hostViews.latency",
                    "hostsUI.actions",
                  ] as const
                ).map((key) => (
                  <th key={key} scope="col">
                    {t(key)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {visible.map((n) => (
                <tr key={n.id}>
                  <td>
                    <div className="hostTableIdentity">
                      <HostIdentity node={n}>
                        <HostMuteBadge
                          node={n}
                          onClick={() => onAction("mute", n.id)}
                        />
                      </HostIdentity>
                      <HostMetadata node={n} />
                    </div>
                  </td>
                  <td>
                    <HostLoad node={n} />
                  </td>
                  <td>
                    <HostTraffic node={n} />
                  </td>
                  <td className="hostTableRates">
                    {n.online
                      ? t("hostViews.rates", {
                          up: bytes(n.up_rate ?? 0),
                          down: bytes(n.down_rate ?? 0),
                        })
                      : t("offline")}
                  </td>
                  <td>
                    <HostBilling node={n} />
                  </td>
                  <td>
                    <LatencyCell node={n} targets={targets} />
                  </td>
                  <td>
                    <HostActions node={n} onAction={onAction} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {modal?.action === "fleet" && (
        <FleetModal hosts={hosts} onClose={() => open(null)} />
      )}
      {modal?.action === "targets" && node && (
        <LatencyTargetsModal
          node={node}
          targets={targets}
          onClose={() => open(null)}
        />
      )}
      {modal?.action === "maintenance" && node && (
        <HostMaintenanceModal node={node} onClose={() => open(null)} />
      )}
      {modal?.action === "mute" && node && (
        <HostMuteModal node={node} onClose={() => open(null)} />
      )}
      {modal?.action === "importConfig" && node && (
        <HostImportConfigModal node={node} onClose={() => open(null)} />
      )}
      {modal?.action === "clone" && node && (
        <HostCloneModal node={node} onClose={() => open(null)} />
      )}
      {(modal?.action === "create" || (modal?.action === "edit" && node)) && (
        <NodeForm node={node} done={saved} onCancel={() => open(null)} />
      )}
      {(modal?.action === "deploy" || modal?.action === "check") && node && (
        <Deployment
          key={node.id}
          node={node}
          check={modal.action === "check"}
          onClose={() => open(null)}
          onKernels={() => navigate(`/hosts/${node.id}?tab=kernels`)}
        />
      )}
      {modal?.action === "reset" && node && (
        <ConfirmDialog
          variant="danger"
          title={t("reset")}
          confirmLabel={t("reset")}
          message={t("resetDesc")}
          busy={mutation.isPending}
          onClose={() => open(null)}
          onConfirm={() => mutation.mutate({ action: "reset", id: node.id })}
        >
          <strong>{node.name}</strong>
        </ConfirmDialog>
      )}
      {modal?.action === "remove" && node && (
        <HostRemoveDialog
          key={`${node.id}-${node.pending_action ?? ""}`}
          node={node}
          busy={mutation.isPending}
          onClose={() => open(null)}
          onConfirm={(force) =>
            mutation.mutate({ action: "remove", id: node.id, force })
          }
        />
      )}
    </>
  );
}
