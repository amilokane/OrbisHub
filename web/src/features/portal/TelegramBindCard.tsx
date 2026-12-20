import { useMutation } from "@tanstack/react-query";
import { ExternalLink, RefreshCw, Send } from "lucide-react";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import type { PublicSubInfo } from "../../api";
import { appPath } from "../../appPath";
import { CopyButton } from "../../components/common";
import { Badge, Button, Card, Switch } from "../../components/ui";

interface BindCodeResponse {
  code: string;
  expires_at: number;
  bot_username: string;
  deep_link: string;
}

function formatCountdown(expiresAt: number, nowSec: number): string | null {
  const diff = Math.max(0, expiresAt - nowSec);
  if (diff <= 0) return null;
  const mins = Math.floor(diff / 60);
  const secs = diff % 60;
  return `${String(mins).padStart(2, "0")}:${String(secs).padStart(2, "0")}`;
}

export function TelegramBindCard({
  segment,
  info,
  onRefresh,
}: {
  segment: string;
  info: PublicSubInfo;
  onRefresh: () => Promise<PublicSubInfo | null | undefined>;
}) {
  const { t } = useTranslation();
  const [pendingCode, setPendingCode] = useState<BindCodeResponse | null>(null);
  const [checking, setChecking] = useState(false);
  const [nowSec, setNowSec] = useState(() => Math.floor(Date.now() / 1000));

  useEffect(() => {
    if (!pendingCode) return;
    setNowSec(Math.floor(Date.now() / 1000));
    const timer = window.setInterval(() => {
      setNowSec(Math.floor(Date.now() / 1000));
    }, 1000);
    return () => window.clearInterval(timer);
  }, [pendingCode]);

  const token = (() => {
    try {
      return decodeURIComponent(segment);
    } catch {
      return segment;
    }
  })();

  const createCode = useMutation({
    mutationFn: async () => {
      const res = await fetch(
        appPath(`/api/public/sub/${encodeURIComponent(token)}/tg-bind-code`),
        { method: "POST", credentials: "omit", cache: "no-store" },
      );
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        throw new Error(err.error || t("failed"));
      }
      return (await res.json()) as BindCodeResponse;
    },
    onSuccess: (data) => setPendingCode(data),
    onError: (e) => toast.error(e.message),
  });

  const updatePrefs = useMutation({
    mutationFn: async (patch: {
      notify_expiry?: boolean;
      notify_quota?: boolean;
      notify_maintenance?: boolean;
    }) => {
      const res = await fetch(
        appPath(`/api/public/sub/${encodeURIComponent(token)}/tg-binding`),
        {
          method: "PUT",
          credentials: "omit",
          cache: "no-store",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(patch),
        },
      );
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        throw new Error(err.error || t("failed"));
      }
      return res.json();
    },
    onSuccess: async () => {
      await onRefresh();
      toast.success(t("portalUI.telegram.prefsSaved"));
    },
    onError: (e) => toast.error(e.message),
  });

  const unbind = useMutation({
    mutationFn: async () => {
      const res = await fetch(
        appPath(`/api/public/sub/${encodeURIComponent(token)}/tg-binding`),
        { method: "DELETE", credentials: "omit", cache: "no-store" },
      );
      if (!res.ok) {
        const err = await res.json().catch(() => ({}));
        throw new Error(err.error || t("failed"));
      }
    },
    onSuccess: async () => {
      setPendingCode(null);
      await onRefresh();
      toast.success(t("portalUI.telegram.unbindDone"));
    },
    onError: (e) => toast.error(e.message),
  });

  const binding = info.tg_binding;
  const botReady = info.tg_bot_ready ?? true;
  if (!info.tg_bind_enabled && !binding) return null;

  async function verifyBound() {
    setChecking(true);
    try {
      const updated = await onRefresh();
      if (updated?.tg_binding) {
        setPendingCode(null);
        toast.success(t("portalUI.telegram.boundBadge"));
      } else {
        toast.info(t("portalUI.telegram.bindPending"));
      }
    } finally {
      setChecking(false);
    }
  }

  const countdown = pendingCode
    ? formatCountdown(pendingCode.expires_at, nowSec)
    : null;
  const bindCmd = pendingCode ? `/bind ${pendingCode.code}` : "";

  return (
    <Card className="portalRailTgCard">
      <div className="portalRailTgHead">
        <div className="portalRailTgBrand">
          <span className="portalRailTgIcon" aria-hidden="true">
            <Send size={13} />
          </span>
          <div className="portalRailTgHeading">
            <h2>{t("portalUI.telegram.shortTitle")}</h2>
            {binding ? (
              <Badge className="online portalRailTgStatusBadge">
                <b />
                <span className="mono">
                  {binding.external_handle || t("portalUI.telegram.boundBadge")}
                </span>
              </Badge>
            ) : pendingCode ? (
              <Badge className="warning portalRailTgStatusBadge">
                <b />
                <span>
                  {t("portalUI.telegram.pendingStatus")}
                  {countdown ? ` · ${countdown}` : ""}
                </span>
              </Badge>
            ) : (
              <span className="portalRailTgSubLabel">
                {t("portalUI.telegram.unboundStatus")}
              </span>
            )}
          </div>
        </div>

        {binding ? (
          <button
            type="button"
            className="portalLinkBtn danger"
            disabled={unbind.isPending}
            onClick={() => unbind.mutate()}
          >
            {t("portalUI.telegram.unbindShort")}
          </button>
        ) : pendingCode ? (
          <button
            type="button"
            className="portalLinkBtn"
            onClick={() => setPendingCode(null)}
          >
            {t("portalUI.telegram.cancelBind")}
          </button>
        ) : null}
      </div>

      {binding ? (
        <>
          <div className="portalRailTgRows">
            <label htmlFor="rider-expiry" className="portalRailTgRow">
              <span className="portalRailTgRowText">
                <strong>{t("portalUI.telegram.notifyExpiry")}</strong>
                <small>{t("portalUI.telegram.notifyExpiryDesc")}</small>
              </span>
              <Switch
                id="rider-expiry"
                checked={binding.notify_expiry}
                disabled={updatePrefs.isPending}
                onChange={(e) =>
                  updatePrefs.mutate({ notify_expiry: e.target.checked })
                }
              />
            </label>
            <label htmlFor="rider-quota" className="portalRailTgRow">
              <span className="portalRailTgRowText">
                <strong>{t("portalUI.telegram.notifyQuota")}</strong>
                <small>{t("portalUI.telegram.notifyQuotaDesc")}</small>
              </span>
              <Switch
                id="rider-quota"
                checked={binding.notify_quota}
                disabled={updatePrefs.isPending}
                onChange={(e) =>
                  updatePrefs.mutate({ notify_quota: e.target.checked })
                }
              />
            </label>
            <label htmlFor="rider-maintenance" className="portalRailTgRow">
              <span className="portalRailTgRowText">
                <strong>{t("portalUI.telegram.notifyMaintenance")}</strong>
                <small>{t("portalUI.telegram.notifyMaintenanceDesc")}</small>
              </span>
              <Switch
                id="rider-maintenance"
                checked={binding.notify_maintenance}
                disabled={updatePrefs.isPending}
                onChange={(e) =>
                  updatePrefs.mutate({ notify_maintenance: e.target.checked })
                }
              />
            </label>
          </div>
          <div className="portalRailTgFoot">
            {t("portalUI.telegram.railFootCmd")}
          </div>
        </>
      ) : pendingCode ? (
        <div className="portalRailTgPending">
          <div className="portalRailTgCodeRow">
            <span className="portalRailTgCode mono">{pendingCode.code}</span>
            {pendingCode.deep_link && (
              <a
                className="btn sm"
                href={pendingCode.deep_link}
                target="_blank"
                rel="noopener noreferrer"
              >
                <span>{t("portalUI.telegram.openBotShort")}</span>
                <ExternalLink size={12} aria-hidden="true" />
              </a>
            )}
          </div>
          <div className="portalRailTgCmd">
            <span>
              {t("portalUI.telegram.sendCmdPrefix")}{" "}
              {pendingCode.bot_username && (
                <span className="mono">@{pendingCode.bot_username} </span>
              )}
              <code className="portalInlineCode">{bindCmd}</code>
            </span>
            <CopyButton
              className="sm ghost"
              value={bindCmd}
              label={t("copy")}
            />
          </div>
          <Button
            className="sm primary portalRailTgBtn"
            disabled={checking}
            onClick={() => void verifyBound()}
          >
            <RefreshCw size={13} aria-hidden="true" />
            {t("portalUI.telegram.verifyDone")}
          </Button>
        </div>
      ) : (
        <div className="portalRailTgUnbound">
          <p className="portalRailTgDesc">
            {botReady
              ? t("portalUI.telegram.unboundDesc")
              : t("portalUI.telegram.botNotReady")}
          </p>
          <Button
            className="sm primary portalRailTgBtn"
            disabled={
              createCode.isPending || info.status === "disabled" || !botReady
            }
            onClick={() => createCode.mutate()}
          >
            <Send size={13} aria-hidden="true" />
            {createCode.isPending
              ? t("portalUI.telegram.generating")
              : t("portalUI.telegram.bindButton")}
          </Button>
        </div>
      )}
    </Card>
  );
}
