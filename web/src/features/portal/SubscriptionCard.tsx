import {
  ArrowUpRight,
  Box,
  ChevronDown,
  Download,
  ExternalLink,
  Eye,
  EyeOff,
  Feather,
  Layers,
  Link2,
  Monitor,
  QrCode,
  Rocket,
  RotateCcw,
  Shield,
  Squirrel,
  Zap,
} from "lucide-react";
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { PublicSubInfo } from "../../api";
import { CopyButton } from "../../components/common";
import { QRCodeSvg } from "../../components/common/QRCodeSvg";
import { Badge, Button, Card } from "../../components/ui";
import {
  clientImportLinks,
  downloadConfigUrl,
  webUrl,
} from "../subscriptionLinks";
import "./subscription-card.css";

type Platform = "windows" | "macos" | "ios" | "android" | "linux";

const platformOrder: Platform[] = [
  "windows",
  "macos",
  "ios",
  "android",
  "linux",
];

function detectPlatform(): Platform {
  if (typeof navigator === "undefined") return "windows";
  const ua = navigator.userAgent || "";
  if (/iPad|iPhone|iPod/i.test(ua)) return "ios";
  if (/Macintosh|Mac OS X/i.test(ua) && navigator.maxTouchPoints > 1) {
    return "ios";
  }
  if (/Android/i.test(ua)) return "android";
  if (/Macintosh|Mac OS X/i.test(ua)) return "macos";
  if (/Linux/i.test(ua)) return "linux";
  return "windows";
}

function maskSubscriptionUrl(raw: string): string {
  try {
    const u = new URL(raw);
    const segments = u.pathname.split("/");
    const lastIdx = segments.length - 1;
    if (lastIdx >= 1 && segments[lastIdx].length > 6) {
      const token = segments[lastIdx];
      segments[lastIdx] = `${token.slice(0, 4)}••••••••${token.slice(-4)}`;
      return `${u.origin}${segments.join("/")}${u.search}${u.hash}`;
    }
  } catch {
    // Fallback if relative URL
  }
  return raw.replace(/\/([^/?#]{8,})(?=[?#]|$)/, (_, tok: string) => {
    return `/${tok.slice(0, 4)}••••••••${tok.slice(-4)}`;
  });
}

const clients = [
  {
    key: "clash",
    label: "importClash",
    icon: Monitor,
    platforms: ["windows", "macos", "linux", "android"] as Platform[],
  },
  {
    key: "rocket",
    label: "dashboard.clients.shadowrocket",
    icon: Rocket,
    platforms: ["ios", "macos"] as Platform[],
  },
  {
    key: "stash",
    label: "dashboard.clients.stash",
    name: "Stash",
    icon: Layers,
    platforms: ["ios", "macos"] as Platform[],
  },
  {
    key: "egern",
    label: "dashboard.clients.egern",
    icon: Squirrel,
    platforms: ["ios", "macos"] as Platform[],
  },
  {
    key: "surge",
    label: "dashboard.clients.surge",
    icon: Zap,
    platforms: ["ios", "macos"] as Platform[],
  },
  {
    key: "loon",
    label: "dashboard.clients.loon",
    icon: Feather,
    platforms: ["ios", "macos"] as Platform[],
  },
  {
    key: "singbox",
    label: "singbox",
    icon: Box,
    platforms: ["ios", "android", "macos", "windows", "linux"] as Platform[],
  },
  {
    key: "hiddify",
    label: "dashboard.clients.hiddify",
    name: "Hiddify",
    icon: Shield,
    platforms: ["windows", "android", "macos", "linux", "ios"] as Platform[],
  },
] as const;

const formats = [
  { key: "mihomo", label: "subscriptionShare.mihomo", ext: "YAML" },
  { key: "singbox", label: "singbox", ext: "JSON" },
  { key: "egern", label: "dashboard.clients.egern", ext: "YAML" },
  { key: "surge", label: "dashboard.clients.surge", ext: "CONF" },
  { key: "loon", label: "dashboard.clients.loon", ext: "CONF" },
  { key: "base64", label: "base64", ext: "B64" },
  { key: "uri", label: "uri", ext: "TXT" },
] as const;

function SubscriptionAction({
  href,
  disabled,
  download,
  className,
  label,
  title,
  children,
}: {
  href: string;
  disabled: boolean;
  download?: boolean;
  className?: string;
  label?: string;
  title?: string;
  children: ReactNode;
}) {
  if (disabled) {
    return (
      <Button
        disabled
        className={className}
        aria-label={label}
        title={title ?? label}
      >
        {children}
      </Button>
    );
  }
  return (
    <a
      className={className ?? "btn"}
      aria-label={label}
      title={title ?? label}
      href={download ? downloadConfigUrl(href) : href}
      download={download}
    >
      {children}
    </a>
  );
}

export function SubscriptionCard({
  info,
  onResetToken,
  resetting = false,
  children,
}: {
  info: PublicSubInfo;
  onResetToken?: () => void;
  resetting?: boolean;
  children?: ReactNode;
}) {
  const { t } = useTranslation();
  const urls = useMemo(
    () => ({ ...info.urls, auto: info.urls.auto || info.sub_url }),
    [info.urls, info.sub_url],
  );
  const disabled = info.status !== "active";
  const disabledMessage = disabled
    ? t(
        `portalUI.inactiveReasons.${info.status}`,
        t("inactiveNotice", { status: t(info.status) }),
      )
    : undefined;

  const detectedPlatform = useMemo(detectPlatform, []);
  const [selectedPlatform, setSelectedPlatform] =
    useState<Platform>(detectedPlatform);
  const [revealed, setRevealed] = useState(false);
  const [qrOpen, setQrOpen] = useState(false);
  const [qrMode, setQrMode] = useState<"sub" | "rocket">("sub");
  const [formatsOpen, setFormatsOpen] = useState(false);
  const [confirmReset, setConfirmReset] = useState(false);
  const qrWrapRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (!qrOpen) return;
    function onDocClick(event: MouseEvent) {
      if (
        qrWrapRef.current &&
        !qrWrapRef.current.contains(event.target as Node)
      ) {
        setQrOpen(false);
      }
    }
    function onKeyDown(event: KeyboardEvent) {
      if (event.key === "Escape") setQrOpen(false);
    }
    document.addEventListener("mousedown", onDocClick);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("mousedown", onDocClick);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [qrOpen]);

  const auto = webUrl(urls.auto);
  const displayUrl = useMemo(
    () => (revealed ? auto : maskSubscriptionUrl(auto)),
    [auto, revealed],
  );
  const links = useMemo(
    () => clientImportLinks(urls, info.username),
    [urls, info.username],
  );
  const rocketQR = qrMode === "rocket" && Boolean(links.rocket);
  const pausedLabel = t("portalUI.servicePaused", "Service paused");

  const availableClients = useMemo(
    () => clients.filter((client) => Boolean(links[client.key])),
    [links],
  );
  const availablePlatforms = useMemo(
    () =>
      platformOrder.filter((p) =>
        availableClients.some((client) => client.platforms.includes(p)),
      ),
    [availableClients],
  );
  const activePlatform = availablePlatforms.includes(selectedPlatform)
    ? selectedPlatform
    : (availablePlatforms[0] ?? detectedPlatform);
  const platformClients = useMemo(
    () =>
      availableClients.filter((client) =>
        client.platforms.includes(activePlatform),
      ),
    [availableClients, activePlatform],
  );
  const availableFormats = useMemo(
    () =>
      formats
        .map((format) => ({ ...format, url: webUrl(urls[format.key]) }))
        .filter((format) => format.url),
    [urls],
  );

  return (
    <Card className="portalSubSplit">
      <div className="portalSubLeft">
        <div className="portalSubLeftTop">
          <div className="portalSubHead">
            <h2>{t("portalUI.subscriptionLink")}</h2>
            {!disabled && (
              <span className="portalSubBadgeHint">
                {t("portalUI.noShareHint")}
              </span>
            )}
          </div>
          {disabled ? (
            <p className="portalSubscriptionNotice">
              {disabledMessage || pausedLabel}
            </p>
          ) : (
            <p className="portalSubDesc">{t("subscriptionShare.hint")}</p>
          )}

          {auto ? (
            <div className="portalUrlToolbar">
              <div className="portalUrlBox">
                <Link2 size={13} aria-hidden="true" />
                <span
                  className="portalUrlText"
                  dir="ltr"
                  title={revealed ? auto : undefined}
                >
                  {displayUrl}
                </span>
                <button
                  type="button"
                  className="portalUrlEye"
                  aria-label={t(
                    revealed ? "portalUI.hideUrl" : "portalUI.revealUrl",
                  )}
                  title={t(
                    revealed ? "portalUI.hideUrl" : "portalUI.revealUrl",
                  )}
                  aria-pressed={revealed}
                  onClick={() => setRevealed((v) => !v)}
                >
                  {revealed ? <EyeOff size={14} /> : <Eye size={14} />}
                </button>
              </div>
              <div className="portalUrlBtns">
                <CopyButton
                  className="primary portalCopyBtn"
                  value={auto}
                  label={t("copySub")}
                />
                <div className="portalQrWrap" ref={qrWrapRef}>
                  <Button
                    className="iconBtn portalQrBtn"
                    aria-label={t("portalUI.qr")}
                    title={t("portalUI.qr")}
                    aria-expanded={qrOpen}
                    onClick={() => setQrOpen((v) => !v)}
                  >
                    <QrCode size={15} aria-hidden="true" />
                  </Button>
                  {qrOpen && (
                    <div className="portalQrPopover">
                      {links.rocket && (
                        <fieldset
                          className="portalQRMode"
                          aria-label={t("portalUI.qr")}
                          disabled={disabled}
                        >
                          <Button
                            aria-pressed={!rocketQR}
                            onClick={() => setQrMode("sub")}
                          >
                            {t("portalUI.qrUniversal", "Universal")}
                          </Button>
                          <Button
                            aria-pressed={rocketQR}
                            onClick={() => setQrMode("rocket")}
                          >
                            {t("dashboard.clients.shadowrocket")}
                          </Button>
                        </fieldset>
                      )}
                      {disabled ? (
                        <div className="portalQRPaused" aria-hidden="true">
                          <QrCode size={40} strokeWidth={1.4} />
                        </div>
                      ) : (
                        <QRCodeSvg value={rocketQR ? links.rocket : auto} />
                      )}
                      <p className="portalQrCaption">
                        {disabled
                          ? pausedLabel
                          : rocketQR
                            ? t("portalUI.qrRocketHint")
                            : t("portalUI.qrClientHint")}
                      </p>
                    </div>
                  )}
                </div>
              </div>
            </div>
          ) : (
            <p className="portalSubDesc">{t("linkUnavailable")}</p>
          )}
        </div>

        <div className="portalSubLeftBottom">
          <div className="portalSubFoot">
            <div className="portalSubFootLinks">
              {auto && (
                <SubscriptionAction
                  href={auto}
                  disabled={disabled}
                  download
                  className="portalLinkBtn"
                >
                  <Download size={13} aria-hidden="true" />
                  <span>{t("downloadConfig")}</span>
                </SubscriptionAction>
              )}
              {availableFormats.length > 0 && (
                <button
                  type="button"
                  className={`portalLinkBtn${formatsOpen ? " active" : ""}`}
                  aria-expanded={formatsOpen}
                  onClick={() => setFormatsOpen((v) => !v)}
                >
                  <span>{t("portalUI.otherFormats")}</span>
                  <span className="mono">{availableFormats.length}</span>
                  <ChevronDown
                    size={12}
                    aria-hidden="true"
                    className={formatsOpen ? "rotated" : undefined}
                  />
                </button>
              )}
            </div>
            {onResetToken && (
              <button
                type="button"
                className="portalLinkBtn danger"
                aria-expanded={confirmReset}
                onClick={() => setConfirmReset((v) => !v)}
              >
                <RotateCcw size={12} aria-hidden="true" />
                <span>{t("portalUI.resetLinkShort")}</span>
              </button>
            )}
          </div>

          {onResetToken && confirmReset && (
            <div className="portalResetConfirm" role="alert">
              <span>{t("portalUI.resetConfirmShort")}</span>
              <div className="portalResetConfirmActions">
                <Button
                  className="sm"
                  disabled={resetting}
                  onClick={() => setConfirmReset(false)}
                >
                  {t("cancel")}
                </Button>
                <Button
                  className="sm danger"
                  disabled={resetting}
                  onClick={() => onResetToken()}
                >
                  {t("portalUI.confirmReset")}
                </Button>
              </div>
            </div>
          )}
        </div>
      </div>

      {availableClients.length > 0 && (
        <section className="portalSubRight" aria-label={t("subscribe")}>
          <div className="portalSubRightHead">
            <div className="portalSubRightTitle">
              <h3>{t("subscribe")}</h3>
              <Badge className="portalDeviceBadge">
                {t(`portalUI.platform.${detectedPlatform}`)}
              </Badge>
            </div>
            {availablePlatforms.length > 1 && (
              <fieldset
                className="segmented portalPlatformSeg"
                aria-label={t("subscribe")}
              >
                {availablePlatforms.map((plat) => (
                  <button
                    type="button"
                    key={plat}
                    aria-pressed={activePlatform === plat}
                    onClick={() => setSelectedPlatform(plat)}
                  >
                    {t(`portalUI.platformShort.${plat}`)}
                  </button>
                ))}
              </fieldset>
            )}
          </div>
          <div className="portalClientGrid">
            {platformClients.map((client, idx) => (
              <SubscriptionAction
                key={client.key}
                href={links[client.key]}
                disabled={disabled}
                className="portalClientTile"
              >
                <span className="portalClientTileLhs">
                  <client.icon size={14} aria-hidden="true" />
                  <span className="portalClientTileName">
                    {"name" in client
                      ? t(client.label, client.name)
                      : t(client.label)}
                  </span>
                  {idx === 0 && (
                    <Badge className="portalRecBadge">
                      {t("portalUI.recommendedBadge")}
                    </Badge>
                  )}
                </span>
                <ArrowUpRight
                  size={12}
                  className="portalClientArrow"
                  aria-hidden="true"
                />
              </SubscriptionAction>
            ))}
          </div>
        </section>
      )}

      {children && <div className="portalSubAddon">{children}</div>}

      {formatsOpen && availableFormats.length > 0 && (
        <div className="portalFmtDrawer">
          <div className="portalFmtGrid">
            {availableFormats.map(({ key, label, ext, url }) => {
              const format = t(label);
              return (
                <div key={key} className="portalFmtTile">
                  <div className="portalFmtInfo">
                    <strong>{format}</strong>
                    <span className="portalFormatExt">{ext}</span>
                  </div>
                  <div className="portalFmtActions">
                    <CopyButton
                      value={url}
                      className="sm ghost"
                      label={t("copy")}
                      aria-label={t("subscriptionShare.copyFormat", { format })}
                    />
                    <SubscriptionAction
                      className="btn sm ghost iconBtn"
                      href={url}
                      disabled={disabled}
                      download
                      label={t("subscriptionShare.downloadFormat", { format })}
                    >
                      <Download size={13} aria-hidden="true" />
                    </SubscriptionAction>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}
    </Card>
  );
}

/**
 * Retained for admin UserShareModal dialog.
 */
export function SubscriptionLinks({
  urls,
  profileName,
  disabled = false,
  disabledMessage,
  isShareDialog = false,
  hideQR = false,
  children,
}: {
  urls: PublicSubInfo["urls"];
  profileName?: string;
  disabled?: boolean;
  disabledMessage?: string;
  isShareDialog?: boolean;
  hideQR?: boolean;
  children?: ReactNode;
}) {
  const { t } = useTranslation();
  const [qrMode, setQrMode] = useState<"sub" | "rocket">("sub");
  const [revealed, setRevealed] = useState(isShareDialog);
  const auto = webUrl(urls.auto);
  const displayUrl = useMemo(
    () => (revealed ? auto : maskSubscriptionUrl(auto)),
    [auto, revealed],
  );
  const links = clientImportLinks(urls, profileName);
  const rocketQR = qrMode === "rocket" && Boolean(links.rocket);
  const pausedLabel = t("portalUI.servicePaused", "Service paused");
  const availableClients = clients.filter((client) => links[client.key]);
  const availableFormats = formats
    .map((format) => ({ ...format, url: webUrl(urls[format.key]) }))
    .filter((format) => format.url);

  return (
    <>
      <div className="portalSubscriptionDetail">
        <div className="portalLinkFields">
          <div>
            <h2>{t("portalUI.subscriptionLink")}</h2>
            {disabled ? (
              <p className="portalSubscriptionNotice">
                {disabledMessage || pausedLabel}
              </p>
            ) : (
              <p className="portalLinkHint">{t("subscriptionShare.hint")}</p>
            )}
          </div>
          {auto ? (
            <>
              <div className="portalLinkFieldRow">
                <div className="portalLinkField" data-url={displayUrl}>
                  <Link2 size={15} aria-hidden="true" />
                  <textarea
                    readOnly
                    rows={1}
                    spellCheck={false}
                    aria-label={t("portalUI.subscriptionLink")}
                    value={displayUrl}
                    dir="ltr"
                    onFocus={(event) => {
                      if (revealed) event.currentTarget.select();
                    }}
                  />
                </div>
                <Button
                  className="iconBtn"
                  aria-label={t(
                    revealed ? "portalUI.hideUrl" : "portalUI.revealUrl",
                  )}
                  title={t(
                    revealed ? "portalUI.hideUrl" : "portalUI.revealUrl",
                  )}
                  aria-pressed={revealed}
                  onClick={() => setRevealed((v) => !v)}
                >
                  {revealed ? <EyeOff size={15} /> : <Eye size={15} />}
                </Button>
              </div>
              <div className="portalLinkActions">
                <CopyButton
                  className="primary"
                  value={auto}
                  label={t("copySub")}
                />
                {isShareDialog ? (
                  <a
                    className="btn"
                    href={auto}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    <ExternalLink size={15} aria-hidden="true" />
                    {t("openPortal")}
                  </a>
                ) : (
                  <SubscriptionAction
                    href={auto}
                    disabled={disabled}
                    download
                    className="btn"
                  >
                    <Download size={15} aria-hidden="true" />
                    {t("downloadConfig")}
                  </SubscriptionAction>
                )}
              </div>
            </>
          ) : (
            <p>{t("linkUnavailable")}</p>
          )}
        </div>
        {auto && !hideQR && (
          <figure className="portalSubscriptionQR">
            {links.rocket && (
              <fieldset
                className="portalQRMode"
                aria-label={t("portalUI.qr")}
                disabled={disabled}
              >
                <Button
                  aria-pressed={!rocketQR}
                  onClick={() => setQrMode("sub")}
                >
                  {t("portalUI.qrUniversal", "Universal")}
                </Button>
                <Button
                  aria-pressed={rocketQR}
                  onClick={() => setQrMode("rocket")}
                >
                  {t("dashboard.clients.shadowrocket")}
                </Button>
              </fieldset>
            )}
            {disabled ? (
              <div className="portalQRPaused" aria-hidden="true">
                <QrCode size={44} strokeWidth={1.4} />
              </div>
            ) : (
              <QRCodeSvg value={rocketQR ? links.rocket : auto} />
            )}
            <figcaption>
              {disabled
                ? pausedLabel
                : rocketQR
                  ? t("portalUI.qrRocketHint")
                  : t("portalUI.qrClientHint")}
            </figcaption>
          </figure>
        )}
      </div>
      {availableClients.length > 0 && (
        <section className="portalClientSection">
          <div className="portalClientHeader">
            <h3>{t("subscribe")}</h3>
          </div>
          <div className="portalClientLinks">
            {availableClients.map((client) => (
              <SubscriptionAction
                key={client.key}
                href={links[client.key]}
                disabled={disabled}
                className="btn"
              >
                <client.icon size={16} aria-hidden="true" />
                <span>
                  {"name" in client
                    ? t(client.label, client.name)
                    : t(client.label)}
                </span>
              </SubscriptionAction>
            ))}
          </div>
        </section>
      )}
      {children}
      {availableFormats.length > 0 && (
        <details className="portalManualFormats">
          <summary>
            <span className="portalManualSummaryLeft">
              <span>
                {t(
                  isShareDialog
                    ? "subscriptionShare.moreFormats"
                    : "subscriptionShare.manualDownloads",
                )}
              </span>
              <span className="countPill">{availableFormats.length}</span>
            </span>
            <ChevronDown size={15} aria-hidden="true" />
          </summary>
          <ul className="portalManualGrid">
            {availableFormats.map(({ key, label, ext, url }) => {
              const format = t(label);
              return (
                <li key={key} className="portalManualTile">
                  <div className="portalManualInfo">
                    <strong>{format}</strong>
                    <span className="portalFormatExt">{ext}</span>
                  </div>
                  <div className="portalFormatActions">
                    <CopyButton
                      value={url}
                      className="sm"
                      label={t("copyLink")}
                      aria-label={t("subscriptionShare.copyFormat", { format })}
                    />
                    {!isShareDialog && (
                      <SubscriptionAction
                        className="btn sm"
                        href={url}
                        disabled={disabled}
                        download
                        label={t("subscriptionShare.downloadFormat", {
                          format,
                        })}
                      >
                        <Download size={13} aria-hidden="true" />
                        {t("download")}
                      </SubscriptionAction>
                    )}
                  </div>
                </li>
              );
            })}
          </ul>
        </details>
      )}
    </>
  );
}
