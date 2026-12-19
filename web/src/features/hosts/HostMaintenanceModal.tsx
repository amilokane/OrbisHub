import { useMutation } from "@tanstack/react-query";
import { Wrench } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type MaintenanceImpactPreview,
  type MaintenanceWindow,
  type Node,
  api,
  client,
  useResource,
} from "../../api";
import { ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Dialog,
  Input,
  Label,
  Skeleton,
  Switch,
} from "../../components/ui";

function toLocalDateTimeInput(unixSec: number) {
  const d = new Date(unixSec * 1000);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export function HostMaintenanceModal({
  node,
  onClose,
}: {
  node: Node;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const preview = useResource<MaintenanceImpactPreview>(
    `nodes/${node.id}/maintenance/preview`,
    { staleTime: 0 },
  );
  const current = useResource<MaintenanceWindow | null>(
    `nodes/${node.id}/maintenance`,
    { staleTime: 0 },
  );
  const active =
    current.data && current.data.status !== "ended" ? current.data : null;

  const nowSec = Math.floor(Date.now() / 1000);
  const [reason, setReason] = useState(active?.reason ?? "");
  const [startsAt, setStartsAt] = useState(() =>
    toLocalDateTimeInput(active?.starts_at ?? nowSec),
  );
  const [endsAt, setEndsAt] = useState(() =>
    toLocalDateTimeInput(active?.ends_at ?? nowSec + 3600),
  );
  const [pauseAlerts, setPauseAlerts] = useState(active?.pause_alerts ?? true);
  const [pauseProbes, setPauseProbes] = useState(active?.pause_probes ?? false);
  const [excludeFromSub, setExcludeFromSub] = useState(
    active?.exclude_from_sub ?? false,
  );

  const mutation = useMutation({
    mutationFn: async (endNow: boolean) => {
      if (endNow) {
        return api(`nodes/${node.id}/maintenance`, "PUT", { action: "end" });
      }
      const startSec = Math.floor(new Date(startsAt).getTime() / 1000);
      const endSec = Math.floor(new Date(endsAt).getTime() / 1000);
      if (
        !Number.isFinite(startSec) ||
        !Number.isFinite(endSec) ||
        endSec <= startSec
      ) {
        throw new Error(t("maintenance.invalidRange"));
      }
      return api<MaintenanceWindow>(`nodes/${node.id}/maintenance`, "PUT", {
        reason: reason.trim(),
        starts_at: startSec,
        ends_at: endSec,
        pause_alerts: pauseAlerts,
        pause_probes: pauseProbes,
        exclude_from_sub: excludeFromSub,
      });
    },
    onSuccess: (_, endNow) => {
      void client.invalidateQueries({ queryKey: ["nodes"] });
      void client.invalidateQueries({ queryKey: [`nodes/${node.id}`] });
      void client.invalidateQueries({
        queryKey: [`nodes/${node.id}/maintenance`],
      });
      toast.success(t(endNow ? "maintenance.ended" : "maintenance.saved"));
      onClose();
    },
    onError: (err) => toast.error(err.message),
  });

  return (
    <Dialog
      title={t("maintenance.title", { name: node.name })}
      onClose={onClose}
    >
      {preview.error ? (
        <ErrorState error={preview.error} retry={preview.refetch} />
      ) : preview.isLoading || current.isLoading ? (
        <Skeleton />
      ) : (
        <form
          className="stack"
          onSubmit={(e) => {
            e.preventDefault();
            mutation.mutate(false);
          }}
        >
          <div className="panelMuted stack">
            <div className="row spread">
              <strong>
                <Wrench size={14} aria-hidden="true" />{" "}
                {t("maintenance.impactTitle")}
              </strong>
              {active && (
                <Badge className="warning">
                  {t(`maintenance.status.${active.status}`, {
                    defaultValue: active.status,
                  })}
                </Badge>
              )}
            </div>
            <p className="muted">
              {t("maintenance.impactSummary", {
                users: preview.data?.affected_user_count ?? 0,
                groups: preview.data?.affected_groups?.length
                  ? preview.data.affected_groups.join(", ")
                  : "-",
              })}
            </p>
          </div>
          <Label>
            {t("maintenance.reason")}
            <Input
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder={t("maintenance.reasonPlaceholder")}
            />
          </Label>
          <div className="grid2">
            <Label>
              {t("maintenance.startsAt")}
              <Input
                type="datetime-local"
                value={startsAt}
                onChange={(e) => setStartsAt(e.target.value)}
                required
              />
            </Label>
            <Label>
              {t("maintenance.endsAt")}
              <Input
                type="datetime-local"
                value={endsAt}
                onChange={(e) => setEndsAt(e.target.value)}
                required
              />
            </Label>
          </div>
          <Label className="row spread">
            <span>{t("maintenance.pauseAlerts")}</span>
            <Switch
              checked={pauseAlerts}
              onChange={(e) => setPauseAlerts(e.target.checked)}
            />
          </Label>
          <Label className="row spread">
            <span>{t("maintenance.pauseProbes")}</span>
            <Switch
              checked={pauseProbes}
              onChange={(e) => setPauseProbes(e.target.checked)}
            />
          </Label>
          <Label className="row spread">
            <span>{t("maintenance.excludeFromSub")}</span>
            <Switch
              checked={excludeFromSub}
              onChange={(e) => setExcludeFromSub(e.target.checked)}
            />
          </Label>
          <div className="row spread">
            <div>
              {active && (
                <Button
                  type="button"
                  className="danger"
                  disabled={mutation.isPending}
                  onClick={() => mutation.mutate(true)}
                >
                  {t("maintenance.endNow")}
                </Button>
              )}
            </div>
            <div className="row">
              <Button type="button" onClick={onClose}>
                {t("cancel")}
              </Button>
              <Button
                type="submit"
                className="primary"
                disabled={mutation.isPending}
              >
                {t("maintenance.save")}
              </Button>
            </div>
          </div>
        </form>
      )}
    </Dialog>
  );
}
