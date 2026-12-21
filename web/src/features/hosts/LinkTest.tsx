import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { type Node, api, client, useResource } from "../../api";
import "./link-test.css";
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
    ? t("linkTest.shortSample")
    : seconds < 1.5 || seconds > 4
      ? t("linkTest.invalidDuration")
      : undefined;
  return (
    <tr>
      <th scope="row">
        {sample.rate
          ? `${sample.rate} Mbps`
          : t("linkTest.flowCount", { count: sample.streams })}{" "}
        · {seconds < 0.01 ? "<0.01" : seconds.toFixed(2)}s
        {reason && <small className="linkTestReason">{reason}</small>}
      </th>
      <td data-label={t("linkTest.receivedRate")}>
        {reason ? "—" : sample.mbps.toFixed(1)}
      </td>
      <td data-label={t("linkTest.retrans")}>
        {sample.segments > 0
          ? `${sample.retrans} · ${sample.loss.toFixed(2)}%`
          : "—"}
      </td>
      <td data-label={t("linkTest.rtt")}>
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
    <div className="linkTestJob">
      <strong>
        {name(report.source)} → {name(report.peer)} ·{" "}
        {t(`linkTest.test_${report.state}` as Key)}
      </strong>
      <small>
        {new Date(report.start * 1000).toLocaleString(i18n.language)} ·{" "}
        {report.congestion && `${report.congestion.toUpperCase()} · `}
        {used} / {report.budget / mib} MiB
      </small>
      {report.error && <p role="alert">{report.error}</p>}
      {!!report.samples?.length && (
        <div className="linkTable">
          <table className="linkTestTable">
            <thead>
              <tr>
                <th>{t("linkTest.testStep")}</th>
                <th>{t("linkTest.receivedRate")}</th>
                <th>{t("linkTest.retrans")}</th>
                <th>{t("linkTest.rtt")}</th>
              </tr>
            </thead>
            <tbody>
              {report.samples.map((sample, i) => (
                <SampleRow key={`${report.id}-${i}`} sample={sample} />
              ))}
            </tbody>
          </table>
          <small className="linkTestReason">{t("linkTest.sampleRule")}</small>
        </div>
      )}
      {report.state === "verified" && !!report.suggested && (
        <p>{t("linkTest.testAdvice", { rate: report.suggested })}</p>
      )}
    </div>
  );
}

export function LinkTest({ node }: { node: Node }) {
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
  const path = `nodes/${node.id}/link-test`;
  const results = useQuery({
    queryKey: [path],
    queryFn: () => api<Results>(path),
    refetchOnMount: "always",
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
  const disabledReason =
    !node.online || !node.enabled || node.pending_action
      ? t("linkTest.offline")
      : !node.supports_link_test
        ? t("linkTest.unsupported")
        : null;
  return (
    <div className="linkTestPanel">
      <p className="linkTestHint">
        {t("linkTest.linkHint", { size: `${displayedBudget} MiB` })}
      </p>
      <div className="linkActions">
        <Select
          aria-label={t("linkTest.peer")}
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
              {t(peers.length ? "linkTest.peer" : "linkTest.noPeers")}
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
          aria-label={t("linkTest.budget")}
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
            {t("linkTest.stopTest")}
          </Button>
        ) : (
          <Button
            className="sm"
            disabled={
              !!disabledReason ||
              results.isPending ||
              task.isPending ||
              !peers.some((n) => n.id === peer)
            }
            onClick={() => task.mutate(false)}
          >
            {t("linkTest.startTest")}
          </Button>
        )}
      </div>
      {!running && disabledReason && <output>{disabledReason}</output>}
      {error && (
        <p role="alert">
          {t(`linkTest.errors.${error.message}` as Key, {
            defaultValue: error.message,
          })}
        </p>
      )}
      {current && <Measurements report={current} hosts={hosts} />}
      {results.data?.previous && (
        <details className="linkTestExtra">
          <summary>{t("linkTest.previousTest")}</summary>
          <Measurements report={results.data.previous} hosts={hosts} />
        </details>
      )}
    </div>
  );
}
