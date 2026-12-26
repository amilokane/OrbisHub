import { useMutation } from "@tanstack/react-query";
import {
  AlertTriangle,
  CircleCheck,
  Eye,
  EyeOff,
  Loader2,
  RefreshCw,
  Share2,
} from "lucide-react";
import {
  type ComponentProps,
  type FormEvent,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type InboundPreviewResponse,
  type Node,
  api,
  createIdempotencyKey,
} from "../../api";
import { CopyButton, ErrorState } from "../../components/common";
import { QRCodeSvg } from "../../components/common/QRCodeSvg";
import { Badge, Button, Input, Select, Switch } from "../../components/ui";
import type { Key } from "../../i18n";
import { CertificateSelect } from "../certificates/CertificateSelect";
import "../hosts/access.css";
import { RealitySNIPicker, primaryDomain } from "./RealitySNIPicker";
import { invalidateInbounds, useInboundDeployment } from "./invalidateInbounds";
import {
  type Credential,
  type Preset,
  compatibleKernel,
  credentialTypes,
  freshCredential,
  presets,
  ssMethods,
} from "./presets";
import { stackLabel } from "./stackLabels";
import type { Inbound, InboundConfig, KernelCapabilities } from "./types";
import "./inbound-form.css";

const lists = new Set([
  "alpn",
  "reality_server_names",
  "reality_short_ids",
  "padding_scheme",
]);
const outerFields = new Set([
  "name",
  "listen",
  "port",
  "share_host",
  "share_port",
  "cert_id",
  "enabled",
  "sniff",
]);
const generationLabel = {
  uuid: "genUuid",
  reality: "genReality",
  ss: "genSs",
  password: "genPassword",
} as const;

function draftFields(initial: InboundConfig): Record<string, string> {
  return Object.fromEntries(
    Object.entries(initial).map(([key, value]) => [
      key,
      Array.isArray(value)
        ? value.join(key === "padding_scheme" ? "\n" : ", ")
        : key === "extra_json" && typeof value !== "string"
          ? JSON.stringify(value, null, 2)
          : String(value ?? ""),
    ]),
  );
}

function presetFields(preset: Preset) {
  return {
    transport: preset.transport,
    security: preset.security,
    ...preset.fields,
  };
}

function presetCredentials(preset: Preset) {
  const cipher = preset.fields?.ss_method ?? ssMethods[0];
  return {
    types: credentialTypes(preset.protocol, preset.security, cipher),
    cipher,
  };
}

function normalizeSNIsForSubmit(raw: string): string[] {
  return Array.from(
    new Set(
      raw
        .split(/[,，]/)
        .map((s) => primaryDomain(s))
        .filter(Boolean),
    ),
  );
}

function DeploymentProgressPanel({
  nodeId,
  inbound,
  deploymentId,
  onDone,
  onContinue,
}: {
  nodeId: number;
  inbound: Inbound;
  deploymentId: number;
  onDone: () => void;
  onContinue: () => void;
}) {
  const { t } = useTranslation();
  const depQuery = useInboundDeployment(nodeId, deploymentId);
  const dep = depQuery.data;
  const status = dep?.status ?? "syncing";
  const terminal = depQuery.terminal;
  const [uri, setUri] = useState<string>("");
  const [uriBusy, setUriBusy] = useState(false);
  const [retrying, setRetrying] = useState(false);

  async function retryDeploy() {
    setRetrying(true);
    try {
      await api(
        `nodes/${nodeId}/inbound-deployments/${deploymentId}/retry`,
        "POST",
      );
      await depQuery.refetch();
      toast.success(t("saved"));
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t("failed"));
    } finally {
      setRetrying(false);
    }
  }

  async function fetchShareUri() {
    setUriBusy(true);
    try {
      const res = await api<{ uri: string }>(`inbounds/${inbound.id}/uri`);
      setUri(res.uri);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t("failed"));
    } finally {
      setUriBusy(false);
    }
  }

  if (depQuery.error)
    return <ErrorState error={depQuery.error} retry={depQuery.refetch} />;
  const item = dep?.items?.[0];

  return (
    <div className="stack wizardDeployPanel">
      <div className="row spread">
        <div className="row" style={{ gap: 8 }}>
          {status === "deployed" ? (
            <CircleCheck size={20} style={{ color: "var(--success)" }} />
          ) : terminal ? (
            <AlertTriangle size={20} style={{ color: "var(--destructive)" }} />
          ) : (
            <Loader2 size={20} className="uiSpin" />
          )}
          <strong>
            {status === "deployed"
              ? t("wizard.deployConfirmed")
              : status === "failed" || status === "partial_failed"
                ? t("wizard.deployFailed")
                : terminal
                  ? t(`wizard.deployStatus.${status}`, { defaultValue: status })
                  : t("wizard.deployProgressTitle")}
          </strong>
        </div>
        <Badge
          className={
            status === "deployed" ? "success" : terminal ? "danger" : "warning"
          }
        >
          {t(`wizard.deployStatus.${status}`, { defaultValue: status })}
        </Badge>
      </div>

      <div className="hostFormSummary">
        <strong>{inbound.name}</strong>
        <span>
          {inbound.kernel_type} · {inbound.protocol} · :{inbound.port}
        </span>
        {item?.publish_status && (
          <Badge>
            {t(`wizard.publishStatus.${item.publish_status}`, {
              defaultValue: item.publish_status,
            })}
          </Badge>
        )}
      </div>

      {(dep?.last_error || item?.error) && (
        <p className="danger" role="alert">
          {item?.error || dep?.last_error}
        </p>
      )}

      {status === "deployed" && (
        <div className="stack">
          {uri ? (
            <div className="stack inboundShare">
              <QRCodeSvg value={uri} />
              <Input
                readOnly
                value={uri}
                aria-label={t("uri")}
                onFocus={(e) => e.target.select()}
              />
              <CopyButton value={uri} label={t("management.copyUri")} />
            </div>
          ) : (
            <div className="row">
              <Button
                type="button"
                className="subtle"
                disabled={uriBusy}
                onClick={() => void fetchShareUri()}
              >
                <Share2 size={14} />
                {t("wizard.fetchShareUri")}
              </Button>
            </div>
          )}
        </div>
      )}

      <div className="row spread" style={{ marginTop: 8 }}>
        <div className="row" style={{ gap: 8 }}>
          {(status === "failed" ||
            status === "partial_failed" ||
            status === "unverified" ||
            status === "waiting_host") && (
            <Button
              type="button"
              className="primary"
              disabled={retrying}
              onClick={() => void retryDeploy()}
            >
              <RefreshCw size={14} />
              {t("wizard.retryDeploy")}
            </Button>
          )}
          <Button type="button" onClick={onContinue}>
            {t("wizard.continueCreate")}
          </Button>
        </div>
        <Button
          type="button"
          className={terminal ? "primary" : ""}
          onClick={onDone}
        >
          {t("deployment.done")}
        </Button>
      </div>
    </div>
  );
}

export function InboundForm({
  caps,
  nodeId,
  initialNodeId,
  nodes = [],
  item,
  initial,
  preferred,
  done,
  onCancel,
  onNavigate,
}: {
  caps: KernelCapabilities[];
  nodeId?: number;
  initialNodeId?: number;
  nodes?: Node[];
  item?: Inbound;
  initial: InboundConfig & { protocol?: string };
  preferred: string;
  done: () => void;
  onCancel?: () => void;
  onNavigate?: () => void;
}) {
  const { t } = useTranslation();
  const [selected, select] = useState(initialNodeId ?? nodes[0]?.id);
  const targetNodeId = item?.node_id ?? nodeId ?? selected;
  const host = nodes.find((n) => n.id === targetNodeId);
  const fieldId = useId();
  const shareHostInputRef = useRef<HTMLInputElement>(null);

  const [defaults] = useState(() => {
    if (item || initial.protocol) return;
    const vision = presets.find((preset) => preset.id === "vision");
    if (!vision) return;
    const installed = host?.kernels?.find((k) => k.running || k.installed);
    const k = compatibleKernel(
      vision,
      preferred || installed?.kernel_type || "",
      caps,
    );
    if (k) return { preset: vision, kernel: k.type };
  });

  const [activeTab, setActiveTab] = useState<"proto" | "adv">("proto");
  const [continueAfterSave, setContinueAfterSave] = useState(false);

  const [kernel, setKernel] = useState(
    item?.kernel_type ?? defaults?.kernel ?? preferred,
  );
  const cap = caps.find((k) => k.type === kernel) ?? caps[0];
  const [protocol, setProtocol] = useState(
    item?.protocol ?? initial.protocol ?? defaults?.preset.protocol ?? "",
  );
  const proto =
    cap?.protocols.find((pr) => pr.protocol === protocol) ?? cap?.protocols[0];
  const p = proto?.protocol ?? "";
  const [fields, setFields] = useState<Record<string, string>>(() =>
    defaults ? presetFields(defaults.preset) : draftFields(initial),
  );
  const tr =
    proto?.transports.find((tItem) => tItem.type === fields.transport) ??
    proto?.transports[0];
  const sec = tr?.securities.includes(fields.security)
    ? fields.security
    : tr?.securities[0];
  const method = fields.ss_method || ssMethods[0];

  const [name, setName] = useState(item?.name ?? "");
  const [manualName, setManualName] = useState(Boolean(item));
  const [port, setPort] = useState(String(item?.port ?? 443));
  const [listen, setListen] = useState(item?.listen ?? "0.0.0.0");
  const [shareHost, setShareHost] = useState(item?.share_host ?? "");
  const [sharePort, setSharePort] = useState(
    item?.share_port ? String(item.share_port) : "",
  );
  const [certId, setCertId] = useState<number | null>(item?.cert_id ?? null);
  const [certificateName, setCertificateName] = useState("");
  const [scenario, setScenario] = useState<Preset | null>(
    defaults?.preset ?? null,
  );
  const [revealSecrets, setRevealSecrets] = useState(false);
  const [validation, setValidation] = useState("");
  const [generation, setGeneration] = useState(() =>
    defaults ? presetCredentials(defaults.preset) : null,
  );
  const [genFailed, setGenFailed] = useState(false);
  const generating = generation !== null;

  const presetDraftsRef = useRef<Record<string, Record<string, string>>>({});
  const genSeqRef = useRef(0);
  const idemRef = useRef<{ body: string; key: string }>({
    body: "",
    key: createIdempotencyKey(),
  });
  const submitModeRef = useRef<string>("deploy");

  const [previewResult, setPreview] = useState<{
    request: object;
    data?: InboundPreviewResponse;
    error?: Error;
  } | null>(null);
  const [previewRetry, setPreviewRetry] = useState<{
    request: object | null;
  }>();
  const [activeDeploy, setActiveDeploy] = useState<{
    nodeId: number;
    inbound: Inbound;
    deploymentId: number;
  } | null>(null);

  useEffect(() => {
    if (!generation) return;
    const seq = ++genSeqRef.current;
    const { types, cipher } = generation;
    setGenFailed(false);
    const timer = window.setTimeout(async () => {
      try {
        const parts = await Promise.all(
          types.map((type) => freshCredential(type, cipher)),
        );
        if (seq === genSeqRef.current) {
          setFields((old) => Object.assign({}, old, ...parts));
        }
      } catch {
        if (seq === genSeqRef.current) {
          setGenFailed(true);
          toast.error(t("wizard.generationError"));
        }
      } finally {
        if (seq === genSeqRef.current) setGeneration(null);
      }
    }, 0);
    return () => {
      window.clearTimeout(timer);
    };
  }, [generation, t]);

  const previewRequest = useMemo(() => {
    if (!targetNodeId || !cap || !tr || !sec || activeDeploy) return null;
    const cfg: Record<string, unknown> = {
      transport: tr.type,
      security: sec,
    };
    if (fields.flow) cfg.flow = fields.flow;
    if (fields.sni || certificateName) cfg.sni = fields.sni || certificateName;
    if (fields.ss_method) cfg.ss_method = fields.ss_method;
    if (fields.server_password) cfg.server_password = fields.server_password;
    if (fields.default_uuid) cfg.default_uuid = fields.default_uuid;
    if (fields.reality_dest) cfg.reality_dest = fields.reality_dest;
    if (fields.reality_private_key)
      cfg.reality_private_key = fields.reality_private_key;
    if (fields.reality_public_key)
      cfg.reality_public_key = fields.reality_public_key;
    if (fields.reality_server_names) {
      cfg.reality_server_names = normalizeSNIsForSubmit(
        fields.reality_server_names,
      );
    }
    if (fields.hy2_hop_ports) cfg.hy2_hop_ports = fields.hy2_hop_ports;
    return {
      nodeId: targetNodeId,
      body: {
        id: item?.id ?? 0,
        kernel_type: cap.type,
        protocol: p,
        name: name || "preview",
        listen: listen || "0.0.0.0",
        port: Number(port) || 0,
        share_host: shareHost.trim(),
        share_port: Number(sharePort) || 0,
        cert_id: sec === "tls" ? certId : null,
        enabled: true,
        config_json: JSON.stringify(cfg),
      },
    };
  }, [
    targetNodeId,
    cap,
    tr,
    sec,
    activeDeploy,
    fields,
    certificateName,
    item?.id,
    name,
    port,
    listen,
    shareHost,
    sharePort,
    certId,
    p,
  ]);
  const currentPreview =
    previewResult?.request === previewRequest ? previewResult : null;
  const preview = currentPreview?.data;
  useEffect(() => {
    if (!previewRequest) return;
    let active = true;
    const timer = window.setTimeout(
      async () => {
        try {
          const data = await api<InboundPreviewResponse>(
            `nodes/${previewRequest.nodeId}/inbounds/preview`,
            "POST",
            previewRequest.body,
          );
          if (active) setPreview({ request: previewRequest, data });
        } catch (error) {
          if (active)
            setPreview({ request: previewRequest, error: error as Error });
        }
      },
      previewRetry?.request === previewRequest ? 0 : 300,
    );
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [previewRequest, previewRetry]);

  const credentials = credentialTypes(p, sec ?? "", method);
  const displayName =
    !manualName && scenario && host
      ? t("wizard.friendlyName", {
          host: host.name,
          scenario: t(`wizard.preset.${scenario.id}.short`),
        })
      : name;

  function update(key: string, value: string) {
    setFields((old) => ({ ...old, [key]: value }));
  }

  const changeServerNames = useCallback((value: string) => {
    setFields((old) => {
      const previous = primaryDomain(old.reality_server_names ?? "");
      const domain = primaryDomain(value);
      const dest = old.reality_dest?.trim();
      const linked =
        !dest || dest.toLowerCase() === `${previous.toLowerCase()}:443`;
      const nextDest = domain ? `${domain}:443` : "";
      return {
        ...old,
        reality_server_names: value,
        reality_dest: linked ? nextDest : old.reality_dest,
      };
    });
  }, []);

  function generate(type: Credential, cipher = method) {
    setGeneration({ types: [type], cipher });
  }

  function applyPreset(next: Preset) {
    if (scenario?.id === next.id) return;
    if (scenario) {
      presetDraftsRef.current[scenario.id] = { ...fields };
    }
    const k = compatibleKernel(next, cap?.type ?? "", caps);
    if (!k) return;
    setKernel(k.type);
    setProtocol(next.protocol);
    setScenario(next);
    setValidation("");
    setPort(String(next.port));
    const cached = presetDraftsRef.current[next.id];
    const config = cached ? { ...cached } : presetFields(next);
    if (!cached && sec === "reality" && next.security === "reality") {
      Object.assign(config, {
        reality_server_names: fields.reality_server_names,
        reality_dest: fields.reality_dest,
      });
    }
    setFields(config);
    if (!cached) {
      setGeneration(presetCredentials(next));
    }
  }

  function switchHost(nextNodeId: number) {
    select(nextNodeId);
    setPreview(null);
    setCertId(null);
    if (!item && credentials.length > 0) {
      setGeneration({ types: credentials, cipher: method });
    }
  }

  function customize() {
    if (!manualName) setName(displayName);
    setScenario(null);
    setValidation("");
  }

  function validate(message: string, targetTab: "proto" | "adv" = "proto") {
    setValidation(message);
    setActiveTab(targetTab);
  }

  function handleContinueCreate() {
    setActiveDeploy(null);
    setManualName(false);
    setName("");
    const nextPort = Number(port) === 443 ? 8443 : Number(port) + 1;
    setPort(String(nextPort <= 65535 ? nextPort : 20443));
    setActiveTab("proto");
    if (credentials.length > 0) {
      setGeneration({ types: credentials, cipher: method });
    }
  }

  const save = useMutation({
    mutationFn: ({
      body,
      idempotencyKey,
    }: {
      body: Record<string, unknown>;
      idempotencyKey?: string;
    }) =>
      api<Inbound>(
        item ? `inbounds/${item.id}` : `nodes/${targetNodeId}/inbounds`,
        item ? "PUT" : "POST",
        body,
        idempotencyKey ? { idempotencyKey } : undefined,
      ),
    onSuccess: (created) => {
      if (targetNodeId) invalidateInbounds(targetNodeId);
      if (!item) {
        idemRef.current = { body: "", key: createIdempotencyKey() };
      }
      if (!item && submitModeRef.current === "save_only") {
        toast.success(t("wizard.savedDisabledToast"));
        if (continueAfterSave) {
          handleContinueCreate();
          return;
        }
        done();
        return;
      }
      if (!item && continueAfterSave && !created.deployment_id) {
        toast.success(t("saved"));
        handleContinueCreate();
        return;
      }
      if (!item && created.deployment_id && targetNodeId) {
        setActiveDeploy({
          nodeId: targetNodeId,
          inbound: created,
          deploymentId: created.deployment_id,
        });
        return;
      }
      done();
    },
    onError: (e) => {
      validate(t("management.changeError", { reason: e.message }), "proto");
    },
  });

  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (generating || save.isPending) return;
    const data = new FormData(event.currentTarget);
    const val = (key: string) => String(data.get(key) ?? "").trim();
    const isSaveOnly = !item && submitModeRef.current === "save_only";
    if (!item && !isSaveOnly && !preview?.valid) return;
    if (!targetNodeId || !cap || !tr || !sec || !val("name"))
      return validate(t("invalid"), "proto");
    if (sec === "tls" && !val("cert_id") && !isSaveOnly)
      return validate(t("wizard.chooseCert"), "proto");
    const config: Record<string, unknown> = {
      transport: tr.type,
      security: sec,
      sniff: data.has("sniff"),
    };
    for (const [key, value] of Object.entries(initial)) {
      if (!knownConfigFields.has(key)) config[key] = value;
    }
    for (const [key, raw] of data) {
      if (outerFields.has(key)) continue;
      const value = String(raw).trim();
      if (!value) continue;
      if (key === "extra_json") {
        try {
          const extra: unknown = JSON.parse(value);
          if (!extra || typeof extra !== "object" || Array.isArray(extra))
            return validate(t("wizard.invalidExtra"), "adv");
          config[key] = extra;
        } catch {
          return validate(t("invalidJson"), "adv");
        }
      } else if (key === "reality_server_names") {
        config[key] = normalizeSNIsForSubmit(value);
      } else if (lists.has(key)) {
        config[key] = value
          .split(key === "padding_scheme" ? /\r?\n/ : /[,，]/)
          .map((s) => s.trim())
          .filter(Boolean);
      } else {
        config[key] =
          key.endsWith("_mbps") || key === "hy2_hop_interval"
            ? Number(value)
            : value;
      }
    }
    setValidation("");
    const body: Record<string, unknown> = {
      updated_at: item?.updated_at,
      kernel_type: cap.type,
      protocol: p,
      name: val("name"),
      listen: val("listen") || "0.0.0.0",
      port: Number(port),
      share_host: val("share_host"),
      share_port: Number(val("share_port")),
      cert_id: Number(val("cert_id")) || null,
      enabled: item ? data.has("enabled") : !isSaveOnly,
      sort_order: item?.sort_order ?? 0,
      config_json: JSON.stringify(config),
    };
    if (!item) {
      body.deploy_mode = submitModeRef.current;
      if (preview?.revision) {
        body.preview_revision = preview.revision;
      }
    }
    let idemKey: string | undefined;
    if (!item) {
      const serialized = JSON.stringify(body);
      if (idemRef.current.body !== serialized) {
        idemRef.current = { body: serialized, key: createIdempotencyKey() };
      }
      idemKey = idemRef.current.key;
    }
    save.mutate({ body, idempotencyKey: idemKey });
  }

  if (activeDeploy) {
    return (
      <DeploymentProgressPanel
        nodeId={activeDeploy.nodeId}
        inbound={activeDeploy.inbound}
        deploymentId={activeDeploy.deploymentId}
        onDone={done}
        onContinue={handleContinueCreate}
      />
    );
  }

  function choicesField(
    label: Key,
    value: string,
    options: readonly string[],
    change: (v: string) => void,
    fieldName?: string,
    meta?: string,
  ) {
    return (
      <div className="omField">
        <div className="omFieldLabel">
          <span>
            {t(label)}
            {label === "fingerprint" && " (uTLS)"}
          </span>
          {meta && <span className="omFieldMeta">{meta}</span>}
        </div>
        <Select
          name={fieldName}
          value={value}
          onChange={(e) => change(e.target.value)}
        >
          {options.map((o) => (
            <option key={o} value={o}>
              {stackLabel(o, t)}
            </option>
          ))}
        </Select>
      </div>
    );
  }

  function inputField(
    key: keyof InboundConfig,
    attrs: ComponentProps<"input"> = {},
  ) {
    return (
      <div className="omField" key={key}>
        <div className="omFieldLabel">
          <span>{t(key)}</span>
        </div>
        <Input
          name={key}
          type="text"
          value={fields[key] ?? ""}
          onChange={(e) => update(key, e.target.value)}
          {...attrs}
        />
      </div>
    );
  }

  function textAreaField(key: "padding_scheme" | "extra_json") {
    return (
      <div className="omField" key={key}>
        <div className="omFieldLabel">
          <span>{t(key)}</span>
        </div>
        <textarea
          name={key}
          value={fields[key] ?? ""}
          onChange={(e) => update(key, e.target.value)}
        />
      </div>
    );
  }

  const installed = host?.kernels?.find((k) => k.kernel_type === cap?.type);
  const previewItem = preview?.items?.[0];
  const portConflict = preview?.errors?.find((e) => e.field === "port");
  const recommendedAction = preview?.recommended_action ?? "deploy";
  const primaryDeployMode =
    recommendedAction === "install_and_deploy"
      ? "install_and_deploy"
      : recommendedAction === "queue_offline"
        ? "queue"
        : "deploy";
  const primaryButtonLabel =
    recommendedAction === "install_and_deploy"
      ? t("wizard.installAndDeploy")
      : recommendedAction === "queue_offline"
        ? t("wizard.queueOffline")
        : t("wizard.createAndDeploy");

  const connectHostDisplay =
    previewItem?.connect_host || shareHost.trim() || host?.host || "—";
  const connectPortDisplay =
    previewItem?.connect_port || Number(sharePort) || Number(port) || 0;

  const transportProtoBadge = tr?.type === "udp" ? "UDP" : "TCP";
  const stackSummary = [
    p ? stackLabel(p, t) : "",
    tr ? stackLabel(tr.type, t) : "",
    sec && sec !== "none" ? stackLabel(sec, t) : "",
  ]
    .filter(Boolean)
    .join(" · ");

  const scopeBrief = previewItem?.access_scope
    ? previewItem.access_scope === "relay_only"
      ? t("wizard.scopeRelayOnly")
      : previewItem.access_scope === "disabled_host"
        ? t("wizard.scopeDisabledHost")
        : previewItem.access_scope === "no_users"
          ? t("wizard.scopeNoUsersShort")
          : t("wizard.scopeDirectShort", {
              count: previewItem.authorized_users ?? 0,
            })
    : "";

  const hostStatusMeta = !host
    ? ""
    : !host.enabled
      ? t("disabled")
      : host.online
        ? `● ${t("online")}`
        : `● ${t("offline")}`;

  const kernelStatusMeta = !cap
    ? ""
    : installed?.running
      ? `✓ ${t("running")}`
      : installed?.installed
        ? t("stopped")
        : host?.online
          ? `⚡ ${t("wizard.autoInstallOnDeploy", { kernel: cap.name })}`
          : `⚡ ${t("wizard.autoInstallOnOnline", { kernel: cap.name })}`;

  const credPillText = generating
    ? t("wizard.generating")
    : genFailed
      ? t("wizard.generationErrorShort")
      : `● ${t("wizard.credsReadyShort")}`;

  return (
    <form
      className="inboundWizard"
      onSubmit={submit}
      onInvalid={() => setActiveTab("adv")}
    >
      {/* Box-internal Underline Tabs (ZERO scrollbar!) */}
      <div className="omModalTabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === "proto"}
          onClick={() => setActiveTab("proto")}
        >
          {t("wizard.tabProtoParams")}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === "adv"}
          onClick={() => setActiveTab("adv")}
        >
          {t("wizard.tabCredsAdvanced")}
          <span className="omTabPill">{credPillText}</span>
        </button>
      </div>

      <fieldset className="inboundFields" disabled={save.isPending}>
        <div className="omModalBody">
          {/* TAB 1: 协议与核心参数 (strict 50% center spine, 420px <= 432px, ZERO scrollbar!) */}
          <div className="omTabPane" hidden={activeTab !== "proto"}>
            {/* Section 1: 所属主机 (50%) | 代理内核 (50%) — NO jumping yellow banner! */}
            <section className="wizardSection">
              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${fieldId}-host`}>{t("ownerHost")}</label>
                    {hostStatusMeta && (
                      <span
                        className={`omFieldMeta ${
                          !host?.enabled ? "" : host.online ? "isOk" : "isWarn"
                        }`}
                      >
                        {hostStatusMeta}
                      </span>
                    )}
                  </div>
                  <Select
                    id={`${fieldId}-host`}
                    required
                    disabled={Boolean(nodeId || item)}
                    value={targetNodeId ?? ""}
                    onChange={(e) => switchHost(Number(e.target.value))}
                  >
                    {nodes.map((n) => (
                      <option key={n.id} value={n.id}>
                        {n.name}
                        {n.host ? ` (${n.host})` : ""}
                      </option>
                    ))}
                  </Select>
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${fieldId}-kernel`}>
                      {t("wizard.kernel")}
                    </label>
                    {kernelStatusMeta && (
                      <span
                        className={`omFieldMeta ${
                          installed?.running
                            ? "isOk"
                            : installed?.installed
                              ? ""
                              : "isInfo"
                        }`}
                      >
                        {kernelStatusMeta}
                      </span>
                    )}
                  </div>
                  <Select
                    id={`${fieldId}-kernel`}
                    required
                    value={cap?.type ?? ""}
                    onChange={(e) => {
                      customize();
                      setKernel(e.target.value);
                    }}
                  >
                    {caps.map((k) => {
                      const rk = host?.kernels?.find(
                        (hk) => hk.kernel_type === k.type,
                      );
                      return (
                        <option key={k.type} value={k.type}>
                          {k.name}
                          {rk?.version ? ` (${rk.version})` : ""}
                        </option>
                      );
                    })}
                  </Select>
                </div>
              </div>
            </section>

            {/* Section 2: All 8 Presets visible in 4×2 grid (Create) or Protocol Stack (Edit) */}
            {!item ? (
              <section className="wizardSection wizardPresetSection">
                <div className="wizardSectionHead">
                  <h3>{t("wizard.scenarios")}</h3>
                  <span className="wizardStackTag">{stackSummary}</span>
                </div>
                <div className="omGrid4">
                  {presets.map((preset) => (
                    <button
                      key={preset.id}
                      type="button"
                      disabled={
                        !compatibleKernel(preset, cap?.type ?? "", caps)
                      }
                      aria-pressed={scenario?.id === preset.id}
                      className="wizardPresetTile"
                      onClick={() => applyPreset(preset)}
                    >
                      <span className="wizardPresetTop">
                        <strong>
                          {t(`wizard.preset.${preset.id}.tileTitle`, {
                            defaultValue: t(`wizard.preset.${preset.id}.short`),
                          })}
                        </strong>
                        {preset.id === "vision" && (
                          <span className="wizardPresetStar">★</span>
                        )}
                      </span>
                      <small>
                        {t(`wizard.preset.${preset.id}.tileSub`, {
                          defaultValue: t(
                            `wizard.preset.${preset.id}.description`,
                          ),
                        })}
                      </small>
                    </button>
                  ))}
                </div>
              </section>
            ) : (
              <section className="wizardSection">
                <div className="omGrid2">
                  {choicesField(
                    "protocol",
                    p,
                    cap?.protocols.map((pr) => pr.protocol) ?? [],
                    (v) => {
                      customize();
                      setProtocol(v);
                    },
                  )}
                  {choicesField(
                    "transport",
                    tr?.type ?? "",
                    proto?.transports.map((tItem) => tItem.type) ?? [],
                    (v) => {
                      customize();
                      update("transport", v);
                    },
                  )}
                </div>
              </section>
            )}

            {/* Section 3: Core Parameters — STRICT 50% | 50% Alignment! */}
            <section className="wizardSection">
              {/* Row 1: 节点名称 (50%) | 监听端口 (50%) */}
              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${fieldId}-name`}>{t("name")}</label>
                    {!manualName && scenario && (
                      <span className="omFieldMeta">
                        {t("wizard.autoNameHint")}
                      </span>
                    )}
                  </div>
                  <Input
                    id={`${fieldId}-name`}
                    required
                    name="name"
                    value={displayName}
                    onChange={(e) => {
                      setManualName(true);
                      setName(e.target.value);
                    }}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${fieldId}-port`}>{t("port")}</label>
                    {portConflict ? (
                      portConflict.suggested_port ? (
                        <button
                          type="button"
                          className="omFieldMetaBtn"
                          style={{ color: "var(--destructive)" }}
                          title={portConflict.message}
                          onClick={() =>
                            setPort(String(portConflict.suggested_port))
                          }
                        >
                          {t("wizard.useSuggestedPort", {
                            port: portConflict.suggested_port,
                          })}
                        </button>
                      ) : (
                        <span
                          className="omFieldMeta isDanger"
                          role="alert"
                          title={portConflict.message}
                        >
                          {portConflict.message}
                        </span>
                      )
                    ) : preview ? (
                      <span className="omFieldMeta isOk">
                        ✓ {t("wizard.portFreeShort")}
                      </span>
                    ) : null}
                  </div>
                  <div className="omInputGroup">
                    <input
                      id={`${fieldId}-port`}
                      required
                      name="port"
                      type="number"
                      min={1}
                      max={65535}
                      value={port}
                      onChange={(e) => setPort(e.target.value)}
                      aria-invalid={!!portConflict}
                    />
                    <span className="omInputAddonTag">
                      {transportProtoBadge}
                    </span>
                  </div>
                </div>
              </div>

              {/* Row 2: Reality / TLS / SS2022 — ALL occupy the EXACT same 50% | 50% slot! */}
              {sec === "reality" && (
                <div className="omGrid2">
                  <RealitySNIPicker
                    nodeId={targetNodeId}
                    isEdit={Boolean(item)}
                    serverNames={fields.reality_server_names ?? ""}
                    onChangeServerNames={changeServerNames}
                  />
                  {choicesField(
                    "fingerprint",
                    fields.fingerprint ?? "chrome",
                    ["chrome", "firefox", "safari", "random"],
                    (v) => update("fingerprint", v),
                    "fingerprint",
                    t("wizard.utlsHint"),
                  )}
                </div>
              )}

              {sec === "tls" && (
                <div className="omGrid2">
                  <CertificateSelect
                    key={targetNodeId}
                    compact
                    initial={item?.cert_id}
                    matchHost={
                      item ? undefined : shareHost.trim() || host?.host
                    }
                    required
                    onNavigate={onNavigate}
                    onServerName={item ? undefined : setCertificateName}
                    onCertChange={setCertId}
                  />
                  <div className="omField">
                    <div className="omFieldLabel">
                      <label htmlFor={`${fieldId}-sni`}>{t("sni")}</label>
                      <span className="omFieldMeta">
                        {t("wizard.sniFollowCert")}
                      </span>
                    </div>
                    <Input
                      id={`${fieldId}-sni`}
                      name="sni"
                      type="text"
                      value={fields.sni ?? certificateName}
                      onChange={(e) => update("sni", e.target.value)}
                      placeholder={certificateName || host?.host || ""}
                    />
                  </div>
                </div>
              )}

              {sec !== "reality" && sec !== "tls" && p === "shadowsocks" && (
                <div className="omGrid2">
                  {choicesField(
                    "ss_method",
                    method,
                    proto?.multi_user_methods ?? ssMethods,
                    (v) => {
                      update("ss_method", v);
                      update("server_password", "");
                      generate(v.startsWith("2022-") ? "ss" : "password", v);
                    },
                    "ss_method",
                  )}
                  <div className="omField">
                    <div className="omFieldLabel">
                      <span>{t("server_password")}</span>
                      <span className="omFieldMeta">
                        {t("wizard.autoGeneratedShort")}
                      </span>
                    </div>
                    <div className="omInputGroup">
                      <input
                        type={revealSecrets ? "text" : "password"}
                        readOnly
                        value={fields.server_password ?? ""}
                      />
                      <button
                        type="button"
                        className="omInputAddonBtn"
                        disabled={generating}
                        onClick={() =>
                          generate(
                            method.startsWith("2022-") ? "ss" : "password",
                            method,
                          )
                        }
                      >
                        <RefreshCw size={12} aria-hidden="true" />
                      </button>
                    </div>
                  </div>
                </div>
              )}

              {/* Compact 32px Connection Summary Strip */}
              <div className="wizardSummaryBar">
                <div className="wizardSummaryLeft">
                  <span>{t("wizard.clientConnect")}</span>
                  <code>
                    {connectHostDisplay.includes(":")
                      ? `[${connectHostDisplay}]`
                      : connectHostDisplay}
                    :{connectPortDisplay || "—"}
                  </code>
                  {scopeBrief && (
                    <>
                      <span>·</span>
                      <span className="wizardSummaryScope">{scopeBrief}</span>
                    </>
                  )}
                </div>
                <button
                  type="button"
                  className="omFieldMetaBtn"
                  onClick={() => {
                    setActiveTab("adv");
                    window.setTimeout(
                      () => shareHostInputRef.current?.focus(),
                      40,
                    );
                  }}
                >
                  {t("wizard.editShareOrCreds")} →
                </button>
              </div>
            </section>
          </div>

          {/* TAB 2: 凭据与高级设置 (Mounted in DOM so FormData collects all fields!) */}
          <div className="omTabPane" hidden={activeTab !== "adv"}>
            <section className="omSection" aria-busy={generating}>
              <div className="omSectionHead">
                <h3>{t("wizard.credentials")}</h3>
                <div className="row" style={{ gap: 6 }}>
                  <button
                    type="button"
                    className="omChip"
                    onClick={() => setRevealSecrets(!revealSecrets)}
                  >
                    {revealSecrets ? <EyeOff size={12} /> : <Eye size={12} />}
                    {t(
                      revealSecrets ? "wizard.hideSecret" : "wizard.showSecret",
                    )}
                  </button>
                  {sec === "reality" && (
                    <button
                      type="button"
                      className="omChip"
                      disabled={generating}
                      onClick={() => generate("reality")}
                    >
                      <RefreshCw size={12} aria-hidden="true" />
                      {t("genReality")}
                    </button>
                  )}
                </div>
              </div>

              <div className="omGrid2">
                {credentials
                  .filter((type) => type !== "reality")
                  .map((type) => {
                    const key =
                      type === "uuid" ? "default_uuid" : "server_password";
                    const id = `${fieldId}-${key}`;
                    const action = t(generationLabel[type]);
                    return (
                      <div className="omField" key={type}>
                        <div className="omFieldLabel">
                          <label htmlFor={id}>{t(key)}</label>
                        </div>
                        <div className="omInputGroup">
                          <input
                            id={id}
                            name={key}
                            type={revealSecrets ? "text" : "password"}
                            required={!item || p === "shadowsocks"}
                            readOnly={generating}
                            autoComplete="off"
                            spellCheck={false}
                            value={fields[key] ?? ""}
                            onChange={(e) => update(key, e.target.value)}
                          />
                          <button
                            type="button"
                            className="omInputAddonBtn"
                            disabled={generating}
                            title={action}
                            aria-label={action}
                            onClick={() => generate(type)}
                          >
                            <RefreshCw size={12} aria-hidden="true" />
                          </button>
                        </div>
                      </div>
                    );
                  })}

                {credentials.includes("reality") &&
                  inputField("reality_short_ids", { readOnly: generating })}
              </div>

              {credentials.includes("reality") && (
                <div className="omGrid2">
                  {inputField("reality_private_key", {
                    required: true,
                    readOnly: generating,
                    type: revealSecrets ? "text" : "password",
                    spellCheck: false,
                    onChange: (e) => {
                      update("reality_private_key", e.target.value);
                      update("reality_public_key", "");
                    },
                  })}
                  {inputField("reality_public_key", { readOnly: true })}
                </div>
              )}
            </section>

            <section className="omSection">
              <div className="omSectionHead">
                <h3>{t("wizard.listenShareSection")}</h3>
              </div>

              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${fieldId}-listen`}>{t("listen")}</label>
                  </div>
                  <Input
                    id={`${fieldId}-listen`}
                    name="listen"
                    className="font-mono"
                    value={listen}
                    onChange={(e) => setListen(e.target.value)}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${fieldId}-share-host`}>
                      {t("share_host")}
                    </label>
                  </div>
                  <Input
                    ref={shareHostInputRef}
                    id={`${fieldId}-share-host`}
                    name="share_host"
                    value={shareHost}
                    placeholder={host?.host || ""}
                    onChange={(e) => setShareHost(e.target.value)}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${fieldId}-share-port`}>
                      {t("share_port")}
                    </label>
                  </div>
                  <Input
                    id={`${fieldId}-share-port`}
                    name="share_port"
                    type="number"
                    min={1}
                    max={65535}
                    value={sharePort}
                    placeholder={port}
                    onChange={(e) => setSharePort(e.target.value)}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <span>{t("wizard.runtimeOptions")}</span>
                  </div>
                  <div className="wizardSwitchBox">
                    <label
                      htmlFor={`${fieldId}-sniff`}
                      className="wizardSwitchItem"
                    >
                      <Switch
                        id={`${fieldId}-sniff`}
                        name="sniff"
                        defaultChecked={initial.sniff}
                      />
                      <span>{t("sniff")}</span>
                    </label>
                    {item && (
                      <label
                        htmlFor={`${fieldId}-enabled`}
                        className="wizardSwitchItem"
                      >
                        <Switch
                          id={`${fieldId}-enabled`}
                          name="enabled"
                          defaultChecked={item.enabled}
                        />
                        <span>{t("enabled")}</span>
                      </label>
                    )}
                  </div>
                </div>
              </div>
            </section>

            <section className="omSection">
              <div className="omSectionHead">
                <h3>{t("wizard.protocolAdvancedSection")}</h3>
              </div>

              <div className="omGrid2">
                {!item &&
                  choicesField(
                    "protocol",
                    p,
                    cap?.protocols.map((pr) => pr.protocol) ?? [],
                    (v) => {
                      customize();
                      setProtocol(v);
                    },
                  )}
                {!item &&
                  choicesField(
                    "transport",
                    tr?.type ?? "",
                    proto?.transports.map((tItem) => tItem.type) ?? [],
                    (v) => {
                      customize();
                      update("transport", v);
                    },
                  )}
                {choicesField(
                  "securityLayer",
                  sec ?? "",
                  tr?.securities ?? [],
                  (v) => {
                    customize();
                    update("security", v);
                  },
                )}
                {p === "vless" &&
                  tr?.type === "tcp" &&
                  sec !== "none" &&
                  inputField("flow")}
                {tr?.type === "ws" && (
                  <>
                    {inputField("ws_path")}
                    {inputField("ws_host")}
                  </>
                )}
                {tr?.type === "grpc" && inputField("grpc_service_name")}
                {tr?.type === "xhttp" && (
                  <>
                    {inputField("xhttp_path")}
                    {inputField("xhttp_host")}
                    {inputField("xhttp_mode")}
                  </>
                )}
                {sec === "tls" && inputField("alpn")}
                {sec === "reality" &&
                  inputField("reality_dest", {
                    required: true,
                    placeholder: "addons.mozilla.org:443",
                    spellCheck: false,
                  })}
                {p === "tuic" &&
                  choicesField(
                    "tuic_congestion",
                    fields.tuic_congestion ?? "bbr",
                    ["bbr", "cubic", "new_reno"],
                    (v) => update("tuic_congestion", v),
                    "tuic_congestion",
                  )}
                {p === "hysteria2" && (
                  <>
                    {inputField("hy2_up_mbps", { type: "number", min: 0 })}
                    {inputField("hy2_down_mbps", { type: "number", min: 0 })}
                    {inputField("hy2_obfs_pass")}
                    {inputField("hy2_hop_ports", {
                      placeholder: "20000-20999",
                    })}
                    {inputField("hy2_hop_interval", {
                      type: "number",
                      min: 0,
                      max: 3600,
                      placeholder: "30",
                    })}
                  </>
                )}
              </div>

              {p === "anytls" && textAreaField("padding_scheme")}
              {textAreaField("extra_json")}
            </section>
          </div>
        </div>

        {currentPreview?.error && (
          <ErrorState
            error={currentPreview.error}
            retry={() => {
              setPreview(null);
              setPreviewRetry({ request: previewRequest });
            }}
          />
        )}
        {(validation ||
          !!preview?.errors?.filter((e) => e.field !== "port").length) && (
          <div className="wizardAlertStrip" role="alert">
            {validation ||
              preview?.errors
                ?.filter((e) => e.field !== "port")
                .map((e) => e.message)
                .join(" · ")}
          </div>
        )}
      </fieldset>

      <div className="formActions">
        {!item && (
          <label className="hostContinueCheck">
            <input
              type="checkbox"
              checked={continueAfterSave}
              onChange={(e) => setContinueAfterSave(e.target.checked)}
            />
            <span>{t("wizard.continueNextInbound")}</span>
          </label>
        )}
        <div className="wizardFooterBtns">
          {onCancel && (
            <Button type="button" onClick={onCancel} disabled={save.isPending}>
              {t("cancel")}
            </Button>
          )}
          {!item && (
            <Button
              type="submit"
              disabled={!targetNodeId || !sec || generating || save.isPending}
              onClick={() => {
                submitModeRef.current = "save_only";
              }}
            >
              {t("wizard.saveOnly")}
            </Button>
          )}
          <Button
            type="submit"
            className="primary"
            disabled={
              !targetNodeId ||
              !sec ||
              generating ||
              save.isPending ||
              (!item && !preview?.valid)
            }
            onClick={() => {
              submitModeRef.current = primaryDeployMode;
            }}
          >
            {item ? t("save") : primaryButtonLabel}
          </Button>
        </div>
      </div>
    </form>
  );
}

const knownConfigFields = new Set<keyof InboundConfig | string>([
  "protocol",
  "transport",
  "security",
  "ws_path",
  "ws_host",
  "grpc_service_name",
  "xhttp_path",
  "xhttp_host",
  "xhttp_mode",
  "sni",
  "alpn",
  "reality_dest",
  "reality_server_names",
  "reality_private_key",
  "reality_public_key",
  "reality_short_ids",
  "fingerprint",
  "flow",
  "ss_method",
  "server_password",
  "default_uuid",
  "hy2_up_mbps",
  "hy2_down_mbps",
  "hy2_obfs_pass",
  "hy2_hop_ports",
  "hy2_hop_interval",
  "tuic_congestion",
  "padding_scheme",
  "sniff",
  "extra_json",
]);
