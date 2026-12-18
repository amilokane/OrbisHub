import { AlertTriangle, ArrowUpRight } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { type Node, useResource } from "../../api";
import { EmptyState, ErrorState } from "../../components/common";
import { SearchBox } from "../../components/common/ManagementTools";
import { Badge, Skeleton } from "../../components/ui";
import { kernelTotals } from "../dashboard/health";
import { KernelCard } from "./KernelCard";
import type { KernelCapabilities } from "./types";

function countHostKernelAlerts(node: Node, types: ReadonlySet<string>) {
  let alerts = 0;
  for (const type of types) {
    const k = node.kernels?.find((item) => item.kernel_type === type);
    const sync = node.sync_results?.[type];
    const installed = Boolean(k?.installed || k?.running);
    const hasErr = Boolean(k?.last_error?.trim() || sync?.error);
    if (hasErr || (installed && node.online && !k?.running)) {
      alerts++;
    }
  }
  return alerts;
}

export function KernelsOverviewTab({ nodes }: { nodes: Node[] }) {
  const { t } = useTranslation();
  const caps = useResource<KernelCapabilities[]>("kernels");
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState("all");
  if (caps.error) return <ErrorState error={caps.error} retry={caps.refetch} />;
  if (!caps.data) return <Skeleton />;
  const kernels = caps.data.filter(
    (cap) => filter === "all" || cap.type === filter,
  );
  const kernelTypes = new Set(kernels.map((cap) => cap.type));
  const query = search.trim().toLowerCase();
  const hosts = nodes.filter((node) =>
    [node.name, node.host, node.os, node.arch, ...(node.tags ?? [])]
      .join(" ")
      .toLowerCase()
      .includes(query),
  );
  const { installed, running } = kernelTotals(hosts, kernelTypes);
  const totalAlerts = hosts.reduce(
    (sum, node) => sum + countHostKernelAlerts(node, kernelTypes),
    0,
  );

  return (
    <section className="kernelOverview" aria-label={t("kernel")}>
      <div className="managementToolbar kernelToolbar">
        <SearchBox
          label={t("kernelOverview.search")}
          value={search}
          onChange={setSearch}
        />
        <fieldset className="segmented" aria-label={t("kernelOverview.filter")}>
          <button
            type="button"
            aria-pressed={filter === "all"}
            onClick={() => setFilter("all")}
          >
            {t("management.all")}
          </button>
          {caps.data.map((cap) => (
            <button
              type="button"
              key={cap.type}
              aria-pressed={filter === cap.type}
              onClick={() => setFilter(cap.type)}
            >
              {cap.name}
            </button>
          ))}
        </fieldset>
        <div
          className="kernelSummaryPills"
          aria-label={t("kernelOverview.stats", {
            hosts: hosts.length,
            installed,
            running,
          })}
        >
          <span className="kernelSummaryPill">
            {t("kernelOverview.hostsCount", { count: hosts.length })}
          </span>
          <span className="kernelSummaryPill">
            {t("kernelOverview.installedCount", { count: installed })}
          </span>
          <span
            className={`kernelSummaryPill${running > 0 ? " isRunning" : ""}`}
          >
            {running > 0 && <b />}
            {t("kernelOverview.runningCount", { count: running })}
          </span>
          {totalAlerts > 0 && (
            <span className="kernelSummaryPill isAlert">
              <AlertTriangle size={11} aria-hidden="true" />
              {t("kernelOverview.alertCount", { count: totalAlerts })}
            </span>
          )}
        </div>
      </div>

      {hosts.length === 0 && (
        <EmptyState title={t("empty")} desc={t("emptyDesc")} />
      )}

      {hosts.map((node) => {
        const hostTotals = kernelTotals([node], kernelTypes);
        const hostAlerts = countHostKernelAlerts(node, kernelTypes);
        const tags = (node.tags ?? []).slice(0, 2);
        const platform = [node.os, node.arch].filter(Boolean).join("/");
        const ratioTone =
          hostAlerts > 0
            ? "warning"
            : hostTotals.running > 0 &&
                hostTotals.running === hostTotals.installed
              ? "success"
              : "";
        return (
          <section key={node.id} className="kernelHost" aria-label={node.name}>
            <header className="kernelHostHead">
              <div className="kernelHostIdentity">
                <Link
                  to={`/hosts/${node.id}?tab=kernels`}
                  className="kernelHostLink"
                >
                  <span
                    className={node.online ? "statusDot isOnline" : "statusDot"}
                    aria-hidden="true"
                  />
                  <strong>{node.name}</strong>
                  <ArrowUpRight size={14} aria-hidden="true" />
                </Link>
                <Badge className={node.online ? "online" : ""}>
                  {t(node.online ? "online" : "offline")}
                </Badge>
                {tags.map((tag) => (
                  <span key={tag} className="kernelHostTag">
                    {tag}
                  </span>
                ))}
              </div>
              <div className="kernelHostMeta">
                {kernels.length > 0 && (
                  <Badge className={ratioTone}>
                    {t("kernelOverview.hostRatio", {
                      running: hostTotals.running,
                      total: kernels.length,
                    })}
                  </Badge>
                )}
                <code className="kernelPlatform">
                  {platform || t("hostsUI.unknown")}
                </code>
              </div>
            </header>
            <div
              className="kernelGrid"
              data-single={kernels.length === 1 || undefined}
            >
              {kernels.map((cap) => (
                <KernelCard key={cap.type} node={node} cap={cap} embedded />
              ))}
            </div>
          </section>
        );
      })}
    </section>
  );
}
