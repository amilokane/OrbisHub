import { useMutation } from "@tanstack/react-query";
import { ExternalLink, RefreshCw, Send, Unlink } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import type { PublicSubInfo } from "../../api";
import { appPath } from "../../appPath";
import { CopyButton } from "../../components/common";
import { Button, Card, Dialog, Switch } from "../../components/ui";

interface BindCodeResponse {
  code: string;
  expires_at: number;
  bot_username: string;
  deep_link: string;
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

  return (
    <>
      <Card className="portalRailTgCard">
        <div className="portalRailTgHead">
          <span className="portalRailTgTitle">
            <Send size={14} aria-hidden="true" />
            <strong>{t("portalUI.telegram.title")}</strong>
          </span>
          {binding && (
            <Button
              className="iconBtn ghost danger"
              title={t("portalUI.telegram.unbind")}
              aria-label={t("portalUI.telegram.unbind")}
              disabled={unbind.isPending}
              onClick={() => unbind.mutate()}
            >
              <Unlink size={13} aria-hidden="true" />
            </Button>
          )}
        </div>

        {binding ? (
          <div className="portalRailTgBody">
            <div className="portalRailTgStatus">
              <span className="liveDot" aria-hidden="true" />
              <span className="mono">
                {binding.external_handle || t("portalUI.telegram.boundBadge")}
              </span>
            </div>
            <div className="portalRailTgSwitches">
              <label htmlFor="rider-expiry" className="portalRailTgSwitch">
                <span>{t("portalUI.telegram.notifyExpiry")}</span>
                <Switch
                  id="rider-expiry"
                  checked={binding.notify_expiry}
                  disabled={updatePrefs.isPending}
                  onChange={(e) =>
                    updatePrefs.mutate({ notify_expiry: e.target.checked })
                  }
                />
              </label>
              <label htmlFor="rider-quota" className="portalRailTgSwitch">
                <span>{t("portalUI.telegram.notifyQuota")}</span>
                <Switch
                  id="rider-quota"
                  checked={binding.notify_quota}
                  disabled={updatePrefs.isPending}
                  onChange={(e) =>
                    updatePrefs.mutate({ notify_quota: e.target.checked })
                  }
                />
              </label>
            </div>
            <small className="portalRailTgFoot">
              {t("portalUI.telegram.boundHint")}
            </small>
          </div>
        ) : (
          <div className="portalRailTgBody">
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

      {!binding && pendingCode && (
        <Dialog
          title={t("portalUI.telegram.title")}
          onClose={() => setPendingCode(null)}
        >
          <div className="portalTgDialogBody">
            {pendingCode.deep_link && (
              <a
                className="btn primary"
                href={pendingCode.deep_link}
                target="_blank"
                rel="noopener noreferrer"
              >
                <ExternalLink size={14} aria-hidden="true" />
                {t("portalUI.telegram.openBot")}
              </a>
            )}
            <p className="portalTelegramManualHint">
              {t("portalUI.telegram.manualHint")}
            </p>
            <div className="portalTelegramCmdRow">
              <code className="mono">{`/bind ${pendingCode.code}`}</code>
              <CopyButton
                className="sm"
                value={`/bind ${pendingCode.code}`}
                label={t("copy")}
              />
            </div>
            <div className="portalTgDialogFoot">
              <Button
                className="sm"
                disabled={checking}
                onClick={() => void verifyBound()}
              >
                <RefreshCw size={13} aria-hidden="true" />
                {t("portalUI.telegram.checkStatus")}
              </Button>
            </div>
          </div>
        </Dialog>
      )}
    </>
  );
}
