import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { api } from "../../api";
import { Button, Dialog, Input, Label, Select } from "../../components/ui";
import { ExternalAccessFields, initialAccess } from "./ExternalAccessFields";
import { ExternalNodeForm } from "./ExternalNodeFormModal";
import { guessNameFromUrl, intervalPresets } from "./ExternalSubscriptionModal";
import { invalidateExternalNodes, splitTags } from "./model";

interface Preview {
  preview_token: string;
  names: string[];
  duplicates: number;
  errors: string[] | null;
  filtered_info: number;
}

export function ImportExternalModal({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const [manual, setManual] = useState(false);
  return (
    <Dialog title={t("externalNodes.addTitle")} onClose={onClose}>
      <fieldset className="segmented" aria-label={t("externalNodes.inputMode")}>
        <button
          type="button"
          aria-pressed={!manual}
          onClick={() => setManual(false)}
        >
          {t("externalNodes.pasteConfig")}
        </button>
        <button
          type="button"
          aria-pressed={manual}
          onClick={() => setManual(true)}
        >
          {t("externalNodes.manual")}
        </button>
      </fieldset>
      <div hidden={manual}>
        <PasteForm onClose={onClose} />
      </div>
      <div hidden={!manual}>
        <ExternalNodeForm onClose={onClose} />
      </div>
    </Dialog>
  );
}

function revealPreview(element: HTMLElement | null) {
  element?.scrollIntoView({ block: "nearest" });
}

function PasteForm({ onClose }: { onClose: () => void }) {
  const { t } = useTranslation();
  const [content, setContent] = useState("");
  const [name, setName] = useState<string>();
  const [saveSource, setSaveSource] = useState(true);
  const [interval, setInterval] = useState(360);
  const [access, setAccess] = useState(initialAccess());
  const [tags, setTags] = useState("");
  const [ua, setUa] = useState("");
  const [filter, setFilter] = useState(true);
  const [insecure, setInsecure] = useState(false);
  const isURL = /^https?:\/\/\S+$/i.test(content.trim());
  const persist = isURL && saveSource;
  const sourceName = name ?? guessNameFromUrl(content);
  const payload = {
    preview: true,
    content: content.trim(),
    save_source: persist,
    name: persist ? sourceName.trim() : "",
    sync_interval_minutes: interval,
    ...access,
    tags: splitTags(tags),
    user_agent: isURL ? ua : "",
    filter_info: filter,
    force_insecure: insecure,
  };
  const load = useMutation({
    mutationFn: (body: typeof payload) =>
      api<Preview>("external-nodes/import", "POST", body),
  });
  const save = useMutation({
    mutationFn: (preview_token: string) =>
      api<{ count: number }>("external-nodes/import", "POST", {
        preview_token,
      }),
    onSuccess: async (res) => {
      await invalidateExternalNodes();
      toast.success(t("externalNodes.imported", { n: res.count }));
      onClose();
    },
    onError: () => load.reset(),
  });
  const preview =
    load.data && JSON.stringify(load.variables) === JSON.stringify(payload)
      ? load.data
      : null;
  const busy = load.isPending || save.isPending;
  return (
    <form
      className="externalForm"
      onSubmit={(e) => {
        e.preventDefault();
        if (busy) return;
        if (preview?.preview_token) save.mutate(preview.preview_token);
        else {
          save.reset();
          load.mutate(payload);
        }
      }}
    >
      <Label>
        {t("externalNodes.importContent")}
        <textarea
          className="externalCode"
          rows={isURL ? 2 : 5}
          placeholder={t("externalNodes.importHint")}
          autoCapitalize="none"
          spellCheck={false}
          required
          value={content}
          onChange={(e) => setContent(e.target.value)}
        />
      </Label>
      {isURL && (
        <fieldset
          className="segmented"
          aria-label={t("externalNodes.importModes.url")}
        >
          <button
            type="button"
            aria-pressed={saveSource}
            onClick={() => setSaveSource(true)}
          >
            {t("externalNodes.persist")}
          </button>
          <button
            type="button"
            aria-pressed={!saveSource}
            onClick={() => setSaveSource(false)}
          >
            {t("externalNodes.once")}
          </button>
        </fieldset>
      )}
      {persist && (
        <div className="formGrid">
          <Label>
            {t("externalNodes.subName")}
            <Input
              required
              value={sourceName}
              onChange={(e) => setName(e.target.value)}
            />
          </Label>
          <Label>
            {t("externalNodes.syncInterval")}
            <Select
              value={interval}
              onChange={(e) => setInterval(Number(e.target.value))}
            >
              {intervalPresets.map((n) => (
                <option key={n} value={n}>
                  {n
                    ? t("externalNodes.intervalHours", { h: n / 60 })
                    : t("externalNodes.intervalManual")}
                </option>
              ))}
            </Select>
          </Label>
        </div>
      )}
      <ExternalAccessFields value={access} set={setAccess} />
      <details className="externalOptions">
        <summary>{t("externalNodes.advanced")}</summary>
        <div className="stack">
          <Label>
            {t("tags")}
            <Input value={tags} onChange={(e) => setTags(e.target.value)} />
          </Label>
          {isURL && (
            <Label>
              {t("externalNodes.subscriptionUA")}
              <Select value={ua} onChange={(e) => setUa(e.target.value)}>
                <option value="">{t("externalNodes.uaAuto")}</option>
                <option value="clash-verge/v2.0.0">Clash / Mihomo</option>
                <option value="v2rayN/6.60">v2rayN</option>
              </Select>
            </Label>
          )}
          <label className="externalSelectToggle">
            <input
              type="checkbox"
              className="externalCheckbox"
              checked={filter}
              onChange={(e) => setFilter(e.target.checked)}
            />
            {t("externalNodes.filterInfo")}
          </label>
          <label className="externalSelectToggle">
            <input
              type="checkbox"
              className="externalCheckbox"
              checked={insecure}
              onChange={(e) => setInsecure(e.target.checked)}
            />
            {t("externalNodes.forceInsecure")}
          </label>
        </div>
      </details>
      {preview && (
        <details className="externalImportErrors" ref={revealPreview}>
          <summary>
            {t("externalNodes.summary", {
              n: preview.names.length,
              filtered: preview.filtered_info,
              duplicates: preview.duplicates,
              failed: preview.errors?.length ?? 0,
            })}
          </summary>
          <ul>
            {[...preview.names, ...(preview.errors ?? [])].map((line, i) => (
              <li key={String(i) + line}>{line}</li>
            ))}
          </ul>
        </details>
      )}
      {(load.error || save.error) && (
        <p role="alert">{(load.error || save.error)?.message}</p>
      )}
      <div className="externalFooter">
        <Button onClick={onClose}>{t("cancel")}</Button>
        <Button
          className="primary"
          type="submit"
          disabled={
            busy ||
            !content.trim() ||
            (persist && !sourceName.trim()) ||
            preview?.names.length === 0
          }
        >
          {busy
            ? t("loading")
            : preview
              ? t("externalNodes.confirmImport", { n: preview.names.length })
              : t("externalNodes.preview")}
        </Button>
      </div>
    </form>
  );
}
