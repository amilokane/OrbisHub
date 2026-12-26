import { useMutation } from "@tanstack/react-query";
import {
  ChevronDown,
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
  ApiError,
  type BackupCapacity,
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

type FileError = "extension" | "size" | "format";

interface BackupPreview {
  file: File;
  encrypted?: boolean;
  hubPublicURL: string;
  exportedAt?: Date;
  version?: string;
  counts?: Record<string, number>;
  missing?: string[];
  overwritten?: Record<string, number>;
}

type ScheduleDraft = Pick<
  BackupScheduleConfig,
  | "enabled"
  | "interval"
  | "retention"
  | "passphrase"
  | "target_local"
  | "target_telegram"
>;

function defaultSchedule(cfg?: BackupScheduleConfig): ScheduleDraft {
  return {
    enabled: cfg?.enabled ?? false,
    interval: cfg?.interval === "weekly" ? "weekly" : "daily",
    retention: cfg?.retention || 7,
    passphrase: "",
    target_local: cfg?.target_local ?? true,
    target_telegram: cfg?.target_telegram ?? false,
  };
}

function CapacityNotice({ capacity }: { capacity?: BackupCapacity }) {
  const { t } = useTranslation();
  const size = capacity?.json_bytes ?? 0;
  if (!capacity?.limit_exceeded && size < 48 * 1024 * 1024) return null;
  const table = capacity?.largest_table ?? "";
  return (
    <div className="backupDetails" aria-live="polite">
      <strong>
        {capacity?.limit_exceeded
          ? t("backupSettings.tooLarge")
          : t("backupSettings.nearLimit", {
              size: (size / 1024 ** 2).toFixed(1),
              table: t(`backupSettings.tables.${table}`, table),
              tableSize: bytes(capacity?.largest_table_bytes ?? 0),
            })}
      </strong>
      <p className="backupNotice">{t("backupSettings.sqliteSnapshot")}</p>
    </div>
  );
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
  const [exportCapacity, setExportCapacity] = useState<BackupCapacity>();
  const [restoring, setRestoring] = useState(false);

  const [schedDraft, setSchedDraft] = useState<Partial<ScheduleDraft>>({});
  const [retentionText, setRetentionText] = useState<string | null>(null);
  const savedSchedule = defaultSchedule(settings?.backup_schedule);
  const schedule = { ...savedSchedule, ...schedDraft };
  const parsed = Number.parseInt(retentionText ?? "", 10);
  const retention = Number.isFinite(parsed)
    ? Math.min(90, Math.max(1, parsed))
    : schedule.retention;
  const changes = Object.fromEntries(
    Object.entries({ ...schedDraft, retention }).filter(
      ([key, value]) => value !== savedSchedule[key as keyof ScheduleDraft],
    ),
  );
  const schedDirty = Object.keys(changes).length > 0;
  const patchSchedule = (patch: Partial<ScheduleDraft>) =>
    setSchedDraft((current) => {
      const updated = { ...current, ...patch };
      for (const key of Object.keys(updated) as (keyof ScheduleDraft)[]) {
        if (updated[key] === savedSchedule[key]) delete updated[key];
      }
      return updated;
    });

  useEffect(() => {
    onDirtyChange?.(schedDirty);
    return () => onDirtyChange?.(false);
  }, [schedDirty, onDirtyChange]);

  const snapshots = useResource<BackupSnapshot[]>("backup/snapshots");
  const snapshotItems = snapshots.data ?? [];

  const saveSchedule = useMutation({
    mutationFn: (patch: Partial<ScheduleDraft>) =>
      api<Settings>("settings", "PUT", { backup_schedule: patch }),
    onSuccess: (updated) => {
      client.setQueryData(["settings"], updated);
      setSchedDraft({});
      setRetentionText(null);
      toast.success(t("saved"));
    },
    onError: (e) => toast.error(e.message),
  });
  const scheduleLocked = !settings || saveSchedule.isPending;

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

  async function validateFile(file: File, passphrase?: string) {
    setRestoring(true);
    try {
      const result = await restoreBackup(
        file,
        passphrase,
        settings?.backup_passphrase_base64,
        true,
      );
      if (selectedFile.current !== file) return;
      setPreview({
        file,
        encrypted: !!passphrase,
        hubPublicURL: result.hub_public_url ?? "",
        version: result.app_version,
        exportedAt: result.exported_at
          ? new Date(result.exported_at)
          : undefined,
        ...result,
      });
    } catch (err) {
      if (selectedFile.current === file)
        toast.error(err instanceof Error ? err.message : t("failed"));
    } finally {
      if (selectedFile.current === file) setRestoring(false);
    }
  }
  async function selectFile(file: File) {
    selectedFile.current = file;
    setRestoring(false);
    setFilename(file.name);
    setError(null);
    setPreview(null);
    setConfirmed(false);
    setRestorePassphrase("");
    if (!file.name.toLowerCase().endsWith(".json")) {
      setError("extension");
      return;
    }
    if (file.size > 86 * 1024 * 1024) {
      setError("size");
      return;
    }
    try {
      const raw = JSON.parse(await file.text());
      if (selectedFile.current !== file) return;
      if (raw?.format === "orbishub-backup-encrypted") {
        setPreview({ file, encrypted: true, hubPublicURL: "" });
        return;
      }
      if (file.size > 64 * 1024 * 1024) {
        setError("size");
        return;
      }
      await validateFile(file);
    } catch {
      if (selectedFile.current === file) setError("format");
    }
  }

  async function exportFile() {
    setExporting(true);
    setExportCapacity(undefined);
    try {
      const capacity = await downloadBackup(
        exportPassphrase,
        settings?.backup_passphrase_base64,
      );
      setExportCapacity(capacity);
    } catch (err) {
      if (err instanceof ApiError && err.code === "backup_too_large") {
        setExportCapacity({ limit_exceeded: true });
        return;
      }
      toast.error(err instanceof Error ? err.message : t("failed"));
    } finally {
      setExporting(false);
    }
  }

  async function restore() {
    if (!preview?.counts || !confirmed || restoring) return;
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
      setExportCapacity(undefined);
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
  const showScheduleBody = schedule.enabled || schedDirty;

  return (
    <div className="settingsStack">
      {/* Primary 2-Column Workbench: Export & Restore */}
      <div className="settingsTwoCol">
        <SectionCard
          icon={<Download size={15} />}
          title={t("backupSettings.exportTitle")}
          description={t("backupSettings.exportDescription")}
          bodyClassName="backupPanelBody"
        >
          <div className="settingsFieldBlock">
            <Label htmlFor="backup-export-pass">
              {t("backupSettings.schedule.passphrase")}
            </Label>
            <Input
              id="backup-export-pass"
              type="password"
              autoComplete="new-password"
              placeholder={t("backupSettings.exportPassphrasePlaceholder")}
              value={exportPassphrase}
              onChange={(e) => setExportPassphrase(e.target.value)}
              disabled={exporting || restoring}
            />
          </div>
          <CapacityNotice capacity={exportCapacity} />
          <div className="backupCardFoot">
            <Button
              className="primary sm"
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
        </SectionCard>

        <SectionCard
          icon={<FileUp size={15} />}
          title={t("backupSettings.restoreTitle")}
          description={t("backupSettings.restoreDescription")}
          bodyClassName="backupPanelBody"
        >
          <label className="backupPicker" data-dragging={dragging}>
            <FileUp size={19} aria-hidden="true" />
            <span>
              <strong>{filename || t("backupSettings.choose")}</strong>
              <small id="backup-file-hint">
                {t("backupSettings.fileHint")}
              </small>
            </span>
            <input
              type="file"
              accept=".json"
              disabled={restoring}
              aria-label={t("backupSettings.choose")}
              aria-invalid={!!error}
              aria-describedby={
                error
                  ? "backup-file-error backup-file-hint"
                  : "backup-file-hint"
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
                <div className="settingsFieldBlock">
                  <Label htmlFor="backup-restore-pass">
                    {t("backupSettings.restorePassphrase")}
                  </Label>
                  <Input
                    id="backup-restore-pass"
                    type="password"
                    autoComplete="current-password"
                    value={restorePassphrase}
                    placeholder={t(
                      "backupSettings.restorePassphrasePlaceholder",
                    )}
                    disabled={restoring}
                    onChange={(e) => {
                      setRestorePassphrase(e.target.value);
                      setConfirmed(false);
                      setPreview({
                        ...preview,
                        counts: undefined,
                        missing: undefined,
                        overwritten: undefined,
                      });
                    }}
                  />
                  {!preview.counts && (
                    <Button
                      disabled={restoring || !restorePassphrase.trim()}
                      onClick={() =>
                        validateFile(preview.file, restorePassphrase)
                      }
                    >
                      {t("backupSettings.preview")}
                    </Button>
                  )}
                </div>
              ) : null}
              {preview.counts && (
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
                    {Object.entries(preview.counts).map(([table, total]) => (
                      <div key={table}>
                        <dt>{t(`backupSettings.tables.${table}`, table)}</dt>
                        <dd>{total.toLocaleString(i18n.language)}</dd>
                      </div>
                    ))}
                  </dl>
                  {preview.missing?.length ? (
                    <p>
                      {t("backupSettings.missing")}{" "}
                      {preview.missing
                        .map((k) => t(`backupSettings.tables.${k}`, k))
                        .join(", ")}
                    </p>
                  ) : null}
                  {preview.overwritten &&
                    Object.keys(preview.overwritten).length > 0 && (
                      <p>
                        {t("backupSettings.overwritten")}{" "}
                        {Object.entries(preview.overwritten)
                          .map(([k, v]) => `${k} (${v})`)
                          .join(", ")}
                      </p>
                    )}
                </>
              )}
              <p className="backupNotice">
                <Info size={15} aria-hidden="true" />
                <span>{t("backupSettings.warning")}</span>
              </p>
              <label className="backupConfirm">
                <input
                  type="checkbox"
                  checked={confirmed}
                  disabled={restoring || !preview.counts}
                  onChange={(event) => setConfirmed(event.target.checked)}
                />
                <span>{t("backupSettings.agree")}</span>
              </label>
              <div className="backupCardFoot">
                <Button
                  className="backupRestore sm"
                  disabled={
                    !confirmed ||
                    !preview.counts ||
                    restoring ||
                    (preview.encrypted && !restorePassphrase.trim())
                  }
                  onClick={restore}
                >
                  <RotateCcw size={14} aria-hidden="true" />
                  {t(
                    restoring
                      ? "backupSettings.restoring"
                      : "backupSettings.restore",
                  )}
                </Button>
              </div>
            </div>
          )}
        </SectionCard>
      </div>

      {/* Slim Auto-Backup Row (Collapsed to a single bar when disabled) */}
      <SectionCard
        icon={<Clock size={15} />}
        title={t("backupSettings.schedule.title")}
        description={t("backupSettings.schedule.desc")}
        actions={
          <div className="row wrap">
            {savedStatus?.last_run_at ? (
              <Badge
                className={
                  savedStatus.last_status === "ok" ? "success" : "danger"
                }
              >
                {savedStatus.last_status === "ok"
                  ? t("backupSettings.schedule.statusOk")
                  : t("backupSettings.schedule.statusFailed")}
                {" · "}
                {new Date(savedStatus.last_run_at * 1000).toLocaleDateString(
                  i18n.language,
                )}
              </Badge>
            ) : null}
            {schedule.enabled && (
              <Button
                className="subtle sm"
                disabled={runNow.isPending || scheduleLocked || schedDirty}
                onClick={() => runNow.mutate()}
              >
                <Play size={13} aria-hidden="true" />
                {t(
                  runNow.isPending
                    ? "loading"
                    : "backupSettings.schedule.runNow",
                )}
              </Button>
            )}
            <Switch
              aria-label={t("backupSettings.schedule.enable")}
              disabled={scheduleLocked}
              checked={schedule.enabled}
              onChange={(e) => patchSchedule({ enabled: e.target.checked })}
            />
          </div>
        }
      >
        <CapacityNotice capacity={savedStatus?.last_capacity} />
        {showScheduleBody || snapshotItems.length > 0 ? (
          <>
            {showScheduleBody && (
              <form
                className="backupScheduleForm"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (!scheduleLocked && schedDirty)
                    saveSchedule.mutate(changes);
                }}
              >
                {savedStatus?.last_error &&
                  !savedStatus.last_capacity?.limit_exceeded && (
                    <p className="settingsFieldError" role="alert">
                      {savedStatus.last_error}
                    </p>
                  )}

                <div className="backupScheduleGrid">
                  <div className="settingsFieldBlock">
                    <Label htmlFor="backup-interval">
                      {t("backupSettings.schedule.interval")}
                    </Label>
                    <Select
                      id="backup-interval"
                      disabled={scheduleLocked}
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
                  </div>
                  <div className="settingsFieldBlock">
                    <Label htmlFor="backup-retention">
                      {t("backupSettings.schedule.retention")}
                    </Label>
                    <Input
                      id="backup-retention"
                      type="number"
                      min={1}
                      max={90}
                      disabled={scheduleLocked}
                      value={retentionText ?? String(schedule.retention)}
                      onChange={(e) => setRetentionText(e.target.value)}
                      onBlur={() => {
                        setRetentionText(null);
                        if (retention !== schedule.retention)
                          patchSchedule({ retention });
                      }}
                    />
                  </div>
                  <div className="settingsFieldBlock">
                    <div className="settingsFieldHead">
                      <Label htmlFor="backup-sched-pass">
                        {t("backupSettings.schedule.passphrase")}
                      </Label>
                      {savedStatus?.passphrase_configured && (
                        <Badge className="success">
                          <Lock size={11} aria-hidden="true" />
                          {t("backupSettings.schedule.encrypted")}
                        </Badge>
                      )}
                    </div>
                    <Input
                      id="backup-sched-pass"
                      type="password"
                      autoComplete="new-password"
                      disabled={scheduleLocked}
                      value={schedule.passphrase}
                      placeholder={
                        savedStatus?.passphrase_configured
                          ? t("backupSettings.schedule.passphraseKeep")
                          : t("backupSettings.exportPassphrasePlaceholder")
                      }
                      onChange={(e) =>
                        patchSchedule({ passphrase: e.target.value })
                      }
                    />
                  </div>
                </div>

                <div className="backupTargetsRow">
                  <Label className="backupTargetToggle">
                    <Switch
                      disabled={scheduleLocked}
                      checked={schedule.target_local}
                      onChange={(e) =>
                        patchSchedule({ target_local: e.target.checked })
                      }
                    />
                    <span>{t("backupSettings.schedule.targetLocal")}</span>
                  </Label>
                  <Label className="backupTargetToggle">
                    <Switch
                      disabled={scheduleLocked}
                      checked={schedule.target_telegram}
                      onChange={(e) =>
                        patchSchedule({ target_telegram: e.target.checked })
                      }
                    />
                    <span>{t("backupSettings.schedule.targetTelegram")}</span>
                  </Label>
                  {savedStatus?.target_webdav && (
                    <Badge className="info">
                      {t("backupSettings.schedule.targetWebdav")}
                    </Badge>
                  )}
                </div>

                {schedule.target_telegram &&
                  !schedule.passphrase.trim() &&
                  !savedStatus?.passphrase_configured && (
                    <p role="alert" className="settingsFieldError">
                      {t("backupSettings.telegramEncryption")}
                    </p>
                  )}

                <UnsavedBar
                  dirty={schedDirty}
                  busy={scheduleLocked}
                  onDiscard={() => {
                    setSchedDraft({});
                    setRetentionText(null);
                  }}
                />
              </form>
            )}

            {snapshotItems.length > 0 && (
              <details
                className="backupSnapshotsDisclosure"
                open={showScheduleBody || undefined}
              >
                <summary className="backupSnapshotsSummary">
                  <span className="row">
                    <HardDrive size={14} aria-hidden="true" />
                    <span>
                      {t("backupSettings.snapshots.title")} (
                      {snapshotItems.length})
                    </span>
                  </span>
                  <span className="row">
                    <Button
                      className="ghost sm"
                      disabled={snapshots.isFetching}
                      onClick={(e) => {
                        e.preventDefault();
                        void snapshots.refetch();
                      }}
                    >
                      <RefreshCw size={12} aria-hidden="true" />
                      {t("refresh")}
                    </Button>
                    <ChevronDown size={14} aria-hidden="true" />
                  </span>
                </summary>
                <ul className="backupSnapshotList">
                  {snapshotItems.map((snap) => (
                    <li key={snap.name} className="backupSnapshotItem">
                      <div className="backupSnapshotInfo">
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
                        className="ghost sm"
                        onClick={() =>
                          void downloadBackupSnapshot(snap.name).catch((e) =>
                            toast.error(
                              e instanceof Error ? e.message : t("failed"),
                            ),
                          )
                        }
                      >
                        <Download size={13} aria-hidden="true" />
                        {t("backupSettings.snapshots.download")}
                      </Button>
                    </li>
                  ))}
                </ul>
              </details>
            )}
          </>
        ) : null}
      </SectionCard>
    </div>
  );
}
