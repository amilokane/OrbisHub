import { zodResolver } from "@hookform/resolvers/zod";
import { useId, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { z } from "zod";
import { type Node, api, bytes, useResource } from "../api";
import { Button, Dialog, Input, Label, Switch } from "./ui";
import "../features/hosts/access.css";

const roles = ["direct", "relay", "residential"] as const;
const modes = ["direct", "byo_relay", "managed_relay_only"] as const;
const profileFields = [
  "provider",
  "country",
  "city",
  "datacenter",
  "plan",
  "upload_mbps",
  "download_mbps",
] as const;
const bandwidth = z
  .string()
  .refine((v) => v === "" || (Number.isFinite(Number(v)) && Number(v) > 0));
const schema = z.object({
  provider: z.string().trim(),
  country: z.string().trim(),
  city: z.string().trim(),
  datacenter: z.string().trim(),
  plan: z.string().trim(),
  upload_mbps: bandwidth,
  download_mbps: bandwidth,
  name: z.string().trim().min(1),
  host: z.string().trim(),
  node_role: z.enum(roles),
  access_mode: z.enum(modes),
  tags: z.string(),
  limit: z.number().nonnegative(),
  multiplier: z.number().nonnegative(),
  reset_day: z.number().int().min(0).max(31),
  expire_at: z.string(),
  remark: z.string(),
  enabled: z.boolean(),
});
const gb = 1024 ** 3;
function localDate(s?: string | null) {
  if (!s) return "";
  const d = new Date(s);
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 10);
}
function nextReset(day: number) {
  const today = new Date();
  const year = today.getUTCFullYear();
  const month = today.getUTCMonth();
  function boundary(m: number) {
    const lastDay = new Date(Date.UTC(year, m + 1, 0)).getUTCDate();
    return new Date(Date.UTC(year, m, Math.min(day, lastDay)));
  }
  const next = boundary(month);
  return next > today ? next : boundary(month + 1);
}

interface HostImpact {
  users: string[];
  inbounds: string[];
  relays: string[];
  inherited: number;
  independent: number;
}

export function NodeForm({
  node: n,
  done,
  onCancel,
}: { node?: Node; onCancel: () => void; done: (n: Node) => Promise<void> }) {
  const { t, i18n } = useTranslation();
  const formId = useId();
  const hosts = useResource<Node[]>("nodes");
  const [review, setReview] = useState<{ impact: HostImpact; body: string }>();
  const [initialDate] = useState(() => localDate(n?.expire_at));
  const {
    register,
    handleSubmit,
    watch,
    setValue,
    formState: { errors, isSubmitting, dirtyFields, isDirty },
  } = useForm({
    resolver: zodResolver(schema),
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
      tags: n?.tags?.join(", ") ?? "",
      limit: (n?.traffic_limit ?? 0) / gb,
      multiplier: n?.traffic_multiplier ?? 1,
      reset_day: n?.reset_day ?? 1,
      expire_at: initialDate,
      remark: n?.remark ?? "",
      enabled: n?.enabled ?? true,
    },
  });
  const role = watch("node_role");
  const mode = watch("access_mode");
  const day = watch("reset_day");
  const limitGb = watch("limit");
  const impact = review?.impact;
  const probe = n?.unlock_probe;
  const location =
    probe?.via === "direct" ? probe.ipv4 || probe.ipv6 : undefined;
  function input(
    key: Exclude<
      keyof z.infer<typeof schema>,
      "enabled" | "node_role" | "access_mode"
    >,
  ) {
    const numeric =
      key === "limit" || key === "multiplier" || key === "reset_day";
    const rate = key === "upload_mbps" || key === "download_mbps";
    const suggestions =
      key === "provider" || key === "datacenter"
        ? [...new Set(hosts.data?.map((h) => h[key]).filter(Boolean))]
        : [];
    const label =
      key === "name" ||
      key === "host" ||
      key === "tags" ||
      key === "limit" ||
      key === "multiplier" ||
      key === "reset_day" ||
      key === "expire_at"
        ? t(key)
        : t(`hostForm.${key}`);
    return (
      <Label key={key}>
        {label}
        <Input
          className={key === "host" ? "font-mono" : undefined}
          type={
            numeric || rate ? "number" : key === "expire_at" ? "date" : "text"
          }
          min={numeric || rate ? 0 : undefined}
          max={key === "reset_day" ? 31 : undefined}
          step={key === "reset_day" ? 1 : numeric || rate ? "any" : undefined}
          list={suggestions.length ? formId + key : undefined}
          {...register(key, { valueAsNumber: numeric })}
          aria-invalid={!!errors[key]}
        />
        {suggestions.length > 0 && (
          <datalist id={formId + key}>
            {suggestions.map((value) => (
              <option key={value} value={value} />
            ))}
          </datalist>
        )}
        {errors[key] && (
          <span role="alert">
            {rate
              ? t("hostForm.positive")
              : t(`validation.${key}`, { defaultValue: t("invalid") })}
          </span>
        )}
      </Label>
    );
  }
  return (
    <Dialog
      size="lg"
      title={n ? `${t("edit")} · ${n.name}` : t("create")}
      onClose={onCancel}
      footer={
        <>
          <Button disabled={isSubmitting} onClick={onCancel}>
            {t("cancel")}
          </Button>
          <Button
            type="submit"
            form={formId}
            className="primary"
            disabled={isSubmitting || (!!n && !isDirty)}
          >
            {t(impact ? "hostForm.confirm" : "save")}
          </Button>
        </>
      }
    >
      <form
        id={formId}
        noValidate
        className="hostForm"
        onChange={() => setReview(undefined)}
        onSubmit={handleSubmit(
          async ({ limit, multiplier, tags, expire_at, ...rest }) => {
            try {
              let expireAt = n?.expire_at ?? null;
              if (expire_at !== initialDate) {
                if (!expire_at) {
                  expireAt = null;
                } else {
                  const [year, month, day] = expire_at.split("-").map(Number);
                  const parsed =
                    Number.isInteger(year) &&
                    Number.isInteger(month) &&
                    Number.isInteger(day)
                      ? new Date(year, month - 1, day, 23, 59, 59)
                      : null;
                  if (!parsed || Number.isNaN(parsed.getTime())) {
                    toast.error(t("invalid"));
                    return;
                  }
                  expireAt = parsed.toISOString();
                }
              }
              const values = {
                ...rest,
                upload_mbps: Number(rest.upload_mbps),
                download_mbps: Number(rest.download_mbps),
                tags: tags
                  .split(/[,，]/)
                  .map((tag) => tag.trim())
                  .filter(Boolean),
                limit: Math.round(limit * gb),
                multiplier,
                expire_at: expireAt,
              };
              const payload: Record<string, unknown> = {};
              for (const [key, value] of Object.entries(values)) {
                if (n && !dirtyFields[key as keyof typeof values]) continue;
                const field =
                  key === "limit" || key === "multiplier"
                    ? `traffic_${key}`
                    : key;
                payload[field] = value;
              }
              const body = JSON.stringify(payload);
              if (
                n &&
                review?.body !== body &&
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
                const impact = await api<HostImpact>(
                  `nodes/${n.id}/impact`,
                  "POST",
                  payload,
                );
                setReview({ impact, body });
                return;
              }
              await done(
                await api<Node>(
                  n ? `nodes/${n.id}` : "nodes",
                  n ? "PUT" : "POST",
                  payload,
                ),
              );
            } catch (e) {
              toast.error((e as Error).message);
            }
          },
        )}
      >
        {n && (
          <div className="hostFormSummary">
            <strong>{t(n.online ? "online" : "offline")}</strong>
            {n.maintenance && <span>{t("maintenance.action")}</span>}
            <span>{[n.os, n.arch].filter(Boolean).join(" / ")}</span>
            {n.agent_version && <span>Agent {n.agent_version}</span>}
            <span>{t("hostViews.inbounds", { count: n.inbound_count })}</span>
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
        <section className="formGrid">
          <div className="row spread hostFormHeading">
            <h3>{t("hostForm.basic")}</h3>
            <Label className="row">
              {t("enabled")}
              <Switch {...register("enabled")} />
            </Label>
          </div>
          {input("name")}
          {profileFields.map(input)}
          {location?.country && (
            <Button
              className="sm ghost"
              onClick={() => {
                setValue("country", location.country || "", {
                  shouldDirty: true,
                });
                if (location.city)
                  setValue("city", location.city, { shouldDirty: true });
              }}
            >
              {t("hostForm.useLocation")} ·{" "}
              {[location.country, location.city].filter(Boolean).join(" / ")}
            </Button>
          )}
          <div className="hostFormWide">{input("remark")}</div>
        </section>
        <section className="formGrid">
          <h3 className="hostFormHeading">{t("hostForm.access")}</h3>
          {input("host")}
          {input("tags")}
          {n?.ddns?.enabled && (
            <small className="hostFormWide">
              DDNS · {n.ddns.mode} · {n.ddns.record_domain}
            </small>
          )}
          <fieldset className="nodeAccessField">
            <legend>{t("hostAccess.role")}</legend>
            <div className="segmented">
              {roles.map((value) => (
                <button
                  type="button"
                  key={value}
                  aria-pressed={role === value}
                  onClick={() => {
                    setReview(undefined);
                    setValue("node_role", value, { shouldDirty: true });
                  }}
                >
                  {t(`hostAccess.roles.${value}`)}
                </button>
              ))}
            </div>
          </fieldset>
          <fieldset className="nodeAccessField">
            <legend>{t("hostAccess.mode")}</legend>
            <div className="segmented">
              {modes.map((value) => (
                <button
                  type="button"
                  key={value}
                  aria-pressed={mode === value}
                  onClick={() => {
                    setReview(undefined);
                    setValue("access_mode", value, { shouldDirty: true });
                  }}
                >
                  {t(`hostAccess.modes.${value}`)}
                </button>
              ))}
            </div>
            <small>{t(`hostAccess.hints.${mode}`)}</small>
          </fieldset>
        </section>
        <section className="formGrid">
          <h3 className="hostFormHeading">{t("hostForm.quota")}</h3>
          {n && (
            <small className="hostFormWide">
              {t("hostForm.usage", {
                used: bytes(n.traffic_used),
                left:
                  limitGb > 0
                    ? bytes(Math.max(0, limitGb * gb - n.traffic_used))
                    : t("unlimited"),
              })}
            </small>
          )}
          {input("limit")}
          {input("multiplier")}
          {input("reset_day")}
          {input("expire_at")}
          {day > 0 && day <= 31 && (
            <small className="hostFormWide">
              {t("hostForm.next", {
                time: nextReset(day).toLocaleString(i18n.language),
              })}
            </small>
          )}
        </section>
        {n && (
          <details>
            <summary>{t("hostForm.network")}</summary>
            <div className="hostFormSummary">
              {n.online && (
                <span>
                  CPU {n.cpu_percent.toFixed(1)}% · {t("memory")}{" "}
                  {bytes(n.mem_used)} / {bytes(n.mem_total)} · {t("disk")}{" "}
                  {bytes(n.disk_used)} / {bytes(n.disk_total)} · ↑{" "}
                  {bytes(n.up_rate)}/s ↓ {bytes(n.down_rate)}/s
                </span>
              )}
              {(n.kernels ?? []).map((k) => (
                <span key={k.kernel_type}>
                  {k.kernel_type} · {k.version || "—"}
                </span>
              ))}
              {probe && (
                <span>
                  {probe.via} ·{" "}
                  {new Date(probe.checked_at * 1000).toLocaleString(
                    i18n.language,
                  )}
                </span>
              )}
              {[probe?.ipv4, probe?.ipv6].map(
                (ip) =>
                  ip && (
                    <span key={ip.ip}>
                      {[ip.ip, ip.country, ip.city, ip.isp]
                        .filter(Boolean)
                        .join(" · ")}
                    </span>
                  ),
              )}
              {!n.online && !probe && !n.kernels?.length && (
                <span>{t("hostForm.noData")}</span>
              )}
            </div>
          </details>
        )}
        {impact && (
          <section
            className="stack hostImpact"
            aria-live="polite"
            ref={(element) => element?.scrollIntoView({ block: "nearest" })}
          >
            <h3>{t("hostForm.impact")}</h3>
            {dirtyFields.host && (
              <small>{t("hostForm.addresses", { ...impact })}</small>
            )}
            {(["inbounds", "users", "relays"] as const).map((key) => (
              <p key={key}>
                {t(`hostForm.${key}`)} ({impact[key].length})　
                {impact[key].join("、")}
              </p>
            ))}
          </section>
        )}
      </form>
    </Dialog>
  );
}
