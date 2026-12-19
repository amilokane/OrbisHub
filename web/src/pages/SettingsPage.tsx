import {
  Activity,
  ArrowUpCircle,
  Bell,
  DatabaseBackup,
  ShieldCheck,
  SlidersHorizontal,
} from "lucide-react";
import {
  Suspense,
  lazy,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, Navigate, useSearchParams } from "react-router-dom";
import { type Settings, useResource } from "../api";
import { ConfirmDialog, ErrorState, PageHeader } from "../components/common";
import { Skeleton } from "../components/ui";
import { GeneralSettingsTab } from "../features/settings/GeneralSettingsTab";
import "../features/settings/settings.css";

const LatencySettingsCard = lazy(() =>
  import("../features/latency/LatencySettingsCard").then((m) => ({
    default: m.LatencySettingsCard,
  })),
);
const BackupSettingsTab = lazy(() =>
  import("../features/settings/BackupSettingsTab").then((m) => ({
    default: m.BackupSettingsTab,
  })),
);
const SecuritySettingsTab = lazy(() =>
  import("../features/settings/SecuritySettingsTab").then((m) => ({
    default: m.SecuritySettingsTab,
  })),
);
const SystemUpdateTab = lazy(() =>
  import("../features/settings/SystemUpdateTab").then((m) => ({
    default: m.SystemUpdateTab,
  })),
);
const TelegramSettingsTab = lazy(() =>
  import("../features/settings/TelegramSettingsTab").then((m) => ({
    default: m.TelegramSettingsTab,
  })),
);

const tabs = [
  ["general", SlidersHorizontal],
  ["latency", Activity],
  ["notifications", Bell],
  ["backup", DatabaseBackup],
  ["security", ShieldCheck],
  ["update", ArrowUpCircle],
] as const;

export default function SettingsPage() {
  const { t } = useTranslation();
  const settings = useResource<Settings>("settings");
  const [params, setParams] = useSearchParams();
  const [dirty, setDirty] = useState(false);
  const dirtyRef = useRef(false);
  const changeDirty = useCallback((value: boolean) => {
    dirtyRef.current = value;
    setDirty(value);
  }, []);
  const [target, setTarget] = useState<(typeof tabs)[number][0]>();
  useEffect(() => {
    if (!dirty) return;
    const warn = (event: BeforeUnloadEvent) => {
      if (!dirtyRef.current) return;
      event.preventDefault();
      event.returnValue = "";
    };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [dirty]);
  const rawTab = params.get("tab");
  const openAuditDrawer = rawTab === "audit" || params.get("view") === "audit";
  const active =
    rawTab === "audit" ? "security" : tabs.find(([key]) => key === rawTab)?.[0];
  const activeLink = useRef<HTMLAnchorElement>(null);
  useEffect(() => {
    const link = activeLink.current;
    const nav = link?.parentElement;
    if (active && link && nav && nav.scrollWidth > nav.clientWidth) {
      link.scrollIntoView({ block: "nearest", inline: "nearest" });
    }
  }, [active]);
  function search(tab: (typeof tabs)[number][0]) {
    const next = new URLSearchParams(params);
    next.set("tab", tab);
    next.delete("view");
    return { search: next.toString() };
  }
  if (!active) return <Navigate replace to={search("general")} />;
  const data = settings.data;
  return (
    <div className="settingsShell">
      <PageHeader title={t("settings")} desc={t("settingsDesc")} />
      <nav className="settingsNav" aria-label={t("settingsUI.navigation")}>
        {tabs.map(([tab, Icon]) => (
          <Link
            key={tab}
            ref={active === tab ? activeLink : undefined}
            to={search(tab)}
            onClick={(event) => {
              if (
                dirty &&
                tab !== active &&
                !event.ctrlKey &&
                !event.metaKey &&
                !event.shiftKey &&
                !event.altKey
              ) {
                event.preventDefault();
                setTarget(tab);
              }
            }}
            aria-current={active === tab ? "page" : undefined}
          >
            <Icon size={15} strokeWidth={1.75} aria-hidden="true" />
            <span>{t(`settingsUI.tabs.${tab}`)}</span>
          </Link>
        ))}
      </nav>
      <div className="settingsCanvas">
        <Suspense fallback={<Skeleton />}>
          {active === "backup" ? (
            <BackupSettingsTab
              hubPublicURL={data?.hub_public_url}
              settings={data}
              onDirtyChange={changeDirty}
            />
          ) : active === "security" ? (
            <SecuritySettingsTab
              initialAuditOpen={openAuditDrawer}
              onAuditClose={() => {
                if (openAuditDrawer) {
                  setParams(search("security").search, { replace: true });
                }
              }}
            />
          ) : active === "update" ? (
            <SystemUpdateTab />
          ) : !data ? (
            settings.error ? (
              <ErrorState error={settings.error} retry={settings.refetch} />
            ) : (
              <Skeleton />
            )
          ) : active === "general" ? (
            <GeneralSettingsTab onDirtyChange={changeDirty} settings={data} />
          ) : active === "latency" ? (
            <LatencySettingsCard
              onDirtyChange={changeDirty}
              saved={data.latency_targets}
            />
          ) : (
            <TelegramSettingsTab onDirtyChange={changeDirty} settings={data} />
          )}
        </Suspense>
      </div>
      {target && (
        <ConfirmDialog
          variant="danger"
          title={t("settingsUI.unsaved")}
          message={t("settingsUI.discardPrompt")}
          confirmLabel={t("settingsUI.discard")}
          onClose={() => setTarget(undefined)}
          onConfirm={() => {
            setParams(search(target).search);
            setTarget(undefined);
          }}
        />
      )}
    </div>
  );
}
