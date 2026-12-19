import {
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
  Shield,
  Smartphone,
  Squirrel,
  Zap,
} from "lucide-react";
import { type ReactNode, useMemo, useState } from "react";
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

type Platform = "ios" | "android" | "macos" | "windows" | "linux";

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
    key: "egern",
    label: "dashboard.clients.egern",
    icon: Squirrel,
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
    key: "stash",
    label: "dashboard.clients.stash",
    name: "Stash",
    icon: Layers,
    platforms: ["ios", "macos"] as Platform[],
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

export function SubscriptionQRCard({
  urls,
  profileName,
  disabled = false,
}: {
  urls: PublicSubInfo["urls"];
  profileName?: string;
  disabled?: boolean;
}) {
  const { t } = useTranslation();
  const [qrMode, setQrMode] = useState<"sub" | "rocket">("sub");
  const auto = webUrl(urls.auto);
  const links = clientImportLinks(urls, profileName);
  const rocketQR = qrMode === "rocket" && Boolean(links.rocket);
  const pausedLabel = t("portalUI.servicePaused", "Service paused");
  if (!auto) return null;
  return (
    <Card className="portalRailQRCard">
      {links.rocket && (
        <fieldset
          className="portalQRMode"
          aria-label={t("portalUI.qr")}
          disabled={disabled}
        >
          <Button aria-pressed={!rocketQR} onClick={() => setQrMode("sub")}>
            {t("portalUI.qrUniversal", "Universal")}
          </Button>
          <Button aria-pressed={rocketQR} onClick={() => setQrMode("rocket")}>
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
      <p className="portalRailQRCaption">
        {disabled
          ? pausedLabel
          : rocketQR
            ? t(
                "portalUI.qrRocketHint",
                "Scan with the system camera or Shadowrocket to import the subscription.",
              )
            : t(
                "portalUI.qrClientHint",
                "Scan with your proxy client to import the subscription.",
              )}
      </p>
    </Card>
  );
}

export function SubscriptionCard({
  info,
  hideQR = false,
  children,
}: { info: PublicSubInfo; hideQR?: boolean; children?: ReactNode }) {
  const { t } = useTranslation();
  return (
    <Card className="portalSubscription">
      <SubscriptionLinks
        urls={{ ...info.urls, auto: info.urls.auto || info.sub_url }}
        profileName={info.username}
        disabled={info.status !== "active"}
        hideQR={hideQR}
        disabledMessage={
          info.status !== "active"
            ? t(
                `portalUI.inactiveReasons.${info.status}`,
                t("inactiveNotice", { status: t(info.status) }),
              )
            : undefined
        }
      >
        {children}
      </SubscriptionLinks>
    </Card>
  );
}

function SubscriptionAction({
  href,
  disabled,
  download,
  className,
  label,
  children,
}: {
  href: string;
  disabled: boolean;
  download?: boolean;
  className?: string;
  label?: string;
  children: ReactNode;
}) {
  if (disabled) {
    return (
      <Button disabled className={className} aria-label={label}>
        {children}
      </Button>
    );
  }
  return (
    <a
      className={`btn ${className ?? ""}`}
      aria-label={label}
      href={download ? downloadConfigUrl(href) : href}
      download={download}
    >
      {children}
    </a>
  );
}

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
  const [showAllPlatforms, setShowAllPlatforms] = useState(isShareDialog);
  const platform = useMemo(detectPlatform, []);
  const auto = webUrl(urls.auto);
  const displayUrl = useMemo(
    () => (revealed ? auto : maskSubscriptionUrl(auto)),
    [auto, revealed],
  );
  const links = clientImportLinks(urls, profileName);
  const rocketQR = qrMode === "rocket" && Boolean(links.rocket);
  const pausedLabel = t("portalUI.servicePaused", "Service paused");
  const availableClients = clients.filter((client) => links[client.key]);
  const recommendedClients = availableClients.filter((client) =>
    client.platforms.includes(platform),
  );
  const visibleClients =
    showAllPlatforms || recommendedClients.length === 0
      ? availableClients
      : recommendedClients;
  const hiddenClientCount = availableClients.length - visibleClients.length;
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
                  <SubscriptionAction href={auto} disabled={disabled} download>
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
                  ? t(
                      "portalUI.qrRocketHint",
                      "Scan with the system camera or Shadowrocket to import the subscription.",
                    )
                  : t(
                      "portalUI.qrClientHint",
                      "Scan with your proxy client to import the subscription.",
                    )}
            </figcaption>
          </figure>
        )}
      </div>
      {availableClients.length > 0 && (
        <section className="portalClientSection">
          <div className="portalClientHeader">
            <div className="portalClientTitle">
              <h3>{t("subscribe")}</h3>
              {!isShareDialog && (
                <Badge className="portalDeviceBadge">
                  <Smartphone size={12} aria-hidden="true" />
                  {t(`portalUI.platform.${platform}`)}
                </Badge>
              )}
            </div>
            {!isShareDialog &&
              recommendedClients.length > 0 &&
              recommendedClients.length < availableClients.length && (
                <Button
                  className="sm ghost"
                  onClick={() => setShowAllPlatforms((v) => !v)}
                >
                  {showAllPlatforms
                    ? t("portalUI.recommendedOnly")
                    : t("portalUI.showAllClients", { n: hiddenClientCount })}
                </Button>
              )}
          </div>
          <div className="portalClientLinks">
            {visibleClients.map((client, idx) => (
              <SubscriptionAction
                key={client.key}
                href={links[client.key]}
                disabled={disabled}
                className={
                  !isShareDialog && idx === 0 && !showAllPlatforms
                    ? "portalRecommendedClient"
                    : undefined
                }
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
                        className="sm"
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
