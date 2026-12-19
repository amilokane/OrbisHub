import {
  Braces,
  ChevronDown,
  CirclePause,
  LayoutGrid,
  List,
  QrCode,
  RotateCcw,
  SearchX,
  ShieldCheck,
} from "lucide-react";
import { useId, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type {
  PublicEndpoint,
  PublicSubInfo,
  StructuredSubFormat,
} from "../../api";
import { CopyButton, StatusBadge } from "../../components/common";
import { SearchBox } from "../../components/common/ManagementTools";
import { QRCodeSvg } from "../../components/common/QRCodeSvg";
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
  flag: string;
  zh: string;
  en: string;
  pattern: RegExp;
};

const regions: RegionDef[] = [
  {
    code: "HK",
    flag: "🇭🇰",
    zh: "香港",
    en: "Hong Kong",
    pattern: /🇭🇰|香港|hong\s*kong|\bhk\b|\bhkg\b/i,
  },
  {
    code: "TW",
    flag: "🇹🇼",
    zh: "台湾",
    en: "Taiwan",
    pattern: /🇹🇼|台湾|台灣|台北|taiwan|taipei|\btw\b|\btpe\b/i,
  },
  {
    code: "JP",
    flag: "🇯🇵",
    zh: "日本",
    en: "Japan",
    pattern: /🇯🇵|日本|东京|大阪|japan|tokyo|osaka|\bjp\b|\bnrt\b|\bkix\b/i,
  },
  {
    code: "SG",
    flag: "🇸🇬",
    zh: "新加坡",
    en: "Singapore",
    pattern: /🇸🇬|新加坡|狮城|singapore|\bsg\b|\bsin\b/i,
  },
  {
    code: "KR",
    flag: "🇰🇷",
    zh: "韩国",
    en: "Korea",
    pattern: /🇰🇷|韩国|首尔|korea|seoul|\bkr\b|\bicn\b/i,
  },
  {
    code: "US",
    flag: "🇺🇸",
    zh: "美国",
    en: "United States",
    pattern:
      /🇺🇸|美国|洛杉矶|圣何塞|硅谷|西雅图|纽约|united\s*states|america|los\s*angeles|san\s*jose|seattle|dallas|chicago|\bus\b|\busa\b|\blax\b|\bsjc\b/i,
  },
  {
    code: "DE",
    flag: "🇩🇪",
    zh: "德国",
    en: "Germany",
    pattern: /🇩🇪|德国|法兰克福|germany|frankfurt|\bde\b|\bfra\b/i,
  },
  {
    code: "GB",
    flag: "🇬🇧",
    zh: "英国",
    en: "United Kingdom",
    pattern:
      /🇬🇧|英国|伦敦|united\s*kingdom|britain|london|\buk\b|\bgb\b|\blhr\b/i,
  },
  {
    code: "NL",
    flag: "🇳🇱",
    zh: "荷兰",
    en: "Netherlands",
    pattern: /🇳🇱|荷兰|阿姆斯特丹|netherlands|amsterdam|\bnl\b|\bams\b/i,
  },
  {
    code: "FR",
    flag: "🇫🇷",
    zh: "法国",
    en: "France",
    pattern: /🇫🇷|法国|巴黎|france|paris|\bfr\b|\bcdg\b/i,
  },
  {
    code: "CA",
    flag: "🇨🇦",
    zh: "加拿大",
    en: "Canada",
    pattern: /🇨🇦|加拿大|多伦多|温哥华|canada|toronto|vancouver|\bca\b/i,
  },
  {
    code: "AU",
    flag: "🇦🇺",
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
        label: `${r.flag} ${isZh ? r.zh : r.en}`,
      };
    }
  }
  return {
    code: "OTHER",
    label: isZh ? "🌐 其他地区" : "🌐 Other Regions",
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

function EndpointBadges({
  endpoint,
  showAccess,
}: {
  endpoint: PublicEndpoint;
  showAccess: boolean;
}) {
  const { t } = useTranslation();
  const { protocol, tags } = endpoint;
  const transport = endpoint.transport?.trim().toLowerCase();
  const security = endpoint.security?.trim().toLowerCase();
  return (
    <>
      {endpoint.relay_required ? (
        <>
          <Badge className="portalByoBadge">{t("portalUI.byoBadge")}</Badge>
          {endpoint.block_cn_inbound && (
            <Badge className="portalRestrictedBadge">
              <ShieldCheck size={12} aria-hidden="true" />
              {t("portalUI.blockCnBadge")}
            </Badge>
          )}
        </>
      ) : endpoint.source === "relay" ? (
        <Badge className="portalRelayBadge">{t("portalUI.relayBadge")}</Badge>
      ) : endpoint.source === "external" ? (
        endpoint.subscription_name && (
          <Badge>{endpoint.subscription_name}</Badge>
        )
      ) : (
        showAccess && <Badge>{t("portalUI.directBadge")}</Badge>
      )}
      {protocol && <Badge>{stackLabel(protocol.toLowerCase(), t)}</Badge>}
      {transport && transport !== "tcp" && (
        <Badge>{stackLabel(transport, t)}</Badge>
      )}
      {security && security !== "none" && (
        <Badge>{stackLabel(security, t)}</Badge>
      )}
      {Array.from(new Set(tags?.filter(Boolean)), (tag) => (
        <Badge key={tag}>{tag}</Badge>
      ))}
    </>
  );
}

function EndpointCard({
  endpoint,
  relay,
  showAccess,
}: {
  endpoint: PublicEndpoint;
  relay: string;
  showAccess: boolean;
}) {
  const { t } = useTranslation();
  const [dialog, setDialog] = useState<"qr" | "snippet" | null>(null);
  const { name, uri } = endpoint;
  const hasSnippets = snippetClients.some(([id]) =>
    endpoint.snippets?.[id]?.trim(),
  );

  return (
    <Card className="portalEndpoint">
      <div className="portalEndpointHead">
        <h3>{name}</h3>
        <StatusBadge online={endpoint.online} />
      </div>
      <div className="portalEndpointTags">
        <EndpointBadges endpoint={endpoint} showAccess={showAccess} />
      </div>
      {endpoint.relay_required && !relay && (
        <p className="portalEndpointHint">
          {t(
            endpoint.block_cn_inbound
              ? "portalUI.byoHint"
              : "portalUI.relayHint",
          )}
        </p>
      )}
      <div className="portalEndpointActions compactActions">
        {uri?.trim() ? (
          <>
            <CopyButton value={uri} label={t("copyLink")} />
            <Button
              onClick={() => setDialog("qr")}
              aria-label={t("externalNodes.showQr", { name })}
            >
              <QrCode size={14} aria-hidden="true" />
              {t("portalUI.qr")}
            </Button>
          </>
        ) : (
          <small>{t("portalUI.subscriptionOnly")}</small>
        )}
        {hasSnippets && (
          <Button onClick={() => setDialog("snippet")}>
            <Braces size={14} aria-hidden="true" />
            {t("portalUI.chain")}
          </Button>
        )}
      </div>
      {dialog === "qr" && uri && (
        <Dialog title={name} onClose={() => setDialog(null)}>
          <div className="portalEndpointQr">
            <QRCodeSvg value={uri} />
            <CopyButton value={uri} label={t("copyLink")} />
          </div>
        </Dialog>
      )}
      {dialog === "snippet" && hasSnippets && (
        <SnippetDialog
          endpoint={endpoint}
          relay={relay}
          onClose={() => setDialog(null)}
        />
      )}
    </Card>
  );
}

function EndpointCompactRow({
  endpoint,
  relay,
  showAccess,
}: {
  endpoint: PublicEndpoint;
  relay: string;
  showAccess: boolean;
}) {
  const { t } = useTranslation();
  const [dialog, setDialog] = useState<"qr" | "snippet" | null>(null);
  const { name, uri, online } = endpoint;
  const hasSnippets = snippetClients.some(([id]) =>
    endpoint.snippets?.[id]?.trim(),
  );

  return (
    <li className="portalCompactRow">
      <span
        className={`portalCompactDot${online === true ? " online" : online === false ? " offline" : ""}`}
        title={
          online === null
            ? t("portalUI.unmonitored")
            : t(online ? "online" : "offline")
        }
      />
      <strong className="portalCompactName">{name}</strong>
      <div className="portalCompactBadges">
        <EndpointBadges endpoint={endpoint} showAccess={showAccess} />
      </div>
      <div className="portalCompactActions">
        {uri?.trim() ? (
          <>
            <CopyButton value={uri} className="sm" label={t("copy")} />
            <Button
              className="iconBtn sm"
              onClick={() => setDialog("qr")}
              title={t("portalUI.qr")}
              aria-label={t("externalNodes.showQr", { name })}
            >
              <QrCode size={14} aria-hidden="true" />
            </Button>
          </>
        ) : (
          <small className="portalCompactSubOnly">
            {t("portalUI.subscriptionOnly")}
          </small>
        )}
        {hasSnippets && (
          <Button
            className="iconBtn sm"
            onClick={() => setDialog("snippet")}
            title={t("portalUI.chain")}
            aria-label={t("portalUI.chain")}
          >
            <Braces size={14} aria-hidden="true" />
          </Button>
        )}
      </div>
      {dialog === "qr" && uri && (
        <Dialog title={name} onClose={() => setDialog(null)}>
          <div className="portalEndpointQr">
            <QRCodeSvg value={uri} />
            <CopyButton value={uri} label={t("copyLink")} />
          </div>
        </Dialog>
      )}
      {dialog === "snippet" && hasSnippets && (
        <SnippetDialog
          endpoint={endpoint}
          relay={relay}
          onClose={() => setDialog(null)}
        />
      )}
    </li>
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
  const hasExternal = endpoints.some((ep) => ep.source === "external");
  const preferGrouped = hasExternal || endpoints.length > 6;
  const [layoutOverride, setLayoutOverride] = useState<
    "grouped" | "cards" | null
  >(null);
  const layout = layoutOverride ?? (preferGrouped ? "grouped" : "cards");

  const filterOptions = useMemo(() => {
    const opts: { id: string; label: string }[] = [
      { id: "all", label: t("hostsUI.all") },
    ];
    if (monitoredCount > 0) {
      opts.push({ id: "online", label: t("portalUI.onlineOnly") });
    }
    const hasByo = endpoints.some((endpoint) => endpoint.relay_required);
    if (hasExternal) {
      const managedCount = endpoints.filter(
        (ep) => ep.source !== "external",
      ).length;
      if (managedCount > 0) {
        opts.push({
          id: "managed",
          label: `${t("portalUI.managedFilter")} (${managedCount})`,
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
        opts.push({ id: `sub:${subName}`, label: `${subName} (${cnt})` });
      }
      if (looseExternal > 0) {
        opts.push({
          id: "external-other",
          label: `${t("portalUI.externalFilter")} (${looseExternal})`,
        });
      }
    }
    if (hasByo) {
      opts.push({ id: "direct", label: t("portalUI.directFilter") });
      opts.push({ id: "byo", label: t("portalUI.byoFilter") });
    }
    return opts;
  }, [endpoints, hasExternal, monitoredCount, t]);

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
        return (
          !needle ||
          [
            endpoint.name,
            endpoint.subscription_name ?? "",
            ...[
              endpoint.protocol,
              endpoint.transport,
              endpoint.security,
            ].flatMap((value) =>
              value ? [value, stackLabel(value.trim().toLowerCase(), t)] : [],
            ),
            ...(endpoint.tags ?? []),
          ].some((value) => value.toLocaleLowerCase().includes(needle))
        );
      }),
    [endpoints, activeFilter, needle, t],
  );

  const isZh = (i18n.resolvedLanguage ?? i18n.language).startsWith("zh");
  const groupedMatches = useMemo(() => {
    const groups = new Map<
      string,
      { code: string; label: string; items: PublicEndpoint[] }
    >();
    for (const ep of matches) {
      const reg = classifyRegion(ep.name, isZh);
      const existing = groups.get(reg.code);
      if (existing) existing.items.push(ep);
      else groups.set(reg.code, { ...reg, items: [ep] });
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

  const hasByo = endpoints.some((endpoint) => endpoint.relay_required);
  const showAccess =
    hasByo || endpoints.some((endpoint) => endpoint.source === "relay");
  const uris = matches
    .map((endpoint) => endpoint.uri?.trim())
    .filter(Boolean)
    .join("\n");

  return (
    <section className="portalDirectory" aria-labelledby={titleId}>
      <header className="portalDirectoryToolbar">
        <div className="portalDirectoryTitle">
          <h2 id={titleId}>{t("endpoints")}</h2>
          <Badge>{endpoints.length}</Badge>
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
                aria-pressed={layout === "grouped"}
                title={t("portalUI.groupedView")}
                onClick={() => setLayoutOverride("grouped")}
              >
                <List size={14} aria-hidden="true" />
                <span>{t("portalUI.groupedView")}</span>
              </button>
              <button
                type="button"
                aria-pressed={layout === "cards"}
                title={t("portalUI.cardView")}
                onClick={() => setLayoutOverride("cards")}
              >
                <LayoutGrid size={14} aria-hidden="true" />
                <span>{t("portalUI.cardView")}</span>
              </button>
            </fieldset>
          )}
          {uris && (
            <CopyButton
              value={uris}
              label={t("portalUI.copyAllUris", "Copy all node URIs")}
            />
          )}
        </div>
      </header>
      {filterOptions.length > 1 && (
        <fieldset
          className="hostPills portalDirectoryFilters"
          aria-label={t("portalUI.filters")}
        >
          {filterOptions.map(({ id, label }) => (
            <button
              type="button"
              key={id}
              aria-pressed={activeFilter === id}
              onClick={() => setFilter(id)}
            >
              {label}
            </button>
          ))}
        </fieldset>
      )}
      {matches.length ? (
        layout === "grouped" ? (
          <div className="portalRegionGroups">
            {groupedMatches.map((group) => (
              <details key={group.code} className="portalRegionGroup" open>
                <summary className="portalRegionHeader">
                  <span className="portalRegionTitle">
                    <strong>{group.label}</strong>
                    <Badge>{group.items.length}</Badge>
                  </span>
                  <ChevronDown size={15} aria-hidden="true" />
                </summary>
                <ul className="portalCompactList">
                  {group.items.map((endpoint) => (
                    <EndpointCompactRow
                      key={JSON.stringify([
                        endpoint.name,
                        endpoint.protocol,
                        endpoint.uri,
                        endpoint.source,
                      ])}
                      endpoint={endpoint}
                      relay={relay}
                      showAccess={showAccess}
                    />
                  ))}
                </ul>
              </details>
            ))}
          </div>
        ) : (
          <div className="portalEndpointGrid">
            {matches.map((endpoint) => (
              <EndpointCard
                key={JSON.stringify([
                  endpoint.name,
                  endpoint.protocol,
                  endpoint.uri,
                  endpoint.source,
                ])}
                endpoint={endpoint}
                relay={relay}
                showAccess={showAccess}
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
