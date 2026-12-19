import { useMutation } from "@tanstack/react-query";
import { Copy } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { type Node, api, client, useResource } from "../../api";
import {
  Badge,
  Button,
  Dialog,
  Input,
  Label,
  Select,
  Switch,
} from "../../components/ui";

interface ClonePreviewItem {
  kind: string;
  name: string;
  port?: number;
  action: "create" | "overwrite" | "skip" | "conflict";
  reason?: string;
}

interface ClonePreview {
  source_node_id: number;
  target_node_id: number;
  valid: boolean;
  conflicts?: string[];
  items: ClonePreviewItem[];
}

export function HostCloneModal({
  node,
  onClose,
}: {
  node: Node;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const nodesQ = useResource<Node[]>("nodes");
  const targets = (nodesQ.data ?? []).filter((n) => n.id !== node.id);

  const [targetId, setTargetId] = useState<string>("");
  const [includeInbounds, setIncludeInbounds] = useState(true);
  const [includeRouting, setIncludeRouting] = useState(true);
  const [includeLatency, setIncludeLatency] = useState(false);
  const [conflictMode, setConflictMode] = useState<"fail" | "skip">("fail");
  const [templateName, setTemplateName] = useState("");
  const [preview, setPreview] = useState<ClonePreview | null>(null);
  const [idemKey] = useState(
    () =>
      `clone-${node.id}-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
  );

  const previewMut = useMutation({
    mutationFn: () =>
      api<ClonePreview>(`nodes/${node.id}/clone/preview`, "POST", {
        target_node_id: Number(targetId),
        include_inbounds: includeInbounds,
        include_routing: includeRouting,
        include_latency_targets: includeLatency,
        conflict_mode: conflictMode,
      }),
    onSuccess: (res) => setPreview(res),
    onError: (e) => toast.error(e.message),
  });

  const applyMut = useMutation({
    mutationFn: () =>
      api<{ created_inbounds: number }>(`nodes/${node.id}/clone`, "POST", {
        target_node_id: Number(targetId),
        include_inbounds: includeInbounds,
        include_routing: includeRouting,
        include_latency_targets: includeLatency,
        conflict_mode: conflictMode,
        idempotency_key: idemKey,
      }),
    onSuccess: (res) => {
      void client.invalidateQueries({ queryKey: ["nodes"] });
      void client.invalidateQueries({
        queryKey: [`nodes/${Number(targetId)}/inbounds`],
      });
      toast.success(t("clone.applied", { count: res.created_inbounds }));
      onClose();
    },
    onError: (e) => toast.error(e.message),
  });

  const saveTplMut = useMutation({
    mutationFn: () =>
      api("host-templates", "POST", {
        name: templateName.trim(),
        source_node_id: node.id,
      }),
    onSuccess: () => {
      setTemplateName("");
      toast.success(t("clone.templateSaved"));
    },
    onError: (e) => toast.error(e.message),
  });

  return (
    <Dialog title={t("clone.title", { name: node.name })} onClose={onClose}>
      <div className="stack">
        <Label>
          {t("clone.targetHost")}
          <Select
            value={targetId}
            onChange={(e) => {
              setTargetId(e.target.value);
              setPreview(null);
            }}
          >
            <option value="">{t("clone.selectTarget")}</option>
            {targets.map((n) => (
              <option key={n.id} value={n.id}>
                {n.name} ({n.host})
              </option>
            ))}
          </Select>
        </Label>
        <Label className="row spread">
          <span>{t("clone.includeInbounds")}</span>
          <Switch
            checked={includeInbounds}
            onChange={(e) => {
              setIncludeInbounds(e.target.checked);
              setPreview(null);
            }}
          />
        </Label>
        <Label className="row spread">
          <span>{t("clone.includeRouting")}</span>
          <Switch
            checked={includeRouting}
            onChange={(e) => {
              setIncludeRouting(e.target.checked);
              setPreview(null);
            }}
          />
        </Label>
        <Label className="row spread">
          <span>{t("clone.includeLatency")}</span>
          <Switch
            checked={includeLatency}
            onChange={(e) => {
              setIncludeLatency(e.target.checked);
              setPreview(null);
            }}
          />
        </Label>
        <Label>
          {t("clone.conflictMode")}
          <Select
            value={conflictMode}
            onChange={(e) => {
              setConflictMode(e.target.value as "fail" | "skip");
              setPreview(null);
            }}
          >
            <option value="fail">{t("clone.conflictFail")}</option>
            <option value="skip">{t("clone.conflictSkip")}</option>
          </Select>
        </Label>

        {preview && (
          <div className="panelMuted stack">
            {preview.conflicts && preview.conflicts.length > 0 && (
              <div className="stack">
                {preview.conflicts.map((c) => (
                  <Badge key={c} className="danger">
                    {c}
                  </Badge>
                ))}
              </div>
            )}
            <ul>
              {preview.items.map((it) => (
                <li key={`${it.kind}-${it.name}-${it.port ?? 0}`}>
                  <Badge
                    className={
                      it.action === "conflict"
                        ? "danger"
                        : it.action === "create"
                          ? "success"
                          : "warning"
                    }
                  >
                    {it.action}
                  </Badge>{" "}
                  <strong>{it.name}</strong>
                  {it.port ? ` :${it.port}` : ""}
                  {it.reason ? ` (${it.reason})` : ""}
                </li>
              ))}
            </ul>
          </div>
        )}

        <div className="row spread">
          <Button type="button" onClick={onClose}>
            {t("cancel")}
          </Button>
          <div className="row">
            <Button
              type="button"
              disabled={!targetId || previewMut.isPending}
              onClick={() => previewMut.mutate()}
            >
              {t("clone.preview")}
            </Button>
            <Button
              type="button"
              className="primary"
              disabled={!preview || !preview.valid || applyMut.isPending}
              onClick={() => applyMut.mutate()}
            >
              <Copy size={14} />
              {t("clone.apply")}
            </Button>
          </div>
        </div>

        <hr />
        <div className="row">
          <Input
            value={templateName}
            onChange={(e) => setTemplateName(e.target.value)}
            placeholder={t("clone.saveTemplatePlaceholder")}
          />
          <Button
            type="button"
            className="sm"
            disabled={!templateName.trim() || saveTplMut.isPending}
            onClick={() => saveTplMut.mutate()}
          >
            {t("clone.saveTemplate")}
          </Button>
        </div>
      </div>
    </Dialog>
  );
}
