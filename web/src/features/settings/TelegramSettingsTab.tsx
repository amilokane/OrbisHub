import { useQuery } from "@tanstack/react-query";
import {
  Activity,
  Bell,
  BellRing,
  Bot,
  CalendarClock,
  CheckCircle2,
  Code2,
  ExternalLink,
  Eye,
  EyeOff,
  Gauge,
  Globe,
  History,
  MessageSquareText,
  RefreshCw,
  Save,
  Send,
  ServerOff,
  ShieldAlert,
  Sparkles,
  Tv,
  Users,
  Webhook,
  XCircle,
} from "lucide-react";
import { Fragment, type ReactNode, useEffect, useMemo, useState } from "react";
import { Controller, useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type BarkConfig,
  type NotificationLog,
  type NotificationPreview,
  type Settings,
  type TelegramConfig,
  type WebhookConfig,
  api,
  client,
  useResource,
} from "../../api";
import { SectionCard, UnsavedBar } from "../../components/common";
import {
  Badge,
  Button,
  Card,
  Input,
  Label,
  Skeleton,
  Switch,
} from "../../components/ui";
import { useDebouncedValue } from "../../hooks/useDebouncedValue";
import "./telegram.css";

const logPath = "notifications/logs?limit=50";

const ruleMeta = [
  { key: "host_offline", icon: ServerOff, tone: "danger" },
  { key: "latency_alert", icon: Activity, tone: "warning" },
  { key: "quota_alert", icon: Gauge, tone: "warning" },
  { key: "expiry_alert", icon: CalendarClock, tone: "info" },
  { key: "ddns_alert", icon: Globe, tone: "info" },
  { key: "cert_alert", icon: ShieldAlert, tone: "danger" },
  { key: "ip_burst_alert", icon: Users, tone: "danger" },
  { key: "unlock_alert", icon: Tv, tone: "warning" },
] as const;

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

function decodeEntities(raw: string): string {
  return raw
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&#34;/g, '"')
    .replace(/&amp;/g, "&");
}

function renderLines(text: string, keyPrefix: string): ReactNode[] {
  const parts = decodeEntities(text).split("\n");
  const out: ReactNode[] = [];
  let seq = 0;
  for (const part of parts) {
    if (seq > 0) out.push(<br key={`${keyPrefix}-br-${seq}`} />);
    if (part === "┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈") {
      out.push(
        <span key={`${keyPrefix}-div-${seq}`} className="tgCardDivider">
          {part}
        </span>,
      );
    } else if (part) {
      out.push(<Fragment key={`${keyPrefix}-t-${seq}`}>{part}</Fragment>);
    }
    seq++;
  }
  return out;
}

// Safe recursive renderer for the strict Telegram HTML subset (b, i, code, blockquote, a).
function renderTelegramHTML(input: string, keyPrefix = "tg"): ReactNode[] {
  const nodes: ReactNode[] = [];
  const tagRe =
    /<(b|i|code|blockquote)>([\s\S]*?)<\/\1>|<a\s+href="([^"]+)">([\s\S]*?)<\/a>/g;
  let lastIndex = 0;
  let seq = 0;
  for (const match of input.matchAll(tagRe)) {
    const start = match.index ?? 0;
    if (start > lastIndex) {
      nodes.push(
        ...renderLines(
          input.slice(lastIndex, start),
          `${keyPrefix}-p-${seq++}`,
        ),
      );
    }
    const key = `${keyPrefix}-n-${seq++}`;
    if (match[1]) {
      const tag = match[1];
      const inner = match[2] ?? "";
      if (tag === "b") {
        nodes.push(<strong key={key}>{renderTelegramHTML(inner, key)}</strong>);
      } else if (tag === "i") {
        nodes.push(<em key={key}>{renderTelegramHTML(inner, key)}</em>);
      } else if (tag === "code") {
        nodes.push(<code key={key}>{decodeEntities(inner)}</code>);
      } else if (tag === "blockquote") {
        const splitIdx = inner.indexOf("\n\n");
        if (splitIdx > 0) {
          const heroPart = inner.slice(0, splitIdx);
          const bodyPart = inner.slice(splitIdx + 2);
          nodes.push(
            <blockquote key={key} className="tgQuote">
              <div className="tgQuoteHero">
                {renderTelegramHTML(heroPart, `${key}-h`)}
              </div>
              <div className="tgQuoteDivider" />
              <div className="tgQuoteBody">
                {renderTelegramHTML(bodyPart, `${key}-b`)}
              </div>
            </blockquote>,
          );
        } else {
          nodes.push(
            <blockquote key={key} className="tgQuote">
              {renderTelegramHTML(inner, key)}
            </blockquote>,
          );
        }
      }
    } else if (match[3] !== undefined) {
      const href = decodeEntities(match[3]);
      const safeHref = /^https?:\/\//i.test(href) ? href : undefined;
      nodes.push(
        <a
          key={key}
          href={safeHref}
          target="_blank"
          rel="noopener noreferrer"
          className="tgPreviewLink"
        >
          {renderTelegramHTML(match[4] ?? "", key)}
        </a>,
      );
    }
    lastIndex = start + match[0].length;
  }
  if (lastIndex < input.length) {
    nodes.push(...renderLines(input.slice(lastIndex), `${keyPrefix}-tail`));
  }
  return nodes;
}

function previewTone(eventType: string): string {
  switch (eventType) {
    case "host_offline":
    case "ddns_error":
    case "cert_renew_failed":
      return "danger";
    case "host_online":
    case "test":
      return "success";
    case "latency_alert":
    case "quota_alert":
    case "expiry_alert":
      return "warning";
    default:
      return "info";
  }
}

function NotificationPreviewCard({
  latencyMs,
  lossPct,
  quotaPct,
}: {
  latencyMs: number;
  lossPct: number;
  quotaPct: number;
}) {
  const { t } = useTranslation();
  const [selected, setSelected] = useState<string>("host_offline");
  const [showSource, setShowSource] = useState(false);

  const safeLat =
    Number.isFinite(latencyMs) && latencyMs >= 10 ? latencyMs : 300;
  const safeLoss =
    Number.isFinite(lossPct) && lossPct >= 1 && lossPct <= 100 ? lossPct : 30;
  const safeQuota =
    Number.isFinite(quotaPct) && quotaPct >= 1 && quotaPct <= 100
      ? quotaPct
      : 80;
  const debouncedLat = useDebouncedValue(safeLat, 250);
  const debouncedLoss = useDebouncedValue(safeLoss, 250);
  const debouncedQuota = useDebouncedValue(safeQuota, 250);

  const previews = useQuery({
    queryKey: [
      "notifications-preview",
      debouncedLat,
      debouncedLoss,
      debouncedQuota,
    ],
    queryFn: () =>
      api<NotificationPreview[]>(
        `notifications/preview?latency_threshold_ms=${debouncedLat}&loss_threshold_pct=${debouncedLoss}&quota_threshold_pct=${debouncedQuota}`,
      ),
    staleTime: 30000,
  });

  const list = previews.data ?? [];
  const active = list.find((item) => item.event_type === selected) ?? list[0];
  const tone = active ? previewTone(active.event_type) : "info";

  return (
    <SectionCard
      headingId="telegram-preview-title"
      icon={<Sparkles size={16} />}
      title={t("telegramSettings.preview.title")}
      description={t("telegramSettings.preview.desc")}
      className="tgPreviewCard"
      actions={
        <Button
          className="ghost sm"
          onClick={() => setShowSource((v) => !v)}
          disabled={!active}
        >
          {showSource ? (
            <MessageSquareText size={14} aria-hidden="true" />
          ) : (
            <Code2 size={14} aria-hidden="true" />
          )}
          {t(
            showSource
              ? "telegramSettings.preview.hideSource"
              : "telegramSettings.preview.showSource",
          )}
        </Button>
      }
    >
      {previews.error && (
        <p className="settingsFieldError" role="alert">
          {t("telegramSettings.preview.error", {
            detail: previews.error.message,
          })}
        </p>
      )}
      {previews.isPending && <Skeleton />}
      {list.length > 0 && active && (
        <div className="tgPreviewBody">
          <div
            className="tgPreviewTabs"
            role="tablist"
            aria-label={t("telegramSettings.preview.title")}
          >
            {list.map((item) => (
              <button
                type="button"
                role="tab"
                key={item.event_type}
                aria-selected={active.event_type === item.event_type}
                className="tgPreviewPill"
                onClick={() => setSelected(item.event_type)}
              >
                {item.label}
              </button>
            ))}
          </div>

          <div className="tgChatStage">
            <div className="tgBubbleStack">
              <article className="tgBubble" data-tone={tone}>
                <header className="tgBubbleHead">
                  <span className="tgBotAvatar" aria-hidden="true">
                    🛰️
                  </span>
                  <div className="tgBotMeta">
                    <strong>{t("telegramSettings.preview.botName")}</strong>
                    <Badge className="info">
                      {t("telegramSettings.preview.formatBadge")}
                    </Badge>
                  </div>
                  {active.badge && (
                    <Badge className="tgEventChip">{active.badge}</Badge>
                  )}
                </header>
                {showSource ? (
                  <pre className="tgBubbleSource">
                    <code>
                      {active.html}
                      {active.buttons?.length
                        ? `\n\n// reply_markup.inline_keyboard\n${JSON.stringify(active.buttons)}`
                        : ""}
                    </code>
                  </pre>
                ) : (
                  <div className="tgBubbleContent">
                    {renderTelegramHTML(active.html, active.event_type)}
                    <span className="tgBubbleTime" aria-hidden="true">
                      20:57
                    </span>
                  </div>
                )}
              </article>

              {!showSource && active.buttons && active.buttons.length > 0 && (
                <div className="tgInlineKeyboard">
                  {active.buttons.map((btn) => (
                    <a
                      key={btn.url + btn.text}
                      href={btn.url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="tgInlineBtn"
                    >
                      <span>{btn.text}</span>
                      <ExternalLink
                        size={11}
                        className="tgInlineArrow"
                        aria-hidden="true"
                      />
                    </a>
                  ))}
                </div>
              )}
            </div>
          </div>
        </div>
      )}
    </SectionCard>
  );
}

function NotificationLogs() {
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
    <SectionCard
      headingId="telegram-log-title"
      icon={<History size={16} />}
      title={t("telegramSettings.logs")}
      description={t("telegramSettings.logsHint")}
      actions={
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
            <RefreshCw size={14} aria-hidden="true" />
            {t("refresh")}
          </Button>
        </div>
      }
    >
      {logs.error && (
        <p className="settingsFieldError" role="alert">
          {t("telegramSettings.logsError", { detail: logs.error.message })}
        </p>
      )}
      {logs.isPending && <Skeleton />}
      {logs.data &&
        (filtered.length > 0 ? (
          <div className="tgLogScroll">
            <table aria-labelledby="telegram-log-title" className="tgLogTable">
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
            <Bell size={20} aria-hidden="true" />
            <p>{t("telegramSettings.empty")}</p>
          </div>
        ))}
    </SectionCard>
  );
}

export function TelegramSettingsTab({
  settings,
  onDirtyChange,
}: { settings: Settings; onDirtyChange?: (dirty: boolean) => void }) {
  const { t } = useTranslation();
  const [visible, setVisible] = useState(false);
  const [testing, setTesting] = useState(false);
  const [channelsDirty, setChannelsDirty] = useState(false);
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
    onDirtyChange?.(isDirty || channelsDirty);
    return () => onDirtyChange?.(false);
  }, [isDirty, channelsDirty, onDirtyChange]);

  const enabled = watch("enabled");
  const watchedEvents = watch("events");
  const watchedCooldown = Number(watch("cooldown_minutes")) || 30;
  const watchedLatency = Number(watch("latency_threshold_ms"));
  const watchedLoss = Number(watch("loss_threshold_pct"));
  const watchedQuota = Number(watch("quota_threshold_pct"));
  const tokenConfigured = !!settings.telegram.bot_token_configured;
  const canTest =
    (!!watch("bot_token")?.trim() || tokenConfigured) &&
    !!watch("chat_id")?.trim();

  const activeRuleCount = ruleMeta.filter((r) => watchedEvents?.[r.key]).length;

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

  return (
    <div className="tgPage">
      <form className="tgFormStack" onSubmit={handleSubmit(save)}>
        {/* Top Status & Quick Action Bar */}
        <Card className="settingsCard tgHeroBar" data-enabled={enabled}>
          <div className="tgHeroLeft">
            <span
              className="tgHeroDot"
              data-active={enabled}
              aria-hidden="true"
            />
            <div className="tgHeroCopy">
              <div className="tgHeroTitleRow">
                <h2>{t("telegramSettings.heroTitle")}</h2>
                <Badge className={enabled ? "success" : ""}>
                  {t(
                    enabled
                      ? "telegramSettings.statusActive"
                      : "telegramSettings.statusPaused",
                  )}
                </Badge>
                {isDirty && (
                  <Badge className="warning">{t("settingsUI.unsaved")}</Badge>
                )}
              </div>
              <p>
                {t("telegramSettings.heroSummary", {
                  active: activeRuleCount,
                  total: ruleMeta.length,
                  cooldown: watchedCooldown,
                })}
              </p>
            </div>
          </div>
          <div className="tgHeroActions">
            <Button
              className="subtle sm"
              disabled={!canTest || testing || isSubmitting}
              onClick={test}
            >
              <Send size={14} aria-hidden="true" />
              {t(
                testing ? "telegramSettings.testing" : "telegramSettings.test",
              )}
            </Button>
            <Button
              type="submit"
              className={isDirty ? "primary sm" : "subtle sm"}
              disabled={!isDirty || isSubmitting || testing}
            >
              <Save size={14} aria-hidden="true" />
              {t(isSubmitting ? "loading" : "telegramSettings.save")}
            </Button>
          </div>
        </Card>

        {/* Two-Column Workbench: Bot Credentials + Live Telegram Card Preview */}
        <div className="tgWorkbench">
          <SectionCard
            icon={<Bot size={16} />}
            title={t("telegramSettings.bot")}
            description={t("telegramSettings.botHint")}
          >
            <div className="tgBotFields">
              <Label className="tgEnableTile" data-enabled={enabled}>
                <div>
                  <strong>{t("telegramSettings.enable")}</strong>
                  <small>{t("telegramSettings.enableDesc")}</small>
                </div>
                <Switch
                  role="switch"
                  disabled={isSubmitting}
                  {...register("enabled")}
                />
              </Label>

              <div className="tgFieldGroup">
                <div className="tgFieldLabelRow">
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
                      visible
                        ? "telegramSettings.hide"
                        : "telegramSettings.show",
                    )}
                    title={t(
                      visible
                        ? "telegramSettings.hide"
                        : "telegramSettings.show",
                    )}
                    onClick={() => setVisible(!visible)}
                  >
                    {visible ? <EyeOff size={15} /> : <Eye size={15} />}
                  </Button>
                </div>
              </div>

              <div className="tgFieldGroup">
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

              <div className="tgFieldGroup">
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

              <Label
                className="tgEnableTile"
                data-enabled={Boolean(watch("bot_commands_enabled"))}
              >
                <div>
                  <strong>{t("telegramSettings.botCommands")}</strong>
                  <small>{t("telegramSettings.botCommandsDesc")}</small>
                </div>
                <Switch
                  role="switch"
                  disabled={isSubmitting}
                  {...register("bot_commands_enabled")}
                />
              </Label>
              {watch("bot_commands_enabled") && (
                <div className="tgFieldGroup">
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
                  <small>{t("telegramSettings.adminHint")}</small>
                  {!watch("admin_user_ids")?.length && (
                    <p role="alert">{t("telegramSettings.missingAdmins")}</p>
                  )}
                </div>
              )}
            </div>
          </SectionCard>

          <NotificationPreviewCard
            latencyMs={watchedLatency}
            lossPct={watchedLoss}
            quotaPct={watchedQuota}
          />
        </div>

        {/* Alert Rules Matrix + Threshold Controls */}
        <SectionCard
          icon={<BellRing size={16} />}
          title={t("telegramSettings.rules")}
          description={t("telegramSettings.rulesHint")}
          actions={
            <Badge className="info">
              {t("telegramSettings.activeRulesCount", {
                active: activeRuleCount,
                total: ruleMeta.length,
              })}
            </Badge>
          }
        >
          <div className="tgRuleGrid">
            {ruleMeta.map(({ key, icon: Icon, tone }) => {
              const checked = !!watchedEvents?.[key];
              return (
                <Label key={key} className="tgRuleCard" data-checked={checked}>
                  <span className={`tgIconTile sm ${tone}`}>
                    <Icon size={15} aria-hidden="true" />
                  </span>
                  <div className="tgRuleText">
                    <strong>{t(`telegramSettings.ruleLabels.${key}`)}</strong>
                    <small>{t(`telegramSettings.ruleHints.${key}`)}</small>
                  </div>
                  <Switch
                    role="switch"
                    disabled={isSubmitting}
                    {...register(`events.${key}`)}
                  />
                </Label>
              );
            })}
          </div>

          <div className="tgThresholds">
            {thresholds.map(({ name, min, max, unit }) => (
              <Label key={name} className="tgThresholdTile">
                <span className="tgThresholdLabel">
                  {t(`telegramSettings.thresholds.${name}`)}
                </span>
                <span className="tgThresholdInput">
                  <Input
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
              </Label>
            ))}
          </div>

          <UnsavedBar
            dirty={isDirty}
            busy={isSubmitting}
            onDiscard={() => reset(settings.telegram)}
          />
        </SectionCard>
      </form>

      <ExtraChannelsCard settings={settings} onDirtyChange={setChannelsDirty} />

      <NotificationLogs />
    </div>
  );
}

function initialWebhook(cfg?: WebhookConfig): WebhookConfig {
  return {
    enabled: cfg?.enabled ?? false,
    url: cfg?.url ?? "",
    secret: "",
    secret_configured: cfg?.secret_configured,
  };
}

function initialBark(cfg?: BarkConfig): BarkConfig {
  return {
    enabled: cfg?.enabled ?? false,
    url: cfg?.url || "https://api.day.app",
    device_key: "",
    device_key_configured: cfg?.device_key_configured,
    group: cfg?.group || "OrbisHub",
  };
}

function ExtraChannelsCard({
  settings,
  onDirtyChange,
}: {
  settings: Settings;
  onDirtyChange: (dirty: boolean) => void;
}) {
  const { t } = useTranslation();
  const savedWebhook = useMemo(
    () => initialWebhook(settings.webhook),
    [settings.webhook],
  );
  const savedBark = useMemo(() => initialBark(settings.bark), [settings.bark]);
  const [webhookDraft, setWebhookDraft] = useState<WebhookConfig | null>(null);
  const [barkDraft, setBarkDraft] = useState<BarkConfig | null>(null);
  const webhook = webhookDraft ?? savedWebhook;
  const bark = barkDraft ?? savedBark;
  const setWebhook = (next: WebhookConfig) => setWebhookDraft(next);
  const setBark = (next: BarkConfig) => setBarkDraft(next);
  const [showWebhookSecret, setShowWebhookSecret] = useState(false);
  const [showBarkKey, setShowBarkKey] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState<"webhook" | "bark" | null>(null);

  const dirty =
    webhook.enabled !== savedWebhook.enabled ||
    webhook.url !== savedWebhook.url ||
    webhook.secret !== "" ||
    bark.enabled !== savedBark.enabled ||
    bark.url !== savedBark.url ||
    bark.device_key !== "" ||
    bark.group !== savedBark.group;

  useEffect(() => {
    onDirtyChange(dirty);
    return () => onDirtyChange(false);
  }, [dirty, onDirtyChange]);

  function discardChannels() {
    setWebhookDraft(null);
    setBarkDraft(null);
  }

  async function saveChannels() {
    if (!dirty || saving) return;
    setSaving(true);
    try {
      const updated = await api<Settings>("settings", "PUT", { webhook, bark });
      client.setQueryData(["settings"], updated);
      setWebhookDraft(null);
      setBarkDraft(null);
      toast.success(t("saved"));
    } catch (error) {
      toast.error((error as Error).message);
    } finally {
      setSaving(false);
    }
  }

  async function testChannel(channel: "webhook" | "bark") {
    setTesting(channel);
    try {
      await api("notifications/test-channel", "POST", {
        channel,
        webhook: channel === "webhook" ? webhook : undefined,
        bark: channel === "bark" ? bark : undefined,
      });
      toast.success(t("telegramSettings.channels.tested"));
    } catch (error) {
      toast.error((error as Error).message);
    } finally {
      setTesting(null);
    }
  }

  return (
    <SectionCard
      icon={<Webhook size={16} />}
      title={t("telegramSettings.channels.title")}
      description={t("telegramSettings.channels.desc")}
      actions={
        <Button
          className={dirty ? "primary sm" : "subtle sm"}
          disabled={!dirty || saving}
          onClick={() => void saveChannels()}
        >
          <Save size={14} aria-hidden="true" />
          {t(saving ? "loading" : "save")}
        </Button>
      }
    >
      <div className="tgChannelsGrid">
        <div className="tgChannelCard" data-enabled={webhook.enabled}>
          <Label className="tgEnableTile" data-enabled={webhook.enabled}>
            <div>
              <strong>Webhook (HMAC-SHA256)</strong>
              <small>{t("telegramSettings.channels.webhookDesc")}</small>
            </div>
            <Switch
              checked={webhook.enabled}
              disabled={saving}
              onChange={(e) =>
                setWebhook({ ...webhook, enabled: e.target.checked })
              }
            />
          </Label>
          <div className="tgChannelFields">
            <div className="tgFieldGroup">
              <Label htmlFor="webhook-url">Webhook URL</Label>
              <Input
                id="webhook-url"
                type="url"
                className="font-mono"
                placeholder="https://hooks.example.com/orbishub"
                disabled={saving}
                value={webhook.url}
                onChange={(e) =>
                  setWebhook({ ...webhook, url: e.target.value })
                }
              />
            </div>
            <div className="tgFieldGroup">
              <div className="tgFieldLabelRow">
                <Label htmlFor="webhook-secret">
                  {t("telegramSettings.channels.webhookSecret")}
                </Label>
                {webhook.secret_configured && (
                  <Badge className="success">
                    {t("telegramSettings.tokenSavedBadge")}
                  </Badge>
                )}
              </div>
              <div className="tgTokenWrap">
                <Input
                  id="webhook-secret"
                  type={showWebhookSecret ? "text" : "password"}
                  autoComplete="new-password"
                  disabled={saving}
                  value={webhook.secret}
                  placeholder={
                    webhook.secret_configured
                      ? t("telegramSettings.tokenConfiguredPlaceholder")
                      : "optional-hmac-secret"
                  }
                  onChange={(e) =>
                    setWebhook({ ...webhook, secret: e.target.value })
                  }
                />
                <Button
                  className="iconBtn ghost"
                  aria-pressed={showWebhookSecret}
                  aria-label={t(
                    showWebhookSecret
                      ? "telegramSettings.hide"
                      : "telegramSettings.show",
                  )}
                  onClick={() => setShowWebhookSecret((v) => !v)}
                >
                  {showWebhookSecret ? <EyeOff size={15} /> : <Eye size={15} />}
                </Button>
              </div>
            </div>
          </div>
          <div className="tgChannelFoot">
            <Button
              className="subtle sm"
              disabled={!webhook.url.trim() || testing !== null || saving}
              onClick={() => void testChannel("webhook")}
            >
              <Send size={13} aria-hidden="true" />
              {t(
                testing === "webhook"
                  ? "telegramSettings.testing"
                  : "telegramSettings.channels.testWebhook",
              )}
            </Button>
          </div>
        </div>

        <div className="tgChannelCard" data-enabled={bark.enabled}>
          <Label className="tgEnableTile" data-enabled={bark.enabled}>
            <div>
              <strong>Bark (iOS Push)</strong>
              <small>{t("telegramSettings.channels.barkDesc")}</small>
            </div>
            <Switch
              checked={bark.enabled}
              disabled={saving}
              onChange={(e) => setBark({ ...bark, enabled: e.target.checked })}
            />
          </Label>
          <div className="tgChannelFields">
            <div className="tgFieldGroup">
              <Label htmlFor="bark-server">
                {t("telegramSettings.channels.barkServer")}
              </Label>
              <Input
                id="bark-server"
                type="url"
                className="font-mono"
                placeholder="https://api.day.app"
                disabled={saving}
                value={bark.url}
                onChange={(e) => setBark({ ...bark, url: e.target.value })}
              />
            </div>
            <div className="tgFieldGroup">
              <div className="tgFieldLabelRow">
                <Label htmlFor="bark-key">
                  {t("telegramSettings.channels.barkKey")}
                </Label>
                {bark.device_key_configured && (
                  <Badge className="success">
                    {t("telegramSettings.tokenSavedBadge")}
                  </Badge>
                )}
              </div>
              <div className="tgTokenWrap">
                <Input
                  id="bark-key"
                  type={showBarkKey ? "text" : "password"}
                  autoComplete="new-password"
                  disabled={saving}
                  value={bark.device_key}
                  placeholder={
                    bark.device_key_configured
                      ? t("telegramSettings.tokenConfiguredPlaceholder")
                      : "Bark device key"
                  }
                  onChange={(e) =>
                    setBark({ ...bark, device_key: e.target.value })
                  }
                />
                <Button
                  className="iconBtn ghost"
                  aria-pressed={showBarkKey}
                  aria-label={t(
                    showBarkKey
                      ? "telegramSettings.hide"
                      : "telegramSettings.show",
                  )}
                  onClick={() => setShowBarkKey((v) => !v)}
                >
                  {showBarkKey ? <EyeOff size={15} /> : <Eye size={15} />}
                </Button>
              </div>
            </div>
            <div className="tgFieldGroup">
              <Label htmlFor="bark-group">
                {t("telegramSettings.channels.barkGroup")}
              </Label>
              <Input
                id="bark-group"
                disabled={saving}
                value={bark.group}
                onChange={(e) => setBark({ ...bark, group: e.target.value })}
              />
            </div>
          </div>
          <div className="tgChannelFoot">
            <Button
              className="subtle sm"
              disabled={
                (!bark.device_key.trim() && !bark.device_key_configured) ||
                testing !== null ||
                saving
              }
              onClick={() => void testChannel("bark")}
            >
              <Send size={13} aria-hidden="true" />
              {t(
                testing === "bark"
                  ? "telegramSettings.testing"
                  : "telegramSettings.channels.testBark",
              )}
            </Button>
          </div>
        </div>
      </div>

      <UnsavedBar
        dirty={dirty}
        busy={saving}
        submitType="button"
        onSave={() => void saveChannels()}
        onDiscard={discardChannels}
      />
    </SectionCard>
  );
}
