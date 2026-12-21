import type { TFunction } from "i18next";
import {
  Activity,
  ArrowDown,
  ArrowUp,
  CalendarClock,
  ChartPie,
  Cpu,
  Network,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { type Node, bytes } from "../../api";
import { TrafficBar } from "../../components/common";
import { Badge, Card } from "../../components/ui";
import { relativeTime } from "../../relativeTime";
import { formatRate } from "../dashboard/OverviewStats";
import { hasConnected } from "../dashboard/health";
import { HostLoad } from "./HostSummary";

export function expirySummary(expires: Node["expire_at"]) {
  const stamp = Date.parse(expires ?? "");
  if (!Number.isFinite(stamp)) return null;
  const remaining = stamp - Date.now();
  const days = Math.ceil(remaining / 86_400_000);
  const tone = remaining <= 0 ? "danger" : days <= 14 ? "warning" : undefined;
  return { date: new Date(stamp), days, tone };
}

export function HostLastSeen({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const stamp = Date.parse(node.last_seen_at ?? "");
  if (!Number.isFinite(stamp)) {
    return hasConnected(node) ? null : (
      <small>{t("hostsUI.neverConnected")}</small>
    );
  }
  const date = new Date(stamp);
  return (
    <time
      dateTime={date.toISOString()}
      title={date.toLocaleString(i18n.language)}
    >
      {t("hostDetail.overview.lastSeen", "最后在线 {{time}}", {
        time: relativeTime(stamp, i18n.language),
      })}
    </time>
  );
}

export function hostNetworkSummary(node: Node, t: TFunction) {
  const unlock = node.routing?.unlock?.enabled
    ? node.routing.unlock
    : node.routing?.extra_unlocks?.find((item) => item.enabled);
  const type = unlock?.type;
  const ddnsError = node.ddns?.last_error?.trim();
  return {
    unlock: type
      ? t("hostDetail.overview.unlockVia", {
          type: type === "wireguard" ? "WireGuard" : type.toUpperCase(),
        })
      : null,
    ddns: node.ddns?.enabled
      ? t(
          ddnsError
            ? "hostDetail.overview.ddnsError"
            : "hostDetail.overview.ddnsOk",
        )
      : null,
    ddnsError,
  };
}

function ThroughputCard({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const unavailable =
    node.connections_unavailable || !Number.isFinite(node.active_connections);
  const connections = unavailable
    ? t("dashboard.connectionsUnavailable")
    : t("dashboard.connections", { count: node.active_connections });
  return (
    <Card className="overviewKpi">
      <header>
        <h2>
          <Activity size={15} aria-hidden="true" />
          {t("dashboard.rate")}
        </h2>
        {node.online && (
          <span className="overviewConnections" title={connections}>
            <Network size={13} aria-hidden="true" />
            <span className="sr-only">{connections}</span>
            <span aria-hidden="true">
              {unavailable
                ? t("hostsUI.unknown")
                : node.active_connections.toLocaleString(i18n.language)}
            </span>
          </span>
        )}
      </header>
      {node.online ? (
        <div className="overviewRates">
          <div>
            <span>
              <ArrowUp size={15} aria-hidden="true" />
              {t("upload")}
            </span>
            <strong>{formatRate(node.up_rate ?? 0)}</strong>
          </div>
          <div>
            <span>
              <ArrowDown size={15} aria-hidden="true" />
              {t("download")}
            </span>
            <strong>{formatRate(node.down_rate ?? 0)}</strong>
          </div>
        </div>
      ) : (
        <div className="overviewOffline">
          <strong>{t("offline")}</strong>
          <HostLastSeen node={node} />
        </div>
      )}
    </Card>
  );
}

function LoadCard({ node }: { node: Node }) {
  const { t } = useTranslation();
  const memory =
    node.mem_total > 0 && Number.isFinite(node.mem_used)
      ? `${bytes(node.mem_used)} / ${bytes(node.mem_total)}`
      : null;
  const disk =
    node.disk_total > 0 && Number.isFinite(node.disk_used)
      ? `${bytes(node.disk_used)} / ${bytes(node.disk_total)}`
      : null;
  const capacity = [
    memory && `${t("memory")} ${memory}`,
    disk && `${t("disk")} ${disk}`,
  ]
    .filter(Boolean)
    .join("\n");
  return (
    <Card className="overviewKpi">
      <header>
        <h2>
          <Cpu size={15} aria-hidden="true" />
          {t("hostDetail.overview.hostLoad", "主机负载")}
        </h2>
        {node.online && capacity && (
          <small title={capacity}>{memory ?? disk}</small>
        )}
      </header>
      <HostLoad node={node} />
    </Card>
  );
}

function TrafficCard({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const used = node.traffic_used ?? 0;
  const limit = node.traffic_limit ?? 0;
  const up = bytes(node.upload_used ?? 0);
  const down = bytes(node.download_used ?? 0);
  return (
    <Card className="overviewKpi">
      <header>
        <h2>
          <ChartPie size={15} aria-hidden="true" />
          {t("dashboard.trafficServices")}
        </h2>
        <Badge className="info" title={t("multiplier")}>
          {(node.traffic_multiplier > 0
            ? node.traffic_multiplier
            : 1
          ).toLocaleString(i18n.language)}
          ×
        </Badge>
      </header>
      <div className="overviewQuota">
        <div className="overviewKpiValue">
          <strong>{bytes(used)}</strong>
          <small>
            {limit > 0 ? `/ ${bytes(limit)}` : `· ${t("unlimited")}`}
          </small>
        </div>
        {limit > 0 && (
          <div className="overviewQuotaBar">
            <TrafficBar
              label={t("hostDetail.quota")}
              value={used}
              max={limit}
              size="sm"
            />
            <small className={used / limit >= 0.9 ? "danger" : undefined}>
              {(used / limit).toLocaleString(i18n.language, {
                style: "percent",
                maximumFractionDigits: 1,
              })}
            </small>
          </div>
        )}
        <small title={t("hostDetail.overview.uploadDownload", { up, down })}>
          ↑ {up} · ↓ {down}
        </small>
      </div>
    </Card>
  );
}

function BillingCard({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const expiry = expirySummary(node.expire_at);
  const network = hostNetworkSummary(node, t);
  return (
    <Card className="overviewKpi">
      <header>
        <h2>
          <CalendarClock size={15} aria-hidden="true" />
          {t("hostDetail.overview.billingStatus", "计费与运行态")}
        </h2>
      </header>
      <div className="overviewBilling">
        <div className="overviewKpiValue">
          <strong data-tone={expiry?.tone}>
            {!expiry
              ? t("never")
              : expiry.tone === "danger"
                ? t("hostDetail.overview.expiredShort")
                : t("hostDetail.overview.remainingShort", {
                    days: expiry.days,
                  })}
          </strong>
          {expiry && (
            <time
              dateTime={expiry.date.toISOString()}
              title={expiry.date.toLocaleString(i18n.language)}
            >
              {expiry.date.toLocaleDateString(i18n.language)}
            </time>
          )}
        </div>
        <small>
          {node.reset_day
            ? t("monthly", { day: node.reset_day })
            : t("noMonthlyReset")}
        </small>
        <small>
          {network.unlock ?? t("unlockProbe.viaDirect")} ·{" "}
          {network.ddns ?? t("hostDetail.overview.ddnsOff")}
        </small>
      </div>
    </Card>
  );
}

export function HostOverviewKpis({ node }: { node: Node }) {
  return (
    <div className="overviewKpiGrid tabular-nums">
      <ThroughputCard node={node} />
      <LoadCard node={node} />
      <TrafficCard node={node} />
      <BillingCard node={node} />
    </div>
  );
}
