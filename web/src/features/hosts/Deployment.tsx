import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  Boxes,
  Check,
  ChevronRight,
  CircleCheck,
  Clock,
  Container,
  Copy,
  Eye,
  EyeOff,
  FileCode2,
  Radio,
  RefreshCw,
  Server,
  ShieldCheck,
  SquareTerminal,
} from "lucide-react";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type AgentEnrollment,
  type DeploymentStatus,
  type Install,
  type Node,
  api,
  client,
  useResource,
} from "../../api";
import { copyText } from "../../clipboard";
import { CopyButton, ErrorState, StatusBadge } from "../../components/common";
import {
  Badge,
  Button,
  Dialog,
  Label,
  Skeleton,
  Switch,
} from "../../components/ui";
import { hasConnected, kernelTotals } from "../dashboard/health";
import { HostLastSeen } from "./HostDetailTelemetry";
import { AgentInfo, HostPendingAction } from "./HostSummary";
import "./deployment.css";

const advancedMethods = ["compose", "binary", "manual"] as const;
type AdvancedMethod = (typeof advancedMethods)[number];
type DeployMethod = "systemd" | "docker" | "managed" | AdvancedMethod;

function DeploymentSteps({
  diag,
  nodeId,
  onRefetch,
}: {
  diag: DeploymentStatus;
  nodeId: number;
  onRefetch?: () => void;
}) {
  const { t } = useTranslation();
  const [initBusy, setInitBusy] = useState(false);

  async function initAction(action: "retry" | "cancel" | "start") {
    if (!diag.initialization) return;
    setInitBusy(true);
    try {
      await api(`nodes/${nodeId}/initialization/${action}`, "POST", {
        version: diag.initialization.version,
      });
      toast.success(t("saved"));
      onRefetch?.();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("failed"));
    } finally {
      setInitBusy(false);
    }
  }

  return (
    <div className="deployDiag">
      {diag.superseded && (
        <output className="deploySlowHelp">
          <div className="row">
            <AlertTriangle size={15} aria-hidden="true" />
            <strong>{t("deployment.supersededWarn")}</strong>
          </div>
        </output>
      )}
      {diag.enrollment_confirmed && !diag.agent_ready && (
        <output className="deploySlowHelp">
          <div className="row">
            <Clock size={15} aria-hidden="true" />
            <strong>{t("deployment.waitingHeartbeat")}</strong>
          </div>
        </output>
      )}
      <ol className="deploySteps">
        {diag.steps.map((step) => (
          <li key={step.key} className={`deployStep is-${step.status}`}>
            <span className="deployStepDot" aria-hidden="true" />
            <div className="deployStepBody">
              <strong>
                {t(`deployment.step.${step.key}`, { defaultValue: step.key })}
              </strong>
              {step.detail && (
                <small>
                  {step.detail === "waiting_heartbeat"
                    ? t("deployment.waitingHeartbeat")
                    : step.detail}
                </small>
              )}
            </div>
            <Badge
              className={
                step.status === "done"
                  ? "success"
                  : step.status === "error"
                    ? "danger"
                    : step.status === "active"
                      ? "warning"
                      : ""
              }
            >
              {t(`deployment.stepStatus.${step.status}`, {
                defaultValue: step.status,
              })}
            </Badge>
          </li>
        ))}
      </ol>

      {!!diag.install_events?.length && (
        <div className="deploySlowHelp" aria-live="polite">
          <strong>{t("deployment.installEventsTitle")}</strong>
          <ul>
            {diag.install_events.map((ev) => (
              <li key={ev.id || `${ev.seq}-${ev.stage}`}>
                <code>
                  [{ev.stage}] {ev.result}
                  {ev.duration_ms
                    ? ` (${Math.round(ev.duration_ms / 100) / 10}s)`
                    : ""}
                  {ev.error_code ? ` · ${ev.error_code}` : ""}
                  {ev.detail ? ` — ${ev.detail}` : ""}
                </code>
              </li>
            ))}
          </ul>
        </div>
      )}

      {diag.initialization && diag.initialization.mode !== "agent_only" && (
        <div className="deploySlowHelp" aria-live="polite">
          <div className="row spread">
            <strong>
              {t("deployment.initTitle")} · {diag.initialization.mode}
            </strong>
            <Badge
              className={
                diag.initialization.status === "completed"
                  ? "success"
                  : diag.initialization.status === "failed"
                    ? "danger"
                    : "warning"
              }
            >
              {diag.initialization.status}
            </Badge>
          </div>
          {diag.initialization.progress?.current_stage && (
            <small>{diag.initialization.progress.current_stage}</small>
          )}
          {diag.initialization.last_error && (
            <small style={{ color: "var(--destructive)" }}>
              {diag.initialization.last_error}
            </small>
          )}
          <div className="row" style={{ marginTop: 6 }}>
            {(diag.initialization.status === "failed" ||
              diag.initialization.status === "unverified" ||
              diag.initialization.status === "waiting_input") && (
              <Button
                className="sm primary"
                disabled={initBusy}
                onClick={() => void initAction("retry")}
              >
                <RefreshCw size={13} />
                {t("deployment.initRetry")}
              </Button>
            )}
            {(diag.initialization.status === "draft" ||
              diag.initialization.status === "waiting_agent") &&
              diag.agent_ready && (
                <Button
                  className="sm primary"
                  disabled={initBusy}
                  onClick={() => void initAction("start")}
                >
                  {t("deployment.initStart")}
                </Button>
              )}
            {diag.initialization.status !== "completed" &&
              diag.initialization.status !== "cancelled" && (
                <Button
                  className="sm"
                  disabled={initBusy}
                  onClick={() => void initAction("cancel")}
                >
                  {t("deployment.initCancel")}
                </Button>
              )}
          </div>
        </div>
      )}

      {(diag.slow_warning || diag.error_code) &&
        diag.troubleshooting &&
        diag.troubleshooting.length > 0 && (
          <div className="deploySlowHelp" aria-live="polite">
            <div className="row">
              <AlertTriangle size={15} aria-hidden="true" />
              <strong>
                {t("deployment.slowWarning", { seconds: diag.wait_seconds })}
              </strong>
            </div>
            <ul>
              {diag.troubleshooting.map((cmd) => (
                <li key={cmd}>
                  <code>{cmd}</code>
                </li>
              ))}
            </ul>
          </div>
        )}
    </div>
  );
}

function Installation({
  id,
  nodeOnline,
  onEnrollmentIssued,
  diag,
  onRefetchDiag,
}: {
  id: number;
  nodeOnline: boolean;
  onEnrollmentIssued: (id: number | undefined) => void;
  diag?: DeploymentStatus;
  onRefetchDiag: () => void;
}) {
  const { t } = useTranslation();
  const [docker, setDocker] = useState(false);
  const [portHopping, setPortHopping] = useState(false);
  const [rawDockerRun, setRawDockerRun] = useState(false);
  const [advanced, setAdvanced] = useState<AdvancedMethod | null>(null);
  const [revealed, setRevealed] = useState(false);
  const [legacyMode, setLegacyMode] = useState(false);
  const [enrollment, setEnrollment] = useState<AgentEnrollment | null>(null);
  const [issuing, setIssuing] = useState(false);
  const [copiedFlag, setCopiedFlag] = useState(false);
  const [markRetryId, setMarkRetryId] = useState<number | null>(null);

  const dockerMethod: DeployMethod = portHopping ? "managed" : "docker";
  const method: DeployMethod = advanced ?? (docker ? dockerMethod : "systemd");
  const needLegacyInstall = legacyMode || method === "manual";
  const info = useResource<Install>(`nodes/${id}/install`, {
    staleTime: 0,
    enabled: needLegacyInstall,
  });

  if (needLegacyInstall && info.error) {
    return <ErrorState error={info.error} retry={info.refetch} />;
  }
  if (needLegacyInstall && (!info.data || !info.isFetchedAfterMount)) {
    return <Skeleton />;
  }

  const legacyInstall = info.data;
  const activeInstall = !legacyMode ? enrollment?.install : legacyInstall;
  const methodChangedFromIssued =
    !legacyMode &&
    enrollment != null &&
    enrollment.deploy_method !== method &&
    method !== "manual";
  const enrollmentConsumed =
    !legacyMode &&
    diag?.latest_enrollment?.id === enrollment?.id &&
    diag?.latest_enrollment?.status === "consumed";

  function selectCommand(inst: Install | undefined, m: DeployMethod): string {
    if (!inst) return "";
    switch (m) {
      case "systemd":
        return inst.systemd_cmd;
      case "docker":
        return rawDockerRun
          ? inst.docker_run_cmd
          : inst.plain_docker_cmd || inst.docker_run_cmd;
      case "managed":
        return inst.docker_managed_cmd || inst.docker_run_cmd;
      case "compose":
        return inst.docker_compose;
      case "binary":
        return inst.binary_cmd;
      case "manual":
        return inst.node_token;
    }
  }

  const command = selectCommand(activeInstall, method);
  const secretToMask =
    !legacyMode && enrollment?.enroll_code
      ? enrollment.enroll_code
      : (legacyInstall?.node_token ?? "");
  const preview =
    !legacyMode &&
    (!enrollment || methodChangedFromIssued) &&
    method !== "manual"
      ? t(
          methodChangedFromIssued
            ? "deployment.switchMethodWarn"
            : "deployment.oneTimeReadyHint",
        )
      : revealed || !secretToMask
        ? command
        : command.replaceAll(secretToMask, "••••••••");

  const retryMarkCopied = async (eid: number) => {
    try {
      await api(`nodes/${id}/enrollments/${eid}/copied`, "POST");
      setMarkRetryId(null);
      onRefetchDiag();
      toast.success(t("saved"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("failed"));
    }
  };

  const issueAndCopy = async (forceReissue = false) => {
    if (legacyMode || method === "manual") {
      const ok = await copyText(command);
      if (ok) {
        onEnrollmentIssued(undefined);
        toast.success(t("copied"));
      } else toast.error(t("failed"));
      return;
    }
    setIssuing(true);
    try {
      let current = enrollment;
      const nowSec = Math.floor(Date.now() / 1000);
      const expiredOrRevoked =
        diag?.latest_enrollment?.id === current?.id &&
        (diag?.latest_enrollment?.status === "expired" ||
          diag?.latest_enrollment?.status === "revoked");
      const needNew =
        forceReissue ||
        !current ||
        current.deploy_method !== method ||
        current.expires_at <= nowSec + 15 ||
        expiredOrRevoked ||
        diag?.superseded;
      if (needNew) {
        current = await api<AgentEnrollment>(
          `nodes/${id}/enrollments`,
          "POST",
          {
            deploy_method: method,
          },
        );
        setEnrollment(current);
        onEnrollmentIssued(current.id);
      }
      if (!current) {
        toast.error(t("failed"));
        return;
      }
      const cmdToCopy = selectCommand(current.install, method);
      if (!cmdToCopy) {
        toast.error(t("failed"));
        return;
      }
      const ok = await copyText(cmdToCopy);
      if (!ok) {
        toast.error(t("deployment.copyFailed"));
        return;
      }
      setCopiedFlag(true);
      window.setTimeout(() => setCopiedFlag(false), 2000);
      try {
        await api(`nodes/${id}/enrollments/${current.id}/copied`, "POST");
        setMarkRetryId(null);
        onEnrollmentIssued(current.id);
        toast.success(t("deployment.oneTimeCopied"));
      } catch {
        setMarkRetryId(current.id);
        toast.warning(t("deployment.markCopiedFailed"));
      }
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("failed"));
    } finally {
      setIssuing(false);
    }
  };

  const toggleToken = (
    <button
      type="button"
      className="deployReveal"
      aria-pressed={revealed}
      onClick={() => setRevealed(!revealed)}
    >
      {revealed ? <EyeOff size={14} /> : <Eye size={14} />}
      {t(revealed ? "deployment.hide" : "deployment.show")}
    </button>
  );

  const expiresInMin = enrollment
    ? Math.max(
        0,
        Math.ceil((enrollment.expires_at - Math.floor(Date.now() / 1000)) / 60),
      )
    : 0;

  return (
    <div className="deploySetup">
      {nodeOnline && (
        <output className="deploySlowHelp">
          <small>{t("deployment.redeployOnlineHint")}</small>
        </output>
      )}
      {advanced ? (
        <div className="deployAdvanced">
          <Button
            className="sm ghost"
            onClick={() => {
              setAdvanced(null);
              setLegacyMode(false);
              onEnrollmentIssued(enrollment?.id);
            }}
          >
            <ArrowLeft size={14} /> {t("deployment.back")}
          </Button>
          <fieldset className="segmented" aria-label={t("deployment.advanced")}>
            {advancedMethods.map((item) => (
              <button
                key={item}
                type="button"
                aria-pressed={advanced === item}
                onClick={() => {
                  setAdvanced(item);
                  onEnrollmentIssued(
                    item === "manual" || legacyMode
                      ? undefined
                      : enrollment?.id,
                  );
                }}
              >
                {t(`deployment.${item}`)}
              </button>
            ))}
          </fieldset>
        </div>
      ) : (
        <fieldset className="deployMethods">
          <legend>{t("deployment.method")}</legend>
          <button
            type="button"
            aria-pressed={!docker}
            onClick={() => setDocker(false)}
          >
            <Server size={18} aria-hidden="true" />
            <span>
              <strong>{t("deployment.linux")}</strong>
              <small>systemd · {t("deployment.recommended")}</small>
            </span>
            {!docker && <Check size={16} aria-hidden="true" />}
          </button>
          <button
            type="button"
            aria-pressed={docker}
            onClick={() => setDocker(true)}
          >
            <Container size={19} aria-hidden="true" />
            <span>
              <strong>{t("deployment.docker")}</strong>
              <small>{t("deployment.image")}</small>
            </span>
            {docker && <Check size={16} aria-hidden="true" />}
          </button>
          {docker && (
            <>
              <Label className="row spread deployOption">
                {t("deployment.portHopping")}
                <Switch
                  checked={portHopping}
                  onChange={(e) => {
                    setPortHopping(e.target.checked);
                    if (e.target.checked) setRawDockerRun(false);
                  }}
                />
              </Label>
              {!portHopping && (
                <Label className="row spread deployOption">
                  {t("deployment.rawDockerRun")}
                  <Switch
                    checked={rawDockerRun}
                    onChange={(e) => setRawDockerRun(e.target.checked)}
                  />
                </Label>
              )}
            </>
          )}
        </fieldset>
      )}

      {advanced && method !== "manual" && (
        <Label className="row spread deployOption">
          <span>{t("deployment.legacyTokenMode")}</span>
          <Switch
            checked={legacyMode}
            onChange={(e) => {
              setLegacyMode(e.target.checked);
              onEnrollmentIssued(e.target.checked ? undefined : enrollment?.id);
            }}
          />
        </Label>
      )}

      {method === "manual" && legacyInstall ? (
        <div className="deployCredentials">
          <div className="row spread">
            <strong>{t("deployment.hub")}</strong>
            <CopyButton
              className="sm"
              value={legacyInstall.hub_url}
              aria-label={t("deployment.copyHub")}
            />
          </div>
          <code>{legacyInstall.hub_url}</code>
          <div className="row spread">
            <strong>{t("token")}</strong>
            <div className="row">
              {toggleToken}
              <CopyButton
                className="sm"
                value={legacyInstall.node_token}
                aria-label={t("deployment.copyToken")}
              />
            </div>
          </div>
          <code>{revealed ? legacyInstall.node_token : "••••••••"}</code>
        </div>
      ) : method !== "manual" ? (
        <div className="deployCommand">
          <div className="row spread">
            <p>{t(`deployment.${method}Hint`)}</p>
            {!legacyMode && (
              <Badge className={enrollment ? "info" : ""}>
                {enrollment ? <Clock size={12} /> : <ShieldCheck size={12} />}
                {enrollment
                  ? t("deployment.oneTimeValid", { minutes: expiresInMin })
                  : t("deployment.oneTimeBadge")}
              </Badge>
            )}
          </div>
          <div className="deployTerminal">
            <div className="row spread">
              <span className="row">
                {method === "compose" ? (
                  <FileCode2 size={15} />
                ) : (
                  <SquareTerminal size={15} />
                )}
                {method === "compose" ? "compose.yaml" : "Bash"}
              </span>
              <div className="row">
                {!legacyMode && enrollment && (
                  <button
                    type="button"
                    className="deployReveal"
                    disabled={issuing}
                    onClick={() => void issueAndCopy(true)}
                  >
                    <RefreshCw size={13} />
                    {t("deployment.reissue")}
                  </button>
                )}
                {(legacyMode || (enrollment && !methodChangedFromIssued)) &&
                  toggleToken}
              </div>
            </div>
            <pre dir="ltr">{preview}</pre>
          </div>
          {enrollmentConsumed && (
            <output className="deploySlowHelp">
              <small>{t("deployment.consumedWaitingHint")}</small>
            </output>
          )}
          <div className="row" style={{ gap: 8 }}>
            <Button
              className="primary deployCopy"
              disabled={
                issuing || (enrollmentConsumed && !methodChangedFromIssued)
              }
              onClick={() => void issueAndCopy(false)}
            >
              {copiedFlag ? <Check size={15} /> : <Copy size={15} />}
              {copiedFlag
                ? t("copied")
                : t(
                    legacyMode
                      ? method === "compose"
                        ? "deployment.copyComposeLegacy"
                        : method === "binary"
                          ? "deployment.copyBinaryLegacy"
                          : "deployment.copyCommandLegacy"
                      : method === "compose"
                        ? "deployment.copyCompose"
                        : method === "binary"
                          ? "deployment.copyBinary"
                          : "deployment.copyCommand",
                  )}
            </Button>
            {markRetryId !== null && (
              <Button
                className="sm"
                onClick={() => void retryMarkCopied(markRetryId)}
              >
                {t("deployment.retryMark")}
              </Button>
            )}
          </div>
        </div>
      ) : null}
      {diag?.steps && diag.steps.length > 0 && (
        <DeploymentSteps diag={diag} nodeId={id} onRefetch={onRefetchDiag} />
      )}
      {!advanced && (
        <button
          type="button"
          className="deployMore"
          onClick={() => setAdvanced("compose")}
        >
          {t("deployment.advanced")} <ChevronRight size={15} />
        </button>
      )}
    </div>
  );
}

export function Deployment({
  node,
  check,
  onClose,
  onKernels,
}: {
  node: Node;
  check: boolean;
  onClose: () => void;
  onKernels: () => void;
}) {
  const { t } = useTranslation();
  const [issuedId, setIssuedId] = useState<number>();
  const [checking, setChecking] = useState(check);
  const [phase, setPhase] = useState<"redeploy" | "waiting" | "connected">(
    node.online && !check ? "redeploy" : "waiting",
  );
  const [redeploy] = useState(() => hasConnected(node));
  const status = useResource<Node>(`nodes/${node.id}`, {
    staleTime: 0,
    refetchInterval: phase === "connected" ? 10000 : 3000,
  });
  const diagPath =
    issuedId !== undefined
      ? `nodes/${node.id}/deployment-status?enrollment_id=${issuedId}`
      : `nodes/${node.id}/deployment-status`;
  const diag = useResource<DeploymentStatus>(diagPath, {
    staleTime: 0,
    refetchInterval: phase === "connected" ? 10000 : 3000,
  });
  const current =
    status.isFetchedAfterMount && status.data ? status.data : node;
  const blocked = !current.enabled || Boolean(current.pending_action);

  useEffect(() => {
    if (!status.isFetchedAfterMount || status.error || blocked) return;
    const d = diag.data;
    const latest = d?.latest_enrollment;
    const verifiedEnroll =
      issuedId !== undefined &&
      latest?.id === issuedId &&
      latest.status === "verified" &&
      Boolean(d?.agent_ready || d?.ready_for_kernels);
    if (issuedId !== undefined && !verifiedEnroll) return;
    if (!current.online) {
      setPhase("waiting");
    } else if (
      phase !== "connected" &&
      (phase === "waiting" || verifiedEnroll)
    ) {
      setPhase("connected");
      void client.invalidateQueries({ queryKey: ["nodes"], exact: true });
      void client.invalidateQueries({ queryKey: ["dashboard"] });
    }
  }, [
    blocked,
    current.online,
    issuedId,
    diag.data,
    phase,
    status.error,
    status.isFetchedAfterMount,
  ]);

  const installed = kernelTotals([current]).installed > 0;
  const showCheck = checking && phase !== "connected";
  const title = checking
    ? t("deployment.check")
    : t(redeploy ? "deployment.redeploy" : "hostDetail.deploy");
  return (
    <Dialog title={title} onClose={onClose} className="deployDialog">
      <div className="deployHost">
        <div className="deployIdentity">
          <strong>{current.name}</strong>
          {current.host && <small>{current.host}</small>}
        </div>
        <output>
          {current.pending_action ? (
            <HostPendingAction node={current} />
          ) : !current.enabled ? (
            <Badge>{t("disabled")}</Badge>
          ) : status.error || showCheck ? null : current.online ? (
            <StatusBadge online />
          ) : (
            <Badge className="warning">
              <b />
              {t("deployment.waiting")}
            </Badge>
          )}
        </output>
      </div>
      {status.error && !blocked && !showCheck && (
        <div className="row spread deployError" role="alert">
          {t("deployment.statusError")}
          <Button
            className="sm"
            disabled={status.isFetching}
            onClick={() => status.refetch()}
          >
            <RefreshCw size={13} />
            {t("retry")}
          </Button>
        </div>
      )}
      {blocked ? (
        <p>
          {t(
            current.pending_action
              ? "deployment.stopping"
              : "deployment.disabled",
          )}
        </p>
      ) : phase === "connected" ? (
        <div className="deployResult isConnected">
          <CircleCheck size={38} aria-hidden="true" />
          <h3 aria-live="polite">{t("deployment.connected")}</h3>
          <AgentInfo node={current} />
          {diag.data && (
            <DeploymentSteps
              diag={diag.data}
              nodeId={current.id}
              onRefetch={() => void diag.refetch()}
            />
          )}
          <div className="row">
            <Button onClick={onClose}>{t("deployment.done")}</Button>
            {!current.monitor_only && (
              <Button className="primary" onClick={onKernels}>
                <Boxes size={15} />
                {t(installed ? "deployment.kernels" : "deployment.install")}
                <ArrowRight size={14} />
              </Button>
            )}
          </div>
        </div>
      ) : checking ? (
        <div className="deployResult">
          <Radio size={34} aria-hidden="true" />
          <h3 aria-live="polite">
            {t(
              status.error
                ? "deployment.statusError"
                : status.isFetchedAfterMount
                  ? "deployment.offline"
                  : "deployment.checking",
            )}
          </h3>
          <HostLastSeen node={current} />
          {diag.data && (
            <DeploymentSteps
              diag={diag.data}
              nodeId={current.id}
              onRefetch={() => void diag.refetch()}
            />
          )}
          {status.isFetchedAfterMount && !status.error && (
            <p>{t("deployment.troubleshoot")}</p>
          )}
          <div className="row">
            <Button onClick={() => setChecking(false)}>
              <SquareTerminal size={15} />
              {t("deployment.redeploy")}
            </Button>
            <Button
              className="primary"
              disabled={status.isFetching}
              onClick={() => {
                void status.refetch();
                void diag.refetch();
              }}
            >
              <RefreshCw size={14} />
              {t("refresh")}
            </Button>
          </div>
        </div>
      ) : (
        <Installation
          id={current.id}
          nodeOnline={current.online}
          diag={diag.data}
          onRefetchDiag={() => void diag.refetch()}
          onEnrollmentIssued={(eid) => {
            setIssuedId(eid);
            setPhase(
              eid === undefined && current.online ? "redeploy" : "waiting",
            );
            void diag.refetch();
          }}
        />
      )}
    </Dialog>
  );
}
