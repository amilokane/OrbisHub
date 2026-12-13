import {
  ExternalLink,
  MapPin,
  Pencil,
  RotateCcw,
  Terminal,
  Trash2,
} from "lucide-react";
import { useTranslation } from "react-i18next";
import type { Node } from "../../api";
import { ActionMenu } from "../../components/common/ManagementTools";

export type HostAction = "edit" | "reset" | "remove" | "deploy" | "targets";

export function HostActions({
  node,
  onAction,
}: { node: Node; onAction: (action: HostAction, id: number) => void }) {
  const { t } = useTranslation();
  return (
    <div className="compactActions hostActions">
      <ActionMenu
        aria-label={t("hostsUI.more", { name: node.name })}
        groups={[
          [
            {
              id: "details",
              label: t("hostViews.details"),
              icon: <ExternalLink size={14} />,
              to: `/hosts/${node.id}`,
            },
            {
              id: "deploy",
              label: t("deploy"),
              icon: <Terminal size={14} />,
              onSelect: () => onAction("deploy", node.id),
            },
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
            {
              id: "reset",
              label: t("reset"),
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
