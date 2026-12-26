import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { ApiError, type PublicSubInfo, type User, api, client } from "../api";
import { ConfirmDialog } from "../components/common";
import { Badge } from "../components/ui";
export function useWrite(
  resource: string,
  done: () => void,
  invalidate?: () => Promise<unknown>,
) {
  const { t } = useTranslation();
  return useMutation({
    mutationFn: ({
      suffix = "",
      method,
      body,
    }: { suffix?: string; method: string; body?: unknown }) =>
      api(resource + suffix, method, body),
    onError: (error) => {
      if (
        resource === "templates" &&
        error instanceof ApiError &&
        (error.status === 409 || error.code === "stale_revision")
      ) {
        void client.invalidateQueries({ queryKey: [resource] });
        toast.error(t("templateConflict"));
        return;
      }
      toast.error(error.message);
    },
    onSuccess: async (_, vars) => {
      await (invalidate
        ? invalidate()
        : client.invalidateQueries({ queryKey: [resource] }));
      toast.success(t(vars.method === "DELETE" ? "deleted" : "saved"));
      done();
    },
  });
}
export function Confirm({
  action,
  name,
  busy,
  onClose,
  onConfirm,
}: {
  action: "delete" | "reset-traffic" | "reset-token";
  name: string;
  busy: boolean;
  onClose: () => void;
  onConfirm: () => void;
}) {
  const { t } = useTranslation();
  return (
    <ConfirmDialog
      variant="danger"
      title={t(action)}
      message={t("confirmAction", { action: t(action), name })}
      confirmLabel={t(action)}
      busy={busy}
      onConfirm={onConfirm}
      onClose={onClose}
    />
  );
}
export function status(u: User): PublicSubInfo["status"] {
  if (!u.enabled) return "disabled";
  if (u.suspended_until && u.suspended_until > Date.now() / 1000)
    return "suspended";
  if (u.effective_status) return u.effective_status;
  return u.expire_at > 0 && u.expire_at <= Date.now() / 1000
    ? "expired"
    : u.traffic_limit > 0 && u.traffic_used >= u.traffic_limit
      ? "exhausted"
      : "active";
}
export function AccountBadge({ value }: { value: PublicSubInfo["status"] }) {
  const { t } = useTranslation();
  return (
    <Badge className={value === "active" ? "online" : "issue"}>
      <b />
      {t(value)}
    </Badge>
  );
}
