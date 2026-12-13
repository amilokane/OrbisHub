import { zodResolver } from "@hookform/resolvers/zod";
import { useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { z } from "zod";
import { type Node, api } from "../api";
import { Button, Input, Label, Switch } from "./ui";
import "../features/hosts/access.css";

const roles = ["direct", "relay", "residential"] as const;
const modes = ["direct", "byo_relay", "managed_relay_only"] as const;
const schema = z.object({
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
export function NodeForm({
  node: n,
  done,
  onCancel,
}: { node?: Node; onCancel?: () => void; done: (n: Node) => Promise<void> }) {
  const { t } = useTranslation();
  const [initialDate] = useState(() => localDate(n?.expire_at));
  const {
    register,
    handleSubmit,
    watch,
    setValue,
    formState: { errors, isSubmitting },
  } = useForm({
    resolver: zodResolver(schema),
    defaultValues: {
      name: n?.name ?? "",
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
  return (
    <form
      noValidate
      className="formGrid"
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
            await done(
              await api<Node>(
                n ? `nodes/${n.id}` : "nodes",
                n ? "PUT" : "POST",
                {
                  ...rest,
                  tags: tags
                    .split(",")
                    .map((x) => x.trim())
                    .filter(Boolean),
                  traffic_limit: Math.round(limit * gb),
                  traffic_multiplier: multiplier,
                  expire_at: expireAt,
                },
              ),
            );
          } catch (e) {
            toast.error((e as Error).message);
          }
        },
      )}
    >
      {(
        [
          "name",
          "host",
          "tags",
          "limit",
          "multiplier",
          "reset_day",
          "expire_at",
          "remark",
        ] as const
      ).map((k) => {
        const numeric = ["limit", "multiplier", "reset_day"].includes(k);
        return (
          <Label key={k}>
            {t(k)}
            <Input
              className={k === "host" ? "font-mono" : ""}
              type={numeric ? "number" : k === "expire_at" ? "date" : "text"}
              min={numeric ? 0 : undefined}
              max={k === "reset_day" ? 31 : undefined}
              step={k === "reset_day" ? 1 : numeric ? "any" : undefined}
              {...register(k, { valueAsNumber: numeric })}
              aria-invalid={!!errors[k]}
            />
            {errors[k] &&
              k !== "tags" &&
              k !== "remark" &&
              k !== "expire_at" && (
                <span role="alert">{t(`validation.${k}`)}</span>
              )}
          </Label>
        );
      })}
      <fieldset className="nodeAccessField">
        <legend>{t("hostAccess.role")}</legend>
        <div className="segmented">
          {roles.map((value) => (
            <button
              type="button"
              key={value}
              aria-pressed={role === value}
              onClick={() =>
                setValue("node_role", value, { shouldDirty: true })
              }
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
              onClick={() =>
                setValue("access_mode", value, { shouldDirty: true })
              }
            >
              {t(`hostAccess.modes.${value}`)}
            </button>
          ))}
        </div>
        <small>{t(`hostAccess.hints.${mode}`)}</small>
      </fieldset>
      <Label className="row">
        <Switch {...register("enabled")} />
        {t("enabled")}
      </Label>
      <footer className="formActions">
        {onCancel && (
          <Button disabled={isSubmitting} onClick={onCancel}>
            {t("cancel")}
          </Button>
        )}
        <Button type="submit" className="primary" disabled={isSubmitting}>
          {t("save")}
        </Button>
      </footer>
    </form>
  );
}
