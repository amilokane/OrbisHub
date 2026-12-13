import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { Node } from "../../api";
import { ConfirmDialog } from "../../components/common";
import { Label, Switch } from "../../components/ui";

export function HostRemoveDialog({
  node,
  busy,
  onClose,
  onConfirm,
}: {
  node: Node;
  busy?: boolean;
  onClose: () => void;
  onConfirm: (force: boolean) => void;
}) {
  const { t } = useTranslation();
  const isPendingDelete = node.pending_action === "delete";
  const hasConnected = node.online || Boolean(node.last_seen_at);
  const [force, setForce] = useState(isPendingDelete);

  const effectiveForce = isPendingDelete || force;
  const message = isPendingDelete
    ? t("forceRemovePendingDesc")
    : !node.online && hasConnected
      ? t("removeOfflineDesc")
      : t("removeDesc");

  return (
    <ConfirmDialog
      variant="danger"
      title={t(effectiveForce ? "forceRemove" : "remove")}
      confirmLabel={t(effectiveForce ? "forceRemove" : "remove")}
      message={message}
      busy={busy}
      onClose={onClose}
      onConfirm={() => onConfirm(effectiveForce)}
    >
      <div className="stack">
        <strong>{node.name}</strong>
        {node.host && <code>{node.host}</code>}
        {!isPendingDelete && hasConnected && (
          <>
            <Label className="row spread">
              <span>{t("forceRemoveSwitch")}</span>
              <Switch
                checked={force}
                disabled={busy}
                onChange={(e) => setForce(e.target.checked)}
              />
            </Label>
            <small className="muted">{t("forceRemoveHint")}</small>
          </>
        )}
      </div>
    </ConfirmDialog>
  );
}
