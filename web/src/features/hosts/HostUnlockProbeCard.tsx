import { useMutation } from "@tanstack/react-query";
import { Globe, Radar, RefreshCw, ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type EgressIPInfo,
  type Node,
  type NodeUnlockProbe,
  type UnlockServiceResult,
  api,
} from "../../api";
import { SectionCard } from "../../components/common";
import { ActionMenu } from "../../components/common/ManagementTools";
import { Badge, Button } from "../../components/ui";
import { relativeTime } from "../../relativeTime";
import { updateNodeCaches } from "../latency/latencyModel";
import "./routing.css";

const ipTypeLabels = {
  isp: "unlockProbe.ipType.isp",
  hosting: "unlockProbe.ipType.hosting",
  unknown: "unlockProbe.ipType.unknown",
} as const;

const statusLabels = {
  unlocked: "unlockProbe.status.unlocked",
  originals: "unlockProbe.status.originals",
  blocked: "unlockProbe.status.blocked",
  error: "unlockProbe.status.error",
} as const;

const statusTone: Record<string, string> = {
  unlocked: "success",
  originals: "warning",
  blocked: "danger",
  error: "",
};

function compactServiceMark(svc: UnlockServiceResult) {
  if (svc.status === "unlocked") return svc.region ? `✓ ${svc.region}` : "✓";
  if (svc.status === "originals") return svc.region ? `~ ${svc.region}` : "~";
  if (svc.status === "blocked") return "✗";
  return "!";
}

function CompactIPRow({
  label,
  info,
  missingFamily,
}: {
  label: string;
  info?: EgressIPInfo | null;
  missingFamily?: string;
}) {
  const { t } = useTranslation();
  const geo = [info?.country_code || info?.country, info?.isp || info?.org]
    .filter(Boolean)
    .join(" · ");
  const fullTip = info?.ip
    ? [
        info.ip,
        [info.country_code, info.country, info.region, info.city]
          .filter(Boolean)
          .join(" / "),
        [info.asn, info.isp || info.org].filter(Boolean).join(" · "),
      ]
        .filter(Boolean)
        .join("\n")
    : undefined;

  return (
    <div className="unlockCompactIpRow" title={fullTip}>
      <span className="unlockCompactIpLabel">{label}</span>
      {info?.ip ? (
        <>
          <code className="unlockCompactIpAddr">{info.ip}</code>
          <span className="unlockCompactIpMeta">
            {geo && <small>{geo}</small>}
            {info.ip_type && info.ip_type !== "unknown" && (
              <Badge className={info.ip_type === "isp" ? "success" : ""}>
                {t(
                  ipTypeLabels[info.ip_type as keyof typeof ipTypeLabels] ??
                    "unlockProbe.ipType.unknown",
                )}
              </Badge>
            )}
          </span>
        </>
      ) : (
        <span className="muted">—</span>
      )}
      {missingFamily && (
        <small className="unlockMissingIp">{missingFamily} —</small>
      )}
    </div>
  );
}

function useUnlockProbeMutation(node: Node) {
  const { t } = useTranslation();
  return useMutation({
    mutationFn: (via: "direct" | "unlock") =>
      api<NodeUnlockProbe>(`nodes/${node.id}/unlock-probe`, "POST", { via }),
    onSuccess: async (res) => {
      await updateNodeCaches(node, (cur) => ({ ...cur, unlock_probe: res }));
      toast.success(t("unlockProbe.done"));
    },
    onError: (e) => toast.error(e.message),
  });
}

export function HostUnlockProbeCard({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const data = node.unlock_probe;
  const hasDialableUnlock =
    !!node.routing?.unlock?.enabled &&
    (node.routing.unlock.type === "socks5" ||
      node.routing.unlock.type === "http");
  const probe = useUnlockProbeMutation(node);
  const repeatUnlock = hasDialableUnlock && data?.via === "unlock";
  const hasV6 = !!data?.ipv6?.ip?.trim();
  const hasV4 = !!data?.ipv4?.ip?.trim();

  return (
    <SectionCard
      compact
      icon={<Radar size={16} />}
      title={
        <>
          <span title={t("unlockProbe.title")}>
            {t("hostDetail.overview.unlockTitle", "出口与解锁")}
          </span>
          {data && (
            <Badge className={data.via === "unlock" ? "info" : ""}>
              <Globe size={11} aria-hidden="true" />
              {t(
                data.via === "unlock"
                  ? "unlockProbe.viaUnlock"
                  : "unlockProbe.viaDirect",
              )}
            </Badge>
          )}
        </>
      }
      className="overviewUnlockCard"
      actions={
        <>
          <Button
            className="sm subtle"
            disabled={!node.online || probe.isPending}
            title={t(
              repeatUnlock
                ? "unlockProbe.probeUnlockShort"
                : "unlockProbe.probeDirectShort",
            )}
            onClick={() => probe.mutate(repeatUnlock ? "unlock" : "direct")}
          >
            <RefreshCw
              size={13}
              aria-hidden="true"
              className={probe.isPending ? "uiSpin" : undefined}
            />
            {t(probe.isPending ? "loading" : "unlockProbe.reprobe")}
          </Button>
          {hasDialableUnlock && (
            <ActionMenu
              aria-label={t("hostDetail.overview.moreActions")}
              groups={[
                [
                  {
                    id: repeatUnlock ? "probe-direct" : "probe-unlock",
                    label: t(
                      repeatUnlock
                        ? "unlockProbe.probeDirectShort"
                        : "unlockProbe.probeUnlockShort",
                    ),
                    icon: repeatUnlock ? (
                      <Globe size={14} />
                    ) : (
                      <ShieldCheck size={14} />
                    ),
                    disabled: !node.online || probe.isPending,
                    onSelect: () =>
                      probe.mutate(repeatUnlock ? "direct" : "unlock"),
                  },
                ],
              ]}
            />
          )}
        </>
      }
    >
      {!data ? (
        <p className="unlockEmpty">{t("unlockProbe.empty")}</p>
      ) : (
        <>
          <div className="unlockCompactIpList">
            {(hasV4 || !hasV6) && (
              <CompactIPRow
                label="IPv4"
                info={data.ipv4}
                missingFamily={!hasV6 ? "IPv6" : undefined}
              />
            )}
            {hasV6 && (
              <CompactIPRow
                label="IPv6"
                info={data.ipv6}
                missingFamily={!hasV4 ? "IPv4" : undefined}
              />
            )}
          </div>

          {!!data.services?.length && (
            <div className="unlockCompactSvcGrid">
              {data.services.map((svc) => {
                const statusText = t(
                  statusLabels[svc.status as keyof typeof statusLabels] ??
                    "unlockProbe.status.error",
                );
                const tip = [
                  svc.name,
                  statusText,
                  svc.region,
                  svc.detail,
                  svc.latency_ms ? `${svc.latency_ms} ms` : undefined,
                ]
                  .filter(Boolean)
                  .join(" · ");
                return (
                  <div
                    key={svc.key}
                    className="unlockCompactSvcItem"
                    title={tip}
                  >
                    <span className="unlockCompactSvcName">{svc.name}</span>
                    <Badge className={statusTone[svc.status] ?? ""}>
                      <span aria-hidden="true">{compactServiceMark(svc)}</span>
                      <span className="sr-only">{tip}</span>
                    </Badge>
                  </div>
                );
              })}
            </div>
          )}

          <time
            className="overviewCardFootNote"
            dateTime={new Date(data.checked_at * 1000).toISOString()}
            title={new Date(data.checked_at * 1000).toLocaleString(
              i18n.language,
            )}
          >
            {t("unlockProbe.checkedAt", {
              time: relativeTime(data.checked_at * 1000, i18n.language),
            })}
          </time>
        </>
      )}
    </SectionCard>
  );
}

export function UnlockSummaryLine({
  node,
  draftType,
  draftEnabled,
  dirty,
}: {
  node: Node;
  draftType: "socks5" | "http" | "wireguard";
  draftEnabled: boolean;
  dirty: boolean;
}) {
  const { t, i18n } = useTranslation();
  const data = node.unlock_probe;
  const probe = useUnlockProbeMutation(node);
  const savedUnlock = node.routing?.unlock;
  const isWireguard = draftType === "wireguard";
  const canProbeUnlock =
    node.online &&
    !isWireguard &&
    !dirty &&
    draftEnabled &&
    Boolean(
      savedUnlock?.enabled &&
        (savedUnlock.type === "socks5" || savedUnlock.type === "http"),
    );

  const disabledHint = isWireguard
    ? t("unlockProbe.wireguardProbeHint")
    : dirty
      ? t("unlockProbe.saveBeforeProbe")
      : !draftEnabled || !savedUnlock?.enabled
        ? t("unlockProbe.enableBeforeProbe")
        : !node.online
          ? t("offline")
          : undefined;

  const highlights = (data?.services ?? []).filter(
    (s) => s.status === "unlocked" || s.status === "originals",
  );
  const preview = highlights.slice(0, 4);
  const overflow = highlights.length - preview.length;

  return (
    <div className="unlockSummaryBar">
      <div className="unlockSummaryCopy">
        {data ? (
          <>
            <Badge className={data.via === "unlock" ? "info" : ""}>
              <Globe size={11} aria-hidden="true" />
              {t(
                data.via === "unlock"
                  ? "unlockProbe.viaUnlock"
                  : "unlockProbe.viaDirect",
              )}
            </Badge>
            {data.ipv4?.country_code && (
              <strong className="unlockSummaryRegion">
                {data.ipv4.country_code}
              </strong>
            )}
            {preview.length > 0 && (
              <span className="unlockSummaryServices">
                {preview.map((svc) => (
                  <span
                    key={svc.key}
                    className={`unlockSummaryChip is-${svc.status}`}
                  >
                    {svc.name} {compactServiceMark(svc)}
                  </span>
                ))}
                {overflow > 0 && <small>+{overflow}</small>}
              </span>
            )}
            <small
              className="muted"
              title={new Date(data.checked_at * 1000).toLocaleString(
                i18n.language,
              )}
            >
              {relativeTime(data.checked_at * 1000, i18n.language)}
            </small>
          </>
        ) : (
          <small className="muted">{t("unlockProbe.summaryEmpty")}</small>
        )}
        {disabledHint && isWireguard && (
          <small className="unlockSummaryHint">{disabledHint}</small>
        )}
      </div>
      <Button
        className="sm subtle"
        disabled={!canProbeUnlock || probe.isPending}
        title={disabledHint}
        onClick={() => probe.mutate("unlock")}
      >
        <RefreshCw
          size={13}
          aria-hidden="true"
          className={probe.isPending ? "uiSpin" : undefined}
        />
        {t(probe.isPending ? "loading" : "unlockProbe.reprobe")}
      </Button>
    </div>
  );
}
