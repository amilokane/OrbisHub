import type { Certificate } from "../../api";
import i18n from "../../i18n";
export const providers = ["acme", "self_signed", "manual"] as const;
export function expiry(c: Certificate) {
  const left = c.not_after * 1000 - Date.now();
  const days = Math.ceil(Math.abs(left) / 86400000);
  const date = new Date(c.not_after * 1000).toLocaleDateString(i18n.language);
  switch (c.status) {
    case "missing":
      return { label: i18n.t("certMissing"), tone: "danger" };
    case "invalid":
      return { label: i18n.t("certInvalid"), tone: "danger" };
    case "not_yet_valid":
      return {
        label: c.not_before
          ? i18n.t("certNotYetValidAt", {
              date: new Date(c.not_before * 1000).toLocaleDateString(
                i18n.language,
              ),
            })
          : i18n.t("certNotYetValid"),
        tone: "certWarning",
      };
    case "expired":
      return { label: i18n.t("expiredDays", { days, date }), tone: "danger" };
    case "expiring":
      return {
        label: i18n.t("remainingDays", { days, date }),
        tone: "certWarning",
      };
    case "valid":
      return {
        label: i18n.t("remainingDays", { days, date }),
        tone: days <= 30 ? "certWarning" : "online",
      };
  }
  return {
    label: i18n.t(left <= 0 ? "expiredDays" : "remainingDays", { days, date }),
    tone: left <= 0 ? "danger" : days <= 30 ? "certWarning" : "online",
  };
}
