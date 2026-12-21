import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { type Node, bytes } from "../../api";
import { TrafficBar } from "../../components/common";
import { Badge } from "../../components/ui";
import { hasConnected, hostLifecycleState } from "../dashboard/health";
import { HostRoleBadges } from "./HostRoleBadges";

export function HostLifecycleBadge({ node }: { node: Node }) {
  const { t } = useTranslation();
  const state = hostLifecycleState(node);
  const redeploying = Boolean(node.online && node.lifecycle?.deploy_state);
  const labelKey =
    state === "pending_deploy" ||
    state === "deploying" ||
    state === "initializing" ||
    state === "pending_config" ||
    state === "disabled" ||
    state === "error"
      ? (`hostLifecycle.${state}` as const)
      : null;
  const tone =
    state === "error"
      ? "danger"
      : state === "deploying" ||
          state === "initializing" ||
          state === "pending_config"
        ? "warning"
        : state === "pending_deploy"
          ? "info"
          : undefined;
  return (
    <>
      {labelKey && <Badge className={tone}>{t(labelKey)}</Badge>}
      {redeploying && (
        <Badge className="warning">{t("hostLifecycle.redeploying")}</Badge>
      )}
    </>
  );
}

export function HostPendingAction({ node }: { node: Node }) {
  const { t } = useTranslation();
  if (!node.pending_action) return null;
  return (
    <Badge>
      {t(node.pending_action === "delete" ? "pendingDelete" : "pendingDisable")}
    </Badge>
  );
}

export function HostIdentity({
  node,
  wideLink = false,
}: { node: Node; wideLink?: boolean }) {
  const { t } = useTranslation();
  return (
    <div className="hostIdentity">
      <span
        role="img"
        aria-label={t(node.online ? "online" : "offline")}
        title={t(node.online ? "online" : "offline")}
        className={node.online ? "statusDot isOnline" : "statusDot"}
      />
      <Link
        to={`/hosts/${node.id}`}
        title={node.name}
        className={wideLink ? "hostName hostCardLink" : "hostName"}
      >
        <span>{node.name}</span>
      </Link>
      <HostRoleBadges node={node} />
      <HostLifecycleBadge node={node} />
      <HostPendingAction node={node} />
      {!!node.tags?.length && (
        <Badge className="hostTag" title={node.tags[0]}>
          {node.tags[0]}
        </Badge>
      )}
      {node.tags?.length > 1 && (
        <small
          className="hostExtraTags"
          title={node.tags.slice(1).join(t("management.separator"))}
        >
          {t("hostViews.moreTags", { count: node.tags.length - 1 })}
        </small>
      )}
    </div>
  );
}

export function useTCPAlgorithm(node: Node) {
  const { t } = useTranslation();
  const tcp =
    node.online && node.tcp_algorithm ? node.tcp_algorithm.toUpperCase() : "";
  const sampled = node.tcp_sampled_at ?? 0;
  return tcp && Date.now() / 1000 - sampled > 300
    ? `${tcp} (${t("hostDetail.stale")})`
    : tcp;
}

export function HostMetadata({
  node,
  compact = false,
}: { node: Node; compact?: boolean }) {
  const { t, i18n } = useTranslation();
  const cc = useTCPAlgorithm(node);
  const platform = [node.os, node.arch].filter(Boolean).join("/");
  const version = node.agent_version?.replace(/^v/i, "");
  const agent =
    version && platform
      ? t("hostViews.agentPlatform", { version, platform })
      : version || platform;
  const formatUptime = (seconds: number) => {
    const [unit, divisor] =
      seconds >= 86400
        ? (["day", 86400] as const)
        : seconds >= 3600
          ? (["hour", 3600] as const)
          : seconds >= 60
            ? (["minute", 60] as const)
            : (["second", 1] as const);
    return new Intl.NumberFormat(i18n.language, {
      style: "unit",
      unit,
      unitDisplay: "narrow",
    }).format(Math.floor(seconds / divisor));
  };

  if (compact) {
    const leftParts = [node.host, cc];
    if (!hasConnected(node)) {
      leftParts.push(t("hostsUI.neverConnected"));
    } else if (!node.online) {
      leftParts.push(t("offline"));
    } else if (node.uptime_sec > 0) {
      leftParts.push(formatUptime(node.uptime_sec));
    }
    const leftText = leftParts.filter(Boolean).join(t("management.separator"));
    const fullTip = [leftText, agent]
      .filter(Boolean)
      .join(t("management.separator"));
    return (
      <div className="hostMetaRow" title={fullTip}>
        <small className="hostMetadata">{leftText}</small>
        {version && (
          <small className="hostAgentVer" title={agent}>
            v{version}
          </small>
        )}
      </div>
    );
  }

  const fields = [node.host, cc];
  if (!hasConnected(node)) {
    fields.push(t("hostsUI.neverConnected"));
  } else {
    if (!node.online) fields.push(t("offline"));
    if (agent) fields.push(agent);
    if (node.online && node.uptime_sec > 0) {
      fields.push(formatUptime(node.uptime_sec));
    }
  }
  const description = fields.filter(Boolean).join(t("management.separator"));
  return (
    <small className="hostMetadata" title={description}>
      {description}
    </small>
  );
}

export function AgentInfo({ node }: { node: Node }) {
  const { t } = useTranslation();
  const version = node.agent_version?.trim().replace(/^v/i, "");
  const platform = [node.os, node.arch].filter(Boolean).join("/");
  const info = [version && t("hostsUI.agentVersion", { version }), platform]
    .filter(Boolean)
    .join(" · ");
  return (
    <small>
      {info ||
        t(
          node.last_seen_at || node.online
            ? "hostsUI.unknown"
            : "hostsUI.neverConnected",
        )}
    </small>
  );
}

function loadValues(node: Node) {
  return {
    cpu:
      node.online && Number.isFinite(node.cpu_percent)
        ? node.cpu_percent / 100
        : null,
    memory:
      node.online && node.mem_total > 0 ? node.mem_used / node.mem_total : null,
    disk:
      node.online && node.disk_total > 0
        ? node.disk_used / node.disk_total
        : null,
  };
}

export function HostLoad({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const values = loadValues(node);
  const fmt = new Intl.NumberFormat(i18n.language, {
    style: "percent",
    maximumFractionDigits: 1,
  });
  return (
    <div className="hostLoad">
      {(["cpu", "memory", "disk"] as const).map((metric) => {
        const value = values[metric];
        const label = t(metric);
        return (
          <div
            className="hostMeter"
            key={metric}
            data-level={
              value !== null && value >= 0.85
                ? "critical"
                : value !== null && value >= 0.65
                  ? "warning"
                  : "normal"
            }
          >
            <span>{label}</span>
            <span>
              {value === null ? t("hostsUI.unknown") : fmt.format(value)}
            </span>
            <TrafficBar label={label} value={value ?? 0} max={1} />
          </div>
        );
      })}
    </div>
  );
}

export function HostTraffic({
  node,
  showRate = false,
}: { node: Node; showRate?: boolean }) {
  const { t } = useTranslation();
  const used = node.traffic_used ?? 0;
  const limit = node.traffic_limit ?? 0;
  const fraction = limit > 0 ? used / limit : 0;
  const quota =
    limit > 0
      ? t("hostViews.quota", { used: bytes(used), limit: bytes(limit) })
      : t("hostViews.noLimit", { used: bytes(used) });
  return (
    <div
      className="hostMeter hostTraffic"
      data-level={
        fraction >= 0.9 ? "critical" : fraction >= 0.7 ? "warning" : "normal"
      }
    >
      <span title={quota}>{quota}</span>
      {showRate && (
        <small>
          {node.online
            ? t("hostViews.rates", {
                up: bytes(node.up_rate ?? 0),
                down: bytes(node.down_rate ?? 0),
              })
            : t("offline")}
        </small>
      )}
      <TrafficBar label={t("quota")} value={limit > 0 ? used : 0} max={limit} />
    </div>
  );
}

export function HostBilling({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const stamp = Date.parse(node.expire_at ?? "");
  let expiry = t("never");
  let tone = "";
  if (Number.isFinite(stamp)) {
    const remaining = stamp - Date.now();
    const days = Math.ceil(remaining / 86_400_000);
    const date = new Date(stamp).toLocaleDateString(i18n.language);
    if (remaining <= 0) {
      tone = "hostExpired";
      expiry = t("hostsUI.expired", { date });
    } else if (days <= 14) {
      tone = "hostExpiring";
      expiry = t("remainingDays", { date, days });
    } else {
      expiry = t("hostsUI.expiry", { date });
    }
  }
  return (
    <div className="hostCell">
      <strong>
        {t("hostsUI.multiplier", {
          value: (node.traffic_multiplier > 0
            ? node.traffic_multiplier
            : 1
          ).toLocaleString(i18n.language),
        })}
      </strong>
      <small>
        {t("hostViews.inbounds", { count: node.inbound_count ?? 0 })} ·{" "}
        {node.reset_day
          ? t("monthly", { day: node.reset_day })
          : t("noMonthlyReset")}
      </small>
      <small className={tone}>{expiry}</small>
    </div>
  );
}
