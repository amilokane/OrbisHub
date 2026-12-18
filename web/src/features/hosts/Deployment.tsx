import {
  ArrowLeft,
  ArrowRight,
  Boxes,
  Check,
  ChevronRight,
  CircleCheck,
  Container,
  Eye,
  EyeOff,
  FileCode2,
  Radio,
  RefreshCw,
  Server,
  SquareTerminal,
} from "lucide-react";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { type Install, type Node, client, useResource } from "../../api";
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

function Installation({ id }: { id: number }) {
  const { t } = useTranslation();
  const info = useResource<Install>(`nodes/${id}/install`, { staleTime: 0 });
  const [docker, setDocker] = useState(false);
  const [tuning, setTuning] = useState(false);
  const [advanced, setAdvanced] = useState<AdvancedMethod | null>(null);
  const [revealed, setRevealed] = useState(false);

  if (info.error) return <ErrorState error={info.error} retry={info.refetch} />;
  if (!info.data || !info.isFetchedAfterMount) return <Skeleton />;

  const install = info.data;
  const dockerMethod =
    tuning && install.docker_managed_cmd ? "managed" : "docker";
  const method = advanced ?? (docker ? dockerMethod : "systemd");
  const commands = {
    systemd: install.systemd_cmd,
    docker: install.docker_run_cmd,
    managed: install.docker_managed_cmd ?? install.docker_run_cmd,
    compose: install.docker_compose,
    binary: install.binary_cmd,
    manual: install.node_token,
  };
  const command = commands[method];
  const preview =
    revealed || !install.node_token
      ? command
      : command.replaceAll(install.node_token, "••••••••");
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

  return (
    <div className="deploySetup">
      {advanced ? (
        <div className="deployAdvanced">
          <Button className="sm ghost" onClick={() => setAdvanced(null)}>
            <ArrowLeft size={14} /> {t("deployment.back")}
          </Button>
          <fieldset className="segmented" aria-label={t("deployment.advanced")}>
            {advancedMethods.map((item) => (
              <button
                key={item}
                type="button"
                aria-pressed={advanced === item}
                onClick={() => setAdvanced(item)}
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
          {docker && install.docker_managed_cmd && (
            <Label className="row spread deployTuning">
              {t("deployment.tuning")}
              <Switch
                checked={tuning}
                onChange={(e) => setTuning(e.target.checked)}
              />
            </Label>
          )}
        </fieldset>
      )}

      {method === "manual" ? (
        <div className="deployCredentials">
          <div className="row spread">
            <strong>{t("deployment.hub")}</strong>
            <CopyButton
              className="sm"
              value={install.hub_url}
              aria-label={t("deployment.copyHub")}
            />
          </div>
          <code>{install.hub_url}</code>
          <div className="row spread">
            <strong>{t("token")}</strong>
            <div className="row">
              {toggleToken}
              <CopyButton
                className="sm"
                value={install.node_token}
                aria-label={t("deployment.copyToken")}
              />
            </div>
          </div>
          <code>{preview}</code>
        </div>
      ) : (
        <div className="deployCommand">
          <p>{t(`deployment.${method}Hint`)}</p>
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
              {toggleToken}
            </div>
            <pre dir="ltr">{preview}</pre>
          </div>
          <CopyButton
            key={method}
            className="primary deployCopy"
            label={t(
              method === "compose"
                ? "deployment.copyCompose"
                : method === "binary"
                  ? "deployment.copyBinary"
                  : "deployment.copyCommand",
            )}
            value={command}
          />
        </div>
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
  const [checking, setChecking] = useState(check);
  const [phase, setPhase] = useState<"redeploy" | "waiting" | "connected">(
    node.online && !check ? "redeploy" : "waiting",
  );
  const [redeploy] = useState(() => hasConnected(node));
  const status = useResource<Node>(`nodes/${node.id}`, {
    staleTime: 0,
    refetchInterval: phase === "connected" ? 10000 : 3000,
  });
  const current =
    status.isFetchedAfterMount && status.data ? status.data : node;
  const blocked = !current.enabled || Boolean(current.pending_action);
  // An online host must disconnect first before we can confirm a redeployment.
  useEffect(() => {
    if (!status.isFetchedAfterMount || status.error || blocked) return;
    if (!current.online) {
      setPhase("waiting");
    } else if (phase === "waiting") {
      setPhase("connected");
      void client.invalidateQueries({ queryKey: ["nodes"], exact: true });
      void client.invalidateQueries({ queryKey: ["dashboard"] });
    }
  }, [
    blocked,
    current.online,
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
              onClick={() => status.refetch()}
            >
              <RefreshCw size={14} />
              {t("refresh")}
            </Button>
          </div>
        </div>
      ) : (
        <Installation key={current.token} id={current.id} />
      )}
    </Dialog>
  );
}
