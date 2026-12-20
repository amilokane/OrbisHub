import {
  CalendarPlus,
  CheckCheck,
  ChevronDown,
  LoaderCircle,
  Plus,
  RotateCcw,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { AccessPolicy, User } from "../../api";
import { ActionMenu } from "../../components/common/ManagementTools";
import { Button, Dialog } from "../../components/ui";
import { PolicyFields, policyDraft } from "./PolicyFields";
import {
  type RenewalTerm,
  hasExternalAccess,
  renewalTerms,
} from "./userOperations";

export type BatchChange =
  | { type: "enable" | "disable" | "reset_traffic" | "delete" }
  | { type: "add_traffic"; deltaBytes: number }
  | { type: "renew"; term: RenewalTerm }
  | { type: "policy"; policy: AccessPolicy };

function BatchPolicyDialog({
  count,
  onApply,
  onClose,
}: {
  count: number;
  onApply: (policy: AccessPolicy) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const [policy, setPolicy] = useState(() => policyDraft());
  const emptyManaged =
    policy.mode === "filtered" &&
    ![policy.node_ids, policy.inbound_ids, policy.tags, policy.protocols].some(
      (values) => values.length > 0,
    );
  const emptyExternal =
    policy.external_mode === "subscriptions" &&
    !policy.external_sub_ids?.length &&
    !policy.external_node_ids.length &&
    !policy.shared_external_ids.length;
  const invalidPolicy =
    (emptyManaged && !hasExternalAccess(policy)) || emptyExternal;
  function apply() {
    onApply(
      policy.mode === "filtered"
        ? policy
        : {
            ...policy,
            node_ids: [],
            inbound_ids: [],
            tags: [],
            protocols: [],
            require_node_id: false,
            require_inbound_id: false,
          },
    );
  }
  return (
    <Dialog title={t("usersUI.batch.policy")} onClose={onClose}>
      <div className="userBatchDialog">
        <p>{t("usersUI.batch.policyHint", { count })}</p>
        <PolicyFields policy={policy} set={setPolicy} />
        <footer>
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button className="primary" onClick={apply} disabled={invalidPolicy}>
            {t("save")}
          </Button>
        </footer>
      </div>
    </Dialog>
  );
}

export function UserBatchBar({
  users,
  hiddenSelectedCount,
  busy,
  onClear,
  onRun,
}: {
  users: User[];
  hiddenSelectedCount: number;
  busy: boolean;
  onClear: () => void;
  onRun: (users: User[], change: BatchChange) => void;
}) {
  const { t } = useTranslation();
  const [dialog, setDialog] = useState<"policy" | "reset_traffic" | "delete">();
  const count = users.length;
  const canRenew = users.some((user) => user.expire_at);
  const canAddTraffic = users.some((user) => user.traffic_limit);

  return (
    <>
      <div className="userBatchBar" aria-busy={busy}>
        <div className="userBatchSelection">
          {busy ? (
            <LoaderCircle
              size={16}
              className="userWorking"
              aria-hidden="true"
            />
          ) : (
            <CheckCheck size={16} aria-hidden="true" />
          )}
          <strong aria-live="polite">
            {t("usersUI.batch.selected", { count })}
          </strong>
          {hiddenSelectedCount > 0 && (
            <small>
              {t("usersUI.batch.hidden", {
                count: hiddenSelectedCount,
                defaultValue: "{{count}} outside this filter",
              })}
            </small>
          )}
          <Button className="sm ghost" disabled={busy} onClick={onClear}>
            {t("usersUI.batch.clear")}
          </Button>
        </div>
        <div className="userBatchActions">
          <Button
            className="sm"
            disabled={busy}
            onClick={() => onRun(users, { type: "enable" })}
          >
            {t("usersUI.batch.enable")}
          </Button>
          <Button
            className="sm"
            disabled={busy}
            onClick={() => onRun(users, { type: "disable" })}
          >
            {t("usersUI.batch.disable")}
          </Button>
          <ActionMenu
            aria-label={t("usersUI.batch.renew")}
            trigger={
              <>
                <CalendarPlus size={14} />
                {t("usersUI.batch.renew")}
                <ChevronDown size={12} />
              </>
            }
            groups={[
              renewalTerms.map((term) => ({
                id: term,
                label: t(`usersUI.form.${term}`),
                disabled: busy || !canRenew,
                onSelect: () => onRun(users, { type: "renew", term }),
              })),
            ]}
          />
          <Button
            className="sm ghost"
            disabled={busy || !canAddTraffic}
            onClick={() =>
              onRun(users, { type: "add_traffic", deltaBytes: 100 * 1024 ** 3 })
            }
          >
            <Plus size={14} />
            {t("usersUI.actions.capacity")}
          </Button>
          <Button
            className="sm ghost"
            disabled={busy}
            onClick={() => setDialog("reset_traffic")}
          >
            <RotateCcw size={14} />
            {t("usersUI.batch.reset")}
          </Button>
          <Button
            className="sm ghost"
            disabled={busy}
            onClick={() => setDialog("policy")}
          >
            <ShieldCheck size={14} />
            {t("usersUI.batch.policy")}
          </Button>
          <Button
            className="sm danger"
            disabled={busy}
            onClick={() => setDialog("delete")}
          >
            <Trash2 size={14} />
            {t("usersUI.batch.delete", "Delete selected users")}
          </Button>
        </div>
      </div>
      {(dialog === "reset_traffic" || dialog === "delete") && (
        <Dialog
          title={
            dialog === "delete"
              ? t("usersUI.batch.delete", "Delete selected users")
              : t("usersUI.batch.reset")
          }
          onClose={() => setDialog(undefined)}
        >
          <div className="userBatchDialog">
            <p>
              {dialog === "delete"
                ? t("usersUI.batch.confirmDelete", {
                    count,
                    defaultValue:
                      "Permanently delete all selected users ({{count}})? This cannot be undone.",
                  })
                : t("usersUI.batch.confirmReset", { count })}
            </p>
            <footer>
              <Button onClick={() => setDialog(undefined)}>
                {t("cancel")}
              </Button>
              <Button
                className="danger"
                disabled={busy}
                onClick={() => {
                  setDialog(undefined);
                  onRun(users, { type: dialog });
                }}
              >
                {t(dialog === "delete" ? "delete" : "reset-traffic")}
              </Button>
            </footer>
          </div>
        </Dialog>
      )}
      {dialog === "policy" && (
        <BatchPolicyDialog
          count={count}
          onClose={() => setDialog(undefined)}
          onApply={(policy) => {
            setDialog(undefined);
            onRun(users, { type: "policy", policy });
          }}
        />
      )}
    </>
  );
}
