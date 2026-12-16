import {
  Activity,
  ArrowUpCircle,
  Bell,
  DatabaseBackup,
  FileText,
  ShieldCheck,
  SlidersHorizontal,
} from "lucide-react";
import { Fragment, useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, Navigate, useSearchParams } from "react-router-dom";
import { type Settings, useResource } from "../api";
import { ConfirmDialog, ErrorState, PageHeader } from "../components/common";
import { Skeleton } from "../components/ui";
import { LatencySettingsCard } from "../features/latency/LatencySettingsCard";
import { AuditLogsTab } from "../features/settings/AuditLogsTab";
import { BackupSettingsTab } from "../features/settings/BackupSettingsTab";
import { GeneralSettingsTab } from "../features/settings/GeneralSettingsTab";
import { SecuritySettingsTab } from "../features/settings/SecuritySettingsTab";
import { SystemUpdateTab } from "../features/settings/SystemUpdateTab";
import { TelegramSettingsTab } from "../features/settings/TelegramSettingsTab";
import "../features/settings/settings.css";

const tabs = [
  ["general", SlidersHorizontal],
  ["latency", Activity],
  ["notifications", Bell],
  ["backup", DatabaseBackup],
  ["security", ShieldCheck],
  ["audit", FileText],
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
  const active = tabs.find(([key]) => key === params.get("tab"))?.[0];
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
    return { search: next.toString() };
  }
  if (!active) return <Navigate replace to={search("general")} />;
  const data = settings.data;
  return (
    <div className="settingsShell">
      <PageHeader title={t("settings")} desc={t("settingsDesc")} />
      <div className="settingsLayout">
        <nav className="settingsNav" aria-label={t("settingsUI.navigation")}>
          {tabs.map(([tab, Icon]) => (
            <Fragment key={tab}>
              {tab === "security" && <hr className="settingsNavDivider" />}
              <Link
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
                {t(`settingsUI.tabs.${tab}`)}
              </Link>
            </Fragment>
          ))}
        </nav>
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
        <div className="settingsCanvas">
          {active === "backup" ? (
            <BackupSettingsTab hubPublicURL={data?.hub_public_url} />
          ) : active === "security" ? (
            <SecuritySettingsTab />
          ) : active === "audit" ? (
            <AuditLogsTab />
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
        </div>
      </div>
    </div>
  );
}
