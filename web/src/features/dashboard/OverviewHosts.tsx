import {
  ArrowDown,
  ArrowRight,
  ArrowUp,
  CircleAlert,
  Clock3,
  LayoutGrid,
  List,
  Shield,
  Terminal,
  Zap,
} from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { type LatencyTarget, type Node, bytes } from "../../api";
import { TrafficBar } from "../../components/common";
import { Button, Card } from "../../components/ui";
import { relativeTime } from "../../relativeTime";
import { HostRoleBadges } from "../hosts/HostRoleBadges";
import { LatencyCell } from "../latency/LatencyCell";
import { RouteTag, V6RouteTag } from "../latency/RouteModal";
import { routeLabels, severity } from "../latency/latencyModel";
import { targetDisplayName } from "../latency/presets";
import { formatRate } from "./OverviewStats";
import {
  dueDays,
  hasConnected,
  hasNodeUnlock,
  hostIssues,
  kernelIssues,
  kernelTotals,
} from "./health";
import "./hosts-table.css";

const filters = {
  all: "hostsUI.all",
  online: "online",
  attention: "dashboard.hostAlerts",
  relay: "hostAccess.relayBadge",
  residential: "hostAccess.residentialBadge",
} as const;
type Filter = keyof typeof filters;
type HostOverviewMode = "cards" | "table";
const viewStorageKey = "orbishub.overview.hostsView";

type HealthTone = "healthy" | "warning" | "critical" | "muted";

function nodeHealthTone(node: Node, now: number): HealthTone {
  if (!node.enabled) return "muted";
  const issues = hostIssues(node, now);
  if (
    issues.includes("offline") ||
    issues.includes("kernel") ||
    issues.includes("expired")
  ) {
    return "critical";
  }
  const worstProbe = (node.latency?.points ?? []).reduce(
    (max, pt) => Math.max(max, severity(pt)),
    0,
  );
  const memPct =
    node.mem_total > 0 ? (100 * node.mem_used) / node.mem_total : 0;
  if (
    issues.length > 0 ||
    worstProbe >= 2 ||
    node.cpu_percent >= 85 ||
    memPct >= 88
  ) {
    return "warning";
  }
  return "healthy";
}

function resolveNodeRoute(node: Node) {
  const points = node.latency?.points ?? [];
  const best = points
    .filter((p) => p.ok && Number.isFinite(p.latency_ms) && p.latency_ms >= 0)
    .sort((a, b) => a.latency_ms - b.latency_ms)[0];
  const routes = (node.route?.points ?? [])
    .map((point) => ({ name: point.name, ...routeLabels(point) }))
    .filter((point) => point.route || point.route_v6);
  const selected = routes.find((p) => p.name === best?.name) ?? routes[0];
  const fallback = node.route ? undefined : best;
  const { route, route_v6 } = selected ?? routeLabels(undefined, fallback);
  return { name: selected?.name ?? best?.name ?? "", v4: route, v6: route_v6 };
}

function CarrierLatencyPills({
  node,
  targets,
  compact = false,
}: {
  node: Node;
  targets: LatencyTarget[];
  compact?: boolean;
}) {
  const { t, i18n } = useTranslation();
  const points = node.latency?.points ?? [];
  const { name: routeTarget, v4, v6 } = resolveNodeRoute(node);
  const limit = compact ? 3 : 4;
  const shown = points.slice(0, limit);

  return (
    <div className="carrierHeatmap">
      <div className="carrierPillsRow">
        {shown.length > 0 ? (
          shown.map((pt) => {
            const sev = severity(pt);
            const label = targetDisplayName(pt.name, t);
            return (
              <span
                key={pt.name}
                className="carrierPill"
                data-severity={sev}
                title={pt.endpoint ? `${label} (${pt.endpoint})` : label}
              >
                <span className="carrierDot" />
                <span className="carrierName">{label}</span>
                <strong>
                  {pt.ok && Number.isFinite(pt.latency_ms) && pt.latency_ms >= 0
                    ? `${pt.latency_ms.toLocaleString(i18n.language, {
                        maximumFractionDigits: 0,
                      })}ms`
                    : t("latencyUI.unreachable")}
                </strong>
                {pt.loss_pct > 0 && (
                  <small title={t("latencyUI.tcpMethod")}>
                    {pt.loss_pct.toLocaleString(i18n.language, {
                      maximumFractionDigits: 0,
                    })}
                    %
                  </small>
                )}
              </span>
            );
          })
        ) : (
          <span className="fleetMissing">
            {t(
              node.latency_targets?.points.length === 0
                ? "latencyUI.disabled"
                : node.online
                  ? "latencyUI.pending"
                  : "latencyUI.unavailable",
            )}
          </span>
        )}
        {points.length > limit && (
          <span className="carrierOverflow">+{points.length - limit}</span>
        )}
      </div>
      <div className="carrierMetaRow">
        {(v4 || v6) && (
          <div
            className="fleetRoute"
            title={routeTarget ? targetDisplayName(routeTarget, t) : undefined}
          >
            <RouteTag short route={v4} />
            <V6RouteTag route={v4} routeV6={v6} />
          </div>
        )}
        <div className="carrierInspector">
          <LatencyCell node={node} targets={targets} />
        </div>
      </div>
    </div>
  );
}

function HostName({ node }: { node: Node }) {
  const { t } = useTranslation();
  const issues = kernelIssues(node);
  const kernels = kernelTotals([node]);
  const pending =
    node.pending_action === "delete" ? t("pendingDelete") : t("pendingDisable");
  const kernelLabel = issues.length
    ? issues
        .map((kernel) =>
          t("hostsUI.kernelState", {
            name: kernel.kernel_type,
            state: kernel.last_error?.trim() || t("stopped"),
          }),
        )
        .join(t("management.separator"))
    : t("dashboard.kernelRatio", kernels);
  const hasUnlock = hasNodeUnlock(node);

  return (
    <div className="fleetIdentity">
      <div className="fleetNameLine">
        <span
          className="fleetStatusDot"
          data-online={node.online}
          role="img"
          aria-label={t(node.online ? "online" : "offline")}
          title={t(node.online ? "online" : "offline")}
        />
        <Link className="fleetName" to={`/hosts/${node.id}`} title={node.name}>
          {node.name}
        </Link>
        {node.pending_action && (
          <Clock3
            size={12}
            className="fleetPending"
            role="img"
            aria-label={pending}
          >
            <title>{pending}</title>
          </Clock3>
        )}
      </div>
      <div className="fleetBadges">
        <HostRoleBadges node={node} compact />
        {hasUnlock && (
          <span className="fleetUnlockBadge">
            <Shield size={10} aria-hidden="true" />
            {t("dashboard.unlockBadge")}
          </span>
        )}
        {(issues.length > 0 || kernels.installed > 0) && (
          <Link
            className="fleetKernel"
            data-error={issues.length > 0}
            title={kernelLabel}
            aria-label={kernelLabel}
            to={`/hosts/${node.id}?tab=kernels`}
          >
            {issues.length > 0 && <CircleAlert size={11} aria-hidden="true" />}
            {t("dashboard.kernelRatio", kernels)}
          </Link>
        )}
      </div>
    </div>
  );
}

function LastSeen({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const timestamp = Date.parse(node.last_seen_at ?? "");
  if (!Number.isFinite(timestamp)) {
    if (node.pending_action) {
      return (
        <small>
          {t(
            node.pending_action === "delete"
              ? "pendingDelete"
              : "pendingDisable",
          )}
        </small>
      );
    }
    if (!node.enabled) return <small>{t("disabled")}</small>;
    if (hasConnected(node)) return <small>{t("offline")}</small>;
    return (
      <Link
        className="fleetDeploy"
        to={`/hosts/${node.id}?tab=overview&action=deploy`}
      >
        <Terminal size={12} aria-hidden="true" /> {t("dashboard.deployAgent")}
      </Link>
    );
  }
  const time = relativeTime(timestamp, i18n.language);
  return (
    <time
      className="fleetLastSeen"
      dateTime={node.last_seen_at ?? undefined}
      title={new Date(timestamp).toLocaleString(i18n.language)}
    >
      {t("dashboard.offlineLastSeen", { time })}
    </time>
  );
}

function HostLoad({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const meters = [
    {
      key: "cpu",
      value: Number.isFinite(node.cpu_percent) ? node.cpu_percent : null,
    },
    {
      key: "memory",
      value: node.mem_total > 0 ? (100 * node.mem_used) / node.mem_total : null,
    },
  ] as const;
  return (
    <div className="fleetLoad">
      {meters.map(({ key, value }) => (
        <div className="fleetMeter" data-metric={key} key={key}>
          <span>{t(key)}</span>
          <TrafficBar size="sm" label={t(key)} value={value ?? 0} max={100} />
          <span>
            {value === null
              ? t("hostsUI.unknown")
              : (Math.min(100, Math.max(0, value)) / 100).toLocaleString(
                  i18n.language,
                  { style: "percent" },
                )}
          </span>
        </div>
      ))}
    </div>
  );
}

function HostQuota({ node, now }: { node: Node; now: number }) {
  const { t, i18n } = useTranslation();
  const days = dueDays(Date.parse(node.expire_at ?? ""), now);
  const expired = days !== null && days <= 0;
  const urgency = expired
    ? "expired"
    : days !== null && days <= 7
      ? "soon"
      : "normal";
  return (
    <div className="fleetQuota">
      <div className="fleetQuotaText">
        <span>
          {bytes(node.traffic_used)} /{" "}
          {node.traffic_limit > 0 ? bytes(node.traffic_limit) : t("unlimited")}
        </span>
        {days !== null && node.expire_at && (
          <time
            className="fleetExpiry"
            data-expired={expired}
            data-urgency={urgency}
            dateTime={node.expire_at}
            title={new Date(node.expire_at).toLocaleString(i18n.language)}
          >
            {days < 0
              ? t("dashboard.overdueDays", { count: -days })
              : expired
                ? t("expired")
                : t("usersUI.display.daysLeft", { count: days })}
          </time>
        )}
      </div>
      <TrafficBar
        size="sm"
        label={t("dashboard.monthlyQuota")}
        value={node.traffic_used}
        max={node.traffic_limit}
      />
    </div>
  );
}

function HostHeatmapCard({
  node,
  targets,
  now,
}: {
  node: Node;
  targets: LatencyTarget[];
  now: number;
}) {
  const { t } = useTranslation();
  const tone = nodeHealthTone(node, now);
  return (
    <article className="heatHostCard" data-health={tone}>
      <div className="heatHostTop">
        <HostName node={node} />
        <Link
          className="heatInboundPill"
          to={`/inbounds?host=${node.id}`}
          title={t("inboundsDesc")}
        >
          {t("hostViews.inbounds", { count: node.inbound_count ?? 0 })}
        </Link>
      </div>

      <div className="heatCarrierSection">
        <CarrierLatencyPills node={node} targets={targets} />
      </div>

      <div className="heatTelemetryRow">
        <div className="heatLoadCol">
          {node.online ? <HostLoad node={node} /> : <LastSeen node={node} />}
        </div>
        <div className="heatRateCol">
          {node.online ? (
            <>
              <div className="fleetRates">
                <span>
                  <ArrowUp size={11} aria-label={t("upload")} />
                  {formatRate(node.up_rate)}
                </span>
                <span>
                  <ArrowDown size={11} aria-label={t("download")} />
                  {formatRate(node.down_rate)}
                </span>
              </div>
              <small className="heatConnText">
                {node.connections_unavailable
                  ? t("dashboard.connectionsUnavailable")
                  : t("dashboard.connections", {
                      count: node.active_connections,
                    })}
              </small>
            </>
          ) : (
            <span className="fleetMissing">{t("offline")}</span>
          )}
        </div>
      </div>

      <div className="heatHostFoot">
        <HostQuota node={node} now={now} />
      </div>
    </article>
  );
}

export function HostMatrixCard({
  nodes,
  targets,
  onProbeAll,
  probing = false,
}: {
  nodes: Node[];
  targets: LatencyTarget[];
  onProbeAll?: () => void;
  probing?: boolean;
}) {
  const { t, i18n } = useTranslation();
  const [choice, setChoice] = useState<Filter>("all");
  const [view, setView] = useState<HostOverviewMode>(() =>
    localStorage.getItem(viewStorageKey) === "table" ? "table" : "cards",
  );
  const selectView = (next: HostOverviewMode) => {
    setView(next);
    localStorage.setItem(viewStorageKey, next);
  };

  const choices = (Object.keys(filters) as Filter[]).filter(
    (filter) =>
      (filter !== "relay" && filter !== "residential") ||
      nodes.some((node) => node.node_role === filter),
  );
  const filter = choices.includes(choice) ? choice : "all";
  const now = Date.now();
  const annotated = nodes.map((node) => ({
    node,
    alert: hostIssues(node, now).length > 0,
  }));

  const countFor = (item: Filter) =>
    annotated.filter(
      ({ node, alert }) =>
        item === "all" ||
        (item === "online" && node.online) ||
        (item === "attention" && alert) ||
        node.node_role === item,
    ).length;

  const rows = annotated
    .filter(
      ({ node, alert }) =>
        filter === "all" ||
        (filter === "online" && node.online) ||
        (filter === "attention" && alert) ||
        node.node_role === filter,
    )
    .sort(
      (a, b) =>
        Number(b.alert) - Number(a.alert) ||
        Number(b.node.online) - Number(a.node.online) ||
        b.node.up_rate +
          b.node.down_rate -
          (a.node.up_rate + a.node.down_rate) ||
        a.node.name.localeCompare(b.node.name, i18n.language) ||
        a.node.id - b.node.id,
    );

  const maxVisible = view === "cards" ? 9 : 8;

  return (
    <Card className="fleetPanel" aria-labelledby="fleetTitle">
      <header className="fleetHead">
        <h2 id="fleetTitle">{t("dashboard.hostStatus")}</h2>
        <fieldset
          className="fleetFilters"
          aria-label={t("hostsUI.statusFilter")}
        >
          {choices.map((item) => (
            <button
              key={item}
              type="button"
              aria-pressed={item === filter}
              onClick={() => setChoice(item)}
            >
              {t(filters[item])}
              <span className="fleetFilterCount">{countFor(item)}</span>
            </button>
          ))}
        </fieldset>
        <div className="fleetHeadRight">
          {onProbeAll && (
            <Button
              className="sm fleetProbeBtn"
              disabled={probing}
              onClick={onProbeAll}
            >
              <Zap size={12} aria-hidden="true" />
              {t(probing ? "latencyUI.probing" : "dashboard.probeAll")}
            </Button>
          )}
          <fieldset className="overviewTabs" aria-label={t("management.view")}>
            <button
              type="button"
              aria-pressed={view === "cards"}
              onClick={() => selectView("cards")}
            >
              <LayoutGrid size={12} aria-hidden="true" />
              {t("dashboard.heatmapCards")}
            </button>
            <button
              type="button"
              aria-pressed={view === "table"}
              onClick={() => selectView("table")}
            >
              <List size={12} aria-hidden="true" />
              {t("dashboard.matrixTable")}
            </button>
          </fieldset>
          <Link className="fleetManage" to="/hosts">
            {t("dashboard.manageHosts")}
            <ArrowRight size={13} aria-hidden="true" />
          </Link>
        </div>
      </header>

      {!rows.length ? (
        <div className="fleetEmpty">
          {t(nodes.length ? "dashboard.noMatchingHosts" : "dashboard.noHosts")}
        </div>
      ) : view === "cards" ? (
        <div className="heatHostGrid">
          {rows.slice(0, maxVisible).map(({ node }) => (
            <HostHeatmapCard
              key={node.id}
              node={node}
              targets={targets}
              now={now}
            />
          ))}
        </div>
      ) : (
        <div className="fleetScroll">
          <table className="fleetMatrix" aria-labelledby="fleetTitle">
            <thead>
              <tr>
                {(
                  [
                    "dashboard.hostKernel",
                    "dashboard.statusLoad",
                    "dashboard.lineLatency",
                    "hostsUI.rate",
                    "dashboard.quotaExpiry",
                  ] as const
                ).map((key) => (
                  <th key={key} scope="col">
                    {t(key)}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.slice(0, maxVisible).map(({ node }) => (
                <tr key={node.id}>
                  <th scope="row">
                    <HostName node={node} />
                  </th>
                  <td>
                    {node.online ? (
                      <HostLoad node={node} />
                    ) : (
                      <LastSeen node={node} />
                    )}
                  </td>
                  <td>
                    <CarrierLatencyPills
                      node={node}
                      targets={targets}
                      compact
                    />
                  </td>
                  <td>
                    {node.online ? (
                      <div className="fleetRates">
                        <span>
                          <ArrowUp size={12} aria-label={t("upload")} />
                          {formatRate(node.up_rate)}
                        </span>
                        <span>
                          <ArrowDown size={12} aria-label={t("download")} />
                          {formatRate(node.down_rate)}
                        </span>
                      </div>
                    ) : (
                      <span className="fleetMissing">
                        {t("hostsUI.unknown")}
                      </span>
                    )}
                  </td>
                  <td>
                    <HostQuota node={node} now={now} />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {rows.length > maxVisible && (
        <footer className="fleetFoot">
          <Link to="/hosts">
            {t("dashboard.moreHosts", { count: rows.length - maxVisible })}
            <ArrowRight size={13} aria-hidden="true" />
          </Link>
        </footer>
      )}
    </Card>
  );
}
