import { queryOptions, useMutation, useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import {
  AlertCircle,
  Cable,
  ChevronRight,
  Cpu,
  Gauge,
  History,
  Layers3,
  ListTree,
  MemoryStick,
  Network,
  RefreshCw,
  RotateCcw,
  Shuffle,
  SlidersHorizontal,
  Terminal,
  Unplug,
} from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type Node,
  type Settings,
  api,
  bytes,
  client,
  useResource,
} from "../../api";
import { appPath } from "../../appPath";
import { CopyButton, SectionCard } from "../../components/common";
import { Badge, Button, Select, Skeleton } from "../../components/ui";
import type { Key } from "../../i18n";
import { LinkTest } from "./LinkTest";
import {
  type ArchiveEdit,
  NetworkDiagnostics,
  TuningProfiles,
  profiles,
} from "./TuningProfiles";
import "./tuning.css";

type JobState =
  | "queued"
  | "running"
  | "awaiting_confirm"
  | "applied"
  | "unchanged"
  | "rolled_back"
  | "failed"
  | "cancelled"
  | "unconfirmed";
type Action = "apply" | "rollback" | "cancel";
type Job = {
  recovery_pending?: boolean;
  mode?: string;
  id: string;
  action: Action;
  state: JobState;
  message?: string;
  changes?: { key: string; before: string; after: string }[];
  started_at: number;
  finished_at?: number;
  admin?: string;
};
type PortHopRule = {
  listen_port: number;
  port_ranges: string[];
};
type Plan = {
  plan_id: string;
  findings?: { item: string; result: string }[];
  mode: string;
  changes: NonNullable<Job["changes"]> | null;
  message?: string;
  expires_at: number;
};
export type Options = {
  mode: string;
  algorithm?: string;
  queue?: string;
  rate_mbps?: number;
  archive_id?: string;
};
export type Status = {
  archives?: { id: string; name: string; created_at: number }[];
  plans?: boolean;
  diagnostic?: string;
  docker?: boolean;
  updating?: boolean;
  managed_cc?: string;
  last_upgrade?: string;
  supported: boolean;
  writable: boolean;
  helper_version?: string;
  reason?: string;
  can_rollback: boolean;
  port_hop_backend?: string;
  port_hops?: PortHopRule[];
  current?: Job;
  snapshot?: {
    kernel: string;
    queue_policy?: string;
    queue_choices?: string[];
    counters?: Record<string, number>;
    delta?: Record<string, number>;
    udp_ports?: number;
    interval?: number;
    bbr_version?: string;
    bbr_module?: boolean;
    active_tcp?: Record<string, number> | null;
    children?: Record<string, number>;
    parameters?: Record<string, string>;
    sample_time?: number;
    interface: string;
    congestion: string;
    default_qdisc: string;
    active_qdisc: string;
    available: string[] | null;
    memory_bytes: number;
  };
};

function working(job?: Job) {
  return !!job && ["queued", "running", "awaiting_confirm"].includes(job.state);
}

export function hostTuningStatusOptions(node: Node) {
  const path = `nodes/${node.id}/tuning`;
  return queryOptions({
    queryKey: [path],
    queryFn: () => api<Status>(path),
    enabled: node.online && node.enabled && !node.pending_action,
    retry: false,
    staleTime: 30000,
  });
}

const stateTone: Record<JobState, string> = {
  queued: "info",
  running: "info",
  awaiting_confirm: "warning",
  applied: "success",
  unchanged: "",
  rolled_back: "success",
  failed: "issue",
  cancelled: "",
  unconfirmed: "warning",
};

const reasons: Record<string, Key> = {
  "UDP buffer changes use interval error counts.": "tuning.udpAdvice",
  "preview expired": "tuning.expired",
  "Custom congestion control retained.": "tuning.customCC",
  socket_missing: "tuning.socket_missing",
  socket_denied: "tuning.socket_denied",
  socket_refused: "tuning.socket_refused",
  socket_unavailable: "tuning.socket_unavailable",
  node_disabled: "tuning.disconnected",
  node_offline: "tuning.disconnected",
  agent_upgrade_required: "tuning.updateAgent",
  agent_unavailable: "tuning.agentUnavailable",
  "Linux hosts only": "tuning.linuxOnly",
  "Host tuning helper is not connected": "tuning.helperHint",
  "operation is no longer cancellable": "tuning.cannotCancel",
  "Verified and saved.": "tuning.verified",
  "TCP buffers retained: no stable paired delivery-rate/RTT sample or insufficient memory.":
    "tuning.buffersRetained",
  "TCP buffers retained: kernel limits unavailable.": "tuning.noBufferLimits",
  "Bandwidth limit retained.": "tuning.rateRetained",
  "BBR unavailable in this kernel.": "tuning.bbrUnavailable",
  "Existing queue configuration preserved.": "tuning.queueRetained",
  "Lost Hub confirmation; restored previous host settings.":
    "tuning.autoRestored",
  "Hub confirmation timed out; previous settings restored.":
    "tuning.autoRestored",
  "Restored and verified the previous host settings.": "tuning.restoreVerified",
  "Restored and verified the previous settings.": "tuning.restoreVerified",
  "Cancelled and restored the previous settings.": "tuning.cancelRestored",
};

function formatJobMessage(message: string, t: TFunction) {
  return message
    .split(/(?<=\.)\s+/)
    .map((part) => {
      if (reasons[part]) return t(reasons[part]);
      const measured =
        /^Passive TCP measurements: ([\d.]+) Mbit\/s, ([\d.]+) ms RTT\.$/.exec(
          part,
        );
      if (measured)
        return t("tuning.measured", {
          rate: measured[1],
          rtt: measured[2],
        });
      const target = /^Buffer target (\d+) bytes\.$/.exec(part);
      if (target)
        return t("tuning.bufferTarget", {
          size: bytes(Number(target[1])),
        });
      return part;
    })
    .join(" ");
}

function changeReason(key: string, mode: string): Key {
  if (mode === "restore") return "tuning.reasonRestore";
  if (key === "net.ipv4.tcp_congestion_control") return "tuning.reasonCC";
  if (key.startsWith("interface.") || key === "net.core.default_qdisc")
    return mode === "queue" ? "tuning.queueScope" : "tuning.reasonFQ";
  if (mode === "udp") return "tuning.reasonUDP";
  switch (key) {
    case "net.core.somaxconn":
    case "net.ipv4.tcp_max_syn_backlog":
    case "net.core.netdev_max_backlog":
      return "tuning.reasonBacklog";
    case "net.ipv4.tcp_slow_start_after_idle":
      return "tuning.reasonIdle";
    case "net.ipv4.tcp_mtu_probing":
      return "tuning.reasonMTU";
    case "net.ipv4.tcp_window_scaling":
    case "net.ipv4.tcp_moderate_rcvbuf":
      return "tuning.reasonWindows";
    default:
      return "tuning.reasonBuffer";
  }
}

function JobSummary({ job }: { job: Job }) {
  const { t, i18n } = useTranslation();
  const [diffOpen, setDiffOpen] = useState(false);
  const formatTime = (unix: number) =>
    new Date(unix * 1000).toLocaleString(i18n.language);
  const changeCount = job.changes?.length ?? 0;

  return (
    <div className="tuningJob">
      <div className="tuningJobHead">
        <strong>{t(`tuning.action.${job.action}`)}</strong>
        <Badge className={stateTone[job.state]}>
          {t(`tuning.state.${job.state}`)}
        </Badge>
        {job.admin && <small>{job.admin}</small>}
        <small className="tuningJobTime">
          {t("tuning.started", { time: formatTime(job.started_at) })}
          {!!job.finished_at &&
            ` · ${t("tuning.finished", { time: formatTime(job.finished_at) })}`}
        </small>
      </div>
      {job.message && <p>{formatJobMessage(job.message, t)}</p>}
      {changeCount > 0 && (
        <div className="tuningDiffWrap">
          <button
            type="button"
            className="tuningDiffToggle"
            aria-expanded={diffOpen}
            onClick={() => setDiffOpen((open) => !open)}
          >
            <ChevronRight
              size={14}
              className={diffOpen ? "isExpanded" : undefined}
              aria-hidden="true"
            />
            {diffOpen
              ? t("hostDetail.tuning.hideDiff")
              : t("hostDetail.tuning.showDiff", { count: changeCount })}
          </button>
          {diffOpen && job.changes && (
            <table className="tuningDiff">
              <thead>
                <tr>
                  <th scope="col">{t("tuning.parameter")}</th>
                  <th scope="col">{t("tuning.before")}</th>
                  <th scope="col">{t("tuning.after")}</th>
                </tr>
              </thead>
              <tbody>
                {job.changes.map((change) => (
                  <tr key={change.key}>
                    <th scope="row">{change.key}</th>
                    <td>
                      <del>{change.before || "—"}</del>
                    </td>
                    <td>
                      <ins>{change.after || "—"}</ins>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      )}
    </div>
  );
}

function TuningSpecs({
  snapshot,
}: { snapshot: NonNullable<Status["snapshot"]> }) {
  const { t } = useTranslation();
  const congestion = snapshot.congestion?.toUpperCase();
  const bbr =
    snapshot.available?.includes("bbr") || snapshot.congestion === "bbr";
  const counts = (items: Record<string, number>) =>
    Object.entries(items)
      .map(([key, n]) => `${key} × ${n}`)
      .join(" · ");
  const facts = [
    {
      label: "BBR",
      value: bbr
        ? snapshot.bbr_version
          ? `v${snapshot.bbr_version} · tcp_bbr`
          : `${t("tuning.bbrReady")} · ${t("tuning.versionUnknown")}`
        : snapshot.bbr_module
          ? t("tuning.moduleReady")
          : t("tuning.noBBR"),
      icon: Gauge,
    },
    {
      label: t("tuning.activeTCP"),
      value: snapshot.active_tcp
        ? counts(snapshot.active_tcp) || t("tuning.noSamples")
        : t("tuning.sampleError"),
      icon: Cable,
    },
    {
      label: t("tuning.children"),
      value: counts(snapshot.children ?? {}),
      icon: ListTree,
    },
    { label: t("tuning.kernel"), value: snapshot.kernel, icon: Cpu },
    { label: t("tuning.interface"), value: snapshot.interface, icon: Network },
    {
      label: t("tuning.congestion"),
      value:
        congestion === "BBR" ? (
          <Badge className="success">
            <b />
            {congestion}
          </Badge>
        ) : (
          congestion
        ),
      icon: Gauge,
    },
    {
      label: t("tuning.defaultQueue"),
      value: snapshot.default_qdisc,
      icon: Layers3,
    },
    {
      label: t("tuning.activeQueue"),
      value: snapshot.queue_policy || snapshot.active_qdisc,
      icon: ListTree,
    },
    {
      label: t("hostDetail.tuning.totalMemory"),
      value:
        snapshot.memory_bytes > 0 ? bytes(snapshot.memory_bytes) : undefined,
      icon: MemoryStick,
    },
  ];
  return (
    <div className="tuningSpecs">
      <dl className="tuningFacts">
        {facts.map(({ icon: Icon, label, value }) => (
          <div key={label}>
            <dt>
              <Icon size={13} aria-hidden="true" />
              {label}
            </dt>
            <dd>{value || "—"}</dd>
          </div>
        ))}
      </dl>
      <NetworkDiagnostics snapshot={snapshot} />
      {snapshot.parameters && (
        <details>
          <summary>{t("tuning.params")}</summary>
          <table className="tuningDiff">
            <tbody>
              {Object.entries(snapshot.parameters).map(([key, v]) => (
                <tr key={key}>
                  <th>{key}</th>
                  <td>{v}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </details>
      )}
      {!!snapshot.available?.length && (
        <small>
          {t("tuning.available")}: {snapshot.available.join(" · ")}
        </small>
      )}
    </div>
  );
}

export function HostTuningCard({ node }: { node: Node }) {
  const settings = useResource<Settings>("settings");
  const base =
    settings.data?.hub_public_url?.trim().replace(/\/+$/, "") ||
    `${location.origin}${appPath("")}`;
  const installCommand = `curl -fsSLg '${base.replace(/'/g, "'\\''")}/install/agent.sh' | sudo bash`;
  const { t } = useTranslation();
  const [historyOpen, setHistoryOpen] = useState(false);
  const [showAllRecords, setShowAllRecords] = useState(false);
  const [syncingPortHops, setSyncingPortHops] = useState(false);
  const path = `nodes/${node.id}/tuning`;
  const historyPath = `${path}/history`;
  const connected = node.online && node.enabled && !node.pending_action;
  const history = useQuery({
    queryKey: [historyPath],
    queryFn: () => api<Job[]>(historyPath),
    refetchInterval: (q) => (working(q.state.data?.[0]) ? 2000 : 30000),
  });
  const status = useQuery({
    ...hostTuningStatusOptions(node),
    refetchInterval: (q) =>
      working(q.state.data?.current) || working(history.data?.[0])
        ? 2000
        : 30000,
  });
  const [plan, setPlan] = useState<Plan>();
  const [mode, setMode] = useState<(typeof profiles)[number]>("smart");
  const archive = useMutation({
    mutationFn: (change: ArchiveEdit) =>
      api<Status>(`${path}/archives`, "POST", change),
    onMutate: () => setPlan(undefined),
    onSuccess: (data) => {
      client.setQueryData([path], data);
      toast.success(t("tuning.archiveUpdated"));
    },
    onError: (error) => toast.error(error.message),
  });
  const [algorithm, setAlgorithm] = useState("cubic");
  const action = useMutation({
    mutationFn: (kind: Action | Plan) =>
      typeof kind === "string"
        ? api<Job>(kind === "apply" ? path : `${path}/${kind}`, "POST")
        : api<Job>(`${path}/apply-plan`, "POST", { plan_id: kind.plan_id }),
    onSuccess: (job) => {
      setPlan(undefined);
      client.setQueryData<Job[]>([historyPath], (old) => [
        job,
        ...(old ?? []).filter((r) => r.id !== job.id),
      ]);
    },
    onSettled: () => {
      void client.invalidateQueries({ queryKey: [historyPath] });
      void client.invalidateQueries({ queryKey: [path] });
    },
  });

  const preview = useMutation({
    mutationFn: (opts: Options) => api<Plan>(`${path}/preview`, "POST", opts),
    onMutate: () => {
      setPlan(undefined);
      action.reset();
    },
    onSuccess: (next, opts) => {
      if (
        opts.mode === "congestion" &&
        opts.algorithm === "bbr" &&
        next.changes?.length
      )
        action.mutate(next);
      else setPlan(next);
    },
  });
  const records =
    history.data ?? (status.data?.current ? [status.data.current] : []);
  const latest = records[0] ?? status.data?.current;
  const busy =
    archive.isPending ||
    preview.isPending ||
    action.isPending ||
    working(latest) ||
    working(status.data?.current);
  const current = connected && !status.error ? status.data : undefined;
  const snapshot = current?.snapshot;
  const writable = Boolean(current?.supported && current.writable);
  const needsHelper =
    current?.reason === "Host tuning helper is not connected" ||
    current?.diagnostic?.startsWith("socket_");
  const algorithms = (snapshot?.available ?? []).filter(
    (item) => ["cubic", "reno"].includes(item) && item !== snapshot?.congestion,
  );
  const choice = algorithms.includes(algorithm) ? algorithm : algorithms[0];
  const bbr = snapshot?.congestion === "bbr";
  const agentVersion = node.agent_version?.replace(/^v/, "").trim();
  const helperVersion = current?.helper_version?.replace(/^v/, "").trim();
  const helperOutdated =
    writable &&
    !!agentVersion &&
    !!helperVersion &&
    helperVersion !== agentVersion;

  const visibleRecords = showAllRecords ? records : records.slice(0, 3);
  const hiddenCount = Math.max(0, records.length - 3);

  return (
    <div className="hostTuning">
      <SectionCard
        compact
        icon={<SlidersHorizontal size={16} />}
        title={t("tuning.ccTitle")}
        className="tuningPanel tuningMain"
        actions={
          <Button
            className="sm ghost"
            disabled={!connected || status.isFetching}
            onClick={() => status.refetch()}
          >
            <RefreshCw
              size={13}
              aria-hidden="true"
              className={status.isFetching ? "uiSpin" : undefined}
            />
            {t("refresh")}
          </Button>
        }
      >
        {!connected ? (
          <div className="tuningNotice">
            <Unplug size={18} aria-hidden="true" />
            <p>{t("tuning.disconnected")}</p>
          </div>
        ) : status.isPending ? (
          <Skeleton />
        ) : status.error ? (
          <div className="tuningNotice danger" role="alert">
            <AlertCircle size={18} aria-hidden="true" />
            {status.error.message}
          </div>
        ) : (
          <>
            {needsHelper ? (
              <section className="tuningSetup">
                <h3>
                  <Terminal size={16} aria-hidden="true" />
                  {t("hostDetail.tuning.setup")}
                </h3>
                {current?.diagnostic && (
                  <p>
                    {t(
                      reasons[current.diagnostic] ??
                        "tuning.socket_unavailable",
                    )}
                  </p>
                )}
                <p>
                  {t(
                    current?.docker
                      ? "tuning.dockerSetup"
                      : "tuning.systemdInstall",
                  )}
                </p>
                {!current?.docker && (
                  <div className="tuningCommand">
                    <span aria-hidden="true">$</span>
                    <code>{installCommand}</code>
                    <CopyButton value={installCommand} />
                  </div>
                )}
              </section>
            ) : current && (current.reason || !current.supported) ? (
              <div className="tuningNotice">
                <Cable size={18} aria-hidden="true" />
                <p>
                  {!current.reason
                    ? t("tuning.unsupported")
                    : reasons[current.reason]
                      ? t(reasons[current.reason])
                      : current.reason}
                </p>
              </div>
            ) : null}
            {helperOutdated && current?.docker && (
              <p className="tuningNotice">
                {t("tuning.dockerUpgrade", {
                  agent: agentVersion,
                  helper: helperVersion,
                })}
              </p>
            )}
            {helperOutdated && !current?.docker && (
              <section className="tuningSetup">
                <h3>
                  <Terminal size={16} aria-hidden="true" />
                  {t("tuning.helperOutdatedTitle")}
                </h3>
                <p>
                  {t("tuning.helperOutdatedDesc", {
                    helper: helperVersion || "—",
                    agent: agentVersion,
                  })}
                </p>
                <div className="tuningCommand">
                  <span aria-hidden="true">$</span>
                  <code>{installCommand}</code>
                  <CopyButton value={installCommand} />
                </div>
              </section>
            )}
            {snapshot && <TuningSpecs snapshot={snapshot} />}
            {snapshot?.sample_time && (
              <small className="muted">
                {t("tuning.sampledAt", {
                  time: new Date(snapshot.sample_time * 1000).toLocaleString(),
                })}
              </small>
            )}
            {current?.helper_version && (
              <div className="tuningStatusLine">
                <span>
                  {t("tuning.helper")} · {helperVersion}
                </span>
                <span>
                  {t("tuning.persist")} ·{" "}
                  {current.managed_cc
                    ? t("tuning.managed", { value: current.managed_cc })
                    : t("tuning.external")}
                </span>
                {current.updating ? t("tuning.updating") : current.last_upgrade}
              </div>
            )}
            {current?.diagnostic && !needsHelper && (
              <small>{current.diagnostic}</small>
            )}
            {current?.current?.recovery_pending && (
              <p role="alert">
                {t("tuning.recovering")} {current.current.message}
              </p>
            )}
            {current?.plans && (
              <div className="tuningApplyBar">
                <p className="tuningApplyHint">{t("tuning.enableTip")}</p>
                <div className="tuningActions">
                  <Button
                    className="primary sm"
                    disabled={
                      !writable ||
                      busy ||
                      bbr ||
                      !(
                        snapshot?.bbr_module ||
                        snapshot?.available?.includes("bbr")
                      )
                    }
                    onClick={() =>
                      preview.mutate({ mode: "congestion", algorithm: "bbr" })
                    }
                  >
                    {t(bbr ? "tuning.bbrActive" : "tuning.bbrOn")}
                  </Button>
                  {choice && (
                    <>
                      <Select
                        aria-label={t("tuning.congestion")}
                        value={choice}
                        disabled={busy}
                        onChange={(event) => {
                          setPlan(undefined);
                          setAlgorithm(event.target.value);
                        }}
                      >
                        {algorithms.map((item) => (
                          <option key={item} value={item}>
                            {item.toUpperCase()}
                          </option>
                        ))}
                      </Select>
                      <Button
                        className="sm"
                        disabled={!writable || busy}
                        onClick={() =>
                          preview.mutate({
                            mode: "congestion",
                            algorithm: choice,
                          })
                        }
                      >
                        {t("tuning.algScope")}
                      </Button>
                    </>
                  )}
                </div>
              </div>
            )}
          </>
        )}

        {current?.plans && (
          <TuningProfiles
            status={current}
            preview={preview.mutate}
            edit={archive.mutate}
            disabled={busy || !writable}
            reset={() => setPlan(undefined)}
          />
        )}
        <div className="tuningApplyBar">
          <p className="tuningApplyHint">
            {t(
              current?.plans
                ? "tuning.previewHelp"
                : "hostDetail.tuning.applyHint",
            )}
          </p>
          <div className="tuningActions">
            {current?.plans && (
              <Select
                aria-label={t("tuning.profile")}
                disabled={busy}
                value={mode}
                onChange={(e) => {
                  setMode(e.target.value as typeof mode);
                  setPlan(undefined);
                }}
              >
                {profiles.map((id) => (
                  <option key={id} value={id}>
                    {t(`tuning.mode_${id}`)}
                  </option>
                ))}
              </Select>
            )}
            <Button
              className="primary sm"
              disabled={!writable || busy}
              onClick={() =>
                current?.plans
                  ? preview.mutate({ mode })
                  : action.mutate("apply")
              }
            >
              <SlidersHorizontal size={14} aria-hidden="true" />
              {t(current?.plans ? "tuning.preview" : "tuning.action.apply")}
            </Button>
            {current?.can_rollback && writable && (
              <Button
                className="sm"
                disabled={busy}
                onClick={() => action.mutate("rollback")}
              >
                <RotateCcw size={14} aria-hidden="true" />
                {t("hostDetail.tuning.rollback")}
              </Button>
            )}
          </div>
        </div>

        {preview.error && (
          <p className="tuningNotice danger" role="alert">
            {reasons[preview.error.message]
              ? t(reasons[preview.error.message])
              : preview.error.message}
          </p>
        )}
        {plan && current?.plans && (
          <div className="tuningPlan" aria-live="polite">
            <strong>
              {t("tuning.previewTitle")} ·{" "}
              {t(`tuning.mode_${plan.mode}` as Key)}
            </strong>
            {plan.message && (
              <p className="tuningApplyHint">
                {formatJobMessage(plan.message, t)}
              </p>
            )}
            {plan.findings?.map((f) => (
              <small key={f.item}>
                {t(`tuning.check_${f.item}` as Key)} ·{" "}
                {t(`tuning.result_${f.result}` as Key)}
              </small>
            ))}
            {plan.changes?.length ? (
              <>
                <table className="tuningDiff">
                  <thead>
                    <tr>
                      <th>{t("tuning.parameter")}</th>
                      <th>{t("tuning.before")}</th>
                      <th>{t("tuning.after")}</th>
                    </tr>
                  </thead>
                  <tbody>
                    {plan.changes.map((c) => (
                      <tr key={c.key}>
                        <th scope="row">
                          {c.key}
                          <small className="tuningReason">
                            {t(changeReason(c.key, plan.mode))}
                          </small>
                        </th>
                        <td>{c.before}</td>
                        <td>
                          <ins>{c.after}</ins>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
                <div className="tuningActions">
                  <Button
                    className="primary sm"
                    disabled={busy || !writable}
                    onClick={() => action.mutate(plan)}
                  >
                    {t("tuning.commit", { count: plan.changes.length })}
                  </Button>
                  <Button className="sm" onClick={() => setPlan(undefined)}>
                    {t("cancel")}
                  </Button>
                </div>
              </>
            ) : (
              <p>{t("tuning.state.unchanged")}</p>
            )}
          </div>
        )}
        {latest && !working(latest) && !plan && !historyOpen && (
          <JobSummary key={latest.id} job={latest} />
        )}
        {latest && working(latest) && (
          <div className="tuningLiveJob" aria-live="polite">
            <div className="tuningLiveJobCopy">
              <strong>{t(`tuning.action.${latest.action}`)}</strong>
              <Badge className={stateTone[latest.state]}>
                {t(`tuning.state.${latest.state}`)}
              </Badge>
              {latest.message && (
                <small>{formatJobMessage(latest.message, t)}</small>
              )}
            </div>
            {connected && latest.action === "apply" && (
              <Button
                className="sm"
                disabled={
                  action.isPending ||
                  (action.isSuccess &&
                    action.variables === "cancel" &&
                    action.data?.id === latest.id)
                }
                onClick={() => action.mutate("cancel")}
              >
                {t("tuning.action.cancel")}
              </Button>
            )}
          </div>
        )}

        {action.error && (
          <div role="alert" className="tuningNotice danger">
            <AlertCircle size={18} aria-hidden="true" />
            {reasons[action.error.message]
              ? t(reasons[action.error.message])
              : action.error.message}
          </div>
        )}
      </SectionCard>

      {node.supports_link_test && (
        <LinkTest
          node={node}
          disabled={busy || !connected || !!current?.updating}
        />
      )}
      <SectionCard
        compact
        icon={<Shuffle size={16} />}
        title={t("tuning.portHoppingTitle")}
        className="tuningPanel"
        actions={
          connected && current?.writable ? (
            <Button
              className="sm subtle"
              disabled={syncingPortHops}
              onClick={async () => {
                setSyncingPortHops(true);
                try {
                  const next = await api<Status>(
                    `nodes/${node.id}/tuning/sync-port-hopping`,
                    "POST",
                  );
                  client.setQueryData([`nodes/${node.id}/tuning`], next);
                  toast.success(t("tuning.portHopSynced"));
                } catch (e) {
                  toast.error((e as Error).message);
                  void status.refetch();
                } finally {
                  setSyncingPortHops(false);
                }
              }}
            >
              <RefreshCw
                size={13}
                aria-hidden="true"
                className={syncingPortHops ? "uiSpin" : undefined}
              />
              {t("tuning.syncPortHopping")}
            </Button>
          ) : undefined
        }
      >
        <div className="tuningHopStack">
          <div className="tuningHopRow">
            <span className="muted">{t("tuning.portHopBackend")}:</span>
            <Badge>{current?.port_hop_backend || "—"}</Badge>
          </div>
          <p className="tuningHopDesc">{t("tuning.portHoppingDesc")}</p>
          {current?.port_hops?.length ? (
            <div className="tuningHopBadges">
              {current.port_hops.map((rule) => (
                <Badge key={rule.listen_port} className="success">
                  UDP {rule.port_ranges.join(", ")} → :{rule.listen_port}
                </Badge>
              ))}
            </div>
          ) : (
            <p className="tuningHopEmpty">{t("tuning.noPortHopRules")}</p>
          )}
        </div>
      </SectionCard>

      <SectionCard
        compact
        icon={<History size={16} />}
        title={
          <button
            className="tuningHistoryToggle"
            type="button"
            aria-expanded={historyOpen}
            onClick={() => setHistoryOpen((open) => !open)}
          >
            {t("hostDetail.tuning.records")}
            {history.error ? (
              <AlertCircle
                size={14}
                className="danger"
                aria-label={history.error.message}
              />
            ) : (
              <Badge>{records.length}</Badge>
            )}
            <ChevronRight size={15} aria-hidden="true" />
          </button>
        }
        className="tuningPanel tuningRecords"
      >
        {historyOpen &&
          (history.error && records.length === 0 ? (
            <div className="tuningHistoryError">
              <p role="alert">{history.error.message}</p>
              <Button className="sm" onClick={() => history.refetch()}>
                {t("retry")}
              </Button>
            </div>
          ) : history.isPending && records.length === 0 ? (
            <Skeleton />
          ) : visibleRecords.length > 0 ? (
            <>
              <ol className="tuningHistory" aria-live="polite">
                {visibleRecords.map((job) => (
                  <li key={job.id}>
                    <JobSummary job={job} />
                  </li>
                ))}
              </ol>
              {hiddenCount > 0 && (
                <div className="tuningHistoryMore">
                  <Button
                    className="sm ghost"
                    onClick={() => setShowAllRecords((open) => !open)}
                  >
                    {showAllRecords
                      ? t("hostDetail.tuning.showLess")
                      : t("hostDetail.tuning.showMore", { count: hiddenCount })}
                  </Button>
                </div>
              )}
            </>
          ) : (
            <p className="tuningHopEmpty">{t("tuning.noHistory")}</p>
          ))}
      </SectionCard>
    </div>
  );
}
