import {
  ArrowDown,
  ArrowUp,
  CalendarDays,
  CircleAlert,
  CirclePause,
  KeyRound,
  Radio,
  RotateCcw,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import { type PublicSubInfo, bytes } from "../../api";
import { TrafficBar } from "../../components/common";
import { Badge, Button, Card } from "../../components/ui";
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
  return (nextReset - today) / 86400000;
}

export function AccountCard({
  info,
  online,
  total,
  onResetToken,
}: {
  info: PublicSubInfo;
  online: number;
  total: number;
  onResetToken?: () => void;
}) {
  const { t, i18n } = useTranslation();
  const {
    username,
    status,
    expire_at,
    reset_day,
    traffic_limit,
    traffic_used,
  } = info;
  const expires = expire_at > 0 ? new Date(expire_at * 1000) : null;
  const days =
    expires && Math.ceil((expires.getTime() - Date.now()) / 86400000);
  const limited = traffic_limit > 0;
  const hasDaily = Boolean(
    info.daily_traffic?.some((d) => d.upload + d.download > 0),
  );
  return (
    <Card className="portalAccount" aria-labelledby="portal-account">
      <header className="portalAccountHead">
        <span className="portalAvatar" aria-hidden="true">
          {Array.from(username.trim())[0]?.toLocaleUpperCase(i18n.language)}
        </span>
        <div className="portalIdentity">
          <h1 id="portal-account">{username}</h1>
          <AccountBadge value={status} />
        </div>
        <div className="portalHeadTools">
          {status === "active" ? (
            <Badge className="portalAvailability">
              <Radio size={13} aria-hidden="true" />
              {total
                ? t("portalUI.onlineTotal", { online, total })
                : t("portalUI.noMonitored")}
            </Badge>
          ) : (
            <Badge className="portalAvailability warning">
              <CirclePause size={13} aria-hidden="true" />
              {t("portalUI.servicePaused", "Service paused")}
            </Badge>
          )}
          {onResetToken && (
            <Button className="subtle sm" onClick={onResetToken}>
              <KeyRound size={13} aria-hidden="true" />
              {t("portalUI.resetTokenButton")}
            </Button>
          )}
        </div>
      </header>
      {status !== "active" && (
        <p className="portalAccountNotice">
          <CircleAlert size={15} aria-hidden="true" />
          {t(
            `portalUI.inactiveReasons.${status}`,
            t("inactiveNotice", { status: t(status) }),
          )}
        </p>
      )}
      <div className={`portalAccountMetrics${hasDaily ? " hasDaily" : ""}`}>
        <section className="portalMetricCell" aria-labelledby="portal-traffic">
          <div className="portalMetricHead">
            <h2 id="portal-traffic">{t("quota")}</h2>
            {limited && (
              <span className="portalPercent">
                {(traffic_used / traffic_limit).toLocaleString(i18n.language, {
                  style: "percent",
                  maximumFractionDigits: 1,
                })}
              </span>
            )}
          </div>
          <div className="portalUsage">
            <span title={t("exactBytes", { n: traffic_used })}>
              <strong>{bytes(traffic_used)}</strong>
              <span className="portalLimit">
                {" "}
                / {limited ? bytes(traffic_limit) : t("unlimited")}
              </span>
            </span>
          </div>
          {limited && (
            <TrafficBar
              size="sm"
              value={traffic_used}
              max={traffic_limit}
              label={t("quota")}
            />
          )}
          <div className="portalTransfers">
            <span>
              <ArrowUp size={12} aria-hidden="true" />
              {t("upload")} <b>{bytes(info.upload_used)}</b>
            </span>
            <span>
              <ArrowDown size={12} aria-hidden="true" />
              {t("download")} <b>{bytes(info.download_used)}</b>
            </span>
          </div>
        </section>
        <section className="portalMetricCell">
          <div className="portalMetricHead">
            <div className="portalMetricLabel">
              <CalendarDays size={13} aria-hidden="true" />
              {t("expire_at")}
            </div>
            {expires && days !== null && (
              <Badge
                className={days <= 0 ? "danger" : days <= 14 ? "warning" : ""}
              >
                {days <= 0
                  ? t("expired")
                  : t("usersUI.display.daysLeft", { count: days })}
              </Badge>
            )}
          </div>
          <div className="portalExpiry">
            {expires && days !== null ? (
              <time dateTime={expires.toISOString()}>
                {expires.toLocaleDateString(i18n.language, {
                  year: "numeric",
                  month: "short",
                  day: "numeric",
                })}
              </time>
            ) : (
              <strong>{t("never")}</strong>
            )}
          </div>
          {reset_day > 0 && (
            <div className="portalReset">
              <RotateCcw size={12} aria-hidden="true" />
              <span>{t("monthly", { day: reset_day })}</span>
              <span className="mono">
                ·{" "}
                {t("usersUI.display.daysLeft", {
                  count: daysUntilReset(reset_day, new Date()),
                })}
              </span>
            </div>
          )}
        </section>
        {hasDaily && (
          <section className="portalMetricCell portalDailyCell">
            <div className="portalMetricHead">
              <span className="portalMetricLabel">
                {t("portalUI.dailyTraffic7d")}
              </span>
            </div>
            <div className="portalDailyBars">
              {(() => {
                const daysList = info.daily_traffic ?? [];
                const maxVal = Math.max(
                  1,
                  ...daysList.map((d) => d.upload + d.download),
                );
                return daysList.map((d) => {
                  const totalDay = d.upload + d.download;
                  const pct = Math.max(
                    totalDay > 0 ? 8 : 3,
                    Math.round((totalDay / maxVal) * 100),
                  );
                  return (
                    <div
                      key={d.day}
                      className="portalDailyBarCol"
                      title={`${d.day}: ${bytes(totalDay)}`}
                    >
                      <div className="portalDailyBarTrack">
                        <div
                          className="portalDailyBarFill"
                          style={{ height: `${pct}%` }}
                        />
                      </div>
                      <small>{d.day.slice(8)}</small>
                    </div>
                  );
                });
              })()}
            </div>
          </section>
        )}
      </div>
    </Card>
  );
}
