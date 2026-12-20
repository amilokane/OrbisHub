import { useMutation } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { Plus, Trash2, TriangleAlert } from "lucide-react";
import { useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  type ExternalNode,
  type Node,
  type Relay,
  type RelayExitRef,
  api,
} from "../../api";
import { Button, Dialog, Input, Select, Switch } from "../../components/ui";
import { stackLabel } from "../kernels/stackLabels";
import {
  type Inbound,
  type KernelCapabilities,
  readConfig,
} from "../kernels/types";

type Endpoint = Inbound | ExternalNode;

function exitTransport(exit: Endpoint) {
  const config = readConfig(exit.config_json);
  if (!("raw_uri" in exit)) return config.transport || "";
  let transport = config.transport;
  // Older backups can store only the original share URI and an empty config.
  if (exit.raw_uri && !Object.keys(config).length) {
    if (exit.protocol === "vmess") {
      const encoded = exit.raw_uri
        .slice("vmess://".length)
        .replace(/-/g, "+")
        .replace(/_/g, "/");
      transport = JSON.parse(atob(encoded)).net;
    } else if (exit.protocol !== "shadowsocks") {
      transport = new URL(exit.raw_uri).searchParams.get("type") || "";
    }
  }
  return (
    transport || (["hysteria2", "tuic"].includes(exit.protocol) ? "udp" : "tcp")
  );
}

function compatibilityMessage(
  entry: Inbound,
  exit: Endpoint,
  kernels: KernelCapabilities[],
  t: TFunction,
) {
  try {
    const transport = exitTransport(exit);
    const protocol = kernels
      .find((k) => k.type === entry.kernel_type)
      ?.protocols.find((p) => p.protocol === exit.protocol);
    if (
      protocol &&
      (!transport || protocol.transports.some((tr) => tr.type === transport))
    )
      return "";
    return t("relayUI.incompatible", {
      kernel: stackLabel(entry.kernel_type, t),
      protocol: stackLabel(exit.protocol, t),
      transport: transport
        ? stackLabel(transport, t)
        : t("relayUI.defaultTransport"),
    });
  } catch {
    return t("relayUI.badConfig");
  }
}

type BackupExitDraft = RelayExitRef & { _key: string };

export function RelayFormModal({
  relay,
  relays,
  hosts,
  inbounds,
  external,
  kernels,
  onClose,
  onSaved,
}: {
  relay?: Relay;
  relays: Relay[];
  hosts: Node[];
  inbounds: Inbound[];
  external: ExternalNode[];
  kernels: KernelCapabilities[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation();
  const [name, setName] = useState(relay?.name ?? "");
  const [mode, setMode] = useState<Relay["mode"]>(
    relay?.mode ?? "client_chain",
  );
  const [entryId, setEntryId] = useState(relay?.entry_inbound_id ?? 0);
  const [listenPort, setListenPort] = useState(
    relay?.listen_port ? String(relay.listen_port) : "",
  );
  const [exitType, setExitType] = useState<Relay["exit_type"]>(
    relay?.exit_type ?? "inbound",
  );
  const [exitId, setExitId] = useState(
    relay?.exit_inbound_id ?? relay?.exit_external_id ?? 0,
  );
  const backupKeyRef = useRef(relay?.backup_exits?.length ?? 0);
  const [backupExits, setBackupExits] = useState<BackupExitDraft[]>(() =>
    (relay?.backup_exits ?? []).map((item, idx) => ({
      ...item,
      _key: `bk-${idx}`,
    })),
  );
  const [failoverStrategy, setFailoverStrategy] = useState<
    "" | "failover" | "url_test"
  >(
    relay?.mode === "port_forward" && relay?.failover_strategy === "url_test"
      ? "failover"
      : (relay?.failover_strategy ?? ""),
  );
  const [tags, setTags] = useState(relay?.tags?.join(", ") ?? "");
  const [remark, setRemark] = useState(relay?.remark ?? "");
  const [enabled, setEnabled] = useState(relay?.enabled ?? true);
  const entry = inbounds.find((i) => i.id === entryId);
  const availableExternal = external.filter(
    (n) =>
      !n.scope ||
      (mode === "client_chain" && n.scope !== "paused") ||
      (mode === "server_detour" && n.scope === "shared" && n.owner_id > 0),
  );
  const exitChoices =
    exitType === "inbound"
      ? inbounds.filter((i) => i.id !== entryId)
      : availableExternal;
  const exit = exitChoices.find((i) => i.id === exitId);
  const conflict =
    mode === "server_detour" &&
    enabled &&
    relays.find(
      (r) =>
        r.id !== relay?.id &&
        r.mode === "server_detour" &&
        r.enabled &&
        r.entry_inbound_id === entryId,
    );
  const problem =
    mode === "server_detour" && entry && exit
      ? "scope" in exit &&
        exit.scope === "shared" &&
        !["vless", "vmess", "trojan"].includes(entry.protocol)
        ? t("usersUI.form.noRelay")
        : compatibilityMessage(entry, exit, kernels, t)
      : "";
  const parsedPort = Number(listenPort);
  const portInvalid =
    mode === "port_forward" &&
    (!Number.isInteger(parsedPort) || parsedPort < 1 || parsedPort > 65535);
  const save = useMutation({
    mutationFn: () =>
      api<Relay>(
        relay ? `relays/${relay.id}` : "relays",
        relay ? "PUT" : "POST",
        {
          name: name.trim(),
          mode,
          entry_inbound_id: entryId,
          listen_port: mode === "port_forward" ? parsedPort : 0,
          exit_type: exitType,
          exit_inbound_id: exitType === "inbound" ? exitId : null,
          exit_external_id: exitType === "external" ? exitId : null,
          backup_exits: backupExits
            .filter(
              (b) =>
                (b.exit_type === "inbound" && (b.exit_inbound_id ?? 0) > 0) ||
                (b.exit_type === "external" && (b.exit_external_id ?? 0) > 0),
            )
            .map(({ _key: _, ...rest }) => rest),
          failover_strategy:
            backupExits.length > 0
              ? mode === "port_forward" && failoverStrategy === "url_test"
                ? "failover"
                : failoverStrategy
              : "",
          tags: [
            ...new Set(
              tags
                .split(/[,，]/)
                .map((tag) => tag.trim())
                .filter(Boolean),
            ),
          ],
          remark: remark.trim(),
          enabled,
        },
      ),
    onSuccess: onSaved,
  });
  const canSave =
    name.trim() &&
    entry &&
    exit &&
    !portInvalid &&
    !problem &&
    !conflict &&
    !save.isPending;

  function managedOptions(choices: Inbound[]) {
    const groups = new Map<number, Inbound[]>();
    for (const node of choices) {
      const group = groups.get(node.node_id);
      if (group) group.push(node);
      else groups.set(node.node_id, [node]);
    }
    return Array.from(groups, ([id, nodes]) => (
      <optgroup
        key={id}
        label={
          hosts.find((host) => host.id === id)?.name ?? t("relayUI.unknownHost")
        }
      >
        {nodes.map((node) => (
          <option key={node.id} value={node.id}>
            {t("relayUI.choice", {
              name: node.name,
              kernel: stackLabel(node.kernel_type, t),
              protocol: stackLabel(node.protocol, t),
              port: node.share_port || node.port,
            })}
          </option>
        ))}
      </optgroup>
    ));
  }

  return (
    <Dialog
      title={t(relay ? "relayUI.edit" : "relayUI.create")}
      onClose={onClose}
    >
      <form
        className="relayForm"
        onSubmit={(e) => {
          e.preventDefault();
          if (canSave) save.mutate();
        }}
      >
        <label htmlFor="relay-name">
          {t("relayUI.name")}
          <Input
            id="relay-name"
            required
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
        </label>
        <fieldset>
          <legend>{t("relayUI.mode")}</legend>
          <div className="segmented relaySegments">
            {(["client_chain", "server_detour", "port_forward"] as const).map(
              (value) => (
                <button
                  type="button"
                  key={value}
                  aria-pressed={mode === value}
                  onClick={() => {
                    setMode(value);
                    if (
                      value === "port_forward" &&
                      failoverStrategy === "url_test"
                    ) {
                      setFailoverStrategy("failover");
                    }
                  }}
                >
                  {t(`relayUI.${value}`)}
                </button>
              ),
            )}
          </div>
          <p>
            {t(
              mode === "client_chain"
                ? "relayUI.clientHint"
                : mode === "port_forward"
                  ? "relayUI.portForwardHint"
                  : "relayUI.serverHint",
            )}
          </p>
        </fieldset>
        {mode === "port_forward" && (
          <label htmlFor="relay-listen-port">
            {t("relayUI.listenPort")}
            <Input
              id="relay-listen-port"
              type="number"
              required
              min={1}
              max={65535}
              placeholder="10080"
              value={listenPort}
              onChange={(e) => setListenPort(e.target.value)}
            />
          </label>
        )}
        <label htmlFor="relay-entry">
          {t("relayUI.entry")}
          <Select
            id="relay-entry"
            required
            value={entryId || ""}
            onChange={(e) => {
              const next = Number(e.target.value);
              setEntryId(next);
              if (exitType === "inbound" && next === exitId) setExitId(0);
            }}
          >
            <option value="">{t("relayUI.selectEntry")}</option>
            {managedOptions(inbounds)}
          </Select>
          {!inbounds.length && <small>{t("relayUI.noEntry")}</small>}
        </label>
        <fieldset>
          <legend>{t("relayUI.exitType")}</legend>
          <div className="segmented relaySegments">
            {(["inbound", "external"] as const).map((type) => (
              <button
                type="button"
                key={type}
                aria-pressed={type === exitType}
                onClick={() => {
                  if (type !== exitType) {
                    setExitType(type);
                    setExitId(0);
                  }
                }}
              >
                {t(`relayUI.${type}`)}
              </button>
            ))}
          </div>
        </fieldset>
        <label htmlFor="relay-exit">
          {t("relayUI.exit")}
          <Select
            id="relay-exit"
            required
            value={exitId || ""}
            onChange={(e) => setExitId(Number(e.target.value))}
          >
            <option value="">{t("relayUI.selectExit")}</option>
            {exitType === "inbound"
              ? managedOptions(inbounds.filter((i) => i.id !== entryId))
              : availableExternal.map((n) => (
                  <option key={n.id} value={n.id}>
                    {t("relayUI.externalChoice", {
                      name: n.name,
                      protocol: stackLabel(n.protocol, t),
                      port: n.port,
                    })}
                  </option>
                ))}
          </Select>
          {!exitChoices.length && <small>{t("relayUI.noExit")}</small>}
        </label>
        <fieldset className="stack">
          <legend className="row spread">
            <span>{t("relayUI.backupExits")}</span>
            {backupExits.length < 4 && (
              <Button
                className="subtle sm"
                onClick={() =>
                  setBackupExits((list) => [
                    ...list,
                    {
                      _key: `bk-${backupKeyRef.current++}`,
                      exit_type: "inbound",
                      exit_inbound_id: 0,
                    },
                  ])
                }
              >
                <Plus size={12} aria-hidden="true" />
                {t("relayUI.addBackupExit")}
              </Button>
            )}
          </legend>
          {backupExits.length > 0 && (
            <>
              <Select
                aria-label={t("relayUI.failoverStrategy")}
                value={
                  mode === "port_forward" && failoverStrategy === "url_test"
                    ? "failover"
                    : failoverStrategy || "failover"
                }
                onChange={(e) =>
                  setFailoverStrategy(e.target.value as "failover" | "url_test")
                }
              >
                <option value="failover">
                  {t("relayUI.strategyFailover")}
                </option>
                {mode !== "port_forward" && (
                  <option value="url_test">
                    {t("relayUI.strategyUrlTest")}
                  </option>
                )}
              </Select>
              {backupExits.map((bk, idx) => (
                <div key={bk._key} className="row wrap">
                  <Select
                    value={bk.exit_type}
                    onChange={(e) => {
                      const nextType = e.target.value as "inbound" | "external";
                      setBackupExits((list) =>
                        list.map((item, i) =>
                          i === idx
                            ? {
                                _key: item._key,
                                exit_type: nextType,
                                exit_inbound_id:
                                  nextType === "inbound" ? 0 : null,
                                exit_external_id:
                                  nextType === "external" ? 0 : null,
                              }
                            : item,
                        ),
                      );
                    }}
                  >
                    <option value="inbound">{t("relayUI.inbound")}</option>
                    <option value="external">{t("relayUI.external")}</option>
                  </Select>
                  <Select
                    value={
                      (bk.exit_type === "inbound"
                        ? bk.exit_inbound_id
                        : bk.exit_external_id) || ""
                    }
                    onChange={(e) => {
                      const val = Number(e.target.value);
                      setBackupExits((list) =>
                        list.map((item, i) =>
                          i === idx
                            ? {
                                ...item,
                                exit_inbound_id:
                                  item.exit_type === "inbound" ? val : null,
                                exit_external_id:
                                  item.exit_type === "external" ? val : null,
                              }
                            : item,
                        ),
                      );
                    }}
                  >
                    <option value="">{t("relayUI.selectExit")}</option>
                    {bk.exit_type === "inbound"
                      ? managedOptions(inbounds.filter((i) => i.id !== entryId))
                      : availableExternal.map((n) => (
                          <option key={n.id} value={n.id}>
                            {t("relayUI.externalChoice", {
                              name: n.name,
                              protocol: stackLabel(n.protocol, t),
                              port: n.port,
                            })}
                          </option>
                        ))}
                  </Select>
                  <Button
                    className="ghost sm danger iconBtn"
                    aria-label={t("delete")}
                    onClick={() =>
                      setBackupExits((list) => list.filter((_, i) => i !== idx))
                    }
                  >
                    <Trash2 size={13} aria-hidden="true" />
                  </Button>
                </div>
              ))}
            </>
          )}
        </fieldset>
        {(entry?.restricted_relay_id ||
          (mode === "server_detour" &&
            exit &&
            "scope" in exit &&
            exit.scope === "shared")) && <p>{t("relayUI.airportGrantHint")}</p>}
        {(problem || conflict) && (
          <div className="relayNotice" role="alert">
            <TriangleAlert size={16} aria-hidden="true" />
            <div>
              {problem && <div>{problem}</div>}
              {conflict && (
                <div>{t("relayUI.conflict", { name: conflict.name })}</div>
              )}
            </div>
          </div>
        )}
        <label htmlFor="relay-tags">
          {t("tags")}
          <Input
            id="relay-tags"
            value={tags}
            placeholder={t("relayUI.tagHint")}
            onChange={(e) => setTags(e.target.value)}
          />
        </label>
        <label>
          {t("remark")}
          <textarea
            value={remark}
            rows={2}
            onChange={(e) => setRemark(e.target.value)}
          />
        </label>
        <label htmlFor="relay-enabled" className="row spread">
          {t("enabled")}
          <Switch
            id="relay-enabled"
            checked={enabled}
            onChange={(e) => setEnabled(e.target.checked)}
          />
        </label>
        {save.error && (
          <p role="alert">
            {t("relayUI.changeError", { reason: save.error.message })}
          </p>
        )}
        <div className="relayActions">
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button className="primary" type="submit" disabled={!canSave}>
            {t("save")}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
