import { useMutation } from "@tanstack/react-query";
import { Check, ChevronDown, Info, RefreshCw } from "lucide-react";
import {
  type ComponentProps,
  type FormEvent,
  useCallback,
  useEffect,
  useId,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { type Node, api } from "../../api";
import { Button, Input, Label, Select, Switch } from "../../components/ui";
import type { Key } from "../../i18n";
import { CertificateSelect } from "../certificates/CertificateSelect";
import { RealitySNIPicker, primaryDomain } from "./RealitySNIPicker";
import { invalidateInbounds } from "./invalidateInbounds";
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
  const [defaults] = useState(() => {
    if (item || initial.protocol) return;
    const vision = presets.find((preset) => preset.id === "vision");
    if (!vision) return;
    const installed = host?.kernels?.find((k) => k.running || k.installed);
    const kernel = compatibleKernel(
      vision,
      preferred || installed?.kernel_type || "",
      caps,
    );
    if (kernel) return { preset: vision, kernel: kernel.type };
  });
  const [kernel, setKernel] = useState(
    item?.kernel_type ?? defaults?.kernel ?? preferred,
  );
  const cap = caps.find((k) => k.type === kernel) ?? caps[0];
  const [protocol, setProtocol] = useState(
    item?.protocol ?? initial.protocol ?? defaults?.preset.protocol ?? "",
  );
  const proto =
    cap?.protocols.find((p) => p.protocol === protocol) ?? cap?.protocols[0];
  const p = proto?.protocol ?? "";
  const [fields, setFields] = useState<Record<string, string>>(() =>
    defaults ? presetFields(defaults.preset) : draftFields(initial),
  );
  const tr =
    proto?.transports.find((tr) => tr.type === fields.transport) ??
    proto?.transports[0];
  const sec = tr?.securities.includes(fields.security)
    ? fields.security
    : tr?.securities[0];
  const method = fields.ss_method || ssMethods[0];
  const [name, setName] = useState(item?.name ?? "");
  const [manualName, setManualName] = useState(Boolean(item));
  const [port, setPort] = useState(String(item?.port ?? 443));
  const [listen, setListen] = useState(item?.listen ?? "0.0.0.0");
  const [certificateName, setCertificateName] = useState("");
  const [scenario, setScenario] = useState<Preset | null>(
    defaults?.preset ?? null,
  );
  const [more, setMore] = useState(false);
  const [advanced, setAdvanced] = useState(Boolean(item));
  const [validation, setValidation] = useState("");
  const [generation, setGeneration] = useState(() =>
    defaults ? presetCredentials(defaults.preset) : null,
  );
  const generating = generation !== null;
  useEffect(() => {
    if (!generation) return;
    let active = true;
    const { types, cipher } = generation;
    const timer = window.setTimeout(async () => {
      try {
        const parts = await Promise.all(
          types.map((type) => freshCredential(type, cipher)),
        );
        if (active) setFields((old) => Object.assign({}, old, ...parts));
      } catch {
        if (active) toast.error(t("wizard.generationError"));
      } finally {
        if (active) setGeneration(null);
      }
    }, 0);
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [generation, t]);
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
  // Use the latest destination even when a host probe finishes after an edit.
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
    const k = compatibleKernel(next, cap?.type ?? "", caps);
    if (!k) return;
    setKernel(k.type);
    setProtocol(next.protocol);
    setScenario(next);
    setValidation("");
    setPort(String(next.port));
    const config = presetFields(next);
    // Switching between Reality transports keeps this host's selected SNI.
    if (sec === "reality" && next.security === "reality") {
      Object.assign(config, {
        reality_server_names: fields.reality_server_names,
        reality_dest: fields.reality_dest,
      });
    }
    setFields(config);
    setGeneration(presetCredentials(next));
  }
  function customize() {
    if (!manualName) setName(displayName);
    setScenario(null);
    setValidation("");
  }
  function validate(message: string) {
    setValidation(message);
    setAdvanced(true);
  }
  const save = useMutation({
    mutationFn: (body: Partial<Inbound>) =>
      api<Inbound>(
        item ? `inbounds/${item.id}` : `nodes/${targetNodeId}/inbounds`,
        item ? "PUT" : "POST",
        body,
      ),
    onSuccess: () => {
      if (targetNodeId) invalidateInbounds(targetNodeId);
      done();
    },
    onError: (e) => {
      validate(t("management.changeError", { reason: e.message }));
    },
  });
  function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (generating || save.isPending) return;
    const data = new FormData(event.currentTarget);
    const val = (key: string) => String(data.get(key) ?? "").trim();
    if (!targetNodeId || !cap || !tr || !sec || !val("name"))
      return validate(t("invalid"));
    if (sec === "tls" && !val("cert_id"))
      return validate(t("wizard.chooseCert"));
    const config: Record<string, unknown> = {
      transport: tr.type,
      security: sec,
      sniff: data.has("sniff"),
    };
    // Keep extensions from an existing configuration when editing known fields.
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
            return validate(t("wizard.invalidExtra"));
          config[key] = extra;
        } catch {
          return validate(t("invalidJson"));
        }
      } else if (lists.has(key)) {
        config[key] = value
          .split(key === "padding_scheme" ? /\r?\n/ : /,/)
          .map((s) => s.trim())
          .filter(Boolean);
      } else
        config[key] =
          key.endsWith("_mbps") || key === "hy2_hop_interval"
            ? Number(value)
            : value;
    }
    setValidation("");
    save.mutate({
      updated_at: item?.updated_at,
      kernel_type: cap.type,
      protocol: p,
      name: val("name"),
      listen: val("listen") || "0.0.0.0",
      port: Number(port),
      share_host: val("share_host"),
      share_port: Number(val("share_port")),
      cert_id: Number(val("cert_id")) || null,
      enabled: data.has("enabled"),
      sort_order: item?.sort_order ?? 0,
      config_json: JSON.stringify(config),
    });
  }
  function choices(
    label: Key,
    value: string,
    options: readonly string[],
    change: (v: string) => void,
    name?: string,
  ) {
    return (
      <Label>
        {t(label)}
        {label === "fingerprint" && " (uTLS)"}
        <Select
          name={name}
          value={value}
          onChange={(e) => change(e.target.value)}
        >
          {options.map((o) => (
            <option key={o} value={o}>
              {stackLabel(o, t)}
            </option>
          ))}
        </Select>
      </Label>
    );
  }
  function field(
    key: keyof InboundConfig,
    attrs: ComponentProps<"input"> = {},
  ) {
    return (
      <Label key={key}>
        {t(key)}
        <Input
          name={key}
          type="text"
          value={fields[key] ?? ""}
          onChange={(e) => update(key, e.target.value)}
          {...attrs}
        />
      </Label>
    );
  }
  function textArea(key: "padding_scheme" | "extra_json") {
    return (
      <Label>
        {t(key)}
        <textarea
          name={key}
          value={fields[key] ?? ""}
          onChange={(e) => update(key, e.target.value)}
        />
      </Label>
    );
  }
  const installed = host?.kernels?.find((k) => k.kernel_type === cap?.type);
  return (
    <form
      className="inboundWizard"
      onSubmit={submit}
      onInvalid={() => setAdvanced(true)}
    >
      <fieldset className="inboundFields stack" disabled={save.isPending}>
        <div className="formGrid">
          <Label>
            {t("ownerHost")}
            <Select
              required
              disabled={Boolean(nodeId || item)}
              value={targetNodeId ?? ""}
              onChange={(e) => select(Number(e.target.value))}
            >
              {nodes.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.name}
                </option>
              ))}
            </Select>
          </Label>
          <Label>
            {t("wizard.kernel")}
            <Select
              required
              value={cap?.type ?? ""}
              onChange={(e) => {
                customize();
                setKernel(e.target.value);
              }}
            >
              {caps.map((k) => (
                <option key={k.type} value={k.type}>
                  {k.name}
                </option>
              ))}
            </Select>
          </Label>
        </div>
        {host && cap && !(installed?.installed || installed?.running) && (
          <div className="wizardNotice">
            <Info size={15} aria-hidden="true" />
            <span>{t("wizard.installNotice", { kernel: cap.name })}</span>
            <Link to={`/hosts/${host.id}?tab=kernels`} onClick={onNavigate}>
              {t("wizard.install")}
            </Link>
          </div>
        )}
        {!item && (
          <section className="presetSection">
            <div className="row spread">
              <h3>{t("wizard.scenarios")}</h3>
              <Button
                className="wizardTextButton"
                aria-expanded={more}
                onClick={() => setMore(!more)}
              >
                {t(more ? "wizard.less" : "wizard.more")}
                <ChevronDown
                  size={13}
                  aria-hidden="true"
                  className={more ? "wizardRotated" : ""}
                />
              </Button>
            </div>
            <div className="presetGrid">
              {presets.slice(0, more ? undefined : 4).map((preset) => (
                <Button
                  key={preset.id}
                  disabled={!compatibleKernel(preset, cap?.type ?? "", caps)}
                  aria-pressed={scenario?.id === preset.id}
                  className="presetTile"
                  onClick={() => applyPreset(preset)}
                >
                  <span className="presetTitle">
                    {t(`wizard.preset.${preset.id}.name`)}
                    {scenario?.id === preset.id ? (
                      <Check size={13} aria-hidden="true" />
                    ) : preset.id === "vision" ? (
                      <small>{t("wizard.recommended")}</small>
                    ) : null}
                  </span>
                  <small>{t(`wizard.preset.${preset.id}.description`)}</small>
                </Button>
              ))}
            </div>
          </section>
        )}
        <div className="formGrid wizardNameRow">
          <Label>
            {t("name")}
            <Input
              required
              name="name"
              value={displayName}
              onChange={(e) => {
                setManualName(true);
                setName(e.target.value);
              }}
            />
          </Label>
          <Label>
            {t("port")}
            <Input
              required
              name="port"
              type="number"
              min={1}
              max={65535}
              value={port}
              onChange={(e) => setPort(e.target.value)}
            />
          </Label>
        </div>
        {sec === "tls" && (
          <CertificateSelect
            key={targetNodeId}
            initial={item?.cert_id}
            matchHost={item ? undefined : host?.host}
            required
            onNavigate={onNavigate}
            onServerName={item ? undefined : setCertificateName}
          />
        )}
        {sec === "reality" && (
          <div className="formGrid wizardRealityRow">
            <RealitySNIPicker
              nodeId={targetNodeId}
              isEdit={Boolean(item)}
              serverNames={fields.reality_server_names ?? ""}
              onChangeServerNames={changeServerNames}
            />
            {choices(
              "fingerprint",
              fields.fingerprint ?? "chrome",
              ["chrome", "firefox", "safari", "random"],
              (v) => update("fingerprint", v),
              "fingerprint",
            )}
          </div>
        )}
        <section className="credentialSection" aria-busy={generating}>
          <div className="row spread">
            <h3>{t("wizard.credentials")}</h3>
            {generating && <output>{t("wizard.generating")}</output>}
            {sec === "reality" && (
              <Button
                className="wizardTextButton"
                disabled={generating}
                onClick={() => generate("reality")}
              >
                <RefreshCw size={13} aria-hidden="true" />
                {t("genReality")}
              </Button>
            )}
          </div>
          {credentials.map((type) => {
            if (type === "reality")
              return (
                <div className="formGrid wizardKeyGrid" key={type}>
                  {field("reality_private_key", {
                    required: true,
                    readOnly: generating,
                    spellCheck: false,
                    onChange: (e) => {
                      update("reality_private_key", e.target.value);
                      // The server derives the public key when it is omitted.
                      update("reality_public_key", "");
                    },
                  })}
                  {field("reality_public_key", { readOnly: true })}
                  {field("reality_short_ids", { readOnly: generating })}
                </div>
              );
            const key = type === "uuid" ? "default_uuid" : "server_password";
            const id = `${fieldId}-${key}`;
            const action = t(generationLabel[type]);
            return (
              <div className="wizardInputField" key={type}>
                <Label htmlFor={id}>{t(key)}</Label>
                <div className="wizardInputGroup">
                  <Input
                    id={id}
                    name={key}
                    required={!item || p === "shadowsocks"}
                    readOnly={generating}
                    autoComplete="off"
                    spellCheck={false}
                    value={fields[key] ?? ""}
                    onChange={(e) => update(key, e.target.value)}
                  />
                  <Button
                    className="ghost iconBtn"
                    disabled={generating}
                    title={action}
                    aria-label={action}
                    onClick={() => generate(type)}
                  >
                    <RefreshCw size={14} aria-hidden="true" />
                  </Button>
                </div>
              </div>
            );
          })}
        </section>
        <section className="wizardAdvanced">
          <Button
            className="wizardDisclosure"
            aria-expanded={advanced}
            onClick={() => setAdvanced(!advanced)}
          >
            <span>{t("wizard.advanced")}</span>
            <ChevronDown
              size={15}
              aria-hidden="true"
              className={advanced ? "wizardRotated" : ""}
            />
          </Button>
          <div className="wizardAdvancedBody" hidden={!advanced}>
            <div className="formGrid">
              {choices(
                "protocol",
                p,
                cap?.protocols.map((p) => p.protocol) ?? [],
                (v) => {
                  customize();
                  setProtocol(v);
                },
              )}
              {choices(
                "transport",
                tr?.type ?? "",
                proto?.transports.map((tr) => tr.type) ?? [],
                (v) => {
                  customize();
                  update("transport", v);
                },
              )}
              {choices(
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
                field("flow")}
              <Label>
                {t("listen")}
                <Input
                  name="listen"
                  value={listen}
                  onChange={(e) => setListen(e.target.value)}
                />
              </Label>
              <Label>
                {t("share_host")}
                <Input name="share_host" defaultValue={item?.share_host} />
              </Label>
              <Label>
                {t("share_port")}
                <Input
                  name="share_port"
                  type="number"
                  min={1}
                  max={65535}
                  defaultValue={item?.share_port || ""}
                />
              </Label>
              {tr?.type === "ws" && (
                <>
                  {field("ws_path")}
                  {field("ws_host")}
                </>
              )}
              {tr?.type === "grpc" && field("grpc_service_name")}
              {tr?.type === "xhttp" && (
                <>
                  {field("xhttp_path")}
                  {field("xhttp_host")}
                  {field("xhttp_mode")}
                </>
              )}
              {sec === "tls" && (
                <>
                  {field("sni", { value: fields.sni ?? certificateName })}
                  {field("alpn")}
                </>
              )}
              {sec === "reality" &&
                field("reality_dest", {
                  required: true,
                  placeholder: "addons.mozilla.org:443",
                  spellCheck: false,
                })}
              {p === "tuic" &&
                choices(
                  "tuic_congestion",
                  fields.tuic_congestion ?? "bbr",
                  ["bbr", "cubic", "new_reno"],
                  (v) => update("tuic_congestion", v),
                  "tuic_congestion",
                )}
              {p === "hysteria2" && (
                <>
                  {field("hy2_up_mbps", { type: "number", min: 0 })}
                  {field("hy2_down_mbps", { type: "number", min: 0 })}
                  {field("hy2_obfs_pass")}
                  {field("hy2_hop_ports", { placeholder: "20000-20999" })}
                  {field("hy2_hop_interval", {
                    type: "number",
                    min: 0,
                    max: 3600,
                    placeholder: "30",
                  })}
                </>
              )}
              {p === "shadowsocks" &&
                choices(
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
              <Label>
                {t("enabled")}
                <Switch name="enabled" defaultChecked={item?.enabled ?? true} />
              </Label>
              <Label>
                {t("sniff")}
                <Switch name="sniff" defaultChecked={initial.sniff} />
              </Label>
            </div>
            {p === "anytls" && textArea("padding_scheme")}
            {textArea("extra_json")}
          </div>
        </section>
      </fieldset>
      {validation && (
        <p className="danger" role="alert">
          {validation}
        </p>
      )}
      <div className="formActions">
        <output className="wizardSummary">
          <span>
            {listen.includes(":")
              ? `[${listen.trim()}]`
              : listen.trim() || "0.0.0.0"}
            :{port || "—"}
          </span>
          {tr && ` · ${stackLabel(tr.type, t)}`}
          {sec && sec !== "none" && ` + ${stackLabel(sec, t)}`}
        </output>
        {onCancel && (
          <Button type="button" onClick={onCancel} disabled={save.isPending}>
            {t("cancel")}
          </Button>
        )}
        <Button
          type="submit"
          className="primary"
          disabled={!targetNodeId || !sec || generating || save.isPending}
        >
          {t(item ? "save" : "newInbound")}
        </Button>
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
