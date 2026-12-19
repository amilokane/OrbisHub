import { useMutation } from "@tanstack/react-query";
import {
  Download,
  FileText,
  KeyRound,
  Lock,
  LogOut,
  RefreshCw,
  ShieldAlert,
  ShieldCheck,
  ShieldOff,
} from "lucide-react";
import { Suspense, lazy, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { type Admin, api, client, useResource } from "../../api";
import { Credentials } from "../../components/Credentials";
import { CopyButton, SectionCard } from "../../components/common";
import { QRCodeSvg } from "../../components/common/QRCodeSvg";
import {
  Badge,
  Button,
  Input,
  Label,
  Skeleton,
  SlideDrawer,
} from "../../components/ui";
import "./security.css";

const AuditLogsTab = lazy(() =>
  import("./AuditLogsTab").then((m) => ({ default: m.AuditLogsTab })),
);

interface Setup2FAResponse {
  secret: string;
  issuer: string;
  account: string;
  otpauth_uri: string;
}

function downloadRecoveryCodesFile(username: string, codes: string[]) {
  const body = [
    "OrbisHub 2FA Recovery Codes",
    `Account: ${username}`,
    `Generated: ${new Date().toISOString()}`,
    "",
    ...codes,
    "",
    "Each recovery code can only be used once. Keep this file in a safe place.",
  ].join("\n");
  const blob = new Blob([body], { type: "text/plain;charset=utf-8" });
  const link = document.createElement("a");
  link.href = URL.createObjectURL(blob);
  link.download = `orbishub-2fa-recovery-${username || "admin"}.txt`;
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(link.href), 1000);
}

export function SecuritySettingsTab({
  initialAuditOpen = false,
  onAuditClose,
}: {
  initialAuditOpen?: boolean;
  onAuditClose?: () => void;
}) {
  const { t, i18n } = useTranslation();
  const admin = useResource<Admin>("auth/me");
  const [auditOpen, setAuditOpen] = useState(initialAuditOpen);
  const [setupData, setSetupData] = useState<Setup2FAResponse | null>(null);
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [manageMode, setManageMode] = useState<"disable" | "regen" | null>(
    null,
  );

  useEffect(() => {
    if (initialAuditOpen) setAuditOpen(true);
  }, [initialAuditOpen]);

  const startSetup = useMutation({
    mutationFn: () => api<Setup2FAResponse>("auth/2fa/setup", "POST"),
    onSuccess: (data) => {
      setSetupData(data);
      setPassword("");
      setCode("");
      setRecoveryCodes(null);
    },
    onError: (e) => toast.error(e.message),
  });

  const enable2FA = useMutation({
    mutationFn: () =>
      api<{ recovery_codes: string[]; admin: Admin }>(
        "auth/2fa/enable",
        "POST",
        {
          current_password: password,
          secret: setupData?.secret,
          code: code.trim(),
        },
      ),
    onSuccess: (res) => {
      client.setQueryData(["auth/me"], res.admin);
      setSetupData(null);
      setPassword("");
      setCode("");
      setRecoveryCodes(res.recovery_codes);
      void client.invalidateQueries({ queryKey: ["audit-logs"] });
      toast.success(t("security2fa.enabledSuccess"));
    },
    onError: (e) => toast.error(e.message),
  });

  const disable2FA = useMutation({
    mutationFn: () =>
      api<{ admin: Admin }>("auth/2fa/disable", "POST", {
        current_password: password,
        code: code.trim(),
      }),
    onSuccess: (res) => {
      client.setQueryData(["auth/me"], res.admin);
      setManageMode(null);
      setPassword("");
      setCode("");
      setRecoveryCodes(null);
      void client.invalidateQueries({ queryKey: ["audit-logs"] });
      toast.success(t("security2fa.disabledSuccess"));
    },
    onError: (e) => toast.error(e.message),
  });

  const regenCodes = useMutation({
    mutationFn: () =>
      api<{ recovery_codes: string[]; admin: Admin }>(
        "auth/2fa/recovery-codes",
        "POST",
        { current_password: password, code: code.trim() },
      ),
    onSuccess: (res) => {
      client.setQueryData(["auth/me"], res.admin);
      setManageMode(null);
      setPassword("");
      setCode("");
      setRecoveryCodes(res.recovery_codes);
      void client.invalidateQueries({ queryKey: ["audit-logs"] });
      toast.success(t("security2fa.recoveryRegenerated"));
    },
    onError: (e) => toast.error(e.message),
  });

  const revokeSessions = useMutation({
    mutationFn: () =>
      api<{ status: string; token: string; session_version: number }>(
        "auth/revoke-sessions",
        "POST",
      ),
    onSuccess: (res) => {
      if (res.token) localStorage.setItem("token", res.token);
      void client.invalidateQueries({ queryKey: ["auth/me"] });
      void client.invalidateQueries({ queryKey: ["audit-logs"] });
      toast.success(t("securityUI.sessionsRevoked"));
    },
    onError: (e) => toast.error(e.message),
  });

  const totpEnabled = !!admin.data?.totp_enabled;
  const recoveryLeft = admin.data?.recovery_codes_remaining ?? 0;

  return (
    <div className="settingsStack">
      {/* Flat Account Status & Action Bar (Directly on canvas, zero nested boxes) */}
      <div className="settingsHeadBar">
        <div className="settingsHeadLeft">
          {admin.data ? (
            <>
              <span
                className="settingsStatusDot"
                data-tone={totpEnabled ? "success" : "warning"}
                aria-hidden="true"
              />
              <strong>{admin.data.username}</strong>
              <Badge className={totpEnabled ? "success" : "warning"}>
                {totpEnabled ? (
                  <ShieldCheck size={12} aria-hidden="true" />
                ) : (
                  <ShieldAlert size={12} aria-hidden="true" />
                )}
                {t(
                  totpEnabled
                    ? "securityUI.postureProtected"
                    : "securityUI.postureRecommended",
                )}
              </Badge>
              <span className="settingsHeadMeta">
                {t("settingsUI.created", {
                  date: new Date(admin.data.created_at).toLocaleDateString(
                    i18n.language,
                  ),
                })}
                {" · "}v{admin.data.session_version ?? 1}
              </span>
            </>
          ) : admin.error ? (
            <span className="settingsFieldError" role="alert">
              {admin.error.message}
            </span>
          ) : (
            <span className="settingsHeadMeta">{t("loading")}</span>
          )}
        </div>

        <div className="settingsHeadActions">
          <Button className="subtle sm" onClick={() => setAuditOpen(true)}>
            <FileText size={13} aria-hidden="true" />
            {t("settingsUI.tabs.audit")}
          </Button>
          <Button
            className="ghost sm secRevokeBtn"
            disabled={revokeSessions.isPending}
            onClick={() => revokeSessions.mutate()}
          >
            <LogOut size={13} aria-hidden="true" />
            {t(
              revokeSessions.isPending
                ? "loading"
                : "securityUI.revokeSessions",
            )}
          </Button>
        </div>
      </div>

      {/* Single-Layer Two-Column Workbench: Password + 2FA */}
      <div className="settingsTwoCol">
        <SectionCard
          headingId="settings-password-title"
          icon={<Lock size={15} />}
          title={t("change")}
          description={t("settingsUI.passwordHint")}
          bodyClassName="secPasswordBody"
        >
          <Credentials />
        </SectionCard>

        <SectionCard
          headingId="settings-2fa-title"
          icon={
            totpEnabled ? <ShieldCheck size={15} /> : <ShieldOff size={15} />
          }
          title={t("security2fa.title")}
          description={t("security2fa.desc")}
          actions={
            <Badge className={totpEnabled ? "success" : ""}>
              {t(
                totpEnabled
                  ? "security2fa.statusEnabled"
                  : "security2fa.statusDisabled",
              )}
            </Badge>
          }
          bodyClassName="sec2FABody"
        >
          {recoveryCodes && (
            <section
              className="secRecoveryPanel"
              aria-label={t("security2fa.recoveryTitle")}
            >
              <header>
                <KeyRound size={14} aria-hidden="true" />
                <span>{t("security2fa.recoveryTitle")}</span>
              </header>
              <p>{t("security2fa.recoveryHint")}</p>
              <div className="secRecoveryGrid">
                {recoveryCodes.map((rc) => (
                  <code key={rc} className="secRecoveryCode">
                    {rc}
                  </code>
                ))}
              </div>
              <div className="row wrap">
                <CopyButton
                  value={recoveryCodes.join("\n")}
                  label={t("security2fa.copyRecovery")}
                />
                <Button
                  className="subtle sm"
                  onClick={() =>
                    downloadRecoveryCodesFile(
                      admin.data?.username ?? "admin",
                      recoveryCodes,
                    )
                  }
                >
                  <Download size={14} aria-hidden="true" />
                  {t("securityUI.downloadRecovery")}
                </Button>
                <Button
                  className="ghost sm"
                  onClick={() => setRecoveryCodes(null)}
                >
                  {t("close")}
                </Button>
              </div>
            </section>
          )}

          {!totpEnabled && !setupData && (
            <>
              <ol className="sec2FASteps">
                <li>
                  <span className="sec2FAStepNum">1</span>
                  <span>{t("securityUI.stepScan")}</span>
                </li>
                <li>
                  <span className="sec2FAStepNum">2</span>
                  <span>{t("securityUI.stepVerify")}</span>
                </li>
                <li>
                  <span className="sec2FAStepNum">3</span>
                  <span>{t("securityUI.stepBackup")}</span>
                </li>
              </ol>
              <div className="secCardFooterAction">
                <Button
                  className="primary sm"
                  disabled={startSetup.isPending}
                  onClick={() => startSetup.mutate()}
                >
                  <KeyRound size={14} aria-hidden="true" />
                  {t("security2fa.setupButton")}
                </Button>
              </div>
            </>
          )}

          {!totpEnabled && setupData && (
            <form
              className="sec2FASetupGrid"
              onSubmit={(e) => {
                e.preventDefault();
                enable2FA.mutate();
              }}
            >
              <div className="secQrRow">
                <div className="secQrFrame">
                  <QRCodeSvg value={setupData.otpauth_uri} />
                </div>
                <div className="secSecretBox">
                  <small>{t("security2fa.scanHint")}</small>
                  <Label>{t("security2fa.manualSecret")}</Label>
                  <div className="secSecretChip">
                    <code>{setupData.secret}</code>
                    <CopyButton value={setupData.secret} />
                  </div>
                </div>
              </div>
              <div className="secInlineForm">
                <Label htmlFor="totp-enable-pass">
                  {t("current_password")}
                </Label>
                <Input
                  id="totp-enable-pass"
                  type="password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  autoComplete="current-password"
                  required
                />
                <Label htmlFor="totp-enable-code">
                  {t("security2fa.codeLabel")}
                </Label>
                <Input
                  id="totp-enable-code"
                  value={code}
                  onChange={(e) => setCode(e.target.value)}
                  placeholder="123456"
                  autoComplete="one-time-code"
                  required
                />
                <div className="row">
                  <Button
                    className="primary sm"
                    type="submit"
                    disabled={enable2FA.isPending || !password || !code.trim()}
                  >
                    {t(
                      enable2FA.isPending
                        ? "loading"
                        : "security2fa.confirmEnable",
                    )}
                  </Button>
                  <Button
                    className="ghost sm"
                    onClick={() => setSetupData(null)}
                  >
                    {t("cancel")}
                  </Button>
                </div>
              </div>
            </form>
          )}

          {totpEnabled && (
            <>
              <div className="sec2FAProtectedRow" data-low={recoveryLeft <= 2}>
                <div>
                  <strong>{t("securityUI.totpActiveTitle")}</strong>
                  <small>
                    {t("security2fa.recoveryRemaining", {
                      count: recoveryLeft,
                    })}
                  </small>
                </div>
                <Badge className={recoveryLeft <= 2 ? "warning" : "success"}>
                  {recoveryLeft} / 8
                </Badge>
              </div>
              {!manageMode ? (
                <div className="secCardFooterAction">
                  <div className="row wrap">
                    <Button
                      className="subtle sm"
                      onClick={() => {
                        setManageMode("regen");
                        setPassword("");
                        setCode("");
                      }}
                    >
                      <RefreshCw size={13} aria-hidden="true" />
                      {t("security2fa.regenerateRecovery")}
                    </Button>
                    <Button
                      className="danger sm"
                      onClick={() => {
                        setManageMode("disable");
                        setPassword("");
                        setCode("");
                      }}
                    >
                      <ShieldAlert size={13} aria-hidden="true" />
                      {t("security2fa.disableButton")}
                    </Button>
                  </div>
                </div>
              ) : (
                <form
                  className="secInlineForm"
                  onSubmit={(e) => {
                    e.preventDefault();
                    if (manageMode === "disable") disable2FA.mutate();
                    else regenCodes.mutate();
                  }}
                >
                  <Label htmlFor="totp-manage-pass">
                    {t("current_password")}
                  </Label>
                  <Input
                    id="totp-manage-pass"
                    type="password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    autoComplete="current-password"
                    required
                  />
                  <Label htmlFor="totp-manage-code">
                    {t("security2fa.codeLabel")}
                  </Label>
                  <Input
                    id="totp-manage-code"
                    value={code}
                    onChange={(e) => setCode(e.target.value)}
                    placeholder={t("security2fa.codePlaceholder")}
                    autoComplete="one-time-code"
                    required
                  />
                  <div className="row">
                    <Button
                      type="submit"
                      className={
                        manageMode === "disable" ? "danger sm" : "primary sm"
                      }
                      disabled={
                        disable2FA.isPending ||
                        regenCodes.isPending ||
                        !password ||
                        !code.trim()
                      }
                    >
                      {t(
                        manageMode === "disable"
                          ? "security2fa.confirmDisable"
                          : "security2fa.regenerateRecovery",
                      )}
                    </Button>
                    <Button
                      className="ghost sm"
                      onClick={() => setManageMode(null)}
                    >
                      {t("cancel")}
                    </Button>
                  </div>
                </form>
              )}
            </>
          )}
        </SectionCard>
      </div>

      {auditOpen && (
        <SlideDrawer
          title={t("auditLogs.title")}
          subtitle={t("auditLogs.desc")}
          width={860}
          onClose={() => {
            setAuditOpen(false);
            onAuditClose?.();
          }}
        >
          <Suspense fallback={<Skeleton />}>
            <AuditLogsTab embedded />
          </Suspense>
        </SlideDrawer>
      )}
    </div>
  );
}
