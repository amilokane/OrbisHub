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

function DeploymentSteps({ diag }: { diag: DeploymentStatus }) {
  const { t } = useTranslation();
  return (
    <div className="deployDiag">
      <ol className="deploySteps">
        {diag.steps.map((step) => (
          <li key={step.key} className={`deployStep is-${step.status}`}>
            <span className="deployStepDot" aria-hidden="true" />
            <div className="deployStepBody">
              <strong>
                {t(`deployment.step.${step.key}`, { defaultValue: step.key })}
              </strong>
              {step.detail && <small>{step.detail}</small>}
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
      {diag.slow_warning &&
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
  onEnrollmentIssued,
  diag,
}: {
  id: number;
  onEnrollmentIssued: (id: number | undefined) => void;
  diag?: DeploymentStatus;
}) {
  const { t } = useTranslation();
  const info = useResource<Install>(`nodes/${id}/install`, { staleTime: 0 });
  const [docker, setDocker] = useState(false);
  const [portHopping, setPortHopping] = useState(false);
  const [advanced, setAdvanced] = useState<AdvancedMethod | null>(null);
  const [revealed, setRevealed] = useState(false);
  const [legacyMode, setLegacyMode] = useState(false);
  const [enrollment, setEnrollment] = useState<AgentEnrollment | null>(null);
  const [issuing, setIssuing] = useState(false);
  const [copiedFlag, setCopiedFlag] = useState(false);

  if (info.error) return <ErrorState error={info.error} retry={info.refetch} />;
  if (!info.data || !info.isFetchedAfterMount) return <Skeleton />;

  const legacyInstall = info.data;
  const activeInstall =
    !legacyMode && enrollment?.install ? enrollment.install : legacyInstall;
  const dockerMethod =
    portHopping && activeInstall.docker_managed_cmd ? "managed" : "docker";
  const method = advanced ?? (docker ? dockerMethod : "systemd");
  const commands = {
    systemd: activeInstall.systemd_cmd,
    docker: activeInstall.docker_run_cmd,
    managed: activeInstall.docker_managed_cmd ?? activeInstall.docker_run_cmd,
    compose: activeInstall.docker_compose,
    binary: activeInstall.binary_cmd,
    manual: legacyInstall.node_token,
  };
  const secretToMask =
    !legacyMode && enrollment?.enroll_code
      ? enrollment.enroll_code
      : legacyInstall.node_token;
  const command = commands[method];
  const preview =
    !legacyMode && !enrollment && method !== "manual"
      ? t("deployment.oneTimeReadyHint")
      : revealed || !secretToMask
        ? command
        : command.replaceAll(secretToMask, "••••••••");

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
      if (forceReissue || !current || current.expires_at <= nowSec + 15) {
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
      const nextInstall = current.install ?? legacyInstall;
      const nextCommands = {
        systemd: nextInstall.systemd_cmd,
        docker: nextInstall.docker_run_cmd,
        managed: nextInstall.docker_managed_cmd ?? nextInstall.docker_run_cmd,
        compose: nextInstall.docker_compose,
        binary: nextInstall.binary_cmd,
        manual: legacyInstall.node_token,
      };
      const cmdToCopy = nextCommands[method];
      const ok = await copyText(cmdToCopy);
      if (!ok) {
        toast.error(t("failed"));
        return;
      }
      await api(`nodes/${id}/enrollments/${current.id}/copied`, "POST");
      onEnrollmentIssued(current.id);
      setCopiedFlag(true);
      window.setTimeout(() => setCopiedFlag(false), 2000);
      toast.success(t("deployment.oneTimeCopied"));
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
          {docker && activeInstall.docker_managed_cmd && (
            <Label className="row spread deployOption">
              {t("deployment.portHopping")}
              <Switch
                checked={portHopping}
                onChange={(e) => setPortHopping(e.target.checked)}
              />
            </Label>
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

      {method === "manual" ? (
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
      ) : (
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
                {(legacyMode || enrollment) && toggleToken}
              </div>
            </div>
            <pre dir="ltr">{preview}</pre>
          </div>
          <Button
            className="primary deployCopy"
            disabled={issuing}
            onClick={() => void issueAndCopy(false)}
          >
            {copiedFlag ? <Check size={15} /> : <Copy size={15} />}
            {copiedFlag
              ? t("copied")
              : t(
                  method === "compose"
                    ? "deployment.copyCompose"
                    : method === "binary"
                      ? "deployment.copyBinary"
                      : "deployment.copyCommand",
                )}
          </Button>
        </div>
      )}
      {diag?.steps && diag.steps.length > 0 && <DeploymentSteps diag={diag} />}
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
  const diag = useResource<DeploymentStatus>(
    `nodes/${node.id}/deployment-status`,
    {
      staleTime: 0,
      refetchInterval: phase === "connected" ? 10000 : 3000,
    },
  );
  const current =
    status.isFetchedAfterMount && status.data ? status.data : node;
  const blocked = !current.enabled || Boolean(current.pending_action);

  useEffect(() => {
    if (!status.isFetchedAfterMount || status.error || blocked) return;
    const latest = diag.data?.latest_enrollment;
    const verifiedEnroll =
      issuedId !== undefined &&
      latest?.id === issuedId &&
      latest.status === "verified" &&
      diag.data?.ready_for_kernels;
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
    diag.data?.latest_enrollment,
    diag.data?.ready_for_kernels,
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
          {diag.data && <DeploymentSteps diag={diag.data} />}
          <div className="row">
            <Button onClick={onClose}>{t("deployment.done")}</Button>
            <Button className="primary" onClick={onKernels}>
              <Boxes size={15} />
              {t(installed ? "deployment.kernels" : "deployment.install")}
              <ArrowRight size={14} />
            </Button>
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
          {diag.data && <DeploymentSteps diag={diag.data} />}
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
          key={current.token}
          id={current.id}
          diag={diag.data}
          onEnrollmentIssued={(id) => {
            setIssuedId(id);
            setPhase(
              id === undefined && current.online ? "redeploy" : "waiting",
            );
            void diag.refetch();
          }}
        />
      )}
    </Dialog>
  );
}
