import { useMutation } from "@tanstack/react-query";
import { Globe, Info, Loader2, Sparkles, TriangleAlert } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type DetectedAddressResult,
  type Node,
  type Settings,
  api,
  bytes,
  client,
} from "../../api";
import { ErrorState } from "../../components/common";
import { Badge, Button, Card, Skeleton } from "../../components/ui";
import { updateNodeCaches } from "../latency/latencyModel";
import { HostOverviewKpis } from "./HostDetailTelemetry";
import { HostLatencyCard } from "./HostLatencyStrip";
import { HostMetricsPanel } from "./HostMetricsPanel";
import { HostUnlockProbeCard } from "./HostUnlockProbeCard";

function HostAddressDetectCard({ node }: { node: Node }) {
  const { t } = useTranslation();
  const [detected, setDetected] = useState<DetectedAddressResult | null>(null);

  const detectMut = useMutation({
    mutationFn: () =>
      api<DetectedAddressResult>(`nodes/${node.id}/detect-addresses`, "POST"),
    onSuccess: (res) => {
      setDetected(res);
      if (res.error) toast.error(res.error);
    },
    onError: (err) => toast.error(err.message),
  });

  const adoptMut = useMutation({
    mutationFn: (patch: Record<string, unknown>) =>
      api<Node>(`nodes/${node.id}`, "PUT", patch),
    onSuccess: async (updated) => {
      await updateNodeCaches(updated, () => updated);
      void client.invalidateQueries({ queryKey: ["dashboard"] });
      toast.success(t("saved"));
    },
    onError: (err) => toast.error(err.message),
  });

  if (!node.online) return null;

  const egress = detected?.egress_ipv4 ?? detected?.egress_ipv6;
  const blankProfilePatch: Record<string, string> = {};
  if (egress) {
    if (!node.country && egress.country)
      blankProfilePatch.country = egress.country;
    if (!node.city && egress.city) blankProfilePatch.city = egress.city;
    if (!node.provider && (egress.isp || egress.org))
      blankProfilePatch.provider = egress.isp || egress.org || "";
  }
  const canFillProfile = Object.keys(blankProfilePatch).length > 0;

  return (
    <Card className="stack" style={{ padding: 14, gap: 10 }}>
      <div className="row spread">
        <div className="row" style={{ gap: 8 }}>
          <Globe size={15} aria-hidden="true" />
          <strong>{t("addressDetect.title")}</strong>
          {!node.host && (
            <Badge className="warning">{t("addressDetect.hostEmpty")}</Badge>
          )}
        </div>
        <Button
          type="button"
          className="sm"
          disabled={detectMut.isPending}
          onClick={() => detectMut.mutate()}
        >
          {detectMut.isPending ? (
            <Loader2 size={13} className="uiSpin" aria-hidden="true" />
          ) : (
            <Sparkles size={13} aria-hidden="true" />
          )}
          {t("addressDetect.detect")}
        </Button>
      </div>
      {detected && (
        <div className="stack" style={{ gap: 8 }}>
          {detected.ddns_enabled && (
            <small style={{ color: "var(--warning)" }}>
              {t("addressDetect.ddnsWarning")}
            </small>
          )}
          <div className="row" style={{ flexWrap: "wrap", gap: 8 }}>
            {detected.ipv4 && (
              <div className="row" style={{ gap: 6 }}>
                <Badge className="info">IPv4: {detected.ipv4}</Badge>
                {node.host !== detected.ipv4 && (
                  <Button
                    type="button"
                    className="sm"
                    disabled={adoptMut.isPending}
                    onClick={() => adoptMut.mutate({ host: detected.ipv4 })}
                  >
                    {t("addressDetect.adoptIPv4")}
                  </Button>
                )}
              </div>
            )}
            {detected.ipv6 && (
              <div className="row" style={{ gap: 6 }}>
                <Badge className="info">IPv6: {detected.ipv6}</Badge>
                {node.host !== detected.ipv6 && (
                  <Button
                    type="button"
                    className="sm"
                    disabled={adoptMut.isPending}
                    onClick={() => adoptMut.mutate({ host: detected.ipv6 })}
                  >
                    {t("addressDetect.adoptIPv6")}
                  </Button>
                )}
              </div>
            )}
            {canFillProfile && (
              <Button
                type="button"
                className="sm"
                disabled={adoptMut.isPending}
                onClick={() => adoptMut.mutate(blankProfilePatch)}
              >
                {t("addressDetect.fillBlankProfile")}
              </Button>
            )}
          </div>
          {!detected.ipv4 && !detected.ipv6 && !detected.error && (
            <small>{t("addressDetect.noneDetected")}</small>
          )}
        </div>
      )}
    </Card>
  );
}

function TrafficStatus({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const stats = node.traffic_outbox;
  if (!node.online || !stats) return null;

  const error = stats.last_persist_error;
  const loss = !!stats.dropped_samples || !!stats.overflow_batches;
  const queued = stats.queued_batches ?? 0;
  // Each of the two kernels can have one fresh batch in a normal report cycle.
  if (!error && !loss && queued <= 2) return null;

  const lastLoss = (seconds?: number) =>
    seconds
      ? t("hostDetail.outbox.lastLoss", {
          time: new Date(seconds * 1000).toLocaleString(i18n.language),
        })
      : "";
  return (
    <div
      className="overviewSyncWarnings"
      data-tone={loss ? "loss" : error ? "warning" : "info"}
      role={error ? "alert" : "status"}
    >
      {loss || error ? (
        <TriangleAlert size={15} aria-hidden="true" />
      ) : (
        <Info size={15} aria-hidden="true" />
      )}
      <div>
        {error && (
          <span>
            <strong>{t("hostDetail.outbox.failed")}</strong>
            {" · "}
            {t(`hostDetail.outbox.${error}`)}
            {" · "}
            {t("hostDetail.outbox.pending", {
              samples: stats.pending_samples ?? 0,
              failures: stats.persist_failures ?? 0,
            })}
          </span>
        )}
        {queued > 0 && <span>{t("hostDetail.outbox.queued", { queued })}</span>}
        {!!stats.dropped_samples && (
          <span>
            {t("hostDetail.outbox.dropped", {
              samples: stats.dropped_samples,
              up: bytes(stats.dropped_upload ?? 0),
              down: bytes(stats.dropped_download ?? 0),
            })}
            {lastLoss(stats.last_dropped_at)}
          </span>
        )}
        {!!stats.overflow_batches && (
          <span>
            {t("hostDetail.outbox.overflow", {
              batches: stats.overflow_batches,
              up: bytes(stats.overflow_upload ?? 0),
              down: bytes(stats.overflow_download ?? 0),
            })}
            {lastLoss(stats.last_overflow_at)}
          </span>
        )}
      </div>
    </div>
  );
}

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
      <TrafficStatus node={node} />
      <HostAddressDetectCard node={node} />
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
