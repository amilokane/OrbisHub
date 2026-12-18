import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type ExternalSubscription,
  type ExternalSubscriptionSyncResult,
  api,
} from "../../api";
import { Button, Dialog, Input, Label, Select } from "../../components/ui";
import { invalidateExternalNodes, splitTags } from "./model";

const intervalPresets = [0, 60, 360, 720, 1440] as const;

function guessNameFromUrl(raw: string): string {
  try {
    const u = new URL(raw.trim());
    return u.hostname || "";
  } catch {
    return "";
  }
}

export function ExternalSubscriptionModal({
  item,
  onClose,
}: {
  item?: ExternalSubscription;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const isEdit = Boolean(item);
  const [name, setName] = useState(item?.name ?? "");
  const [url, setUrl] = useState(item?.url ?? "");
  const [userAgent, setUserAgent] = useState(item?.user_agent ?? "");
  const [interval, setInterval] = useState(item?.sync_interval_minutes ?? 360);
  const [tags, setTags] = useState(item?.tags?.join(", ") ?? "");
  const [filterInfo, setFilterInfo] = useState(item?.filter_info ?? true);
  const [forceInsecure, setForceInsecure] = useState(
    item?.force_insecure ?? false,
  );
  const [enabled, setEnabled] = useState(item?.enabled ?? true);

  const [syncOverride, setSyncOverride] = useState<boolean>();
  const syncNow =
    syncOverride ??
    Boolean(
      item &&
        (url.trim() !== item.url ||
          filterInfo !== item.filter_info ||
          forceInsecure !== item.force_insecure ||
          JSON.stringify(splitTags(tags)) !== JSON.stringify(item.tags ?? []) ||
          userAgent !== item.user_agent),
    );
  const save = useMutation<
    ExternalSubscription | ExternalSubscriptionSyncResult
  >({
    mutationFn: () => {
      const payload = {
        name: name.trim(),
        url: url.trim(),
        user_agent: userAgent,
        tags: splitTags(tags),
        filter_info: filterInfo,
        force_insecure: forceInsecure,
        enabled,
        sync_interval_minutes: interval,
      };
      if (item) {
        return api<ExternalSubscription>(
          `external-subscriptions/${item.id}`,
          "PUT",
          { ...payload, sync_now: syncNow },
        );
      }
      return api<ExternalSubscriptionSyncResult>(
        "external-subscriptions",
        "POST",
        { ...payload, sync_now: true },
      );
    },
    onSuccess: async (res) => {
      await invalidateExternalNodes();
      if (isEdit && syncNow && "last_error" in res && res.last_error) {
        toast.warning(
          t("externalNodes.subSavedSyncError", { reason: res.last_error }),
        );
      } else if (!("synced" in res)) {
        toast.success(t("externalNodes.subSaved"));
      } else if (res.sync_error || res.subscription.last_error) {
        toast.warning(
          t("externalNodes.subSavedSyncError", {
            reason: res.sync_error || res.subscription.last_error,
          }),
        );
      } else {
        toast.success(t("externalNodes.subSynced", { n: res.synced }));
      }
      onClose();
    },
  });

  const intervalOptions: number[] = [...intervalPresets];
  if (!intervalOptions.includes(interval)) {
    intervalOptions.push(interval);
    intervalOptions.sort((a, b) => a - b);
  }

  const canSubmit =
    !save.isPending && name.trim().length > 0 && url.trim().length > 0;

  return (
    <Dialog
      title={t(isEdit ? "externalNodes.editSub" : "externalNodes.addSub")}
      onClose={onClose}
    >
      <form
        className="externalForm"
        onSubmit={(e) => {
          e.preventDefault();
          save.mutate();
        }}
      >
        <Label>
          {t("externalNodes.subName")}
          <Input
            required
            placeholder={t("externalNodes.subNamePlaceholder")}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
        </Label>
        <Label>
          {t("externalNodes.subscriptionUrl")}
          <Input
            type="url"
            required
            className="font-mono"
            spellCheck={false}
            autoCapitalize="none"
            placeholder={t("externalNodes.subscriptionUrlPlaceholder")}
            value={url}
            onChange={(e) => {
              const next = e.target.value;
              setUrl(next);
              if (!name.trim()) {
                const guessed = guessNameFromUrl(next);
                if (guessed) setName(guessed);
              }
            }}
          />
        </Label>
        <div className="formGrid">
          <Label>
            {t("externalNodes.subscriptionUA")}
            <Select
              value={userAgent}
              onChange={(e) => setUserAgent(e.target.value)}
            >
              <option value="">{t("externalNodes.uaAuto")}</option>
              <option value="clash-verge/v2.0.0">Clash / Mihomo</option>
              <option value="v2rayN/6.60">v2rayN (Base64 / URI)</option>
            </Select>
          </Label>
          <Label>
            {t("externalNodes.syncInterval")}
            <Select
              value={String(interval)}
              onChange={(e) => setInterval(Number(e.target.value))}
            >
              {intervalOptions.map((mins) => (
                <option key={mins} value={String(mins)}>
                  {mins === 0
                    ? t("externalNodes.intervalManual")
                    : mins % 60 === 0
                      ? t("externalNodes.intervalHours", { h: mins / 60 })
                      : t("externalNodes.intervalMinutes", { m: mins })}
                </option>
              ))}
            </Select>
          </Label>
        </div>
        <Label>
          {t("tags")}
          <Input value={tags} onChange={(e) => setTags(e.target.value)} />
        </Label>
        <label className="externalSelectToggle">
          <input
            type="checkbox"
            className="externalCheckbox"
            checked={filterInfo}
            onChange={(e) => setFilterInfo(e.target.checked)}
          />
          <span>{t("externalNodes.filterInfo")}</span>
        </label>
        <label className="externalSelectToggle">
          <input
            type="checkbox"
            className="externalCheckbox"
            checked={forceInsecure}
            onChange={(e) => setForceInsecure(e.target.checked)}
          />
          <span>{t("externalNodes.forceInsecure")}</span>
        </label>
        <label className="externalSelectToggle">
          <input
            type="checkbox"
            className="externalCheckbox"
            checked={enabled}
            onChange={(e) => setEnabled(e.target.checked)}
          />
          <span>{t("externalNodes.subEnabled")}</span>
        </label>
        {isEdit && (
          <label className="externalSelectToggle">
            <input
              type="checkbox"
              className="externalCheckbox"
              checked={syncNow}
              onChange={(e) => setSyncOverride(e.target.checked)}
            />
            {t("externalNodes.syncAfterSave")}
          </label>
        )}
        {save.error && <p role="alert">{save.error.message}</p>}
        <div className="externalFooter">
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button className="primary" type="submit" disabled={!canSubmit}>
            {save.isPending
              ? t("loading")
              : t(isEdit ? "save" : "externalNodes.createAndSync")}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
