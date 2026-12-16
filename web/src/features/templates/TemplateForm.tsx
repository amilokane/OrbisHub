import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { SubTemplate } from "../../api";
import { Button, Dialog, Switch } from "../../components/ui";
import { useWrite } from "../subscription";
export type TemplateDraft = {
  name: string;
  format: SubTemplate["format"];
  content: string;
  is_default?: boolean;
};

export default function TemplateForm({
  item,
  draft,
  onClose,
}: { item?: SubTemplate; draft?: TemplateDraft; onClose: () => void }) {
  const { t } = useTranslation();
  const write = useWrite("templates", onClose);
  const [invalid, setInvalid] = useState<"invalidJsonObject" | "invalidYaml">();
  const seed = item ?? draft;
  return (
    <Dialog title={t(item ? "editTemplate" : "newTemplate")} onClose={onClose}>
      <form
        onChange={() => setInvalid(undefined)}
        onSubmit={(e) => {
          e.preventDefault();
          const f = new FormData(e.currentTarget);
          const content = String(f.get("content"));
          const format = f.get("format");
          if (format === "singbox") {
            try {
              const value = JSON.parse(content);
              if (!value || typeof value !== "object" || Array.isArray(value)) {
                setInvalid("invalidJsonObject");
                return;
              }
            } catch {
              setInvalid("invalidJsonObject");
              return;
            }
          }
          if (
            format === "mihomo" &&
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
              name: String(f.get("name")).trim(),
              format,
              content,
              is_default: f.has("default"),
            },
          });
        }}
      >
        <label>
          {t("name")}
          <input
            required
            name="name"
            pattern=".*\S.*"
            defaultValue={seed?.name}
          />
        </label>
        <label>
          {t("format")}
          <select name="format" defaultValue={seed?.format}>
            {(["mihomo", "singbox"] as const).map((s) => (
              <option key={s} value={s}>
                {t(s)}
              </option>
            ))}
          </select>
        </label>
        <label className="row" htmlFor="template-default">
          {t("defaultTemplate")}
          <Switch
            id="template-default"
            name="default"
            defaultChecked={seed?.is_default}
          />
        </label>
        <label>
          {t("templateContent")}
          <textarea
            className="codeEditor font-mono"
            required
            spellCheck={false}
            rows={14}
            name="content"
            aria-invalid={!!invalid}
            onKeyDown={(event) => {
              if (event.key !== "Tab" || event.shiftKey) return;
              event.preventDefault();
              const field = event.currentTarget;
              field.setRangeText(
                "  ",
                field.selectionStart,
                field.selectionEnd,
                "end",
              );
              setInvalid(undefined);
            }}
            defaultValue={seed?.content}
          />
        </label>
        {invalid && (
          <p className="danger" role="alert">
            {t(invalid)}
          </p>
        )}
        <div className="formActions">
          <Button type="button" disabled={write.isPending} onClick={onClose}>
            {t("cancel")}
          </Button>
          <Button className="primary" type="submit" disabled={write.isPending}>
            {t("save")}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
