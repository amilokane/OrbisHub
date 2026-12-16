import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { Node, Settings } from "../../api";
import { ErrorState } from "../../components/common";
import { Skeleton } from "../../components/ui";
import type { KernelCapabilities } from "../kernels/types";
import { HostSystemQuotaCard } from "./HostDetailTelemetry";
import { HostLatencyCard } from "./HostLatencyStrip";
import { hostTuningStatusOptions } from "./HostTuningCard";
import { HostUnlockProbeCard } from "./HostUnlockProbeCard";

type ChipTone = "success" | "warning" | "danger" | "info" | "muted";

interface ModuleChip {
  key: string;
  label: string;
  tone: ChipTone;
  to: { search: string; hash?: string };
}

function buildTabTarget(params: URLSearchParams, tab: string, hash?: string) {
  const next = new URLSearchParams(params);
  next.set("tab", tab);
  return { search: next.toString(), hash };
}

export function HostOverviewTab({
  node,
  caps,
  settings,
  settingsError,
  onRetrySettings,
  onConfigureTargets,
  params,
}: {
  node: Node;
  caps?: KernelCapabilities[];
  settings?: Settings;
  settingsError?: Error | null;
  onRetrySettings: () => void;
  onConfigureTargets: () => void;
  params: URLSearchParams;
}) {
  const { t } = useTranslation();
  const tuningStatus = useQuery(hostTuningStatusOptions(node));
  const congestion =
    tuningStatus.isEnabled && !tuningStatus.error
      ? tuningStatus.data?.snapshot?.congestion
      : undefined;

  const chips: ModuleChip[] = [];

  for (const cap of caps ?? []) {
    const st = node.kernels?.find((k) => k.kernel_type === cap.type);
    let statusLabel: string;
    let tone: ChipTone;
    if (st?.last_error?.trim()) {
      statusLabel = t("hostDetail.overview.kernelError");
      tone = "danger";
    } else if (node.online && st?.running) {
      statusLabel = t("hostDetail.overview.kernelRunning");
      tone = "success";
    } else if (st?.installed) {
      statusLabel = t("hostDetail.overview.kernelStopped");
      tone = "warning";
    } else {
      statusLabel = t("hostDetail.overview.kernelNotInstalled");
      tone = "muted";
    }
    chips.push({
      key: `kernel-${cap.type}`,
      label: `${cap.name} · ${statusLabel}`,
      tone,
      to: buildTabTarget(params, "kernels"),
    });
  }

  const unlock = node.routing?.unlock;
  if (unlock?.enabled && unlock.type) {
    const unlockType =
      unlock.type === "wireguard" ? "WireGuard" : unlock.type.toUpperCase();
    chips.push({
      key: "unlock",
      label: t("hostDetail.overview.unlockVia", { type: unlockType }),
      tone: "info",
      to: buildTabTarget(params, "network"),
    });
  } else {
    chips.push({
      key: "unlock",
      label: t("hostDetail.overview.unlockDirect"),
      tone: "muted",
      to: buildTabTarget(params, "network"),
    });
  }

  if (node.ddns?.enabled) {
    chips.push({
      key: "ddns",
      label: t(
        node.ddns.last_error
          ? "hostDetail.overview.ddnsError"
          : "hostDetail.overview.ddnsOk",
      ),
      tone: node.ddns.last_error ? "danger" : "success",
      to: buildTabTarget(params, "network", "#ddns"),
    });
  } else {
    chips.push({
      key: "ddns",
      label: t("hostDetail.overview.ddnsOff"),
      tone: "muted",
      to: buildTabTarget(params, "network", "#ddns"),
    });
  }

  if (congestion) {
    chips.push({
      key: "congestion",
      label: t("hostDetail.overview.congestion", {
        algo: congestion.toUpperCase(),
      }),
      tone: congestion.toLowerCase() === "bbr" ? "success" : "muted",
      to: buildTabTarget(params, "system"),
    });
  }

  return (
    <div className="overviewLayout">
      <div className="overviewGrid">
        <div className="overviewCol">
          <HostSystemQuotaCard node={node} />
        </div>
        <div className="overviewCol">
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
      </div>

      {chips.length > 0 && (
        <nav
          className="overviewModulesBar"
          aria-label={t("hostDetail.overview.moduleStatus")}
        >
          <span className="overviewModulesLabel">
            {t("hostDetail.overview.moduleStatus")}
          </span>
          <div className="overviewModuleChips">
            {chips.map((chip) => (
              <Link
                key={chip.key}
                to={chip.to}
                preventScrollReset
                className="overviewModuleChip"
              >
                <span
                  className="overviewModuleDot"
                  data-tone={chip.tone}
                  aria-hidden="true"
                />
                <span>{chip.label}</span>
              </Link>
            ))}
          </div>
        </nav>
      )}
    </div>
  );
}
