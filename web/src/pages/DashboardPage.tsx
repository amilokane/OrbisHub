import { useMutation } from "@tanstack/react-query";
import { ChevronDown, Network, Plus, Server, UserPlus } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type Dashboard,
  type NodeLatency,
  type Settings,
  type TrafficSummary,
  api,
  client,
  useResource,
} from "../api";
import { ErrorState } from "../components/common";
import { ActionMenu } from "../components/common/ManagementTools";
import { Button, Skeleton } from "../components/ui";
import { DashboardCharts } from "../features/dashboard/DashboardCharts";
import {
  IncidentBanner,
  OnboardingBanner,
} from "../features/dashboard/OverviewBanners";
import {
  type HealthTab,
  OverviewNotificationBell,
} from "../features/dashboard/OverviewLists";
import { OverviewStats } from "../features/dashboard/OverviewStats";
import { dashboardTodos } from "../features/dashboard/health";
import { effectiveTargets } from "../features/latency/latencyModel";
import "../features/dashboard/overview.css";

export default function DashboardPage() {
  const { t } = useTranslation();
  const [range, setRange] = useState<TrafficSummary["range"]>("24h");
  const [tab, setTab] = useState<HealthTab>("todos");
  const [notifyOpen, setNotifyOpen] = useState(false);
  const dashboard = useResource<Dashboard>("dashboard", 5000);
  const settings = useResource<Settings>("settings");
  const traffic = useResource<TrafficSummary>(
    `traffic/summary?range=${range}`,
    60000,
  );
  const data = dashboard.data;

  const online = (data?.nodes ?? []).filter(
    (n) =>
      n.enabled &&
      n.online &&
      effectiveTargets(n, settings.data?.latency_targets ?? []).length > 0,
  );
  const probeAll = useMutation({
    mutationFn: async () => {
      const results = await Promise.allSettled(
        online.map((n) => api<NodeLatency>(`nodes/${n.id}/probe`, "POST")),
      );
      const failures: string[] = [];
      let count = 0;
      for (const [index, result] of results.entries()) {
        if (result.status === "rejected")
          failures.push(`${online[index].name} · ${String(result.reason)}`);
        else if (result.value.points?.length) count++;
      }
      return {
        count,
        failures,
        skipped: online.length - count - failures.length,
      };
    },
    onSuccess: async ({ count, failures, skipped }) => {
      await Promise.all([
        client.invalidateQueries({ queryKey: ["dashboard"] }),
        client.invalidateQueries({ queryKey: ["nodes"] }),
      ]);
      if (failures.length || skipped) {
        const message = t("dashboard.probeSummary", {
          count,
          failed: failures.length,
          skipped,
        });
        const notify = count ? toast.warning : toast.error;
        notify(message, { description: failures.slice(0, 3).join(" · ") });
      } else if (count) toast.success(t("dashboard.probeAllDone", { count }));
      else toast.info(t("dashboard.probeAllEmpty"));
    },
    onError: (err) => toast.error(err.message),
  });

  const todos = dashboardTodos(
    data?.nodes ?? [],
    data?.alert_users ?? [],
    data?.alert_certs ?? [],
    data?.relays ?? [],
    t,
  );
  const syncPaused = dashboard.isError || dashboard.fetchStatus === "paused";
  const summary = traffic.data;
  const trafficStatus = summary ? undefined : traffic.error ? (
    <>
      <span role="alert">{traffic.error.message}</span>
      <Button className="sm" onClick={() => traffic.refetch()}>
        {t("retry")}
      </Button>
    </>
  ) : (
    t("loading")
  );

  function showTodos() {
    setTab("todos");
    setNotifyOpen(true);
  }

  const onlineProbingCount = online.length;
  return (
    <div className="overview">
      <header className="overviewHeader">
        <div className="overviewTitle">
          <h1>{t("home")}</h1>
          <span
            className="overviewSync"
            data-state={syncPaused ? "paused" : data ? "live" : "pending"}
            title={t("dashboard.refreshHint")}
          >
            {t(
              syncPaused
                ? "dashboard.refreshPaused"
                : data
                  ? "dashboard.live"
                  : "loading",
            )}
          </span>
        </div>

        <div className="overviewActions">
          <fieldset className="overviewRange" aria-label={t("dashboard.range")}>
            {(["24h", "7d", "30d", "all"] as const).map((value) => (
              <button
                key={value}
                type="button"
                aria-pressed={range === value}
                onClick={() => setRange(value)}
              >
                {t(`dashboard.ranges.${value}`)}
              </button>
            ))}
          </fieldset>
          <ActionMenu
            aria-label={t("dashboard.quickCreate")}
            triggerClassName="primary"
            trigger={
              <>
                <Plus size={14} aria-hidden="true" />
                {t("dashboard.quickCreate")}
                <ChevronDown size={12} aria-hidden="true" />
              </>
            }
            groups={[
              [
                {
                  id: "add-host",
                  label: t("dashboard.addHost"),
                  icon: <Server size={14} />,
                  to: "/hosts?create=1",
                },
                {
                  id: "new-inbound",
                  label: t("newInbound"),
                  icon: <Network size={14} />,
                  to: "/inbounds?tab=managed&create=1",
                },
                {
                  id: "new-user",
                  label: t("newUser"),
                  icon: <UserPlus size={14} />,
                  to: "/users?create=1",
                },
              ],
            ]}
          />
          {data && (
            <OverviewNotificationBell
              data={data}
              todos={todos}
              open={notifyOpen}
              setOpen={setNotifyOpen}
              tab={tab}
              setTab={setTab}
            />
          )}
        </div>
      </header>

      {data ? (
        <>
          <OnboardingBanner data={data} />
          <IncidentBanner todos={todos} onViewAll={showTodos} />
          <OverviewStats data={data} summary={summary} range={range} />
          <DashboardCharts
            data={data}
            summary={summary}
            range={range}
            status={trafficStatus}
            targets={settings.data?.latency_targets ?? []}
            onProbeAll={
              onlineProbingCount > 0 ? () => probeAll.mutate() : undefined
            }
            probing={probeAll.isPending}
          />
        </>
      ) : dashboard.error ? (
        <ErrorState error={dashboard.error} retry={dashboard.refetch} />
      ) : (
        <Skeleton />
      )}
    </div>
  );
}
