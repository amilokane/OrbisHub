import { ShieldCheck } from "lucide-react";
import { useTranslation } from "react-i18next";
import type { Node } from "../../api";
import { Badge } from "../../components/ui";
import "./access.css";

export function HostRoleBadges({
  node,
  compact = false,
  roleOnly = false,
}: {
  node: Pick<Node, "node_role" | "access_mode" | "routing" | "monitor_only">;
  compact?: boolean;
  roleOnly?: boolean;
}) {
  const { t } = useTranslation();
  const role = node.node_role;
  const mode = node.access_mode;
  const strict = node.routing?.relay_whitelist_only;
  const restricted = strict || node.routing?.block_cn_inbound;
  return (
    <>
      {node.monitor_only && (
        <Badge className="hostAccessBadge">
          {t("hostAccess.monitorOnlyBadge")}
        </Badge>
      )}
      {(role === "relay" || role === "residential") && (
        <Badge className={`hostAccessBadge hostRole-${role}`}>
          {t(
            role === "relay"
              ? "hostAccess.relayBadge"
              : "hostAccess.residentialBadge",
          )}
        </Badge>
      )}
      {!compact &&
        !roleOnly &&
        (mode === "byo_relay" || mode === "managed_relay_only") && (
          <Badge
            className="hostAccessBadge"
            title={t(`hostAccess.hints.${mode}`)}
          >
            {t(`hostAccess.modes.${mode}`)}
          </Badge>
        )}
      {!roleOnly && restricted && (
        <Badge
          className="hostAccessBadge hostAccessRestricted"
          title={t(
            strict
              ? "routingCard.relay_whitelist_only"
              : "routingCard.block_cn_inbound",
          )}
        >
          <ShieldCheck size={11} aria-hidden="true" />
          {t(
            compact
              ? "hostAccess.restrictedBadge"
              : strict
                ? "hostAccess.whitelistBadge"
                : "hostAccess.blockCnBadge",
          )}
        </Badge>
      )}
    </>
  );
}
