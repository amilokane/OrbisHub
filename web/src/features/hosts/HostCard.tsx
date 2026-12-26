import { Wrench } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { LatencyTarget, Node } from "../../api";
import { Badge, Card } from "../../components/ui";
import { LatencyCell } from "../latency/LatencyCell";
import { type HostAction, HostActions } from "./HostActions";
import { HostMuteBadge } from "./HostMuteModal";
import {
  HostIdentity,
  HostLoad,
  HostMetadata,
  HostTraffic,
} from "./HostSummary";

export function HostInboundLink({ node }: { node: Node }) {
  const { t } = useTranslation();
  return (
    <Link className="hostInboundLink" to={`/inbounds?host=${node.id}`}>
      {t("hostViews.inbounds", { count: node.inbound_count ?? 0 })}
    </Link>
  );
}

function HostNetworkSummary({ node }: { node: Node }) {
  const { t } = useTranslation();
  const ddnsError = Boolean(node.ddns?.enabled && node.ddns.last_error);
  const services = (node.unlock_probe?.services ?? []).filter(
    (s) => s.status === "unlocked" || s.status === "originals",
  );
  if (!ddnsError && services.length === 0) return null;

  const fullTooltip = services
    .map((svc) => `${svc.name}${svc.region ? ` (${svc.region})` : ""}`)
    .join(" · ");
  const allOriginals =
    services.length > 0 && services.every((s) => s.status === "originals");

  return (
    <div className="hostNetSummary">
      {ddnsError && (
        <Link
          className="hostNetChip isDdnsError"
          to={`/hosts/${node.id}?tab=network#ddns`}
          aria-label={t("ddns.title")}
          title={node.ddns?.last_error || "DDNS"}
        >
          {t("hostViews.ddnsError")}
        </Link>
      )}
      {services.length > 0 && (
        <Link
          className="hostUnlockSummary"
          to={`/hosts/${node.id}?tab=overview`}
          aria-label={t("unlockProbe.title")}
          title={fullTooltip}
        >
          <span
            className={`hostUnlockDot ${allOriginals ? "isOriginals" : "isUnlocked"}`}
            aria-hidden="true"
          />
          <span className="hostUnlockText">
            {t("hostViews.unlockedCount", { count: services.length })}
          </span>
        </Link>
      )}
    </div>
  );
}

function ExpiryNotice({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const stamp = Date.parse(node.expire_at ?? "");
  const days = Math.ceil((stamp - Date.now()) / 86_400_000);
  if (!Number.isFinite(stamp) || days > 14) return null;
  const expired = days <= 0;
  const date = new Date(stamp).toLocaleDateString(i18n.language);
  return (
    <span
      className={expired ? "hostExpiry hostExpired" : "hostExpiry hostExpiring"}
      title={t("hostsUI.expiry", { date })}
    >
      {expired ? t("expired") : t("hostViews.remaining", { days })}
    </span>
  );
}

export function HostCard({
  node,
  targets,
  onAction,
}: {
  node: Node;
  targets: LatencyTarget[];
  onAction: (action: HostAction, id: number) => void;
}) {
  const { t } = useTranslation();
  const highDisk =
    node.online &&
    node.disk_total > 0 &&
    node.disk_used / node.disk_total >= 0.8;
  const ddnsError = Boolean(node.ddns?.enabled && node.ddns.last_error);
  const hasAlert =
    highDisk ||
    ddnsError ||
    node.active_task?.status === "failed" ||
    node.active_task?.status === "rolled_back";
  return (
    <Card className="hostCard" data-alert={hasAlert || undefined}>
      <div className="hostCardHeader">
        <div className="hostCardHead">
          <HostIdentity node={node} wideLink card />
          <div className="hostCardHeadRight">
            {node.maintenance && node.maintenance.status !== "ended" && (
              <Badge
                className="warning"
                title={node.maintenance.reason || undefined}
              >
                <Wrench size={11} aria-hidden="true" />
                {t(`maintenance.status.${node.maintenance.status}`, {
                  defaultValue: node.maintenance.status,
                })}
              </Badge>
            )}
            <HostMuteBadge
              node={node}
              onClick={() => onAction("mute", node.id)}
            />
            {node.active_task && (
              <Badge
                className={
                  node.active_task.status === "failed" ||
                  node.active_task.status === "rolled_back"
                    ? "danger"
                    : "warning"
                }
                title={node.active_task.error || node.active_task.task_type}
              >
                {t(`tasks.status.${node.active_task.status}`, {
                  defaultValue: node.active_task.status,
                })}
              </Badge>
            )}
            <ExpiryNotice node={node} />
            <HostActions node={node} onAction={onAction} />
          </div>
        </div>
        <HostMetadata node={node} compact />
      </div>
      <div className="hostCardMetrics">
        <HostLoad node={node} hideNormalDisk />
        <HostTraffic node={node} showRate />
      </div>
      <div className="hostCardFoot">
        <div className="hostFootLinks">
          <HostInboundLink node={node} />
          <HostNetworkSummary node={node} />
        </div>
        <div className="hostFootLatency">
          <LatencyCell node={node} targets={targets} />
        </div>
      </div>
    </Card>
  );
}
