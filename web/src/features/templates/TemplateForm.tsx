import { useMutation } from "@tanstack/react-query";
import { Eye, RefreshCw } from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { type SubTemplate, type User, api, useResource } from "../../api";
import { CopyButton } from "../../components/common";
import { Badge, Button, Dialog, Switch } from "../../components/ui";
import { useWrite } from "../subscription";
import "./templates.css";

export type TemplateDraft = {
  name: string;
  format: SubTemplate["format"];
  content: string;
  is_default?: boolean;
};

interface TemplatePreviewResponse {
  format: string;
  username: string;
  endpoint_count: number;
  rendered: string;
}

export default function TemplateForm({
  item,
  draft,
  onClose,
}: { item?: SubTemplate; draft?: TemplateDraft; onClose: () => void }) {
  const { t } = useTranslation();
  const formId = useId();
  const write = useWrite("templates", onClose);
  const seed = item ?? draft;
  const [name, setName] = useState(seed?.name ?? "");
  const [format, setFormat] = useState<SubTemplate["format"]>(
    seed?.format ?? "mihomo",
  );
  const [isDefault, setIsDefault] = useState(Boolean(seed?.is_default));
  const [content, setContent] = useState(seed?.content ?? "");
  const [invalid, setInvalid] = useState<"invalidJsonObject" | "invalidYaml">();
  const [previewUserId, setPreviewUserId] = useState("0");

  const users = useResource<User[]>("users", { staleTime: 30_000 });
  const previewSeqRef = useRef(0);
  const [previewResult, setPreviewResult] = useState<{
    data?: TemplatePreviewResponse;
    error?: Error;
  }>({});
  const preview = useMutation({
    mutationFn: (payload: {
      seq: number;
      format: SubTemplate["format"];
      content: string;
      user_id: number;
    }) =>
      api<TemplatePreviewResponse>("templates/preview", "POST", {
        format: payload.format,
        content: payload.content,
        user_id: payload.user_id,
      }),
    onSuccess: (data, vars) => {
      if (vars.seq === previewSeqRef.current) {
        setPreviewResult({ data });
      }
    },
    onError: (error, vars) => {
      if (vars.seq === previewSeqRef.current) {
        setPreviewResult({ error });
      }
    },
  });
  const runPreview = preview.mutate;

  useEffect(() => {
    const timer = window.setTimeout(() => {
      const seq = ++previewSeqRef.current;
      runPreview({
        seq,
        format,
        content,
        user_id: Number(previewUserId) || 0,
      });
    }, 350);
    return () => window.clearTimeout(timer);
  }, [format, content, previewUserId, runPreview]);

  const lineCount = content ? content.split(/\r?\n/).length : 0;

  return (
    <Dialog
      size="xl"
      title={t(item ? "editTemplate" : "newTemplate")}
      onClose={onClose}
      footer={
        <>
          <Button type="button" disabled={write.isPending} onClick={onClose}>
            {t("cancel")}
          </Button>
          <Button
            className="primary"
            type="submit"
            form={formId}
            disabled={write.isPending}
          >
            {t("save")}
          </Button>
        </>
      }
    >
      <div className="templateWorkbench">
        <form
          id={formId}
          className="templateWorkbenchEditor"
          onSubmit={(e) => {
            e.preventDefault();
            if (format === "singbox") {
              try {
                const value = JSON.parse(content);
                if (
                  !value ||
                  typeof value !== "object" ||
                  Array.isArray(value)
                ) {
                  setInvalid("invalidJsonObject");
                  return;
                }
              } catch {
                setInvalid("invalidJsonObject");
                return;
              }
            }
            if (
              (format === "mihomo" || format === "egern") &&
              (/^ *\t/m.test(content) ||
                !/^ *[^\s#:][^\n]*?:(?:\s|$)/m.test(content))
            ) {
              setInvalid("invalidYaml");
              return;
            }
            write.mutate({
              method: item ? "PUT" : "POST",
              suffix: item ? `/${item.id}` : "",
              body: {
                name: name.trim(),
                format,
                content,
                is_default: isDefault,
              },
            });
          }}
        >
          <div className="formGrid">
            <label>
              {t("name")}
              <input
                required
                name="name"
                pattern=".*\S.*"
                value={name}
                onChange={(e) => setName(e.target.value)}
              />
            </label>
            <label>
              {t("format")}
              <select
                name="format"
                value={format}
                onChange={(e) => {
                  setFormat(e.target.value as SubTemplate["format"]);
                  setInvalid(undefined);
                }}
              >
                {(["mihomo", "singbox", "egern", "surge", "loon"] as const).map(
                  (s) => (
                    <option key={s} value={s}>
                      {t(s)}
                    </option>
                  ),
                )}
              </select>
            </label>
          </div>
          <label className="row" htmlFor="template-default">
            {t("defaultTemplate")}
            <Switch
              id="template-default"
              name="default"
              checked={isDefault}
              onChange={(e) => setIsDefault(e.target.checked)}
            />
          </label>
          <label className="templateEditorField">
            <span className="row spread">
              <span>{t("templateContent")}</span>
              <small>{t("templateUI.lines", { count: lineCount })}</small>
            </span>
            <textarea
              className="codeEditor font-mono templateWorkbenchTextarea"
              required
              spellCheck={false}
              rows={18}
              name="content"
              aria-invalid={!!invalid}
              value={content}
              onChange={(e) => {
                setContent(e.target.value);
                setInvalid(undefined);
              }}
              onKeyDown={(event) => {
                if (event.key !== "Tab" || event.shiftKey) return;
                event.preventDefault();
                const field = event.currentTarget;
                const start = field.selectionStart;
                const end = field.selectionEnd;
                const next = `${content.slice(0, start)}  ${content.slice(end)}`;
                setContent(next);
                setInvalid(undefined);
                requestAnimationFrame(() => {
                  field.selectionStart = field.selectionEnd = start + 2;
                });
              }}
            />
          </label>
          {invalid && (
            <p className="danger" role="alert">
              {t(invalid)}
            </p>
          )}
        </form>

        <section className="templateWorkbenchPreview">
          <div className="templatePreviewBar">
            <div className="row wrap">
              <Eye size={14} aria-hidden="true" />
              <strong>{t("templateUI.livePreview")}</strong>
              {previewResult.data && (
                <Badge>
                  {t("templateUI.previewEndpoints", {
                    count: previewResult.data.endpoint_count,
                  })}
                </Badge>
              )}
            </div>
            <div className="row wrap">
              <select
                aria-label={t("templateUI.previewUser")}
                value={previewUserId}
                onChange={(e) => setPreviewUserId(e.target.value)}
              >
                <option value="0">{t("templateUI.previewAutoUser")}</option>
                {(users.data ?? []).map((u) => (
                  <option key={u.id} value={String(u.id)}>
                    {u.username}
                  </option>
                ))}
              </select>
              <Button
                className="sm ghost iconBtn"
                aria-label={t("refresh")}
                title={t("refresh")}
                disabled={preview.isPending}
                onClick={() =>
                  preview.mutate({
                    seq: ++previewSeqRef.current,
                    format,
                    content,
                    user_id: Number(previewUserId) || 0,
                  })
                }
              >
                <RefreshCw size={13} aria-hidden="true" />
              </Button>
              {previewResult.data && (
                <CopyButton
                  value={previewResult.data.rendered}
                  label=""
                  className="sm ghost iconBtn"
                  aria-label={t("copy")}
                />
              )}
            </div>
          </div>
          {previewResult.error ? (
            <p className="templatePreviewError" role="alert">
              {previewResult.error.message}
            </p>
          ) : previewResult.data ? (
            <pre className="templateRenderedCode">
              {previewResult.data.rendered}
            </pre>
          ) : (
            <p className="templatePreviewHint">{t("loading")}</p>
          )}
        </section>
      </div>
    </Dialog>
  );
}
