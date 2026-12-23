import {
  CalendarPlus,
  ChartNoAxesCombined,
  Check,
  CheckCircle2,
  Copy,
  DatabaseZap,
  ExternalLink,
  KeyRound,
  Pencil,
  Power,
  QrCode,
  RotateCcw,
  ScrollText,
  Trash2,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import type { Settings, User } from "../../api";
import { copyText } from "../../clipboard";
import { ActionMenu } from "../../components/common/ManagementTools";
import { Button } from "../../components/ui";
import {
  localSubscriptionPath,
  userSubscriptionURL,
} from "../subscriptionLinks";
import type { QuickChange } from "./userOperations";

export type UserConfirmAction =
  | "reset-traffic"
  | "reset-token"
  | "reset-credentials"
  | "delete";
export type UserActionsProps = {
  user: User;
  settings: Settings | undefined;
  busy: boolean;
  onEdit: (user: User) => void;
  onAudit: (user: User) => void;
  onLogs: (user: User) => void;
  onShare: (user: User) => void;
  onTraffic: (user: User) => void;
  onQuickChange: (user: User, change: QuickChange) => void;
  onRenewNodeQuotas?: (user: User, nodeId?: number) => void;
  onToggle: (user: User) => void;
  onConfirm: (user: User, action: UserConfirmAction) => void;
};

function CopySubscription({ url }: { url?: string }) {
  const { t } = useTranslation();
  const [copiedUrl, setCopiedUrl] = useState("");
  const timeout = useRef<number | undefined>(undefined);
  useEffect(() => () => window.clearTimeout(timeout.current), []);
  const copied = Boolean(url && url === copiedUrl);
  const Icon = copied ? Check : Copy;

  async function copy() {
    if (!url) return;
    try {
      if (!(await copyText(url))) {
        toast.error(t("failed"));
        return;
      }
      setCopiedUrl(url);
      window.clearTimeout(timeout.current);
      timeout.current = window.setTimeout(() => setCopiedUrl(""), 1800);
      toast.success(t("copied"));
    } catch {
      toast.error(t("failed"));
    }
  }

  return (
    <Button
      className="sm subtle"
      title={t("copySub")}
      disabled={!url}
      onClick={copy}
    >
      <Icon size={14} aria-hidden="true" />
      {t("usersUI.actions.copy")}
    </Button>
  );
}

export function UserActions({
  placement,
  user,
  settings,
  busy,
  onEdit,
  onLogs,
  onShare,
  onTraffic,
  onQuickChange,
  onRenewNodeQuotas,
  onToggle,
  onConfirm,
}: UserActionsProps & { placement: "table" | "cardMenu" | "cardFooter" }) {
  const { t } = useTranslation();
  const path = settings && localSubscriptionPath(settings, user);
  const portalLabel = t("usersUI.actions.portal");
  const nodeQuotas = user.node_quotas ?? [];
  const chooseTarget =
    nodeQuotas.length > 0 ||
    (user.memberships?.length ?? 0) + (user.personal_access_disabled ? 0 : 1) >
      1;
  const quickItems = [
    ...(nodeQuotas.length > 0 && onRenewNodeQuotas
      ? [
          {
            id: "renew-node-quotas",
            label:
              nodeQuotas.length > 1
                ? t("nodeQuotas.renewHostsAction", { count: nodeQuotas.length })
                : t("nodeQuotas.renewHostAction"),
            icon: <CalendarPlus size={15} />,
            disabled: busy,
            onSelect: () => onRenewNodeQuotas(user),
          },
        ]
      : user.expire_at
        ? [
            {
              id: "plus30",
              label: t("usersUI.actions.renew", {
                term: t("usersUI.form.plus30"),
              }),
              icon: <CalendarPlus size={15} />,
              disabled: busy,
              onSelect: () =>
                chooseTarget ? onEdit(user) : onQuickChange(user, "plus30"),
            },
          ]
        : []),
    ...(user.traffic_limit
      ? [
          {
            id: "capacity",
            label: t("usersUI.actions.capacity"),
            icon: <DatabaseZap size={15} />,
            disabled: busy,
            onSelect: () =>
              chooseTarget ? onEdit(user) : onQuickChange(user, "capacity"),
          },
        ]
      : []),
  ];
  const menu = placement !== "cardFooter" && (
    <ActionMenu
      aria-label={t("usersUI.actions.moreNamed", { name: user.username })}
      groups={[
        [
          {
            id: "portal",
            label: portalLabel,
            icon: <ExternalLink size={15} />,
            disabled: !path,
            onSelect: () => {
              if (path) window.open(path, "_blank", "noopener,noreferrer");
            },
          },
          {
            id: "traffic",
            label: t("usersUI.actions.traffic"),
            icon: <ChartNoAxesCombined size={15} />,
            onSelect: () => onTraffic(user),
          },
          {
            id: "logs",
            label: t("usersUI.actions.logs"),
            icon: <ScrollText size={15} />,
            onSelect: () => onLogs(user),
          },
        ],
        ...(quickItems.length > 0 ? [quickItems] : []),
        [
          {
            id: "toggle",
            label: t(
              user.enabled
                ? "usersUI.actions.disable"
                : "usersUI.actions.enable",
            ),
            icon: user.enabled ? (
              <Power size={15} />
            ) : (
              <CheckCircle2 size={15} />
            ),
            disabled: busy,
            onSelect: () => onToggle(user),
          },
          {
            id: "reset-traffic",
            label: t("reset-traffic"),
            icon: <RotateCcw size={15} />,
            disabled: busy,
            onSelect: () =>
              chooseTarget ? onEdit(user) : onConfirm(user, "reset-traffic"),
          },
          {
            id: "reset-token",
            label: t("usersUI.actions.resetToken"),
            icon: <KeyRound size={15} />,
            disabled: busy,
            onSelect: () => onConfirm(user, "reset-token"),
          },
          {
            id: "delete",
            label: t("usersUI.actions.delete"),
            icon: <Trash2 size={15} />,
            danger: true,
            disabled: busy,
            onSelect: () => onConfirm(user, "delete"),
          },
        ],
      ]}
    />
  );
  if (placement === "cardMenu") return menu;

  const url = settings && userSubscriptionURL(settings, user);
  const footer = placement === "cardFooter";
  const editLabel = t("usersUI.actions.editNamed", { name: user.username });
  const trafficLabel = t("usersUI.actions.trafficNamed", {
    name: user.username,
  });
  return (
    <div className={footer ? "userCardFooterActions" : "userTableActions"}>
      {footer && (
        <Button
          className="iconBtn ghost"
          title={trafficLabel}
          aria-label={trafficLabel}
          onClick={() => onTraffic(user)}
        >
          <ChartNoAxesCombined size={15} aria-hidden="true" />
        </Button>
      )}
      <CopySubscription url={url} />
      <Button
        className="iconBtn ghost"
        title={t("usersUI.actions.share")}
        aria-label={t("usersUI.actions.shareNamed", { name: user.username })}
        onClick={() => onShare(user)}
      >
        <QrCode size={15} aria-hidden="true" />
      </Button>
      {footer &&
        (path ? (
          <a
            className="btn iconBtn ghost"
            href={path}
            target="_blank"
            rel="noopener noreferrer"
            aria-label={portalLabel}
            title={portalLabel}
          >
            <ExternalLink size={14} aria-hidden="true" />
          </a>
        ) : (
          <Button className="iconBtn ghost" aria-label={portalLabel} disabled>
            <ExternalLink size={14} aria-hidden="true" />
          </Button>
        ))}
      <Button
        className={footer ? "sm ghost" : "iconBtn ghost"}
        title={editLabel}
        aria-label={editLabel}
        disabled={busy}
        onClick={() => onEdit(user)}
      >
        <Pencil size={14} aria-hidden="true" />
        {footer && t("usersUI.actions.edit")}
      </Button>
      {menu}
    </div>
  );
}
