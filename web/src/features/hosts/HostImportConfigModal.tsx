import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { type ConfigImportPreview, type Node, api, client } from "../../api";
import { Badge, Button, Dialog, Label, Select } from "../../components/ui";

export function HostImportConfigModal({
  node,
  onClose,
}: {
  node: Node;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const [kernelType, setKernelType] = useState<"singbox" | "xray">("singbox");
  const [rawConfig, setRawConfig] = useState("");
  const [preview, setPreview] = useState<ConfigImportPreview | null>(null);

  const previewMutation = useMutation({
    mutationFn: () =>
      api<ConfigImportPreview>(
        `nodes/${node.id}/import-config/preview`,
        "POST",
        {
          kernel_type: kernelType,
          config_json: rawConfig,
        },
      ),
    onSuccess: (res) => setPreview(res),
    onError: (err) => toast.error(err.message),
  });

  const applyMutation = useMutation({
    mutationFn: () =>
      api<{ imported: number }>(
        `nodes/${node.id}/import-config/apply`,
        "POST",
        {
          kernel_type: kernelType,
          config_json: rawConfig,
        },
      ),
    onSuccess: (res) => {
      void client.invalidateQueries({
        queryKey: [`nodes/${node.id}/inbounds`],
      });
      void client.invalidateQueries({ queryKey: [`nodes/${node.id}`] });
      void client.invalidateQueries({ queryKey: ["nodes"] });
      toast.success(t("importConfig.imported", { count: res.imported }));
      onClose();
    },
    onError: (err) => toast.error(err.message),
  });

  return (
    <Dialog
      title={t("importConfig.title", { name: node.name })}
      onClose={onClose}
    >
      <div className="stack">
        <Label>
          {t("importConfig.kernel")}
          <Select
            value={kernelType}
            onChange={(e) => {
              setKernelType(e.target.value as "singbox" | "xray");
              setPreview(null);
            }}
          >
            <option value="singbox">sing-box</option>
            <option value="xray">Xray</option>
          </Select>
        </Label>
        <Label>
          {t("importConfig.configLabel")}
          <textarea
            className="uiInput"
            rows={8}
            value={rawConfig}
            onChange={(e) => {
              setRawConfig(e.target.value);
              setPreview(null);
            }}
            placeholder='{"inbounds":[...]}'
          />
        </Label>
        {preview && (
          <div className="panelMuted stack">
            <div className="row">
              <Badge className="success">
                {t("importConfig.supportedCount", {
                  count: preview.supported.length,
                })}
              </Badge>
              {preview.conflicts.length > 0 && (
                <Badge className="danger">
                  {t("importConfig.conflictCount", {
                    count: preview.conflicts.length,
                  })}
                </Badge>
              )}
              {preview.ignored.length > 0 && (
                <Badge>
                  {t("importConfig.ignoredCount", {
                    count: preview.ignored.length,
                  })}
                </Badge>
              )}
            </div>
            {preview.supported.length > 0 && (
              <ul>
                {preview.supported.map((item) => (
                  <li key={`${item.name}-${item.port}`}>
                    <strong>{item.name}</strong> ({item.protocol} :{item.port})
                  </li>
                ))}
              </ul>
            )}
            {preview.conflicts.length > 0 && (
              <ul>
                {preview.conflicts.map((item) => (
                  <li key={`conflict-${item.name}-${item.port}`}>
                    <strong>{item.name}</strong> :{item.port} — {item.conflict}
                  </li>
                ))}
              </ul>
            )}
          </div>
        )}
        <div className="row spread">
          <Button type="button" onClick={onClose}>
            {t("cancel")}
          </Button>
          <div className="row">
            <Button
              type="button"
              disabled={!rawConfig.trim() || previewMutation.isPending}
              onClick={() => previewMutation.mutate()}
            >
              {t("importConfig.preview")}
            </Button>
            <Button
              type="button"
              className="primary"
              disabled={
                !preview ||
                preview.supported.length === 0 ||
                applyMutation.isPending
              }
              onClick={() => applyMutation.mutate()}
            >
              {t("importConfig.apply")}
            </Button>
          </div>
        </div>
      </div>
    </Dialog>
  );
}
