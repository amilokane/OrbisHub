import { Check, Lock, Shield, Sparkles } from "lucide-react";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  type AccessPolicy,
  type ExternalNode,
  type ExternalSubscription,
  type Node,
  type Relay,
  type StructuredSubFormat,
  type SubTemplate,
  useResource,
} from "../../api";
import { ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Input,
  Label,
  Select,
  Skeleton,
  Switch,
} from "../../components/ui";
import type { Inbound } from "../kernels/types";

const protocols = [
  "vless",
  "vmess",
  "trojan",
  "shadowsocks",
  "hysteria2",
  "tuic",
  "anytls",
] as const;

const ipPresets = [0, 2, 3, 5] as const;

const structuredFormats: StructuredSubFormat[] = [
  "mihomo",
  "singbox",
  "egern",
  "surge",
  "loon",
];

function Choices<T extends string | number>({
  title,
  hint,
  options,
  values,
  set,
  compact = false,
}: {
  title: string;
  hint?: string;
  options: [T, string][];
  values: T[];
  set: (values: T[]) => void;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  const [search, setSearch] = useState("");
  const [selectedOnly, setSelectedOnly] = useState(false);
  const shown = options.filter(
    ([id, label]) =>
      (!selectedOnly || values.includes(id)) &&
      label.toLowerCase().includes(search.trim().toLowerCase()),
  );
  if (compact) {
    return (
      <div className="omField">
        <div className="omFieldLabel">
          <span>{title}</span>
          {hint && <span className="omFieldMeta">{hint}</span>}
        </div>
        {(options.length > 8 || search || selectedOnly) && (
          <div className="routeSearch">
            <Input
              type="search"
              value={search}
              aria-label={title}
              placeholder={t("usersUI.form.findLine")}
              onChange={(e) => setSearch(e.target.value)}
            />
            <Button
              type="button"
              className="sm"
              aria-pressed={selectedOnly}
              onClick={() => setSelectedOnly(!selectedOnly)}
            >
              {t("usersUI.form.chosen", { n: values.length })}
            </Button>
          </div>
        )}
        <div className="omChipRow">
          {shown.map(([value, label]) => {
            const selected = values.includes(value);
            return (
              <button
                key={value}
                type="button"
                className="omChip"
                aria-pressed={selected}
                onClick={() =>
                  set(
                    selected
                      ? values.filter((v) => v !== value)
                      : [...values, value],
                  )
                }
              >
                {selected && <Check size={12} aria-hidden="true" />}
                {label}
              </button>
            );
          })}
          {!shown.length && (
            <span className="omFieldMeta">{t("usersUI.form.noOptions")}</span>
          )}
        </div>
      </div>
    );
  }
  return (
    <fieldset className="userFormChoices">
      <legend>{title}</legend>
      {(options.length > 7 || search || selectedOnly) && (
        <div className="routeSearch">
          <Input
            type="search"
            value={search}
            aria-label={title}
            placeholder={t("usersUI.form.findLine")}
            onChange={(e) => setSearch(e.target.value)}
          />
          <Button
            aria-pressed={selectedOnly}
            onClick={() => setSelectedOnly(!selectedOnly)}
          >
            {t("usersUI.form.chosen", { n: values.length })}
          </Button>
        </div>
      )}
      <div className="userFormChips">
        {shown.map(([value, label]) => {
          const selected = values.includes(value);
          return (
            <button
              key={value}
              type="button"
              aria-pressed={selected}
              onClick={() =>
                set(
                  selected
                    ? values.filter((v) => v !== value)
                    : [...values, value],
                )
              }
            >
              {selected && <Check size={12} aria-hidden="true" />}
              {label}
            </button>
          );
        })}
        {!shown.length && <small>{t("usersUI.form.noOptions")}</small>}
      </div>
    </fieldset>
  );
}

export function policyDraft(policy?: AccessPolicy) {
  const extMode: "none" | "all" | "subscriptions" | "nodes" =
    policy?.external_mode === "nodes" ||
    policy?.external_mode === "all" ||
    policy?.external_mode === "subscriptions"
      ? policy.external_mode
      : "none";
  return {
    ...policy,
    mode: policy?.mode || "all",
    node_ids: policy?.node_ids ?? [],
    inbound_ids: policy?.inbound_ids ?? [],
    tags: policy?.tags ?? [],
    protocols: policy?.protocols ?? [],
    deny_nodes: policy?.deny_nodes ?? [],
    deny_inbounds: policy?.deny_inbounds ?? [],
    external_mode: extMode,
    external_node_ids: policy?.external_node_ids ?? [],
    shared_external_ids: policy?.shared_external_ids ?? [],
    shared_relay_ids: policy?.shared_relay_ids ?? [],
    deny_external_subs: policy?.deny_external_subs ?? [],
    external_sub_ids:
      extMode === "subscriptions" ? (policy?.external_sub_ids ?? []) : [],
    max_online_ips: policy?.max_online_ips ?? 0,
    ip_burst_action: policy?.ip_burst_action || "alert_only",
    ip_burst_minutes: policy?.ip_burst_minutes ?? 15,
    template_ids: { ...(policy?.template_ids ?? {}) },
  };
}

export type PolicyDraft = ReturnType<typeof policyDraft>;

export function AirportExclusions({
  policy,
  set,
  compact = false,
}: {
  policy: PolicyDraft;
  set: (policy: PolicyDraft) => void;
  compact?: boolean;
}) {
  const { t } = useTranslation();
  const sources = useResource<ExternalSubscription[]>("external-subscriptions");
  if (sources.error) return <p role="alert">{sources.error.message}</p>;
  if (!sources.data?.length) return null;
  return (
    <Choices
      compact={compact}
      title={t("usersUI.form.denyAirport")}
      values={policy.deny_external_subs}
      options={sources.data.map((source) => [source.id, source.name])}
      set={(deny_external_subs) => set({ ...policy, deny_external_subs })}
    />
  );
}

function managedInboundMatches(
  p: PolicyDraft,
  node: Node,
  inbound: Inbound,
  now: number,
): boolean {
  if (
    !node.enabled ||
    !inbound.enabled ||
    (node.expire_at && Date.parse(node.expire_at) <= now) ||
    (node.traffic_limit > 0 && node.traffic_used >= node.traffic_limit)
  )
    return false;
  if (p.deny_nodes.includes(node.id) || p.deny_inbounds.includes(inbound.id)) {
    return false;
  }
  if (inbound.restricted_relay_id)
    return (
      !inbound.restricted_unavailable &&
      p.shared_relay_ids.includes(inbound.restricted_relay_id) &&
      !p.deny_relays?.includes(inbound.restricted_relay_id)
    );
  if (!p.mode || p.mode === "all") return true;
  if (
    p.node_ids.length +
      p.tags.length +
      p.inbound_ids.length +
      p.protocols.length ===
    0
  ) {
    return false;
  }
  const nodeOk =
    (!p.require_node_id && p.node_ids.length + p.tags.length === 0) ||
    p.node_ids.includes(node.id) ||
    Boolean(node.tags?.some((tag) => p.tags.includes(tag)));
  const inboundOk =
    (!p.require_inbound_id && p.inbound_ids.length === 0) ||
    p.inbound_ids.includes(inbound.id);
  const protoOk =
    p.protocols.length === 0 || p.protocols.includes(inbound.protocol);
  return nodeOk && inboundOk && protoOk;
}

function externalNodeMatches(
  p: PolicyDraft,
  ext: ExternalNode,
  ownerId?: number,
): boolean {
  if (
    !ext.enabled ||
    ext.hidden ||
    (ext.subscription_id && p.deny_external_subs.includes(ext.subscription_id))
  )
    return false;
  if (
    ownerId &&
    ext.owner_id === ownerId &&
    (ext.scope === "shared" || ext.scope === "private")
  )
    return true;
  if (ext.scope)
    return (
      ext.scope === "shared" &&
      ext.owner_id > 0 &&
      p.shared_external_ids.includes(ext.id)
    );
  if (
    (p.external_mode === "nodes" || p.external_mode === "subscriptions") &&
    p.external_node_ids.includes(ext.id)
  )
    return true;
  if (p.external_mode === "all") return true;
  if (p.external_mode === "subscriptions") {
    return Boolean(
      ext.subscription_id && p.external_sub_ids.includes(ext.subscription_id),
    );
  }
  return false;
}

export function useMatchedRoutePreview(policy: PolicyDraft, ownerId?: number) {
  const nodes = useResource<Node[]>("nodes");
  const inbounds = useResource<Inbound[]>("inbounds");
  const external = useResource<ExternalNode[]>("external-nodes");

  return useMemo(() => {
    if (!nodes.data || !inbounds.data) return null;
    const now = Date.now();
    const byNode = new Map(nodes.data.map((n) => [n.id, n]));
    let managed = 0;
    for (const inb of inbounds.data) {
      const n = byNode.get(inb.node_id);
      if (
        n &&
        n.access_mode !== "managed_relay_only" &&
        managedInboundMatches(policy, n, inb, now)
      ) {
        managed++;
      }
    }
    let ext = 0;
    for (const e of external.data ?? []) {
      if (externalNodeMatches(policy, e, ownerId)) ext++;
    }
    return { managed, ext, total: managed + ext };
  }, [nodes.data, inbounds.data, external.data, policy, ownerId]);
}

function ipGuardActionValue(policy: PolicyDraft): string {
  if (policy.ip_burst_action !== "temp_suspend") return "alert_only";
  const mins = policy.ip_burst_minutes || 15;
  if (mins === 30 || mins === 60 || mins === 180) return `suspend_${mins}`;
  return "suspend_15";
}

export function PolicyFields({
  policy,
  set,
  ownerId,
  account = false,
  groupOnly = false,
  section = "all",
  layout = "default",
}: {
  account?: boolean;
  groupOnly?: boolean;
  ownerId?: number;
  section?: "all" | "routes" | "subscription";
  layout?: "default" | "tabbed";
  policy: PolicyDraft;
  set: (policy: PolicyDraft) => void;
}) {
  const { t } = useTranslation();
  const relays = useResource<Relay[]>("relays");
  const nodes = useResource<Node[]>("nodes");
  const inbounds = useResource<Inbound[]>("inbounds");
  const external = useResource<ExternalNode[]>("external-nodes");
  const externalSubs = useResource<ExternalSubscription[]>(
    "external-subscriptions",
  );
  const templates = useResource<SubTemplate[]>("templates");
  const exclusionCount =
    policy.deny_nodes.length +
    policy.deny_inbounds.length +
    policy.deny_external_subs.length;
  const templateOverrideCount = Object.values(policy.template_ids ?? {}).filter(
    (v) => Number(v) > 0,
  ).length;
  const [exclusionsOpen, setExclusionsOpen] = useState(exclusionCount > 0);
  const [templatesOpen, setTemplatesOpen] = useState(templateOverrideCount > 0);
  const [routeSubTab, setRouteSubTab] = useState<"allow" | "deny" | "ext">(
    "allow",
  );

  const tags = [
    ...new Set([
      ...(nodes.data ?? []).flatMap((n) => n.tags ?? []),
      ...policy.tags,
    ]),
  ];
  const hostNames = new Map(nodes.data?.map((n) => [n.id, n.name]));
  for (const id of [...policy.node_ids, ...policy.deny_nodes]) {
    if (!hostNames.has(id)) hostNames.set(id, `#${id}`);
  }
  const inboundNames = new Map(
    inbounds.data
      ?.filter((i) => !i.restricted_relay_id)
      .map((i) => [
        i.id,
        `${hostNames.get(i.node_id) ?? i.node_id} / ${i.name || i.protocol} (#${i.id})`,
      ]),
  );
  for (const id of [...policy.inbound_ids, ...policy.deny_inbounds]) {
    if (!inboundNames.has(id)) inboundNames.set(id, `#${id}`);
  }
  const subOptions: [number, string][] = useMemo(() => {
    const map = new Map<number, string>();
    for (const s of externalSubs.data ?? []) {
      if (!s.scope) map.set(s.id, `${s.name} (${s.node_count})`);
    }
    for (const id of policy.external_sub_ids) {
      if (!map.has(id)) map.set(id, `#${id}`);
    }
    return [...map];
  }, [externalSubs.data, policy.external_sub_ids]);

  const preview = useMatchedRoutePreview(policy, ownerId);

  const externalEnabled =
    policy.external_mode !== "none" || !!policy.shared_external_ids.length;
  const externalNames = new Map(external.data?.map((e) => [e.id, e.name]));
  const sourceNames = new Map(externalSubs.data?.map((s) => [s.id, s.name]));
  const lineOptions = (shared: boolean): [number, string][] =>
    (external.data ?? [])
      .filter((e) =>
        shared
          ? e.scope === "shared" && e.owner_id > 0 && e.owner_id !== ownerId
          : !e.scope,
      )
      .map((e) => [
        e.id,
        [
          e.subscription_id ? sourceNames.get(e.subscription_id) : "",
          e.alias || e.name,
          e.region,
          e.hidden ? t("externalNodes.hidden") : "",
          e.protocol,
          ...(e.tags ?? []),
        ]
          .filter(Boolean)
          .join(" · "),
      ]);
  const hasLegacy =
    subOptions.length > 0 ||
    external.data?.some((node) => !node.scope) ||
    policy.external_node_ids.length > 0 ||
    policy.external_mode === "all" ||
    policy.external_mode === "subscriptions";
  const dedicated: [number, string][] = [];
  for (const inb of inbounds.data ?? []) {
    if (!inb.restricted_relay_id) continue;
    const relay = relays.data?.find((r) => r.id === inb.restricted_relay_id);
    if (!relay) continue;
    const exits = [relay, ...(relay.backup_exits ?? [])].map(
      (r) => externalNames.get(r.exit_external_id ?? 0) || "—",
    );
    dedicated.push([
      relay.id,
      [
        relay.name,
        inb.name || inb.protocol,
        exits.join(" / "),
        inb.restricted_unavailable && t("externalNodes.relayUnavailable"),
      ]
        .filter(Boolean)
        .join(" · "),
    ]);
  }

  // Zero-accordion tabbed layout for UserForm modal
  if (layout === "tabbed") {
    return (
      <>
        {section !== "subscription" && (
          <>
            <section className="omSection userModalTightSection">
              <div className="userSummaryStrip">
                <div className="userSummaryLeft">
                  <span
                    className={`userSummaryDot ${
                      preview && preview.total === 0 ? "isWarn" : "isOk"
                    }`}
                  />
                  <span>
                    {!preview
                      ? t("loading")
                      : preview.total === 0
                        ? t("usersUI.form.previewEmpty")
                        : preview.ext > 0
                          ? t("usersUI.form.previewWithExternal", {
                              total: preview.total,
                              managed: preview.managed,
                              external: preview.ext,
                            })
                          : t("usersUI.form.previewManagedOnly", {
                              managed: preview.managed,
                            })}
                  </span>
                </div>
                <div className="userSummaryModeBtns">
                  {(["all", "filtered"] as const).map((mode) => (
                    <button
                      key={mode}
                      type="button"
                      className="omChip userMiniChip"
                      aria-pressed={policy.mode === mode}
                      onClick={() => set({ ...policy, mode })}
                    >
                      {t(
                        mode === "all"
                          ? "usersUI.form.allRoutesShort"
                          : "usersUI.form.filteredShort",
                      )}
                    </button>
                  ))}
                </div>
              </div>

              <div className="omSeg">
                <button
                  type="button"
                  aria-pressed={routeSubTab === "allow"}
                  onClick={() => setRouteSubTab("allow")}
                >
                  {t("usersUI.form.subAllow")}
                </button>
                <button
                  type="button"
                  aria-pressed={routeSubTab === "deny"}
                  onClick={() => setRouteSubTab("deny")}
                >
                  {t("usersUI.form.subDeny", { count: exclusionCount })}
                </button>
                <button
                  type="button"
                  aria-pressed={routeSubTab === "ext"}
                  onClick={() => setRouteSubTab("ext")}
                >
                  {t("usersUI.form.subExternal")}
                </button>
              </div>
            </section>

            {routeSubTab === "allow" && (
              <section className="omSection userModalTightSection">
                {policy.mode === "all" ? (
                  <div className="userAllRoutesCard">
                    <strong>
                      {t("usersUI.form.allRoutesActiveTitle", {
                        count: preview?.managed ?? 0,
                      })}
                    </strong>
                    <p>{t("usersUI.form.allRoutesActiveDesc")}</p>
                    <button
                      type="button"
                      className="omChip"
                      aria-pressed="true"
                      onClick={() => set({ ...policy, mode: "filtered" })}
                    >
                      {t("usersUI.form.switchToFiltered")}
                    </button>
                  </div>
                ) : (
                  <div className="userSubStack">
                    {nodes.error && (
                      <ErrorState error={nodes.error} retry={nodes.refetch} />
                    )}
                    {inbounds.error && (
                      <ErrorState
                        error={inbounds.error}
                        retry={inbounds.refetch}
                      />
                    )}
                    {(nodes.isPending || inbounds.isPending) && <Skeleton />}
                    <Choices
                      compact
                      title={t("hosts")}
                      values={policy.node_ids}
                      options={[...hostNames]}
                      set={(node_ids) =>
                        set({
                          ...policy,
                          node_ids,
                          require_node_id: undefined,
                        })
                      }
                    />
                    <Choices
                      compact
                      title={t("nodeTags")}
                      values={policy.tags}
                      options={tags.map((s) => [s, s])}
                      set={(nextTags) => set({ ...policy, tags: nextTags })}
                    />
                    <Choices
                      compact
                      title={t("protocol")}
                      values={policy.protocols}
                      options={protocols.map((s) => [s, t(s)])}
                      set={(nextProtos) =>
                        set({ ...policy, protocols: nextProtos })
                      }
                    />
                    <Choices
                      compact
                      title={t("policyInbounds")}
                      values={policy.inbound_ids}
                      options={[...inboundNames]}
                      set={(inbound_ids) =>
                        set({
                          ...policy,
                          inbound_ids,
                          require_inbound_id: undefined,
                        })
                      }
                    />
                    {policy.require_node_id && (
                      <Button
                        type="button"
                        className="sm"
                        onClick={() =>
                          set({ ...policy, require_node_id: undefined })
                        }
                      >
                        {t("usersUI.form.clearNodeRestriction")}
                      </Button>
                    )}
                    {policy.require_inbound_id && (
                      <Button
                        type="button"
                        className="sm"
                        onClick={() =>
                          set({ ...policy, require_inbound_id: undefined })
                        }
                      >
                        {t("usersUI.form.clearInboundRestriction")}
                      </Button>
                    )}
                  </div>
                )}
              </section>
            )}

            {routeSubTab === "deny" && (
              <section className="omSection userModalTightSection">
                <div className="userSubStack">
                  <Choices
                    compact
                    title={t("usersUI.form.denyHostsTitle")}
                    hint={t("usersUI.form.denyPriorityHint")}
                    values={policy.deny_nodes}
                    options={[...hostNames]}
                    set={(deny_nodes) => set({ ...policy, deny_nodes })}
                  />
                  <Choices
                    compact
                    title={t("usersUI.form.denyInboundsTitle")}
                    values={policy.deny_inbounds}
                    options={[...inboundNames]}
                    set={(deny_inbounds) => set({ ...policy, deny_inbounds })}
                  />
                  {account && (
                    <AirportExclusions compact policy={policy} set={set} />
                  )}
                </div>
              </section>
            )}

            {routeSubTab === "ext" && (
              <section className="omSection userModalTightSection">
                <div className="userSubStack">
                  <div className="omSwitchRow userExtSwitchBox">
                    <div>
                      <strong>
                        {t("usersUI.form.externalPrivilegeTitle")}
                      </strong>
                      <small>{t("usersUI.form.externalPrivilegeHint")}</small>
                    </div>
                    <Switch
                      role="switch"
                      aria-label={t("usersUI.form.externalPrivilegeTitle")}
                      checked={externalEnabled}
                      onChange={(e) =>
                        set({
                          ...policy,
                          external_mode: e.target.checked ? "nodes" : "none",
                          shared_external_ids: [],
                          external_node_ids: [],
                          external_sub_ids: [],
                        })
                      }
                    />
                  </div>
                  {externalEnabled && (
                    <>
                      <Choices
                        compact
                        title={t("usersUI.form.sharedDirect")}
                        options={lineOptions(true)}
                        values={policy.shared_external_ids}
                        set={(shared_external_ids) =>
                          set({ ...policy, shared_external_ids })
                        }
                      />
                      {hasLegacy && (
                        <div className="omSeg">
                          {(["nodes", "subscriptions", "all"] as const).map(
                            (mode) => (
                              <button
                                key={mode}
                                type="button"
                                aria-pressed={policy.external_mode === mode}
                                onClick={() =>
                                  set({
                                    ...policy,
                                    external_mode: mode,
                                    external_node_ids:
                                      mode === "all"
                                        ? []
                                        : policy.external_node_ids,
                                    external_sub_ids:
                                      mode === "subscriptions"
                                        ? policy.external_sub_ids
                                        : [],
                                  })
                                }
                              >
                                {t(
                                  mode === "nodes"
                                    ? "usersUI.form.externalNodes"
                                    : mode === "all"
                                      ? "usersUI.form.externalAll"
                                      : "usersUI.form.externalSubscriptions",
                                )}
                              </button>
                            ),
                          )}
                        </div>
                      )}
                      {hasLegacy && policy.external_mode !== "all" && (
                        <Choices
                          compact
                          title={t("usersUI.form.legacyNodes")}
                          options={lineOptions(false)}
                          values={policy.external_node_ids}
                          set={(external_node_ids) =>
                            set({ ...policy, external_node_ids })
                          }
                        />
                      )}
                      {policy.external_mode === "subscriptions" && (
                        <Choices
                          compact
                          title={t("externalNodes.subsTitle")}
                          values={policy.external_sub_ids}
                          options={subOptions}
                          set={(external_sub_ids) =>
                            set({ ...policy, external_sub_ids })
                          }
                        />
                      )}
                    </>
                  )}
                  <Choices
                    compact
                    title={t("usersUI.form.airportRelay")}
                    hint={t(
                      dedicated.length
                        ? "usersUI.form.relayHint"
                        : "usersUI.form.noRelay",
                    )}
                    options={dedicated}
                    values={policy.shared_relay_ids}
                    set={(shared_relay_ids) =>
                      set({ ...policy, shared_relay_ids })
                    }
                  />
                </div>
              </section>
            )}
          </>
        )}

        {section !== "routes" && (
          <>
            <section className="omSection userModalTightSection">
              <div className="omSectionHead">
                <h3>{t("usersUI.ipGuard.title")}</h3>
                <span className="omSectionDesc">
                  {(policy.max_online_ips ?? 0) > 0
                    ? t("usersUI.ipGuard.limitBadge", {
                        count: policy.max_online_ips,
                      })
                    : t("usersUI.form.ipUnlimitedShort")}
                </span>
              </div>

              <div className="omGrid2">
                <div className="omField">
                  <div className="omFieldLabel">
                    <span>{t("usersUI.ipGuard.maxOnlineIps")}</span>
                    <span className="omFieldMeta">0 = {t("unlimited")}</span>
                  </div>
                  <Input
                    type="number"
                    min={0}
                    max={1000}
                    value={policy.max_online_ips ?? 0}
                    onChange={(e) =>
                      set({
                        ...policy,
                        max_online_ips: Math.max(
                          0,
                          Number(e.target.value) || 0,
                        ),
                      })
                    }
                  />
                  <div className="userChipRow4">
                    {ipPresets.map((n) => (
                      <button
                        key={n}
                        type="button"
                        className="omChip"
                        aria-pressed={(policy.max_online_ips ?? 0) === n}
                        onClick={() => set({ ...policy, max_online_ips: n })}
                      >
                        {n === 0 ? t("unlimited") : `${n} IP`}
                      </button>
                    ))}
                  </div>
                </div>

                <div className="omField">
                  <div className="omFieldLabel">
                    <span>{t("usersUI.ipGuard.action")}</span>
                    <span className="omFieldMeta">
                      {t("usersUI.form.ipBurstTriggerHint")}
                    </span>
                  </div>
                  <Select
                    disabled={(policy.max_online_ips ?? 0) <= 0}
                    value={ipGuardActionValue(policy)}
                    onChange={(e) => {
                      const val = e.target.value;
                      if (val === "alert_only") {
                        set({ ...policy, ip_burst_action: "alert_only" });
                      } else {
                        const mins = Number(val.replace("suspend_", "")) || 15;
                        set({
                          ...policy,
                          ip_burst_action: "temp_suspend",
                          ip_burst_minutes: mins,
                        });
                      }
                    }}
                  >
                    <option value="alert_only">
                      {t("usersUI.ipGuard.alertOnly")}
                    </option>
                    <option value="suspend_15">
                      {t("usersUI.ipGuard.tempSuspend")} · 15 min
                    </option>
                    <option value="suspend_30">
                      {t("usersUI.ipGuard.tempSuspend")} · 30 min
                    </option>
                    <option value="suspend_60">
                      {t("usersUI.ipGuard.tempSuspend")} · 60 min
                    </option>
                    <option value="suspend_180">
                      {t("usersUI.ipGuard.tempSuspend")} · 3 h
                    </option>
                  </Select>
                </div>
              </div>
            </section>

            {!groupOnly && (
              <section className="omSection userModalTightSection">
                <div className="omSectionHead">
                  <h3>{t("usersUI.form.templateOverrides")}</h3>
                  <span className="omSectionDesc">
                    {templateOverrideCount > 0
                      ? t("usersUI.form.templateOverrideCount", {
                          count: templateOverrideCount,
                        })
                      : t("usersUI.form.templateDefault")}
                  </span>
                </div>

                <div className="omGrid2">
                  {structuredFormats.map((fmt) => {
                    const choices = (templates.data ?? []).filter(
                      (tpl) => tpl.format === fmt,
                    );
                    const current = policy.template_ids?.[fmt] ?? 0;
                    return (
                      <div key={fmt} className="omField">
                        <div className="omFieldLabel">
                          <span>{t(fmt)}</span>
                        </div>
                        <Select
                          value={current ? String(current) : ""}
                          onChange={(e) => {
                            const next = { ...(policy.template_ids ?? {}) };
                            const val = Number(e.target.value);
                            if (val > 0) next[fmt] = val;
                            else delete next[fmt];
                            set({ ...policy, template_ids: next });
                          }}
                        >
                          <option value="">
                            {t("usersUI.form.templateDefault")}
                          </option>
                          {choices.map((tpl) => (
                            <option key={tpl.id} value={String(tpl.id)}>
                              {tpl.name}
                              {tpl.is_default
                                ? ` (${t("defaultTemplate")})`
                                : ""}
                            </option>
                          ))}
                        </Select>
                      </div>
                    );
                  })}
                </div>
              </section>
            )}
          </>
        )}
      </>
    );
  }

  // Default layout preserved for GroupMembersModal / PolicyGroupsTab / UserBatchBar
  return (
    <>
      {section !== "subscription" && (
        <>
          {preview && (
            <output
              className={`userPolicyPreview${preview.total === 0 ? " warning" : ""}`}
              aria-live="polite"
            >
              <Sparkles size={14} aria-hidden="true" />
              <span>
                {preview.total === 0
                  ? t("usersUI.form.previewEmpty")
                  : preview.ext > 0
                    ? t("usersUI.form.previewWithExternal", {
                        total: preview.total,
                        managed: preview.managed,
                        external: preview.ext,
                      })
                    : t("usersUI.form.previewManagedOnly", {
                        managed: preview.managed,
                      })}
              </span>
            </output>
          )}

          <div className="userPolicyTrack">
            <span className="userPolicyTrackLabel">
              {t("usersUI.form.managedTrack")}
            </span>
            <fieldset
              className="segmented"
              aria-label={t("usersUI.form.policy")}
            >
              {(["all", "filtered"] as const).map((mode) => (
                <button
                  key={mode}
                  type="button"
                  aria-pressed={policy.mode === mode}
                  onClick={() => set({ ...policy, mode })}
                >
                  {t(
                    mode === "all"
                      ? "usersUI.form.allNodes"
                      : "usersUI.form.filtered",
                  )}
                </button>
              ))}
            </fieldset>
          </div>
          {(policy.mode === "filtered" || exclusionsOpen) && (
            <>
              {nodes.error && (
                <ErrorState error={nodes.error} retry={nodes.refetch} />
              )}
              {inbounds.error && (
                <ErrorState error={inbounds.error} retry={inbounds.refetch} />
              )}
              {(nodes.isPending || inbounds.isPending) && <Skeleton />}
            </>
          )}
          {policy.mode === "filtered" && (
            <>
              <Choices
                title={t("hosts")}
                values={policy.node_ids}
                options={[...hostNames]}
                set={(node_ids) =>
                  set({ ...policy, node_ids, require_node_id: undefined })
                }
              />
              <Choices
                title={t("policyInbounds")}
                values={policy.inbound_ids}
                options={[...inboundNames]}
                set={(inbound_ids) =>
                  set({ ...policy, inbound_ids, require_inbound_id: undefined })
                }
              />
              {policy.require_node_id && (
                <Button
                  onClick={() => set({ ...policy, require_node_id: undefined })}
                >
                  {t("usersUI.form.clearNodeRestriction")}
                </Button>
              )}
              {policy.require_inbound_id && (
                <Button
                  onClick={() =>
                    set({ ...policy, require_inbound_id: undefined })
                  }
                >
                  {t("usersUI.form.clearInboundRestriction")}
                </Button>
              )}
              <Choices
                title={t("nodeTags")}
                values={policy.tags}
                options={tags.map((s) => [s, s])}
                set={(nextTags) => set({ ...policy, tags: nextTags })}
              />
              <Choices
                title={t("protocol")}
                values={policy.protocols}
                options={protocols.map((s) => [s, t(s)])}
                set={(nextProtos) => set({ ...policy, protocols: nextProtos })}
              />
            </>
          )}
          <details
            className="userPolicyExclusions"
            open={exclusionsOpen}
            onToggle={(e) => setExclusionsOpen(e.currentTarget.open)}
          >
            <summary>
              {t("usersUI.form.exclusions", "Exclusion rules (blocklist)")}{" "}
              <Badge>{exclusionCount}</Badge>
            </summary>
            <Choices
              title={t("hosts")}
              values={policy.deny_nodes}
              options={[...hostNames]}
              set={(deny_nodes) => set({ ...policy, deny_nodes })}
            />
            <Choices
              title={t("policyInbounds")}
              values={policy.deny_inbounds}
              options={[...inboundNames]}
              set={(deny_inbounds) => set({ ...policy, deny_inbounds })}
            />
            {account && <AirportExclusions policy={policy} set={set} />}
          </details>
          <div className="userExternalPolicyCard">
            <Choices
              title={t("usersUI.form.airportRelay")}
              options={dedicated}
              values={policy.shared_relay_ids}
              set={(shared_relay_ids) => set({ ...policy, shared_relay_ids })}
            />
            <small className="userExternalPolicyHint">
              {t(
                dedicated.length
                  ? "usersUI.form.relayHint"
                  : "usersUI.form.noRelay",
              )}
            </small>
          </div>
          <div
            className={`userExternalPolicyCard${externalEnabled ? " enabled" : ""}`}
          >
            <div className="userExternalPolicyHead">
              <div className="userExternalPolicyTitle">
                <Lock size={14} aria-hidden="true" />
                <strong>{t("usersUI.form.externalPrivilegeTitle")}</strong>
                <Badge className={externalEnabled ? "warning" : ""}>
                  {t(
                    externalEnabled
                      ? "usersUI.form.externalEnabledBadge"
                      : "usersUI.form.externalIsolatedBadge",
                  )}
                </Badge>
              </div>
              <Switch
                role="switch"
                aria-label={t("usersUI.form.externalPrivilegeTitle")}
                checked={externalEnabled}
                onChange={(e) =>
                  set({
                    ...policy,
                    external_mode: e.target.checked ? "nodes" : "none",
                    shared_external_ids: [],
                    external_node_ids: [],
                    external_sub_ids: [],
                  })
                }
              />
            </div>
            {ownerId &&
              external.data?.some(
                (n) =>
                  n.owner_id === ownerId &&
                  ["shared", "private"].includes(n.scope),
              ) && <small>{t("usersUI.form.ownerHint")}</small>}
            <small className="userExternalPolicyHint">
              {t("usersUI.form.externalPrivilegeHint")}
            </small>
            {externalEnabled && (
              <div className="userExternalPolicyControls">
                <Choices
                  title={t("usersUI.form.sharedDirect")}
                  options={lineOptions(true)}
                  values={policy.shared_external_ids}
                  set={(shared_external_ids) =>
                    set({ ...policy, shared_external_ids })
                  }
                />
                {hasLegacy && (
                  <fieldset
                    className="segmented"
                    aria-label={t("usersUI.form.externalScope")}
                  >
                    {(["nodes", "subscriptions", "all"] as const).map(
                      (mode) => (
                        <button
                          key={mode}
                          type="button"
                          aria-pressed={policy.external_mode === mode}
                          onClick={() =>
                            set({
                              ...policy,
                              external_mode: mode,
                              external_node_ids:
                                mode === "all" ? [] : policy.external_node_ids,
                              external_sub_ids:
                                mode === "subscriptions"
                                  ? policy.external_sub_ids
                                  : [],
                            })
                          }
                        >
                          {t(
                            mode === "nodes"
                              ? "usersUI.form.externalNodes"
                              : mode === "all"
                                ? "usersUI.form.externalAll"
                                : "usersUI.form.externalSubscriptions",
                          )}
                        </button>
                      ),
                    )}
                  </fieldset>
                )}
                {hasLegacy && policy.external_mode !== "all" && (
                  <Choices
                    title={t("usersUI.form.legacyNodes")}
                    options={lineOptions(false)}
                    values={policy.external_node_ids}
                    set={(external_node_ids) =>
                      set({ ...policy, external_node_ids })
                    }
                  />
                )}
                {policy.external_mode === "subscriptions" && (
                  <Choices
                    title={t("externalNodes.subsTitle")}
                    values={policy.external_sub_ids}
                    options={subOptions}
                    set={(external_sub_ids) =>
                      set({ ...policy, external_sub_ids })
                    }
                  />
                )}
              </div>
            )}
          </div>
        </>
      )}
      {section !== "routes" && (
        <>
          <div
            className={`userExternalPolicyCard${(policy.max_online_ips ?? 0) > 0 ? " enabled" : ""}`}
          >
            <div className="userExternalPolicyHead">
              <div className="userExternalPolicyTitle">
                <Shield size={14} aria-hidden="true" />
                <strong>{t("usersUI.ipGuard.title")}</strong>
                {(policy.max_online_ips ?? 0) > 0 && (
                  <Badge className="info">
                    {t("usersUI.ipGuard.limitBadge", {
                      count: policy.max_online_ips,
                    })}
                  </Badge>
                )}
              </div>
            </div>
            <small className="userExternalPolicyHint">
              {t("usersUI.ipGuard.hint")}
            </small>
            <div className="formGrid">
              <div className="userFormField">
                <Label>
                  {t("usersUI.ipGuard.maxOnlineIps")}
                  <Input
                    type="number"
                    min={0}
                    max={1000}
                    value={policy.max_online_ips ?? 0}
                    onChange={(e) =>
                      set({
                        ...policy,
                        max_online_ips: Math.max(
                          0,
                          Number(e.target.value) || 0,
                        ),
                      })
                    }
                  />
                </Label>
              </div>
              {(policy.max_online_ips ?? 0) > 0 && (
                <>
                  <div className="userFormField">
                    <Label>
                      {t("usersUI.ipGuard.action")}
                      <Select
                        value={policy.ip_burst_action || "alert_only"}
                        onChange={(e) =>
                          set({
                            ...policy,
                            ip_burst_action: e.target.value as
                              | "alert_only"
                              | "temp_suspend",
                          })
                        }
                      >
                        <option value="alert_only">
                          {t("usersUI.ipGuard.alertOnly")}
                        </option>
                        <option value="temp_suspend">
                          {t("usersUI.ipGuard.tempSuspend")}
                        </option>
                      </Select>
                    </Label>
                  </div>
                  {policy.ip_burst_action === "temp_suspend" && (
                    <div className="userFormField">
                      <Label>
                        {t("usersUI.ipGuard.suspendMinutes")}
                        <Select
                          value={String(policy.ip_burst_minutes || 15)}
                          onChange={(e) =>
                            set({
                              ...policy,
                              ip_burst_minutes: Number(e.target.value) || 15,
                            })
                          }
                        >
                          <option value="15">15 min</option>
                          <option value="30">30 min</option>
                          <option value="60">60 min</option>
                          <option value="180">3 h</option>
                        </Select>
                      </Label>
                    </div>
                  )}
                </>
              )}
            </div>
          </div>

          {!groupOnly && (
            <details
              className="userPolicyExclusions"
              open={templatesOpen}
              onToggle={(e) => setTemplatesOpen(e.currentTarget.open)}
            >
              <summary>
                {t("usersUI.form.templateOverrides")}{" "}
                <Badge>{templateOverrideCount}</Badge>
              </summary>
              <div className="formGrid">
                {structuredFormats.map((fmt) => {
                  const choices = (templates.data ?? []).filter(
                    (tpl) => tpl.format === fmt,
                  );
                  const current = policy.template_ids?.[fmt] ?? 0;
                  return (
                    <div key={fmt} className="userFormField">
                      <Label>
                        {t(fmt)}
                        <Select
                          value={current ? String(current) : ""}
                          onChange={(e) => {
                            const next = { ...(policy.template_ids ?? {}) };
                            const val = Number(e.target.value);
                            if (val > 0) next[fmt] = val;
                            else delete next[fmt];
                            set({ ...policy, template_ids: next });
                          }}
                        >
                          <option value="">
                            {t("usersUI.form.templateDefault")}
                          </option>
                          {choices.map((tpl) => (
                            <option key={tpl.id} value={String(tpl.id)}>
                              {tpl.name}
                              {tpl.is_default
                                ? ` (${t("defaultTemplate")})`
                                : ""}
                            </option>
                          ))}
                        </Select>
                      </Label>
                    </div>
                  );
                })}
              </div>
            </details>
          )}
        </>
      )}
    </>
  );
}
