import { useMutation } from "@tanstack/react-query";
import { Activity, ArrowRight, Pencil, Plus, Trash2 } from "lucide-react";
import { useState } from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type ExternalNode,
  type Node,
  type Relay,
  type RelayProbeResult,
  api,
  client,
  useResource,
} from "../../api";
import { ConfirmDialog, ErrorState } from "../../components/common";
import { SearchBox } from "../../components/common/ManagementTools";
import {
  Badge,
  Button,
  Card,
  Select,
  Skeleton,
  Switch,
} from "../../components/ui";
import { stackLabel } from "../kernels/stackLabels";
import type { Inbound, KernelCapabilities } from "../kernels/types";
import { RelayFormModal } from "./RelayFormModal";
import "./relays.css";

function Hop({
  item,
  host,
  side,
}: {
  item?: Inbound | ExternalNode;
  host?: Node;
  side: "entryHop" | "exitHop";
}) {
  const { t } = useTranslation();
  const hostLabel =
    item && "raw_uri" in item
      ? t("relayUI.externalHost")
      : (host?.name ?? t("relayUI.unknownHost"));
  return (
    <div className="relayHop">
      <small>
        {t("relayUI.hopHost", { hop: t(`relayUI.${side}`), host: hostLabel })}
      </small>
      <div className="row wrap">
        <strong>{item?.name ?? t("relayUI.unknown")}</strong>
        {item && (
          <span className="fingerprint">
            {t("relayUI.portProtocol", {
              protocol: stackLabel(item.protocol, t),
              port: ("share_port" in item && item.share_port) || item.port,
            })}
          </span>
        )}
      </div>
      {((item && !item.enabled) ||
        (host && (!host.enabled || !host.online))) && (
        <div className="row wrap">
          {item && !item.enabled && <Badge>{t("relayUI.nodeDisabled")}</Badge>}
          {host && !host.enabled && <Badge>{t("relayUI.hostDisabled")}</Badge>}
          {host && !host.online && <Badge>{t("relayUI.offline")}</Badge>}
        </div>
      )}
    </div>
  );
}

type Modal = { type: "form"; relay?: Relay } | { type: "delete"; relay: Relay };

async function refreshRelays() {
  await Promise.all([
    client.invalidateQueries({ queryKey: ["relays"] }),
    client.invalidateQueries({ queryKey: ["inbounds"] }),
    client.invalidateQueries({ queryKey: ["users"] }),
    client.invalidateQueries({ queryKey: ["policy-groups"] }),
    client.invalidateQueries({ queryKey: ["nodes"] }),
  ]);
}

export function RelaysTab({
  headerActions,
}: { headerActions?: HTMLElement | null } = {}) {
  const { t } = useTranslation();
  const [search, setSearch] = useState("");
  const [mode, setMode] = useState("");
  const [modal, open] = useState<Modal | null>(null);
  const [probeMap, setProbeMap] = useState<Record<number, RelayProbeResult>>(
    {},
  );
  const relays = useResource<Relay[]>("relays", 15000);
  const hosts = useResource<Node[]>("nodes", 10000);
  const inbounds = useResource<Inbound[]>("inbounds");
  const external = useResource<ExternalNode[]>("external-nodes");
  const kernels = useResource<KernelCapabilities[]>("kernels");
  const probe = useMutation({
    mutationFn: (id: number) =>
      api<RelayProbeResult>(`relays/${id}/probe`, "POST"),
    onSuccess: (res) => {
      setProbeMap((cur) => ({ ...cur, [res.relay_id]: res }));
      if (res.ok) {
        toast.success(
          t("relayUI.probeOk", {
            ms: res.latency_ms,
            loss: Math.round(res.loss_pct),
          }),
        );
      } else {
        toast.error(res.error || t("relayUI.probeFailed"));
      }
    },
    onError: (err) => toast.error(err.message),
  });
  const toggle = useMutation({
    mutationFn: (relay: Relay) =>
      api<Relay>(`relays/${relay.id}`, "PUT", { enabled: !relay.enabled }),
    onSuccess: (updated) => {
      client.setQueryData<Relay[]>(["relays"], (list) =>
        list?.map((r) => (r.id === updated.id ? updated : r)),
      );
      return refreshRelays();
    },
    onError: (err) =>
      toast.error(t("relayUI.changeError", { reason: err.message })),
  });
  const remove = useMutation({
    mutationFn: (relay: Relay) => api(`relays/${relay.id}`, "DELETE"),
    onSuccess: async (_, removed) => {
      open((current) =>
        current?.type === "delete" && current.relay.id === removed.id
          ? null
          : current,
      );
      await refreshRelays();
      toast.success(t("deleted"));
    },
    onError: (err) =>
      toast.error(t("relayUI.changeError", { reason: err.message })),
  });
  const resources = [relays, hosts, inbounds, external, kernels];
  for (const query of resources) {
    if (query.error)
      return <ErrorState error={query.error} retry={query.refetch} />;
  }
  if (resources.some((q) => q.isPending)) return <Skeleton />;
  const records = relays.data ?? [];
  const hostsById = new Map(hosts.data?.map((h) => [h.id, h]));
  const inboundsById = new Map(inbounds.data?.map((i) => [i.id, i]));
  const externalById = new Map(external.data?.map((n) => [n.id, n]));
  const query = search.trim().toLowerCase();
  const routes = records
    .filter((relay) => !mode || relay.mode === mode)
    .map((relay) => {
      const entry = inboundsById.get(relay.entry_inbound_id);
      const exit =
        relay.exit_type === "external"
          ? externalById.get(relay.exit_external_id ?? 0)
          : inboundsById.get(relay.exit_inbound_id ?? 0);
      const entryHost = entry && hostsById.get(entry.node_id);
      const exitHost =
        exit && "node_id" in exit ? hostsById.get(exit.node_id) : undefined;
      return { relay, entry, exit, entryHost, exitHost };
    })
    .filter(({ relay, entry, exit, entryHost, exitHost }) =>
      [
        relay.name,
        relay.remark,
        ...(relay.tags ?? []),
        entry?.name,
        exit?.name,
        entryHost?.name,
        exitHost?.name,
        entry?.protocol,
        exit?.protocol,
      ]
        .join(" ")
        .toLowerCase()
        .includes(query),
    );

  const createButton = (
    <Button className="primary" onClick={() => open({ type: "form" })}>
      <Plus size={15} />
      {t("relayUI.create")}
    </Button>
  );

  return (
    <>
      {headerActions && createPortal(createButton, headerActions)}
      <div className="managementToolbar">
        <SearchBox
          label={t("relayUI.search")}
          value={search}
          onChange={setSearch}
        />
        <div className="toolbarGroup">
          <Select
            aria-label={t("relayUI.mode")}
            value={mode}
            onChange={(e) => setMode(e.target.value)}
          >
            <option value="">{t("management.all")}</option>
            {(["client_chain", "server_detour", "port_forward"] as const).map(
              (type) => (
                <option key={type} value={type}>
                  {t(`relayUI.${type}`)}
                </option>
              ),
            )}
          </Select>
          {!headerActions && createButton}
        </div>
      </div>
      {!routes.length && (
        <Card className="empty">
          {t(records.length ? "relayUI.noMatch" : "relayUI.empty")}
          {records.length > 0 && (
            <Button
              onClick={() => {
                setSearch("");
                setMode("");
              }}
            >
              {t("usersUI.clear")}
            </Button>
          )}
        </Card>
      )}
      <div className="stack">
        {routes.map(({ relay, entry, exit, entryHost, exitHost }) => (
          <Card key={relay.id} className="relayCard">
            <div className="row spread">
              <div className="row wrap">
                <h2>{relay.name}</h2>
                <Badge>
                  {t(
                    relay.mode === "client_chain"
                      ? "relayUI.client_chain"
                      : relay.mode === "port_forward"
                        ? "relayUI.port_forward"
                        : "relayUI.shortServer",
                  )}
                </Badge>
                {relay.mode === "port_forward" && relay.listen_port ? (
                  <Badge className="info">:{relay.listen_port}</Badge>
                ) : null}
                {(relay.backup_exits?.length ?? 0) > 0 && (
                  <Badge className="info">
                    {t("relayUI.backupBadge", {
                      count: relay.backup_exits?.length ?? 0,
                    })}
                  </Badge>
                )}
                {relay.forward_status && (
                  <Badge
                    className={
                      relay.forward_status === "unavailable" ? "danger" : "info"
                    }
                  >
                    {t(`relayUI.forward.${relay.forward_status}`)}
                  </Badge>
                )}
                {relay.skipped_incompatible && (
                  <Badge className="warning">
                    {t("relayUI.forward.incompatible")}
                  </Badge>
                )}
                {probeMap[relay.id] && (
                  <Badge
                    className={probeMap[relay.id].ok ? "success" : "danger"}
                  >
                    {probeMap[relay.id].ok
                      ? `${probeMap[relay.id].latency_ms} ms · ${Math.round(probeMap[relay.id].loss_pct)}%`
                      : probeMap[relay.id].error || t("relayUI.probeFailed")}
                  </Badge>
                )}
              </div>
              <Switch
                aria-label={t("relayUI.enable", { name: relay.name })}
                checked={relay.enabled}
                disabled={toggle.isPending}
                onChange={() => toggle.mutate(relay)}
              />
            </div>
            <div className="relayPath">
              <Hop side="entryHop" item={entry} host={entryHost} />
              <ArrowRight size={16} aria-hidden="true" />
              <Hop side="exitHop" item={exit} host={exitHost} />
            </div>
            <div className="relayFooter">
              <div className="relayMeta">
                {!!relay.tags?.length && (
                  <div className="row wrap">
                    {relay.tags.map((tag) => (
                      <Badge key={tag}>{tag}</Badge>
                    ))}
                  </div>
                )}
                {relay.remark && <p>{relay.remark}</p>}
              </div>
              <div className="compactActions">
                <Button
                  className="subtle"
                  disabled={
                    !entryHost?.online ||
                    (probe.isPending && probe.variables === relay.id)
                  }
                  onClick={() => probe.mutate(relay.id)}
                >
                  <Activity size={13} />
                  {t("relayUI.probe")}
                </Button>
                <Button onClick={() => open({ type: "form", relay })}>
                  <Pencil size={13} />
                  {t("relayUI.edit")}
                </Button>
                <Button
                  className="danger"
                  onClick={() => open({ type: "delete", relay })}
                >
                  <Trash2 size={13} />
                  {t("delete")}
                </Button>
              </div>
            </div>
          </Card>
        ))}
      </div>
      {modal?.type === "form" && (
        <RelayFormModal
          relay={modal.relay}
          relays={records}
          hosts={hosts.data ?? []}
          inbounds={inbounds.data ?? []}
          external={external.data ?? []}
          kernels={kernels.data ?? []}
          onClose={() => open(null)}
          onSaved={() => {
            open((current) => (current === modal ? null : current));
            void refreshRelays();
            toast.success(t("saved"));
          }}
        />
      )}
      {modal?.type === "delete" && (
        <ConfirmDialog
          variant="danger"
          title={t("relayUI.delete")}
          confirmLabel={t("delete")}
          onClose={() => open(null)}
          message={t("relayUI.deleteConfirm", { name: modal.relay.name })}
          onConfirm={() => remove.mutate(modal.relay)}
          busy={remove.isPending}
        />
      )}
    </>
  );
}
