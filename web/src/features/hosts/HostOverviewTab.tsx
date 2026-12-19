import { TriangleAlert } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { Node, Settings } from "../../api";
import { ErrorState } from "../../components/common";
import { Skeleton } from "../../components/ui";
import { HostOverviewKpis } from "./HostDetailTelemetry";
import { HostLatencyCard } from "./HostLatencyStrip";
import { HostMetricsPanel } from "./HostMetricsPanel";
import { HostUnlockProbeCard } from "./HostUnlockProbeCard";

function SyncWarnings({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const warnings = Object.entries(node.sync_results ?? {}).flatMap(
    ([kind, result]) => {
      if (!result.error) return [];
      return (
        <span key={kind}>
          <strong>
            {kind === "port_hopping" ? t("hostDetail.hopSync") : kind}
          </strong>
          {" · "}
          {t(`hostDetail.syncFailure.${result.error}`)}
          {!!result.retry_at &&
            ` · ${t("hostDetail.syncRetry", {
              time: new Date(result.retry_at * 1000).toLocaleString(
                i18n.language,
              ),
            })}`}
        </span>
      );
    },
  );
  if (!warnings.length) return null;
  return (
    <div className="overviewSyncWarnings" role="alert">
      <TriangleAlert size={15} aria-hidden="true" />
      <div>{warnings}</div>
    </div>
  );
}

export function HostOverviewTab({
  node,
  settings,
  settingsError,
  onRetrySettings,
  onConfigureTargets,
}: {
  node: Node;
  settings?: Settings;
  settingsError?: Error | null;
  onRetrySettings: () => void;
  onConfigureTargets: () => void;
}) {
  return (
    <div className="overviewLayout">
      <SyncWarnings node={node} />
      <HostOverviewKpis node={node} />
      <div className="overviewDiagGrid">
        {settings ? (
          <HostLatencyCard
            node={node}
            targets={settings.latency_targets ?? []}
            targetsReady
            onConfigure={onConfigureTargets}
          />
        ) : settingsError ? (
          <ErrorState error={settingsError} retry={onRetrySettings} />
        ) : (
          <Skeleton />
        )}
        <HostUnlockProbeCard node={node} />
      </div>
      <HostMetricsPanel node={node} />
    </div>
  );
}
