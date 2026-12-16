import { useMutation } from "@tanstack/react-query";
import {
  ArrowRight,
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
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import { type Admin, api, client, useResource } from "../../api";
import { Credentials } from "../../components/Credentials";
import { CopyButton } from "../../components/common";
import { QRCodeSvg } from "../../components/common/QRCodeSvg";
import {
  Badge,
  Button,
  Card,
  Input,
  Label,
  Skeleton,
} from "../../components/ui";
import "./security.css";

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

export function SecuritySettingsTab() {
  const { t, i18n } = useTranslation();
  const admin = useResource<Admin>("auth/me");
  const [setupData, setSetupData] = useState<Setup2FAResponse | null>(null);
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [manageMode, setManageMode] = useState<"disable" | "regen" | null>(
    null,
  );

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
  const adminInitial = Array.from(
    admin.data?.username?.trim() || "A",
  )[0]?.toUpperCase();

  return (
    <div className="secPage">
      {/* Top Security Posture Hero Banner */}
      <Card
        className="settingsCard secHeroCard"
        data-protected={totpEnabled}
        aria-labelledby="settings-security-title"
      >
        {admin.data ? (
          <>
            <div className="secIdentity">
              <span className="secAvatar" aria-hidden="true">
                {adminInitial}
              </span>
              <div className="secIdentityText">
                <div className="secIdentityNameRow">
                  <strong id="settings-security-title">
                    {admin.data.username}
                  </strong>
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
                </div>
                <p className="secIdentityMeta">
                  {t("settingsUI.currentAdmin")} ·{" "}
                  {t("settingsUI.created", {
                    date: new Date(admin.data.created_at).toLocaleDateString(
                      i18n.language,
                    ),
                  })}
                </p>
              </div>
            </div>
            <div className="secHeroRight">
              <dl className="secHeroMetrics">
                <div className="secMetricBox">
                  <dt>{t("securityUI.metric2fa")}</dt>
                  <dd data-tone={totpEnabled ? "success" : "warning"}>
                    {t(
                      totpEnabled
                        ? "security2fa.statusEnabled"
                        : "security2fa.statusDisabled",
                    )}
                  </dd>
                </div>
                <div className="secMetricBox">
                  <dt>{t("securityUI.metricRecovery")}</dt>
                  <dd
                    data-tone={
                      !totpEnabled
                        ? undefined
                        : recoveryLeft <= 2
                          ? "warning"
                          : "success"
                    }
                  >
                    {totpEnabled ? `${recoveryLeft} / 8` : "—"}
                  </dd>
                </div>
                <div className="secMetricBox">
                  <dt>{t("securityUI.metricLevel")}</dt>
                  <dd data-tone={totpEnabled ? "success" : "warning"}>
                    {t(
                      totpEnabled
                        ? "securityUI.levelHigh"
                        : "securityUI.levelStandard",
                    )}
                  </dd>
                </div>
              </dl>
              <Link
                to="/settings?tab=audit"
                className="btn subtle sm secAuditShortcut"
              >
                <FileText size={14} aria-hidden="true" />
                {t("securityUI.openAuditLogs")}
                <ArrowRight size={13} aria-hidden="true" />
              </Link>
            </div>
          </>
        ) : admin.error ? (
          <div className="settingsIdentity">
            <p className="settingsFieldError" role="alert">
              {admin.error.message}
            </p>
            <Button className="subtle sm" onClick={() => void admin.refetch()}>
              {t("retry")}
            </Button>
          </div>
        ) : (
          <Skeleton />
        )}
      </Card>

      {/* Two-Column Workbench: Password Management + TOTP 2FA */}
      <div className="secWorkbench">
        <Card
          className="settingsCard secPanelCard"
          aria-labelledby="settings-password-title"
        >
          <header className="secPanelHead">
            <div className="secPanelTitle">
              <span className="secIconTile info">
                <Lock size={16} aria-hidden="true" />
              </span>
              <div>
                <h2 id="settings-password-title">{t("change")}</h2>
                <p>{t("settingsUI.passwordHint")}</p>
              </div>
            </div>
          </header>
          <div className="secPasswordBody">
            <Credentials />
          </div>
        </Card>

        <Card
          className="settingsCard secPanelCard"
          aria-labelledby="settings-2fa-title"
        >
          <header className="secPanelHead">
            <div className="secPanelTitle">
              <span
                className={`secIconTile ${totpEnabled ? "success" : "warning"}`}
              >
                {totpEnabled ? (
                  <ShieldCheck size={16} aria-hidden="true" />
                ) : (
                  <ShieldOff size={16} aria-hidden="true" />
                )}
              </span>
              <div>
                <h2 id="settings-2fa-title">{t("security2fa.title")}</h2>
                <p>{t("security2fa.desc")}</p>
              </div>
            </div>
            <Badge className={totpEnabled ? "success" : ""}>
              {t(
                totpEnabled
                  ? "security2fa.statusEnabled"
                  : "security2fa.statusDisabled",
              )}
            </Badge>
          </header>

          {recoveryCodes && (
            <section
              className="secRecoveryPanel"
              aria-label={t("security2fa.recoveryTitle")}
            >
              <header>
                <KeyRound size={15} aria-hidden="true" />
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
              <div>
                <Button
                  className="primary"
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
              <div
                className="sec2FAProtectedBanner"
                data-low={recoveryLeft <= 2}
              >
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
                <div className="row wrap">
                  <Button
                    className="subtle sm"
                    onClick={() => {
                      setManageMode("regen");
                      setPassword("");
                      setCode("");
                    }}
                  >
                    <RefreshCw size={14} aria-hidden="true" />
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
                    <ShieldAlert size={14} aria-hidden="true" />
                    {t("security2fa.disableButton")}
                  </Button>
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
        </Card>
      </div>

      <Card className="settingsCard secPanelCard">
        <header className="secPanelHead">
          <div className="secPanelTitle">
            <span className="secIconTile warning">
              <LogOut size={16} aria-hidden="true" />
            </span>
            <div>
              <h2>{t("securityUI.sessionsTitle")}</h2>
              <p>{t("securityUI.sessionsDesc")}</p>
            </div>
          </div>
          <div className="row wrap">
            <Badge>v{admin.data?.session_version ?? 1}</Badge>
            <Button
              className="danger sm"
              disabled={revokeSessions.isPending}
              onClick={() => revokeSessions.mutate()}
            >
              <LogOut size={14} aria-hidden="true" />
              {t(
                revokeSessions.isPending
                  ? "loading"
                  : "securityUI.revokeSessions",
              )}
            </Button>
          </div>
        </header>
      </Card>
    </div>
  );
}
