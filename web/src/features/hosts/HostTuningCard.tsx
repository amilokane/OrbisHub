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
import { Badge, Button, Skeleton } from "../../components/ui";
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
  const installCommand = `curl -fsSLg '${base.replace(/'/g, "'\\''")}/install/tuning.sh' | sudo bash`;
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

  const records =
    history.data ?? (status.data?.current ? [status.data.current] : []);
  const latest = records[0] ?? status.data?.current;
  const busy =
    action.isPending || working(latest) || working(status.data?.current);
  const current = connected && !status.error ? status.data : undefined;
  const snapshot = current?.snapshot;
  const writable = Boolean(current?.supported && current.writable);
  const needsHelper = current?.reason === "Host tuning helper is not connected";
  const agentVersion = node.agent_version?.replace(/^v/, "").trim();
  const helperVersion = current?.helper_version?.replace(/^v/, "").trim();
  const helperOutdated =
    writable &&
    !!agentVersion &&
    (!helperVersion || helperVersion !== agentVersion);

  const visibleRecords = showAllRecords ? records : records.slice(0, 3);
  const hiddenCount = Math.max(0, records.length - 3);

  return (
    <div className="hostTuning">
      <SectionCard
        compact
        icon={<SlidersHorizontal size={16} />}
        title={t("tuning.title")}
        className="tuningPanel"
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

        <div className="tuningApplyBar">
          <p className="tuningApplyHint">{t("hostDetail.tuning.applyHint")}</p>
          <div className="tuningActions">
            <Button
              className="primary sm"
              disabled={!writable || busy}
              onClick={() => action.mutate("apply")}
            >
              <SlidersHorizontal size={14} aria-hidden="true" />
              {t("tuning.action.apply")}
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
