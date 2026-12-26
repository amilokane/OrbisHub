import {
  BellOff,
  Copy,
  FileUp,
  MapPin,
  Pencil,
  Radio,
  RotateCcw,
  Terminal,
  Trash2,
  Wrench,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import type { Node } from "../../api";
import {
  ActionMenu,
  type ActionMenuItem,
} from "../../components/common/ManagementTools";
import { Button } from "../../components/ui";
import { hasConnected } from "../dashboard/health";
import { activeAlertMute } from "./HostMuteModal";

export type HostAction =
  | "edit"
  | "reset"
  | "remove"
  | "deploy"
  | "check"
  | "targets"
  | "maintenance"
  | "mute"
  | "importConfig"
  | "clone";

export function HostActions({
  node,
  onAction,
  detail = false,
}: {
  node: Node;
  onAction: (action: HostAction, id: number) => void;
  detail?: boolean;
}) {
  const { t } = useTranslation();
  const available = node.enabled && !node.pending_action;
  const returning = hasConnected(node);
  const general: ActionMenuItem[] = [];
  if (!detail) {
    general.push(
      {
        id: "edit",
        label: t("edit"),
        icon: <Pencil size={16} />,
        onSelect: () => onAction("edit", node.id),
      },
      {
        id: "targets",
        label: t("latencyUI.configure"),
        icon: <MapPin size={16} />,
        onSelect: () => onAction("targets", node.id),
      },
    );
  }
  general.push({
    id: "maintenance",
    label: t("maintenance.action"),
    icon: <Wrench size={16} />,
    onSelect: () => onAction("maintenance", node.id),
  });
  general.push({
    id: "mute",
    label: t(
      activeAlertMute(node.alert_mute)
        ? "alertMute.manage"
        : "alertMute.action",
    ),
    icon: <BellOff size={16} />,
    onSelect: () => onAction("mute", node.id),
  });
  const configuration: ActionMenuItem[] = [
    {
      id: "importConfig",
      label: t("importConfig.action"),
      icon: <FileUp size={16} />,
      onSelect: () => onAction("importConfig", node.id),
    },
    {
      id: "clone",
      label: t("clone.action"),
      icon: <Copy size={16} />,
      onSelect: () => onAction("clone", node.id),
    },
  ];
  if (available && returning) {
    configuration.push({
      id: "deploy",
      label: t("deployment.redeploy"),
      icon: <Terminal size={16} />,
      onSelect: () => onAction("deploy", node.id),
    });
  }
  return (
    <div
      className={detail ? "detailHeaderActions" : "compactActions hostActions"}
    >
      {available && !node.online && (
        <Button
          className={returning ? "sm" : "sm primary"}
          onClick={() => onAction(returning ? "check" : "deploy", node.id)}
        >
          {returning ? (
            <Radio size={16} aria-hidden="true" />
          ) : (
            <Terminal size={16} aria-hidden="true" />
          )}
          {t(returning ? "deployment.check" : "hostDetail.deploy")}
        </Button>
      )}
      {detail && (
        <Button className="sm" onClick={() => onAction("edit", node.id)}>
          <Pencil size={13} aria-hidden="true" />
          {t("edit")}
        </Button>
      )}
      <ActionMenu
        aria-label={t("hostsUI.more", { name: node.name })}
        groups={[
          general,
          configuration,
          [
            {
              id: "reset",
              label: t("hostDetail.resetToken"),
              icon: <RotateCcw size={16} />,
              disabled: Boolean(node.pending_action),
              onSelect: () => onAction("reset", node.id),
            },
            {
              id: "remove",
              label: t(
                node.pending_action === "delete" ? "forceRemove" : "remove",
              ),
              icon: <Trash2 size={16} />,
              danger: true,
              onSelect: () => onAction("remove", node.id),
            },
          ],
        ]}
      />
    </div>
  );
}
