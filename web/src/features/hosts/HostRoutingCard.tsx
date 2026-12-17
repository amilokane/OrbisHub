import { useMutation } from "@tanstack/react-query";
import {
  ChevronRight,
  ClipboardPaste,
  Eye,
  EyeOff,
  Globe,
  Layers,
  Plus,
  Route,
  ShieldCheck,
  Sparkles,
  Trash2,
} from "lucide-react";
import { type ComponentProps, useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { type Node, api } from "../../api";
import { SectionCard } from "../../components/common";
import { Badge, Button, Input, Label, Switch } from "../../components/ui";
import { UnlockSummaryLine } from "./HostUnlockProbeCard";
import {
  type ExtraUnlockDraft,
  type RoutingDraft,
  type ValidationErrors,
  extraUnlockToDraft,
  parseWireGuard,
} from "./routingModel";
import "./routing.css";

interface WarpRegisterResponse {
  wg_private_key: string;
  wg_peer_public_key: string;
  wg_endpoint: string;
  wg_local_addrs: string[];
  wg_reserved?: number[];
  wg_mtu?: number;
}

function WireGuardPaste({
  apply,
}: { apply: (fields: Partial<RoutingDraft>) => void }) {
  const { t } = useTranslation();
  const id = useId();
  const trigger = useRef<HTMLButtonElement>(null);
  const input = useRef<HTMLTextAreaElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [text, setText] = useState("");
  const [invalid, setInvalid] = useState(false);

  const registerWarp = useMutation({
    mutationFn: () => api<WarpRegisterResponse>("tools/warp/register", "POST"),
    onSuccess: (res) => {
      apply({
        wg_private_key: res.wg_private_key,
        wg_peer_public_key: res.wg_peer_public_key,
        wg_endpoint: res.wg_endpoint,
        wg_local_addrs: res.wg_local_addrs.join("\n"),
        wg_reserved: res.wg_reserved?.join(", ") ?? "",
        wg_mtu: res.wg_mtu ? String(res.wg_mtu) : "1280",
      });
      toast.success(t("routingCard.warpGenerated"));
    },
    onError: (e) => toast.error(e.message),
  });

  useEffect(() => {
    if (expanded) input.current?.focus();
  }, [expanded]);
  function openEditor() {
    setExpanded(true);
    input.current?.focus();
  }
  function fill(config: string) {
    const fields = parseWireGuard(config);
    if (!fields) {
      setInvalid(true);
      openEditor();
      return;
    }
    apply(fields);
    setText("");
    setInvalid(false);
    if (expanded) trigger.current?.focus();
    setExpanded(false);
    toast.success(t("routingCard.filled"));
  }
  return (
    <div className="routingPaste">
      <div className="routingPasteBar">
        <Button
          className="sm primary"
          disabled={registerWarp.isPending}
          onClick={() => registerWarp.mutate()}
        >
          <Sparkles size={14} aria-hidden="true" />
          {t(
            registerWarp.isPending
              ? "routingCard.warpGenerating"
              : "routingCard.warpGenerate",
          )}
        </Button>
        <button
          ref={trigger}
          className="routingPasteTrigger"
          type="button"
          aria-expanded={expanded}
          aria-controls={id}
          onClick={() => setExpanded(!expanded)}
        >
          <ChevronRight size={14} aria-hidden="true" />
          {t("routingCard.paste")}
        </button>
        <Button
          className="sm subtle"
          onClick={async (event) => {
            const button = event.currentTarget;
            try {
              const config = await navigator.clipboard.readText();
              if (button.isConnected && !button.matches(":disabled"))
                fill(config);
            } catch {
              if (button.isConnected && !button.matches(":disabled"))
                openEditor();
            }
          }}
        >
          <ClipboardPaste size={14} aria-hidden="true" />
          {t("hostDetail.routing.pasteClipboard")}
        </Button>
      </div>
      <div id={id} className="routingPasteBody" hidden={!expanded}>
        <textarea
          ref={input}
          aria-label={t("routingCard.paste")}
          spellCheck={false}
          autoCapitalize="none"
          rows={5}
          value={text}
          onChange={(e) => {
            setText(e.target.value);
            setInvalid(false);
          }}
        />
        {invalid && <p role="alert">{t("routingCard.invalidINI")}</p>}
        <Button
          className="sm"
          disabled={!text.trim()}
          onClick={() => fill(text)}
        >
          {t("routingCard.fill")}
        </Button>
      </div>
    </div>
  );
}

function SecretInput(props: ComponentProps<"input">) {
  const { t } = useTranslation();
  const [shown, setShown] = useState(false);
  const Icon = shown ? EyeOff : Eye;
  const description = t(shown ? "routingCard.hide" : "routingCard.show");
  return (
    <div className="routingSecret">
      <Input
        {...props}
        type={shown ? "text" : "password"}
        autoComplete="new-password"
      />
      <Button
        className="iconBtn ghost"
        aria-label={description}
        aria-pressed={shown}
        title={description}
        onClick={() => setShown(!shown)}
      >
        <Icon size={15} aria-hidden="true" />
      </Button>
    </div>
  );
}

type Protection =
  | "block_bt"
  | "block_private"
  | "block_cn_inbound"
  | "relay_whitelist_only";
type TextField = Exclude<
  keyof RoutingDraft,
  | Protection
  | "enabled"
  | "type"
  | "mode"
  | "rule_presets"
  | "ip_strategy"
  | "extra_unlocks"
>;

function RoutingDisclosure({
  id,
  label,
  populated,
  invalid,
  children,
}: {
  id: string;
  label: string;
  populated: boolean;
  invalid: boolean;
  children: React.ReactNode;
}) {
  const [expanded, setExpanded] = useState(populated);
  const open = expanded || invalid;
  useEffect(() => {
    if (populated || invalid) setExpanded(true);
  }, [populated, invalid]);
  return (
    <div className="routingDisclosure">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={`${id}-body`}
        aria-disabled={invalid}
        onClick={() => {
          if (!invalid) setExpanded(!open);
        }}
      >
        <ChevronRight size={15} aria-hidden="true" />
        {label}
      </button>
      <div id={`${id}-body`} hidden={!open}>
        {children}
      </div>
    </div>
  );
}

function extraRuleCount(item: ExtraUnlockDraft) {
  const customCount = item.custom_domains
    .split(/\n/)
    .map((v) => v.trim())
    .filter(Boolean).length;
  return item.rule_presets.length + customCount;
}

export function HostRoutingCard({
  node,
  values,
  dirty,
  attempted,
  errors,
  disabled,
  onChange,
}: {
  node: Node;
  values: RoutingDraft;
  dirty: boolean;
  attempted: boolean;
  errors: ValidationErrors;
  disabled: boolean;
  onChange: (patch: Partial<RoutingDraft>) => void;
}) {
  const { t } = useTranslation();
  const id = useId();
  const [expandedIds, setExpandedIds] = useState<string[]>([]);

  function toggleExpanded(itemId: string) {
    setExpandedIds((prev) =>
      prev.includes(itemId)
        ? prev.filter((v) => v !== itemId)
        : [...prev, itemId],
    );
  }

  function updateExtra(index: number, patch: Partial<ExtraUnlockDraft>) {
    const next = values.extra_unlocks.map((item, i) =>
      i === index ? { ...item, ...patch } : item,
    );
    onChange({ extra_unlocks: next });
  }

  function removeExtra(index: number) {
    const target = values.extra_unlocks[index];
    if (target) {
      setExpandedIds((prev) => prev.filter((v) => v !== target._id));
    }
    onChange({
      extra_unlocks: values.extra_unlocks.filter((_, i) => i !== index),
    });
  }

  function addExtra() {
    if (values.extra_unlocks.length >= 8) return;
    const item = extraUnlockToDraft({
      name: `Unlock ${values.extra_unlocks.length + 1}`,
      enabled: true,
      type: "wireguard",
      mode: "rules",
      rule_presets: ["streaming"],
    });
    setExpandedIds((prev) => [...prev, item._id]);
    onChange({
      extra_unlocks: [...values.extra_unlocks, item],
    });
  }

  function field(
    name: TextField,
    options: {
      secret?: boolean;
      multiline?: boolean;
      placeholder?: string;
      min?: number;
      max?: number;
    } = {},
  ) {
    const { secret, multiline, placeholder, min, max } = options;
    const error = attempted && errors[name];
    const inputId = `${id}-${name}`;
    const props = {
      id: inputId,
      name,
      value: values[name],
      placeholder,
      spellCheck: false,
      autoCapitalize: "none",
      "aria-invalid": !!error,
      "aria-describedby": error ? `${inputId}-error` : undefined,
      onChange: (
        e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>,
      ) => onChange({ [name]: e.target.value }),
    };
    const label = t(`routingCard.${name}`);
    const disclosure = name === "custom_dns" || name === "block_domains";
    const control = (
      <div className="routingField">
        <Label htmlFor={inputId} className={disclosure ? "sr-only" : undefined}>
          {label}
        </Label>
        {multiline ? (
          <textarea
            {...props}
            rows={name === "custom_domains" || name === "block_domains" ? 3 : 2}
          />
        ) : secret ? (
          <SecretInput {...props} />
        ) : (
          <Input
            {...props}
            type={min !== undefined ? "number" : "text"}
            min={min}
            max={max}
          />
        )}
        {error && (
          <p id={`${inputId}-error`} role="alert">
            {t(`routingCard.${error}`)}
          </p>
        )}
      </div>
    );
    if (!disclosure) return control;
    return (
      <RoutingDisclosure
        id={inputId}
        label={label}
        populated={!!values[name].trim()}
        invalid={!!errors[name]}
      >
        {control}
      </RoutingDisclosure>
    );
  }

  function choices<K extends "type" | "mode">(
    name: K,
    options: RoutingDraft[K][],
  ) {
    const labelId = `${id}-${name}`;
    return (
      <div className="routingField">
        <span className="routingLabel" id={labelId}>
          {t(`routingCard.${name}`)}
        </span>
        <fieldset className="segmented" aria-labelledby={labelId}>
          {options.map((value) => (
            <button
              type="button"
              key={value}
              aria-pressed={values[name] === value}
              onClick={() => {
                if (values[name] !== value) onChange({ [name]: value });
              }}
            >
              {t(`routingCard.${value}`)}
            </button>
          ))}
        </fieldset>
      </div>
    );
  }

  function protectionToggle(name: Protection, hint: string) {
    return (
      <Label className="routingToggle">
        <span className="routingToggleCopy">
          <strong id={`${id}-${name}`}>{t(`routingCard.${name}`)}</strong>
          <small id={`${id}-${name}-hint`}>{hint}</small>
        </span>
        <Switch
          role="switch"
          aria-labelledby={`${id}-${name}`}
          aria-describedby={`${id}-${name}-hint`}
          checked={values[name]}
          onChange={(e) => onChange({ [name]: e.target.checked })}
        />
      </Label>
    );
  }

  const ipStrategies = [
    ["", "ipDefault"],
    ["prefer_ipv4", "ipPreferV4"],
    ["prefer_ipv6", "ipPreferV6"],
    ["ipv4_only", "ipOnlyV4"],
    ["ipv6_only", "ipOnlyV6"],
  ] as const;

  return (
    <>
      <div className="routingTopGrid">
        <SectionCard
          compact
          headingId={`${id}-outbound-net`}
          icon={<Globe size={16} />}
          title={t("routingCard.outboundStrategy")}
          flush
        >
          <fieldset
            disabled={disabled}
            className="routingGroup"
            aria-labelledby={`${id}-outbound-net`}
          >
            <div className="routingField">
              <span className="routingLabel" id={`${id}-ip-strategy`}>
                {t("routingCard.ipStrategy")}
              </span>
              <fieldset
                className="segmented"
                aria-labelledby={`${id}-ip-strategy`}
              >
                {ipStrategies.map(([val, labelKey]) => (
                  <button
                    type="button"
                    key={val || "default"}
                    aria-pressed={values.ip_strategy === val}
                    onClick={() => onChange({ ip_strategy: val })}
                  >
                    {t(`routingCard.${labelKey}`)}
                  </button>
                ))}
              </fieldset>
            </div>
            {field("custom_dns", {
              multiline: true,
              placeholder: t("routingCard.customDnsPlaceholder"),
            })}
            {field("block_domains", {
              multiline: true,
              placeholder: t("routingCard.blockDomainsPlaceholder"),
            })}
          </fieldset>
        </SectionCard>

        <SectionCard
          compact
          headingId={`${id}-access`}
          icon={<ShieldCheck size={16} />}
          title={t("routingCard.accessControl")}
          flush
        >
          <fieldset
            disabled={disabled}
            className="routingGroup"
            aria-labelledby={`${id}-access`}
          >
            {protectionToggle("block_bt", t("hostDetail.routing.blockBtHint"))}
            {protectionToggle(
              "block_private",
              t("hostDetail.routing.blockPrivateHint"),
            )}
            {protectionToggle("block_cn_inbound", t("routingCard.blockCnHint"))}
            {protectionToggle(
              "relay_whitelist_only",
              t("routingCard.whitelistHint"),
            )}
            {(values.relay_whitelist_only ||
              values.allowed_source_cidrs.trim() ||
              errors.allowed_source_cidrs) &&
              field("allowed_source_cidrs", {
                multiline: true,
                placeholder: t("routingCard.sourcesPlaceholder"),
              })}
          </fieldset>
        </SectionCard>
      </div>

      <SectionCard
        compact
        headingId={`${id}-unlock`}
        icon={<Route size={16} />}
        title={
          <label
            htmlFor={`${id}-enabled`}
            title={t("hostDetail.routing.unlockHint")}
          >
            {t("routingCard.enabled")}
          </label>
        }
        description={values.enabled && t("hostDetail.routing.unlockHint")}
        actions={
          <Switch
            id={`${id}-enabled`}
            role="switch"
            disabled={disabled}
            checked={values.enabled}
            onChange={(e) => onChange({ enabled: e.target.checked })}
          />
        }
        flush
      >
        {values.enabled && (
          <fieldset
            className="routingEditor"
            disabled={disabled}
            aria-labelledby={`${id}-unlock`}
          >
            <UnlockSummaryLine
              node={node}
              draftType={values.type}
              draftEnabled={values.enabled}
              dirty={dirty}
            />
            {choices("type", ["socks5", "http", "wireguard"])}
            <section
              className="routingEditorBlock"
              aria-labelledby={`${id}-connection`}
            >
              <h3 id={`${id}-connection`}>
                {t("hostDetail.routing.connection")}
              </h3>
              {values.type === "wireguard" ? (
                <>
                  <WireGuardPaste apply={onChange} />
                  <div className="routingFields">
                    {field("wg_private_key", { secret: true })}
                    {field("wg_peer_public_key")}
                    {field("wg_endpoint", {
                      placeholder: t("routingCard.endpointPlaceholder"),
                    })}
                    {field("wg_local_addrs", {
                      multiline: true,
                      placeholder: t("routingCard.cidrPlaceholder"),
                    })}
                    {field("wg_reserved")}
                    {field("wg_mtu", {
                      min: 576,
                      max: 65535,
                      placeholder: t("routingCard.mtuPlaceholder"),
                    })}
                  </div>
                </>
              ) : (
                <div className="routingFields">
                  {field("server")}
                  {field("port", { min: 1, max: 65535 })}
                  {field("username")}
                  {field("password", { secret: true })}
                </div>
              )}
            </section>
            <div className="routingEditorBlock">
              {choices("mode", ["rules", "all"])}
              {values.mode === "rules" && (
                <>
                  <fieldset className="routingPresets">
                    <legend>{t("routingCard.presets")}</legend>
                    {(["ai", "streaming"] as const).map((preset) => (
                      <Label key={preset}>
                        <input
                          type="checkbox"
                          checked={values.rule_presets.includes(preset)}
                          onChange={(e) =>
                            onChange({
                              rule_presets: e.target.checked
                                ? [...values.rule_presets, preset]
                                : values.rule_presets.filter(
                                    (v) => v !== preset,
                                  ),
                            })
                          }
                        />
                        {t(`routingCard.${preset}`)}
                      </Label>
                    ))}
                  </fieldset>
                  {field("custom_domains", { multiline: true })}
                </>
              )}
            </div>
          </fieldset>
        )}
      </SectionCard>

      <SectionCard
        compact
        headingId={`${id}-extra-unlocks`}
        icon={<Layers size={16} />}
        title={
          <span title={t("routingCard.extraUnlocksHint")}>
            {t("routingCard.extraUnlocksTitle")}
          </span>
        }
        description={
          values.extra_unlocks.length > 0 && t("routingCard.extraUnlocksHint")
        }
        actions={
          <Button
            className="sm subtle"
            disabled={disabled || values.extra_unlocks.length >= 8}
            onClick={addExtra}
          >
            <Plus size={14} aria-hidden="true" />
            {t("routingCard.addExtraUnlock")}
          </Button>
        }
      >
        {values.extra_unlocks.length > 0 && (
          <fieldset
            className="extraUnlockList"
            disabled={disabled}
            aria-labelledby={`${id}-extra-unlocks`}
          >
            {values.extra_unlocks.map((item, idx) => {
              const isOpen = expandedIds.includes(item._id);
              const count = extraRuleCount(item);
              const displayName = item.name.trim() || `Unlock ${idx + 1}`;
              return (
                <div
                  key={item._id}
                  className={`extraUnlockItem${item.enabled ? "" : " isMuted"}`}
                >
                  <div className="extraUnlockSummaryRow">
                    <button
                      type="button"
                      className="extraUnlockToggle"
                      aria-expanded={isOpen}
                      aria-label={`${t(isOpen ? "routingCard.collapse" : "routingCard.expand")} ${displayName}`}
                      onClick={() => toggleExpanded(item._id)}
                    >
                      <ChevronRight
                        size={15}
                        className={isOpen ? "isExpanded" : undefined}
                        aria-hidden="true"
                      />
                      <strong className="extraUnlockTitle">
                        {displayName}
                      </strong>
                      <Badge>{t(`routingCard.${item.type}`)}</Badge>
                      <small className="extraUnlockRuleMeta">
                        {count > 0
                          ? t("routingCard.extraRuleCount", { count })
                          : t("routingCard.extraNoRules")}
                      </small>
                    </button>
                    <div className="extraUnlockRowActions">
                      <Switch
                        checked={item.enabled}
                        aria-label={displayName}
                        onChange={(e) =>
                          updateExtra(idx, { enabled: e.target.checked })
                        }
                      />
                      <Button
                        className="iconBtn ghost"
                        aria-label={t("delete")}
                        onClick={() => removeExtra(idx)}
                      >
                        <Trash2 size={14} aria-hidden="true" />
                      </Button>
                    </div>
                  </div>
                  {isOpen && (
                    <div className="extraUnlockBody">
                      <div className="extraUnlockNameRow">
                        <Input
                          className="extraUnlockNameInput"
                          value={item.name}
                          placeholder={`Unlock ${idx + 1}`}
                          onChange={(e) =>
                            updateExtra(idx, { name: e.target.value })
                          }
                        />
                        <fieldset className="segmented">
                          {(["socks5", "http", "wireguard"] as const).map(
                            (tp) => (
                              <button
                                key={tp}
                                type="button"
                                aria-pressed={item.type === tp}
                                onClick={() => updateExtra(idx, { type: tp })}
                              >
                                {t(`routingCard.${tp}`)}
                              </button>
                            ),
                          )}
                        </fieldset>
                      </div>
                      {item.type === "wireguard" ? (
                        <>
                          <WireGuardPaste
                            apply={(patch) =>
                              updateExtra(idx, {
                                wg_private_key:
                                  patch.wg_private_key ?? item.wg_private_key,
                                wg_peer_public_key:
                                  patch.wg_peer_public_key ??
                                  item.wg_peer_public_key,
                                wg_endpoint:
                                  patch.wg_endpoint ?? item.wg_endpoint,
                                wg_local_addrs:
                                  patch.wg_local_addrs ?? item.wg_local_addrs,
                                wg_reserved:
                                  patch.wg_reserved ?? item.wg_reserved,
                                wg_mtu: patch.wg_mtu ?? item.wg_mtu,
                              })
                            }
                          />
                          <div className="routingFields">
                            <div className="routingField">
                              <Label>{t("routingCard.wg_private_key")}</Label>
                              <SecretInput
                                value={item.wg_private_key}
                                onChange={(e) =>
                                  updateExtra(idx, {
                                    wg_private_key: e.target.value,
                                  })
                                }
                              />
                            </div>
                            <div className="routingField">
                              <Label>
                                {t("routingCard.wg_peer_public_key")}
                              </Label>
                              <Input
                                value={item.wg_peer_public_key}
                                onChange={(e) =>
                                  updateExtra(idx, {
                                    wg_peer_public_key: e.target.value,
                                  })
                                }
                              />
                            </div>
                            <div className="routingField">
                              <Label>{t("routingCard.wg_endpoint")}</Label>
                              <Input
                                value={item.wg_endpoint}
                                placeholder={t(
                                  "routingCard.endpointPlaceholder",
                                )}
                                onChange={(e) =>
                                  updateExtra(idx, {
                                    wg_endpoint: e.target.value,
                                  })
                                }
                              />
                            </div>
                            <div className="routingField">
                              <Label>{t("routingCard.wg_local_addrs")}</Label>
                              <textarea
                                rows={2}
                                value={item.wg_local_addrs}
                                placeholder={t("routingCard.cidrPlaceholder")}
                                onChange={(e) =>
                                  updateExtra(idx, {
                                    wg_local_addrs: e.target.value,
                                  })
                                }
                              />
                            </div>
                            <div className="routingField">
                              <Label>{t("routingCard.wg_reserved")}</Label>
                              <Input
                                value={item.wg_reserved}
                                onChange={(e) =>
                                  updateExtra(idx, {
                                    wg_reserved: e.target.value,
                                  })
                                }
                              />
                            </div>
                            <div className="routingField">
                              <Label>{t("routingCard.wg_mtu")}</Label>
                              <Input
                                type="number"
                                min={576}
                                max={65535}
                                value={item.wg_mtu}
                                placeholder={t("routingCard.mtuPlaceholder")}
                                onChange={(e) =>
                                  updateExtra(idx, { wg_mtu: e.target.value })
                                }
                              />
                            </div>
                          </div>
                        </>
                      ) : (
                        <div className="routingFields">
                          <div className="routingField">
                            <Label>{t("routingCard.server")}</Label>
                            <Input
                              value={item.server}
                              onChange={(e) =>
                                updateExtra(idx, { server: e.target.value })
                              }
                            />
                          </div>
                          <div className="routingField">
                            <Label>{t("routingCard.port")}</Label>
                            <Input
                              type="number"
                              min={1}
                              max={65535}
                              value={item.port}
                              onChange={(e) =>
                                updateExtra(idx, { port: e.target.value })
                              }
                            />
                          </div>
                          <div className="routingField">
                            <Label>{t("routingCard.username")}</Label>
                            <Input
                              value={item.username}
                              onChange={(e) =>
                                updateExtra(idx, { username: e.target.value })
                              }
                            />
                          </div>
                          <div className="routingField">
                            <Label>{t("routingCard.password")}</Label>
                            <SecretInput
                              value={item.password}
                              onChange={(e) =>
                                updateExtra(idx, { password: e.target.value })
                              }
                            />
                          </div>
                        </div>
                      )}
                      <fieldset className="routingPresets">
                        <legend>{t("routingCard.presets")}</legend>
                        {(["ai", "streaming"] as const).map((preset) => (
                          <Label key={preset}>
                            <input
                              type="checkbox"
                              checked={item.rule_presets.includes(preset)}
                              onChange={(e) =>
                                updateExtra(idx, {
                                  rule_presets: e.target.checked
                                    ? [...item.rule_presets, preset]
                                    : item.rule_presets.filter(
                                        (v) => v !== preset,
                                      ),
                                })
                              }
                            />
                            {t(`routingCard.${preset}`)}
                          </Label>
                        ))}
                      </fieldset>
                      <div className="routingField">
                        <Label>{t("routingCard.custom_domains")}</Label>
                        <textarea
                          rows={3}
                          value={item.custom_domains}
                          onChange={(e) =>
                            updateExtra(idx, { custom_domains: e.target.value })
                          }
                        />
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
          </fieldset>
        )}
      </SectionCard>
    </>
  );
}
