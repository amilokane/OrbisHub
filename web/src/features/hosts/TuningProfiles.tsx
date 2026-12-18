import { ChevronRight, Network, SlidersHorizontal } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Button, Input, Select } from "../../components/ui";
import type { Options, Status } from "./HostTuningCard";

export const profiles = [
  "smart",
  "proxy",
  "latency",
  "bulk",
  "relay",
  "udp",
] as const;
export type ArchiveEdit = { id?: string; name?: string };

export function TuningProfiles({
  status,
  disabled,
  reset,
  preview,
  edit,
}: {
  status: Status;
  disabled: boolean;
  reset: () => void;
  preview: (opts: Options) => void;
  edit: (change: ArchiveEdit) => void;
}) {
  const { t } = useTranslation();
  const [queue, setQueue] = useState("fq");
  const [rate, setRate] = useState(100);
  const [name, setName] = useState("");
  const [selected, select] = useState("");
  const [deleting, setDeleting] = useState(false);
  const choices = status.snapshot?.queue_choices ?? [];
  const active = choices.includes(queue) ? queue : choices[0];
  const limited = active === "htb" || active === "cake";
  const saved = status.archives?.find((a) => a.id === selected);
  return (
    <details className="tuningExtra">
      <summary>
        <SlidersHorizontal size={15} aria-hidden="true" />
        {t("tuning.advanced")}
        <ChevronRight className="tuningArrow" size={15} aria-hidden="true" />
      </summary>
      <div className="tuningApplyBar">
        <p className="tuningApplyHint">
          {t(
            !active
              ? "tuning.protectedQueue"
              : limited
                ? "tuning.rateScope"
                : "tuning.queueScope",
          )}
        </p>
        {active && (
          <div className="tuningActions">
            <Select
              aria-label={t("tuning.activeQueue")}
              value={active}
              disabled={disabled}
              onChange={(e) => {
                setQueue(e.target.value);
                reset();
              }}
            >
              {choices.map((q) => (
                <option value={q} key={q}>
                  {q === "original"
                    ? t("tuning.originalQueue")
                    : q === "htb"
                      ? "HTB + FQ"
                      : q.toUpperCase()}
                </option>
              ))}
            </Select>
            {limited && (
              <label htmlFor="tuning-queue-rate">
                <Input
                  id="tuning-queue-rate"
                  type="number"
                  min={1}
                  max={100000}
                  disabled={disabled}
                  value={rate || ""}
                  onChange={(e) => {
                    setRate(Number(e.target.value));
                    reset();
                  }}
                />{" "}
                Mbps
              </label>
            )}
            <Button
              className="sm"
              disabled={
                disabled ||
                (limited &&
                  (!Number.isInteger(rate) || rate < 1 || rate > 100000))
              }
              onClick={() =>
                preview({
                  mode: "queue",
                  queue: active,
                  rate_mbps: limited ? rate : undefined,
                })
              }
            >
              {t("tuning.queuePreview")}
            </Button>
          </div>
        )}
      </div>
      <div className="tuningApplyBar">
        <div className="tuningActions">
          <Select
            disabled={disabled}
            aria-label={t("tuning.archives")}
            value={saved?.id ?? ""}
            onChange={(e) => {
              const id = e.target.value;
              select(id);
              setDeleting(false);
              setName(status.archives?.find((a) => a.id === id)?.name ?? "");
              reset();
            }}
          >
            <option value="">{t("tuning.newArchive")}</option>
            {status.archives?.map((a) => (
              <option key={a.id} value={a.id}>
                {a.name} · {new Date(a.created_at * 1000).toLocaleString()}
              </option>
            ))}
          </Select>
          <Input
            disabled={disabled}
            maxLength={48}
            placeholder={t("tuning.archiveName")}
            aria-label={t("tuning.archiveName")}
            value={name}
            onChange={(e) => {
              setName(e.target.value);
              setDeleting(false);
            }}
          />
          <Button
            className="sm"
            disabled={disabled || !name.trim() || saved?.name === name.trim()}
            onClick={() => {
              edit({ id: saved?.id, name: name.trim() });
              setDeleting(false);
            }}
          >
            {t(saved ? "tuning.renameArchive" : "tuning.saveArchive")}
          </Button>
          {saved && (
            <>
              <Button
                className="sm"
                disabled={disabled}
                onClick={() =>
                  preview({ mode: "restore", archive_id: saved.id })
                }
              >
                {t("tuning.restorePreview")}
              </Button>
              <Button
                className="sm danger"
                disabled={disabled}
                onClick={() => {
                  if (deleting) {
                    edit({ id: saved.id });
                    setName("");
                    setDeleting(false);
                  } else setDeleting(true);
                }}
              >
                {t(deleting ? "tuning.sureDelete" : "tuning.deleteArchive")}
              </Button>
            </>
          )}
        </div>
        <Button
          className="sm"
          disabled={disabled || !status.can_rollback}
          onClick={() => preview({ mode: "restore", archive_id: "original" })}
        >
          {t("tuning.originalPreview")}
        </Button>
      </div>
    </details>
  );
}

export function NetworkDiagnostics({
  snapshot: s,
}: { snapshot: NonNullable<Status["snapshot"]> }) {
  const { t } = useTranslation();
  if (!s.counters) return null;
  return (
    <details className="tuningExtra">
      <summary>
        <Network size={15} aria-hidden="true" />
        {t("tuning.networkCounters")}
        {s.udp_ports != null && (
          <small>{t("tuning.portsUsed", { n: s.udp_ports })}</small>
        )}
        <ChevronRight className="tuningArrow" size={15} aria-hidden="true" />
      </summary>
      <p className="tuningApplyHint">{t("tuning.udpAdvice")}</p>
      <table className="tuningDiff">
        <thead>
          <tr>
            <th>{t("tuning.parameter")}</th>
            <th>{t("tuning.totalCount")}</th>
            <th>
              {s.interval
                ? t("tuning.deltaCount", { seconds: s.interval })
                : t("tuning.waitSample")}
            </th>
          </tr>
        </thead>
        <tbody>
          {Object.entries(s.counters).map(([key, total]) => (
            <tr key={key}>
              <th>{key}</th>
              <td>{total.toLocaleString()}</td>
              <td>{s.delta?.[key]?.toLocaleString() ?? "—"}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </details>
  );
}
