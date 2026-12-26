import { ChevronDown, CircleAlert } from "lucide-react";
import { useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { type PublicSubInfo, bytes } from "../../api";
import { Card } from "../../components/ui";
import { AccountBadge } from "../subscription";
import {
  classifyRegion,
  formatMultiplier,
  splitHostDisplayName,
} from "./region";

function daysUntilReset(resetDay: number, now: Date) {
  // The Hub schedules monthly traffic resets by UTC calendar day.
  const year = now.getUTCFullYear();
  const month = now.getUTCMonth();
  const today = Date.UTC(year, month, now.getUTCDate());
  const resetDate = (targetMonth: number) =>
    Math.min(
      Date.UTC(year, targetMonth, resetDay),
      Date.UTC(year, targetMonth + 1, 0),
    );
  const thisReset = resetDate(month);
  const nextReset = thisReset > today ? thisReset : resetDate(month + 1);
  return Math.max(1, Math.round((nextReset - today) / 86400000));
}

function splitBytes(n: number): [string, string] {
  const formatted = bytes(n);
  const idx = formatted.indexOf(" ");
  if (idx === -1) return [formatted, ""];
  return [formatted.slice(0, idx), formatted.slice(idx + 1)];
}

function formatShortDate(seconds: number, locale: string) {
  return new Date(seconds * 1000).toLocaleDateString(locale, {
    year: "numeric",
    month: "2-digit",
    day: "2-digit",
  });
}

function formatMonthDay(seconds: number) {
  const d = new Date(seconds * 1000);
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${m}-${day}`;
}

type PortalSeat = {
  key: string;
  kind: "node" | "group";
  name: string;
  online?: boolean;
  color?: string;
  status: string;
  unlimited: boolean;
  limit: number;
  used: number;
  up: number;
  down: number;
  resetDay: number;
  expireAt: number;
  multiplier?: number;
};

export function AccountCard({ info }: { info: PublicSubInfo }) {
  const { t, i18n } = useTranslation();
  const panelId = useId();
  const [hoverDay, setHoverDay] = useState<string | null>(null);
  const [openOverride, setOpenOverride] = useState<boolean | null>(null);

  const now = new Date();
  const nowMs = now.getTime();
  const isZh = (i18n.resolvedLanguage ?? i18n.language).startsWith("zh");

  const {
    username,
    status,
    expire_at,
    next_expire_at,
    reset_day,
    traffic_limit,
    traffic_used,
    upload_used,
    download_used,
  } = info;

  const nodeQuotas = info.node_quotas ?? [];
  const memberships = info.memberships ?? [];
  const usageItems = info.node_usage?.items ?? [];
  const hasExternal = (info.endpoints ?? []).some(
    (ep) => ep.source === "external",
  );

  const seats: PortalSeat[] = [
    ...nodeQuotas.map((q, idx) => ({
      key: `node-${idx}-${q.node_name}`,
      kind: "node" as const,
      name: q.node_name,
      online: q.online,
      status: q.status,
      unlimited: q.traffic_limit <= 0,
      limit: q.traffic_limit,
      used: q.traffic_used,
      up: q.upload_used,
      down: q.download_used,
      resetDay: q.reset_day,
      expireAt: q.expire_at,
      multiplier: q.traffic_multiplier,
    })),
    ...memberships.map((m) => ({
      key: `group-${m.id}`,
      kind: "group" as const,
      name: m.group_name,
      color: m.group_color,
      status: m.status,
      unlimited: m.quota_unlimited || m.traffic_limit <= 0,
      limit: m.quota_unlimited ? 0 : m.traffic_limit,
      used: m.traffic_used,
      up: m.upload_used,
      down: m.download_used,
      resetDay: m.reset_day,
      expireAt: m.expire_at,
    })),
  ];

  const isIndependentMultiSeat =
    nodeQuotas.length >= 2 ||
    (nodeQuotas.length >= 1 &&
      (memberships.length > 0 || Boolean(info.personal_access_enabled))) ||
    memberships.length >= 2;

  const showIndependentStrip = isIndependentMultiSeat;
  const showSharedUsageStrip =
    !isIndependentMultiSeat && usageItems.length >= 2;
  const showBreakdown = showIndependentStrip || showSharedUsageStrip;

  const currentSeats = (() => {
    const activeCycle = seats.filter(
      (s) => s.status !== "expired" && s.status !== "disabled",
    );
    return activeCycle.length > 0 ? activeCycle : seats;
  })();

  let effUsed = traffic_used;
  let effUp = upload_used;
  let effDown = download_used;
  let effLimit = traffic_limit;
  let displayLimited = traffic_limit > 0;
  let hasMixedUnlimited = false;
  let primaryBytes =
    traffic_limit > 0
      ? Math.max(0, traffic_limit - traffic_used)
      : traffic_used;

  if (isIndependentMultiSeat && !info.personal_access_enabled) {
    const finiteSeats = currentSeats.filter((s) => !s.unlimited && s.limit > 0);
    hasMixedUnlimited = finiteSeats.length < currentSeats.length;
    effUsed = currentSeats.reduce((acc, s) => acc + s.used, 0);
    effUp = currentSeats.reduce((acc, s) => acc + s.up, 0);
    effDown = currentSeats.reduce((acc, s) => acc + s.down, 0);
    effLimit = finiteSeats.reduce((acc, s) => acc + s.limit, 0);
    displayLimited = !hasMixedUnlimited && effLimit > 0;
    const usableFinite = finiteSeats.filter(
      (s) => s.status === "active" || s.status === "grace",
    );
    const usableRemaining = usableFinite.reduce(
      (acc, s) => acc + Math.max(0, s.limit - s.used),
      0,
    );
    primaryBytes = displayLimited ? usableRemaining : effUsed;
  }

  const barLimit = effLimit;
  const usageRatio = barLimit > 0 ? Math.min(1, effUsed / barLimit) : 0;
  const upPct = barLimit > 0 ? Math.min(100, (effUp / barLimit) * 100) : 0;
  const downPct =
    barLimit > 0 ? Math.min(100 - upPct, (effDown / barLimit) * 100) : 0;
  const [primaryVal, primaryUnit] = splitBytes(primaryBytes);

  const trafficTone =
    displayLimited && (primaryBytes <= 0 || status === "exhausted")
      ? " bad"
      : displayLimited && usageRatio >= 0.85
        ? " warn"
        : "";

  // Validity: prefer earliest upcoming expiry for multi-seat accounts.
  let effectiveExpireAt = next_expire_at || expire_at;
  if (
    isIndependentMultiSeat &&
    !next_expire_at &&
    !info.personal_access_enabled
  ) {
    const usableExpiries = seats
      .filter(
        (s) =>
          (s.status === "active" || s.status === "grace") && s.expireAt > 0,
      )
      .map((s) => s.expireAt);
    const allExpiries = seats
      .filter((s) => s.expireAt > 0)
      .map((s) => s.expireAt);
    const pool = usableExpiries.length > 0 ? usableExpiries : allExpiries;
    if (pool.length > 0) {
      effectiveExpireAt = Math.min(...pool);
    } else {
      effectiveExpireAt = 0;
    }
  }
  const hasMixedExpiry =
    isIndependentMultiSeat &&
    seats.some((seat) => seat.expireAt !== effectiveExpireAt);
  const expires =
    effectiveExpireAt > 0 ? new Date(effectiveExpireAt * 1000) : null;
  const days = expires
    ? Math.ceil((expires.getTime() - nowMs) / 86400000)
    : null;
  const expiryTone =
    expires && days !== null
      ? days <= 0
        ? " bad"
        : days <= 14
          ? " warn"
          : ""
      : "";

  // Traffic reset: gather effective reset days across active seats or single node quota.
  const resetDayPool = (() => {
    const rawDays: number[] = [];
    if (isIndependentMultiSeat) {
      for (const s of currentSeats) {
        if (s.resetDay >= 1 && s.resetDay <= 31) rawDays.push(s.resetDay);
      }
      if (info.personal_access_enabled && reset_day >= 1 && reset_day <= 31) {
        rawDays.push(reset_day);
      }
    } else if (nodeQuotas.length === 1) {
      if (nodeQuotas[0].reset_day >= 1 && nodeQuotas[0].reset_day <= 31) {
        rawDays.push(nodeQuotas[0].reset_day);
      }
    } else if (memberships.length === 1 && !info.personal_access_enabled) {
      if (memberships[0].reset_day >= 1 && memberships[0].reset_day <= 31) {
        rawDays.push(memberships[0].reset_day);
      }
    } else if (reset_day >= 1 && reset_day <= 31) {
      rawDays.push(reset_day);
    }
    return Array.from(new Set(rawDays));
  })();
  const showReset = resetDayPool.length > 0;
  const resetDays = showReset
    ? Math.min(...resetDayPool.map((d) => daysUntilReset(d, now)))
    : 0;
  const resetSubText =
    resetDayPool.length === 1
      ? t("monthly", { day: resetDayPool[0] })
      : t("portalUI.perHostReset");

  const dailyList = info.daily_traffic ?? [];
  const hasDaily = dailyList.some((d) => d.upload + d.download > 0);
  const total7d = dailyList.reduce((acc, d) => acc + d.upload + d.download, 0);
  const maxDaily = Math.max(1, ...dailyList.map((d) => d.upload + d.download));

  const alertInfo =
    status !== "active"
      ? {
          tone: status === "suspended" ? "warning" : "destructive",
          text: t(
            `portalUI.inactiveReasons.${status}`,
            t("inactiveNotice", { status: t(status) }),
          ),
        }
      : expires && days !== null && days > 0 && days <= 7
        ? {
            tone: "warning",
            text: t("portalUI.expiringSoonNotice", { count: days }),
          }
        : null;

  const colCount = 3 + (showReset ? 1 : 0) + (hasDaily ? 1 : 0);
  const transferTitle = `${t("upload")} ${bytes(effUp)} · ${t("download")} ${bytes(effDown)}`;
  const trafficLabel = t(
    displayLimited ? "portalUI.remainingTraffic" : "portalUI.usedTraffic",
  );
  const trafficSummaryText =
    barLimit > 0
      ? `${bytes(effUsed)} / ${bytes(barLimit)}${hasMixedUnlimited ? " + ∞" : ""}`
      : t("unlimited");

  const defaultExpanded = showIndependentStrip
    ? seats.length <= 4 ||
      seats.some(
        (s) =>
          s.status === "exhausted" ||
          s.status === "expired" ||
          (s.expireAt > 0 &&
            Math.ceil((s.expireAt * 1000 - nowMs) / 86400000) <= 7),
      )
    : false;
  const breakdownOpen = openOverride ?? defaultExpanded;

  const breakdownTitle = (() => {
    if (showIndependentStrip) {
      const allNodes = seats.every((s) => s.kind === "node");
      if (allNodes) {
        const availableCount = seats.filter(
          (s) => s.status === "active",
        ).length;
        const exhaustedCount = seats.filter(
          (s) => s.status === "exhausted",
        ).length;
        if (availableCount < seats.length) {
          let title = t("portalUI.hostQuotasPartialTitle", {
            available: availableCount,
            total: seats.length,
          });
          if (exhaustedCount > 0) {
            title += t("portalUI.hostQuotasExhaustedSuffix", {
              count: exhaustedCount,
            });
          }
          return title;
        }
        return t(
          hasExternal
            ? "portalUI.hostQuotasSelfTitle"
            : "portalUI.hostQuotasTitle",
          { count: seats.length },
        );
      }
      return t("portalUI.seatQuotasTitle", { count: seats.length });
    }
    if (
      info.node_usage?.is_partial_window &&
      info.node_usage.retention_days > 0
    ) {
      return t("portalUI.sharedUsageRecentTitle", {
        days: info.node_usage.retention_days,
        count: usageItems.length,
      });
    }
    return t("portalUI.sharedUsageTitle", { count: usageItems.length });
  })();

  const sharedUsageTotal = usageItems.reduce(
    (acc, item) => acc + item.traffic_used,
    0,
  );

  return (
    <Card className="portalAccount" aria-labelledby="portal-account">
      <div className={`portalAccountStrip cols-${colCount}`}>
        <div className="portalStripCell portalStripWho">
          <span className="portalAvatar" aria-hidden="true">
            {Array.from(username.trim())[0]?.toLocaleUpperCase(i18n.language)}
          </span>
          <div className="portalStripIdentity">
            <h1 id="portal-account">{username}</h1>
            <AccountBadge value={status} />
          </div>
        </div>

        <section
          className="portalStripCell"
          aria-labelledby="portal-traffic"
          title={transferTitle}
        >
          <div className="portalStripHead">
            <span id="portal-traffic" className="portalStripLabel">
              {trafficLabel}
            </span>
            <span className="portalStripLabel mono">{trafficSummaryText}</span>
          </div>
          <div
            className={`portalStripVal${trafficTone}`}
            title={t("exactBytes", { n: effUsed })}
          >
            {primaryVal}
            {primaryUnit && <small>{primaryUnit}</small>}
          </div>
          {barLimit > 0 ? (
            <div
              className="portalThinBar"
              role="progressbar"
              tabIndex={-1}
              aria-label={t("quota")}
              aria-valuenow={Math.round(usageRatio * 100)}
              aria-valuemin={0}
              aria-valuemax={100}
            >
              {effUp > 0 && (
                <i
                  className="portalThinUp"
                  style={{ width: `${Math.max(1.5, upPct)}%` }}
                />
              )}
              {effDown > 0 && (
                <i
                  className="portalThinDown"
                  style={{ width: `${Math.max(2, downPct)}%` }}
                />
              )}
            </div>
          ) : (
            <span className="portalStripLabel mono">
              ↑ {bytes(effUp)} · ↓ {bytes(effDown)}
            </span>
          )}
        </section>

        <section className="portalStripCell">
          <span className="portalStripLabel">{t("portalUI.validity")}</span>
          <div className={`portalStripVal${expiryTone}`}>
            {expires && days !== null ? (
              days <= 0 ? (
                t("expired")
              ) : (
                <>
                  {days}
                  <small>{t("portalUI.daysShort")}</small>
                </>
              )
            ) : (
              t("never")
            )}
          </div>
          {expires && (
            <time className="portalStripLabel" dateTime={expires.toISOString()}>
              {hasMixedExpiry
                ? t("portalUI.earliestDate", {
                    date: formatShortDate(effectiveExpireAt, i18n.language),
                  })
                : formatShortDate(effectiveExpireAt, i18n.language)}
            </time>
          )}
        </section>

        {showReset && (
          <section className="portalStripCell">
            <span className="portalStripLabel">
              {t("portalUI.trafficReset")}
            </span>
            <div className="portalStripVal">
              {t("portalUI.daysLater", { count: resetDays })}
            </div>
            <span className="portalStripLabel">{resetSubText}</span>
          </section>
        )}

        {hasDaily && (
          <section className="portalStripCell">
            <div className="portalStripHead">
              <span className="portalStripLabel">
                {t("portalUI.daily7dShort")}
              </span>
              <span className="portalStripLabel mono">
                {hoverDay ?? bytes(total7d)}
              </span>
            </div>
            <div className="portalSpark">
              {dailyList.map((d, idx) => {
                const totalDay = d.upload + d.download;
                const heightPx = Math.max(
                  2,
                  Math.round((totalDay / maxDaily) * 22),
                );
                const dayText = d.day.slice(5).replace("-", "/");
                const dayLabel = `${dayText} ${bytes(totalDay)}`;
                const isLast = idx === dailyList.length - 1;
                return (
                  <i
                    key={d.day}
                    className={isLast ? "last" : undefined}
                    style={{ height: `${heightPx}px` }}
                    title={dayLabel}
                    onMouseEnter={() => setHoverDay(dayLabel)}
                    onMouseLeave={() => setHoverDay(null)}
                  />
                );
              })}
            </div>
          </section>
        )}
      </div>

      {showBreakdown && (
        <div className="portalHostBreakdown">
          <button
            type="button"
            className="portalHostFoldBar"
            aria-expanded={breakdownOpen}
            aria-controls={panelId}
            onClick={() => setOpenOverride(!breakdownOpen)}
          >
            <span className="portalHostFoldLeft">
              <span className="portalHostFoldTitle">{breakdownTitle}</span>
              {hasExternal && (
                <span className="portalHostFoldHint">
                  · {t("portalUI.selfHostedMeteredOnly")}
                </span>
              )}
            </span>
            <span className="portalHostFoldAction">
              <span>
                {t(
                  breakdownOpen
                    ? "portalUI.collapseDetails"
                    : "portalUI.expandDetails",
                )}
              </span>
              <ChevronDown
                size={13}
                aria-hidden="true"
                className={breakdownOpen ? "isOpen" : undefined}
              />
            </span>
          </button>

          {breakdownOpen && showIndependentStrip && (
            <div id={panelId} className="portalHostRows">
              {seats.map((seat) => {
                const isExhausted = seat.status === "exhausted";
                const isExpired = seat.status === "expired";
                const isBad =
                  isExhausted || isExpired || seat.status === "disabled";
                const seatDays =
                  seat.expireAt > 0
                    ? Math.ceil((seat.expireAt * 1000 - nowMs) / 86400000)
                    : null;
                const isExpiringSoon =
                  !isBad && seatDays !== null && seatDays > 0 && seatDays <= 14;
                const seatUpPct =
                  !seat.unlimited && seat.limit > 0
                    ? Math.min(100, (seat.up / seat.limit) * 100)
                    : 0;
                const seatDownPct =
                  !seat.unlimited && seat.limit > 0
                    ? Math.min(100 - seatUpPct, (seat.down / seat.limit) * 100)
                    : 0;
                const seatRemain =
                  !seat.unlimited && seat.limit > 0
                    ? Math.max(0, seat.limit - seat.used)
                    : 0;
                const region =
                  seat.kind === "node" ? classifyRegion(seat.name, isZh) : null;
                const display =
                  seat.kind === "node"
                    ? splitHostDisplayName(seat.name)
                    : { primary: seat.name };
                const multText = formatMultiplier(seat.multiplier);

                const dotClass =
                  seat.kind === "group"
                    ? "portalHostDot"
                    : isBad
                      ? "portalHostDot isBad"
                      : seat.status === "suspended"
                        ? "portalHostDot isWarn"
                        : seat.online
                          ? "portalHostDot isOnline"
                          : "portalHostDot";

                let tailText = "";
                let tailTone = "";
                if (isExhausted) {
                  tailText = t("portalUI.exhaustedShort");
                  tailTone = " isBad";
                } else if (isExpired) {
                  tailText = t("portalUI.expiredShort");
                  tailTone = " isBad";
                } else if (seat.status === "suspended") {
                  tailText = t("portalUI.suspendedShort");
                  tailTone = " isWarn";
                } else if (seat.status === "disabled") {
                  tailText = t("portalUI.disabledShort");
                  tailTone = " isBad";
                } else if (!seat.unlimited && seat.limit > 0) {
                  tailText = t("portalUI.remainingShort", {
                    val: bytes(seatRemain),
                  });
                }

                let cycleText = "";
                let cycleTone = "";
                if (isExhausted && seat.resetDay >= 1 && seat.resetDay <= 31) {
                  cycleText = t("portalUI.resetRecoverShort", {
                    count: daysUntilReset(seat.resetDay, now),
                    day: seat.resetDay,
                  });
                  cycleTone = " isBad";
                } else if (isExpired && seat.expireAt > 0) {
                  cycleText = `${t("portalUI.expiredShort")} · ${formatShortDate(seat.expireAt, i18n.language)}`;
                  cycleTone = " isBad";
                } else if (isExpiringSoon && seatDays !== null) {
                  cycleText = t("portalUI.expiringDaysDate", {
                    count: seatDays,
                    date: formatMonthDay(seat.expireAt),
                  });
                  cycleTone = " isWarn";
                } else {
                  const parts: string[] = [];
                  if (seat.resetDay >= 1 && seat.resetDay <= 31) {
                    parts.push(
                      t("portalUI.resetMonthlyShort", { day: seat.resetDay }),
                    );
                  }
                  if (seat.expireAt > 0) {
                    parts.push(formatShortDate(seat.expireAt, i18n.language));
                  }
                  cycleText = parts.join(" · ");
                }

                return (
                  <div
                    key={seat.key}
                    className={`portalHostRow${isBad ? " isExhausted" : ""}`}
                    title={`${t("upload")} ${bytes(seat.up)} · ${t("download")} ${bytes(seat.down)}`}
                  >
                    <div className="portalHostIdent">
                      <span
                        className={dotClass}
                        style={
                          seat.kind === "group" && seat.color
                            ? { background: seat.color }
                            : undefined
                        }
                        aria-hidden="true"
                      />
                      {region && (
                        <span
                          className="portalHostCC"
                          title={region.label}
                          aria-hidden="true"
                        >
                          {region.tile}
                        </span>
                      )}
                      <span className="portalHostName" title={seat.name}>
                        {display.primary}
                        {display.secondary && (
                          <span className="portalHostVendor">
                            {" · "}
                            {display.secondary}
                          </span>
                        )}
                      </span>
                      {multText && (
                        <span className="portalHostRate">{multText}</span>
                      )}
                    </div>

                    <div className="portalHostProgress">
                      {!seat.unlimited && seat.limit > 0 && (
                        <div
                          className={`portalThinBar portalHostTrack${isBad ? " isBad" : ""}`}
                          aria-hidden="true"
                        >
                          {seat.up > 0 && (
                            <i
                              className="portalThinUp"
                              style={{ width: `${Math.max(1.5, seatUpPct)}%` }}
                            />
                          )}
                          {seat.down > 0 && (
                            <i
                              className="portalThinDown"
                              style={{
                                width: `${Math.max(2, seatDownPct)}%`,
                              }}
                            />
                          )}
                        </div>
                      )}
                      <div className="portalHostNums mono">
                        <strong>{bytes(seat.used)}</strong>
                        <span className="portalHostDim">
                          {" / "}
                          {seat.unlimited || seat.limit <= 0
                            ? t("unlimited")
                            : bytes(seat.limit)}
                        </span>
                        {tailText && (
                          <span className={`portalHostTail${tailTone}`}>
                            {tailText}
                          </span>
                        )}
                      </div>
                    </div>

                    <div className={`portalHostCycle${cycleTone}`}>
                      {cycleText}
                    </div>
                  </div>
                );
              })}
            </div>
          )}

          {breakdownOpen && showSharedUsageStrip && (
            <div id={panelId} className="portalHostRows">
              {usageItems.map((item, idx) => {
                const denom = Math.max(1, sharedUsageTotal);
                const sharePct = Math.round((item.traffic_used / denom) * 100);
                const itemUpPct = Math.min(
                  100,
                  (item.upload_used / denom) * 100,
                );
                const itemDownPct = Math.min(
                  100 - itemUpPct,
                  (item.download_used / denom) * 100,
                );
                const region = classifyRegion(item.node_name, isZh);
                const display = splitHostDisplayName(item.node_name);
                const multText = formatMultiplier(item.traffic_multiplier);

                return (
                  <div
                    key={`usage-${idx}-${item.node_name}`}
                    className="portalHostRow"
                  >
                    <div className="portalHostIdent">
                      <span
                        className={
                          item.online
                            ? "portalHostDot isOnline"
                            : "portalHostDot"
                        }
                        aria-hidden="true"
                      />
                      <span
                        className="portalHostCC"
                        title={region.label}
                        aria-hidden="true"
                      >
                        {region.tile}
                      </span>
                      <span className="portalHostName" title={item.node_name}>
                        {display.primary}
                        {display.secondary && (
                          <span className="portalHostVendor">
                            {" · "}
                            {display.secondary}
                          </span>
                        )}
                      </span>
                      {multText && (
                        <span className="portalHostRate">{multText}</span>
                      )}
                    </div>

                    <div className="portalHostProgress">
                      <div
                        className="portalThinBar portalHostTrack"
                        aria-hidden="true"
                      >
                        {item.upload_used > 0 && (
                          <i
                            className="portalThinUp"
                            style={{ width: `${Math.max(1.5, itemUpPct)}%` }}
                          />
                        )}
                        {item.download_used > 0 && (
                          <i
                            className="portalThinDown"
                            style={{ width: `${Math.max(2, itemDownPct)}%` }}
                          />
                        )}
                      </div>
                      <div className="portalHostNums mono">
                        <strong>{bytes(item.traffic_used)}</strong>
                        <span className="portalHostDim"> · {sharePct}%</span>
                      </div>
                    </div>

                    <div className="portalHostCycle mono">
                      ↓ {bytes(item.download_used)} · ↑{" "}
                      {bytes(item.upload_used)}
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      )}

      {alertInfo && (
        <div className={`portalStripAlert ${alertInfo.tone}`} role="alert">
          <CircleAlert size={14} aria-hidden="true" />
          <span>{alertInfo.text}</span>
        </div>
      )}
    </Card>
  );
}
