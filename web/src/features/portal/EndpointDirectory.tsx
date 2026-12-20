import {
  Braces,
  CirclePause,
  LayoutGrid,
  List,
  RotateCcw,
  SearchX,
} from "lucide-react";
import { useId, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type {
  PublicEndpoint,
  PublicSubInfo,
  StructuredSubFormat,
} from "../../api";
import { CopyButton } from "../../components/common";
import { SearchBox } from "../../components/common/ManagementTools";
import { Badge, Button, Card, Dialog } from "../../components/ui";
import { stackLabel } from "../kernels/stackLabels";
import "./directory.css";

const snippetClients = [
  ["mihomo", "importClash"],
  ["egern", "dashboard.clients.egern"],
  ["surge", "dashboard.clients.surge"],
  ["loon", "dashboard.clients.loon"],
  ["singbox", "dashboard.clients.singbox"],
] as const;

type RegionDef = {
  code: string;
  zh: string;
  en: string;
  pattern: RegExp;
};

const regions: RegionDef[] = [
  {
    code: "HK",
    zh: "香港",
    en: "Hong Kong",
    pattern: /🇭🇰|香港|hong\s*kong|\bhk\b|\bhkg\b/i,
  },
  {
    code: "TW",
    zh: "台湾",
    en: "Taiwan",
    pattern: /🇹🇼|台湾|台灣|台北|taiwan|taipei|\btw\b|\btpe\b/i,
  },
  {
    code: "JP",
    zh: "日本",
    en: "Japan",
    pattern: /🇯🇵|日本|东京|大阪|japan|tokyo|osaka|\bjp\b|\bnrt\b|\bkix\b/i,
  },
  {
    code: "SG",
    zh: "新加坡",
    en: "Singapore",
    pattern: /🇸🇬|新加坡|狮城|singapore|\bsg\b|\bsin\b/i,
  },
  {
    code: "KR",
    zh: "韩国",
    en: "Korea",
    pattern: /🇰🇷|韩国|首尔|korea|seoul|\bkr\b|\bicn\b/i,
  },
  {
    code: "US",
    zh: "美国",
    en: "United States",
    pattern:
      /🇺🇸|美国|洛杉矶|圣何塞|硅谷|西雅图|纽约|united\s*states|america|los\s*angeles|san\s*jose|seattle|dallas|chicago|\bus\b|\busa\b|\blax\b|\bsjc\b/i,
  },
  {
    code: "DE",
    zh: "德国",
    en: "Germany",
    pattern: /🇩🇪|德国|法兰克福|germany|frankfurt|\bde\b|\bfra\b/i,
  },
  {
    code: "GB",
    zh: "英国",
    en: "United Kingdom",
    pattern:
      /🇬🇧|英国|伦敦|united\s*kingdom|britain|london|\buk\b|\bgb\b|\blhr\b/i,
  },
  {
    code: "NL",
    zh: "荷兰",
    en: "Netherlands",
    pattern: /🇳🇱|荷兰|阿姆斯特丹|netherlands|amsterdam|\bnl\b|\bams\b/i,
  },
  {
    code: "FR",
    zh: "法国",
    en: "France",
    pattern: /🇫🇷|法国|巴黎|france|paris|\bfr\b|\bcdg\b/i,
  },
  {
    code: "CA",
    zh: "加拿大",
    en: "Canada",
    pattern: /🇨🇦|加拿大|多伦多|温哥华|canada|toronto|vancouver|\bca\b/i,
  },
  {
    code: "AU",
    zh: "澳大利亚",
    en: "Australia",
    pattern: /🇦🇺|澳大利亚|澳洲|悉尼|australia|sydney|\bau\b|\bsyd\b/i,
  },
];

function classifyRegion(name: string, isZh: boolean) {
  for (const r of regions) {
    if (r.pattern.test(name)) {
      return {
        code: r.code,
        tile: r.code,
        label: isZh ? r.zh : r.en,
      };
    }
  }
  return {
    code: "OTHER",
    tile: "··",
    label: isZh ? "其他地区" : "Other Regions",
  };
}

function SnippetDialog({
  endpoint,
  relay,
  onClose,
}: {
  endpoint: PublicEndpoint;
  relay: string;
  onClose: () => void;
}) {
  const { t, i18n } = useTranslation();
  const [format, setFormat] = useState<StructuredSubFormat>("mihomo");
  const clients = snippetClients.filter(([id]) =>
    endpoint.snippets?.[id]?.trim(),
  );
  const selected = clients.find(([id]) => id === format) ?? clients[0];
  if (!selected) return null;
  const rawSnippet = endpoint.snippets?.[selected[0]];
  if (!rawSnippet) return null;
  const snippet = relay
    ? rawSnippet
    : rawSnippet.replaceAll(
        "<你的前置中转名称>",
        t(
          "portalUI.relayPlaceholderToken",
          i18n.resolvedLanguage === "en-US"
            ? "<your-relay-proxy-name>"
            : "<你的前置中转名称>",
        ),
      );

  return (
    <Dialog
      title={t("portalUI.chainTitle", { name: endpoint.name })}
      onClose={onClose}
    >
      <div className="portalSnippet">
        <fieldset
          className="hostPills portalSnippetClients"
          aria-label={t("format")}
        >
          {clients.map(([id, label]) => (
            <button
              type="button"
              key={id}
              aria-pressed={id === selected[0]}
              onClick={() => setFormat(id)}
            >
              {t(label)}
            </button>
          ))}
        </fieldset>
        {!relay && <p>{t("portalUI.placeholderHint")}</p>}
        <pre dir="ltr">
          <code>{snippet}</code>
        </pre>
        <CopyButton value={snippet} label={t("portalUI.copySnippet")} />
      </div>
    </Dialog>
  );
}

function EndpointNodeCard({
  endpoint,
  relay,
  hasExternal,
  isZh,
}: {
  endpoint: PublicEndpoint;
  relay: string;
  hasExternal: boolean;
  isZh: boolean;
}) {
  const { t } = useTranslation();
  const [snippetOpen, setSnippetOpen] = useState(false);
  const region = classifyRegion(endpoint.name, isZh);
  const hasSnippets = snippetClients.some(([id]) =>
    endpoint.snippets?.[id]?.trim(),
  );

  const metaParts: string[] = [];
  if (endpoint.protocol) {
    metaParts.push(stackLabel(endpoint.protocol.toLowerCase(), t));
  }
  const transport = endpoint.transport?.trim().toLowerCase();
  if (transport && transport !== "tcp") {
    metaParts.push(stackLabel(transport, t));
  }
  const security = endpoint.security?.trim().toLowerCase();
  if (security && security !== "none") {
    metaParts.push(stackLabel(security, t));
  }
  if (endpoint.relay_required) {
    metaParts.push(t("portalUI.byoBadge"));
  } else if (endpoint.source === "relay") {
    metaParts.push(t("portalUI.relayBadge"));
  }
  for (const tag of new Set(endpoint.tags?.filter(Boolean))) {
    metaParts.push(tag);
  }
  const metaText = metaParts.join(" · ");
  const isSelfHosted = hasExternal && endpoint.source !== "external";

  return (
    <div className="portalNodeCard">
      <span className="portalNodeCC" title={region.label} aria-hidden="true">
        {region.tile}
      </span>
      <div className="portalNodeInfo">
        <div className="portalNodeTitleRow">
          <span className="portalNodeName" title={endpoint.name}>
            {endpoint.name}
          </span>
          {isSelfHosted && (
            <Badge className="portalNodeSelfBadge">
              {t("portalUI.selfHostedBadge")}
            </Badge>
          )}
        </div>
        {metaText && (
          <div className="portalNodeMeta" title={metaText}>
            {metaText}
          </div>
        )}
      </div>
      <div className="portalNodeRight">
        {hasSnippets && (
          <Button
            className="iconBtn ghost sm"
            title={t("portalUI.chain")}
            aria-label={t("portalUI.chain")}
            onClick={() => setSnippetOpen(true)}
          >
            <Braces size={13} aria-hidden="true" />
          </Button>
        )}
        {endpoint.online === true ? (
          <Badge className="online">
            <b />
            {t("online")}
          </Badge>
        ) : endpoint.online === false ? (
          <Badge className="issue">
            <b />
            {t("offline")}
          </Badge>
        ) : (
          <span
            className="portalNodeDimDot"
            title={t("portalUI.unmonitored")}
            aria-label={t("portalUI.unmonitored")}
          />
        )}
      </div>
      {snippetOpen && hasSnippets && (
        <SnippetDialog
          endpoint={endpoint}
          relay={relay}
          onClose={() => setSnippetOpen(false)}
        />
      )}
    </div>
  );
}

export function EndpointDirectory({
  endpoints,
  onlineCount,
  monitoredCount,
  relay,
  accountStatus,
}: {
  endpoints: PublicEndpoint[];
  onlineCount: number;
  monitoredCount: number;
  relay: string;
  accountStatus?: PublicSubInfo["status"];
}) {
  const { t, i18n } = useTranslation();
  const titleId = useId();
  const [query, setQuery] = useState("");
  const [filter, setFilter] = useState("all");
  const [layout, setLayout] = useState<"cards" | "grouped">("cards");
  const hasExternal = endpoints.some((ep) => ep.source === "external");
  const isZh = (i18n.resolvedLanguage ?? i18n.language).startsWith("zh");

  const filterOptions = useMemo(() => {
    const opts: { id: string; label: string; count: number }[] = [
      { id: "all", label: t("hostsUI.all"), count: endpoints.length },
    ];
    if (monitoredCount > 0) {
      opts.push({
        id: "online",
        label: t("portalUI.onlineOnly"),
        count: onlineCount,
      });
    }
    const hasByo = endpoints.some((endpoint) => endpoint.relay_required);
    if (hasExternal) {
      const managedCount = endpoints.filter(
        (ep) => ep.source !== "external",
      ).length;
      if (managedCount > 0) {
        opts.push({
          id: "managed",
          label: t("portalUI.managedFilter"),
          count: managedCount,
        });
      }
      const subCounts = new Map<string, number>();
      let looseExternal = 0;
      for (const ep of endpoints) {
        if (ep.source !== "external") continue;
        if (ep.subscription_name) {
          subCounts.set(
            ep.subscription_name,
            (subCounts.get(ep.subscription_name) ?? 0) + 1,
          );
        } else {
          looseExternal++;
        }
      }
      for (const [subName, cnt] of subCounts) {
        opts.push({ id: `sub:${subName}`, label: subName, count: cnt });
      }
      if (looseExternal > 0) {
        opts.push({
          id: "external-other",
          label: t("portalUI.externalFilter"),
          count: looseExternal,
        });
      }
    }
    if (hasByo) {
      opts.push({
        id: "direct",
        label: t("portalUI.directFilter"),
        count: endpoints.filter((ep) => !ep.relay_required).length,
      });
      opts.push({
        id: "byo",
        label: t("portalUI.byoFilter"),
        count: endpoints.filter((ep) => ep.relay_required).length,
      });
    }
    return opts;
  }, [endpoints, hasExternal, monitoredCount, onlineCount, t]);

  const activeFilter = filterOptions.some((o) => o.id === filter)
    ? filter
    : "all";
  const needle = query.trim().toLocaleLowerCase();
  const matches = useMemo(
    () =>
      endpoints.filter((endpoint) => {
        if (activeFilter === "online" && !endpoint.online) return false;
        if (activeFilter === "managed" && endpoint.source === "external")
          return false;
        if (
          activeFilter === "external-other" &&
          !(endpoint.source === "external" && !endpoint.subscription_name)
        )
          return false;
        if (activeFilter.startsWith("sub:")) {
          const want = activeFilter.slice(4);
          if (
            endpoint.source !== "external" ||
            endpoint.subscription_name !== want
          )
            return false;
        }
        if (activeFilter === "direct" && endpoint.relay_required) return false;
        if (activeFilter === "byo" && !endpoint.relay_required) return false;
        if (!needle) return true;
        const reg = classifyRegion(endpoint.name, isZh);
        return [
          endpoint.name,
          reg.label,
          reg.code,
          endpoint.subscription_name ?? "",
          ...[
            endpoint.protocol,
            endpoint.transport,
            endpoint.security,
          ].flatMap((value) =>
            value ? [value, stackLabel(value.trim().toLowerCase(), t)] : [],
          ),
          ...(endpoint.tags ?? []),
        ].some((value) => value.toLocaleLowerCase().includes(needle));
      }),
    [endpoints, activeFilter, needle, isZh, t],
  );

  const groupedMatches = useMemo(() => {
    const groups = new Map<
      string,
      { code: string; label: string; items: PublicEndpoint[] }
    >();
    for (const ep of matches) {
      const { code, label } = classifyRegion(ep.name, isZh);
      const existing = groups.get(code);
      if (existing) existing.items.push(ep);
      else groups.set(code, { code, label, items: [ep] });
    }
    const order = [...regions.map((r) => r.code), "OTHER"];
    return [...groups.values()].sort(
      (a, b) => order.indexOf(a.code) - order.indexOf(b.code),
    );
  }, [matches, isZh]);

  if (!endpoints.length && accountStatus && accountStatus !== "active") {
    return (
      <section className="portalDirectory" aria-labelledby={titleId}>
        <header className="portalDirectoryTitle">
          <h2 id={titleId}>{t("endpoints")}</h2>
        </header>
        <Card className="empty">
          <CirclePause aria-hidden="true" />
          <h3>
            {t(
              "portalUI.inactiveEndpointsTitle",
              "Nodes are unavailable for this subscription",
            )}
          </h3>
          <p>
            {t(
              `portalUI.inactiveReasons.${accountStatus}`,
              t("inactiveNotice", { status: t(accountStatus) }),
            )}
          </p>
        </Card>
      </section>
    );
  }

  return (
    <section className="portalDirectory" aria-labelledby={titleId}>
      <header className="portalDirectoryToolbar">
        <div className="portalDirectoryTitle">
          <h2 id={titleId}>{t("endpoints")}</h2>
          <Badge className="mono">{endpoints.length}</Badge>
          {monitoredCount > 0 && (
            <Badge className="online">
              <b />
              {t("portalUI.onlineTotal", {
                online: onlineCount,
                total: monitoredCount,
              })}
            </Badge>
          )}
        </div>
        <div className="portalDirectoryActions">
          <SearchBox
            value={query}
            onChange={setQuery}
            label={t("portalUI.search")}
          />
          {endpoints.length > 3 && (
            <fieldset
              className="segmented portalLayoutSwitch"
              aria-label={t("portalUI.viewMode")}
            >
              <button
                type="button"
                aria-pressed={layout === "cards"}
                title={t("portalUI.cardView")}
                onClick={() => setLayout("cards")}
              >
                <LayoutGrid size={13} aria-hidden="true" />
                <span>{t("portalUI.cardView")}</span>
              </button>
              <button
                type="button"
                aria-pressed={layout === "grouped"}
                title={t("portalUI.groupedView")}
                onClick={() => setLayout("grouped")}
              >
                <List size={13} aria-hidden="true" />
                <span>{t("portalUI.groupedView")}</span>
              </button>
            </fieldset>
          )}
        </div>
      </header>

      {filterOptions.length > 1 && (
        <fieldset
          className="portalDirectoryChips"
          aria-label={t("portalUI.filters")}
        >
          {filterOptions.map(({ id, label, count }) => {
            const active = activeFilter === id;
            return (
              <button
                type="button"
                key={id}
                className={
                  active ? "portalFilterChip active" : "portalFilterChip"
                }
                aria-pressed={active}
                onClick={() => setFilter(id)}
              >
                <span>{label}</span>
                <span className="portalFilterChipCount mono">{count}</span>
              </button>
            );
          })}
        </fieldset>
      )}

      {matches.length ? (
        layout === "grouped" ? (
          <div className="portalRegionSections">
            {groupedMatches.map((group) => (
              <div key={group.code} className="portalRegionSection">
                <div className="portalRegionHeading">
                  <span>{group.label}</span>
                  <em className="mono">{group.items.length}</em>
                  <hr />
                </div>
                <div className="portalNodeGrid">
                  {group.items.map((endpoint) => (
                    <EndpointNodeCard
                      key={JSON.stringify([
                        endpoint.name,
                        endpoint.protocol,
                        endpoint.uri,
                        endpoint.source,
                      ])}
                      endpoint={endpoint}
                      relay={relay}
                      hasExternal={hasExternal}
                      isZh={isZh}
                    />
                  ))}
                </div>
              </div>
            ))}
          </div>
        ) : (
          <div className="portalNodeGrid">
            {matches.map((endpoint) => (
              <EndpointNodeCard
                key={JSON.stringify([
                  endpoint.name,
                  endpoint.protocol,
                  endpoint.uri,
                  endpoint.source,
                ])}
                endpoint={endpoint}
                relay={relay}
                hasExternal={hasExternal}
                isZh={isZh}
              />
            ))}
          </div>
        )
      ) : (
        <div className="portalEmptyInline">
          <SearchX size={15} aria-hidden="true" />
          <span>
            <strong>
              {t(endpoints.length ? "portalUI.noMatches" : "noEndpoints")}
            </strong>
            {" · "}
            {t(
              endpoints.length
                ? "portalUI.noMatchesHint"
                : "portalUI.noNodesHint",
            )}
          </span>
          {Boolean(query || activeFilter !== "all") && (
            <Button
              className="sm"
              onClick={() => {
                setQuery("");
                setFilter("all");
              }}
            >
              <RotateCcw size={13} aria-hidden="true" />
              {t("usersUI.clear")}
            </Button>
          )}
        </div>
      )}
    </section>
  );
}
