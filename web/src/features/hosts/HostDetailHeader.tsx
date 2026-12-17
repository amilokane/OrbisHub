import { useQuery } from "@tanstack/react-query";
import {
  CalendarClock,
  Check,
  Copy,
  Pencil,
  RotateCcw,
  Terminal,
  Trash2,
} from "lucide-react";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, type To } from "react-router-dom";
import { toast } from "sonner";
import type { Node } from "../../api";
import { copyText } from "../../clipboard";
import { StatusBadge } from "../../components/common";
import { ActionMenu } from "../../components/common/ManagementTools";
import { Badge, Button } from "../../components/ui";
import type { KernelCapabilities } from "../kernels/types";
import type { HostAction } from "./HostActions";
import {
  HostLastSeen,
  expirySummary,
  hostNetworkSummary,
} from "./HostDetailTelemetry";
import { HostRoleBadges } from "./HostRoleBadges";
import { AgentInfo, HostPendingAction } from "./HostSummary";
import { hostTuningStatusOptions } from "./HostTuningCard";

function uptime(seconds: number, language: string) {
  const [unit, divisor] =
    seconds >= 86400
      ? (["day", 86400] as const)
      : seconds >= 3600
        ? (["hour", 3600] as const)
        : seconds >= 60
          ? (["minute", 60] as const)
          : (["second", 1] as const);
  return new Intl.NumberFormat(language, {
    style: "unit",
    unit,
    unitDisplay: "short",
  }).format(Math.floor(seconds / divisor));
}

function CopyAddress({ address }: { address: string }) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(false), 1800);
    return () => window.clearTimeout(timer);
  }, [copied]);
  const Icon = copied ? Check : Copy;
  return (
    <button
      type="button"
      className="detailCopyAddress"
      aria-label={t("hostDetail.copyAddress", { address })}
      title={t("hostDetail.copyAddress", { address })}
      onClick={async () => {
        try {
          if (!(await copyText(address))) {
            toast.error(t("failed"));
            return;
          }
          setCopied(true);
          toast.success(t("copied"));
        } catch {
          toast.error(t("failed"));
        }
      }}
    >
      <span>{address}</span>
      <Icon size={12} aria-hidden="true" />
    </button>
  );
}

interface RuntimeProps {
  node: Node;
  caps?: KernelCapabilities[];
  tabTarget: (tab: "kernels" | "network" | "system", hash?: string) => To;
}

function RuntimePills({ node, caps, tabTarget }: RuntimeProps) {
  const { t } = useTranslation();
  const status = useQuery(hostTuningStatusOptions(node));
  const congestion =
    status.isEnabled && !status.error
      ? status.data?.snapshot?.congestion?.trim().toUpperCase()
      : undefined;
  const network = hostNetworkSummary(node, t);
  const kernels = (node.kernels ?? []).filter(
    (kernel) =>
      kernel.last_error?.trim() ||
      (node.online && (kernel.running || kernel.installed)),
  );
  if (!kernels.length && !network.unlock && !network.ddns && !congestion)
    return null;

  return (
    <nav
      className="detailRuntime"
      aria-label={t("hostDetail.overview.moduleStatus")}
    >
      {kernels.map((kernel) => {
        const error = kernel.last_error?.trim();
        const name =
          caps?.find((cap) => cap.type === kernel.kernel_type)?.name ??
          kernel.kernel_type;
        const state = t(
          error
            ? "hostDetail.overview.kernelError"
            : kernel.running
              ? "hostDetail.overview.kernelRunning"
              : "hostDetail.overview.kernelStopped",
        );
        return (
          <Link
            key={kernel.kernel_type}
            to={tabTarget("kernels")}
            preventScrollReset
            className={`badge ${error ? "danger" : kernel.running ? "success" : "warning"}`}
            title={error || t("hostDetail.tabs.kernels")}
          >
            <b />
            {t("hostsUI.kernelState", { name, state })}
          </Link>
        );
      })}
      {network.unlock && (
        <Link
          to={tabTarget("network")}
          preventScrollReset
          className="badge info"
        >
          {network.unlock}
        </Link>
      )}
      {network.ddns && (
        <Link
          to={tabTarget("network", "#ddns")}
          preventScrollReset
          className={`badge ${network.ddnsError ? "danger" : "success"}`}
          title={network.ddnsError || t("ddns.title")}
        >
          {network.ddns}
        </Link>
      )}
      {congestion && (
        <Link
          to={tabTarget("system")}
          preventScrollReset
          className={`badge ${congestion === "BBR" ? "success" : "info"}`}
          title={t("hostDetail.overview.congestion", { algo: congestion })}
        >
          {congestion}
        </Link>
      )}
    </nav>
  );
}

export function HostDetailHeader({
  node,
  caps,
  tabTarget,
  onAction,
}: RuntimeProps & {
  onAction: (action: HostAction) => void;
}) {
  const { t, i18n } = useTranslation();
  const expiry = expirySummary(node.expire_at);
  const visibleTags = (node.tags ?? []).slice(0, 2);
  const extraTags = (node.tags ?? []).slice(2);
  return (
    <header className="hostDetailHeader">
      <div className="hostDetailIdentity">
        <div className="detailIdentityLine">
          <h1>{node.name}</h1>
          <StatusBadge online={node.online} />
          <HostRoleBadges node={node} />
          <HostPendingAction node={node} />
          {expiry?.tone && (
            <Badge
              className={expiry.tone}
              title={expiry.date.toLocaleString(i18n.language)}
            >
              <CalendarClock size={12} aria-hidden="true" />
              {expiry.tone === "danger"
                ? t("hostDetail.overview.expiredShort")
                : t("hostViews.remaining", { days: expiry.days })}
            </Badge>
          )}
        </div>
        <div className="detailMeta">
          {node.host && <CopyAddress key={node.host} address={node.host} />}
          {(node.online || node.agent_version || node.os || node.arch) && (
            <AgentInfo node={node} />
          )}
          {!node.online && <HostLastSeen node={node} />}
          {node.online && node.uptime_sec > 0 && (
            <small>
              {t("hostDetail.uptime", {
                time: uptime(node.uptime_sec, i18n.language),
              })}
            </small>
          )}
          {visibleTags.length > 0 && (
            <span className="detailMetaTags">
              {visibleTags.map((tag) => (
                <Badge className="detailTag" key={tag} title={tag}>
                  #{tag}
                </Badge>
              ))}
              {extraTags.length > 0 && (
                <small
                  className="detailExtraTags"
                  title={extraTags.join(t("management.separator"))}
                >
                  {t("hostDetail.overview.moreTags", {
                    count: extraTags.length,
                  })}
                </small>
              )}
            </span>
          )}
          <RuntimePills node={node} caps={caps} tabTarget={tabTarget} />
        </div>
        {node.remark && (
          <p className="detailRemark" title={node.remark}>
            {node.remark}
          </p>
        )}
      </div>
      <div className="detailHeaderActions">
        <Button className="sm primary" onClick={() => onAction("deploy")}>
          <Terminal size={14} aria-hidden="true" />
          {t("hostDetail.deploy")}
        </Button>
        <Button className="sm" onClick={() => onAction("edit")}>
          <Pencil size={13} aria-hidden="true" />
          {t("edit")}
        </Button>
        <ActionMenu
          aria-label={t("hostsUI.more", { name: node.name })}
          groups={[
            [
              {
                id: "reset",
                label: t("hostDetail.resetToken"),
                icon: <RotateCcw size={15} />,
                disabled: Boolean(node.pending_action),
                onSelect: () => onAction("reset"),
              },
            ],
            [
              {
                id: "remove",
                label: t(
                  node.pending_action === "delete" ? "forceRemove" : "remove",
                ),
                icon: <Trash2 size={15} />,
                danger: true,
                onSelect: () => onAction("remove"),
              },
            ],
          ]}
        />
      </div>
    </header>
  );
}
