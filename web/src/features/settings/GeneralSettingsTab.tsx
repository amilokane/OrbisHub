import { zodResolver } from "@hookform/resolvers/zod";
import { Monitor, Moon, Sun } from "lucide-react";
import { useEffect } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { z } from "zod";
import { type Settings, api, client } from "../../api";
import { followPublicMount } from "../../appPath";
import { themes } from "../../components/Controls";
import { Button, Card, Input } from "../../components/ui";

const reserved = new Set(
  "api ws assets install healthz login nodes hosts inbounds certificates users templates settings .well-known".split(
    " ",
  ),
);
const url = z
  .string()
  .url()
  .regex(/^https?:\/\//);
const schema = z.object({
  hub_public_url: url
    .regex(/^https?:\/\/[a-zA-Z0-9.\[\]:-]+(\/[a-zA-Z0-9._~%/-]*)?$/)
    .or(z.literal("")),
  sub_path: z
    .string()
    .transform((v) => v.replace(/^\/+|\/+$/g, ""))
    .refine((v) =>
      v
        .split("/")
        .every(
          (s) => /^[\w-][\w.-]*$/.test(s) && !reserved.has(s.toLowerCase()),
        ),
    ),
  github_proxy: z.string().refine((raw) => {
    if (!raw) return true;
    if (
      !/^https:\/\/(?:\[[0-9A-Fa-f:]+\]|[A-Za-z0-9.-]+)(?::\d{1,5})?(?:\/[A-Za-z0-9._~%/-]*)?$/.test(
        raw,
      )
    )
      return false;
    try {
      const parsed = new URL(raw);
      return !!parsed.hostname && parsed.port !== "0";
    } catch {
      return false;
    }
  }),
  default_theme: z.enum(themes),
  traffic_retention_days: z.number().int().nonnegative().safe(),
});
const fields = [
  "hub_public_url",
  "sub_path",
  "github_proxy",
  "default_theme",
  "traffic_retention_days",
] as const;
const themeIcons = { system: Monitor, light: Sun, dark: Moon };
function values(settings: Settings) {
  return {
    hub_public_url: settings.hub_public_url,
    sub_path: settings.sub_path,
    github_proxy: settings.github_proxy,
    default_theme:
      themes.find((theme) => theme === settings.default_theme) ?? "system",
    traffic_retention_days: settings.traffic_retention_days,
  };
}

export function GeneralSettingsTab({
  settings,
  onDirtyChange,
}: { settings: Settings; onDirtyChange?: (dirty: boolean) => void }) {
  const { t } = useTranslation();
  const {
    register,
    handleSubmit,
    reset,
    formState: { dirtyFields, errors, isDirty, isSubmitting },
  } = useForm({
    mode: "onChange",
    resolver: zodResolver(schema),
    values: values(settings),
    resetOptions: { keepDirtyValues: true },
  });
  useEffect(() => {
    onDirtyChange?.(isDirty);
    return () => onDirtyChange?.(false);
  }, [isDirty, onDirtyChange]);
  return (
    <Card className="settingsCard">
      <header className="settingsCardHeader">
        <h2>{t("settingsUI.tabs.general")}</h2>
      </header>
      <form
        className="settingsForm"
        noValidate
        onSubmit={handleSubmit(async (draft) => {
          try {
            const patch = Object.fromEntries(
              fields
                .filter((key) => dirtyFields[key])
                .map((key) => [key, draft[key]]),
            );
            const updated = await api<Settings>("settings", "PUT", patch);
            client.setQueryData(["settings"], updated);
            reset(values(updated));
            onDirtyChange?.(false);
            if (
              followPublicMount(settings.hub_public_url, updated.hub_public_url)
            )
              return;
            toast.success(t("saved"));
          } catch (error) {
            toast.error((error as Error).message);
          }
        })}
      >
        <fieldset disabled={isSubmitting}>
          {fields.map((field) => (
            <div key={field} className="settingsRow">
              <div className="settingsRowLabel">
                {field === "default_theme" ? (
                  <strong id={`${field}-label`}>{t(field)}</strong>
                ) : (
                  <label htmlFor={field}>{t(field)}</label>
                )}
                <p id={`${field}-hint`}>{t(`settingsUI.hints.${field}`)}</p>
              </div>
              <div className="settingsField">
                {field === "default_theme" ? (
                  <div
                    className="settingsThemeSegments"
                    role="radiogroup"
                    aria-labelledby={`${field}-label`}
                    aria-describedby={`${field}-hint`}
                  >
                    {themes.map((theme) => {
                      const Icon = themeIcons[theme];
                      return (
                        <label key={theme}>
                          <input
                            type="radio"
                            value={theme}
                            {...register(field)}
                          />
                          <span>
                            <Icon size={15} aria-hidden="true" />
                            {t(theme)}
                          </span>
                        </label>
                      );
                    })}
                  </div>
                ) : (
                  <Input
                    id={field}
                    className="font-mono"
                    type={
                      field === "traffic_retention_days" ? "number" : "text"
                    }
                    min={field === "traffic_retention_days" ? 0 : undefined}
                    aria-invalid={!!errors[field]}
                    aria-describedby={`${field}-hint${errors[field] ? ` ${field}-error` : ""}`}
                    placeholder={
                      field === "hub_public_url" || field === "github_proxy"
                        ? t(`settingsUI.examples.${field}`)
                        : undefined
                    }
                    {...register(field, {
                      valueAsNumber: field === "traffic_retention_days",
                    })}
                  />
                )}
                {errors[field] && (
                  <p
                    id={`${field}-error`}
                    className="settingsFieldError"
                    role="alert"
                  >
                    {t(field === "sub_path" ? "pathError" : "invalid")}
                  </p>
                )}
              </div>
            </div>
          ))}
        </fieldset>
        <footer className="settingsActions">
          {isDirty && (
            <Button
              className="ghost"
              disabled={isSubmitting}
              onClick={() => reset(values(settings))}
            >
              {t("settingsUI.discard")}
            </Button>
          )}
          <Button
            type="submit"
            className={isDirty ? "primary" : "subtle"}
            disabled={!isDirty || isSubmitting}
          >
            {t("save")}
          </Button>
        </footer>
      </form>
    </Card>
  );
}
