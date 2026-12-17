import { Cable, Globe2, Network } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, Navigate, useSearchParams } from "react-router-dom";
import { type ExternalNode, type Node, type Relay, useResource } from "../api";
import { ErrorState, PageHeader } from "../components/common";
import { Skeleton } from "../components/ui";
import { ExternalNodesTab } from "../features/external/ExternalNodesTab";
import { InboundManager } from "../features/kernels/InboundManager";
import type { Inbound, KernelCapabilities } from "../features/kernels/types";
import { RelaysTab } from "../features/relays/RelaysTab";
import "../features/hosts/hosts.css";

function ManagedTab({ headerActions }: { headerActions: HTMLElement | null }) {
  const hosts = useResource<Node[]>("nodes", 10000);
  const list = useResource<Inbound[]>("inbounds");
  const kernels = useResource<KernelCapabilities[]>("kernels");
  for (const q of [hosts, list, kernels]) {
    if (q.error) return <ErrorState error={q.error} retry={q.refetch} />;
  }
  if (hosts.isPending || list.isPending || kernels.isPending)
    return <Skeleton />;
  return (
    <InboundManager
      hideHeader
      headerActions={headerActions}
      hosts={hosts.data ?? []}
      records={list.data ?? []}
      kernels={kernels.data ?? []}
    />
  );
}

const tabs = [
  ["managed", Network],
  ["external", Globe2],
  ["relays", Cable],
] as const;

export default function InboundsPage() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const [headerActions, setHeaderActions] = useState<HTMLDivElement | null>(
    null,
  );
  const inbounds = useResource<Inbound[]>("inbounds");
  const externalNodes = useResource<ExternalNode[]>("external-nodes");
  const relays = useResource<Relay[]>("relays");
  const counts: Record<(typeof tabs)[number][0], number | undefined> = {
    managed: inbounds.data?.length,
    external: externalNodes.data?.length,
    relays: relays.data?.length,
  };
  const active = tabs.find(([tab]) => tab === params.get("tab"))?.[0];
  function tabLink(tab: (typeof tabs)[number][0]) {
    const next = new URLSearchParams(params);
    next.set("tab", tab);
    next.delete("create");
    return { search: next.toString() };
  }
  if (!active) return <Navigate replace to={tabLink("managed")} />;
  return (
    <>
      <PageHeader title={t("nodes")} desc={t("nodeTabs.description")}>
        <div ref={setHeaderActions} className="row wrap" />
      </PageHeader>
      <nav className="hostTabs nodeTabs" aria-label={t("nodes")}>
        {tabs.map(([tab, Icon]) => (
          <Link
            key={tab}
            to={tabLink(tab)}
            aria-current={active === tab ? "page" : undefined}
          >
            <Icon size={15} aria-hidden="true" />
            {t(`nodeTabs.${tab}`)}
            {counts[tab] !== undefined && (
              <span className="tabCount">{counts[tab]}</span>
            )}
          </Link>
        ))}
      </nav>
      {active === "managed" && <ManagedTab headerActions={headerActions} />}
      {active === "external" && (
        <ExternalNodesTab headerActions={headerActions} />
      )}
      {active === "relays" && <RelaysTab headerActions={headerActions} />}
    </>
  );
}
