import { useMutation } from "@tanstack/react-query";
import { Bell, BellOff } from "lucide-react";
import { useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type AlertMuteMode,
  type Node,
  type NodeAlertMute,
  api,
  client,
} from "../../api";
import { Button, Dialog, Input, Label, Select } from "../../components/ui";
import { updateNodeCaches } from "../latency/latencyModel";

export function activeAlertMute(mute: Node["alert_mute"]) {
  return (mute?.mode === "noise" || mute?.mode === "all") &&
    (!mute.until || mute.until * 1000 > Date.now())
    ? mute
    : null;
}

function useMuteSummary(mute: NodeAlertMute | null) {
  const { t, i18n } = useTranslation();
  if (!mute) return "";
  const tier = t(mute.mode === "noise" ? "alertMute.noise" : "alertMute.all");
  const duration = mute.until
    ? t("alertMute.until", {
        date: new Date(mute.until * 1000).toLocaleString(i18n.language),
      })
    : t("alertMute.permanent");
  return `${tier} · ${duration}`;
}

export function HostMuteBadge({
  node,
  onClick,
}: { node: Node; onClick: () => void }) {
  const { t } = useTranslation();
  const mute = activeAlertMute(node.alert_mute);
  const summary = useMuteSummary(mute);
  if (!mute) return null;
  return (
    <button
      type="button"
      className="badge info hostMuteBadge"
      title={summary}
      aria-label={`${t("alertMute.title", { name: node.name })} · ${summary}`}
      onClick={onClick}
    >
      <BellOff size={12} aria-hidden="true" />
      <span>
        {t(
          mute.mode === "noise" ? "alertMute.noiseBadge" : "alertMute.allBadge",
        )}
      </span>
    </button>
  );
}

interface MuteDraft {
  mode: AlertMuteMode;
  duration: string;
  custom: string;
}

function muteDraft(mute: NodeAlertMute | null): MuteDraft {
  const date = new Date((mute?.until ?? 0) * 1000);
  return {
    mode: mute?.mode ?? "",
    duration: mute?.until ? "custom" : "0",
    custom:
      mute?.until && Number.isFinite(date.getTime())
        ? new Date(date.getTime() - date.getTimezoneOffset() * 60000)
            .toISOString()
            .slice(0, 19)
        : "",
  };
}

export function useHostMute(node?: Node) {
  const { t } = useTranslation();
  const [initial] = useState(() =>
    muteDraft(activeAlertMute(node?.alert_mute)),
  );
  const [draft, setDraft] = useState(initial);
  const presetUntil = useRef<number | null>(null);
  const dirty =
    draft.mode !== initial.mode ||
    (!!draft.mode &&
      (draft.duration !== initial.duration ||
        (draft.duration === "custom" && draft.custom !== initial.custom)));

  function change(next: MuteDraft) {
    presetUntil.current = null;
    setDraft(next);
  }

  function payload(): NodeAlertMute | null {
    const { mode, duration, custom } = draft;
    if (!mode) return null;
    if (duration === "0") return { mode, until: 0 };
    const now = Math.floor(Date.now() / 1000);
    let until: number;
    if (duration === "custom") {
      until = Math.floor(new Date(custom).getTime() / 1000);
    } else {
      presetUntil.current ??= now + Number(duration);
      until = presetUntil.current;
    }
    if (!Number.isFinite(until) || until <= now) {
      throw new Error(t("alertMute.invalidTime"));
    }
    return { mode, until };
  }

  return { draft, change, dirty, payload, reset: () => change(initial) };
}

export function HostMuteFields({
  mute: { draft, change },
}: { mute: ReturnType<typeof useHostMute> }) {
  const { t } = useTranslation();
  return (
    <div className="hostMuteFields">
      <div className={draft.mode ? "grid2" : undefined}>
        <Label>
          {t("alertMute.mode")}
          <Select
            value={draft.mode}
            onChange={(event) =>
              change({ ...draft, mode: event.target.value as AlertMuteMode })
            }
          >
            <option value="">{t("alertMute.normal")}</option>
            <option value="noise">{t("alertMute.noise")}</option>
            <option value="all">{t("alertMute.all")}</option>
          </Select>
        </Label>
        {draft.mode && (
          <Label>
            {t("alertMute.duration")}
            <Select
              value={draft.duration}
              onChange={(event) =>
                change({ ...draft, duration: event.target.value })
              }
            >
              <option value="0">{t("alertMute.permanent")}</option>
              <option value="3600">{t("alertMute.oneHour")}</option>
              <option value="21600">{t("alertMute.sixHours")}</option>
              <option value="86400">{t("alertMute.oneDay")}</option>
              <option value="604800">{t("alertMute.oneWeek")}</option>
              <option value="custom">{t("alertMute.custom")}</option>
            </Select>
          </Label>
        )}
      </div>
      {draft.mode && draft.duration === "custom" && (
        <Label>
          {t("alertMute.end")}
          <Input
            type="datetime-local"
            step="1"
            value={draft.custom}
            onChange={(event) =>
              change({ ...draft, custom: event.target.value })
            }
          />
        </Label>
      )}
      <small className="muted">
        {draft.mode === "noise"
          ? t("alertMute.noiseHint")
          : draft.mode === "all"
            ? t("alertMute.allHint")
            : t("alertMute.normalHint")}
      </small>
    </div>
  );
}

export function HostMuteModal({
  node,
  onClose,
}: { node: Node; onClose: () => void }) {
  const { t } = useTranslation();
  const mute = useHostMute(node);
  const current = useMuteSummary(activeAlertMute(node.alert_mute));
  const mutation = useMutation({
    mutationFn: async (restore: boolean) =>
      api<Node>(`nodes/${node.id}`, "PUT", {
        alert_mute: restore ? null : mute.payload(),
      }),
    onSuccess: async (updated) => {
      await updateNodeCaches(updated, () => updated);
      void client.invalidateQueries({ queryKey: ["nodes"] });
      void client.invalidateQueries({ queryKey: [`nodes/${node.id}`] });
      void client.invalidateQueries({ queryKey: ["dashboard"] });
      toast.success(
        t(updated.alert_mute ? "alertMute.saved" : "alertMute.restored"),
      );
      onClose();
    },
    onError: (error) => toast.error(error.message),
  });
  return (
    <Dialog title={t("alertMute.title", { name: node.name })} onClose={onClose}>
      <form
        className="stack"
        onSubmit={(event) => {
          event.preventDefault();
          mutation.mutate(false);
        }}
      >
        {current && (
          <div className="panelMuted row">
            <BellOff size={15} aria-hidden="true" />
            {current}
          </div>
        )}
        <HostMuteFields mute={mute} />
        <div className="row hostMuteActions">
          {current && (
            <Button
              className="hostMuteRestore"
              disabled={mutation.isPending}
              onClick={() => mutation.mutate(true)}
            >
              <Bell size={14} aria-hidden="true" />
              {t("alertMute.restore")}
            </Button>
          )}
          <Button onClick={onClose}>{t("cancel")}</Button>
          <Button
            type="submit"
            className="primary"
            disabled={mutation.isPending || !mute.dirty}
          >
            {t("save")}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
