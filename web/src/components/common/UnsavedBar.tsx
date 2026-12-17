import { Save } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "../ui";
import "./management.css";

export function UnsavedBar({
  dirty,
  busy = false,
  onDiscard,
  onSave,
  saveLabel,
  submitType = "submit",
}: {
  dirty: boolean;
  busy?: boolean;
  onDiscard: () => void;
  onSave?: () => void;
  saveLabel?: string;
  submitType?: "submit" | "button";
}) {
  const { t } = useTranslation();
  if (!dirty) return null;
  return (
    <output className="unsavedBar">
      <span className="unsavedBarText">
        <span className="unsavedDot" aria-hidden="true" />
        {t("hostDetail.routing.unsaved")}
      </span>
      <div className="unsavedBarActions">
        <Button className="ghost sm" disabled={busy} onClick={onDiscard}>
          {t("hostDetail.routing.discard")}
        </Button>
        <Button
          type={submitType}
          className="primary sm"
          disabled={busy}
          onClick={submitType === "button" ? onSave : undefined}
        >
          <Save size={14} aria-hidden="true" />
          {busy ? t("loading") : (saveLabel ?? t("save"))}
        </Button>
      </div>
    </output>
  );
}
