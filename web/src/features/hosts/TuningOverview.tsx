import {
  Activity,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  CircleAlert,
  Cpu,
  Gauge,
  Layers3,
  LockKeyhole,
  Terminal,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { type Settings, bytes, useResource } from "../../api";
import { appPath } from "../../appPath";
import { CopyButton } from "../../components/common";
import type { Key } from "../../i18n";
import type { Status } from "./HostTuningCard";
import { NetworkDiagnostics } from "./TuningProfiles";

type Snapshot = NonNullable<Status["snapshot"]>;

export function TuningOverview({ snapshot }: { snapshot: Snapshot }) {
  const { t, i18n } = useTranslation();
  const cc = snapshot.congestion?.toUpperCase();
  const samples = Object.entries(snapshot.active_tcp ?? {});
  const total = samples.reduce((sum, [, count]) => sum + count, 0);
  const connectionInfo = () => {
    if (!snapshot.active_tcp && snapshot.sample_time)
      return t("tuning.sampleError");
    if (!total) return t("tuning.noSamples");
    if (samples.length === 1) {
      return t("tuning.tcpSingle", { algorithm: samples[0][0].toUpperCase() });
    }
    return samples
      .map(([key, count]) => `${key.toUpperCase()} × ${count}`)
      .join(" · ");
  };
  return (
    <dl className="tuningMetrics">
      <div>
        <dt>
          <Gauge size={15} aria-hidden="true" />
          {t("tuning.defaultTCP")}
        </dt>
        <dd>
          {cc === "BBR" ? (
            <strong className="tuningBBR">
              <CheckCircle2 size={19} aria-hidden="true" />
              {t("tuning.bbrActive")}
              {snapshot.bbr_version && <small>v{snapshot.bbr_version}</small>}
            </strong>
          ) : (
            <strong>{cc || "—"}</strong>
          )}
          {!!snapshot.available?.length && (
            <small>
              {t("tuning.available")}{" "}
              {snapshot.available.join(" · ").toUpperCase()}
            </small>
          )}
        </dd>
      </div>
      <div>
        <dt>
          <Activity size={15} aria-hidden="true" />
          {t("tuning.activeTCP")}
        </dt>
        <dd>
          <strong>{total ? total.toLocaleString(i18n.language) : "—"}</strong>
          <small>{connectionInfo()}</small>
        </dd>
      </div>
      <div>
        <dt>
          <Layers3 size={15} aria-hidden="true" />
          {t("tuning.activeQueue")}
        </dt>
        <dd>
          <strong>
            {snapshot.queue_policy || snapshot.active_qdisc || "—"}
          </strong>
          <small>
            {snapshot.interface && `${snapshot.interface} · `}
            {t("tuning.defaultQueue")} {snapshot.default_qdisc || "—"}
          </small>
        </dd>
      </div>
    </dl>
  );
}

export function TuningDetails({ snapshot }: { snapshot: Snapshot }) {
  const { t } = useTranslation();
  const bbr =
    snapshot.available?.includes("bbr") || snapshot.congestion === "bbr";
  const children = Object.entries(snapshot.children ?? {});
  return (
    <div className="tuningDetails">
      <NetworkDiagnostics snapshot={snapshot} />
      <details className="tuningExtra">
        <summary>
          <Cpu size={15} aria-hidden="true" />
          {t("tuning.params")}
          <small>
            {[
              snapshot.kernel,
              snapshot.memory_bytes > 0 && bytes(snapshot.memory_bytes),
            ]
              .filter(Boolean)
              .join(" · ")}
          </small>
          <ChevronRight className="tuningArrow" size={15} aria-hidden="true" />
        </summary>
        <table className="tuningDiff">
          <tbody>
            {snapshot.kernel && (
              <tr>
                <th scope="row">{t("tuning.kernel")}</th>
                <td>{snapshot.kernel}</td>
              </tr>
            )}
            {snapshot.memory_bytes > 0 && (
              <tr>
                <th scope="row">{t("hostDetail.tuning.totalMemory")}</th>
                <td>{bytes(snapshot.memory_bytes)}</td>
              </tr>
            )}
            {snapshot.interface && (
              <tr>
                <th scope="row">{t("tuning.interface")}</th>
                <td>{snapshot.interface}</td>
              </tr>
            )}
            <tr>
              <th scope="row">BBR</th>
              <td>
                {snapshot.bbr_version
                  ? `v${snapshot.bbr_version} · tcp_bbr`
                  : bbr
                    ? `${t("tuning.bbrReady")} · ${t("tuning.versionUnknown")}`
                    : t(
                        snapshot.bbr_module
                          ? "tuning.moduleReady"
                          : "tuning.noBBR",
                      )}
              </td>
            </tr>
            {children.length > 0 && (
              <tr>
                <th scope="row">{t("tuning.children")}</th>
                <td>
                  {children.map(([key, n]) => `${key} × ${n}`).join(" · ")}
                </td>
              </tr>
            )}
            {Object.entries(snapshot.parameters ?? {}).map(([key, value]) => (
              <tr key={key}>
                <th scope="row">{key}</th>
                <td>{value}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </details>
    </div>
  );
}

function InstallCommand({
  docker,
  agentVersion,
}: { docker?: boolean; agentVersion?: string }) {
  const { t } = useTranslation();
  const settings = useResource<Settings>("settings");
  const base =
    settings.data?.hub_public_url?.trim().replace(/\/+$/, "") ||
    `${location.origin}${appPath("")}`;
  const install = `curl -fsSLg '${base.replace(/'/g, "'\\''")}/install/agent.sh' | sudo bash`;
  const version =
    agentVersion && /^[0-9]+[.][0-9]+[.][0-9]+$/.test(agentVersion)
      ? ` --version v${agentVersion}`
      : "";
  const command = docker ? `${install} -s -- --tuning-only${version}` : install;
  return (
    <div className="tuningInstructions">
      <p>{t(docker ? "tuning.dockerInstall" : "tuning.systemdInstall")}</p>
      <div className="tuningCommand">
        <Terminal size={16} aria-hidden="true" />
        <code>{command}</code>
        <CopyButton value={command} />
      </div>
    </div>
  );
}

export function TuningSetup({
  docker,
  agentVersion,
  diagnostic,
  mismatch,
}: {
  docker?: boolean;
  agentVersion?: string;
  diagnostic?: Key;
  mismatch?: { agent: string; helper: string };
}) {
  const { t } = useTranslation();
  const Icon = mismatch ? CircleAlert : LockKeyhole;
  return (
    <details className="tuningSetup">
      <summary>
        <Icon size={17} aria-hidden="true" />
        <span className="tuningSetupCopy">
          <strong>
            {t(mismatch ? "tuning.helperOutdatedTitle" : "tuning.helperHint")}
          </strong>
          <small>
            {mismatch
              ? t("tuning.helperOutdatedDesc", mismatch)
              : t("tuning.readOnlyHint")}
          </small>
        </span>
        <span className="tuningSetupAction">
          {t("hostDetail.tuning.setup")}
          <ChevronDown size={15} aria-hidden="true" />
        </span>
      </summary>
      <div className="tuningGuide">
        {diagnostic && <p>{t(diagnostic)}</p>}
        <InstallCommand docker={docker} agentVersion={agentVersion} />
        {docker && <p>{t("tuning.dockerSetup")}</p>}
      </div>
    </details>
  );
}
