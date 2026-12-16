import { Box, Check, Copy, TriangleAlert } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { copyText } from "../../clipboard";
import { Badge, Button, Card } from "../ui";
export { ConfirmDialog } from "./ConfirmDialog";
export { SectionCard } from "./SectionCard";
export { UnsavedBar } from "./UnsavedBar";
export function Brand() {
  const { t } = useTranslation();
  return (
    <strong className="brand">
      <svg
        className="brandMark"
        viewBox="0 0 28 28"
        fill="currentColor"
        aria-hidden="true"
        focusable="false"
      >
        <circle
          cx="14"
          cy="14"
          r="8.2"
          stroke="currentColor"
          strokeWidth="1.6"
          fill="none"
          opacity="0.9"
        />
        <ellipse
          cx="14"
          cy="14"
          rx="10.2"
          ry="4.2"
          transform="rotate(-28 14 14)"
          stroke="currentColor"
          strokeWidth="1.4"
          fill="none"
          opacity="0.65"
        />
        <circle cx="20.4" cy="9.4" r="1.7" />
        <circle cx="7.6" cy="18.6" r="1.5" opacity="0.85" />
        <circle className="brandHub" cx="14" cy="14" r="2.7" />
      </svg>
      <span className="brandWordmark">{t("brand")}</span>
    </strong>
  );
}
export function PageHeader({
  title,
  desc,
  children,
}: { title: string; desc: string; children?: ReactNode }) {
  return (
    <header className="pageHead">
      <div>
        <h1>{title}</h1>
        <p>{desc}</p>
      </div>
      {children && <div className="row wrap">{children}</div>}
    </header>
  );
}
export function EmptyState({
  title,
  desc,
  children,
}: { title: string; desc: string; children?: ReactNode }) {
  return (
    <Card className="empty">
      <Box />
      <h2>{title}</h2>
      <p>{desc}</p>
      {children && <div className="row wrap">{children}</div>}
    </Card>
  );
}
export function ErrorState({
  error,
  retry,
}: { error: Error; retry: () => void }) {
  const { t } = useTranslation();
  return (
    <Card className="empty">
      <TriangleAlert />
      <h2>{t("failed")}</h2>
      <p role="alert">{error.message}</p>
      <Button onClick={retry}>{t("retry")}</Button>
    </Card>
  );
}
export function CopyButton({
  value,
  label,
  className,
  "aria-label": ariaLabel,
}: {
  value: string;
  label?: string;
  className?: string;
  "aria-label"?: string;
}) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);
  const timer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  return (
    <Button
      className={className}
      aria-label={ariaLabel}
      onClick={async () => {
        if (await copyText(value)) {
          setCopied(true);
          window.clearTimeout(timer.current);
          timer.current = window.setTimeout(() => setCopied(false), 1500);
          toast.success(t("copied"));
        } else {
          toast.error(t("failed"));
        }
      }}
    >
      {copied ? <Check size={14} /> : <Copy size={14} />}
      {label ?? t("copy")}
    </Button>
  );
}
export function StatusBadge({ online }: { online: boolean | null }) {
  const { t } = useTranslation();
  if (online === null) return <Badge>{t("portalUI.unmonitored")}</Badge>;
  return (
    <Badge className={online ? "online" : ""}>
      <b />
      {t(online ? "online" : "offline")}
    </Badge>
  );
}
export function TrafficBar({
  value,
  max,
  label,
  level = "auto",
  size = "md",
}: {
  value: number;
  max: number;
  label: string;
  level?: "auto" | "normal" | "warning" | "critical";
  size?: "sm" | "md";
}) {
  const limit = Number.isFinite(max) && max > 0 ? max : 0;
  const used = Math.min(limit, Math.max(0, value || 0));
  const ratio = limit ? used / limit : 0;
  const autoLevel =
    ratio >= 0.9 ? "critical" : ratio >= 0.7 ? "warning" : "normal";
  return (
    <div
      className="trafficBar"
      data-level={level === "auto" ? autoLevel : level}
      data-size={size}
      role="progressbar"
      tabIndex={-1}
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={limit || 1}
      aria-valuenow={used}
    >
      <span className="trafficBarFill" style={{ width: `${ratio * 100}%` }} />
    </div>
  );
}
