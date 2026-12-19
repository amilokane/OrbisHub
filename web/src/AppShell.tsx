import {
  Files,
  LayoutDashboard,
  ListChecks,
  LogOut,
  Menu,
  Network,
  PanelLeftClose,
  PanelLeftOpen,
  Search,
  Server,
  Settings,
  ShieldCheck,
  Users,
} from "lucide-react";
import {
  type ReactNode,
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, NavLink, Navigate, Outlet, useLocation } from "react-router-dom";
import {
  type Admin,
  type BackgroundTask,
  type Dashboard,
  type Settings as HubSettings,
  logout,
  safeReturnPath,
  useResource,
} from "./api";
import { CommandPalette } from "./components/CommandPalette";
import { Controls } from "./components/Controls";
import { Brand, ConfirmDialog } from "./components/common";
import { TaskCenterDrawer } from "./features/tasks/TaskCenterDrawer";

type NavLabelKey =
  | "home"
  | "hosts"
  | "nodes"
  | "certificates"
  | "users"
  | "templates"
  | "settings";

type NavSectionLabelKey =
  | "sidebarUI.groups.infrastructure"
  | "sidebarUI.groups.deliverySystem";

type NavRoute = readonly [NavLabelKey, string, typeof LayoutDashboard];

interface NavSection {
  id: string;
  labelKey?: NavSectionLabelKey;
  routes: readonly NavRoute[];
}

const navSections: readonly NavSection[] = [
  {
    id: "overview",
    routes: [["home", "/", LayoutDashboard]],
  },
  {
    id: "infrastructure",
    labelKey: "sidebarUI.groups.infrastructure",
    routes: [
      ["hosts", "/hosts", Server],
      ["nodes", "/inbounds", Network],
      ["certificates", "/certificates", ShieldCheck],
    ],
  },
  {
    id: "deliverySystem",
    labelKey: "sidebarUI.groups.deliverySystem",
    routes: [
      ["users", "/users", Users],
      ["templates", "/templates", Files],
      ["settings", "/settings", Settings],
    ],
  },
];

const allRoutes: readonly NavRoute[] = navSections.flatMap(
  (section) => section.routes,
);

type RouteAlert = {
  tone: "danger" | "warning";
  label: string;
};

const mobileViewport = matchMedia("(max-width: 760px)");
function subscribeViewport(update: () => void) {
  mobileViewport.addEventListener("change", update);
  return () => mobileViewport.removeEventListener("change", update);
}

function Sidebar({
  collapsed = false,
  username,
  settings,
  alerts,
  activeTasks = 0,
  onOpenTasks,
  onToggle,
  onNavigate,
  onLogout,
}: {
  collapsed?: boolean;
  username: string;
  settings?: HubSettings;
  alerts: Partial<Record<string, RouteAlert>>;
  activeTasks?: number;
  onOpenTasks: () => void;
  onToggle?: () => void;
  onLogout: () => void;
  onNavigate?: () => void;
}) {
  const { t } = useTranslation();
  const toggleLabel = t(collapsed ? "expandSidebar" : "collapseSidebar");
  const ToggleIcon = collapsed ? PanelLeftOpen : PanelLeftClose;
  const version = settings?.version.replace(/^v/i, "");
  const accountLabel = t("sidebarUI.accountSecurity", { username });

  return (
    <>
      <div className="sidebarHead">
        <Brand />
        {onToggle && (
          <button
            type="button"
            className="shellIcon sidebarCollapseBtn"
            aria-label={toggleLabel}
            title={toggleLabel}
            aria-expanded={!collapsed}
            onClick={onToggle}
          >
            <ToggleIcon size={15} strokeWidth={1.75} aria-hidden="true" />
          </button>
        )}
      </div>
      <nav className="sidebarNav" aria-label={t("menu")}>
        {navSections.map((section, sectionIndex) => (
          <div className="sidebarSection" key={section.id}>
            {sectionIndex > 0 &&
              (collapsed ? (
                <hr className="sidebarDivider" />
              ) : (
                section.labelKey && (
                  <div className="sidebarGroupLabel">{t(section.labelKey)}</div>
                )
              ))}
            <ul>
              {section.routes.map(([label, url, Icon]) => {
                const alert = alerts[url];
                const itemTitle = collapsed
                  ? alert
                    ? `${t(label)} · ${alert.label}`
                    : t(label)
                  : undefined;
                return (
                  <li key={url}>
                    <NavLink
                      to={url}
                      end={url === "/"}
                      title={itemTitle}
                      aria-label={collapsed ? t(label) : undefined}
                      onClick={onNavigate}
                    >
                      <Icon size={16} strokeWidth={1.75} aria-hidden="true" />
                      {!collapsed && <span>{t(label)}</span>}
                      {alert && (
                        <span
                          className="sidebarStatusDot"
                          data-tone={alert.tone}
                          title={alert.label}
                          aria-label={alert.label}
                        />
                      )}
                    </NavLink>
                  </li>
                );
              })}
            </ul>
          </div>
        ))}
      </nav>
      <footer className="sidebarFooter">
        <div className="sidebarDock">
          <Controls defaultTheme={settings?.default_theme} />
          <button
            type="button"
            className="shellIcon sidebarTasksBtn"
            aria-label={t("tasks.title")}
            title={t("tasks.title")}
            onClick={() => {
              onNavigate?.();
              onOpenTasks();
            }}
          >
            <ListChecks size={16} strokeWidth={1.75} aria-hidden="true" />
            {activeTasks > 0 && (
              <span className="sidebarTaskDot" aria-hidden="true" />
            )}
          </button>
        </div>
        <div className="sidebarAccount">
          <Link
            className="sidebarIdentity"
            to="/settings?tab=security"
            title={accountLabel}
            aria-label={accountLabel}
            onClick={onNavigate}
          >
            <span className="sidebarAvatar" aria-hidden="true">
              {Array.from(username.trim())[0]?.toUpperCase()}
            </span>
            {!collapsed && (
              <span className="sidebarIdentityText">
                <strong>{username}</strong>
                <small
                  title={
                    version
                      ? t("settingsUI.buildVersion", { version })
                      : undefined
                  }
                >
                  {version
                    ? t("settingsUI.version", {
                        version: version.split(/[-+]/)[0],
                      })
                    : "—"}
                </small>
              </span>
            )}
          </Link>
          <button
            type="button"
            className="shellIcon sidebarLogout"
            title={t("logout")}
            aria-label={t("logout")}
            onClick={onLogout}
          >
            <LogOut size={15} strokeWidth={1.75} aria-hidden="true" />
          </button>
        </div>
      </footer>
    </>
  );
}

function NavigationDrawer({
  children,
  onClose,
}: { children: ReactNode; onClose: () => void }) {
  const { t } = useTranslation();
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dialog = ref.current;
    dialog?.showModal();
    return () => dialog?.close();
  }, []);
  return (
    <dialog
      ref={ref}
      aria-label={t("menu")}
      className="sidebarDrawer"
      onClose={onClose}
      onPointerDown={(event) => {
        if (
          event.target === event.currentTarget &&
          event.clientX >= event.currentTarget.getBoundingClientRect().right
        )
          event.currentTarget.close();
      }}
    >
      {children}
    </dialog>
  );
}

export default function AppShell() {
  const { pathname, search, hash } = useLocation();
  const next = safeReturnPath(pathname + search + hash);
  return localStorage.getItem("token") ? (
    <Shell />
  ) : (
    <Navigate
      to={next === "/" ? "/login" : `/login?next=${encodeURIComponent(next)}`}
      replace
    />
  );
}

function Shell() {
  const { t } = useTranslation();
  const me = useResource<Admin>("auth/me");
  const settings = useResource<HubSettings>("settings");
  const dashboard = useResource<Dashboard>("dashboard", {
    staleTime: 30_000,
    refetchInterval: 60_000,
  });
  const username = me.data?.username || t("defaultAdmin");
  const [collapsed, setCollapsed] = useState(
    () => localStorage.getItem("sidebarCollapsed") === "1",
  );
  const [confirmLogout, setConfirmLogout] = useState(false);
  const [drawer, setDrawer] = useState(false);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [tasksOpen, setTasksOpen] = useState(false);
  const tasksQ = useResource<BackgroundTask[]>("tasks?limit=15", {
    staleTime: 10_000,
    refetchInterval: 15_000,
  });
  const activeTaskCount = (tasksQ.data ?? []).filter(
    (item) => item.status === "queued" || item.status === "running",
  ).length;
  const mobile = useSyncExternalStore(
    subscribeViewport,
    () => mobileViewport.matches,
  );
  const { pathname } = useLocation();
  const activeRoute = allRoutes.find(
    ([, url]) => pathname === url || pathname.startsWith(`${url}/`),
  );

  useEffect(() => {
    if (!mobile) setDrawer(false);
  }, [mobile]);

  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (event.isComposing) return;
      if (
        (event.metaKey || event.ctrlKey) &&
        !event.altKey &&
        !event.shiftKey &&
        event.key.toLowerCase() === "k"
      ) {
        event.preventDefault();
        setDrawer(false);
        setPaletteOpen((open) => !open);
      }
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const alerts = useMemo<Partial<Record<string, RouteAlert>>>(() => {
    const data = dashboard.data;
    if (!data) return {};
    const out: Partial<Record<string, RouteAlert>> = {};
    const offlineCount = (data.nodes ?? []).filter(
      (n) => n.enabled && !n.online,
    ).length;
    if (offlineCount > 0) {
      out["/hosts"] = {
        tone: "danger",
        label: t("sidebarUI.alerts.hostsOffline", { count: offlineCount }),
      };
    } else if (data.nodes_expiring > 0) {
      out["/hosts"] = {
        tone: "warning",
        label: t("sidebarUI.alerts.hostsExpiring", {
          count: data.nodes_expiring,
        }),
      };
    }
    if ((data.relays_broken ?? 0) > 0) {
      out["/inbounds"] = {
        tone: "danger",
        label: t("sidebarUI.alerts.relaysBroken", {
          count: data.relays_broken,
        }),
      };
    }
    if ((data.certs_failed ?? 0) > 0) {
      out["/certificates"] = {
        tone: "danger",
        label: t("sidebarUI.alerts.certsFailed", { count: data.certs_failed }),
      };
    } else if (data.certs_expiring > 0) {
      out["/certificates"] = {
        tone: "warning",
        label: t("sidebarUI.alerts.certsExpiring", {
          count: data.certs_expiring,
        }),
      };
    }
    return out;
  }, [dashboard.data, t]);

  return (
    <div className="shell">
      {(!mobile || !drawer) && (
        <aside className={collapsed ? "sidebar collapsed" : "sidebar"}>
          <Sidebar
            onLogout={() => setConfirmLogout(true)}
            collapsed={collapsed}
            username={username}
            settings={settings.data}
            alerts={alerts}
            activeTasks={activeTaskCount}
            onOpenTasks={() => setTasksOpen(true)}
            onToggle={() => {
              localStorage.setItem("sidebarCollapsed", collapsed ? "0" : "1");
              setCollapsed(!collapsed);
            }}
          />
        </aside>
      )}
      <div className="shellBody">
        {mobile && (
          <header className="shellHeader">
            <button
              type="button"
              className="shellIcon drawerTrigger"
              aria-label={t("menu")}
              aria-haspopup="dialog"
              aria-expanded={drawer}
              onClick={() => setDrawer(true)}
            >
              <Menu size={19} aria-hidden="true" />
            </button>
            <Brand />
            <span className="shellHeaderTitle">
              {t(activeRoute?.[0] ?? "home")}
            </span>
            <button
              type="button"
              className="shellIcon shellHeaderSearch"
              aria-label={t("tasks.title")}
              title={t("tasks.title")}
              onClick={() => setTasksOpen(true)}
            >
              <ListChecks size={17} aria-hidden="true" />
            </button>
            <button
              type="button"
              className="shellIcon shellHeaderSearch"
              aria-label={t("commandPalette.title")}
              title={t("commandPalette.title")}
              onClick={() => setPaletteOpen(true)}
            >
              <Search size={17} aria-hidden="true" />
            </button>
          </header>
        )}
        <main className="content">
          <Outlet />
        </main>
      </div>
      {mobile && drawer && (
        <NavigationDrawer onClose={() => setDrawer(false)}>
          <Sidebar
            username={username}
            settings={settings.data}
            alerts={alerts}
            activeTasks={activeTaskCount}
            onOpenTasks={() => setTasksOpen(true)}
            onLogout={() => {
              setDrawer(false);
              setConfirmLogout(true);
            }}
            onNavigate={() => setDrawer(false)}
          />
        </NavigationDrawer>
      )}
      <CommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
      />
      {tasksOpen && <TaskCenterDrawer onClose={() => setTasksOpen(false)} />}
      {confirmLogout && (
        <ConfirmDialog
          title={t("logout")}
          message={t("logoutConfirmMessage")}
          variant="danger"
          confirmLabel={t("logout")}
          onClose={() => setConfirmLogout(false)}
          onConfirm={() => logout()}
        />
      )}
    </div>
  );
}
