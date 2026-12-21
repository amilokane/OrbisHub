import { useMutation } from "@tanstack/react-query";
import { Pencil, Server, Share2, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { type Node, api, client } from "../../api";
import type { ListView } from "../../components/common/ManagementTools";
import { Badge, Button, Card, Switch } from "../../components/ui";
import { invalidateInbounds } from "./invalidateInbounds";
import { stackLabel } from "./stackLabels";
import {
  type Inbound,
  type InboundConfig,
  type KernelCapabilities,
  readConfig,
} from "./types";

export function InboundRow({
  item,
  host,
  kernel,
  hostDetail = false,
  view,
  sharing,
  onEdit,
  onDelete,
  onShare,
}: {
  item: Inbound;
  host?: Node;
  kernel?: KernelCapabilities;
  hostDetail?: boolean;
  view: ListView;
  sharing: boolean;
  onEdit: (cfg: InboundConfig) => void;
  onDelete: () => void;
  onShare: () => void;
}) {
  const { t } = useTranslation();
  const toggle = useMutation({
    mutationFn: (enabled: boolean) =>
      api<Inbound>(`inbounds/${item.id}`, "PATCH", { enabled }),
    onSuccess: (updated) => {
      for (const key of ["inbounds", `nodes/${item.node_id}/inbounds`]) {
        client.setQueryData<Inbound[]>([key], (old) =>
          old?.map((i) => (i.id === item.id ? updated : i)),
        );
      }
      invalidateInbounds(item.node_id);
      toast.success(t("saved"));
    },
    onError: (err) =>
      toast.error(t("management.changeError", { reason: err.message })),
  });
  const hostName = host?.name ?? t("charts.hostId", { id: item.node_id });
  let cfg: InboundConfig | undefined;
  try {
    cfg = readConfig(item.config_json);
  } catch {
    /* Keep invalid records available for deletion. */
  }
  const cap = kernel?.protocols.find((p) => p.protocol === item.protocol);
  const transport = cfg?.transport || cap?.transports[0]?.type;
  const security =
    cfg?.security ||
    cap?.transports.find((tr) => tr.type === transport)?.securities[0];
  const stack = cfg
    ? [item.protocol, transport, security, cfg.flow]
        .filter((v): v is string => !!v && v !== "none")
        .map((v) => stackLabel(v, t))
    : [t("invalidJson")];
  const sni =
    cfg?.reality_server_names?.find((s) => s.trim())?.trim() ||
    cfg?.sni?.trim() ||
    "";
  const hopSync = host?.sync_results?.port_hopping;
  const showHops =
    item.enabled &&
    item.protocol === "hysteria2" &&
    typeof cfg?.hy2_hop_ports === "string" &&
    cfg.hy2_hop_ports.trim();
  const stackTags = (
    <>
      <span className="hostInboundStack">
        {Array.from(new Set(stack)).map((part) => (
          <span key={part}>{part}</span>
        ))}
      </span>
      {showHops && (
        <Badge
          className={
            hopSync?.error
              ? "danger"
              : hopSync?.pending
                ? "info"
                : hopSync?.attempted_at
                  ? "success"
                  : ""
          }
        >
          {t("hostDetail.hopRules")} ·{" "}
          {hopSync?.error
            ? t(`hostDetail.syncFailure.${hopSync.error}`)
            : t(
                hopSync?.pending
                  ? "hostDetail.syncPending"
                  : hopSync?.attempted_at
                    ? "hostDetail.syncOK"
                    : "hostDetail.syncWaiting",
              )}
        </Badge>
      )}
    </>
  );
  const edit = () => cfg && onEdit(cfg);
  const pending = toggle.isPending;
  const enabledState = pending ? toggle.variables : item.enabled;
  const editable = !!cfg && !!kernel && !pending;
  const hostOnline = Boolean(host?.online);
  const dotActive = enabledState && (hostDetail || hostOnline);
  const dotOffline = enabledState && !hostDetail && host != null && !hostOnline;
  const dotLabel = !enabledState
    ? t("disabled")
    : dotOffline
      ? t("offline")
      : t("enabled");
  const dimmed = !enabledState;
  const editLabel = t("management.editNamed", { name: item.name });
  const deleteLabel = t("management.deleteNamed", { name: item.name });
  const portText =
    item.share_port && item.share_port !== item.port
      ? `${t("management.portNumber", { port: item.port })} → ${t("management.portNumber", { port: item.share_port })}`
      : t("management.portNumber", { port: item.port });

  const enableSwitch = (
    <Switch
      role="switch"
      aria-label={t("management.enableNamed", { name: item.name })}
      disabled={pending}
      checked={enabledState}
      onChange={(e) => toggle.mutate(e.target.checked)}
    />
  );

  const identity = (
    <div className="inboundIdentity">
      <span
        className={`statusDot${dotActive ? " isOnline" : ""}${dotOffline ? " isDanger" : ""}`}
        role="img"
        aria-label={dotLabel}
        title={dotLabel}
      />
      <button
        type="button"
        onClick={edit}
        disabled={!editable}
        title={item.name}
      >
        <span>{item.name}</span>
      </button>
      {!enabledState && (
        <Badge className="inboundStateBadge">{t("disabled")}</Badge>
      )}
      {enabledState &&
        item.publish_status &&
        item.publish_status !== "published" && (
          <Badge
            className={
              item.publish_status === "failed"
                ? "danger inboundStateBadge"
                : "warning inboundStateBadge"
            }
            title={item.deploy_error || item.publish_status}
          >
            {t(`wizard.publishStatus.${item.publish_status}`, {
              defaultValue: item.publish_status,
            })}
          </Badge>
        )}
      {dotOffline && (
        <Badge className="danger inboundStateBadge">{t("offline")}</Badge>
      )}
      <Badge className="inboundKernelBadge">
        {stackLabel(item.kernel_type, t)}
      </Badge>
    </div>
  );

  if (view === "cards") {
    return (
      <Card className={`inboundCard${dimmed ? " isDisabled" : ""}`}>
        <div className="inboundCardTop">
          {identity}
          {enableSwitch}
        </div>
        <div className="hostInboundFingerprint inboundCardStack">
          {stackTags}
          <span className="inboundPortPill" title={t("port")}>
            {portText}
          </span>
          {sni && (
            <span className="inboundSni" title={`SNI: ${sni}`}>
              {sni}
            </span>
          )}
        </div>
        <div className="inboundCardFoot">
          {!hostDetail && (
            <Link
              className="inboundHostLink"
              to={`/hosts/${item.node_id}`}
              title={hostName}
            >
              <Server size={12} aria-hidden="true" />
              <span>{hostName}</span>
              <span
                className={`statusDot${hostOnline ? " isOnline" : ""}`}
                aria-hidden="true"
              />
            </Link>
          )}
          <div className="compactActions inboundCardActions">
            <Button className="subtle" onClick={onShare} disabled={sharing}>
              <Share2 size={13} aria-hidden="true" />
              {t("management.share")}
            </Button>
            <Button
              className="ghost"
              onClick={edit}
              disabled={!editable}
              title={editLabel}
              aria-label={editLabel}
            >
              <Pencil size={13} aria-hidden="true" />
            </Button>
            <Button
              className="ghost danger"
              onClick={onDelete}
              disabled={pending}
              title={deleteLabel}
              aria-label={deleteLabel}
            >
              <Trash2 size={13} aria-hidden="true" />
            </Button>
          </div>
        </div>
      </Card>
    );
  }

  return (
    <tr className={dimmed ? "isDisabled" : undefined}>
      <td>{identity}</td>
      <td className="fingerprint">
        <div className="hostInboundFingerprint">
          {stackTags}
          {sni && (
            <span className="inboundSni" title={`SNI: ${sni}`}>
              {sni}
            </span>
          )}
        </div>
      </td>
      <td className="hostInboundPort">{portText}</td>
      {!hostDetail && (
        <td>
          <Link className="inboundHostLink" to={`/hosts/${item.node_id}`}>
            <span
              className={`statusDot${hostOnline ? " isOnline" : ""}`}
              aria-hidden="true"
            />
            <span>{hostName}</span>
          </Link>
        </td>
      )}
      <td>
        <div className="compactActions inboundActions">
          <Button className="subtle" onClick={onShare} disabled={sharing}>
            <Share2 size={13} aria-hidden="true" />
            {t("management.share")}
          </Button>
          <Button
            className="ghost"
            onClick={edit}
            disabled={!editable}
            title={editLabel}
            aria-label={editLabel}
          >
            <Pencil size={13} aria-hidden="true" />
          </Button>
          <Button
            className="ghost danger"
            onClick={onDelete}
            disabled={pending}
            title={deleteLabel}
            aria-label={deleteLabel}
          >
            <Trash2 size={13} aria-hidden="true" />
          </Button>
          {enableSwitch}
        </div>
      </td>
    </tr>
  );
}
