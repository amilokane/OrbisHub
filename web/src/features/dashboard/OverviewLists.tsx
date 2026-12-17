import {
  ArrowRight,
  ArrowUpRight,
  Bell,
  CheckCheck,
  CheckCircle2,
  X,
} from "lucide-react";
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { Dashboard, NotificationLog } from "../../api";
import { relativeTime } from "../../relativeTime";
import { type Todo, kernelTotals } from "./health";

export type HealthTab = "todos" | "alerts";

const LAST_SEEN_KEY = "orbishub.overview.lastSeenNotificationId";

function readLastSeenId() {
  try {
    const raw = Number(localStorage.getItem(LAST_SEEN_KEY) ?? "0");
    return Number.isFinite(raw) && raw > 0 ? raw : 0;
  } catch {
    return 0;
  }
}

function writeLastSeenId(id: number) {
  try {
    localStorage.setItem(LAST_SEEN_KEY, String(id));
  } catch {
    // Ignore storage quota or private browsing errors.
  }
}

function AllHealthyMatrix({
  data,
  onNavigate,
}: {
  data: Dashboard;
  onNavigate: () => void;
}) {
  const { t } = useTranslation();
  const kernels = kernelTotals(data.nodes ?? []);
  const relaysEnabled = data.relays_enabled ?? 0;
  const checks = [
    {
      id: "hosts",
      label: t("dashboard.healthDomains.hosts"),
      detail: `${data.nodes_online} / ${data.nodes_total}`,
      to: "/hosts",
    },
    {
      id: "kernels",
      label: t("dashboard.healthDomains.kernels"),
      detail: `${kernels.running} / ${kernels.installed}`,
      to: "/hosts?tab=kernels",
    },
    {
      id: "relays",
      label: t("dashboard.healthDomains.relays"),
      detail: `${relaysEnabled} / ${relaysEnabled}`,
      to: "/inbounds?tab=relays",
    },
    {
      id: "certs",
      label: t("dashboard.healthDomains.certsAndQuota"),
      detail: t("dashboard.certificateCount", { count: data.certs_total }),
      to: "/certificates",
    },
  ];
  return (
    <div className="healthClearWrap">
      <div className="healthClearBanner">
        <CheckCircle2 size={15} aria-hidden="true" />
        <span>{t("dashboard.allClear")}</span>
      </div>
      <div className="healthDomainGrid">
        {checks.map((item) => (
          <Link
            key={item.id}
            to={item.to}
            className="healthDomainTile"
            onClick={onNavigate}
          >
            <div className="healthDomainTop">
              <CheckCircle2 size={12} aria-hidden="true" />
              <span>{item.label}</span>
            </div>
            <strong>{item.detail}</strong>
          </Link>
        ))}
      </div>
    </div>
  );
}

function TodoListView({
  data,
  items,
  onNavigate,
}: {
  data: Dashboard;
  items: Todo[];
  onNavigate: () => void;
}) {
  const { t } = useTranslation();
  return items.length ? (
    <ul className="activityList spaciousList notifyScrollList">
      {items.map((item) => (
        <li key={item.id}>
          <Link
            className="activityRow todoRow"
            data-critical={item.critical}
            to={item.to}
            onClick={onNavigate}
          >
            <i className="overviewDot" />
            <div>
              <strong>{item.name}</strong>
              <small>{item.reasons.join(t("management.separator"))}</small>
            </div>
            <ArrowUpRight size={14} aria-hidden="true" />
          </Link>
        </li>
      ))}
    </ul>
  ) : (
    <AllHealthyMatrix data={data} onNavigate={onNavigate} />
  );
}

function NotificationLogsView({
  logs,
  seenId,
}: {
  logs: NotificationLog[];
  seenId: number;
}) {
  const { t, i18n } = useTranslation();
  if (!logs.length) {
    return (
      <div className="overviewListEmpty">
        <Bell size={15} aria-hidden="true" />
        <span>{t("dashboard.noNotifications")}</span>
      </div>
    );
  }
  return (
    <ul className="activityList spaciousList notifyScrollList">
      {logs.map((item) => {
        const date = new Date(item.created_at * 1000);
        const failed = item.status === "failed";
        const unread = item.id > seenId;
        return (
          <li
            key={item.id}
            className="activityRow notifyEventRow"
            data-unread={unread || undefined}
          >
            <span
              className="topoStatusDot"
              data-tone={failed ? "critical" : "healthy"}
              aria-hidden="true"
            />
            <div className="notifyEventBody">
              <div className="activityLine">
                <strong>{item.title || item.event_type}</strong>
                {failed && (
                  <span className="pullWarnBadge">
                    {t("dashboard.deliveryFailed")}
                  </span>
                )}
                <time
                  dateTime={date.toISOString()}
                  title={date.toLocaleString(i18n.language)}
                >
                  {relativeTime(date.getTime(), i18n.language)}
                </time>
              </div>
              <small title={item.error || item.message}>
                {failed && item.error ? item.error : item.message}
              </small>
            </div>
          </li>
        );
      })}
    </ul>
  );
}

export function OverviewNotificationBell({
  data,
  todos,
  open,
  setOpen,
  tab,
  setTab,
}: {
  data: Dashboard;
  todos: Todo[];
  open: boolean;
  setOpen: (open: boolean) => void;
  tab: HealthTab;
  setTab: (tab: HealthTab) => void;
}) {
  const { t } = useTranslation();
  const wrapRef = useRef<HTMLDivElement>(null);
  const bell = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLElement>(null);
  const [position, setPosition] = useState<{
    top: number;
    left: number;
    maxWidth: number;
  }>();
  const [seenId, setSeenId] = useState(readLastSeenId);
  const viewedAlertsRef = useRef(false);

  const notifications = data.recent_notifications ?? [];
  const latestNotificationId = notifications.reduce(
    (max, item) => Math.max(max, item.id),
    0,
  );
  const unreadAlerts = notifications.filter((item) => item.id > seenId).length;
  const hasCritical = todos.some((item) => item.critical);
  const badgeTone =
    todos.length > 0
      ? hasCritical
        ? "critical"
        : "warning"
      : unreadAlerts > 0
        ? "info"
        : undefined;
  const badgeCount = todos.length + unreadAlerts;

  const markAllRead = useCallback(() => {
    if (latestNotificationId <= seenId) return;
    setSeenId(latestNotificationId);
    writeLastSeenId(latestNotificationId);
  }, [latestNotificationId, seenId]);

  const closePopover = useCallback(() => {
    if (viewedAlertsRef.current) {
      viewedAlertsRef.current = false;
      markAllRead();
    }
    setOpen(false);
  }, [markAllRead, setOpen]);

  useLayoutEffect(() => {
    if (!open) return;
    function place() {
      if (!bell.current || !panel.current) return;
      const anchor = bell.current.getBoundingClientRect();
      const maxWidth = window.innerWidth - 24;
      const width = panel.current.offsetWidth || Math.min(410, maxWidth);
      setPosition({
        top: anchor.bottom + 8,
        left: Math.max(
          12,
          Math.min(anchor.right - width, window.innerWidth - width - 12),
        ),
        maxWidth,
      });
    }
    place();
    panel.current?.focus({ preventScroll: true });
    window.addEventListener("resize", place);
    window.addEventListener("scroll", place, true);
    return () => {
      window.removeEventListener("resize", place);
      window.removeEventListener("scroll", place, true);
    };
  }, [open]);

  useEffect(() => {
    if (open && tab === "alerts" && unreadAlerts > 0) {
      viewedAlertsRef.current = true;
    }
  }, [open, tab, unreadAlerts]);

  useEffect(() => {
    if (!open) return;
    function onPointerDown(event: PointerEvent) {
      const target = event.target;
      if (
        wrapRef.current &&
        target instanceof Node &&
        !wrapRef.current.contains(target)
      ) {
        closePopover();
      }
    }
    function onKeyDown(event: KeyboardEvent) {
      if (event.key === "Escape") {
        closePopover();
        bell.current?.focus();
      }
    }
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [open, closePopover]);

  const counts = [
    todos.length > 0 && t("dashboard.needsAttention", { count: todos.length }),
    unreadAlerts > 0 && t("dashboard.unreadAlerts", { count: unreadAlerts }),
  ]
    .filter(Boolean)
    .join(t("management.separator"));
  const bellLabel =
    t("dashboard.healthEventsTitle") + (counts ? ` (${counts})` : "");
  return (
    <div className="notifyBellWrap" ref={wrapRef}>
      <button
        type="button"
        ref={bell}
        className="btn sm iconBtn notifyBellBtn"
        data-open={open || undefined}
        data-tone={badgeTone}
        aria-label={bellLabel}
        title={bellLabel}
        aria-expanded={open}
        aria-controls="overview-activity"
        onClick={() => {
          if (open) {
            closePopover();
          } else {
            if (todos.length === 0 && unreadAlerts > 0) setTab("alerts");
            setOpen(true);
          }
        }}
      >
        <Bell size={14} aria-hidden="true" />
        {badgeTone && (
          <span className="notifyBellBadge" data-tone={badgeTone}>
            {badgeCount > 99 ? "99+" : badgeCount}
          </span>
        )}
      </button>

      {open && (
        <section
          ref={panel}
          tabIndex={-1}
          style={position}
          id="overview-activity"
          aria-labelledby="health-events-heading"
          className="card notifyPopover"
        >
          <header className="notifyPopoverHeader">
            <div className="notifyPopoverTitleRow">
              <h2 id="health-events-heading">
                {t("dashboard.healthEventsTitle")}
              </h2>
              <button
                type="button"
                className="shellIcon notifyPopoverClose"
                aria-label={t("close")}
                onClick={() => {
                  closePopover();
                  bell.current?.focus();
                }}
              >
                <X size={14} aria-hidden="true" />
              </button>
            </div>
            <div className="notifyPopoverTabRow">
              <fieldset
                className="overviewTabs activityTabs"
                aria-label={t("dashboard.healthEventsTitle")}
              >
                <button
                  type="button"
                  aria-pressed={tab === "todos"}
                  onClick={() => setTab("todos")}
                >
                  {t("dashboard.todos")}
                  {todos.length > 0 && (
                    <b className="todoCount">{todos.length}</b>
                  )}
                </button>
                <button
                  type="button"
                  aria-pressed={tab === "alerts"}
                  onClick={() => setTab("alerts")}
                >
                  {t("dashboard.alertsStreamTab")}
                  {unreadAlerts > 0 ? (
                    <b className="unreadCount">{unreadAlerts}</b>
                  ) : notifications.length > 0 ? (
                    <b className="neutralCount">{notifications.length}</b>
                  ) : null}
                </button>
              </fieldset>
              {tab === "alerts" && unreadAlerts > 0 && (
                <button
                  type="button"
                  className="notifyMarkReadBtn"
                  onClick={markAllRead}
                >
                  <CheckCheck size={12} aria-hidden="true" />
                  {t("dashboard.markAlertsRead")}
                </button>
              )}
            </div>
          </header>

          <div className="notifyPopoverBody">
            {tab === "todos" ? (
              <TodoListView
                data={data}
                items={todos}
                onNavigate={closePopover}
              />
            ) : (
              <NotificationLogsView logs={notifications} seenId={seenId} />
            )}
          </div>

          <footer className="panelFooter notifyPopoverFooter">
            <span className="panelStatReadout">
              {todos.length > 0
                ? t("dashboard.needsAttention", { count: todos.length })
                : t("dashboard.systemHealthy")}
            </span>
            <Link
              className="overviewViewAll"
              to="/settings?tab=notifications"
              onClick={closePopover}
            >
              {t("dashboard.telegramSettingsLink")}
              <ArrowRight size={13} aria-hidden="true" />
            </Link>
          </footer>
        </section>
      )}
    </div>
  );
}
