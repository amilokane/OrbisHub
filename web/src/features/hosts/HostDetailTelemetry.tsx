import { Activity, ArrowDown, ArrowUp, Terminal } from "lucide-react";
import { useTranslation } from "react-i18next";
import { type Node, bytes } from "../../api";
import { SectionCard, TrafficBar } from "../../components/common";
import { Badge, Button } from "../../components/ui";
import { relativeTime } from "../../relativeTime";
import { formatRate } from "../dashboard/OverviewStats";

function expirySummary(expires: Node["expire_at"]) {
  const stamp = Date.parse(expires ?? "");
  if (!Number.isFinite(stamp)) return null;
  const remaining = stamp - Date.now();
  const days = Math.ceil(Math.abs(remaining) / 86_400_000);
  const tone: "danger" | "warning" | undefined =
    remaining <= 0 ? "danger" : days <= 14 ? "warning" : undefined;
  return { stamp, remaining, days, tone };
}

export function HostKpiRow({
  node,
  onDeploy,
}: {
  node: Node;
  onDeploy: () => void;
}) {
  const { t, i18n } = useTranslation();
  const used = node.traffic_used ?? 0;
  const limit = node.traffic_limit ?? 0;
  const trafficRatio = limit > 0 ? used / limit : 0;
  const trafficDanger = limit > 0 && trafficRatio > 0.9;
  const cpuPct =
    node.online && Number.isFinite(node.cpu_percent)
      ? Math.round(node.cpu_percent)
      : null;
  const memPct =
    node.online && node.mem_total > 0
      ? Math.round((node.mem_used / node.mem_total) * 100)
      : null;
  const exp = expirySummary(node.expire_at);
  const lastSeenTs = Date.parse(node.last_seen_at ?? "");

  const quotaAndExpiry = (
    <>
      <div className="detailKpiItem">
        <span className="detailKpiLabel">
          {t("hostDetail.overview.traffic")}
        </span>
        <strong className={`detailKpiValue${trafficDanger ? " isDanger" : ""}`}>
          {bytes(used)}
          {limit > 0 ? ` / ${bytes(limit)}` : ` · ${t("unlimited")}`}
        </strong>
      </div>
      <div className="detailKpiItem">
        <span className="detailKpiLabel">
          {t("hostDetail.overview.expires")}
        </span>
        <strong
          className={`detailKpiValue${
            exp?.tone === "danger"
              ? " isDanger"
              : exp?.tone === "warning"
                ? " isWarning"
                : ""
          }`}
          title={
            exp
              ? new Date(exp.stamp).toLocaleDateString(i18n.language)
              : undefined
          }
        >
          {!exp
            ? t("hostDetail.overview.neverShort")
            : exp.remaining <= 0
              ? t("hostDetail.overview.expiredShort")
              : t("hostDetail.overview.remainingShort", { days: exp.days })}
        </strong>
      </div>
    </>
  );

  if (!node.online) {
    return (
      <div className="detailKpiRow isOffline tabular-nums">
        <div className="detailKpiOffline">
          <span className="statusDot" aria-hidden="true" />
          <span className="detailKpiOfflineText">
            <strong>{t("offline")}</strong>
            <span aria-hidden="true">·</span>
            <span>
              {Number.isFinite(lastSeenTs)
                ? t("dashboard.offlineLastSeen", {
                    time: relativeTime(lastSeenTs, i18n.language),
                  })
                : t("hostsUI.neverConnected")}
            </span>
          </span>
          <Button className="sm subtle" onClick={onDeploy}>
            <Terminal size={13} aria-hidden="true" />
            {t("hostDetail.overview.viewDeploy")}
          </Button>
        </div>
        <div className="detailKpiTrailing">{quotaAndExpiry}</div>
      </div>
    );
  }

  return (
    <div className="detailKpiRow tabular-nums">
      <div className="detailKpiItem detailKpiRate">
        <span className="detailKpiRatePair" title={t("upload")}>
          <ArrowUp size={12} aria-hidden="true" />
          <strong className="detailKpiValue">
            {formatRate(node.up_rate ?? 0)}
          </strong>
        </span>
        <span className="detailKpiRatePair" title={t("download")}>
          <ArrowDown size={12} aria-hidden="true" />
          <strong className="detailKpiValue">
            {formatRate(node.down_rate ?? 0)}
          </strong>
        </span>
      </div>
      <div className="detailKpiItem">
        <span className="detailKpiLabel">{t("cpu")}</span>
        <strong
          className={`detailKpiValue${
            cpuPct !== null && cpuPct > 85 ? " isDanger" : ""
          }`}
        >
          {cpuPct === null ? t("hostsUI.unknown") : `${cpuPct}%`}
        </strong>
      </div>
      <div className="detailKpiItem">
        <span className="detailKpiLabel">{t("memory")}</span>
        <strong
          className={`detailKpiValue${
            memPct !== null && memPct > 85 ? " isDanger" : ""
          }`}
        >
          {memPct === null ? t("hostsUI.unknown") : `${memPct}%`}
        </strong>
      </div>
      {quotaAndExpiry}
    </div>
  );
}

export function HostSystemQuotaCard({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const percent = new Intl.NumberFormat(i18n.language, {
    style: "percent",
    maximumFractionDigits: 1,
  });
  const metrics = [
    { key: "cpu", used: node.cpu_percent, total: 100 },
    { key: "memory", used: node.mem_used, total: node.mem_total },
    { key: "disk", used: node.disk_used, total: node.disk_total },
  ] as const;

  const used = node.traffic_used ?? 0;
  const limit = node.traffic_limit ?? 0;
  const exp = expirySummary(node.expire_at);
  const lastSeenTs = Date.parse(node.last_seen_at ?? "");

  return (
    <SectionCard
      compact
      icon={<Activity size={16} />}
      title={t("hostDetail.overview.systemQuota")}
      className="overviewSystemCard"
    >
      <div className="overviewResourceBlock tabular-nums">
        {node.online ? (
          <>
            <div className="overviewResources">
              {metrics.map(({ key, used: u, total }) => {
                const known = total > 0 && Number.isFinite(u);
                const ratio = known ? u / total : 0;
                const level =
                  ratio > 0.85
                    ? "critical"
                    : ratio > 0.7
                      ? "warning"
                      : "normal";
                return (
                  <div className="overviewResourceRow" key={key}>
                    <span className="overviewResourceLabel">{t(key)}</span>
                    {known ? (
                      <TrafficBar
                        label={t(key)}
                        value={u}
                        max={total}
                        size="sm"
                        level={level}
                      />
                    ) : (
                      <span />
                    )}
                    <strong className="overviewResourcePct">
                      {known ? percent.format(ratio) : t("hostsUI.unknown")}
                    </strong>
                    {known && key !== "cpu" && (
                      <small className="overviewResourceCap">
                        {bytes(u)} / {bytes(total)}
                      </small>
                    )}
                  </div>
                );
              })}
            </div>
            <div className="overviewConnRow">
              <span>
                {node.connections_unavailable
                  ? t("dashboard.connectionsUnavailable")
                  : t("dashboard.connections", {
                      count: node.active_connections,
                    })}
              </span>
            </div>
          </>
        ) : (
          <p className="overviewMutedLine">
            {t("offline")}
            {Number.isFinite(lastSeenTs)
              ? ` · ${t("dashboard.offlineLastSeen", {
                  time: relativeTime(lastSeenTs, i18n.language),
                })}`
              : ` · ${t("hostsUI.neverConnected")}`}
          </p>
        )}
      </div>

      <div className="overviewQuotaBlock tabular-nums">
        <div className="overviewQuotaHead">
          <div className="overviewQuotaNums">
            <strong>{bytes(used)}</strong>
            <span>
              {limit > 0 ? `/ ${bytes(limit)}` : `· ${t("unlimited")}`}
            </span>
          </div>
          {limit > 0 && (
            <small className={used / limit > 0.9 ? "isDanger" : undefined}>
              {percent.format(used / limit)}
            </small>
          )}
        </div>
        {limit > 0 && (
          <TrafficBar
            label={t("hostDetail.quota")}
            value={used}
            max={limit}
            size="sm"
          />
        )}
        <div className="overviewQuotaMeta">
          <small>
            {t("hostDetail.overview.uploadDownload", {
              up: bytes(node.upload_used ?? 0),
              down: bytes(node.download_used ?? 0),
            })}
          </small>
          <div className="overviewBillingMeta">
            <small>
              {node.reset_day
                ? t("monthly", { day: node.reset_day })
                : t("noMonthlyReset")}
            </small>
            <Badge className="overviewMultiplierBadge" title={t("multiplier")}>
              {(node.traffic_multiplier ?? 1).toLocaleString(i18n.language)}×
            </Badge>
          </div>
          <small
            className={
              exp?.tone === "danger"
                ? "hostExpired"
                : exp?.tone === "warning"
                  ? "hostExpiring"
                  : undefined
            }
          >
            {!exp
              ? t("never")
              : t(exp.remaining <= 0 ? "expiredDays" : "remainingDays", {
                  date: new Date(exp.stamp).toLocaleDateString(i18n.language),
                  days: exp.days,
                })}
          </small>
        </div>
      </div>
    </SectionCard>
  );
}
