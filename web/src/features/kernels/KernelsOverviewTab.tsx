import { ArrowUpRight } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { type Node, useResource } from "../../api";
import { EmptyState, ErrorState } from "../../components/common";
import { SearchBox } from "../../components/common/ManagementTools";
import { Skeleton } from "../../components/ui";
import { KernelCard } from "./KernelCard";
import type { KernelCapabilities } from "./types";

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
  const query = search.trim().toLowerCase();
  const hosts = nodes.filter((node) =>
    [node.name, node.host, node.os, node.arch, ...(node.tags ?? [])]
      .join(" ")
      .toLowerCase()
      .includes(query),
  );
  let installed = 0;
  let running = 0;
  for (const node of hosts) {
    for (const state of node.kernels ?? []) {
      if (!kernels.some((cap) => cap.type === state.kernel_type)) continue;
      if (state.installed) installed++;
      if (node.online && state.running) running++;
    }
  }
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
        <small className="kernelCounts">
          {t("kernelOverview.stats", {
            hosts: hosts.length,
            installed,
            running,
          })}
        </small>
      </div>
      {hosts.length === 0 && (
        <EmptyState title={t("empty")} desc={t("emptyDesc")} />
      )}
      {hosts.map((node) => (
        <section key={node.id} className="kernelHost" aria-label={node.name}>
          <header className="kernelHostHead">
            <Link to={`/hosts/${node.id}`} className="kernelHostLink">
              <span
                className={node.online ? "statusDot isOnline" : "statusDot"}
                aria-hidden="true"
              />
              <strong>{node.name}</strong>
              <ArrowUpRight size={15} aria-hidden="true" />
            </Link>
            <small>{t(node.online ? "online" : "offline")}</small>
            <small className="kernelPlatform">
              {[node.os, node.arch].filter(Boolean).join("/") ||
                t("hostsUI.unknown")}
            </small>
          </header>
          <div className="kernelGrid">
            {kernels.map((cap) => (
              <KernelCard key={cap.type} node={node} cap={cap} embedded />
            ))}
          </div>
        </section>
      ))}
    </section>
  );
}
