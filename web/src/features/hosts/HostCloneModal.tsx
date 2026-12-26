import { useMutation } from "@tanstack/react-query";
import { Copy, Trash2 } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type HostTemplate,
  type Node,
  api,
  client,
  createIdempotencyKey,
  useResource,
} from "../../api";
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
  const templatesQ = useResource<HostTemplate[]>("host-templates");
  const targets = (nodesQ.data ?? []).filter((n) => n.id !== node.id);

  const [targetId, setTargetId] = useState<string>("");
  const [includeInbounds, setIncludeInbounds] = useState(true);
  const [includeRouting, setIncludeRouting] = useState(true);
  const [includeLatency, setIncludeLatency] = useState(false);
  const [conflictMode, setConflictMode] = useState<"fail" | "skip">("fail");
  const [templateName, setTemplateName] = useState("");
  const request = {
    target_node_id: Number(targetId),
    include_inbounds: includeInbounds,
    include_routing: includeRouting,
    include_latency_targets: includeLatency,
    conflict_mode: conflictMode,
  };
  const fingerprint = JSON.stringify([node.id, request]);
  const [idemKey, setIdemKey] = useState(createIdempotencyKey);
  const previewMut = useMutation({
    mutationFn: async () => ({
      fingerprint,
      result: await api<ClonePreview>(
        `nodes/${node.id}/clone/preview`,
        "POST",
        request,
      ),
    }),
    onError: (error) => toast.error(error.message),
  });
  const preview =
    previewMut.data?.fingerprint === fingerprint
      ? previewMut.data.result
      : null;
  function resetPreview() {
    previewMut.reset();
    setIdemKey(createIdempotencyKey());
  }

  const applyMut = useMutation({
    mutationFn: (payload: typeof request) =>
      api<{ created_inbounds: number }>(`nodes/${node.id}/clone`, "POST", {
        ...payload,
        idempotency_key: `clone-${node.id}-${idemKey}`,
      }),
    onSuccess: (res, payload) => {
      void client.invalidateQueries({ queryKey: ["nodes"] });
      void client.invalidateQueries({
        queryKey: [`nodes/${payload.target_node_id}/inbounds`],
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
      void client.invalidateQueries({ queryKey: ["host-templates"] });
      toast.success(t("clone.templateSaved"));
    },
    onError: (e) => toast.error(e.message),
  });

  const deleteTplMut = useMutation({
    mutationFn: (id: number) => api(`host-templates/${id}`, "DELETE"),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ["host-templates"] });
      toast.success(t("clone.templateDeleted"));
    },
    onError: (e) => toast.error(e.message),
  });

  return (
    <Dialog title={t("clone.title", { name: node.name })} onClose={onClose}>
      <div className="stack">
        <Label>
          {t("clone.targetHost")}
          <Select
            disabled={applyMut.isPending}
            value={targetId}
            onChange={(e) => {
              setTargetId(e.target.value);
              resetPreview();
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
            disabled={applyMut.isPending}
            checked={includeInbounds}
            onChange={(e) => {
              setIncludeInbounds(e.target.checked);
              resetPreview();
            }}
          />
        </Label>
        <Label className="row spread">
          <span>{t("clone.includeRouting")}</span>
          <Switch
            disabled={applyMut.isPending}
            checked={includeRouting}
            onChange={(e) => {
              setIncludeRouting(e.target.checked);
              resetPreview();
            }}
          />
        </Label>
        <Label className="row spread">
          <span>{t("clone.includeLatency")}</span>
          <Switch
            disabled={applyMut.isPending}
            checked={includeLatency}
            onChange={(e) => {
              setIncludeLatency(e.target.checked);
              resetPreview();
            }}
          />
        </Label>
        <Label>
          {t("clone.conflictMode")}
          <Select
            disabled={applyMut.isPending}
            value={conflictMode}
            onChange={(e) => {
              setConflictMode(e.target.value as "fail" | "skip");
              resetPreview();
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
              disabled={!targetId || previewMut.isPending || applyMut.isPending}
              onClick={() => previewMut.mutate()}
            >
              {t("clone.preview")}
            </Button>
            <Button
              type="button"
              className="primary"
              disabled={
                !preview?.valid || previewMut.isPending || applyMut.isPending
              }
              onClick={() => preview?.valid && applyMut.mutate(request)}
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
        {(templatesQ.data?.length ?? 0) > 0 && (
          <div className="stack" style={{ gap: 6 }}>
            <small>{t("clone.savedTemplates")}</small>
            {(templatesQ.data ?? []).map((tpl) => (
              <div
                key={tpl.id}
                className="row spread panelMuted"
                style={{ padding: "6px 10px" }}
              >
                <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                  <strong>{tpl.name}</strong>
                  {tpl.summary && (
                    <small>
                      {t("hostViews.inbounds", {
                        count: tpl.summary.inbound_count,
                      })}
                      {tpl.summary.required_kernels.length > 0
                        ? ` · ${tpl.summary.required_kernels.join(", ")}`
                        : ""}
                    </small>
                  )}
                </div>
                <Button
                  type="button"
                  className="ghost sm"
                  aria-label={t("remove")}
                  disabled={deleteTplMut.isPending}
                  onClick={() => deleteTplMut.mutate(tpl.id)}
                >
                  <Trash2 size={13} aria-hidden="true" />
                </Button>
              </div>
            ))}
          </div>
        )}
      </div>
    </Dialog>
  );
}
