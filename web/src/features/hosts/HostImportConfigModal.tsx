import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type ConfigImportPreview,
  type ImportedInboundCandidate,
  type Node,
  api,
  client,
} from "../../api";
import { Badge, Button, Dialog, Label, Select } from "../../components/ui";
import type { Inbound } from "../kernels/types";

interface ConfigImportResult {
  imported: Inbound[];
  conflicts: ImportedInboundCandidate[];
  ignored: string[];
}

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
  const fingerprint = JSON.stringify({ kernelType, rawConfig });
  const payload = { kernel_type: kernelType, content: rawConfig };

  const previewMutation = useMutation({
    mutationFn: async () => ({
      nodeId: node.id,
      fingerprint,
      result: await api<ConfigImportPreview>(
        `nodes/${node.id}/import-config/preview`,
        "POST",
        payload,
      ),
    }),
    onError: (err) => toast.error(err.message),
  });
  const preview =
    previewMutation.data?.nodeId === node.id &&
    previewMutation.data.fingerprint === fingerprint
      ? previewMutation.data.result
      : null;

  const applyMutation = useMutation({
    mutationFn: () =>
      api<ConfigImportResult>(
        `nodes/${node.id}/import-config/apply`,
        "POST",
        payload,
      ),
    onSuccess: (res) => {
      void client.invalidateQueries({ queryKey: ["inbounds"] });
      void client.invalidateQueries({
        queryKey: [`nodes/${node.id}/inbounds`],
      });
      void client.invalidateQueries({ queryKey: [`nodes/${node.id}`] });
      void client.invalidateQueries({ queryKey: ["nodes"] });
      toast.success(t("importConfig.imported", { count: res.imported.length }));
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
            disabled={applyMutation.isPending}
            onChange={(e) => {
              setKernelType(e.target.value as "singbox" | "xray");
              previewMutation.reset();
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
            disabled={applyMutation.isPending}
            onChange={(e) => {
              setRawConfig(e.target.value);
              previewMutation.reset();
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
              disabled={
                !rawConfig.trim() ||
                previewMutation.isPending ||
                applyMutation.isPending
              }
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
