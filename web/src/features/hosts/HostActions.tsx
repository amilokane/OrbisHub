import {
  Copy,
  ExternalLink,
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

export type HostAction =
  | "edit"
  | "reset"
  | "remove"
  | "deploy"
  | "check"
  | "targets"
  | "maintenance"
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
  const actions: ActionMenuItem[] = [];
  if (available && returning) {
    actions.push({
      id: "deploy",
      label: t("deployment.redeploy"),
      icon: <Terminal size={14} />,
      onSelect: () => onAction("deploy", node.id),
    });
  }
  if (!detail) {
    actions.unshift({
      id: "details",
      label: t("hostViews.details"),
      icon: <ExternalLink size={14} />,
      to: `/hosts/${node.id}`,
    });
    actions.push(
      {
        id: "targets",
        label: t("latencyUI.configure"),
        icon: <MapPin size={14} />,
        onSelect: () => onAction("targets", node.id),
      },
      {
        id: "edit",
        label: t("edit"),
        icon: <Pencil size={14} />,
        onSelect: () => onAction("edit", node.id),
      },
    );
  }
  actions.push(
    {
      id: "maintenance",
      label: t("maintenance.action"),
      icon: <Wrench size={14} />,
      onSelect: () => onAction("maintenance", node.id),
    },
    {
      id: "importConfig",
      label: t("importConfig.action"),
      icon: <FileUp size={14} />,
      onSelect: () => onAction("importConfig", node.id),
    },
    {
      id: "clone",
      label: t("clone.action"),
      icon: <Copy size={14} />,
      onSelect: () => onAction("clone", node.id),
    },
  );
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
            <Radio size={14} aria-hidden="true" />
          ) : (
            <Terminal size={14} aria-hidden="true" />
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
          [
            ...actions,
            {
              id: "reset",
              label: t(detail ? "hostDetail.resetToken" : "reset"),
              icon: <RotateCcw size={14} />,
              disabled: Boolean(node.pending_action),
              onSelect: () => onAction("reset", node.id),
            },
          ],
          [
            {
              id: "remove",
              label: t(
                node.pending_action === "delete" ? "forceRemove" : "remove",
              ),
              icon: <Trash2 size={14} />,
              danger: true,
              onSelect: () => onAction("remove", node.id),
            },
          ],
        ]}
      />
    </div>
  );
}
