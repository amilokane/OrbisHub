import { useMutation } from "@tanstack/react-query";
import { Layers, Plus, X } from "lucide-react";
import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { Link, useSearchParams } from "react-router-dom";
import { toast } from "sonner";
import { ApiError, type Node, api } from "../../api";
import {
  ConfirmDialog,
  CopyButton,
  EmptyState,
  PageHeader,
} from "../../components/common";
import {
  type ListView,
  SearchBox,
  ViewSwitch,
  useNarrowViewport,
} from "../../components/common/ManagementTools";
import { QRCodeSvg } from "../../components/common/QRCodeSvg";
import { Badge, Button, Dialog, Input, Select } from "../../components/ui";
import { BlueprintModal } from "./BlueprintModal";
import { InboundForm } from "./InboundForm";
import { InboundRow } from "./InboundRow";
import { invalidateInbounds } from "./invalidateInbounds";
import { stackLabel } from "./stackLabels";
import {
  type Inbound,
  type InboundConfig,
  type KernelCapabilities,
  readConfig,
} from "./types";
import "./kernels.css";

function listenNetworks(item: Inbound, kernels: KernelCapabilities[]) {
  const networks = kernels
    .find((kernel) => kernel.type === item.kernel_type)
    ?.protocols.find((p) => p.protocol === item.protocol)?.networks;
  // Match PortNetworks: Shadowsocks can reserve just one of TCP and UDP.
  if (item.protocol === "shadowsocks" || !networks?.length) {
    try {
      const { transport } = readConfig(item.config_json);
      if (transport === "tcp" || transport === "udp") return [transport];
    } catch {
      // Still show the port if the saved configuration is unreadable.
    }
  }
  return networks?.length ? networks : [""];
}

type Modal =
  | { action: "newInbound" }
  | { action: "blueprint" }
  | { action: "editInbound"; item: Inbound; initial: InboundConfig }
  | { action: "deleteInbound"; item: Inbound }
  | {
      action: "management.share";
      id: number;
      name: string;
      protocol: string;
      uri?: string;
    };

export function InboundManager({
  hosts,
  nodeId,
  kernels,
  records,
  hideHeader = false,
  headerActions,
}: {
  hosts: Node[];
  nodeId?: number;
  kernels: KernelCapabilities[];
  records: Inbound[];
  hideHeader?: boolean;
  headerActions?: HTMLElement | null;
}) {
  const { t } = useTranslation();
  const [params, setParams] = useSearchParams();
  const owner =
    nodeId ?? hosts.find((h) => String(h.id) === params.get("host"))?.id;
  const [kernel, setKernel] = useState("");
  const [protocol, setProtocol] = useState("");
  const [search, setSearch] = useState("");
  const [view, setView] = useState<ListView>(() =>
    localStorage.getItem("orbishub.inbounds.view") === "table"
      ? "table"
      : "cards",
  );
  const narrow = useNarrowViewport();
  const effectiveView: ListView = narrow ? "cards" : view;
  const [modal, open] = useState<Modal | null>(null);
  const hostDetail = nodeId !== undefined;
  useEffect(() => {
    if (
      !hostDetail &&
      params.get("create") === "1" &&
      hosts.length > 0 &&
      kernels.length > 0
    ) {
      open({ action: "newInbound" });
      const next = new URLSearchParams(params);
      next.delete("create");
      setParams(next, { replace: true });
    }
  }, [hostDetail, params, setParams, hosts.length, kernels.length]);
  const hideFilters = hostDetail && records.length < 6;
  const showSearch = !hostDetail || records.length > 3 || search !== "";
  const occupied = new Set<string>();
  if (hideFilters) {
    for (const item of records) {
      if (!item.enabled || item.node_id !== nodeId) continue;
      for (const network of listenNetworks(item, kernels)) {
        const suffix = network ? `/${network.toUpperCase()}` : "";
        occupied.add(`:${item.port}${suffix}`);
      }
    }
  }
  useEffect(() => {
    if (hideFilters) {
      setKernel("");
      setProtocol("");
    }
  }, [hideFilters]);
  const effectiveKernel = hideFilters ? "" : kernel;
  const effectiveProtocol = hideFilters ? "" : protocol;
  const byId = new Map(hosts.map((h) => [h.id, h]));
  const counts = new Map<number, number>();
  for (const i of records)
    counts.set(i.node_id, (counts.get(i.node_id) ?? 0) + 1);
  const query = search.trim().toLowerCase();
  const items = records.filter(
    (i) =>
      (!effectiveKernel || i.kernel_type === effectiveKernel) &&
      (!owner || i.node_id === owner) &&
      (!effectiveProtocol || i.protocol === effectiveProtocol) &&
      [i.name, hostDetail ? "" : byId.get(i.node_id)?.name, i.port, i.protocol]
        .join(" ")
        .toLowerCase()
        .includes(query),
  );
  const protocols = Array.from(
    new Set([
      ...kernels.flatMap((k) => k.protocols.map((p) => p.protocol)),
      ...records.map((i) => i.protocol),
    ]),
  );
  const dismiss = () => open(null);
  const saved = () => {
    dismiss();
    toast.success(t("saved"));
  };
  const remove = useMutation({
    mutationFn: (item: Inbound) => api(`inbounds/${item.id}`, "DELETE"),
    onSuccess: (_, item) => {
      invalidateInbounds(item.node_id);
      dismiss();
      toast.success(t("deleted"));
    },
    onError: (err) =>
      toast.error(t("management.changeError", { reason: err.message })),
  });
  const share = useMutation({
    mutationFn: (id: number) =>
      api<{ uri: string; name: string; protocol: string }>(
        `inbounds/${id}/uri`,
      ),
    onSuccess: ({ uri, name, protocol }, id) =>
      open((current) =>
        current?.action === "management.share" && current.id === id
          ? { ...current, uri, name, protocol }
          : current,
      ),
    onError: (err, id) => {
      open((current) =>
        current?.action === "management.share" && current.id === id
          ? null
          : current,
      );
      toast.error(
        err instanceof ApiError &&
          err.status === 400 &&
          err.message.startsWith("no sharing credentials")
          ? t("management.noCredentials")
          : t("management.shareError", { reason: err.message }),
      );
    },
  });

  function selectHost(id?: number) {
    const next = new URLSearchParams(params);
    if (id) next.set("host", String(id));
    else next.delete("host");
    setParams(next);
  }

  const rows = items.map((item) => (
    <InboundRow
      key={item.id}
      item={item}
      host={byId.get(item.node_id)}
      kernel={kernels.find((k) => k.type === item.kernel_type)}
      hostDetail={hostDetail}
      view={effectiveView}
      sharing={share.isPending}
      onShare={() => {
        open({
          action: "management.share",
          id: item.id,
          name: item.name,
          protocol: item.protocol,
        });
        share.mutate(item.id);
      }}
      onDelete={() => open({ action: "deleteInbound", item })}
      onEdit={(initial) => open({ action: "editInbound", item, initial })}
    />
  ));

  const primaryButtons = (
    <>
      <Button
        className="subtle"
        disabled={!hosts.length || !kernels.length}
        onClick={() => open({ action: "blueprint" })}
      >
        <Layers size={15} />
        {t("blueprints.button")}
      </Button>
      <Button
        className="primary"
        disabled={!hosts.length || !kernels.length}
        onClick={() => open({ action: "newInbound" })}
      >
        <Plus size={15} />
        {t("newInbound")}
      </Button>
    </>
  );

  const hasActiveFilter = Boolean(
    search.trim() ||
      effectiveKernel ||
      effectiveProtocol ||
      (!hostDetail && owner),
  );
  const clearFilters = () => {
    setSearch("");
    setKernel("");
    setProtocol("");
    if (!hostDetail) selectHost();
  };

  return (
    <>
      {headerActions && createPortal(primaryButtons, headerActions)}
      {!hostDetail && (
        <>
          {!hideHeader && (
            <PageHeader title={t("nodes")} desc={t("inboundsDesc")} />
          )}
          {!hosts.length && <Link to="/hosts">{t("createHostFirst")}</Link>}
        </>
      )}
      <div
        className={`managementToolbar${hideFilters ? " hostInboundToolbar" : " inboundFilterToolbar"}`}
      >
        {!hostDetail && hosts.length > 0 && (
          <fieldset
            className="hostPills inboundHostPills"
            aria-label={t("ownerHost")}
          >
            {[
              {
                id: undefined,
                name: t("management.all"),
                count: records.length,
              },
              ...hosts.map((h) => ({
                id: h.id,
                name: h.name,
                count: counts.get(h.id) ?? 0,
              })),
            ].map((h) => (
              <button
                type="button"
                key={h.id ?? "all"}
                aria-pressed={owner === h.id}
                onClick={() => selectHost(h.id)}
              >
                <span>{h.name}</span>
                <span className="pillCount">{h.count}</span>
              </button>
            ))}
          </fieldset>
        )}
        {hideFilters && (
          <div className="hostInboundPorts">
            <span>{t("hostDetail.occupiedPorts", "Ports in use")}</span>
            {occupied.size
              ? Array.from(occupied, (port) => <code key={port}>{port}</code>)
              : "—"}
          </div>
        )}
        <div className="toolbarGroup inboundToolbarRight">
          {showSearch && (
            <SearchBox
              label={t(
                hostDetail ? "hostDetail.inboundSearch" : "inboundSearch",
              )}
              value={search}
              onChange={setSearch}
            />
          )}
          {!hideFilters && (
            <>
              <Select
                aria-label={t("kernel")}
                value={kernel}
                onChange={(e) => setKernel(e.target.value)}
              >
                <option value="">{t("allKernels")}</option>
                {kernels.map((k) => (
                  <option key={k.type} value={k.type}>
                    {stackLabel(k.type, t)}
                  </option>
                ))}
              </Select>
              <Select
                aria-label={t("protocol")}
                value={protocol}
                onChange={(e) => setProtocol(e.target.value)}
              >
                <option value="">{t("allProtocols")}</option>
                {protocols.map((p) => (
                  <option key={p} value={p}>
                    {stackLabel(p, t)}
                  </option>
                ))}
              </Select>
            </>
          )}
          {hasActiveFilter && (
            <Button className="ghost sm" onClick={clearFilters}>
              <X size={13} aria-hidden="true" />
              {t("usersUI.clear")}
            </Button>
          )}
          {!narrow && (
            <ViewSwitch
              value={view}
              onChange={(next) => {
                setView(next);
                localStorage.setItem("orbishub.inbounds.view", next);
              }}
            />
          )}
          {!headerActions && primaryButtons}
        </div>
      </div>
      {!items.length ? (
        <EmptyState
          title={t("noInbounds")}
          desc={t(records.length ? "portalUI.noMatchesHint" : "inboundsDesc")}
        >
          {records.length ? (
            <Button
              onClick={() => {
                setSearch("");
                setKernel("");
                setProtocol("");
                if (!hostDetail) selectHost();
              }}
            >
              {t("usersUI.clear")}
            </Button>
          ) : (
            hosts.length > 0 && (
              <Button
                className="primary"
                disabled={!kernels.length}
                onClick={() => open({ action: "newInbound" })}
              >
                <Plus size={15} />
                {t("newInbound")}
              </Button>
            )
          )}
        </EmptyState>
      ) : effectiveView === "cards" ? (
        <div className="managementGrid">{rows}</div>
      ) : (
        <div className="managementTableWrap">
          <table
            className={`managementTable inboundTable${hostDetail ? " hostInboundTable" : ""}`}
            aria-label={t("nodes")}
          >
            <thead>
              <tr>
                <th scope="col">{t("management.endpoint")}</th>
                <th scope="col">{t("management.stack")}</th>
                <th scope="col">{t("port")}</th>
                {!hostDetail && <th scope="col">{t("ownerHost")}</th>}
                <th scope="col">{t("management.actions")}</th>
              </tr>
            </thead>
            <tbody>{rows}</tbody>
          </table>
        </div>
      )}
      {modal?.action === "deleteInbound" && (
        <ConfirmDialog
          variant="danger"
          title={t("deleteInbound")}
          confirmLabel={t("deleteInbound")}
          message={t("confirmInbound", { name: modal.item.name })}
          busy={remove.isPending}
          onClose={dismiss}
          onConfirm={() => remove.mutate(modal.item)}
        />
      )}
      {modal?.action === "blueprint" && (
        <BlueprintModal hosts={hosts} defaultNodeId={owner} onClose={dismiss} />
      )}
      {modal &&
        modal.action !== "deleteInbound" &&
        modal.action !== "blueprint" && (
          <Dialog
            variant="modal"
            size={modal.action === "management.share" ? "md" : "lg"}
            title={t(modal.action)}
            onClose={dismiss}
          >
            {modal.action === "management.share" ? (
              <div className="stack inboundShare">
                <div className="row wrap">
                  <strong>{modal.name}</strong>
                  <Badge>{stackLabel(modal.protocol, t)}</Badge>
                </div>
                {modal.uri ? (
                  <>
                    <QRCodeSvg value={modal.uri} />
                    <Input
                      readOnly
                      value={modal.uri}
                      aria-label={t("uri")}
                      onFocus={(e) => e.target.select()}
                    />
                    <CopyButton
                      value={modal.uri}
                      label={t("management.copyUri")}
                    />
                  </>
                ) : (
                  <output>{t("loading")}</output>
                )}
              </div>
            ) : (
              <InboundForm
                nodes={hosts}
                nodeId={nodeId}
                initialNodeId={owner}
                caps={kernels}
                preferred={kernel}
                initial={modal.action === "editInbound" ? modal.initial : {}}
                item={modal.action === "editInbound" ? modal.item : undefined}
                onNavigate={dismiss}
                onCancel={dismiss}
                done={saved}
              />
            )}
          </Dialog>
        )}
    </>
  );
}
