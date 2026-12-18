import { useMutation, useQuery } from "@tanstack/react-query";
import { Gauge } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { type Node, api, client, useResource } from "../../api";
import { SectionCard } from "../../components/common";
import { Button, Select } from "../../components/ui";
import type { Key } from "../../i18n";

type Sample = {
  streams: number;
  rate: number;
  mbps: number;
  loss: number;
  idle_ms: number;
  loaded_ms: number;
  limited?: boolean;
  seconds: number;
  retrans: number;
  segments: number;
};
type Report = {
  id: string;
  source: number;
  peer: number;
  start: number;
  queue: string;
  congestion: string;
  state: string;
  error?: string;
  budget: number;
  bytes: number;
  suggested?: number;
  samples: Sample[] | null;
};
type Results = { current?: Report; previous?: Report };

const mib = 1024 * 1024;
const budgetChoices = [32, 128, 512, 1024, 2048, 4096, 8192];

function formatRTT(value: number) {
  if (!(value > 0)) return "—";
  return value < 0.1 ? "<0.1 ms" : `${value.toFixed(1)} ms`;
}

function SampleRow({ sample }: { sample: Sample }) {
  const { t } = useTranslation();
  const { seconds, idle_ms, loaded_ms } = sample;
  const reason = sample.limited
    ? t("tuning.shortSample")
    : seconds < 1.5 || seconds > 4
      ? t("tuning.invalidDuration")
      : undefined;
  return (
    <tr>
      <th scope="row">
        {sample.rate
          ? `${sample.rate} Mbps`
          : t("tuning.flowCount", { count: sample.streams })}{" "}
        · {seconds < 0.01 ? "<0.01" : seconds.toFixed(2)}s
        {reason && <small className="tuningReason">{reason}</small>}
      </th>
      <td data-label={t("tuning.receivedRate")}>
        {reason ? "—" : sample.mbps.toFixed(1)}
      </td>
      <td data-label={t("tuning.retrans")}>
        {sample.segments > 0
          ? `${sample.retrans} · ${sample.loss.toFixed(2)}%`
          : "—"}
      </td>
      <td data-label={t("tuning.rtt")}>
        {idle_ms > 0 || loaded_ms > 0
          ? `${formatRTT(idle_ms)} → ${formatRTT(loaded_ms)}`
          : "—"}
      </td>
    </tr>
  );
}

function Measurements({ report, hosts }: { report: Report; hosts: Node[] }) {
  const { t, i18n } = useTranslation();
  const name = (id: number) => hosts.find((n) => n.id === id)?.name ?? `#${id}`;
  const used = (report.bytes / mib).toLocaleString(i18n.language, {
    maximumFractionDigits: 2,
  });
  return (
    <div className="tuningJob">
      <strong>
        {name(report.source)} → {name(report.peer)} ·{" "}
        {t(`tuning.test_${report.state}` as Key)}
      </strong>
      <small>
        {new Date(report.start * 1000).toLocaleString(i18n.language)} ·{" "}
        {[report.congestion, report.queue].filter(Boolean).join(" / ") || "—"} ·{" "}
        {used} / {report.budget / mib} MiB
      </small>
      {report.error && <p role="alert">{report.error}</p>}
      {!!report.samples?.length && (
        <div className="linkTable">
          <table className="tuningDiff">
            <thead>
              <tr>
                <th>{t("tuning.testStep")}</th>
                <th>{t("tuning.receivedRate")}</th>
                <th>{t("tuning.retrans")}</th>
                <th>{t("tuning.rtt")}</th>
              </tr>
            </thead>
            <tbody>
              {report.samples.map((sample, i) => (
                <SampleRow key={`${report.id}-${i}`} sample={sample} />
              ))}
            </tbody>
          </table>
          <small className="tuningReason">{t("tuning.sampleRule")}</small>
        </div>
      )}
      {report.state === "verified" && !!report.suggested && (
        <p>{t("tuning.testAdvice", { rate: report.suggested })}</p>
      )}
    </div>
  );
}
export function LinkTest({
  node,
  disabled,
}: { node: Node; disabled: boolean }) {
  const { t } = useTranslation();
  const hosts = useResource<Node[]>("nodes", 30000).data ?? [];
  const peers = hosts.filter(
    (n) =>
      n.id !== node.id &&
      n.online &&
      n.enabled &&
      n.supports_link_test &&
      !n.pending_action,
  );
  const [peer, setPeer] = useState(0);
  const [budget, setBudget] = useState(512);
  const path = `nodes/${node.id}/tuning/test`;
  const results = useQuery({
    queryKey: [path],
    queryFn: () => api<Results>(path),
    refetchInterval: (q) =>
      q.state.data?.current?.state === "running" ? 1500 : 15000,
  });
  const current = results.data?.current;
  const running = current?.state === "running";
  const displayedBudget = running ? current.budget / mib : budget;
  const activePeer = running
    ? hosts.find((n) => n.id === current.peer)
    : undefined;
  const task = useMutation({
    mutationFn: (cancel: boolean) =>
      cancel
        ? api(`${path}/cancel`, "POST", { id: current?.id })
        : api<Report>(path, "POST", { peer, budget_mib: budget }),
    onSettled: () => client.invalidateQueries({ queryKey: [path] }),
  });
  const error = task.error ?? results.error;
  return (
    <SectionCard
      compact
      icon={<Gauge size={16} />}
      title={t("tuning.linkTitle")}
      className="tuningPanel tuningMain"
    >
      <p className="tuningApplyHint">
        {t("tuning.linkHint", { size: `${displayedBudget} MiB` })}
      </p>
      <div className="tuningActions linkActions">
        <Select
          aria-label={t("tuning.peer")}
          value={running ? current.peer : peer}
          disabled={running || task.isPending}
          onChange={(e) => setPeer(Number(e.target.value))}
        >
          {running ? (
            <option value={current.peer}>
              {activePeer?.name ?? `#${current.peer}`}
            </option>
          ) : (
            <option value={0}>
              {t(peers.length ? "tuning.peer" : "tuning.noPeers")}
            </option>
          )}
          {!running &&
            peers.map((n) => (
              <option key={n.id} value={n.id}>
                {n.name}
              </option>
            ))}
        </Select>
        <Select
          aria-label={t("tuning.budget")}
          disabled={running || task.isPending}
          value={displayedBudget}
          onChange={(e) => setBudget(Number(e.target.value))}
        >
          {(running ? [displayedBudget] : budgetChoices).map((n) => (
            <option key={n} value={n}>
              {n} MiB
            </option>
          ))}
        </Select>
        {running ? (
          <Button
            className="sm"
            disabled={task.isPending}
            onClick={() => task.mutate(true)}
          >
            {t("tuning.stopTest")}
          </Button>
        ) : (
          <Button
            className="sm"
            disabled={
              disabled || task.isPending || !peers.some((n) => n.id === peer)
            }
            onClick={() => task.mutate(false)}
          >
            {t("tuning.startTest")}
          </Button>
        )}
      </div>
      {error && (
        <p role="alert">
          {error.message === "public_address_required"
            ? t("tuning.publicPeer")
            : error.message}
        </p>
      )}
      {current && <Measurements report={current} hosts={hosts} />}
      {results.data?.previous && (
        <details className="tuningExtra">
          <summary>{t("tuning.previousTest")}</summary>
          <Measurements report={results.data.previous} hosts={hosts} />
        </details>
      )}
    </SectionCard>
  );
}
