import {
  Activity,
  Bell,
  BellRing,
  Bot,
  CalendarClock,
  CheckCircle2,
  ChevronDown,
  Eye,
  EyeOff,
  Gauge,
  Globe,
  History,
  RefreshCw,
  Send,
  ServerOff,
  ShieldAlert,
  Tv,
  Users,
  XCircle,
} from "lucide-react";
import { useEffect, useState } from "react";
import { Controller, useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type NotificationLog,
  type Settings,
  type TelegramConfig,
  api,
  client,
  useResource,
} from "../../api";
import { SectionCard, UnsavedBar } from "../../components/common";
import {
  Badge,
  Button,
  Input,
  Label,
  Skeleton,
  SlideDrawer,
  Switch,
} from "../../components/ui";
import "./telegram.css";

const logPath = "notifications/logs?limit=50";

const coreRuleMeta = [
  { key: "host_offline", icon: ServerOff },
  { key: "latency_alert", icon: Activity },
  { key: "quota_alert", icon: Gauge },
  { key: "expiry_alert", icon: CalendarClock },
] as const;

const extraRuleMeta = [
  { key: "ddns_alert", icon: Globe },
  { key: "cert_alert", icon: ShieldAlert },
  { key: "ip_burst_alert", icon: Users },
  { key: "unlock_alert", icon: Tv },
] as const;

const allRuleMeta = [...coreRuleMeta, ...extraRuleMeta] as const;

const eventTypes = [
  "host_offline",
  "host_online",
  "latency_alert",
  "quota_alert",
  "expiry_alert",
  "ddns_change",
  "ddns_error",
  "cert_renew_failed",
  "ip_burst_alert",
  "unlock_alert",
  "test",
] as const;

const thresholds = [
  { name: "cooldown_minutes", min: 1, max: 1440, unit: "minutes" },
  { name: "latency_threshold_ms", min: 10, max: undefined, unit: "ms" },
  { name: "loss_threshold_pct", min: 1, max: 100, unit: "percent" },
  { name: "quota_threshold_pct", min: 1, max: 100, unit: "percent" },
] as const;

function NotificationLogsDrawer({ onClose }: { onClose: () => void }) {
  const { t, i18n } = useTranslation();
  const [statusFilter, setStatusFilter] = useState<"all" | "sent" | "failed">(
    "all",
  );
  const logs = useResource<NotificationLog[]>(logPath);
  const time = new Intl.DateTimeFormat(i18n.language, {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });

  const rows = logs.data ?? [];
  const sentCount = rows.filter((r) => r.status === "sent").length;
  const failedCount = rows.length - sentCount;
  const filtered =
    statusFilter === "all"
      ? rows
      : rows.filter((r) => r.status === statusFilter);

  return (
    <SlideDrawer
      title={t("telegramSettings.logs")}
      subtitle={t("telegramSettings.logsHint")}
      width={680}
      onClose={onClose}
    >
      <div className="tgDrawerContent">
        <div className="tgLogControls">
          {rows.length > 0 && (
            <fieldset
              className="segmented"
              aria-label={t("telegramSettings.columns.status")}
            >
              {(
                [
                  ["all", rows.length],
                  ["sent", sentCount],
                  ["failed", failedCount],
                ] as const
              ).map(([key, count]) => (
                <button
                  type="button"
                  key={key}
                  aria-pressed={statusFilter === key}
                  onClick={() => setStatusFilter(key)}
                >
                  {key === "all"
                    ? t("telegramSettings.filterAll")
                    : t(`telegramSettings.${key}`)}
                  <span className="tgSegCount">{count}</span>
                </button>
              ))}
            </fieldset>
          )}
          <Button
            className="subtle sm"
            disabled={logs.isFetching}
            onClick={() => void logs.refetch()}
          >
            <RefreshCw size={13} aria-hidden="true" />
            {t("refresh")}
          </Button>
        </div>

        {logs.error && (
          <p className="settingsFieldError" role="alert">
            {t("telegramSettings.logsError", { detail: logs.error.message })}
          </p>
        )}
        {logs.isPending && <Skeleton />}
        {logs.data &&
          (filtered.length > 0 ? (
            <div className="tgLogScroll">
              <table className="tgLogTable">
                <thead>
                  <tr>
                    {(
                      ["time", "event", "target", "status", "summary"] as const
                    ).map((field) => (
                      <th scope="col" key={field}>
                        {t(`telegramSettings.columns.${field}`)}
                      </th>
                    ))}
                  </tr>
                </thead>
                <tbody>
                  {filtered.map((log) => {
                    const event = eventTypes.find(
                      (key) => key === log.event_type,
                    );
                    return (
                      <tr key={log.id}>
                        <td>
                          <time
                            dateTime={new Date(
                              log.created_at * 1000,
                            ).toISOString()}
                          >
                            {time.format(log.created_at * 1000)}
                          </time>
                        </td>
                        <td>
                          <Badge>
                            {event
                              ? t(`telegramSettings.events.${event}`)
                              : log.event_type}
                          </Badge>
                        </td>
                        <td className="font-mono tgTargetCell">
                          {log.target_key}
                        </td>
                        <td>
                          <Badge
                            className={
                              log.status === "sent"
                                ? "telegramSent"
                                : "telegramFailed"
                            }
                          >
                            {log.status === "sent" ? (
                              <CheckCircle2 size={12} aria-hidden="true" />
                            ) : (
                              <XCircle size={12} aria-hidden="true" />
                            )}
                            {t(`telegramSettings.${log.status}`)}
                          </Badge>
                        </td>
                        <td>
                          <strong>{log.title}</strong>
                          <div className="tgLogSummary">{log.message}</div>
                          {log.error && (
                            <div className="tgLogError">{log.error}</div>
                          )}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="tgLogEmpty">
              <Bell size={18} aria-hidden="true" />
              <p>{t("telegramSettings.empty")}</p>
            </div>
          ))}
      </div>
    </SlideDrawer>
  );
}

export function TelegramSettingsTab({
  settings,
  onDirtyChange,
}: { settings: Settings; onDirtyChange?: (dirty: boolean) => void }) {
  const { t } = useTranslation();
  const [visible, setVisible] = useState(false);
  const [testing, setTesting] = useState(false);
  const [logsOpen, setLogsOpen] = useState(false);
  const {
    register,
    control,
    watch,
    getValues,
    handleSubmit,
    reset,
    formState: { isDirty, isSubmitting },
  } = useForm<TelegramConfig>({
    values: settings.telegram,
    resetOptions: { keepDirtyValues: true },
  });

  useEffect(() => {
    onDirtyChange?.(isDirty);
    return () => onDirtyChange?.(false);
  }, [isDirty, onDirtyChange]);

  const enabled = watch("enabled");
  const watchedEvents = watch("events");
  const tokenConfigured = !!settings.telegram.bot_token_configured;
  const canTest =
    (!!watch("bot_token")?.trim() || tokenConfigured) &&
    !!watch("chat_id")?.trim();
  const activeRuleCount = allRuleMeta.filter(
    (r) => watchedEvents?.[r.key],
  ).length;
  const anyExtraRuleEnabled = extraRuleMeta.some(
    (r) => settings.telegram.events?.[r.key],
  );

  async function test() {
    const { bot_token, chat_id, api_base } = getValues();
    setTesting(true);
    try {
      await api("notifications/test", "POST", { bot_token, chat_id, api_base });
      toast.success(t("telegramSettings.tested"));
    } catch (error) {
      toast.error(
        t("telegramSettings.testError", { detail: (error as Error).message }),
      );
    } finally {
      void client.invalidateQueries({ queryKey: [logPath] });
      setTesting(false);
    }
  }

  async function save(telegram: TelegramConfig) {
    try {
      const updated = await api<Settings>("settings", "PUT", { telegram });
      client.setQueryData(["settings"], updated);
      reset(updated.telegram);
      toast.success(t("saved"));
    } catch (error) {
      toast.error((error as Error).message);
    }
  }

  function renderRuleRow(rule: (typeof allRuleMeta)[number]) {
    const Icon = rule.icon;
    const checked = !!watchedEvents?.[rule.key];
    return (
      <label
        htmlFor={`tg-event-${rule.key}`}
        key={rule.key}
        className="tgRuleRow"
        data-checked={checked}
      >
        <Icon size={15} className="tgRuleIcon" aria-hidden="true" />
        <span className="tgRuleText">
          <strong>{t(`telegramSettings.ruleLabels.${rule.key}`)}</strong>
          <small>{t(`telegramSettings.ruleHints.${rule.key}`)}</small>
        </span>
        <Switch
          id={`tg-event-${rule.key}`}
          role="switch"
          disabled={isSubmitting}
          {...register(`events.${rule.key}`)}
        />
      </label>
    );
  }

  return (
    <form className="settingsStack settingsForm" onSubmit={handleSubmit(save)}>
      {/* Flat Top Status & Action Bar */}
      <div className="settingsHeadBar">
        <div className="settingsHeadLeft">
          <span
            className="settingsStatusDot"
            data-tone={enabled ? "success" : undefined}
            aria-hidden="true"
          />
          <strong>
            {t(
              enabled
                ? "telegramSettings.statusActive"
                : "telegramSettings.statusPaused",
            )}
          </strong>
          <span className="settingsHeadMeta">
            {t("telegramSettings.activeRulesCount", {
              active: activeRuleCount,
              total: allRuleMeta.length,
            })}
          </span>
        </div>
        <div className="settingsHeadActions">
          <Button className="ghost sm" onClick={() => setLogsOpen(true)}>
            <History size={14} aria-hidden="true" />
            {t("telegramSettings.logs")}
          </Button>
          <Button
            className="subtle sm"
            disabled={!canTest || testing || isSubmitting}
            onClick={test}
          >
            <Send size={13} aria-hidden="true" />
            {t(testing ? "telegramSettings.testing" : "telegramSettings.test")}
          </Button>
        </div>
      </div>

      {/* Single-Layer 2-Column Layout: Bot Config + Alert Rules */}
      <div className="settingsTwoCol">
        <SectionCard
          icon={<Bot size={15} />}
          title={t("telegramSettings.bot")}
          description={t("telegramSettings.botHint")}
        >
          <div className="tgFieldStack">
            <label htmlFor="tg-enable" className="tgFlatSwitchRow">
              <span className="settingsSwitchText">
                <strong>{t("telegramSettings.enable")}</strong>
                <small>{t("telegramSettings.enableDesc")}</small>
              </span>
              <Switch
                id="tg-enable"
                role="switch"
                disabled={isSubmitting}
                {...register("enabled")}
              />
            </label>

            <div className="settingsFieldBlock">
              <div className="settingsFieldHead">
                <Label htmlFor="telegram-token">
                  {t("telegramSettings.token")}
                </Label>
                {tokenConfigured && (
                  <Badge className="success">
                    {t("telegramSettings.tokenSavedBadge")}
                  </Badge>
                )}
              </div>
              <div className="tgTokenWrap">
                <Input
                  className="font-mono"
                  id="telegram-token"
                  autoComplete="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  placeholder={
                    tokenConfigured
                      ? t("telegramSettings.tokenConfiguredPlaceholder")
                      : "123456789:ABCdefGHIjklMNO..."
                  }
                  required={enabled && !tokenConfigured}
                  disabled={isSubmitting}
                  type={visible ? "text" : "password"}
                  {...register("bot_token")}
                />
                <Button
                  className="iconBtn ghost"
                  aria-pressed={visible}
                  aria-label={t(
                    visible ? "telegramSettings.hide" : "telegramSettings.show",
                  )}
                  title={t(
                    visible ? "telegramSettings.hide" : "telegramSettings.show",
                  )}
                  onClick={() => setVisible(!visible)}
                >
                  {visible ? <EyeOff size={15} /> : <Eye size={15} />}
                </Button>
              </div>
            </div>

            <div className="settingsFieldBlock">
              <Label htmlFor="telegram-chat">
                {t("telegramSettings.chat")}
              </Label>
              <Input
                id="telegram-chat"
                className="font-mono"
                placeholder="-1001234567890"
                required={enabled}
                disabled={isSubmitting}
                {...register("chat_id")}
              />
            </div>

            <div className="settingsFieldBlock">
              <Label htmlFor="telegram-base">
                {t("telegramSettings.base")}
              </Label>
              <Input
                id="telegram-base"
                type="url"
                className="font-mono"
                placeholder={t("telegramSettings.basePlaceholder")}
                autoCapitalize="none"
                spellCheck={false}
                disabled={isSubmitting}
                {...register("api_base")}
              />
            </div>

            <div className="tgBotCmdSection">
              <label htmlFor="tg-commands" className="tgFlatSwitchRow">
                <span className="settingsSwitchText">
                  <strong>{t("telegramSettings.botCommands")}</strong>
                  <small>{t("telegramSettings.botCommandsDesc")}</small>
                </span>
                <Switch
                  id="tg-commands"
                  role="switch"
                  disabled={isSubmitting}
                  {...register("bot_commands_enabled")}
                />
              </label>

              {watch("bot_commands_enabled") && (
                <div className="settingsFieldBlock">
                  <Label htmlFor="telegram-admins">
                    {t("telegramSettings.adminIDs")}
                  </Label>
                  <Controller
                    control={control}
                    name="admin_user_ids"
                    render={({ field }) => (
                      <Input
                        key={(settings.telegram.admin_user_ids ?? []).join(",")}
                        defaultValue={field.value?.join(", ") ?? ""}
                        ref={field.ref}
                        onBlur={field.onBlur}
                        id="telegram-admins"
                        disabled={isSubmitting}
                        className="font-mono"
                        placeholder="123456789, 987654321"
                        onChange={(e) =>
                          field.onChange([
                            ...new Set(
                              e.target.value.split(/[,，\s]+/).filter(Boolean),
                            ),
                          ])
                        }
                      />
                    )}
                  />
                  <small className="settingsFieldHint">
                    {t("telegramSettings.adminHint")}
                  </small>
                  {!watch("admin_user_ids")?.length && (
                    <p className="settingsFieldError" role="alert">
                      {t("telegramSettings.missingAdmins")}
                    </p>
                  )}
                </div>
              )}
            </div>
          </div>
        </SectionCard>

        <SectionCard
          icon={<BellRing size={15} />}
          title={t("telegramSettings.rules")}
          description={t("telegramSettings.rulesHint")}
          flush
        >
          {/* Connected 4-col hairline threshold bar flush inside card */}
          <div className="tgThresholdStrip">
            {thresholds.map(({ name, min, max, unit }) => (
              <label
                htmlFor={`tg-threshold-${name}`}
                key={name}
                className="tgThresholdCell"
              >
                <span className="tgThresholdLabel">
                  {t(`telegramSettings.thresholds.${name}`)}
                </span>
                <span className="tgThresholdInput">
                  <Input
                    id={`tg-threshold-${name}`}
                    type="number"
                    min={min}
                    max={max}
                    step={1}
                    required
                    disabled={isSubmitting}
                    {...register(name, { valueAsNumber: true })}
                  />
                  <span>{t(`telegramSettings.units.${unit}`)}</span>
                </span>
              </label>
            ))}
          </div>

          {/* Flat 1px divider rule rows (ZERO nested card borders) */}
          <div className="tgRuleList">
            {coreRuleMeta.map((rule) => renderRuleRow(rule))}
          </div>

          <details
            className="tgMoreRules"
            open={anyExtraRuleEnabled || undefined}
          >
            <summary className="tgMoreRulesSummary">
              <span>
                {t("telegramSettings.moreRules")} ({extraRuleMeta.length})
              </span>
              <ChevronDown size={14} aria-hidden="true" />
            </summary>
            <div className="tgRuleList">
              {extraRuleMeta.map((rule) => renderRuleRow(rule))}
            </div>
          </details>
        </SectionCard>
      </div>

      <UnsavedBar
        dirty={isDirty}
        busy={isSubmitting}
        onDiscard={() => reset(settings.telegram)}
      />

      {logsOpen && (
        <NotificationLogsDrawer onClose={() => setLogsOpen(false)} />
      )}
    </form>
  );
}
