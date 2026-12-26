import { useMutation } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import {
  Filter,
  History,
  Pencil,
  Plus,
  QrCode,
  RefreshCw,
  Rss,
  Star,
  Trash2,
  Users,
} from "lucide-react";
import { memo, useCallback, useEffect, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { toast } from "sonner";
import {
  ApiError,
  type ExternalNode,
  type ExternalSubscription,
  type ExternalSubscriptionSyncResult,
  api,
  bytes,
  client,
  useResource,
} from "../../api";
import {
  ConfirmDialog,
  CopyButton,
  EmptyState,
  ErrorState,
  TrafficBar,
} from "../../components/common";
import { SearchBox } from "../../components/common/ManagementTools";
import { QRCodeSvg } from "../../components/common/QRCodeSvg";
import {
  Badge,
  Button,
  Card,
  Dialog,
  Select,
  Skeleton,
  Switch,
} from "../../components/ui";
import { relativeTime } from "../../relativeTime";
import { stackLabel } from "../kernels/stackLabels";
import { AccessBadge } from "./ExternalAccessFields";
import { ExternalNodeFormModal } from "./ExternalNodeFormModal";
import { ExternalSubscriptionModal } from "./ExternalSubscriptionModal";
import { ImportExternalModal } from "./ImportExternalModal";
import { hostPort, invalidateExternalNodes, protocols } from "./model";
import "./external.css";

type Modal =
  | { kind: "import" | "batchDelete" }
  | { kind: "edit" | "delete" | "qr"; item: ExternalNode }
  | { kind: "editSub" | "deleteSub"; sub: ExternalSubscription };

function formatIntervalLabel(mins: number, t: TFunction) {
  if (mins <= 0) return t("externalNodes.intervalManual");
  if (mins % 60 === 0)
    return t("externalNodes.intervalHours", { h: mins / 60 });
  return t("externalNodes.intervalMinutes", { m: mins });
}

const SubscriptionCard = memo(function SubscriptionCard({
  sub,
  activeFilter,
  onToggleFilter,
  open,
}: {
  sub: ExternalSubscription;
  activeFilter: boolean;
  onToggleFilter: (id: number) => void;
  open: (modal: Modal) => void;
}) {
  const { t, i18n } = useTranslation();
  const [access, setAccess] = useState(false);
  const [versions, setVersions] = useState(false);
  const [review, setReview] = useState<ExternalSubscriptionSyncResult>();
  const sync = useMutation({
    mutationFn: () =>
      api<ExternalSubscriptionSyncResult>(
        `external-subscriptions/${sub.id}/sync?review=1`,
        "POST",
      ),
    onSuccess: async (res) => {
      await invalidateExternalNodes();
      if (res.preview_token) setReview(res);
      else if (res.subscription.last_error)
        toast.warning(res.subscription.last_error);
      else
        toast.success(
          res.changes
            ? t("externalNodes.syncDiff", {
                ...res.changes,
                removed: res.changes.removed.length,
              })
            : t("externalNodes.subSynced", { n: res.synced }),
        );
    },
    onError: async (e) => {
      await invalidateExternalNodes();
      toast.error(e.message);
    },
  });
  const toggle = useMutation({
    mutationFn: (enabled: boolean) =>
      api<ExternalSubscription>(`external-subscriptions/${sub.id}`, "PUT", {
        enabled,
      }),
    onSuccess: (updated) => {
      client.setQueryData<ExternalSubscription[]>(
        ["external-subscriptions"],
        (old) => old?.map((s) => (s.id === sub.id ? updated : s)),
      );
      return invalidateExternalNodes();
    },
    onError: (e) =>
      toast.error(t("management.changeError", { reason: e.message })),
  });
  const enabled = toggle.isPending ? toggle.variables : sub.enabled;
  const usedBytes = (sub.upload_bytes || 0) + (sub.download_bytes || 0);
  const hasTraffic = sub.total_bytes > 0;
  const expireText =
    sub.expire_at > 0
      ? new Date(sub.expire_at * 1000).toLocaleDateString(i18n.language)
      : "";

  return (
    <Card
      className={`externalSubCard${activeFilter ? " externalSubCardActive" : ""}${!enabled ? " isDisabled" : ""}`}
    >
      <div className="externalIdentity">
        <span
          className={`statusDot${enabled ? " externalEnabled" : ""}`}
          role="img"
          aria-label={t(enabled ? "enabled" : "disabled")}
          title={t(enabled ? "enabled" : "disabled")}
        />
        <strong>{sub.name}</strong>
        <Badge>{t("externalNodes.subNodeCount", { n: sub.node_count })}</Badge>
      </div>
      <div className="externalSubMeta">
        <AccessBadge access={sub} />
        <span>{formatIntervalLabel(sub.sync_interval_minutes, t)}</span>
        <span>
          {sub.last_synced_at > 0
            ? t("externalNodes.subLastSynced", {
                time: relativeTime(sub.last_synced_at * 1000, i18n.language),
              })
            : t("externalNodes.subNeverSynced")}
        </span>
        {expireText && (
          <span>{t("externalNodes.subExpire", { date: expireText })}</span>
        )}
      </div>
      {hasTraffic && (
        <div className="externalSubTraffic">
          <div className="externalSubTrafficRow">
            <span>
              {t("externalNodes.subTraffic", {
                used: bytes(usedBytes),
                total: bytes(sub.total_bytes),
              })}
            </span>
          </div>
          <TrafficBar
            value={usedBytes}
            max={sub.total_bytes}
            size="sm"
            label={sub.name}
          />
        </div>
      )}
      {!!sub.tags?.length && (
        <div className="externalTags">
          {sub.tags.map((tag) => (
            <Badge key={tag}>{tag}</Badge>
          ))}
        </div>
      )}
      {access && <SourceAccess sub={sub} onClose={() => setAccess(false)} />}
      {versions && (
        <SourceVersions
          sub={sub}
          onClose={() => setVersions(false)}
          onPreview={(res) => {
            setVersions(false);
            setReview(res);
          }}
        />
      )}
      {review && (
        <ReviewChanges review={review} onClose={() => setReview(undefined)} />
      )}
      {sub.last_error && (
        <p className="externalSubError" role="alert">
          {sub.review_pending
            ? t("externalNodes.reviewPending")
            : sub.last_error}
        </p>
      )}
      <div className="compactActions inboundActions">
        <Button
          disabled={sync.isPending}
          onClick={() => sync.mutate()}
          title={t("externalNodes.syncNow")}
        >
          <RefreshCw
            size={14}
            className={sync.isPending ? "externalSpin" : undefined}
          />
          {t("externalNodes.syncNow")}
        </Button>
        <Button
          className={activeFilter ? "primary" : undefined}
          onClick={() => onToggleFilter(sub.id)}
        >
          <Filter size={14} />
          {t(
            activeFilter
              ? "externalNodes.subShowingNodes"
              : "externalNodes.subFilterNodes",
          )}
        </Button>
        <Button
          title={t("externalNodes.access")}
          aria-label={t("externalNodes.access")}
          onClick={() => setAccess(true)}
        >
          <Users size={15} />
        </Button>
        <Button
          aria-label={t("externalNodes.history")}
          title={t("externalNodes.history")}
          onClick={() => setVersions(true)}
        >
          <History size={15} />
        </Button>
        <Button
          title={t("management.editNamed", { name: sub.name })}
          aria-label={t("management.editNamed", { name: sub.name })}
          onClick={() => open({ kind: "editSub", sub })}
        >
          <Pencil size={14} />
        </Button>
        <Button
          title={t("management.deleteNamed", { name: sub.name })}
          aria-label={t("management.deleteNamed", { name: sub.name })}
          onClick={() => open({ kind: "deleteSub", sub })}
        >
          <Trash2 size={14} />
        </Button>
        <Switch
          role="switch"
          aria-label={t("management.enableNamed", { name: sub.name })}
          checked={enabled}
          disabled={toggle.isPending}
          onChange={(e) => toggle.mutate(e.target.checked)}
        />
      </div>
    </Card>
  );
});

const ExternalCard = memo(function ExternalCard({
  item,
  subName,
  selected,
  onToggleSelect,
  open,
}: {
  item: ExternalNode;
  subName?: string;
  selected: boolean;
  onToggleSelect: (id: number) => void;
  open: (modal: Modal) => void;
}) {
  const { t } = useTranslation();
  const toggle = useMutation({
    mutationFn: (enabled: boolean) =>
      api<ExternalNode>(`external-nodes/${item.id}`, "PUT", { enabled }),
    onSuccess: (updated) => {
      client.setQueryData<ExternalNode[]>(["external-nodes"], (old) =>
        old?.map((n) => (n.id === item.id ? updated : n)),
      );
      return invalidateExternalNodes();
    },
    onError: (e) =>
      toast.error(t("management.changeError", { reason: e.message })),
  });
  const enabled = toggle.isPending ? toggle.variables : item.enabled;
  const favorite = useMutation({
    mutationFn: () =>
      api(`external-nodes/${item.id}`, "PUT", {
        favorite: !item.favorite,
        updated_at: item.updated_at,
      }),
    onSuccess: invalidateExternalNodes,
    onError: (e) => toast.error(e.message),
  });
  const qr = t("externalNodes.showQr", { name: item.name });
  const edit = t("management.editNamed", { name: item.name });
  const remove = t("management.deleteNamed", { name: item.name });
  return (
    <Card
      className={`externalCard${selected ? " externalCardSelected" : ""}${!enabled ? " isDisabled" : ""}`}
    >
      <div className="externalIdentity">
        <input
          type="checkbox"
          className="externalCheckbox"
          aria-label={t("externalNodes.selectNode", { name: item.name })}
          checked={selected}
          onChange={() => onToggleSelect(item.id)}
        />
        <span
          className={`statusDot${enabled ? " externalEnabled" : ""}`}
          role="img"
          aria-label={t(enabled ? "enabled" : "disabled")}
          title={t(enabled ? "enabled" : "disabled")}
        />
        <strong title={item.name}>{item.alias || item.name}</strong>
        {item.hidden && <Badge>{t("externalNodes.hidden")}</Badge>}
        <Button
          className="iconBtn ghost"
          aria-pressed={!!item.favorite}
          aria-label={t("externalNodes.favorite")}
          disabled={favorite.isPending}
          onClick={() => favorite.mutate()}
        >
          <Star size={15} fill={item.favorite ? "currentColor" : "none"} />
        </Button>
        <Badge>{stackLabel(item.protocol, t)}</Badge>
      </div>
      {!item.subscription_id && (
        <div className="externalTags">
          <AccessBadge access={item} />
        </div>
      )}
      <code className="fingerprint">{hostPort(item.host, item.port)}</code>
      {(subName || !!item.tags?.length) && (
        <div className="externalTags">
          {subName && <Badge>{subName}</Badge>}
          {item.tags?.map((tag) => (
            <Badge key={tag}>{tag}</Badge>
          ))}
        </div>
      )}
      <div className="compactActions inboundActions">
        {item.raw_uri && (
          <>
            <CopyButton value={item.raw_uri} label={t("copyLink")} />
            <Button
              title={qr}
              aria-label={qr}
              onClick={() => open({ kind: "qr", item })}
            >
              <QrCode size={14} />
            </Button>
          </>
        )}
        <Button
          title={edit}
          aria-label={edit}
          disabled={toggle.isPending}
          onClick={() => open({ kind: "edit", item })}
        >
          <Pencil size={14} />
        </Button>
        <Button
          title={remove}
          aria-label={remove}
          disabled={toggle.isPending}
          onClick={() => open({ kind: "delete", item })}
        >
          <Trash2 size={14} />
        </Button>
        <Switch
          role="switch"
          aria-label={t("management.enableNamed", { name: item.name })}
          checked={enabled}
          disabled={toggle.isPending}
          onChange={(e) => toggle.mutate(e.target.checked)}
        />
      </div>
    </Card>
  );
});

const PAGE_SIZE = 24;

export function ExternalNodesTab({
  headerActions,
}: { headerActions?: HTMLElement | null } = {}) {
  const { t } = useTranslation();
  const nodes = useResource<ExternalNode[]>("external-nodes");
  const subs = useResource<ExternalSubscription[]>("external-subscriptions");
  const [search, setSearch] = useState("");
  const [protocol, setProtocol] = useState("");
  const [preference, setPreference] = useState("");
  const [region, setRegion] = useState("");
  const [rate, setRate] = useState("");
  const { regions, rates } = useMemo(
    () => ({
      regions: [
        ...new Set(nodes.data?.map((node) => node.region || "-") ?? []),
      ],
      rates: [
        ...new Set(nodes.data?.map((node) => multiplier(node.name)) ?? []),
      ],
    }),
    [nodes.data],
  );
  const [sourceFilter, setSourceFilter] = useState("");
  const [page, setPage] = useState({ filter: "", number: 1 });
  const toggleSource = useCallback((id: number) => {
    const key = `sub:${id}`;
    setSourceFilter((current) => (current === key ? "" : key));
  }, []);
  const sourceOptions = useMemo(
    () =>
      subs.data?.map((source) => (
        <option key={source.id} value={`sub:${source.id}`}>
          {source.name} ({source.node_count})
        </option>
      )),
    [subs.data],
  );
  const [selectedIds, setSelectedIds] = useState<Set<number>>(new Set());
  const [modal, open] = useState<Modal | null>(null);
  const close = () => open((current) => (current === modal ? null : current));

  const subNameById = useMemo(() => {
    const map = new Map<number, string>();
    for (const s of subs.data ?? []) {
      map.set(s.id, s.name);
    }
    return map;
  }, [subs.data]);

  useEffect(() => {
    if (!nodes.data) return;
    const valid = new Set(nodes.data.map((n) => n.id));
    setSelectedIds((prev) => {
      if (prev.size === 0) return prev;
      const next = new Set<number>();
      for (const id of prev) {
        if (valid.has(id)) next.add(id);
      }
      return next.size === prev.size ? prev : next;
    });
  }, [nodes.data]);

  const reportDeleteError = (error: Error) => {
    toast.error(
      error instanceof ApiError && error.status === 409
        ? t("externalNodes.detachRelay")
        : error.message,
    );
  };
  const remove = useMutation({
    mutationFn: (id: number) => api(`external-nodes/${id}`, "DELETE"),
    onSuccess: async () => {
      await invalidateExternalNodes();
      toast.success(t("externalNodes.deleted"));
      close();
    },
    onError: reportDeleteError,
  });

  const batchRemove = useMutation({
    mutationFn: (ids: number[]) =>
      api<{ deleted: number }>("external-nodes/batch-delete", "POST", { ids }),
    onSuccess: async (res) => {
      setSelectedIds(new Set());
      await invalidateExternalNodes();
      toast.success(t("externalNodes.batchDeleted", { n: res.deleted }));
      close();
    },
    onError: reportDeleteError,
  });

  const removeSub = useMutation({
    mutationFn: (id: number) => api(`external-subscriptions/${id}`, "DELETE"),
    onSuccess: async (_, id) => {
      if (sourceFilter === `sub:${id}`) setSourceFilter("");
      await invalidateExternalNodes();
      toast.success(t("externalNodes.subDeleted"));
      close();
    },
    onError: reportDeleteError,
  });

  const query = search.trim().toLowerCase();
  const matches = useMemo(
    () =>
      nodes.data?.filter((n) => {
        if (
          (preference === "favorite" && (!n.favorite || n.hidden)) ||
          (preference === "hidden" && !n.hidden) ||
          (preference === "visible" && n.hidden)
        )
          return false;
        if (
          (region && (n.region || "-") !== region) ||
          (rate && multiplier(n.name) !== rate)
        )
          return false;
        if (protocol && n.protocol !== protocol) return false;
        if (sourceFilter === "manual" && n.subscription_id) return false;
        if (sourceFilter.startsWith("sub:")) {
          const target = Number(sourceFilter.slice(4));
          if (n.subscription_id !== target) return false;
        }
        const subName = n.subscription_id
          ? (subNameById.get(n.subscription_id) ?? "")
          : "";
        return [
          n.name,
          n.alias,
          n.region,
          n.host,
          hostPort(n.host, n.port),
          n.protocol,
          subName,
          ...(n.tags || []),
        ]
          .join(" ")
          .toLowerCase()
          .includes(query);
      }) ?? [],
    [
      nodes.data,
      protocol,
      sourceFilter,
      query,
      subNameById,
      preference,
      region,
      rate,
    ],
  );

  const filter = JSON.stringify([
    query,
    protocol,
    preference,
    region,
    rate,
    sourceFilter,
  ]);
  const pageCount = Math.max(1, Math.ceil(matches.length / PAGE_SIZE));
  const currentPage =
    page.filter === filter ? Math.min(page.number, pageCount) : 1;
  const visible = useMemo(
    () => matches.slice((currentPage - 1) * PAGE_SIZE, currentPage * PAGE_SIZE),
    [matches, currentPage],
  );
  const visibleSelectedCount = visible.reduce(
    (count, n) => count + (selectedIds.has(n.id) ? 1 : 0),
    0,
  );
  const visibility = useMutation({
    mutationFn: (hidden: boolean) =>
      api("external-nodes/visibility", "POST", {
        hidden,
        ids: [...selectedIds],
      }),
    onSuccess: async () => {
      await invalidateExternalNodes();
      setSelectedIds(new Set());
      toast.success(t("saved"));
    },
    onError: (e) => toast.error(e.message),
  });
  const hiddenSelectedCount = selectedIds.size - visibleSelectedCount;
  const hiddenWarning = hiddenSelectedCount > 0 && (
    <span className="externalHiddenSelection">
      {t("usersUI.batch.hidden", { count: hiddenSelectedCount })}
    </span>
  );
  const allVisibleSelected =
    visible.length > 0 && visibleSelectedCount === visible.length;

  const toggleSelect = useCallback((id: number) => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const toggleSelectAllVisible = () => {
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (allVisibleSelected) {
        for (const n of visible) next.delete(n.id);
      } else {
        for (const n of visible) next.add(n.id);
      }
      return next;
    });
  };

  const pageActions = (
    <Button className="primary" onClick={() => open({ kind: "import" })}>
      <Plus size={16} />
      {t("externalNodes.add")}
    </Button>
  );
  return (
    <>
      {headerActions && createPortal(pageActions, headerActions)}
      {!!subs.data?.length && (
        <section className="externalSubsSection">
          <div className="externalSubHeader">
            <h3>
              <Rss size={15} />
              {t("externalNodes.subsTitle")}
              {!!subs.data?.length && <Badge>{subs.data.length}</Badge>}
            </h3>
          </div>
          {!!subs.data?.length && (
            <div className="managementGrid">
              {subs.data.map((sub) => {
                const filterKey = `sub:${sub.id}`;
                return (
                  <SubscriptionCard
                    key={sub.id}
                    sub={sub}
                    activeFilter={sourceFilter === filterKey}
                    onToggleFilter={toggleSource}
                    open={open}
                  />
                );
              })}
            </div>
          )}
        </section>
      )}

      <div className="managementToolbar">
        <div className="toolbarGroup externalFilters">
          <SearchBox
            label={t("externalNodes.search")}
            value={search}
            onChange={setSearch}
          />
          <Select
            aria-label={t("externalNodes.allSources")}
            value={sourceFilter}
            onChange={(e) => setSourceFilter(e.target.value)}
          >
            <option value="">{t("externalNodes.allSources")}</option>
            <option value="manual">{t("externalNodes.manualSource")}</option>
            {sourceOptions}
          </Select>
          <Select
            aria-label={t("protocol")}
            value={protocol}
            onChange={(e) => setProtocol(e.target.value)}
          >
            <option value="">{t("allProtocols")}</option>
            {protocols.map((p) => (
              <option key={p} value={p}>
                {stackLabel(p, t)}
              </option>
            ))}
          </Select>
          <Select
            aria-label={t("externalNodes.preference")}
            value={preference}
            onChange={(e) => setPreference(e.target.value)}
          >
            <option value="">{t("externalNodes.preference")}</option>
            {(["favorite", "visible", "hidden"] as const).map((k) => (
              <option key={k} value={k}>
                {t(`externalNodes.${k}`)}
              </option>
            ))}
          </Select>
          {regions.length > 1 && (
            <Select
              aria-label={t("externalNodes.region")}
              value={region}
              onChange={(e) => setRegion(e.target.value)}
            >
              <option value="">{t("externalNodes.region")}</option>
              {regions.map((k) => (
                <option key={k} value={k}>
                  {k === "-" ? t("externalNodes.unknown") : k}
                </option>
              ))}
            </Select>
          )}
          {rates.length > 1 && (
            <Select
              aria-label={t("externalNodes.rate")}
              value={rate}
              onChange={(e) => setRate(e.target.value)}
            >
              <option value="">{t("externalNodes.rate")}</option>
              {rates.map((k) => (
                <option key={k} value={k}>
                  {k === "-" ? t("externalNodes.unknown") : k}
                </option>
              ))}
            </Select>
          )}
        </div>
        {!headerActions && pageActions}
      </div>

      {(matches.length > 0 || selectedIds.size > 0) && (
        <div className="externalBatchBar">
          <label className="externalSelectToggle">
            <input
              type="checkbox"
              className="externalCheckbox"
              disabled={!matches.length}
              checked={allVisibleSelected}
              onChange={toggleSelectAllVisible}
            />
            <span>
              {selectedIds.size > 0
                ? t("externalNodes.selectedCount", {
                    selected: visibleSelectedCount,
                    total: visible.length,
                  })
                : t(
                    pageCount > 1
                      ? "externalNodes.selectPage"
                      : "externalNodes.selectAll",
                    { n: visible.length },
                  )}
            </span>
          </label>
          {hiddenWarning}
          {pageCount > 1 && (
            <nav className="row wrap" aria-label={t("externalNodes.pages")}>
              <Button
                className="sm"
                disabled={currentPage === 1}
                onClick={() => setPage({ filter, number: currentPage - 1 })}
              >
                {t("usersUI.pagination.previous")}
              </Button>
              <span aria-live="polite">
                {t("usersUI.pagination.page", {
                  page: currentPage,
                  total: pageCount,
                })}{" "}
                · {matches.length}
              </span>
              <Button
                className="sm"
                disabled={currentPage === pageCount}
                onClick={() => setPage({ filter, number: currentPage + 1 })}
              >
                {t("usersUI.pagination.next")}
              </Button>
            </nav>
          )}
          {selectedIds.size > 0 && (
            <div className="toolbarGroup">
              <Button
                disabled={visibility.isPending}
                onClick={() => visibility.mutate(true)}
              >
                {t("externalNodes.hide")}
              </Button>
              <Button
                disabled={visibility.isPending}
                onClick={() => visibility.mutate(false)}
              >
                {t("externalNodes.unhide")}
              </Button>
              <Button onClick={() => setSelectedIds(new Set())}>
                {t("externalNodes.clearSelection")}
              </Button>
              <Button
                className="danger"
                onClick={() => open({ kind: "batchDelete" })}
              >
                <Trash2 size={14} />
                {t("externalNodes.batchDelete", { n: selectedIds.size })}
              </Button>
            </div>
          )}
        </div>
      )}

      {nodes.isPending ? (
        <Skeleton />
      ) : nodes.isError ? (
        <ErrorState error={nodes.error} retry={nodes.refetch} />
      ) : matches.length ? (
        <div className="managementGrid">
          {visible.map((item) => (
            <ExternalCard
              key={item.id}
              item={item}
              subName={
                item.subscription_id
                  ? subNameById.get(item.subscription_id)
                  : undefined
              }
              selected={selectedIds.has(item.id)}
              onToggleSelect={toggleSelect}
              open={open}
            />
          ))}
        </div>
      ) : (
        <EmptyState
          title={t("externalNodes.empty")}
          desc={t(
            nodes.data?.length
              ? "portalUI.noMatchesHint"
              : subs.data?.length
                ? "externalNodes.syncHint"
                : "externalNodes.emptyHint",
          )}
        >
          {nodes.data?.length ? (
            <Button
              onClick={() => {
                setSearch("");
                setProtocol("");
                setSourceFilter("");
                setPreference("");
                setRegion("");
                setRate("");
              }}
            >
              {t("usersUI.clear")}
            </Button>
          ) : null}
        </EmptyState>
      )}

      {modal?.kind === "import" && <ImportExternalModal onClose={close} />}
      {modal?.kind === "edit" && (
        <ExternalNodeFormModal item={modal.item} onClose={close} />
      )}
      {modal?.kind === "editSub" && (
        <ExternalSubscriptionModal item={modal.sub} onClose={close} />
      )}
      {modal?.kind === "qr" && (
        <Dialog
          title={t("externalNodes.showQr", { name: modal.item.name })}
          onClose={close}
        >
          <div className="stack inboundShare">
            <QRCodeSvg value={modal.item.raw_uri} />
            <CopyButton value={modal.item.raw_uri} label={t("copyLink")} />
          </div>
        </Dialog>
      )}
      {modal?.kind === "delete" && (
        <ConfirmDialog
          variant="danger"
          title={t("externalNodes.remove")}
          confirmLabel={t("delete")}
          onClose={close}
          message={t("confirmInbound", { name: modal.item.name })}
          onConfirm={() => remove.mutate(modal.item.id)}
          busy={remove.isPending}
        />
      )}
      {modal?.kind === "batchDelete" && (
        <ConfirmDialog
          variant="danger"
          title={t("externalNodes.batchDeleteTitle")}
          confirmLabel={t("delete")}
          onClose={close}
          message={t("externalNodes.batchDeleteConfirm", {
            n: selectedIds.size,
          })}
          onConfirm={() => batchRemove.mutate([...selectedIds])}
          busy={batchRemove.isPending}
          detail={hiddenWarning}
          disabled={!selectedIds.size}
        />
      )}
      {modal?.kind === "deleteSub" && (
        <ConfirmDialog
          variant="danger"
          title={t("externalNodes.deleteSub")}
          confirmLabel={t("delete")}
          onClose={close}
          message={t("externalNodes.deleteSubConfirm", {
            name: modal.sub.name,
            n: modal.sub.node_count,
          })}
          onConfirm={() => removeSub.mutate(modal.sub.id)}
          busy={removeSub.isPending}
        />
      )}
    </>
  );
}

function multiplier(name: string) {
  const matched = name.match(
    /(?:^|[^a-z0-9.])([0-9]+(?:[.][0-9]+)?)\s*(?:x|×|倍)(?![a-z0-9])/i,
  );
  return matched ? `${Number(matched[1])}×` : "-";
}
function ReviewChanges({
  review,
  onClose,
}: { review: ExternalSubscriptionSyncResult; onClose: () => void }) {
  const { t } = useTranslation();
  const apply = useMutation({
    mutationFn: () =>
      api("external-nodes/import", "POST", {
        preview_token: review.preview_token,
      }),
    onSuccess: async () => {
      await invalidateExternalNodes();
      toast.success(t("saved"));
      onClose();
    },
    onError: (e) => toast.error(e.message),
  });
  const c = review.changes;
  if (!c) return null;
  return (
    <ConfirmDialog
      title={review.subscription.name}
      variant="primary"
      confirmLabel={t("externalNodes.apply")}
      disabled={c.blocked}
      busy={apply.isPending}
      onClose={onClose}
      onConfirm={() => apply.mutate()}
      message={t("externalNodes.syncDiff", { ...c, removed: c.removed.length })}
    >
      {c.blocked && <p role="alert">{t("externalNodes.detachRelay")}</p>}
      {c.relays.length > 0 && (
        <p>
          {t("externalNodes.dependencies")} · {c.relays.join("、")}
        </p>
      )}
      {c.removed.length > 0 && (
        <div className="previewList">
          {c.removed.map((name, i) => (
            <div key={String(i) + name}>− {name}</div>
          ))}
        </div>
      )}
    </ConfirmDialog>
  );
}
function SourceVersions({
  sub,
  onPreview,
  onClose,
}: {
  sub: ExternalSubscription;
  onPreview: (res: ExternalSubscriptionSyncResult) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const path = `external-subscriptions/${sub.id}`;
  const versions = useResource<
    { id: number; count: number; created_at: string }[]
  >(`${path}/versions`);
  const rollback = useMutation({
    mutationFn: (version: number) =>
      api<ExternalSubscriptionSyncResult>(`${path}/rollback`, "POST", {
        version,
      }),
    onSuccess: onPreview,
    onError: (e) => toast.error(e.message),
  });
  return (
    <Dialog title={t("externalNodes.history")} onClose={onClose}>
      <p>{t("externalNodes.historyHint")}</p>
      {versions.error && (
        <ErrorState error={versions.error} retry={versions.refetch} />
      )}
      {versions.isPending && <Skeleton />}
      {versions.data?.length === 0 && <p>{t("externalNodes.noHistory")}</p>}
      {versions.data?.map((v) => (
        <div key={v.id} className="row spread">
          <span>
            {new Date(v.created_at).toLocaleString()} ·{" "}
            {t("externalNodes.subNodeCount", { n: v.count })}
          </span>
          <Button
            disabled={rollback.isPending}
            onClick={() => rollback.mutate(v.id)}
          >
            {t("externalNodes.rollback")}
          </Button>
        </div>
      ))}
    </Dialog>
  );
}

function SourceAccess({
  sub,
  onClose,
}: { sub: ExternalSubscription; onClose: () => void }) {
  const { t } = useTranslation();
  const access = useResource<{
    owner: string;
    dependencies: string[];
    accounts: {
      id: number;
      username: string;
      items: { type: string; id: number; name: string; sources: string[] }[];
    }[];
  }>(`external-subscriptions/${sub.id}/access`);
  return (
    <Dialog title={sub.name} onClose={onClose}>
      {access.error && (
        <ErrorState error={access.error} retry={access.refetch} />
      )}
      {access.isPending && <Skeleton />}
      {access.data && (
        <div className="stack">
          <div className="row">
            <AccessBadge access={sub} />
            {access.data.owner}
          </div>
          <strong>
            {t("externalNodes.access")} · {access.data.accounts.length}
          </strong>
          {access.data.accounts.map((u) => (
            <details key={u.id}>
              <summary>
                {u.username} · {u.items.length}
              </summary>
              <div className="previewList">
                {u.items.map((i) => (
                  <div key={i.type + i.id}>
                    {i.name} ·{" "}
                    {t(
                      i.type === "inbound"
                        ? "usersUI.form.airportRelay"
                        : "usersUI.form.externalPrivilegeTitle",
                    )}{" "}
                    ·{" "}
                    {i.sources
                      .map((src) =>
                        src === "personal"
                          ? t("policyGroups.personalSource")
                          : src,
                      )
                      .join(" + ")}
                  </div>
                ))}
              </div>
              <Link className="btn sm" to={`/users?edit=${u.id}`}>
                {t("editUser")}
              </Link>
            </details>
          ))}
          {access.data.dependencies.length > 0 && (
            <p>
              {t("externalNodes.dependencies")} ·{" "}
              {access.data.dependencies.join("、")}
            </p>
          )}
        </div>
      )}
    </Dialog>
  );
}
