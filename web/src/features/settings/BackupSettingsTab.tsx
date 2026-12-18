import { useMutation } from "@tanstack/react-query";
import {
  Clock,
  Download,
  FileUp,
  HardDrive,
  Info,
  Lock,
  Play,
  RefreshCw,
  RotateCcw,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type BackupScheduleConfig,
  type BackupSnapshot,
  type Settings,
  api,
  bytes,
  client,
  downloadBackup,
  downloadBackupSnapshot,
  restoreBackup,
  useResource,
} from "../../api";
import { followPublicMount } from "../../appPath";
import { SectionCard, UnsavedBar } from "../../components/common";
import {
  Badge,
  Button,
  Input,
  Label,
  Select,
  Switch,
} from "../../components/ui";
import "./backup.css";

const tables = [
  "nodes",
  "node_routes",
  "inbounds",
  "certificates",
  "users",
  "sub_templates",
  "external_nodes",
  "external_subscriptions",
  "relays",
  "policy_groups",
] as const;

type Table = (typeof tables)[number];
type FileError = "extension" | "size" | "format";

interface BackupPreview {
  file: File;
  encrypted?: boolean;
  hubPublicURL: string;
  exportedAt?: Date;
  version?: string;
  counts: { table: Table; total: number }[];
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

async function previewBackup(file: File): Promise<BackupPreview | FileError> {
  if (!file.name.toLowerCase().endsWith(".json")) return "extension";
  if (file.size > 86 * 1024 * 1024) return "size";
  try {
    const backup: unknown = JSON.parse(await file.text());
    if (!isRecord(backup)) return "format";
    if (backup.format === "orbishub-backup-encrypted") {
      return {
        file,
        encrypted: true,
        hubPublicURL: "",
        counts: [],
      };
    }
    if (file.size > 64 * 1024 * 1024) return "size";
    const ver =
      typeof backup.schema_version === "number" ? backup.schema_version : 0;
    if (
      (backup.format !== "orbishub-backup" &&
        backup.format !== "nodahub-backup") ||
      ver < 5 ||
      ver > 9 ||
      !isRecord(backup.data) ||
      !isRecord(backup.data.settings)
    )
      return "format";
    const counts: BackupPreview["counts"] = [];
    for (const table of tables) {
      const rows = backup.data[table];
      if (ver === 5 && table === "node_routes" && rows == null) continue;
      if (
        (table === "external_subscriptions" || table === "policy_groups") &&
        rows == null
      )
        continue;
      if (!Array.isArray(rows)) return "format";
      counts.push({ table, total: rows.length });
    }
    const time =
      typeof backup.exported_at === "string"
        ? Date.parse(backup.exported_at)
        : Number.NaN;
    return {
      file,
      hubPublicURL:
        typeof backup.data.settings.hub_public_url === "string"
          ? backup.data.settings.hub_public_url
          : "",
      exportedAt: Number.isNaN(time) ? undefined : new Date(time),
      version:
        typeof backup.app_version === "string" ? backup.app_version : undefined,
      counts,
    };
  } catch {
    return "format";
  }
}

function defaultSchedule(cfg?: BackupScheduleConfig): BackupScheduleConfig {
  return {
    enabled: cfg?.enabled ?? false,
    interval: cfg?.interval === "weekly" ? "weekly" : "daily",
    retention: cfg?.retention || 7,
    passphrase: "",
    passphrase_configured: cfg?.passphrase_configured,
    target_local: cfg?.target_local ?? true,
    target_telegram: cfg?.target_telegram ?? false,
    target_webdav: cfg?.target_webdav ?? false,
    webdav_url: cfg?.webdav_url ?? "",
    webdav_username: cfg?.webdav_username ?? "",
    webdav_password: "",
    webdav_password_configured: cfg?.webdav_password_configured,
    last_run_at: cfg?.last_run_at,
    last_status: cfg?.last_status,
    last_error: cfg?.last_error,
  };
}

export function BackupSettingsTab({
  hubPublicURL,
  settings,
  onDirtyChange,
}: {
  hubPublicURL?: string;
  settings?: Settings;
  onDirtyChange?: (dirty: boolean) => void;
}) {
  const { t, i18n } = useTranslation();
  const selectedFile = useRef<File | null>(null);
  const [dragging, setDragging] = useState(false);
  const [preview, setPreview] = useState<BackupPreview | null>(null);
  const [error, setError] = useState<FileError | null>(null);
  const [filename, setFilename] = useState("");
  const [confirmed, setConfirmed] = useState(false);
  const [exportPassphrase, setExportPassphrase] = useState("");
  const [restorePassphrase, setRestorePassphrase] = useState("");
  const [exporting, setExporting] = useState(false);
  const [restoring, setRestoring] = useState(false);

  const [schedDraft, setSchedDraft] = useState<BackupScheduleConfig | null>(
    null,
  );
  const [retentionText, setRetentionText] = useState<string | null>(null);
  const schedule = schedDraft ?? defaultSchedule(settings?.backup_schedule);
  const schedDirty = schedDraft !== null || retentionText !== null;
  const patchSchedule = (p: Partial<BackupScheduleConfig>) =>
    setSchedDraft((cur) => ({ ...(cur ?? schedule), ...p }));

  useEffect(() => {
    onDirtyChange?.(schedDirty);
    return () => onDirtyChange?.(false);
  }, [schedDirty, onDirtyChange]);

  const snapshots = useResource<BackupSnapshot[]>("backup/snapshots");

  const saveSchedule = useMutation({
    mutationFn: () => {
      const parsed =
        retentionText !== null
          ? Number.parseInt(retentionText, 10)
          : schedule.retention;
      const retention = Number.isFinite(parsed)
        ? Math.min(90, Math.max(1, parsed))
        : schedule.retention;
      return api<Settings>("settings", "PUT", {
        backup_schedule: { ...schedule, retention },
      });
    },
    onSuccess: (updated) => {
      client.setQueryData(["settings"], updated);
      setSchedDraft(null);
      setRetentionText(null);
      toast.success(t("saved"));
    },
    onError: (e) => toast.error(e.message),
  });

  const runNow = useMutation({
    mutationFn: () =>
      api<{ filename: string; encrypted: boolean; delivered: string[] }>(
        "backup/run",
        "POST",
      ),
    onSettled: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ["backup/snapshots"] }),
        client.invalidateQueries({ queryKey: ["settings"] }),
      ]);
    },
    onSuccess: (res) => {
      toast.success(
        t("backupSettings.schedule.runSuccess", {
          file: res.filename,
          targets: res.delivered.join(", "),
        }),
      );
    },
    onError: (e) => toast.error(e.message),
  });

  async function selectFile(file: File) {
    selectedFile.current = file;
    setFilename(file.name);
    setError(null);
    setPreview(null);
    setConfirmed(false);
    const result = await previewBackup(file);
    if (selectedFile.current !== file) return;
    if (typeof result === "string") setError(result);
    else setPreview(result);
  }

  async function exportFile() {
    setExporting(true);
    try {
      await downloadBackup(
        exportPassphrase,
        settings?.backup_passphrase_base64,
      );
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("failed"));
    } finally {
      setExporting(false);
    }
  }

  async function restore() {
    if (!preview || !confirmed || restoring) return;
    if (preview.encrypted && !restorePassphrase.trim()) {
      toast.error(t("backupSettings.passphraseRequired"));
      return;
    }
    setRestoring(true);
    try {
      const restored = await restoreBackup(
        preview.file,
        preview.encrypted ? restorePassphrase : undefined,
        settings?.backup_passphrase_base64,
      );
      const nextURL =
        restored.hub_public_url ??
        (preview.encrypted ? undefined : preview.hubPublicURL);
      if (nextURL !== undefined && followPublicMount(hubPublicURL, nextURL))
        return;
      selectedFile.current = null;
      setFilename("");
      setPreview(null);
      setConfirmed(false);
      setRestorePassphrase("");
      await client.resetQueries({
        predicate: (query) => query.queryKey[0] !== "auth/me",
      });
      toast.success(t("backupSettings.restored"));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : t("failed"));
    } finally {
      setRestoring(false);
    }
  }

  const savedStatus = settings?.backup_schedule;

  return (
    <div className="settingsStack">
      <SectionCard
        icon={<Download size={16} />}
        title={t("backupSettings.exportTitle")}
        description={t("backupSettings.exportDescription")}
        actions={
          <div className="backupExportControls">
            <Input
              type="password"
              autoComplete="new-password"
              placeholder={t("backupSettings.exportPassphrasePlaceholder")}
              value={exportPassphrase}
              onChange={(e) => setExportPassphrase(e.target.value)}
              disabled={exporting || restoring}
            />
            <Button
              className="sm"
              disabled={exporting || restoring}
              onClick={exportFile}
            >
              <Download size={14} aria-hidden="true" />
              {t(
                exporting
                  ? "backupSettings.exporting"
                  : "backupSettings.download",
              )}
            </Button>
          </div>
        }
      />

      <SectionCard
        icon={<Clock size={16} />}
        title={t("backupSettings.schedule.title")}
        description={t("backupSettings.schedule.desc")}
        actions={
          <div className="row wrap">
            <Button
              className="subtle sm"
              disabled={runNow.isPending || saveSchedule.isPending}
              onClick={() => runNow.mutate()}
            >
              <Play size={13} aria-hidden="true" />
              {t(
                runNow.isPending ? "loading" : "backupSettings.schedule.runNow",
              )}
            </Button>
            <Switch
              aria-label={t("backupSettings.schedule.enable")}
              checked={schedule.enabled}
              onChange={(e) => patchSchedule({ enabled: e.target.checked })}
            />
          </div>
        }
      >
        <form
          className="backupScheduleForm"
          onSubmit={(e) => {
            e.preventDefault();
            saveSchedule.mutate();
          }}
        >
          {savedStatus?.last_run_at ? (
            <div className="backupRunMeta">
              <Clock size={13} aria-hidden="true" />
              <span>
                {t("backupSettings.schedule.lastRun", {
                  time: new Date(savedStatus.last_run_at * 1000).toLocaleString(
                    i18n.language,
                  ),
                })}
              </span>
              <Badge
                className={
                  savedStatus.last_status === "ok" ? "success" : "danger"
                }
              >
                {savedStatus.last_status === "ok"
                  ? t("backupSettings.schedule.statusOk")
                  : t("backupSettings.schedule.statusFailed")}
              </Badge>
              {savedStatus.last_status === "failed" &&
                !!savedStatus.last_success_at && (
                  <span>
                    {t("backupSettings.schedule.lastSuccess", {
                      time: new Date(
                        savedStatus.last_success_at * 1000,
                      ).toLocaleString(i18n.language),
                    })}
                  </span>
                )}
              {savedStatus.enabled && !!savedStatus.next_retry_at && (
                <span>
                  {t("backupSettings.schedule.nextRetry", {
                    time: new Date(
                      savedStatus.next_retry_at * 1000,
                    ).toLocaleString(i18n.language),
                  })}
                </span>
              )}
              {savedStatus.last_error && (
                <small className="backupErrorInline">
                  {savedStatus.last_error}
                </small>
              )}
            </div>
          ) : null}

          <div className="backupScheduleGrid">
            <Label>
              {t("backupSettings.schedule.interval")}
              <Select
                value={schedule.interval}
                onChange={(e) =>
                  patchSchedule({
                    interval: e.target.value as "daily" | "weekly",
                  })
                }
              >
                <option value="daily">
                  {t("backupSettings.schedule.daily")}
                </option>
                <option value="weekly">
                  {t("backupSettings.schedule.weekly")}
                </option>
              </Select>
            </Label>
            <Label>
              {t("backupSettings.schedule.retention")}
              <Input
                type="number"
                min={1}
                max={90}
                value={retentionText ?? String(schedule.retention)}
                onChange={(e) => setRetentionText(e.target.value)}
                onBlur={(e) => {
                  const raw = e.target.value.trim();
                  if (!raw) {
                    setRetentionText(null);
                    return;
                  }
                  const parsed = Number.parseInt(raw, 10);
                  const clamped = Number.isFinite(parsed)
                    ? Math.min(90, Math.max(1, parsed))
                    : schedule.retention;
                  setRetentionText(null);
                  if (clamped !== schedule.retention) {
                    patchSchedule({ retention: clamped });
                  }
                }}
              />
            </Label>
            <Label>
              <span className="row spread">
                <span>{t("backupSettings.schedule.passphrase")}</span>
                {schedule.passphrase_configured && (
                  <Badge className="success">
                    <Lock size={11} aria-hidden="true" />
                    {t("backupSettings.schedule.encrypted")}
                  </Badge>
                )}
              </span>
              <Input
                type="password"
                autoComplete="new-password"
                value={schedule.passphrase}
                placeholder={
                  schedule.passphrase_configured
                    ? t("backupSettings.schedule.passphraseKeep")
                    : t("backupSettings.exportPassphrasePlaceholder")
                }
                onChange={(e) => patchSchedule({ passphrase: e.target.value })}
              />
            </Label>
          </div>

          <div className="backupTargetsRow">
            <Label className="backupTargetToggle">
              <Switch
                checked={schedule.target_local}
                onChange={(e) =>
                  patchSchedule({ target_local: e.target.checked })
                }
              />
              <span>{t("backupSettings.schedule.targetLocal")}</span>
            </Label>
            <Label className="backupTargetToggle">
              <Switch
                checked={schedule.target_telegram}
                onChange={(e) =>
                  patchSchedule({ target_telegram: e.target.checked })
                }
              />
              <span>{t("backupSettings.schedule.targetTelegram")}</span>
            </Label>
            <Label className="backupTargetToggle">
              <Switch
                checked={schedule.target_webdav}
                onChange={(e) =>
                  patchSchedule({ target_webdav: e.target.checked })
                }
              />
              <span>{t("backupSettings.schedule.targetWebdav")}</span>
            </Label>
          </div>

          {schedule.target_telegram &&
            !schedule.passphrase.trim() &&
            !schedule.passphrase_configured && (
              <p role="alert" className="settingsFieldError">
                {t("backupSettings.telegramEncryption")}
              </p>
            )}
          {schedule.target_webdav && (
            <div className="backupScheduleGrid">
              <Label>
                {t("backupSettings.schedule.webdavUrl")}
                <Input
                  type="url"
                  className="font-mono"
                  placeholder="https://dav.example.com/orbishub/"
                  value={schedule.webdav_url}
                  onChange={(e) =>
                    patchSchedule({ webdav_url: e.target.value })
                  }
                />
              </Label>
              <Label>
                {t("backupSettings.schedule.webdavUser")}
                <Input
                  value={schedule.webdav_username}
                  onChange={(e) =>
                    patchSchedule({ webdav_username: e.target.value })
                  }
                />
              </Label>
              <Label>
                {t("backupSettings.schedule.webdavPass")}
                <Input
                  type="password"
                  autoComplete="new-password"
                  value={schedule.webdav_password}
                  placeholder={
                    schedule.webdav_password_configured
                      ? t("backupSettings.schedule.passphraseKeep")
                      : ""
                  }
                  onChange={(e) =>
                    patchSchedule({ webdav_password: e.target.value })
                  }
                />
              </Label>
            </div>
          )}

          <UnsavedBar
            dirty={schedDirty}
            busy={saveSchedule.isPending}
            onDiscard={() => {
              setSchedDraft(null);
              setRetentionText(null);
            }}
          />
        </form>
      </SectionCard>

      <SectionCard
        icon={<HardDrive size={16} />}
        title={t("backupSettings.snapshots.title")}
        description={t("backupSettings.snapshots.desc")}
        actions={
          <Button
            className="subtle sm"
            disabled={snapshots.isFetching}
            onClick={() => void snapshots.refetch()}
          >
            <RefreshCw size={13} aria-hidden="true" />
            {t("refresh")}
          </Button>
        }
      >
        {snapshots.data && snapshots.data.length > 0 ? (
          <ul className="backupSnapshotList">
            {snapshots.data.map((snap) => (
              <li key={snap.name} className="backupSnapshotItem">
                <div className="backupSnapshotInfo">
                  <HardDrive size={15} aria-hidden="true" />
                  <code className="font-mono">{snap.name}</code>
                  {snap.encrypted && (
                    <Badge className="success">
                      <Lock size={11} aria-hidden="true" />
                      AES-256
                    </Badge>
                  )}
                  <small className="muted">
                    {bytes(snap.size)} ·{" "}
                    {new Date(snap.created_at * 1000).toLocaleString(
                      i18n.language,
                    )}
                  </small>
                </div>
                <Button
                  className="subtle sm"
                  onClick={() =>
                    void downloadBackupSnapshot(snap.name).catch((e) =>
                      toast.error(e instanceof Error ? e.message : t("failed")),
                    )
                  }
                >
                  <Download size={13} aria-hidden="true" />
                  {t("backupSettings.snapshots.download")}
                </Button>
              </li>
            ))}
          </ul>
        ) : (
          <p className="muted">{t("backupSettings.snapshots.empty")}</p>
        )}
      </SectionCard>

      <SectionCard
        icon={<FileUp size={16} />}
        title={t("backupSettings.restoreTitle")}
        description={t("backupSettings.restoreDescription")}
      >
        <label className="backupPicker" data-dragging={dragging}>
          <FileUp size={21} aria-hidden="true" />
          <span>
            <strong>{filename || t("backupSettings.choose")}</strong>
            <small id="backup-file-hint">{t("backupSettings.fileHint")}</small>
          </span>
          <input
            type="file"
            accept=".json"
            disabled={restoring}
            aria-label={t("backupSettings.choose")}
            aria-invalid={!!error}
            aria-describedby={
              error ? "backup-file-error backup-file-hint" : "backup-file-hint"
            }
            onChange={(event) => {
              const file = event.currentTarget.files?.[0];
              event.currentTarget.value = "";
              if (file) void selectFile(file);
            }}
            onDragOver={(event) => {
              event.preventDefault();
              setDragging(event.dataTransfer.types.includes("Files"));
            }}
            onDragLeave={() => setDragging(false)}
            onDrop={(event) => {
              event.preventDefault();
              setDragging(false);
              const file = event.dataTransfer.files[0];
              if (file && !restoring) void selectFile(file);
            }}
          />
        </label>
        {error && (
          <p className="backupError" id="backup-file-error" role="alert">
            {t(`backupSettings.errors.${error}`)}
          </p>
        )}
        {preview && (
          <div className="backupDetails">
            <h3>
              {preview.encrypted
                ? t("backupSettings.encryptedPreviewTitle")
                : t("backupSettings.preview")}
            </h3>
            {preview.encrypted ? (
              <div className="backupEncryptedPass">
                <Label>
                  {t("backupSettings.restorePassphrase")}
                  <Input
                    type="password"
                    autoComplete="current-password"
                    value={restorePassphrase}
                    placeholder={t(
                      "backupSettings.restorePassphrasePlaceholder",
                    )}
                    onChange={(e) => setRestorePassphrase(e.target.value)}
                  />
                </Label>
              </div>
            ) : (
              <>
                <dl className="backupMetadata">
                  <div>
                    <dt>{t("backupSettings.exportedAt")}</dt>
                    <dd>
                      {preview.exportedAt?.toLocaleString(i18n.language) ??
                        t("backupSettings.unspecified")}
                    </dd>
                  </div>
                  <div>
                    <dt>{t("version")}</dt>
                    <dd>
                      {preview.version || t("backupSettings.unspecified")}
                    </dd>
                  </div>
                </dl>
                <dl className="backupCounts">
                  {preview.counts.map(({ table, total }) => (
                    <div key={table}>
                      <dt>{t(`backupSettings.tables.${table}`)}</dt>
                      <dd>{total.toLocaleString(i18n.language)}</dd>
                    </div>
                  ))}
                </dl>
              </>
            )}
            <p className="backupNotice">
              <Info size={16} aria-hidden="true" />
              {t("backupSettings.warning")}
            </p>
            <label className="backupConfirm">
              <input
                type="checkbox"
                checked={confirmed}
                disabled={restoring}
                onChange={(event) => setConfirmed(event.target.checked)}
              />
              {t("backupSettings.agree")}
            </label>
          </div>
        )}
        <div className="settingsActions">
          <Button
            className="backupRestore"
            disabled={
              !preview ||
              !confirmed ||
              restoring ||
              (preview.encrypted && !restorePassphrase.trim())
            }
            onClick={restore}
          >
            <RotateCcw size={15} aria-hidden="true" />
            {t(
              restoring ? "backupSettings.restoring" : "backupSettings.restore",
            )}
          </Button>
        </div>
      </SectionCard>
    </div>
  );
}
