import { CircleAlert } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { type PublicSubInfo, bytes } from "../../api";
import { Card } from "../../components/ui";
import { AccountBadge } from "../subscription";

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

export function AccountCard({ info }: { info: PublicSubInfo }) {
  const { t, i18n } = useTranslation();
  const [hoverDay, setHoverDay] = useState<string | null>(null);
  const {
    username,
    status,
    expire_at,
    reset_day,
    traffic_limit,
    traffic_used,
    upload_used,
    download_used,
  } = info;

  const expires = expire_at > 0 ? new Date(expire_at * 1000) : null;
  const days =
    expires && Math.ceil((expires.getTime() - Date.now()) / 86400000);
  const limited = traffic_limit > 0;
  const remaining = limited ? Math.max(0, traffic_limit - traffic_used) : 0;
  const usageRatio = limited ? Math.min(1, traffic_used / traffic_limit) : 0;
  const upPct = limited
    ? Math.min(100, (upload_used / traffic_limit) * 100)
    : 0;
  const downPct = limited
    ? Math.min(100 - upPct, (download_used / traffic_limit) * 100)
    : 0;
  const [primaryVal, primaryUnit] = splitBytes(
    limited ? remaining : traffic_used,
  );

  const trafficTone =
    limited && (remaining <= 0 || status === "exhausted")
      ? " bad"
      : limited && usageRatio >= 0.85
        ? " warn"
        : "";
  const expiryTone =
    expires && days !== null
      ? days <= 0
        ? " bad"
        : days <= 14
          ? " warn"
          : ""
      : "";

  const dailyList = info.daily_traffic ?? [];
  const hasDaily = dailyList.some((d) => d.upload + d.download > 0);
  const total7d = dailyList.reduce((acc, d) => acc + d.upload + d.download, 0);
  const maxDaily = Math.max(1, ...dailyList.map((d) => d.upload + d.download));

  const showReset = reset_day > 0;
  const resetDays = showReset ? daysUntilReset(reset_day, new Date()) : 0;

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
  const transferTitle = `${t("upload")} ${bytes(upload_used)} · ${t("download")} ${bytes(download_used)}`;
  const trafficLabel = t(
    limited ? "portalUI.remainingTraffic" : "portalUI.usedTraffic",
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
            <span className="portalStripLabel mono">
              {limited
                ? `${bytes(traffic_used)} / ${bytes(traffic_limit)}`
                : t("unlimited")}
            </span>
          </div>
          <div
            className={`portalStripVal${trafficTone}`}
            title={t("exactBytes", { n: traffic_used })}
          >
            {primaryVal}
            {primaryUnit && <small>{primaryUnit}</small>}
          </div>
          {limited ? (
            <div
              className="portalThinBar"
              role="progressbar"
              tabIndex={-1}
              aria-label={t("quota")}
              aria-valuenow={Math.round(usageRatio * 100)}
              aria-valuemin={0}
              aria-valuemax={100}
            >
              {upload_used > 0 && (
                <i
                  className="portalThinUp"
                  style={{ width: `${Math.max(1.5, upPct)}%` }}
                />
              )}
              {download_used > 0 && (
                <i
                  className="portalThinDown"
                  style={{ width: `${Math.max(2, downPct)}%` }}
                />
              )}
            </div>
          ) : (
            <span className="portalStripLabel mono">
              ↑ {bytes(upload_used)} · ↓ {bytes(download_used)}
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
              {expires.toLocaleDateString(i18n.language, {
                year: "numeric",
                month: "2-digit",
                day: "2-digit",
              })}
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
            <span className="portalStripLabel">
              {t("monthly", { day: reset_day })}
            </span>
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

      {alertInfo && (
        <div className={`portalStripAlert ${alertInfo.tone}`} role="alert">
          <CircleAlert size={14} aria-hidden="true" />
          <span>{alertInfo.text}</span>
        </div>
      )}
    </Card>
  );
}
