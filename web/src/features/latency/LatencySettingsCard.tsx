import {
  Activity,
  ArrowDown,
  ArrowUp,
  Check,
  ChevronDown,
  Plus,
  Trash2,
} from "lucide-react";
import { useEffect } from "react";
import { useRef, useState } from "react";
import { flushSync } from "react-dom";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { z } from "zod";
import { type LatencyTarget, type Settings, api, client } from "../../api";
import { SectionCard } from "../../components/common";
import { ActionMenu } from "../../components/common/ManagementTools";
import { Button, Input, Switch } from "../../components/ui";
import {
  LATENCY_PRESETS,
  RECOMMENDED_PRESET_NAMES,
  targetDisplayName,
} from "./presets";
import "./latency-settings.css";

const maxTargets = 30;
const targetFields = ["name", "host", "port"] as const;
const recommended = RECOMMENDED_PRESET_NAMES.flatMap((name) =>
  LATENCY_PRESETS.filter((p) => p.name === name),
);
const ipv4 = z.ipv4();
const dnsLabel = /^[a-z\d](?:[a-z\d-]{0,61}[a-z\d])?$/i;
const numericHost = /^(?:0x[\da-f]+|\d+)(?:\.(?:0x[\da-f]+|\d+))*$/i;

function validHost(host: string) {
  if (host.includes(":")) {
    if (!/^[\da-f:.]+$/i.test(host)) return false;
    try {
      const canonical = new URL(`http://[${host}]/`).hostname.slice(1, -1);
      return (
        canonical !== "::" &&
        canonical !== "::1" &&
        canonical !== "::ffff:0:0" &&
        !/^::ffff:7f[\da-f]{2}:/.test(canonical)
      );
    } catch {
      return false;
    }
  }
  if (ipv4.safeParse(host).success)
    return !host.startsWith("127.") && host !== "0.0.0.0";
  const dns = host.toLowerCase().replace(/\.$/, "");
  return (
    dns.length <= 253 &&
    dns !== "localhost" &&
    !dns.endsWith(".localhost") &&
    !numericHost.test(dns) &&
    dns.split(".").every((part) => dnsLabel.test(part))
  );
}

type TargetDraft = Omit<LatencyTarget, "port"> & { id: string; port: string };

export function LatencySettingsCard({
  saved,
  onDirtyChange,
}: { saved: LatencyTarget[]; onDirtyChange?: (dirty: boolean) => void }) {
  const { t } = useTranslation();
  const [draft, setDraft] = useState<TargetDraft[] | null>(null);
  const isDirty = draft !== null;
  useEffect(() => {
    onDirtyChange?.(isDirty);
    return () => onDirtyChange?.(false);
  }, [isDirty, onDirtyChange]);
  const [saving, setSaving] = useState(false);
  const [attempted, setAttempted] = useState(false);
  const formRef = useRef<HTMLFormElement>(null);
  const nextId = useRef(0);
  const fieldLabels = {
    name: t("name"),
    host: t("latencySettings.address"),
    port: t("port"),
  };
  const rows =
    draft ??
    saved.map((p) => ({
      ...p,
      id: `saved:${p.name}`,
      port: String(p.port),
    }));
  const names = rows.map((p) => p.name.trim());
  const full = rows.length >= maxTargets;
  const errors = rows.map((row, index) => {
    const name = names[index];
    return {
      name:
        !name || [...name].length > 20
          ? t("latencySettings.nameInvalid")
          : names.indexOf(name) !== names.lastIndexOf(name)
            ? t("latencySettings.duplicate")
            : "",
      host: validHost(row.host.trim()) ? "" : t("latencySettings.hostInvalid"),
      port:
        /^\d+$/.test(row.port) &&
        Number(row.port) >= 1 &&
        Number(row.port) <= 65535
          ? ""
          : t("latencySettings.portInvalid"),
    };
  });

  function change(next: TargetDraft[]) {
    const clean =
      next.length === saved.length &&
      next.every(
        (row, i) =>
          row.name === saved[i].name &&
          row.host === saved[i].host &&
          row.port === String(saved[i].port) &&
          row.enabled === saved[i].enabled,
      );
    setDraft(clean ? null : next);
    if (clean) setAttempted(false);
  }

  function update(index: number, patch: Partial<Omit<TargetDraft, "id">>) {
    change(rows.map((row, i) => (i === index ? { ...row, ...patch } : row)));
  }

  function move(index: number, by: number) {
    const next = [...rows];
    [next[index], next[index + by]] = [next[index + by], next[index]];
    change(next);
  }

  function add(targets: LatencyTarget[]) {
    change([
      ...rows,
      ...targets.map((p) => ({
        ...p,
        id: `new:${nextId.current++}`,
        port: String(p.port),
      })),
    ]);
  }

  async function save() {
    if (!draft || saving) return;
    if (errors.some((error) => error.name || error.host || error.port)) {
      flushSync(() => setAttempted(true));
      formRef.current
        ?.querySelector<HTMLInputElement>('input[aria-invalid="true"]')
        ?.focus();
      return;
    }
    setSaving(true);
    try {
      const updated = await api<Settings>("settings", "PUT", {
        latency_targets: draft.map(({ name, host, port, enabled }) => ({
          name: name.trim(),
          host: host.trim(),
          port: Number(port),
          enabled,
        })),
      });
      client.setQueryData(["settings"], updated);
      setDraft(null);
      setAttempted(false);
      await client.invalidateQueries({ queryKey: ["nodes"] });
      toast.success(t("latencySettings.saved"));
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <SectionCard
      icon={<Activity size={16} />}
      title={t("latencySettings.title")}
      description={t("latencySettings.description")}
      className="latencySettingsCard"
      actions={
        <span className="latencySettingsCount">
          {t("latencySettings.count", { used: rows.length, limit: maxTargets })}
        </span>
      }
    >
      <form
        ref={formRef}
        className="latencySettingsForm"
        aria-label={t("latencySettings.title")}
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          void save();
        }}
      >
        {rows.length === 0 ? (
          <div className="latencySettingsEmpty">
            <p>{t("latencySettings.none")}</p>
            <Button
              className="subtle sm"
              disabled={saving}
              onClick={() => add(recommended)}
            >
              <Plus size={15} aria-hidden="true" />
              {t("latencySettings.recommended", {
                names: recommended
                  .map((p) => targetDisplayName(p.name, t))
                  .join(" / "),
              })}
            </Button>
          </div>
        ) : (
          <table
            className="latencyTargetTable"
            aria-label={t("latencySettings.configured")}
          >
            <thead>
              <tr>
                {targetFields.map((field) => (
                  <th
                    key={field}
                    scope="col"
                    className={`latencyField-${field}`}
                  >
                    {fieldLabels[field]}
                  </th>
                ))}
                <th scope="col" className="latencyField-default">
                  {t("latencySettings.defaultEnabled")}
                </th>
                <th scope="col" className="latencyField-actions">
                  {t("management.actions")}
                </th>
              </tr>
            </thead>
            {rows.map((row, index) => {
              const label =
                targetDisplayName(row.name.trim(), t) || String(index + 1);
              const rowErrors = attempted
                ? targetFields.filter((field) => errors[index][field])
                : [];
              return (
                <tbody key={row.id}>
                  <tr className="latencyTargetRow">
                    {targetFields.map((field) => {
                      const error = attempted && errors[index][field];
                      return (
                        <td key={field} className={`latencyField-${field}`}>
                          <Input
                            name={field}
                            aria-label={fieldLabels[field]}
                            placeholder={fieldLabels[field]}
                            className={
                              field === "name" ? undefined : "font-mono"
                            }
                            inputMode={field === "port" ? "numeric" : undefined}
                            autoCapitalize={
                              field === "host" ? "none" : undefined
                            }
                            spellCheck={false}
                            value={row[field]}
                            disabled={saving}
                            aria-invalid={!!error}
                            aria-describedby={
                              error
                                ? `latency-error-${index}-${field}`
                                : undefined
                            }
                            onChange={(e) =>
                              update(index, { [field]: e.target.value })
                            }
                          />
                        </td>
                      );
                    })}
                    <td className="latencyField-default">
                      <label htmlFor={`latency-default-${index}`}>
                        <Switch
                          id={`latency-default-${index}`}
                          role="switch"
                          checked={row.enabled}
                          disabled={saving}
                          aria-label={t("latencySettings.defaultFor", {
                            name: label,
                          })}
                          onChange={(e) =>
                            update(index, { enabled: e.target.checked })
                          }
                        />
                        <span>{t("latencySettings.defaultEnabled")}</span>
                      </label>
                    </td>
                    <td className="latencyField-actions">
                      <div className="latencyTargetActions">
                        <Button
                          className="ghost iconBtn"
                          disabled={saving || index === 0}
                          aria-label={t("latencySettings.up", { name: label })}
                          title={t("latencySettings.up", { name: label })}
                          onClick={() => move(index, -1)}
                        >
                          <ArrowUp size={15} />
                        </Button>
                        <Button
                          className="ghost iconBtn"
                          disabled={saving || index === rows.length - 1}
                          aria-label={t("latencySettings.down", {
                            name: label,
                          })}
                          title={t("latencySettings.down", { name: label })}
                          onClick={() => move(index, 1)}
                        >
                          <ArrowDown size={15} />
                        </Button>
                        <Button
                          className="ghost iconBtn latencyTargetDelete"
                          disabled={saving}
                          aria-label={t("latencySettings.remove", {
                            name: label,
                          })}
                          title={t("latencySettings.remove", { name: label })}
                          onClick={() =>
                            change(rows.filter((p) => p.id !== row.id))
                          }
                        >
                          <Trash2 size={15} />
                        </Button>
                      </div>
                    </td>
                  </tr>
                  {rowErrors.length > 0 && (
                    <tr className="latencyTargetErrors">
                      <td colSpan={5}>
                        {rowErrors.map((field) => (
                          <span
                            key={field}
                            id={`latency-error-${index}-${field}`}
                          >
                            {errors[index][field]}
                          </span>
                        ))}
                      </td>
                    </tr>
                  )}
                </tbody>
              );
            })}
          </table>
        )}
        <footer className="settingsActions latencySettingsToolbar">
          <div className="latencyToolbarGroup">
            <ActionMenu
              align="start"
              aria-label={t("latencySettings.addPreset")}
              trigger={
                <>
                  {t("latencySettings.addPreset")}
                  <ChevronDown size={14} aria-hidden="true" />
                </>
              }
              groups={[
                LATENCY_PRESETS.map((p) => {
                  const added = names.includes(p.name);
                  const label = targetDisplayName(p.name, t);
                  return {
                    id: p.name,
                    label: added
                      ? t("latencySettings.presetAdded", { name: label })
                      : label,
                    icon: added ? <Check size={14} /> : undefined,
                    disabled: saving || full || added,
                    onSelect: () => add([p]),
                  };
                }),
              ]}
            />
            <Button
              className="sm ghost"
              disabled={saving || full}
              onClick={() => {
                flushSync(() =>
                  add([{ name: "", host: "", port: 80, enabled: true }]),
                );
                formRef.current
                  ?.querySelector<HTMLInputElement>(
                    'tbody:last-of-type input[name="name"]',
                  )
                  ?.focus();
              }}
            >
              <Plus size={15} aria-hidden="true" />{" "}
              {t("latencySettings.custom")}
            </Button>
          </div>
          <div className="latencyToolbarGroup">
            {draft && (
              <Button
                className="sm ghost"
                disabled={saving}
                onClick={() => {
                  setDraft(null);
                  setAttempted(false);
                }}
              >
                {t("settingsUI.discard")}
              </Button>
            )}
            <Button
              className={draft ? "sm primary" : "sm subtle"}
              type="submit"
              disabled={saving || !draft}
            >
              {t(saving ? "loading" : "latencySettings.save")}
            </Button>
          </div>
        </footer>
      </form>
    </SectionCard>
  );
}
