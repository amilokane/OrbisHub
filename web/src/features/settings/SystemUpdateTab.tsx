import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertTriangle,
  ArrowRight,
  ArrowUpCircle,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  ExternalLink,
  LoaderCircle,
  RefreshCw,
  Server,
  Sparkles,
  Terminal,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { api, client } from "../../api";
import { appPath } from "../../appPath";
import { ConfirmDialog, CopyButton, ErrorState } from "../../components/common";
import { Badge, Button, Card, Input, Skeleton } from "../../components/ui";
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
  const [notesExpanded, setNotesExpanded] = useState(false);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const [batchTotal, setBatchTotal] = useState<number | null>(null);
  const [pending, setPending] = useState<"hub" | "agents">();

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
  const upgradeableAgents = data.agents.filter(
    (a) => a.online && a.supports_upgrade,
  );
  const upgradeableOutdated = data.agents.filter(
    (a) => a.online && a.outdated && a.supports_upgrade,
  );

  const heroState = data.check_error
    ? "error"
    : data.update_available
      ? "available"
      : "latest";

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

  const showNotesBody = data.update_available || notesExpanded;

  async function upgradeAllOutdated() {
    if (!upgradeableOutdated.length) return;
    setBatchTotal(upgradeableOutdated.length);
    try {
      const res = await api<{
        results: { node_name: string; status: string; message?: string }[];
      }>("fleet/upgrade-agents", "POST", {
        node_ids: upgradeableOutdated.map((a) => a.id),
        version: data.release_tag || "latest",
      });
      const okCount = res.results.filter((r) => r.status === "ok").length;
      const failCount = res.results.filter((r) => r.status === "failed").length;
      if (okCount > 0) {
        toast.success(t("systemUpdate.agentUpgrading"));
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
    <div className="updPage">
      {/* Top Hub Version Hero Banner */}
      <Card
        className="settingsCard updHeroCard"
        data-state={heroState}
        aria-labelledby="settings-update-hub-title"
      >
        <div className="updHeroTop">
          <div className="updHeroTitle">
            <span className={`updIconTile ${heroState}`}>
              {heroState === "error" ? (
                <AlertTriangle size={17} aria-hidden="true" />
              ) : heroState === "available" ? (
                <ArrowUpCircle size={17} aria-hidden="true" />
              ) : (
                <CheckCircle2 size={17} aria-hidden="true" />
              )}
            </span>
            <div>
              <div className="updTitleRow">
                <h2 id="settings-update-hub-title">
                  {t("systemUpdate.hubTitle")}
                </h2>
                {data.check_error ? (
                  <Badge className="danger">
                    {t("systemUpdate.checkFailed")}
                  </Badge>
                ) : data.update_available ? (
                  <Badge className="warning">
                    {t("systemUpdate.available")}
                  </Badge>
                ) : (
                  <Badge className="success">
                    <CheckCircle2 size={12} aria-hidden="true" />
                    {t("systemUpdate.upToDate")}
                  </Badge>
                )}
              </div>
              <p>{t("systemUpdate.hubDesc")}</p>
            </div>
          </div>

          <div className="updHeroActions">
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
                size={14}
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

        <dl className="updVersionGrid">
          <div className="updVersionBox">
            <dt>{t("systemUpdate.currentVersion")}</dt>
            <dd>
              <code className="updVersionNum">v{data.current_version}</code>
            </dd>
            <div className="updVersionSub">
              {shortCommit ? <code>{shortCommit}</code> : null}
              {shortCommit && buildDate ? <span>·</span> : null}
              {buildDate ? <span>{buildDate}</span> : null}
              {!shortCommit && !buildDate ? (
                <span>{t("systemUpdate.runningNow")}</span>
              ) : null}
            </div>
          </div>

          <div className="updVersionBox" data-highlight={data.update_available}>
            <dt>{t("systemUpdate.latestVersion")}</dt>
            <dd>
              {data.latest_version ? (
                <span className="updVersionDelta">
                  <code className="updVersionNum">v{data.latest_version}</code>
                  {data.update_available && (
                    <span className="updDeltaTag">
                      <ArrowRight size={12} aria-hidden="true" />
                      {t("systemUpdate.available")}
                    </span>
                  )}
                </span>
              ) : (
                <span className="updVersionUnknown">
                  {t("hostsUI.unknown")}
                </span>
              )}
            </dd>
            <div className="updVersionSub">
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

          <div className="updVersionBox">
            <dt>{t("systemUpdate.deployMode")}</dt>
            <dd className="updModeRow">
              <Badge>{data.deployment_mode}</Badge>
            </dd>
            <div className="updVersionSub">
              <span>
                {t(
                  data.can_self_upgrade
                    ? "systemUpdate.modeSelfUpgrade"
                    : "systemUpdate.modeHostCommand",
                )}
              </span>
            </div>
          </div>
        </dl>

        {restarting && (
          <output className="updStatusBanner info">
            <LoaderCircle size={15} className="updSpin" aria-hidden="true" />
            <span>{t("systemUpdate.waitingRestart")}</span>
          </output>
        )}

        {data.check_error && (
          <div className="updStatusBanner danger" role="alert">
            <AlertTriangle size={15} aria-hidden="true" />
            <div className="updBannerBody">
              <strong>{data.check_error}</strong>
              <small>
                {t("systemUpdate.proxyTip")}{" "}
                <Link to="/settings?tab=general" className="updInlineLink">
                  {t("settingsUI.tabs.general")}
                </Link>
              </small>
            </div>
          </div>
        )}
      </Card>

      {/* Release Notes & Host Upgrade Command */}
      {(data.release_notes || !data.can_self_upgrade) && (
        <div
          className={`updDetailGrid ${
            data.release_notes && !data.can_self_upgrade ? "twoCol" : ""
          }`}
        >
          {data.release_notes && (
            <Card className="settingsCard updPanelCard">
              <header className="updPanelHead">
                <div className="updPanelTitle">
                  <span className="updIconTile info sm">
                    <Sparkles size={15} aria-hidden="true" />
                  </span>
                  <div>
                    <h3>{t("systemUpdate.releaseNotes")}</h3>
                    <p>
                      {data.release_tag || `v${data.latest_version}`}
                      {publishedDate ? ` · ${publishedDate}` : ""}
                    </p>
                  </div>
                </div>
                {!data.update_available && (
                  <Button
                    className="ghost sm"
                    onClick={() => setNotesExpanded((v) => !v)}
                  >
                    {notesExpanded ? (
                      <ChevronUp size={14} aria-hidden="true" />
                    ) : (
                      <ChevronDown size={14} aria-hidden="true" />
                    )}
                    {t(
                      notesExpanded
                        ? "systemUpdate.collapseNotes"
                        : "systemUpdate.expandNotes",
                    )}
                  </Button>
                )}
              </header>
              {showNotesBody && (
                <pre className="updNotesBox">{data.release_notes}</pre>
              )}
            </Card>
          )}

          {!data.can_self_upgrade && (
            <Card className="settingsCard updPanelCard">
              <header className="updPanelHead">
                <div className="updPanelTitle">
                  <span className="updIconTile sm">
                    <Terminal size={15} aria-hidden="true" />
                  </span>
                  <div>
                    <h3>{t("systemUpdate.hostUpgradeCmd")}</h3>
                    <p>{t("systemUpdate.hostUpgradeHint")}</p>
                  </div>
                </div>
                <CopyButton value={data.upgrade_command} />
              </header>
              <pre className="updCmdBox">
                <code>{data.upgrade_command}</code>
              </pre>
            </Card>
          )}
        </div>
      )}

      {/* Node Agent Fleet Upgrade Card */}
      <Card
        className="settingsCard updPanelCard"
        aria-labelledby="settings-update-agents-title"
      >
        <header className="updPanelHead">
          <div className="updPanelTitle">
            <span className="updIconTile info">
              <Server size={16} aria-hidden="true" />
            </span>
            <div>
              <h2 id="settings-update-agents-title">
                {t("systemUpdate.agentsTitle")}
              </h2>
              <p>{t("systemUpdate.agentsDesc")}</p>
            </div>
          </div>

          <div className="updHeroActions">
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
        </header>

        <dl className="updStatStrip">
          <div className="updStatBox">
            <dt>{t("systemUpdate.statTotalHosts")}</dt>
            <dd>{data.agents.length}</dd>
          </div>
          <div className="updStatBox">
            <dt>{t("systemUpdate.statOnline")}</dt>
            <dd data-tone={onlineAgents.length > 0 ? "success" : undefined}>
              {onlineAgents.length}
            </dd>
          </div>
          <div className="updStatBox">
            <dt>{t("systemUpdate.statOutdated")}</dt>
            <dd data-tone={outdatedAgents.length > 0 ? "warning" : "success"}>
              {outdatedAgents.length}
            </dd>
          </div>
          <div className="updStatBox">
            <dt>{t("systemUpdate.statRemoteReady")}</dt>
            <dd>{upgradeableAgents.length}</dd>
          </div>
        </dl>

        {data.agents.length === 0 ? (
          <div className="updEmpty">
            <Server size={20} aria-hidden="true" />
            <p>{t("systemUpdate.noAgents")}</p>
          </div>
        ) : (
          <>
            <div className="updAgentToolbar">
              <fieldset
                className="updFilterPills"
                aria-label={t("systemUpdate.agentsTitle")}
              >
                {filterTabs.map((tab) => (
                  <button
                    type="button"
                    key={tab.id}
                    className="updFilterPill"
                    aria-pressed={agentFilter === tab.id}
                    onClick={() => setAgentFilter(tab.id)}
                  >
                    <span>{tab.label}</span>
                    <span className="updPillCount">{tab.count}</span>
                  </button>
                ))}
              </fieldset>
              {data.agents.length > 4 && (
                <Input
                  className="updAgentSearch"
                  value={agentQuery}
                  onChange={(e) => setAgentQuery(e.target.value)}
                  placeholder={t("systemUpdate.searchAgents")}
                />
              )}
            </div>

            {filteredAgents.length === 0 ? (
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
                      const formattedVer = formatAgentVersion(
                        agent.agent_version,
                      );
                      return (
                        <tr key={agent.id}>
                          <td>
                            <Link
                              to={`/hosts/${agent.id}`}
                              className="updHostLink"
                            >
                              <strong>{agent.name}</strong>
                              <code>#{agent.id}</code>
                            </Link>
                          </td>
                          <td>
                            <Badge className={agent.online ? "success" : ""}>
                              <span
                                className="updDot"
                                data-online={agent.online}
                                aria-hidden="true"
                              />
                              {t(agent.online ? "online" : "offline")}
                            </Badge>
                          </td>
                          <td>
                            <div className="updAgentVerCell">
                              <code>
                                {formattedVer || t("hostsUI.unknown")}
                              </code>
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
                              : t("offline")}
                          </td>
                          <td className="updColAction">
                            {agent.online && agent.supports_upgrade ? (
                              <Button
                                className={
                                  agent.outdated ? "primary sm" : "subtle sm"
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
          </>
        )}
      </Card>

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
