import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowUpCircle,
  CheckCircle2,
  Download,
  ExternalLink,
  FileText,
  HardDrive,
  LoaderCircle,
  RefreshCw,
  Server,
  Terminal,
  Trash2,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import {
  type CachedAssetInfo,
  type FleetOpResult,
  api,
  bytes,
  client,
} from "../../api";
import { appPath } from "../../appPath";
import { ConfirmDialog, CopyButton, ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Input,
  Select,
  Skeleton,
  SlideDrawer,
} from "../../components/ui";
import { relativeTime } from "../../relativeTime";
import "./update.css";

interface AgentUpgradeStatus {
  id: number;
  name: string;
  agent_version: string;
  online: boolean;
  supports_upgrade: boolean;
  outdated: boolean;
}

interface SystemUpdateInfo {
  current_version: string;
  commit: string;
  build_time: string;
  deployment_mode: string;
  can_self_upgrade: boolean;
  latest_version: string;
  release_tag: string;
  release_notes: string;
  published_at: string;
  release_url: string;
  update_available: boolean;
  upgrade_command: string;
  check_error?: string;
  agents: AgentUpgradeStatus[];
}

type AgentFilter = "all" | "outdated" | "current" | "offline";

function formatShortCommit(commit?: string): string {
  const c = (commit || "").trim();
  if (!c || c === "unknown") return "";
  return c.length > 8 ? c.slice(0, 8) : c;
}

function formatMetaDate(raw: string | undefined, locale: string): string {
  if (!raw || raw === "unknown") return "";
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return "";
  return d.toLocaleString(locale, {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function formatAgentVersion(v: string): string {
  const trimmed = (v || "").trim();
  if (!trimmed) return "";
  return trimmed.startsWith("v") ? trimmed : `v${trimmed}`;
}

export function SystemUpdateTab() {
  const { t, i18n } = useTranslation();
  const [restarting, setRestarting] = useState(false);
  const [agentFilter, setAgentFilter] = useState<AgentFilter>("all");
  const [agentQuery, setAgentQuery] = useState("");
  const [notesOpen, setNotesOpen] = useState(false);
  const [cmdOpen, setCmdOpen] = useState(false);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const [batchTotal, setBatchTotal] = useState<number | null>(null);
  const [pending, setPending] = useState<"hub" | "agents">();
  const [cacheComponent, setCacheComponent] = useState<
    "orbishub" | "singbox" | "xray"
  >("orbishub");
  const [cacheArch, setCacheArch] = useState<"amd64" | "arm64">("amd64");
  const [cacheVersion, setCacheVersion] = useState("");

  async function waitForRestart(expectedVersion?: string) {
    const deadline = Date.now() + 90000;
    for (let i = 0; i < 45 && mounted.current; i++) {
      await new Promise((resolve) =>
        setTimeout(resolve, Math.max(0, Math.min(2000, deadline - Date.now()))),
      );
      if (!mounted.current) return;
      try {
        const res = await fetch(appPath("/healthz"), {
          cache: "no-store",
          signal: AbortSignal.timeout(
            Math.max(1, Math.min(2000, deadline - Date.now())),
          ),
        });
        if (
          res.ok &&
          (!expectedVersion ||
            (await res.json()).version === expectedVersion) &&
          mounted.current
        ) {
          location.reload();
          return;
        }
      } catch {
        /* The Hub may still be restarting. */
      }
      if (Date.now() >= deadline) break;
    }
    if (mounted.current) {
      setRestarting(false);
      toast.error(t("systemUpdate.restartTimeout"));
    }
  }

  const info = useQuery({
    queryKey: ["system-update"],
    queryFn: () => api<SystemUpdateInfo>("system/update"),
    staleTime: 60000,
  });

  const checkNow = useMutation({
    mutationFn: () => api<SystemUpdateInfo>("system/update?force=1"),
    onSuccess: (data) => {
      client.setQueryData(["system-update"], data);
      if (data.check_error) {
        toast.error(data.check_error);
      } else if (data.update_available) {
        toast.success(
          t("systemUpdate.newVersionFound", { version: data.latest_version }),
        );
      } else {
        toast.success(t("systemUpdate.upToDate"));
      }
    },
    onError: (err) => toast.error(err.message),
  });

  const upgradeHub = useMutation({
    mutationFn: (target?: string) =>
      api<{ status: string; version: string }>("system/update", "POST", {
        version: target || "latest",
      }),
    onSuccess: (res) => {
      if (!mounted.current) return;
      setRestarting(true);
      toast.success(t("systemUpdate.restarting", { version: res.version }));
      void waitForRestart(res.version);
    },
    onError: (err) => toast.error(err.message),
  });

  const assetCacheQ = useQuery({
    queryKey: ["asset-cache"],
    queryFn: () =>
      api<{
        items: CachedAssetInfo[];
        total_bytes: number;
        max_bytes: number;
      }>("assets/cache"),
  });

  const prefetchAsset = useMutation({
    mutationFn: () =>
      api<CachedAssetInfo>("assets/cache/prefetch", "POST", {
        component: cacheComponent,
        version: cacheVersion.trim() || "latest",
        os: "linux",
        arch: cacheArch,
      }),
    onSuccess: (item) => {
      void client.invalidateQueries({ queryKey: ["asset-cache"] });
      toast.success(
        t("assetCache.prefetched", {
          component: item.component,
          version: item.version,
          arch: item.arch,
        }),
      );
    },
    onError: (err) => toast.error(err.message),
  });

  const clearAssetCache = useMutation({
    mutationFn: (query?: string) =>
      api<{ removed: number; skipped_in_use: number }>(
        query ? `assets/cache?${query}` : "assets/cache",
        "DELETE",
      ),
    onSuccess: (res) => {
      void client.invalidateQueries({ queryKey: ["asset-cache"] });
      toast.success(t("assetCache.cleared", { count: res.removed }));
    },
    onError: (err) => toast.error(err.message),
  });

  const upgradeAgent = useMutation({
    mutationFn: ({ id, version }: { id: number; version?: string }) =>
      api<{ status: string }>(`nodes/${id}/upgrade`, "POST", {
        version: version || "latest",
      }),
    onSuccess: () => {
      toast.success(t("systemUpdate.agentUpgrading"));
      setTimeout(() => {
        void client.invalidateQueries({ queryKey: ["system-update"] });
        void client.invalidateQueries({ queryKey: ["nodes"] });
      }, 4000);
    },
    onError: (err) => toast.error(err.message),
  });

  if (info.isPending) return <Skeleton />;
  if (info.error || !info.data) {
    return (
      <ErrorState
        error={info.error ?? new Error(t("failed"))}
        retry={info.refetch}
      />
    );
  }

  const data = info.data;
  const onlineAgents = data.agents.filter((a) => a.online);
  const outdatedAgents = data.agents.filter((a) => a.outdated);
  const currentAgents = data.agents.filter((a) => a.online && !a.outdated);
  const offlineAgents = data.agents.filter((a) => !a.online);
  const upgradeableOutdated = data.agents.filter(
    (a) => a.online && a.outdated && a.supports_upgrade,
  );

  const statusTone = data.check_error
    ? "danger"
    : data.update_available
      ? "warning"
      : "success";

  const shortCommit = formatShortCommit(data.commit);
  const buildDate = formatMetaDate(data.build_time, i18n.language);
  const publishedDate = formatMetaDate(data.published_at, i18n.language);
  const publishedTs = data.published_at
    ? Date.parse(data.published_at)
    : Number.NaN;
  const publishedRel = Number.isNaN(publishedTs)
    ? ""
    : relativeTime(publishedTs, i18n.language);

  const normalizedQuery = agentQuery.trim().toLowerCase();
  const filteredAgents = data.agents.filter((agent) => {
    if (agentFilter === "outdated" && !agent.outdated) return false;
    if (agentFilter === "current" && (!agent.online || agent.outdated)) {
      return false;
    }
    if (agentFilter === "offline" && agent.online) return false;
    if (normalizedQuery) {
      const hay = `${agent.name} ${agent.agent_version}`.toLowerCase();
      if (!hay.includes(normalizedQuery)) return false;
    }
    return true;
  });

  const showHostCmd =
    !data.can_self_upgrade &&
    Boolean(data.upgrade_command) &&
    (cmdOpen || data.update_available);

  async function upgradeAllOutdated() {
    if (!upgradeableOutdated.length) return;
    setBatchTotal(upgradeableOutdated.length);
    try {
      const res = await api<{
        results: FleetOpResult[];
      }>("fleet/upgrade-agents", "POST", {
        node_ids: upgradeableOutdated.map((a) => a.id),
        version: data.release_tag || "latest",
      });
      const okCount = res.results.filter((r) => r.status === "ok").length;
      const failCount = res.results.filter((r) => r.status === "failed").length;
      const skipped = res.results.filter(
        (result) => result.status === "skipped",
      );
      if (okCount > 0) {
        toast.success(t("systemUpdate.agentUpgrading"));
      }
      if (skipped.length) {
        toast.warning(t("fleet.skipped", { count: skipped.length }), {
          description: skipped
            .map(
              (result) =>
                `${result.node_name}: ${result.message || t("fleet.status.skipped")}`,
            )
            .join("; "),
        });
      }
      if (failCount > 0) {
        toast.error(
          res.results
            .filter((r) => r.status === "failed")
            .map((r) => `${r.node_name}: ${r.message}`)
            .join("; "),
        );
      }
      setTimeout(() => {
        void client.invalidateQueries({ queryKey: ["system-update"] });
        void client.invalidateQueries({ queryKey: ["nodes"] });
      }, 4000);
    } catch (err) {
      toast.error((err as Error).message);
    } finally {
      if (mounted.current) setBatchTotal(null);
    }
  }

  const filterTabs: { id: AgentFilter; label: string; count: number }[] = [
    {
      id: "all",
      label: t("systemUpdate.filterAll"),
      count: data.agents.length,
    },
    {
      id: "outdated",
      label: t("systemUpdate.filterOutdated"),
      count: outdatedAgents.length,
    },
    {
      id: "current",
      label: t("systemUpdate.filterCurrent"),
      count: currentAgents.length,
    },
    {
      id: "offline",
      label: t("systemUpdate.filterOffline"),
      count: offlineAgents.length,
    },
  ];

  return (
    <div className="settingsStack">
      {/* Top Flat Header Bar (Directly on canvas, zero nested box) */}
      <div className="settingsHeadBar">
        <div className="settingsHeadLeft">
          <span
            className="settingsStatusDot"
            data-tone={statusTone}
            aria-hidden="true"
          />
          <strong>{t("systemUpdate.hubTitle")}</strong>
          {data.check_error ? (
            <Badge className="danger">{t("systemUpdate.checkFailed")}</Badge>
          ) : data.update_available ? (
            <Badge className="warning">{t("systemUpdate.available")}</Badge>
          ) : (
            <Badge className="success">
              <CheckCircle2 size={12} aria-hidden="true" />
              {t("systemUpdate.upToDate")}
            </Badge>
          )}
        </div>

        <div className="settingsHeadActions">
          {data.release_notes && (
            <Button className="ghost sm" onClick={() => setNotesOpen(true)}>
              <FileText size={13} aria-hidden="true" />
              {t("systemUpdate.releaseNotes")}
            </Button>
          )}
          {!data.can_self_upgrade && data.upgrade_command && (
            <Button
              className="ghost sm"
              aria-expanded={showHostCmd}
              onClick={() => setCmdOpen((v) => !v)}
            >
              <Terminal size={13} aria-hidden="true" />
              {t("systemUpdate.hostUpgradeCmd")}
            </Button>
          )}
          {data.release_url && (
            <a
              href={data.release_url}
              target="_blank"
              rel="noreferrer"
              className="btn ghost sm"
            >
              <ExternalLink size={13} aria-hidden="true" />
              {t("systemUpdate.releaseLink")}
            </a>
          )}
          <Button
            className="subtle sm"
            disabled={batchTotal !== null || checkNow.isPending || restarting}
            onClick={() => checkNow.mutate()}
          >
            <RefreshCw
              size={13}
              className={checkNow.isPending ? "updSpin" : undefined}
              aria-hidden="true"
            />
            {t(
              checkNow.isPending
                ? "systemUpdate.checking"
                : "systemUpdate.checkNow",
            )}
          </Button>
          {data.can_self_upgrade && data.update_available && (
            <Button
              className="primary sm"
              disabled={
                batchTotal !== null || upgradeHub.isPending || restarting
              }
              onClick={() => setPending("hub")}
            >
              <ArrowUpCircle size={14} aria-hidden="true" />
              {t(
                restarting
                  ? "systemUpdate.waitingRestart"
                  : upgradeHub.isPending
                    ? "systemUpdate.upgrading"
                    : "systemUpdate.upgradeHub",
              )}
            </Button>
          )}
        </div>
      </div>

      {/* Standalone 4-Col 1px Connected Hairline Strip (Matches Dashboard KPI strip) */}
      <dl className="settingsMetricStrip">
        <div className="settingsMetricCell">
          <dt>{t("systemUpdate.currentVersion")}</dt>
          <dd>v{data.current_version}</dd>
          <div className="settingsMetricSub">
            {shortCommit ? <code>{shortCommit}</code> : null}
            {shortCommit && buildDate ? <span>·</span> : null}
            {buildDate ? (
              <span>{buildDate}</span>
            ) : !shortCommit ? (
              <span>{t("systemUpdate.runningNow")}</span>
            ) : null}
          </div>
        </div>

        <div className="settingsMetricCell">
          <dt>{t("systemUpdate.latestVersion")}</dt>
          <dd data-tone={data.update_available ? "warning" : undefined}>
            {data.latest_version
              ? `v${data.latest_version}`
              : t("hostsUI.unknown")}
          </dd>
          <div className="settingsMetricSub">
            {publishedDate ? (
              <span title={publishedDate}>
                {t("systemUpdate.publishedAt", {
                  time: publishedRel || publishedDate,
                })}
              </span>
            ) : data.check_error ? (
              <span>{t("systemUpdate.checkFailedHint")}</span>
            ) : (
              <span>GitHub Releases</span>
            )}
          </div>
        </div>

        <div className="settingsMetricCell">
          <dt>{t("systemUpdate.deployMode")}</dt>
          <dd>{data.deployment_mode}</dd>
          <div className="settingsMetricSub">
            <span>
              {t(
                data.can_self_upgrade
                  ? "systemUpdate.modeSelfUpgrade"
                  : "systemUpdate.modeHostCommand",
              )}
            </span>
          </div>
        </div>

        <div className="settingsMetricCell">
          <dt>{t("systemUpdate.agentsTitle")}</dt>
          <dd
            data-tone={
              outdatedAgents.length > 0
                ? "warning"
                : onlineAgents.length > 0
                  ? "success"
                  : undefined
            }
          >
            {onlineAgents.length} / {data.agents.length}
          </dd>
          <div className="settingsMetricSub">
            <span>
              {t("systemUpdate.statOnline")} · {outdatedAgents.length}{" "}
              {t("systemUpdate.outdated")}
            </span>
          </div>
        </div>
      </dl>

      {restarting && (
        <output className="settingsInlineNotice">
          <LoaderCircle size={14} className="updSpin" aria-hidden="true" />
          <span>{t("systemUpdate.waitingRestart")}</span>
        </output>
      )}

      {data.check_error && (
        <div className="settingsInlineNotice" data-tone="danger" role="alert">
          <AlertTriangle size={14} aria-hidden="true" />
          <span className="updNoticeText">
            <strong>{data.check_error}</strong>
            <span className="settingsHeadMeta">
              {" · "}
              {t("systemUpdate.proxyTip")}{" "}
              <Link to="/settings?tab=general" className="updInlineLink">
                {t("settingsUI.tabs.general")}
              </Link>
            </span>
          </span>
        </div>
      )}

      {showHostCmd && (
        <div className="updCmdPanel">
          <div className="updCmdHead">
            <span className="settingsHeadMeta">
              {t("systemUpdate.hostUpgradeHint")}
            </span>
            <CopyButton value={data.upgrade_command} />
          </div>
          <pre className="updCmdBox">
            <code>{data.upgrade_command}</code>
          </pre>
        </div>
      )}

      {/* Flat Agent Version Table directly on canvas (Matches Dashboard Host Matrix) */}
      <section className="updFleetSection" aria-labelledby="upd-agents-heading">
        <div className="updFleetHead">
          <div className="updFleetLeft">
            <h2 id="upd-agents-heading">{t("systemUpdate.agentsTitle")}</h2>
            {data.agents.length > 3 && (
              <fieldset
                className="updFilterTabs"
                aria-label={t("systemUpdate.agentsTitle")}
              >
                {filterTabs.map((tab) => (
                  <button
                    type="button"
                    key={tab.id}
                    className="updFilterTab"
                    aria-pressed={agentFilter === tab.id}
                    onClick={() => setAgentFilter(tab.id)}
                  >
                    <span>{tab.label}</span>
                    <span className="updTabCount">{tab.count}</span>
                  </button>
                ))}
              </fieldset>
            )}
          </div>

          <div className="settingsHeadActions">
            {data.agents.length > 4 && (
              <Input
                className="updAgentSearch"
                value={agentQuery}
                onChange={(e) => setAgentQuery(e.target.value)}
                placeholder={t("systemUpdate.searchAgents")}
              />
            )}
            {batchTotal !== null && (
              <Badge className="info">
                <LoaderCircle
                  size={12}
                  className="updSpin"
                  aria-hidden="true"
                />
                {t("systemUpdate.upgrading")} ({batchTotal})
              </Badge>
            )}
            {(batchTotal !== null || upgradeableOutdated.length > 0) && (
              <Button
                className="primary sm"
                disabled={batchTotal !== null || upgradeAgent.isPending}
                onClick={() => setPending("agents")}
              >
                <ArrowUpCircle size={14} aria-hidden="true" />
                {t("systemUpdate.upgradeAllAgents", {
                  count: upgradeableOutdated.length,
                })}
              </Button>
            )}
          </div>
        </div>

        {data.agents.length === 0 ? (
          <div className="updEmpty">
            <Server size={18} aria-hidden="true" />
            <p>{t("systemUpdate.noAgents")}</p>
          </div>
        ) : filteredAgents.length === 0 ? (
          <div className="updEmpty">
            <p>{t("systemUpdate.noMatchingAgents")}</p>
          </div>
        ) : (
          <div className="updAgentTableWrap">
            <table
              className="updAgentTable"
              aria-label={t("systemUpdate.agentsTitle")}
            >
              <thead>
                <tr>
                  <th scope="col">{t("systemUpdate.colHost")}</th>
                  <th scope="col">{t("systemUpdate.colOnline")}</th>
                  <th scope="col">{t("systemUpdate.colVersion")}</th>
                  <th scope="col">{t("systemUpdate.colCapability")}</th>
                  <th scope="col" className="updColAction">
                    {t("systemUpdate.colAction")}
                  </th>
                </tr>
              </thead>
              <tbody>
                {filteredAgents.map((agent) => {
                  const isUpgradingThis =
                    upgradeAgent.isPending &&
                    upgradeAgent.variables?.id === agent.id;
                  const formattedVer = formatAgentVersion(agent.agent_version);
                  return (
                    <tr key={agent.id}>
                      <td>
                        <Link to={`/hosts/${agent.id}`} className="updHostLink">
                          <span
                            className="updDot"
                            data-online={agent.online}
                            aria-hidden="true"
                          />
                          <strong>{agent.name}</strong>
                          <code>#{agent.id}</code>
                        </Link>
                      </td>
                      <td>
                        <span className="updStatusText">
                          {t(agent.online ? "online" : "offline")}
                        </span>
                      </td>
                      <td>
                        <div className="updAgentVerCell">
                          <code>{formattedVer || t("hostsUI.unknown")}</code>
                          {agent.online &&
                            (agent.outdated ? (
                              <Badge className="warning">
                                {t("systemUpdate.outdated")}
                              </Badge>
                            ) : formattedVer ? (
                              <Badge className="success">
                                {t("systemUpdate.upToDate")}
                              </Badge>
                            ) : null)}
                        </div>
                      </td>
                      <td className="updCapCell">
                        {agent.online
                          ? agent.supports_upgrade
                            ? t("systemUpdate.capRemote")
                            : t("systemUpdate.agentManualHint")
                          : "—"}
                      </td>
                      <td className="updColAction">
                        {agent.online && agent.supports_upgrade ? (
                          <Button
                            className={
                              agent.outdated ? "primary sm" : "ghost sm"
                            }
                            disabled={
                              batchTotal !== null || upgradeAgent.isPending
                            }
                            onClick={() =>
                              upgradeAgent.mutate({
                                id: agent.id,
                                version: data.release_tag || "latest",
                              })
                            }
                          >
                            <ArrowUpCircle size={13} aria-hidden="true" />
                            {t(
                              isUpgradingThis
                                ? "systemUpdate.upgrading"
                                : agent.outdated
                                  ? "systemUpdate.upgradeAgent"
                                  : "systemUpdate.redeployAgent",
                            )}
                          </Button>
                        ) : (
                          <span className="updMutedDash">—</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {/* Hub Verified Asset Cache (Batch G) */}
      <section className="updFleetSection" aria-labelledby="upd-cache-heading">
        <div className="updFleetHead">
          <div className="updFleetLeft">
            <h2 id="upd-cache-heading">
              <HardDrive
                size={15}
                aria-hidden="true"
                style={{ verticalAlign: "-2px", marginRight: 6 }}
              />
              {t("assetCache.title")}
            </h2>
            {assetCacheQ.data && (
              <Badge>
                {bytes(assetCacheQ.data.total_bytes)} /{" "}
                {bytes(assetCacheQ.data.max_bytes)}
              </Badge>
            )}
          </div>
          <div className="settingsHeadActions">
            <Select
              aria-label={t("assetCache.component")}
              value={cacheComponent}
              onChange={(e) =>
                setCacheComponent(
                  e.target.value as "orbishub" | "singbox" | "xray",
                )
              }
            >
              <option value="orbishub">OrbisHub Agent</option>
              <option value="singbox">sing-box</option>
              <option value="xray">Xray</option>
            </Select>
            <Select
              aria-label={t("assetCache.arch")}
              value={cacheArch}
              onChange={(e) =>
                setCacheArch(e.target.value as "amd64" | "arm64")
              }
            >
              <option value="amd64">linux/amd64</option>
              <option value="arm64">linux/arm64</option>
            </Select>
            <Input
              value={cacheVersion}
              onChange={(e) => setCacheVersion(e.target.value)}
              placeholder={t("assetCache.versionPlaceholder")}
              style={{ width: 120 }}
            />
            <Button
              className="primary sm"
              disabled={prefetchAsset.isPending}
              onClick={() => prefetchAsset.mutate()}
            >
              <Download size={13} aria-hidden="true" />
              {t(
                prefetchAsset.isPending
                  ? "assetCache.prefetching"
                  : "assetCache.prefetch",
              )}
            </Button>
            {(assetCacheQ.data?.items.length ?? 0) > 0 && (
              <Button
                className="ghost sm"
                disabled={clearAssetCache.isPending}
                onClick={() => clearAssetCache.mutate(undefined)}
              >
                <Trash2 size={13} aria-hidden="true" />
                {t("assetCache.clearAll")}
              </Button>
            )}
          </div>
        </div>
        <small className="muted">{t("assetCache.desc")}</small>
        {(assetCacheQ.data?.items.length ?? 0) === 0 ? (
          <div className="updEmpty">
            <p>{t("assetCache.empty")}</p>
          </div>
        ) : (
          <div className="updAgentTableWrap">
            <table className="updAgentTable" aria-label={t("assetCache.title")}>
              <thead>
                <tr>
                  <th scope="col">{t("assetCache.component")}</th>
                  <th scope="col">{t("version")}</th>
                  <th scope="col">{t("assetCache.arch")}</th>
                  <th scope="col">{t("assetCache.size")}</th>
                  <th scope="col">SHA-256</th>
                  <th scope="col" className="updColAction">
                    {t("systemUpdate.colAction")}
                  </th>
                </tr>
              </thead>
              <tbody>
                {(assetCacheQ.data?.items ?? []).map((item) => (
                  <tr
                    key={`${item.component}-${item.version}-${item.os}-${item.arch}`}
                  >
                    <td>
                      <strong>{item.component}</strong>
                    </td>
                    <td>
                      <code>{item.version}</code>
                    </td>
                    <td>
                      {item.os}/{item.arch}
                    </td>
                    <td>{bytes(item.size)}</td>
                    <td>
                      <code title={item.sha256}>
                        {item.sha256.slice(0, 16)}…
                      </code>
                    </td>
                    <td className="updColAction">
                      <Button
                        className="ghost sm"
                        aria-label={t("remove")}
                        disabled={clearAssetCache.isPending}
                        onClick={() =>
                          clearAssetCache.mutate(
                            `component=${encodeURIComponent(item.component)}&version=${encodeURIComponent(item.version)}&os=${encodeURIComponent(item.os)}&arch=${encodeURIComponent(item.arch)}`,
                          )
                        }
                      >
                        <Trash2 size={13} aria-hidden="true" />
                      </Button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {notesOpen && data.release_notes && (
        <SlideDrawer
          title={t("systemUpdate.releaseNotes")}
          subtitle={`${data.release_tag || `v${data.latest_version}`}${publishedDate ? ` · ${publishedDate}` : ""}`}
          width={560}
          onClose={() => setNotesOpen(false)}
        >
          <pre className="updNotesBox">{data.release_notes}</pre>
        </SlideDrawer>
      )}

      {pending && (
        <ConfirmDialog
          variant="danger"
          title={t(
            pending === "hub"
              ? "systemUpdate.upgradeHub"
              : "systemUpdate.agentsTitle",
          )}
          message={t(
            pending === "hub"
              ? "systemUpdate.confirmHub"
              : "systemUpdate.confirmAgents",
            { version: data.latest_version, count: upgradeableOutdated.length },
          )}
          confirmLabel={
            pending === "hub"
              ? t("systemUpdate.upgradeHub")
              : t("systemUpdate.upgradeAllAgents", {
                  count: upgradeableOutdated.length,
                })
          }
          onClose={() => setPending(undefined)}
          onConfirm={() => {
            setPending(undefined);
            if (pending === "hub") upgradeHub.mutate(data.release_tag);
            else void upgradeAllOutdated();
          }}
        />
      )}
    </div>
  );
}
