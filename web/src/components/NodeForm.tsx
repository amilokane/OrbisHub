import { zodResolver } from "@hookform/resolvers/zod";
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { z } from "zod";
import {
  ApiError,
  type HostTemplate,
  type InboundBlueprint,
  type Node,
  type NodeInitializationSpec,
  type NodePreviewResponse,
  api,
  bytes,
  createIdempotencyKey,
  useResource,
} from "../api";
import { HostMuteFields, useHostMute } from "../features/hosts/HostMuteModal";
import { Button, Dialog, Input, Select, Switch } from "./ui";
import "../features/hosts/access.css";

const roles = ["direct", "relay", "residential"] as const;
const modes = ["direct", "byo_relay", "managed_relay_only"] as const;

const gb = 1024 ** 3;
const tb = 1024 ** 4;
const maxSafeLimitGb = Math.floor(Number.MAX_SAFE_INTEGER / gb);

export type NodeFormAction = "save" | "continue" | "deploy";

const quotaPresets = [
  { val: 0, unit: "GiB" as const, key: "unlimited" as const },
  { val: 500, unit: "GiB" as const, label: "500 GiB" },
  { val: 1, unit: "TiB" as const, label: "1 TiB" },
  { val: 2, unit: "TiB" as const, label: "2 TiB" },
];

const multiplierPresets = [0.5, 1, 1.5, 2] as const;

function normalizeTagsList(tags: string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of tags) {
    const t = raw.trim();
    if (!t || seen.has(t)) continue;
    seen.add(t);
    out.push(t);
  }
  return out;
}

function splitTagInput(raw: string): string[] {
  return normalizeTagsList(raw.split(/[,，]/));
}

function extractHostCandidate(raw: string): string {
  const s = raw.trim();
  if (!s) return "";
  try {
    if (s.includes("://")) {
      const u = new URL(s);
      return u.hostname.replace(/^\[|\]$/g, "").toLowerCase();
    }
  } catch {
    // fall through
  }
  const noPath = s.split(/[/?#]/)[0] ?? "";
  const noUser = noPath.includes("@")
    ? (noPath.split("@").pop() ?? "")
    : noPath;
  const bracketed = /^\[([^\]]+)\](?::\d+)?$/.exec(noUser);
  if (bracketed) return bracketed[1].toLowerCase();
  const hostPort = /^([^:]+):(\d+)$/.exec(noUser);
  if (hostPort) return hostPort[1].toLowerCase();
  return "";
}

function isClientConnectHostValid(raw: string): boolean {
  const s = raw.trim();
  if (!s) return true;
  if (s.length > 255 || s.includes("://") || /[/?#@\\\s]/.test(s)) return false;
  let inner = s;
  if (s.startsWith("[") || s.endsWith("]")) {
    if (!s.startsWith("[") || !s.endsWith("]")) return false;
    inner = s.slice(1, -1);
    if (!inner.includes(":") || /[[\]]/.test(inner)) return false;
  }
  if (inner === "0.0.0.0" || inner === "::" || inner === "0:0:0:0:0:0:0:0") {
    return false;
  }
  if (inner.includes(":")) {
    return /^[0-9a-fA-F:.]+$/.test(inner) && !inner.includes("%");
  }
  if (/^\d+(\.\d+)*$/.test(inner)) {
    const parts = inner.split(".");
    if (parts.length !== 4) return false;
    return parts.every((p) => {
      if (!/^\d{1,3}$/.test(p)) return false;
      const num = Number(p);
      return num >= 0 && num <= 255;
    });
  }
  const clean = inner.toLowerCase().replace(/\.$/, "");
  if (clean === "localhost") return true;
  if (!clean.includes(".")) return false;
  return clean
    .split(".")
    .every(
      (label) =>
        label.length > 0 &&
        label.length <= 63 &&
        /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$/.test(label),
    );
}

const bandwidth = z
  .string()
  .refine((v) => v === "" || (Number.isFinite(Number(v)) && Number(v) > 0));

function makeSchema(isCreate: boolean, originalHost: string) {
  return z.object({
    provider: z.string().trim(),
    country: z.string().trim(),
    city: z.string().trim(),
    datacenter: z.string().trim(),
    plan: z.string().trim(),
    upload_mbps: bandwidth,
    download_mbps: bandwidth,
    name: z.string().trim().min(1),
    host: z
      .string()
      .trim()
      .refine(
        (v) => (!isCreate && v === originalHost) || isClientConnectHostValid(v),
        { message: "invalid_host" },
      ),
    node_role: z.enum(roles),
    access_mode: z.enum(modes),
    monitor_only: z.boolean(),
    tags: z.string(),
    limit: z.number().finite().nonnegative().max(maxSafeLimitGb),
    multiplier: isCreate
      ? z.number().finite().positive()
      : z.number().finite().nonnegative(),
    reset_day: z.number().int().min(0).max(31),
    expire_at: z.string(),
    remark: z.string(),
    enabled: z.boolean(),
  });
}

function localDate(s?: string | null) {
  if (!s) return "";
  const d = new Date(s);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 10);
}

function addDaysToDate(current: string, days: number) {
  const today = new Date();
  today.setHours(0, 0, 0, 0);
  const draft = current ? new Date(`${current}T00:00:00`) : today;
  const base = new Date(Math.max(today.getTime(), draft.getTime()));
  if (days === 365) {
    const month = base.getMonth();
    base.setFullYear(base.getFullYear() + 1);
    if (base.getMonth() !== month) base.setDate(0);
  } else {
    base.setDate(base.getDate() + days);
  }
  return new Date(base.getTime() - base.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 10);
}

interface HostImpact {
  users: string[];
  inbounds: string[];
  relays: string[];
  inherited: number;
  independent: number;
}

type HostModalTab = "basic" | "quota" | "profile";

export function NodeForm({
  node: n,
  done,
  onCancel,
}: {
  node?: Node;
  onCancel: () => void;
  done: (n: Node, action?: NodeFormAction) => Promise<void>;
}) {
  const { t, i18n } = useTranslation();
  const formId = useId();
  const isCreate = !n;
  const mute = useHostMute(n);
  const hosts = useResource<Node[]>("nodes");
  const templates = useResource<HostTemplate[]>("host-templates", {
    enabled: isCreate,
  });
  const blueprints = useResource<InboundBlueprint[]>("blueprints", {
    enabled: isCreate,
  });

  const [activeTab, setActiveTab] = useState<HostModalTab>("basic");
  const [limitUnit, setLimitUnit] = useState<"GiB" | "TiB">("GiB");
  const [tagDraft, setTagDraft] = useState("");
  const [continueAfterSave, setContinueAfterSave] = useState(false);
  const [submitAction, setSubmitAction] = useState<NodeFormAction>("deploy");
  const [accessManuallyEdited, setAccessManuallyEdited] = useState(false);

  // Compact inline template / existing host import source
  const [importValue, setImportValue] = useState<string>("");
  const appliedSourceRef = useRef<string>("");

  const parsedSource = useMemo(() => {
    if (!importValue) return { type: "" as const, id: 0 };
    const [kind, rawId] = importValue.split(":");
    const id = Number(rawId) || 0;
    if ((kind === "template" || kind === "node") && id > 0) {
      return { type: kind, id };
    }
    return { type: "" as const, id: 0 };
  }, [importValue]);

  // Initialization config (4 flat tiles on Tab 1)
  const [initChoice, setInitChoice] = useState<
    "agent_only" | "singbox" | "dual" | "blueprint"
  >("agent_only");
  const [initBlueprintID, setInitBlueprintID] =
    useState<string>("reality_only");

  // Live preview state (duplicates, matched policies, template/clone preview)
  const [previewResult, setPreview] = useState<{
    source: string;
    result: NodePreviewResponse;
  } | null>(null);
  const preview =
    previewResult?.source === importValue ? previewResult.result : null;
  const [previewNonce, setPreviewNonce] = useState(0);

  const [review, setReview] = useState<{ impact: HostImpact; body: string }>();
  const [initialDate] = useState(() => localDate(n?.expire_at));
  const idemRef = useRef<{ body: string; key: string }>({
    body: "",
    key: createIdempotencyKey(),
  });
  const submitActionRef = useRef<NodeFormAction>("deploy");

  const originalHost = n?.host ?? "";
  const formSchema = useMemo(
    () => makeSchema(isCreate, originalHost),
    [isCreate, originalHost],
  );
  type FormValues = z.infer<typeof formSchema>;

  const effectiveEditMultiplier =
    n && n.traffic_multiplier > 0 ? n.traffic_multiplier : 1;

  const {
    register,
    handleSubmit,
    watch,
    setValue,
    reset,
    setFocus,
    formState: { errors, isSubmitting, dirtyFields, isDirty },
  } = useForm<FormValues>({
    resolver: zodResolver(formSchema),
    defaultValues: {
      name: n?.name ?? "",
      provider: n?.provider ?? "",
      country: n?.country ?? "",
      city: n?.city ?? "",
      datacenter: n?.datacenter ?? "",
      plan: n?.plan ?? "",
      upload_mbps: n?.upload_mbps ? String(n.upload_mbps) : "",
      download_mbps: n?.download_mbps ? String(n.download_mbps) : "",
      host: n?.host ?? "",
      node_role: n?.node_role || "direct",
      access_mode: n?.access_mode || "direct",
      monitor_only: n?.monitor_only ?? false,
      tags: n?.tags?.join(", ") ?? "",
      limit: (n?.traffic_limit ?? 0) / gb,
      multiplier: isCreate ? 1 : effectiveEditMultiplier,
      reset_day: n?.reset_day ?? 1,
      expire_at: initialDate,
      remark: n?.remark ?? "",
      enabled: n?.enabled ?? true,
    },
  });

  useEffect(() => {
    if (isCreate) {
      setFocus("name");
    }
  }, [isCreate, setFocus]);

  const nameVal = watch("name");
  const hostVal = watch("host");
  const role = watch("node_role");
  const mode = watch("access_mode");
  const monitorOnly = watch("monitor_only");
  const tagsRaw = watch("tags");
  const enabledVal = watch("enabled");
  const limitVal = watch("limit");
  const multiplierVal = watch("multiplier");
  const expireAtVal = watch("expire_at");
  const providerVal = watch("provider");
  const countryVal = watch("country");

  const tagList = useMemo(() => splitTagInput(tagsRaw || ""), [tagsRaw]);

  const existingTags = useMemo(() => {
    const set = new Set<string>();
    for (const h of hosts.data ?? []) {
      for (const tag of h.tags ?? []) {
        const trimmed = tag.trim();
        if (trimmed) set.add(trimmed);
      }
    }
    return Array.from(set).sort();
  }, [hosts.data]);

  const providerSuggestions = useMemo(
    () => [
      ...new Set((hosts.data ?? []).map((h) => h.provider).filter(Boolean)),
    ],
    [hosts.data],
  );
  const datacenterSuggestions = useMemo(
    () => [
      ...new Set((hosts.data ?? []).map((h) => h.datacenter).filter(Boolean)),
    ],
    [hosts.data],
  );

  const extractedHost = useMemo(() => {
    if (!hostVal || isClientConnectHostValid(hostVal)) return "";
    return extractHostCandidate(hostVal);
  }, [hostVal]);

  // Debounced live preview in create mode
  useEffect(() => {
    if (!isCreate || previewNonce < 0) return;
    let active = true;
    const timer = window.setTimeout(async () => {
      const wantSource = parsedSource.id > 0 && parsedSource.type !== "";
      if (
        !nameVal.trim() &&
        !hostVal.trim() &&
        tagList.length === 0 &&
        !wantSource &&
        role !== "relay"
      ) {
        setPreview(null);
        return;
      }
      try {
        const res = await api<NodePreviewResponse>("nodes/preview", "POST", {
          name: nameVal.trim(),
          host: hostVal.trim(),
          tags: tagList,
          node_role: role,
          access_mode: mode,
          monitor_only: monitorOnly,
          source_type: wantSource ? parsedSource.type : "",
          source_id: wantSource ? parsedSource.id : 0,
        });
        if (active) setPreview({ source: importValue, result: res });
      } catch {
        // Preview is best-effort assistance
      }
    }, 260);
    return () => {
      active = false;
      window.clearTimeout(timer);
    };
  }, [
    isCreate,
    importValue,
    nameVal,
    hostVal,
    tagList,
    role,
    mode,
    monitorOnly,
    parsedSource.type,
    parsedSource.id,
    previewNonce,
  ]);

  // Auto-apply suggested profile once when selecting a template/clone source
  useEffect(() => {
    if (!importValue || !preview?.suggested_profile) return;
    if (appliedSourceRef.current === importValue) return;
    appliedSourceRef.current = importValue;
    const p = preview.suggested_profile;
    if (p.node_role && roles.includes(p.node_role as (typeof roles)[number])) {
      setValue("node_role", p.node_role as (typeof roles)[number], {
        shouldDirty: true,
      });
    }
    if (
      p.access_mode &&
      modes.includes(p.access_mode as (typeof modes)[number])
    ) {
      setValue("access_mode", p.access_mode as (typeof modes)[number], {
        shouldDirty: true,
      });
      setAccessManuallyEdited(true);
    }
    if (typeof p.monitor_only === "boolean") {
      setValue("monitor_only", p.monitor_only, { shouldDirty: true });
    }
    if (p.tags?.length) {
      setValue("tags", normalizeTagsList(p.tags).join(", "), {
        shouldDirty: true,
      });
    }
    if (p.traffic_limit && p.traffic_limit > 0) {
      setLimitUnit("GiB");
      setValue("limit", Math.round((p.traffic_limit / gb) * 100) / 100, {
        shouldDirty: true,
      });
    }
    if (p.traffic_multiplier && p.traffic_multiplier > 0) {
      setValue("multiplier", p.traffic_multiplier, { shouldDirty: true });
    }
    if (typeof p.reset_day === "number") {
      setValue("reset_day", p.reset_day, { shouldDirty: true });
    }
    if (p.provider) setValue("provider", p.provider, { shouldDirty: true });
    if (p.country) setValue("country", p.country, { shouldDirty: true });
    if (p.city) setValue("city", p.city, { shouldDirty: true });
    if (p.datacenter)
      setValue("datacenter", p.datacenter, { shouldDirty: true });
    if (p.plan) setValue("plan", p.plan, { shouldDirty: true });
    if (p.upload_mbps)
      setValue("upload_mbps", String(p.upload_mbps), { shouldDirty: true });
    if (p.download_mbps)
      setValue("download_mbps", String(p.download_mbps), { shouldDirty: true });
  }, [importValue, preview, setValue]);

  function selectPurpose(next: "direct" | "relay" | "residential" | "monitor") {
    setReview(undefined);
    if (next === "monitor") {
      setValue("monitor_only", true, { shouldDirty: true });
      setInitChoice("agent_only");
      return;
    }
    setValue("monitor_only", false, { shouldDirty: true });
    setValue("node_role", next, { shouldDirty: true });
    if (!accessManuallyEdited) {
      setValue(
        "access_mode",
        next === "residential" ? "managed_relay_only" : "direct",
        { shouldDirty: true },
      );
    }
  }

  function addTagsFromText(raw: string) {
    const next = normalizeTagsList([...tagList, ...splitTagInput(raw)]);
    setValue("tags", next.join(", "), { shouldDirty: true });
    setTagDraft("");
  }

  function removeTag(target: string) {
    const next = tagList.filter((item) => item !== target);
    setValue("tags", next.join(", "), { shouldDirty: true });
  }

  function toggleQuickTag(tag: string) {
    if (tagList.includes(tag)) {
      removeTag(tag);
    } else {
      addTagsFromText(tag);
    }
  }

  function buildInitializationSpec(): NodeInitializationSpec | undefined {
    if (!isCreate || monitorOnly) return undefined;
    if (parsedSource.id > 0 && parsedSource.type) {
      return {
        mode: parsedSource.type === "template" ? "template" : "clone",
        template_id:
          parsedSource.type === "template" ? parsedSource.id : undefined,
        source_node_id:
          parsedSource.type === "node" ? parsedSource.id : undefined,
        source_revision: preview?.source_revision,
        auto_start: true,
      };
    }
    if (initChoice === "agent_only") {
      return { mode: "agent_only", auto_start: false };
    }
    if (initChoice === "singbox") {
      return { mode: "kernels", kernels: ["singbox"], auto_start: true };
    }
    if (initChoice === "dual") {
      return {
        mode: "kernels",
        kernels: ["singbox", "xray"],
        auto_start: true,
      };
    }
    if (initChoice === "blueprint") {
      return {
        mode: "blueprint",
        blueprint_id: initBlueprintID,
        auto_start: true,
      };
    }
    return undefined;
  }

  const impact = review?.impact;
  const probe = n?.unlock_probe;
  const location =
    probe?.via === "direct" ? probe.ipv4 || probe.ipv6 : undefined;

  const quotaTabPill = useMemo(() => {
    const m =
      Number.isFinite(multiplierVal) && multiplierVal > 0 ? multiplierVal : 1;
    const limitPart =
      !limitVal || limitVal <= 0
        ? t("unlimited")
        : `${limitVal} ${isCreate ? limitUnit : "GiB"}`;
    return `${limitPart} · ${m}×`;
  }, [limitVal, limitUnit, multiplierVal, isCreate, t]);

  const profileTabPill = useMemo(() => {
    const label = providerVal.trim() || countryVal.trim();
    return label || t("hostForm.optional");
  }, [providerVal, countryVal, t]);

  const initDescription = useMemo(() => {
    if (monitorOnly) return t("hostForm.initMonitorSkip");
    if (parsedSource.id > 0) {
      return parsedSource.type === "template"
        ? t("hostForm.initTemplateDesc")
        : t("hostForm.initCloneDesc");
    }
    if (initChoice === "singbox") return t("hostForm.initSingboxDesc");
    if (initChoice === "dual") return t("hostForm.initDualDesc");
    if (initChoice === "blueprint") return t("hostForm.initBlueprintDesc");
    return t("hostForm.initAgentOnlyDesc");
  }, [monitorOnly, parsedSource.id, parsedSource.type, initChoice, t]);

  function onInvalid(errs: Record<string, unknown>) {
    if ("name" in errs || "host" in errs) {
      setActiveTab("basic");
      return;
    }
    if (
      "limit" in errs ||
      "multiplier" in errs ||
      "reset_day" in errs ||
      "expire_at" in errs
    ) {
      setActiveTab("quota");
      return;
    }
    if (
      "provider" in errs ||
      "country" in errs ||
      "city" in errs ||
      "datacenter" in errs ||
      "plan" in errs ||
      "upload_mbps" in errs ||
      "download_mbps" in errs ||
      "remark" in errs
    ) {
      setActiveTab("profile");
    }
  }

  const onSubmit = handleSubmit(
    async ({ limit, multiplier, tags, expire_at, ...rest }) => {
      try {
        let expireAt = n?.expire_at ?? null;
        if (expire_at !== initialDate) {
          if (!expire_at) {
            expireAt = null;
          } else {
            const [year, month, dayNum] = expire_at.split("-").map(Number);
            const parsed =
              Number.isInteger(year) &&
              Number.isInteger(month) &&
              Number.isInteger(dayNum)
                ? new Date(year, month - 1, dayNum, 23, 59, 59)
                : null;
            if (!parsed || Number.isNaN(parsed.getTime())) {
              toast.error(t("invalid"));
              return;
            }
            expireAt = parsed.toISOString();
          }
        }
        const limitBytes = Math.round(
          limit * (isCreate && limitUnit === "TiB" ? tb : gb),
        );
        if (!Number.isSafeInteger(limitBytes) || limitBytes < 0) {
          toast.error(t("invalid"));
          return;
        }
        const mergedTags = normalizeTagsList([
          ...splitTagInput(tags),
          ...splitTagInput(tagDraft),
        ]);
        const values = {
          ...rest,
          upload_mbps: rest.upload_mbps ? Number(rest.upload_mbps) : 0,
          download_mbps: rest.download_mbps ? Number(rest.download_mbps) : 0,
          tags: mergedTags,
          limit: limitBytes,
          multiplier,
          expire_at: expireAt,
        };
        const payload: Record<string, unknown> = {};
        for (const [key, value] of Object.entries(values)) {
          if (n && !dirtyFields[key as keyof typeof values]) continue;
          const field =
            key === "limit" || key === "multiplier" ? `traffic_${key}` : key;
          payload[field] = value;
        }
        if (isCreate) {
          const initSpec = buildInitializationSpec();
          if (initSpec) {
            payload.initialization = initSpec;
          }
        }
        if (mute.dirty) {
          try {
            payload.alert_mute = mute.payload();
          } catch (error) {
            setActiveTab("basic");
            throw error;
          }
        }
        const serialized = JSON.stringify(payload);
        if (
          n &&
          review?.body !== serialized &&
          [
            "host",
            "tags",
            "node_role",
            "access_mode",
            "enabled",
            "traffic_limit",
            "expire_at",
          ].some((key) => key in payload)
        ) {
          const impactRes = await api<HostImpact>(
            `nodes/${n.id}/impact`,
            "POST",
            payload,
          );
          setReview({ impact: impactRes, body: serialized });
          return;
        }

        let idemKey: string | undefined;
        if (isCreate) {
          if (idemRef.current.body !== serialized) {
            idemRef.current = {
              body: serialized,
              key: createIdempotencyKey(),
            };
          }
          idemKey = idemRef.current.key;
        }

        const savedNode = await api<Node>(
          n ? `nodes/${n.id}` : "nodes",
          n ? "PUT" : "POST",
          payload,
          idemKey ? { idempotencyKey: idemKey } : undefined,
        );

        const chosenAction: NodeFormAction = !isCreate
          ? "save"
          : continueAfterSave
            ? "continue"
            : !savedNode.enabled
              ? "save"
              : submitActionRef.current;

        if (isCreate) {
          idemRef.current = { body: "", key: createIdempotencyKey() };
        }

        await done(savedNode, chosenAction);

        if (isCreate && chosenAction === "continue") {
          setTagDraft("");
          mute.reset();
          reset({
            name: "",
            host: "",
            remark: "",
            provider: rest.provider,
            country: rest.country,
            city: rest.city,
            datacenter: rest.datacenter,
            plan: rest.plan,
            upload_mbps: rest.upload_mbps,
            download_mbps: rest.download_mbps,
            node_role: rest.node_role,
            access_mode: rest.access_mode,
            monitor_only: rest.monitor_only,
            tags: mergedTags.join(", "),
            limit,
            multiplier,
            reset_day: rest.reset_day,
            expire_at,
            enabled: rest.enabled,
          });
          setPreview(null);
          setActiveTab("basic");
          window.setTimeout(() => setFocus("name"), 50);
        }
      } catch (e) {
        if (e instanceof ApiError) {
          if (e.code === "original_host_deleted") {
            idemRef.current = { body: "", key: createIdempotencyKey() };
            toast.error(t("hostForm.deletedIdemHint"));
            return;
          }
          if (e.code === "source_changed") {
            setPreview(null);
            setPreviewNonce((v) => v + 1);
            toast.error(t("hostForm.sourceChangedRetry"));
            return;
          }
        }
        toast.error((e as Error).message);
      }
    },
    onInvalid,
  );

  function triggerSubmit(action: NodeFormAction) {
    submitActionRef.current = action;
    setSubmitAction(action);
  }

  const initDisabled = monitorOnly || parsedSource.id > 0;
  const quickTags = existingTags.slice(0, 6);

  return (
    <Dialog
      size="lg"
      className="hostModalDialog"
      title={n ? `${t("edit")} · ${n.name}` : t("create")}
      onClose={onCancel}
      footer={
        isCreate ? (
          <div className="hostCreateFooter">
            <label className="hostContinueCheck">
              <input
                type="checkbox"
                checked={continueAfterSave}
                onChange={(e) => setContinueAfterSave(e.target.checked)}
              />
              <span>{t("hostForm.continueNextHost")}</span>
            </label>
            <div className="hostCreateFooterActions">
              <Button disabled={isSubmitting} onClick={onCancel}>
                {t("cancel")}
              </Button>
              <Button
                type="submit"
                form={formId}
                disabled={isSubmitting}
                onClick={() => triggerSubmit("save")}
              >
                {t("hostForm.saveOnly")}
              </Button>
              {enabledVal && (
                <Button
                  type="submit"
                  form={formId}
                  className="primary"
                  disabled={isSubmitting}
                  onClick={() => triggerSubmit("deploy")}
                >
                  {t("hostForm.createAndDeploy")} →
                </Button>
              )}
            </div>
          </div>
        ) : (
          <>
            <Button disabled={isSubmitting} onClick={onCancel}>
              {t("cancel")}
            </Button>
            <Button
              type="submit"
              form={formId}
              className="primary"
              disabled={isSubmitting || (!!n && !isDirty && !mute.dirty)}
            >
              {t(impact ? "hostForm.confirm" : "save")}
            </Button>
          </>
        )
      }
    >
      {/* Box-internal Underline Tabs (ZERO Windows scrollbar) */}
      <div className="omModalTabs" role="tablist">
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === "basic"}
          onClick={() => setActiveTab("basic")}
        >
          {t(isCreate ? "hostForm.tabBasicOnline" : "hostForm.tabBasicAccess")}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === "quota"}
          onClick={() => setActiveTab("quota")}
        >
          {t("hostForm.tabQuotaBilling")}
          <span className="omTabPill">{quotaTabPill}</span>
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={activeTab === "profile"}
          onClick={() => setActiveTab("profile")}
        >
          {t("hostForm.tabProviderProfile")}
          <span className="omTabPill">{profileTabPill}</span>
        </button>
      </div>

      <form
        id={formId}
        noValidate
        className="hostForm"
        data-action={submitAction}
        onChange={() => setReview(undefined)}
        onSubmit={onSubmit}
      >
        <div className="omModalBody">
          {/* TAB 1: 基础与上线 */}
          <div className="omTabPane" hidden={activeTab !== "basic"}>
            <section className="omSection">
              <div className="omSectionHead">
                <h3>{t("hostForm.basicInfo")}</h3>
                {isCreate ? (
                  <div className="row" style={{ gap: 6 }}>
                    <span className="omFieldMeta">
                      {t("hostForm.importConfig")}
                    </span>
                    <Select
                      aria-label={t("hostForm.importConfig")}
                      className="omInlineSelect"
                      value={importValue}
                      onChange={(e) => {
                        appliedSourceRef.current = "";
                        setPreview(null);
                        setImportValue(e.target.value);
                      }}
                    >
                      <option value="">{t("hostForm.blankCreate")}</option>
                      {(templates.data?.length ?? 0) > 0 && (
                        <optgroup label={t("hostForm.sourceTemplate")}>
                          {(templates.data ?? []).map((tpl) => (
                            <option
                              key={`tpl-${tpl.id}`}
                              value={`template:${tpl.id}`}
                            >
                              {tpl.name}
                              {tpl.summary
                                ? ` (${tpl.summary.inbound_count})`
                                : ""}
                            </option>
                          ))}
                        </optgroup>
                      )}
                      {(hosts.data?.length ?? 0) > 0 && (
                        <optgroup label={t("hostForm.sourceNode")}>
                          {(hosts.data ?? []).map((h) => (
                            <option key={`node-${h.id}`} value={`node:${h.id}`}>
                              {h.name}
                              {h.host ? ` · ${h.host}` : ""} ({h.inbound_count})
                            </option>
                          ))}
                        </optgroup>
                      )}
                    </Select>
                  </div>
                ) : (
                  n && (
                    <span className="omSectionDesc">
                      {t(n.online ? "online" : "offline")} ·{" "}
                      {t("hostViews.inbounds", { count: n.inbound_count })}
                    </span>
                  )
                )}
              </div>

              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-name`}>{t("name")} *</label>
                    {errors.name && (
                      <span className="omFieldMeta isDanger" role="alert">
                        {t("validation.name", { defaultValue: t("invalid") })}
                      </span>
                    )}
                  </div>
                  <Input
                    id={`${formId}-name`}
                    type="text"
                    placeholder="HK-BGP-01"
                    {...register("name")}
                    aria-invalid={!!errors.name}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-host`}>
                      {t("hostForm.connectHost")}
                    </label>
                    {extractedHost ? (
                      <button
                        type="button"
                        className="omFieldMetaBtn"
                        onClick={() =>
                          setValue("host", extractedHost, {
                            shouldDirty: true,
                            shouldValidate: true,
                          })
                        }
                      >
                        {t("hostForm.extractHost", { host: extractedHost })}
                      </button>
                    ) : errors.host ? (
                      <span className="omFieldMeta isDanger" role="alert">
                        {t("validation.host", { defaultValue: t("invalid") })}
                      </span>
                    ) : (
                      <span className="omFieldMeta">
                        {t("hostForm.hostOptionalShort")}
                      </span>
                    )}
                  </div>
                  <Input
                    id={`${formId}-host`}
                    className="font-mono"
                    type="text"
                    placeholder="hk.example.com"
                    {...register("host")}
                    aria-invalid={!!errors.host}
                  />
                </div>
              </div>

              {!!preview?.duplicates?.length && (
                <div className="hostHintBanner isWarn">
                  <span>{t("hostForm.duplicateWarning")}</span>
                  {preview.duplicates.map((dup) => (
                    <Link
                      key={dup.id}
                      to={`/hosts/${dup.id}`}
                      onClick={onCancel}
                    >
                      {dup.name}
                      {dup.host ? ` (${dup.host})` : ""}
                    </Link>
                  ))}
                </div>
              )}
            </section>

            {/* Section 2: Role, Access Mode & Tags */}
            <section className="omSection">
              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <span>{t("hostForm.purpose")}</span>
                  </div>
                  <div className="omSeg">
                    {(["direct", "relay", "residential"] as const).map(
                      (value) => (
                        <button
                          type="button"
                          key={value}
                          aria-pressed={!monitorOnly && role === value}
                          onClick={() => selectPurpose(value)}
                        >
                          {t(`hostForm.roleShort.${value}`)}
                        </button>
                      ),
                    )}
                    <button
                      type="button"
                      aria-pressed={monitorOnly}
                      onClick={() => selectPurpose("monitor")}
                    >
                      {t("hostForm.monitorOnly")}
                    </button>
                  </div>
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <span>{t("hostAccess.mode")}</span>
                    <span className="omFieldMeta">
                      {monitorOnly
                        ? t("hostForm.monitorBadge")
                        : t(`hostForm.accessShortHint.${mode}`)}
                    </span>
                  </div>
                  {monitorOnly ? (
                    <div className="omMonitorNotice">
                      {t("hostForm.monitorNoSub")}
                    </div>
                  ) : (
                    <div className="omSeg">
                      {modes.map((value) => (
                        <button
                          type="button"
                          key={value}
                          aria-pressed={mode === value}
                          onClick={() => {
                            setReview(undefined);
                            setAccessManuallyEdited(true);
                            setValue("access_mode", value, {
                              shouldDirty: true,
                            });
                          }}
                        >
                          {t(`hostForm.accessShort.${value}`)}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
              </div>

              <div className="omField">
                <div className="omFieldLabel">
                  <label htmlFor={`${formId}-tag-input`}>{t("tags")}</label>
                  <span className="omFieldMeta">
                    {preview?.matched_policies?.length
                      ? t("hostForm.matchedPolicies", {
                          policies: preview.matched_policies.join(", "),
                        })
                      : t("hostForm.tagQuickHint")}
                  </span>
                </div>
                <div className="omTagBox">
                  {tagList.map((tag) => (
                    <span key={tag} className="omTagChip">
                      {tag}
                      <button
                        type="button"
                        aria-label={tag}
                        onClick={() => removeTag(tag)}
                      >
                        ×
                      </button>
                    </span>
                  ))}
                  <input
                    id={`${formId}-tag-input`}
                    type="text"
                    value={tagDraft}
                    list={`${formId}-existing-tags`}
                    placeholder={t("hostForm.tagShortPlaceholder")}
                    onChange={(e) => {
                      const v = e.target.value;
                      if (v.includes(",") || v.includes("，")) {
                        addTagsFromText(v);
                      } else {
                        setTagDraft(v);
                      }
                    }}
                    onKeyDown={(e) => {
                      if (
                        e.key === "Enter" ||
                        e.key === "," ||
                        e.key === "，"
                      ) {
                        if (tagDraft.trim()) {
                          e.preventDefault();
                          addTagsFromText(tagDraft);
                        }
                      } else if (
                        e.key === "Backspace" &&
                        !tagDraft &&
                        tagList.length > 0
                      ) {
                        removeTag(tagList[tagList.length - 1]);
                      }
                    }}
                    onBlur={() => {
                      if (tagDraft.trim()) addTagsFromText(tagDraft);
                    }}
                  />
                </div>
                {existingTags.length > 0 && (
                  <datalist id={`${formId}-existing-tags`}>
                    {existingTags
                      .filter((tag) => !tagList.includes(tag))
                      .map((tag) => (
                        <option key={tag} value={tag} />
                      ))}
                  </datalist>
                )}
                {quickTags.length > 0 && (
                  <div className="omChipRow">
                    {quickTags.map((tag) => (
                      <button
                        key={tag}
                        type="button"
                        className="omChip"
                        aria-pressed={tagList.includes(tag)}
                        onClick={() => toggleQuickTag(tag)}
                      >
                        {tagList.includes(tag) ? tag : `+ ${tag}`}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            </section>

            {/* Section 3: First-Online Initialization (Create) or Runtime Status (Edit) */}
            {isCreate ? (
              <section className="omSection">
                <div className="omSectionHead">
                  <h3>{t("hostForm.initFirstOnline")}</h3>
                  {!initDisabled && initChoice === "blueprint" ? (
                    <Select
                      aria-label={t("hostForm.initBlueprint")}
                      className="omInlineSelect"
                      value={initBlueprintID}
                      onChange={(e) => setInitBlueprintID(e.target.value)}
                    >
                      {(blueprints.data ?? []).map((bp) => (
                        <option key={bp.id} value={bp.id}>
                          {bp.name}
                        </option>
                      ))}
                    </Select>
                  ) : (
                    <span className="omSectionDesc">{initDescription}</span>
                  )}
                </div>

                <div className="omGrid4">
                  <button
                    type="button"
                    className="omInitTile"
                    disabled={initDisabled}
                    aria-pressed={!initDisabled && initChoice === "agent_only"}
                    onClick={() => setInitChoice("agent_only")}
                  >
                    <strong>{t("hostForm.initTileAgent")}</strong>
                    <small>{t("hostForm.initTileAgentSub")}</small>
                  </button>
                  <button
                    type="button"
                    className="omInitTile"
                    disabled={initDisabled}
                    aria-pressed={!initDisabled && initChoice === "singbox"}
                    onClick={() => setInitChoice("singbox")}
                  >
                    <strong>{t("hostForm.initTileSingbox")}</strong>
                    <small>{t("hostForm.initTileSingboxSub")}</small>
                  </button>
                  <button
                    type="button"
                    className="omInitTile"
                    disabled={initDisabled}
                    aria-pressed={!initDisabled && initChoice === "dual"}
                    onClick={() => setInitChoice("dual")}
                  >
                    <strong>{t("hostForm.initTileDual")}</strong>
                    <small>sing-box + Xray</small>
                  </button>
                  <button
                    type="button"
                    className="omInitTile"
                    disabled={initDisabled || !(blueprints.data?.length ?? 0)}
                    aria-pressed={!initDisabled && initChoice === "blueprint"}
                    onClick={() => setInitChoice("blueprint")}
                  >
                    <strong>{t("hostForm.initTileBlueprint")}</strong>
                    <small>{t("hostForm.initTileBlueprintSub")}</small>
                  </button>
                </div>
              </section>
            ) : (
              n && (
                <section className="omSection">
                  <div className="omSwitchRow">
                    <div>
                      <strong>{t("enabled")}</strong>
                      <small>{t("hostForm.enabledSwitchHint")}</small>
                    </div>
                    <Switch {...register("enabled")} />
                  </div>
                  {n.ddns?.enabled && (
                    <div className="hostHintBanner">
                      DDNS · {n.ddns.mode} · {n.ddns.record_domain}
                    </div>
                  )}
                </section>
              )
            )}
            <section className="omSection">
              <HostMuteFields mute={mute} />
            </section>
          </div>

          {/* TAB 2: 配额与计费 */}
          <div className="omTabPane" hidden={activeTab !== "quota"}>
            <section className="omSection">
              <div className="omSectionHead">
                <h3>{t("hostForm.quotaSectionTitle")}</h3>
                {n && (
                  <span className="omSectionDesc">
                    {t("hostForm.usage", {
                      used: bytes(n.traffic_used),
                      left:
                        limitVal > 0
                          ? bytes(Math.max(0, limitVal * gb - n.traffic_used))
                          : t("unlimited"),
                    })}
                  </span>
                )}
              </div>

              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-limit`}>{t("limit")}</label>
                    <span className="omFieldMeta">0 = {t("unlimited")}</span>
                  </div>
                  <div className="omInputGroup">
                    <input
                      id={`${formId}-limit`}
                      type="number"
                      min={0}
                      step="any"
                      {...register("limit", { valueAsNumber: true })}
                      aria-invalid={!!errors.limit}
                    />
                    {isCreate ? (
                      <button
                        type="button"
                        className="omInputAddonBtn"
                        aria-label={t("hostForm.limitUnit")}
                        onClick={() => {
                          const next = limitUnit === "GiB" ? "TiB" : "GiB";
                          if (Number.isFinite(limitVal) && limitVal > 0) {
                            setValue(
                              "limit",
                              next === "TiB"
                                ? Math.round((limitVal / 1024) * 1000) / 1000
                                : Math.round(limitVal * 1024 * 100) / 100,
                              { shouldDirty: true },
                            );
                          }
                          setLimitUnit(next);
                        }}
                      >
                        {limitUnit}
                      </button>
                    ) : (
                      <span className="omInputAddonTag">GiB</span>
                    )}
                  </div>
                  <div className="omChipRow">
                    {quotaPresets.map((preset) => {
                      const active = isCreate
                        ? limitVal === preset.val &&
                          (preset.val === 0 || limitUnit === preset.unit)
                        : limitVal ===
                          (preset.unit === "TiB"
                            ? preset.val * 1024
                            : preset.val);
                      return (
                        <button
                          key={preset.label ?? preset.key}
                          type="button"
                          className="omChip"
                          aria-pressed={active}
                          onClick={() => {
                            if (isCreate) {
                              setLimitUnit(preset.unit);
                              setValue("limit", preset.val, {
                                shouldDirty: true,
                              });
                            } else {
                              setValue(
                                "limit",
                                preset.unit === "TiB"
                                  ? preset.val * 1024
                                  : preset.val,
                                { shouldDirty: true },
                              );
                            }
                          }}
                        >
                          {preset.key ? t(preset.key) : preset.label}
                        </button>
                      );
                    })}
                  </div>
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-mult`}>{t("multiplier")}</label>
                    {errors.multiplier ? (
                      <span className="omFieldMeta isDanger" role="alert">
                        {t("hostForm.multiplierPositive")}
                      </span>
                    ) : (
                      <span className="omFieldMeta">
                        {t("hostForm.multiplierHint")}
                      </span>
                    )}
                  </div>
                  <Input
                    id={`${formId}-mult`}
                    type="number"
                    min={isCreate ? 0.01 : 0}
                    step="any"
                    {...register("multiplier", { valueAsNumber: true })}
                    aria-invalid={!!errors.multiplier}
                  />
                  <div className="omChipRow">
                    {multiplierPresets.map((m) => (
                      <button
                        key={m}
                        type="button"
                        className="omChip"
                        aria-pressed={multiplierVal === m}
                        onClick={() =>
                          setValue("multiplier", m, { shouldDirty: true })
                        }
                      >
                        {m}×
                      </button>
                    ))}
                  </div>
                </div>
              </div>
            </section>

            <section className="omSection">
              <div className="omSectionHead">
                <h3>{t("hostForm.billingSectionTitle")}</h3>
              </div>

              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-reset`}>{t("reset_day")}</label>
                    <span className="omFieldMeta">
                      0 = {t("noMonthlyReset")}
                    </span>
                  </div>
                  <Input
                    id={`${formId}-reset`}
                    type="number"
                    min={0}
                    max={31}
                    step={1}
                    {...register("reset_day", { valueAsNumber: true })}
                    aria-invalid={!!errors.reset_day}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-expire`}>{t("expire_at")}</label>
                    <span className="omFieldMeta">
                      {t("hostForm.expireHint")}
                    </span>
                  </div>
                  <Input
                    id={`${formId}-expire`}
                    type="date"
                    {...register("expire_at")}
                    aria-invalid={!!errors.expire_at}
                  />
                </div>
              </div>

              <div className="omChipRow">
                {[
                  { days: 30, label: t("hostForm.plus30Days") },
                  { days: 90, label: t("hostForm.plus90Days") },
                  { days: 365, label: t("hostForm.plus1Year") },
                ].map((opt) => (
                  <button
                    key={opt.days}
                    type="button"
                    className="omChip"
                    onClick={() =>
                      setValue(
                        "expire_at",
                        addDaysToDate(expireAtVal, opt.days),
                        { shouldDirty: true },
                      )
                    }
                  >
                    {opt.label}
                  </button>
                ))}
                <button
                  type="button"
                  className="omChip"
                  aria-pressed={!expireAtVal}
                  onClick={() =>
                    setValue("expire_at", "", { shouldDirty: true })
                  }
                >
                  {t("hostForm.noExpiry")}
                </button>
              </div>
            </section>

            {isCreate && (
              <section className="omSection">
                <div className="omSwitchRow">
                  <div>
                    <strong>{t("hostForm.enableAfterCreate")}</strong>
                    <small>{t("hostForm.enabledSwitchHint")}</small>
                  </div>
                  <Switch {...register("enabled")} />
                </div>
              </section>
            )}
          </div>

          {/* TAB 3: 服务商与资料 (Pure manual input, NO hardcoded provider buttons!) */}
          <div className="omTabPane" hidden={activeTab !== "profile"}>
            <section className="omSection">
              <div className="omSectionHead">
                <h3>{t("hostForm.providerGeoSection")}</h3>
                {location?.country && (
                  <button
                    type="button"
                    className="omFieldMetaBtn"
                    onClick={() => {
                      setValue("country", location.country || "", {
                        shouldDirty: true,
                      });
                      if (location.city)
                        setValue("city", location.city, { shouldDirty: true });
                    }}
                  >
                    {t("hostForm.useLocation")} ·{" "}
                    {[location.country, location.city]
                      .filter(Boolean)
                      .join(" / ")}
                  </button>
                )}
              </div>

              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-provider`}>
                      {t("hostForm.provider")}
                    </label>
                  </div>
                  <Input
                    id={`${formId}-provider`}
                    type="text"
                    placeholder={t("hostForm.providerPlaceholder")}
                    list={
                      providerSuggestions.length
                        ? `${formId}-providers`
                        : undefined
                    }
                    {...register("provider")}
                  />
                  {providerSuggestions.length > 0 && (
                    <datalist id={`${formId}-providers`}>
                      {providerSuggestions.map((v) => (
                        <option key={v} value={v} />
                      ))}
                    </datalist>
                  )}
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-plan`}>
                      {t("hostForm.plan")}
                    </label>
                  </div>
                  <Input
                    id={`${formId}-plan`}
                    type="text"
                    placeholder="2C2G · 1Gbps"
                    {...register("plan")}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-country`}>
                      {t("hostForm.country")}
                    </label>
                  </div>
                  <Input
                    id={`${formId}-country`}
                    type="text"
                    {...register("country")}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-city`}>
                      {t("hostForm.city")}
                    </label>
                  </div>
                  <Input
                    id={`${formId}-city`}
                    type="text"
                    {...register("city")}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-dc`}>
                      {t("hostForm.datacenter")}
                    </label>
                  </div>
                  <Input
                    id={`${formId}-dc`}
                    type="text"
                    list={
                      datacenterSuggestions.length ? `${formId}-dcs` : undefined
                    }
                    {...register("datacenter")}
                  />
                  {datacenterSuggestions.length > 0 && (
                    <datalist id={`${formId}-dcs`}>
                      {datacenterSuggestions.map((v) => (
                        <option key={v} value={v} />
                      ))}
                    </datalist>
                  )}
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-remark`}>
                      {t("hostForm.remark")}
                    </label>
                  </div>
                  <Input
                    id={`${formId}-remark`}
                    type="text"
                    {...register("remark")}
                  />
                </div>
              </div>
            </section>

            <section className="omSection">
              <div className="omSectionHead">
                <h3>{t("hostForm.bandwidthSection")}</h3>
              </div>
              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-up`}>
                      {t("hostForm.upload_mbps")}
                    </label>
                    {errors.upload_mbps && (
                      <span className="omFieldMeta isDanger" role="alert">
                        {t("hostForm.positive")}
                      </span>
                    )}
                  </div>
                  <Input
                    id={`${formId}-up`}
                    type="number"
                    min={0}
                    step="any"
                    {...register("upload_mbps")}
                    aria-invalid={!!errors.upload_mbps}
                  />
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <label htmlFor={`${formId}-down`}>
                      {t("hostForm.download_mbps")}
                    </label>
                    {errors.download_mbps && (
                      <span className="omFieldMeta isDanger" role="alert">
                        {t("hostForm.positive")}
                      </span>
                    )}
                  </div>
                  <Input
                    id={`${formId}-down`}
                    type="number"
                    min={0}
                    step="any"
                    {...register("download_mbps")}
                    aria-invalid={!!errors.download_mbps}
                  />
                </div>
              </div>

              {n && (
                <div className="hostFormSummary">
                  {n.agent_version && <span>Agent {n.agent_version}</span>}
                  {n.os && (
                    <span>{[n.os, n.arch].filter(Boolean).join(" / ")}</span>
                  )}
                  <span>
                    {n.last_seen_at
                      ? t("hostForm.seen", {
                          time: new Date(n.last_seen_at).toLocaleString(
                            i18n.language,
                          ),
                        })
                      : t("hostsUI.neverConnected")}
                  </span>
                </div>
              )}
            </section>
          </div>

          {impact && (
            <section
              className="stack hostImpact"
              style={{ marginBottom: 12 }}
              aria-live="polite"
              ref={(element) => element?.scrollIntoView({ block: "nearest" })}
            >
              <h3>{t("hostForm.impact")}</h3>
              {dirtyFields.host && (
                <small>{t("hostForm.addresses", { ...impact })}</small>
              )}
              {(["inbounds", "users", "relays"] as const).map((key) => (
                <p key={key}>
                  {t(`hostForm.${key}`)} ({impact[key].length}){" "}
                  {impact[key].join("、")}
                </p>
              ))}
            </section>
          )}
        </div>
      </form>
    </Dialog>
  );
}
