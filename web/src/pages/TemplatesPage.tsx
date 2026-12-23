import { CopyPlus, History, Pencil, Plus, Star, Trash2 } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { type SubTemplate, useResource } from "../api";
import {
  CopyButton,
  EmptyState,
  ErrorState,
  PageHeader,
} from "../components/common";
import { SearchBox } from "../components/common/ManagementTools";
import { Badge, Button, Card, Skeleton } from "../components/ui";
import { ConfigHistoryModal } from "../features/revisions/ConfigHistoryModal";
import { Confirm, useWrite } from "../features/subscription";
import TemplateForm, {
  type TemplateDraft,
} from "../features/templates/TemplateForm";
import "../features/templates/templates.css";

type EditorState =
  | { kind: "new"; draft?: TemplateDraft }
  | { kind: "edit"; item: SubTemplate };

function countLines(content: string) {
  if (!content) return 0;
  return content.split(/\r?\n/).length;
}

export default function TemplatesPage() {
  const { t, i18n } = useTranslation();
  const q = useResource<SubTemplate[]>("templates");
  const [format, set] = useState<"allFormats" | SubTemplate["format"]>(
    "allFormats",
  );
  const [editor, edit] = useState<EditorState>();
  const [pending, confirm] = useState<SubTemplate>();
  const [historyItem, setHistoryItem] = useState<SubTemplate | null>(null);
  const write = useWrite("templates", () => confirm(undefined));
  const [search, setSearch] = useState("");
  const term = search.trim().toLowerCase();
  const rows = q.data?.filter(
    (x) =>
      (format === "allFormats" || x.format === format) &&
      [x.name, x.content].some((value) => value.toLowerCase().includes(term)),
  );
  return (
    <>
      <PageHeader title={t("templates")} desc={t("templatesDesc")}>
        <Button className="primary" onClick={() => edit({ kind: "new" })}>
          <Plus size={15} aria-hidden="true" />
          {t("newTemplate")}
        </Button>
      </PageHeader>
      <div className="managementToolbar">
        <SearchBox
          label={t("templateSearch")}
          value={search}
          onChange={setSearch}
        />
        <fieldset className="segmented" aria-label={t("format")}>
          {(
            [
              "allFormats",
              "mihomo",
              "singbox",
              "egern",
              "surge",
              "loon",
            ] as const
          ).map((value) => (
            <button
              type="button"
              key={value}
              aria-pressed={value === format}
              onClick={() => set(value)}
            >
              {t(value)}
            </button>
          ))}
        </fieldset>
      </div>
      {q.error ? (
        <ErrorState error={q.error} retry={q.refetch} />
      ) : !rows ? (
        <Skeleton />
      ) : !rows.length ? (
        <EmptyState
          title={t(q.data?.length ? "noMatchingTemplates" : "noTemplates")}
          desc={t(q.data?.length ? "filterHint" : "templatesDesc")}
        >
          {q.data?.length ? (
            <Button
              onClick={() => {
                setSearch("");
                set("allFormats");
              }}
            >
              {t("usersUI.clear")}
            </Button>
          ) : (
            <Button className="primary" onClick={() => edit({ kind: "new" })}>
              {t("newTemplate")}
            </Button>
          )}
        </EmptyState>
      ) : (
        <div className="nodeGrid templateGrid">
          {rows.map((x) => (
            <Card key={x.id} className="templateCard">
              <div className="templateCardHead">
                <h2>{x.name}</h2>
                <div className="templateBadges">
                  <Badge>{t(x.format)}</Badge>
                  {x.is_default && (
                    <Badge className="success">{t("defaultTemplate")}</Badge>
                  )}
                  {x.in_use_count > 0 && (
                    <Badge>
                      {t("templateUI.inUse", { count: x.in_use_count })}
                    </Badge>
                  )}
                </div>
              </div>
              <div className="templateMeta">
                <span>
                  {t("templateUI.lines", { count: countLines(x.content) })}
                </span>
                <span aria-hidden="true">·</span>
                <span>
                  {t("updated")}:{" "}
                  {new Date(x.updated_at).toLocaleString(i18n.language)}
                </span>
              </div>
              <pre className="templatePreview">{x.content.slice(0, 600)}</pre>
              <div className="templateActions">
                <Button
                  className="sm"
                  onClick={() => edit({ kind: "edit", item: x })}
                >
                  <Pencil size={13} aria-hidden="true" />
                  {t("editTemplate")}
                </Button>
                <Button className="sm" onClick={() => setHistoryItem(x)}>
                  <History size={13} aria-hidden="true" />
                  {t("revisions.action")}
                </Button>
                {!x.is_default && (
                  <Button
                    className="sm subtle"
                    disabled={write.isPending}
                    onClick={() =>
                      write.mutate({
                        method: "PUT",
                        suffix: `/${x.id}`,
                        body: {
                          name: x.name,
                          format: x.format,
                          content: x.content,
                          is_default: true,
                        },
                      })
                    }
                  >
                    <Star size={13} aria-hidden="true" />
                    {t("templateUI.setDefault")}
                  </Button>
                )}
                <div className="templateIconActions">
                  <Button
                    className="sm ghost iconBtn"
                    aria-label={t("templateUI.clone")}
                    title={t("templateUI.clone")}
                    onClick={() =>
                      edit({
                        kind: "new",
                        draft: {
                          name: `${x.name} (${t("templateUI.copySuffix")})`,
                          format: x.format,
                          content: x.content,
                          is_default: false,
                        },
                      })
                    }
                  >
                    <CopyPlus size={14} aria-hidden="true" />
                  </Button>
                  <CopyButton
                    value={x.content}
                    label=""
                    className="sm ghost iconBtn"
                    aria-label={t("copy")}
                  />
                  <Button
                    className="sm ghost danger iconBtn"
                    aria-label={t("delete")}
                    title={t("delete")}
                    disabled={write.isPending || x.in_use_count > 0}
                    onClick={() => confirm(x)}
                  >
                    <Trash2 size={14} aria-hidden="true" />
                  </Button>
                </div>
              </div>
            </Card>
          ))}
        </div>
      )}
      {editor && (
        <TemplateForm
          item={editor.kind === "edit" ? editor.item : undefined}
          draft={editor.kind === "new" ? editor.draft : undefined}
          onClose={() => edit(undefined)}
        />
      )}
      {historyItem && (
        <ConfigHistoryModal
          objectType="sub_template"
          objectId={historyItem.id}
          title={historyItem.name}
          invalidateKeys={["templates"]}
          onClose={() => setHistoryItem(null)}
        />
      )}
      {pending && (
        <Confirm
          action="delete"
          name={pending.name}
          busy={write.isPending}
          onClose={() => confirm(undefined)}
          onConfirm={() =>
            write.mutate({ method: "DELETE", suffix: `/${pending.id}` })
          }
        />
      )}
    </>
  );
}
