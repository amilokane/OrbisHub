import {
  Activity,
  ArrowUpCircle,
  Bell,
  Cable,
  DatabaseBackup,
  FileText,
  Files,
  Globe2,
  Layers,
  LayoutDashboard,
  Network,
  Plus,
  Search,
  Server,
  Settings,
  ShieldCheck,
  SlidersHorizontal,
  UserPlus,
  Users,
} from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { type Node, type User, useResource } from "../api";
import "./command-palette.css";

interface PaletteItem {
  id: string;
  group: "actions" | "pages" | "hosts" | "users";
  title: string;
  subtitle?: string;
  meta?: string;
  keywords: string;
  to: string;
  icon: ReactNode;
  online?: boolean;
}

export function isMacPlatform() {
  return (
    typeof navigator !== "undefined" &&
    /mac|iphone|ipad|ipod/i.test(navigator.platform || navigator.userAgent)
  );
}

export function CommandPalette({
  open,
  onClose,
}: {
  open: boolean;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [query, setQuery] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLElement>(null);

  const nodes = useResource<Node[]>("nodes", {
    enabled: open,
    staleTime: 15_000,
  });
  const users = useResource<User[]>("users", {
    enabled: open,
    staleTime: 15_000,
  });

  useEffect(() => {
    if (!open) {
      setQuery("");
      setActiveIndex(0);
      return;
    }
    const previous = document.activeElement;
    const frame = requestAnimationFrame(() => inputRef.current?.focus());
    return () => {
      cancelAnimationFrame(frame);
      if (previous instanceof HTMLElement && previous.isConnected) {
        previous.focus();
      }
    };
  }, [open]);

  const items = useMemo<PaletteItem[]>(() => {
    const pages: PaletteItem[] = [
      {
        id: "page-home",
        group: "pages",
        title: t("home"),
        subtitle: "/",
        keywords: "dashboard overview home 总览 仪表盘",
        to: "/",
        icon: <LayoutDashboard size={15} />,
      },
      {
        id: "page-hosts",
        group: "pages",
        title: t("hosts"),
        subtitle: t("nodesDesc"),
        keywords: "hosts servers nodes vps agent 主机 服务器",
        to: "/hosts",
        icon: <Server size={15} />,
      },
      {
        id: "page-nodes-managed",
        group: "pages",
        title: t("nodes"),
        subtitle: t("nodeTabs.managed"),
        keywords:
          "inbounds nodes protocols singbox xray 节点 入站 编排 节点编排",
        to: "/inbounds?tab=managed",
        icon: <Network size={15} />,
      },
      {
        id: "page-nodes-external",
        group: "pages",
        title: `${t("nodes")} · ${t("nodeTabs.external")}`,
        subtitle: t("externalNodes.subsTitle"),
        keywords: "external airport subscription 外部 机场 订阅",
        to: "/inbounds?tab=external",
        icon: <Globe2 size={15} />,
      },
      {
        id: "page-nodes-relays",
        group: "pages",
        title: `${t("nodes")} · ${t("nodeTabs.relays")}`,
        subtitle: t("nodeTabs.relays"),
        keywords: "relays chain detour 中转 链路",
        to: "/inbounds?tab=relays",
        icon: <Cable size={15} />,
      },
      {
        id: "page-certs",
        group: "pages",
        title: t("certificates"),
        subtitle: t("certificatesDesc"),
        keywords: "certificates tls acme ssl 证书",
        to: "/certificates",
        icon: <ShieldCheck size={15} />,
      },
      {
        id: "page-users",
        group: "pages",
        title: t("users"),
        subtitle: t("usersDesc"),
        keywords: "users accounts subscriptions 用户 订阅",
        to: "/users",
        icon: <Users size={15} />,
      },
      {
        id: "page-templates",
        group: "pages",
        title: t("templates"),
        subtitle: t("templatesDesc"),
        keywords: "templates mihomo singbox clash 模板",
        to: "/templates",
        icon: <Files size={15} />,
      },
      {
        id: "settings-general",
        group: "pages",
        title: `${t("settings")} · ${t("settingsUI.tabs.general")}`,
        keywords: "settings general url subpath theme 设置 常规",
        to: "/settings?tab=general",
        icon: <SlidersHorizontal size={15} />,
      },
      {
        id: "settings-latency",
        group: "pages",
        title: `${t("settings")} · ${t("settingsUI.tabs.latency")}`,
        keywords: "settings latency probe ping 设置 延迟 测试点",
        to: "/settings?tab=latency",
        icon: <Activity size={15} />,
      },
      {
        id: "settings-notifications",
        group: "pages",
        title: `${t("settings")} · ${t("settingsUI.tabs.notifications")}`,
        keywords: "settings telegram notify alert 设置 通知 告警",
        to: "/settings?tab=notifications",
        icon: <Bell size={15} />,
      },
      {
        id: "settings-backup",
        group: "pages",
        title: `${t("settings")} · ${t("settingsUI.tabs.backup")}`,
        keywords: "settings backup restore export 设置 备份 恢复",
        to: "/settings?tab=backup",
        icon: <DatabaseBackup size={15} />,
      },
      {
        id: "settings-security",
        group: "pages",
        title: `${t("settings")} · ${t("settingsUI.tabs.security")}`,
        keywords: "settings security password 2fa totp 设置 安全 密码",
        to: "/settings?tab=security",
        icon: <Settings size={15} />,
      },
      {
        id: "settings-audit",
        group: "pages",
        title: `${t("settings")} · ${t("settingsUI.tabs.audit")}`,
        keywords: "settings audit logs history 设置 审计 日志",
        to: "/settings?tab=audit",
        icon: <FileText size={15} />,
      },
      {
        id: "settings-update",
        group: "pages",
        title: `${t("settings")} · ${t("settingsUI.tabs.update")}`,
        keywords: "settings update upgrade version 设置 更新 升级",
        to: "/settings?tab=update",
        icon: <ArrowUpCircle size={15} />,
      },
    ];

    const actions: PaletteItem[] = [
      {
        id: "act-new-host",
        group: "actions",
        title: t("dashboard.addHost"),
        subtitle: t("hosts"),
        keywords: "create add host node 新建 主机",
        to: "/hosts?create=1",
        icon: <Plus size={15} />,
      },
      {
        id: "act-new-user",
        group: "actions",
        title: t("newUser"),
        subtitle: t("users"),
        keywords: "create add user account 新建 用户",
        to: "/users?create=1",
        icon: <UserPlus size={15} />,
      },
      {
        id: "act-fleet",
        group: "actions",
        title: t("fleet.button"),
        subtitle: t("hosts"),
        keywords: "fleet batch upgrade sync restart 机群 批量",
        to: "/hosts?fleet=1",
        icon: <Layers size={15} />,
      },
    ];

    const hostItems: PaletteItem[] = (nodes.data ?? []).map((n) => ({
      id: `host-${n.id}`,
      group: "hosts",
      title: n.name,
      subtitle: [n.host, ...(n.tags ?? []).map((tag) => `#${tag}`)]
        .filter(Boolean)
        .join(" · "),
      meta: n.online ? t("online") : t("offline"),
      keywords: [n.name, n.host, n.remark, ...(n.tags ?? [])].join(" "),
      to: `/hosts/${n.id}`,
      icon: <Server size={15} />,
      online: n.online,
    }));

    const userItems: PaletteItem[] = (users.data ?? []).map((u) => ({
      id: `user-${u.id}`,
      group: "users",
      title: u.username,
      subtitle: u.remark || undefined,
      meta: u.enabled
        ? t("usersUI.status.active")
        : t("usersUI.status.disabled"),
      keywords: [u.username, u.remark].join(" "),
      to: `/users?user=${u.id}`,
      icon: <Users size={15} />,
    }));

    const term = query.trim().toLowerCase();
    if (!term) {
      return [
        ...actions,
        ...hostItems.slice(0, 6),
        ...userItems.slice(0, 6),
        ...pages.slice(0, 8),
      ];
    }
    const tokens = term.split(/\s+/).filter(Boolean);
    const match = (item: PaletteItem) => {
      const haystack =
        `${item.title} ${item.subtitle ?? ""} ${item.keywords}`.toLowerCase();
      return tokens.every((tok) => haystack.includes(tok));
    };
    return [
      ...hostItems.filter(match).slice(0, 10),
      ...userItems.filter(match).slice(0, 10),
      ...actions.filter(match),
      ...pages.filter(match),
    ];
  }, [nodes.data, users.data, query, t]);

  const grouped = useMemo(() => {
    const order: PaletteItem["group"][] = [
      "hosts",
      "users",
      "actions",
      "pages",
    ];
    const defaultOrder: PaletteItem["group"][] = [
      "actions",
      "hosts",
      "users",
      "pages",
    ];
    const seq = query.trim() ? order : defaultOrder;
    return seq
      .map((group) => ({
        group,
        entries: items.filter((item) => item.group === group),
      }))
      .filter((section) => section.entries.length > 0);
  }, [items, query]);

  const flat = useMemo(
    () => grouped.flatMap((section) => section.entries),
    [grouped],
  );

  const clampedIndex = flat.length ? Math.min(activeIndex, flat.length - 1) : 0;
  const activeItemId = flat[clampedIndex]?.id ?? "";

  useEffect(() => {
    if (!open || !activeItemId) return;
    const active = listRef.current?.querySelector<HTMLElement>(
      `[data-cmd-id="${CSS.escape(activeItemId)}"]`,
    );
    active?.scrollIntoView({ block: "nearest" });
  }, [open, activeItemId]);

  function select(item: PaletteItem) {
    onClose();
    navigate(item.to);
  }

  if (!open) return null;

  const groupLabels: Record<PaletteItem["group"], string> = {
    actions: t("commandPalette.groups.actions"),
    pages: t("commandPalette.groups.pages"),
    hosts: t("commandPalette.groups.hosts"),
    users: t("commandPalette.groups.users"),
  };

  let cursor = 0;

  return createPortal(
    <div
      className="cmdBackdrop"
      role="presentation"
      onPointerDown={(event) => {
        if (event.target === event.currentTarget) onClose();
      }}
    >
      <dialog
        open
        aria-modal="true"
        aria-label={t("commandPalette.title")}
        className="cmdDialog"
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.preventDefault();
            event.stopPropagation();
            onClose();
          } else if (event.key === "ArrowDown") {
            event.preventDefault();
            if (flat.length) {
              setActiveIndex((prev) => (prev + 1) % flat.length);
            }
          } else if (event.key === "ArrowUp") {
            event.preventDefault();
            if (flat.length) {
              setActiveIndex((prev) => (prev - 1 + flat.length) % flat.length);
            }
          } else if (event.key === "Enter") {
            const target = flat[clampedIndex];
            if (target) {
              event.preventDefault();
              select(target);
            }
          }
        }}
      >
        <div className="cmdInputRow">
          <Search size={16} aria-hidden="true" />
          <input
            ref={inputRef}
            type="search"
            value={query}
            aria-label={t("commandPalette.placeholder")}
            placeholder={t("commandPalette.placeholder")}
            onChange={(event) => {
              setQuery(event.target.value);
              setActiveIndex(0);
            }}
          />
          <button
            type="button"
            className="cmdEsc"
            onClick={onClose}
            aria-label={t("close")}
          >
            ESC
          </button>
        </div>

        <nav
          ref={listRef}
          className="cmdList"
          aria-label={t("commandPalette.results")}
        >
          {flat.length === 0 ? (
            <div className="cmdEmpty">{t("commandPalette.empty")}</div>
          ) : (
            grouped.map((section) => (
              <div className="cmdGroup" key={section.group}>
                <div className="cmdGroupLabel">
                  {groupLabels[section.group]}
                </div>
                {section.entries.map((item) => {
                  const idx = cursor++;
                  const isActive = idx === clampedIndex;
                  return (
                    <button
                      key={item.id}
                      type="button"
                      data-cmd-id={item.id}
                      data-active={isActive}
                      aria-current={isActive ? "true" : undefined}
                      className="cmdItem"
                      onMouseEnter={() => setActiveIndex(idx)}
                      onClick={() => select(item)}
                    >
                      <span className="cmdItemIcon" aria-hidden="true">
                        {item.icon}
                      </span>
                      <span className="cmdItemBody">
                        <span className="cmdItemText">
                          <span className="cmdItemTitle">
                            {item.online !== undefined && (
                              <span
                                className={
                                  item.online
                                    ? "statusDot isOnline"
                                    : "statusDot"
                                }
                                aria-hidden="true"
                              />
                            )}
                            {item.title}
                          </span>
                          {item.subtitle && (
                            <span className="cmdItemSub">{item.subtitle}</span>
                          )}
                        </span>
                        {item.meta && (
                          <span className="cmdItemMeta">{item.meta}</span>
                        )}
                      </span>
                    </button>
                  );
                })}
              </div>
            ))
          )}
        </nav>

        <div className="cmdFoot">
          <div className="cmdHints">
            <span>
              <kbd>↑</kbd>
              <kbd>↓</kbd>
              {t("commandPalette.hintNavigate")}
            </span>
            <span>
              <kbd>↵</kbd>
              {t("commandPalette.hintOpen")}
            </span>
            <span>
              <kbd>Esc</kbd>
              {t("commandPalette.hintClose")}
            </span>
          </div>
          <span>{t("commandPalette.count", { count: flat.length })}</span>
        </div>
      </dialog>
    </div>,
    document.body,
  );
}
