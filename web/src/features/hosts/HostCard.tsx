import { Wrench } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { LatencyTarget, Node } from "../../api";
import { Badge, Card } from "../../components/ui";
import { LatencyCell } from "../latency/LatencyCell";
import { type HostAction, HostActions } from "./HostActions";
import {
  HostIdentity,
  HostLoad,
  HostMetadata,
  HostTraffic,
} from "./HostSummary";

const unlockShortNames: Record<string, string> = {
  openai: "GPT",
  claude: "Claude",
  gemini: "Gemini",
  netflix: "NF",
  disney: "Disney+",
  youtube: "YT",
  tiktok: "TikTok",
};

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
  const ddns = node.ddns;
  const services = (node.unlock_probe?.services ?? []).filter(
    (s) => s.status === "unlocked" || s.status === "originals",
  );
  if (!ddns?.enabled && services.length === 0) return null;

  const preview = services.slice(0, 2);
  const overflow = services.length - preview.length;
  const summaryText = preview
    .map((svc) => unlockShortNames[svc.key] ?? svc.name)
    .join(" · ");
  const fullTooltip = services
    .map((svc) => `${svc.name}${svc.region ? ` (${svc.region})` : ""}`)
    .join(" · ");
  const allOriginals =
    services.length > 0 && services.every((s) => s.status === "originals");

  return (
    <div className="hostNetSummary">
      {ddns?.enabled && (
        <Link
          className={`hostNetChip ${ddns.last_error ? "isDdnsError" : "isDdns"}`}
          to={`/hosts/${node.id}?tab=network#ddns`}
          aria-label={t("ddns.title")}
          title={
            ddns.last_error ||
            ddns.record_domain ||
            ddns.last_ipv4 ||
            ddns.last_ipv6 ||
            "DDNS"
          }
        >
          {ddns.last_error ? "DDNS !" : "DDNS"}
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
          <span className="hostUnlockText">{summaryText}</span>
          {overflow > 0 && <span className="hostUnlockMore">+{overflow}</span>}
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
  return (
    <Card className="hostCard">
      <div className="hostCardHeader">
        <div className="hostCardHead">
          <HostIdentity node={node} wideLink />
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
        <HostLoad node={node} />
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
