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
  rules_json?: string;
};

interface VisualGroupRule {
  name: string;
  type: "select" | "url-test" | "fallback" | "load-balance";
  include_auto_new: boolean;
  regions?: string[];
  tags?: string[];
  protocols?: string[];
  sources?: string[];
  manual_include?: string[];
  manual_exclude?: string[];
  child_groups?: string[];
  url?: string;
  interval?: number;
}

interface SubVisualRules {
  order_mode: "default" | "name" | "region" | "self_hosted_first" | "manual";
  manual_order?: string[];
  groups: VisualGroupRule[];
}

interface TemplatePreviewResponse {
  format: string;
  username: string;
  endpoint_count: number;
  rendered: string;
  group_counts?: Record<string, number>;
  group_nodes?: Record<string, string[]>;
  ordered_nodes?: string[];
  node_tags?: Record<string, string[]>;
  capability_diff?: {
    supported_features: string[];
    unsupported_features?: string[];
  };
}

interface VisualRuleIssue {
  key:
    | "emptyGroupName"
    | "duplicateGroupName"
    | "unknownChildGroup"
    | "groupCycle";
  name?: string;
}

function visualRuleIssue(rules: SubVisualRules): VisualRuleIssue | undefined {
  const names = new Set<string>();
  for (const group of rules.groups) {
    const name = group.name.trim();
    if (!name) return { key: "emptyGroupName" };
    if (names.has(name)) return { key: "duplicateGroupName", name };
    names.add(name);
  }

  const groups = new Map(rules.groups.map((group) => [group.name, group]));
  for (const group of rules.groups) {
    for (const child of group.child_groups ?? []) {
      if (child !== "DIRECT" && child !== "REJECT" && !groups.has(child)) {
        return { key: "unknownChildGroup", name: child };
      }
    }
  }

  const state = new Map<string, "visiting" | "done">();
  const visit = (name: string): boolean => {
    if (state.get(name) === "visiting") return false;
    if (state.get(name) === "done") return true;
    state.set(name, "visiting");
    for (const child of groups.get(name)?.child_groups ?? []) {
      if (child !== "DIRECT" && child !== "REJECT" && !visit(child))
        return false;
    }
    state.set(name, "done");
    return true;
  };
  for (const group of rules.groups) {
    if (!visit(group.name)) return { key: "groupCycle", name: group.name };
  }
  return undefined;
}

const visualRuleIssueKeys = {
  emptyGroupName: "visualSub.validation.emptyGroupName",
  duplicateGroupName: "visualSub.validation.duplicateGroupName",
  unknownChildGroup: "visualSub.validation.unknownChildGroup",
  groupCycle: "visualSub.validation.groupCycle",
} as const satisfies Record<VisualRuleIssue["key"], string>;

function MultiChoice({
  label,
  options,
  values,
  onChange,
}: {
  label: string;
  options: string[];
  values: string[];
  onChange: (next: string[]) => void;
}) {
  return (
    <fieldset className="templateRuleChoiceGroup">
      <legend>{label}</legend>
      {options.length ? (
        <div className="templateRuleChoiceOptions">
          {options.map((value) => (
            <label key={value} className="templateRuleChoice">
              <input
                type="checkbox"
                checked={values.includes(value)}
                onChange={(event) =>
                  onChange(
                    event.target.checked
                      ? [...values, value]
                      : values.filter((current) => current !== value),
                  )
                }
              />
              <span>{value}</span>
            </label>
          ))}
        </div>
      ) : (
        <small className="muted">—</small>
      )}
    </fieldset>
  );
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
  const [initialRules] = useState<SubVisualRules>(() => {
    if (seed?.rules_json) {
      try {
        const parsed = JSON.parse(seed.rules_json) as SubVisualRules;
        return {
          order_mode: parsed.order_mode || "default",
          manual_order: Array.isArray(parsed.manual_order)
            ? parsed.manual_order
            : [],
          groups: Array.isArray(parsed.groups) ? parsed.groups : [],
        };
      } catch {
        // ignore invalid legacy JSON
      }
    }
    return { order_mode: "default", groups: [] };
  });
  const [visualRules, setVisualRules] = useState(initialRules);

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
      rules: SubVisualRules;
    }) => {
      const useVisual =
        payload.rules.order_mode !== "default" ||
        (payload.rules.manual_order?.length ?? 0) > 0 ||
        payload.rules.groups.length > 0;
      return api<TemplatePreviewResponse>(
        useVisual ? "templates/visual-preview" : "templates/preview",
        "POST",
        useVisual
          ? {
              format: payload.format,
              content: payload.content,
              user_id: payload.user_id,
              rules: payload.rules,
            }
          : {
              format: payload.format,
              content: payload.content,
              user_id: payload.user_id,
            },
      );
    },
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
        rules: visualRules,
      });
    }, 350);
    return () => window.clearTimeout(timer);
  }, [format, content, previewUserId, visualRules, runPreview]);

  const lineCount = content ? content.split(/\r?\n/).length : 0;
  const groupIssue = visualRuleIssue(visualRules);
  const previewNodes = previewResult.data?.ordered_nodes ?? [];
  const previewTags = Array.from(
    new Set(Object.values(previewResult.data?.node_tags ?? {}).flat()),
  ).sort((a, b) => a.localeCompare(b));
  const manualOrder = [...previewNodes].sort((a, b) => {
    const order = visualRules.manual_order ?? [];
    const aIndex = order.indexOf(a);
    const bIndex = order.indexOf(b);
    if (aIndex < 0 && bIndex < 0) return 0;
    if (aIndex < 0) return 1;
    if (bIndex < 0) return -1;
    return aIndex - bIndex;
  });
  const updateGroup = (index: number, patch: Partial<VisualGroupRule>) => {
    setVisualRules((prev) => ({
      ...prev,
      groups: prev.groups.map((group, groupIndex) =>
        groupIndex === index ? { ...group, ...patch } : group,
      ),
    }));
  };
  const moveManualNode = (index: number, direction: -1 | 1) => {
    const next = [...manualOrder];
    const target = index + direction;
    if (target < 0 || target >= next.length) return;
    [next[index], next[target]] = [next[target], next[index]];
    const existing = visualRules.manual_order ?? [];
    const unavailable = existing.filter((name) => !previewNodes.includes(name));
    setVisualRules((prev) => ({
      ...prev,
      manual_order: [...unavailable, ...next],
    }));
  };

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
            if (groupIssue) return;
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
                expected_revision: item?.revision,
                rules_json:
                  draft?.rules_json && visualRules === initialRules
                    ? draft.rules_json
                    : visualRules.order_mode !== "default" ||
                        (visualRules.manual_order?.length ?? 0) > 0 ||
                        visualRules.groups.length > 0
                      ? JSON.stringify(visualRules)
                      : "",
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
                disabled={Boolean(item?.in_use_count)}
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
          {item?.in_use_count ? (
            <small className="muted">
              {t("templateUI.formatLocked", { count: item.in_use_count })}
            </small>
          ) : null}
          <label className="row" htmlFor="template-default">
            {t("defaultTemplate")}
            <Switch
              id="template-default"
              name="default"
              checked={isDefault}
              onChange={(e) => setIsDefault(e.target.checked)}
            />
          </label>
          <div className="panelMuted stack">
            <div className="row spread">
              <strong>{t("visualSub.title")}</strong>
              <Button
                type="button"
                className="sm"
                onClick={() =>
                  setVisualRules((prev) => ({
                    ...prev,
                    groups: [
                      ...prev.groups,
                      {
                        name: `Group-${prev.groups.length + 1}`,
                        type: "select",
                        include_auto_new: true,
                      },
                    ],
                  }))
                }
              >
                + {t("visualSub.addGroup")}
              </Button>
            </div>
            <label>
              {t("visualSub.orderMode")}
              <select
                value={visualRules.order_mode}
                onChange={(e) =>
                  setVisualRules((prev) => ({
                    ...prev,
                    order_mode: e.target.value as SubVisualRules["order_mode"],
                  }))
                }
              >
                <option value="default">{t("visualSub.order.default")}</option>
                <option value="region">{t("visualSub.order.region")}</option>
                <option value="name">{t("visualSub.order.name")}</option>
                <option value="self_hosted_first">
                  {t("visualSub.order.self_hosted_first")}
                </option>
                <option value="manual">{t("visualSub.order.manual")}</option>
              </select>
            </label>
            {visualRules.order_mode === "manual" && manualOrder.length > 0 && (
              <ol className="templateManualOrder">
                {manualOrder.map((node, index) => (
                  <li key={node}>
                    <span>{node}</span>
                    <div className="row">
                      <Button
                        type="button"
                        className="sm ghost"
                        disabled={index === 0}
                        aria-label={t("visualSub.moveUp")}
                        onClick={() => moveManualNode(index, -1)}
                      >
                        ↑
                      </Button>
                      <Button
                        type="button"
                        className="sm ghost"
                        disabled={index === manualOrder.length - 1}
                        aria-label={t("visualSub.moveDown")}
                        onClick={() => moveManualNode(index, 1)}
                      >
                        ↓
                      </Button>
                    </div>
                  </li>
                ))}
              </ol>
            )}
            {visualRules.groups.map((grp, idx) => (
              <div key={`${grp.name}-${idx}`} className="row wrap">
                <input
                  value={grp.name}
                  aria-label={t("name")}
                  onChange={(e) =>
                    setVisualRules((prev) => {
                      const oldName = prev.groups[idx].name;
                      const nextName = e.target.value;
                      return {
                        ...prev,
                        groups: prev.groups.map((group, groupIndex) => ({
                          ...group,
                          ...(groupIndex === idx ? { name: nextName } : {}),
                          child_groups: group.child_groups?.map((child) =>
                            child === oldName ? nextName : child,
                          ),
                        })),
                      };
                    })
                  }
                />
                <select
                  value={grp.type}
                  onChange={(e) =>
                    updateGroup(idx, {
                      type: e.target.value as VisualGroupRule["type"],
                    })
                  }
                >
                  <option value="select">select</option>
                  <option value="url-test">url-test</option>
                  <option value="fallback">fallback</option>
                  <option value="load-balance">load-balance</option>
                </select>
                {previewResult.data?.group_counts?.[grp.name] != null && (
                  <Badge>{previewResult.data.group_counts[grp.name]}</Badge>
                )}
                {previewResult.data && (
                  <details className="templateGroupMembers">
                    <summary>
                      {t("templateUI.groupNodes", {
                        count:
                          previewResult.data.group_nodes?.[grp.name]?.length ??
                          0,
                      })}
                    </summary>
                    {(previewResult.data.group_nodes?.[grp.name]?.length ?? 0) >
                    0 ? (
                      <ul>
                        {previewResult.data.group_nodes?.[grp.name]?.map(
                          (node) => (
                            <li key={node}>{node}</li>
                          ),
                        )}
                      </ul>
                    ) : (
                      <small className="muted">
                        {t("templateUI.emptyGroup")}
                      </small>
                    )}
                  </details>
                )}
                <details className="templateVisualGroupEditor">
                  <summary>{t("visualSub.groupSettings")}</summary>
                  <div className="templateRuleFilters">
                    <div className="row">
                      <span>{t("visualSub.includeAutoNew")}</span>
                      <Switch
                        aria-label={t("visualSub.includeAutoNew")}
                        checked={grp.include_auto_new}
                        onChange={(event) =>
                          updateGroup(idx, {
                            include_auto_new: event.target.checked,
                          })
                        }
                      />
                    </div>
                    <MultiChoice
                      label={t("visualSub.regions")}
                      options={[
                        "HK",
                        "JP",
                        "SG",
                        "TW",
                        "US",
                        "UK",
                        "DE",
                        "KR",
                        "FR",
                        "CA",
                        "AU",
                        "ZZ",
                      ]}
                      values={grp.regions ?? []}
                      onChange={(regions) => updateGroup(idx, { regions })}
                    />
                    <MultiChoice
                      label={t("visualSub.protocols")}
                      options={[
                        "vless",
                        "vmess",
                        "trojan",
                        "shadowsocks",
                        "hysteria2",
                        "tuic",
                        "anytls",
                        "http",
                        "socks",
                        "wireguard",
                      ]}
                      values={grp.protocols ?? []}
                      onChange={(protocols) => updateGroup(idx, { protocols })}
                    />
                    <MultiChoice
                      label={t("visualSub.sources")}
                      options={["managed", "external", "relay"]}
                      values={grp.sources ?? []}
                      onChange={(sources) => updateGroup(idx, { sources })}
                    />
                    <MultiChoice
                      label={t("visualSub.tags")}
                      options={Array.from(
                        new Set([...(grp.tags ?? []), ...previewTags]),
                      ).sort((a, b) => a.localeCompare(b))}
                      values={grp.tags ?? []}
                      onChange={(tags) => updateGroup(idx, { tags })}
                    />
                    <MultiChoice
                      label={t("visualSub.manualInclude")}
                      options={Array.from(
                        new Set([
                          ...(grp.manual_include ?? []),
                          ...previewNodes,
                        ]),
                      )}
                      values={grp.manual_include ?? []}
                      onChange={(manual_include) =>
                        updateGroup(idx, { manual_include })
                      }
                    />
                    <MultiChoice
                      label={t("visualSub.manualExclude")}
                      options={Array.from(
                        new Set([
                          ...(grp.manual_exclude ?? []),
                          ...previewNodes,
                        ]),
                      )}
                      values={grp.manual_exclude ?? []}
                      onChange={(manual_exclude) =>
                        updateGroup(idx, { manual_exclude })
                      }
                    />
                    <MultiChoice
                      label={t("visualSub.childGroups")}
                      options={Array.from(
                        new Set([
                          ...(grp.child_groups ?? []),
                          ...visualRules.groups
                            .filter((group) => group.name !== grp.name)
                            .map((group) => group.name),
                        ]),
                      )}
                      values={grp.child_groups ?? []}
                      onChange={(child_groups) =>
                        updateGroup(idx, { child_groups })
                      }
                    />
                    <div className="formGrid">
                      <label>
                        {t("visualSub.testUrl")}
                        <input
                          type="url"
                          value={grp.url ?? ""}
                          onChange={(event) =>
                            updateGroup(idx, { url: event.target.value })
                          }
                        />
                      </label>
                      <label>
                        {t("visualSub.interval")}
                        <input
                          type="number"
                          min={1}
                          max={86400}
                          value={grp.interval ?? ""}
                          onChange={(event) =>
                            updateGroup(idx, {
                              interval: event.target.value
                                ? Number(event.target.value)
                                : undefined,
                            })
                          }
                        />
                      </label>
                    </div>
                  </div>
                </details>
                <Button
                  type="button"
                  className="sm danger"
                  onClick={() =>
                    setVisualRules((prev) => ({
                      ...prev,
                      groups: prev.groups
                        .filter((_, i) => i !== idx)
                        .map((group) => ({
                          ...group,
                          child_groups: group.child_groups?.filter(
                            (child) => child !== grp.name,
                          ),
                        })),
                    }))
                  }
                >
                  {t("remove")}
                </Button>
              </div>
            ))}
            {groupIssue && (
              <p className="templatePreviewError" role="alert">
                {t(visualRuleIssueKeys[groupIssue.key], {
                  name: groupIssue.name ?? "",
                })}
              </p>
            )}
            {previewResult.data?.capability_diff?.unsupported_features &&
              previewResult.data.capability_diff.unsupported_features.length >
                0 && (
                <small className="muted">
                  {t("visualSub.capDiff")}:{" "}
                  {previewResult.data.capability_diff.unsupported_features.join(
                    ", ",
                  )}
                </small>
              )}
          </div>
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
                    rules: visualRules,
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
