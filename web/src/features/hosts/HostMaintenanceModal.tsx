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
  const date = new Date(unixSec * 1000);
  return new Date(date.getTime() - date.getTimezoneOffset() * 60000)
    .toISOString()
    .slice(0, 19);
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
  const current = useResource<{
    active: MaintenanceWindow | null;
    history: MaintenanceWindow[];
  }>(`nodes/${node.id}/maintenance`, { staleTime: 0 });
  const active =
    current.data?.active && current.data.active.status !== "ended"
      ? current.data.active
      : null;

  return (
    <Dialog
      title={t("maintenance.title", { name: node.name })}
      onClose={onClose}
    >
      {current.error ? (
        <ErrorState error={current.error} retry={current.refetch} />
      ) : preview.error ? (
        <ErrorState error={preview.error} retry={preview.refetch} />
      ) : !current.data || !preview.data ? (
        <Skeleton />
      ) : (
        <MaintenanceForm
          key={active ? `${active.id}:${active.updated_at}` : "none"}
          nodeId={node.id}
          active={active}
          impact={preview.data}
          onClose={onClose}
        />
      )}
    </Dialog>
  );
}

function MaintenanceForm({
  nodeId,
  active,
  impact,
  onClose,
}: {
  nodeId: number;
  active: MaintenanceWindow | null;
  impact: MaintenanceImpactPreview;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const nowSec = Math.floor(Date.now() / 1000);
  const [reason, setReason] = useState(active?.reason ?? "");
  const [startsAt, setStartsAt] = useState(() =>
    toLocalDateTimeInput(active?.starts_at ?? nowSec),
  );
  const [endsAt, setEndsAt] = useState(() =>
    active?.ends_at === 0
      ? ""
      : toLocalDateTimeInput(active?.ends_at ?? nowSec + 3600),
  );
  const [pauseAlerts, setPauseAlerts] = useState(active?.pause_alerts ?? true);
  const [pauseProbes, setPauseProbes] = useState(active?.pause_probes ?? false);
  const [excludeFromSub, setExcludeFromSub] = useState(
    active?.exclude_from_sub ?? false,
  );

  const mutation = useMutation({
    mutationFn: async (endNow: boolean) => {
      if (endNow) {
        return api(`nodes/${nodeId}/maintenance`, "PUT", { action: "end" });
      }
      const startSec = Math.floor(new Date(startsAt).getTime() / 1000);
      const endSec = endsAt ? Math.floor(new Date(endsAt).getTime() / 1000) : 0;
      if (
        !Number.isFinite(startSec) ||
        !Number.isFinite(endSec) ||
        (endsAt !== "" && endSec <= startSec)
      ) {
        throw new Error(t("maintenance.invalidRange"));
      }
      return api<MaintenanceWindow>(`nodes/${nodeId}/maintenance`, "PUT", {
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
      void client.invalidateQueries({ queryKey: [`nodes/${nodeId}`] });
      void client.invalidateQueries({
        queryKey: [`nodes/${nodeId}/maintenance`],
      });
      toast.success(t(endNow ? "maintenance.ended" : "maintenance.saved"));
      onClose();
    },
    onError: (err) => toast.error(err.message),
  });

  return (
    <form
      className="stack"
      onSubmit={(event) => {
        event.preventDefault();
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
            users: impact.affected_user_count,
            groups: impact.affected_groups?.join(", ") || "-",
          })}
        </p>
      </div>
      <Label>
        {t("maintenance.reason")}
        <Input
          value={reason}
          onChange={(event) => setReason(event.target.value)}
          placeholder={t("maintenance.reasonPlaceholder")}
        />
      </Label>
      <div className="grid2">
        <Label>
          {t("maintenance.startsAt")}
          <Input
            type="datetime-local"
            step={1}
            value={startsAt}
            onChange={(event) => setStartsAt(event.target.value)}
            required
          />
        </Label>
        <Label>
          {t("maintenance.endsAt")}
          <Input
            type="datetime-local"
            step={1}
            value={endsAt}
            onChange={(event) => setEndsAt(event.target.value)}
          />
          {!endsAt && <span className="muted">{t("never")}</span>}
        </Label>
      </div>
      <Label className="row spread">
        <span>{t("maintenance.pauseAlerts")}</span>
        <Switch
          checked={pauseAlerts}
          onChange={(event) => setPauseAlerts(event.target.checked)}
        />
      </Label>
      <Label className="row spread">
        <span>{t("maintenance.pauseProbes")}</span>
        <Switch
          checked={pauseProbes}
          onChange={(event) => setPauseProbes(event.target.checked)}
        />
      </Label>
      <Label className="row spread">
        <span>{t("maintenance.excludeFromSub")}</span>
        <Switch
          checked={excludeFromSub}
          onChange={(event) => setExcludeFromSub(event.target.checked)}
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
  );
}
