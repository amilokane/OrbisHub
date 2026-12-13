import { queryOptions, useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertCircle,
  Cable,
  Cpu,
  Gauge,
  History,
  Layers3,
  ListTree,
  MemoryStick,
  Network,
  RefreshCw,
  RotateCcw,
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
import { CopyButton } from "../../components/common";
import { Badge, Button, Card, Dialog, Skeleton } from "../../components/ui";
import type { Key } from "../../i18n";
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
type Status = {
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

function JobSummary({ job }: { job: Job }) {
  const { t, i18n } = useTranslation();
  const formatTime = (unix: number) =>
    new Date(unix * 1000).toLocaleString(i18n.language);
  return (
    <div className="tuningJob">
      <div className="row wrap">
        <strong>{t(`tuning.action.${job.action}`)}</strong>
        <Badge className={stateTone[job.state]}>
          {t(`tuning.state.${job.state}`)}
        </Badge>
        {job.admin && <small>{job.admin}</small>}
      </div>
      <small>
        {t("tuning.started", { time: formatTime(job.started_at) })}
        {!!job.finished_at &&
          ` · ${t("tuning.finished", { time: formatTime(job.finished_at) })}`}
      </small>
      {job.message && (
        <p>
          {job.message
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
            .join(" ")}
        </p>
      )}
      {!!job.changes?.length && (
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
  );
}

function TuningSpecs({
  snapshot,
}: { snapshot: NonNullable<Status["snapshot"]> }) {
  const { t } = useTranslation();
  const congestion = snapshot.congestion?.toUpperCase();
  const facts = [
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
      label: t("tuning.available"),
      value: snapshot.available?.join(" · "),
      icon: SlidersHorizontal,
    },
    {
      label: t("tuning.defaultQueue"),
      value: snapshot.default_qdisc,
      icon: Layers3,
    },
    {
      label: t("tuning.activeQueue"),
      value: snapshot.active_qdisc,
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
    <dl className="tuningFacts">
      {facts.map(({ icon: Icon, label, value }) => (
        <div key={label}>
          <dt>
            <Icon size={14} aria-hidden="true" />
            {label}
          </dt>
          <dd>{value || "—"}</dd>
        </div>
      ))}
    </dl>
  );
}

export function HostTuningCard({ node }: { node: Node }) {
  const settings = useResource<Settings>("settings");
  const base =
    settings.data?.hub_public_url?.trim().replace(/\/+$/, "") ||
    `${location.origin}${appPath("")}`;
  const installCommand = `curl -fsSLg '${base.replace(/'/g, "'\\''")}/install/tuning.sh' | sudo bash`;
  const { t } = useTranslation();
  const [showHistory, setShowHistory] = useState(false);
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
  const action = useMutation({
    mutationFn: (kind: Action) =>
      api<Job>(kind === "apply" ? path : `${path}/${kind}`, "POST"),
    onSuccess: (job) => {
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
  const latest = history.data?.[0] ?? status.data?.current;
  const busy =
    action.isPending || working(latest) || working(status.data?.current);
  const current = connected && !status.error ? status.data : undefined;
  const snapshot = current?.snapshot;
  const writable = current?.supported && current.writable;
  const needsHelper = current?.reason === "Host tuning helper is not connected";
  const agentVersion = node.agent_version?.replace(/^v/, "").trim();
  const helperVersion = current?.helper_version?.replace(/^v/, "").trim();
  const helperOutdated =
    !!writable &&
    !!agentVersion &&
    (!helperVersion || helperVersion !== agentVersion);
  return (
    <div className="hostTuning">
      <Card className="tuningPanel">
        <header className="row wrap spread">
          <h2>{t("tuning.title")}</h2>
          <div className="row wrap tuningActions">
            <Button
              className="primary sm"
              disabled={!writable || busy}
              onClick={() => action.mutate("apply")}
            >
              <SlidersHorizontal size={14} aria-hidden="true" />
              {t("tuning.action.apply")}
            </Button>
            <Button
              className="sm"
              disabled={!connected || status.isFetching}
              onClick={() => status.refetch()}
            >
              <RefreshCw size={14} aria-hidden="true" />
              {t("refresh")}
            </Button>
            {current?.can_rollback && writable && (
              <Button
                className="sm ghost"
                disabled={busy}
                onClick={() => action.mutate("rollback")}
              >
                <RotateCcw size={14} aria-hidden="true" />
                {t("hostDetail.tuning.rollback")}
              </Button>
            )}
          </div>
        </header>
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
                <p>{t("tuning.systemdInstall")}</p>
                <div className="tuningCommand">
                  <span aria-hidden="true">$</span>
                  <code>{installCommand}</code>
                  <CopyButton value={installCommand} />
                </div>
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
            {helperOutdated && (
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
          </>
        )}
        {action.error && (
          <div role="alert" className="tuningNotice danger">
            <AlertCircle size={18} aria-hidden="true" />
            {reasons[action.error.message]
              ? t(reasons[action.error.message])
              : action.error.message}
          </div>
        )}
      </Card>
      <Card className="tuningPanel">
        <header className="row wrap spread">
          <div>
            <h2>{t("tuning.portHoppingTitle")}</h2>
            <p className="muted" style={{ margin: "4px 0 0" }}>
              {t("tuning.portHoppingDesc")}
            </p>
          </div>
          {connected && current?.writable && (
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
              <RefreshCw size={14} aria-hidden="true" />
              {t("tuning.syncPortHopping")}
            </Button>
          )}
        </header>
        <div className="stack" style={{ gap: 8 }}>
          <div className="row" style={{ gap: 8, alignItems: "center" }}>
            <span className="muted">{t("tuning.portHopBackend")}:</span>
            <Badge>{current?.port_hop_backend || "—"}</Badge>
          </div>
          {current?.port_hops?.length ? (
            <div className="row wrap" style={{ gap: 8 }}>
              {current.port_hops.map((rule) => (
                <Badge key={rule.listen_port} className="success">
                  UDP {rule.port_ranges.join(", ")} → :{rule.listen_port}
                </Badge>
              ))}
            </div>
          ) : (
            <p className="muted" style={{ margin: 0 }}>
              {t("tuning.noPortHopRules")}
            </p>
          )}
        </div>
      </Card>
      <Card className="tuningPanel">
        <header className="row wrap spread">
          <h2>{t("hostDetail.tuning.latest")}</h2>
          <Button className="sm ghost" onClick={() => setShowHistory(true)}>
            <History size={14} aria-hidden="true" />
            {t("hostDetail.tuning.allHistory")}
          </Button>
        </header>
        {latest ? (
          <div className="tuningLast" aria-live="polite">
            <JobSummary job={latest} />
            {connected && latest.action === "apply" && working(latest) && (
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
        ) : history.error ? (
          <div className="row wrap">
            <p role="alert">{history.error.message}</p>
            <Button className="sm" onClick={() => history.refetch()}>
              {t("retry")}
            </Button>
          </div>
        ) : history.isPending ? (
          <Skeleton />
        ) : (
          <p>{t("tuning.noHistory")}</p>
        )}
      </Card>
      {showHistory && (
        <Dialog
          title={t("tuning.history")}
          onClose={() => setShowHistory(false)}
        >
          {history.error ? (
            <div className="stack">
              <p role="alert">{history.error.message}</p>
              <Button onClick={() => history.refetch()}>{t("retry")}</Button>
            </div>
          ) : history.isPending ? (
            <Skeleton />
          ) : history.data.length === 0 ? (
            <p>{t("tuning.noHistory")}</p>
          ) : (
            <ol className="tuningHistory">
              {history.data.map((job) => (
                <li key={job.id}>
                  <JobSummary job={job} />
                </li>
              ))}
            </ol>
          )}
        </Dialog>
      )}
    </div>
  );
}
