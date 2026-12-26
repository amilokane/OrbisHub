import { useMutation } from "@tanstack/react-query";
import {
  ArrowDownWideNarrow,
  Check,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Layers,
  ListFilter,
  Plus,
  ScrollText,
  Users,
  X,
} from "lucide-react";
import { Suspense, lazy, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import { toast } from "sonner";
import {
  type ExternalSubscription,
  type Node,
  type PolicyGroup,
  type Settings,
  type User,
  type UserNodeQuota,
  api,
  useResource,
} from "../api";
import {
  ConfirmDialog,
  EmptyState,
  ErrorState,
  PageHeader,
} from "../components/common";
import {
  ActionMenu,
  type ListView,
  SearchBox,
  ViewSwitch,
  useNarrowViewport,
} from "../components/common/ManagementTools";
import { Button, Skeleton } from "../components/ui";
import { MULTI_IP_ALERT_THRESHOLD } from "../features/clientDetect";
import type { Inbound } from "../features/kernels/types";
import { status } from "../features/subscription";
import type { UserConfirmAction } from "../features/users/UserActions";
import type { BatchChange } from "../features/users/UserBatchBar";
import type { UserLogView } from "../features/users/UserLogsTab";
import { UserCards, UserTable } from "../features/users/UserViews";
import {
  type QuickChange,
  effectiveExpiry,
  invalidateUserData,
  isUserExpiring,
  matchesPolicy,
  policyFilters,
} from "../features/users/userOperations";
import "../features/users/users.css";
type SeatReset = { user: User; quota: UserNodeQuota };
const UserForm = lazy(() => import("../features/users/UserForm"));
const UserPullLogsModal = lazy(
  () => import("../features/users/UserPullLogsModal"),
);
const PolicyGroupsTab = lazy(() =>
  import("../features/users/PolicyGroupsTab").then((module) => ({
    default: module.PolicyGroupsTab,
  })),
);
const UserLogsTab = lazy(() =>
  import("../features/users/UserLogsTab").then((module) => ({
    default: module.UserLogsTab,
  })),
);
const UserTrafficDrawer = lazy(() =>
  import("../features/users/UserTrafficDrawer").then((module) => ({
    default: module.UserTrafficDrawer,
  })),
);
const UserShareModal = lazy(() =>
  import("../features/users/UserShareModal").then((module) => ({
    default: module.UserShareModal,
  })),
);
const UserBatchBar = lazy(() =>
  import("../features/users/UserBatchBar").then((module) => ({
    default: module.UserBatchBar,
  })),
);
const UserNodeRenewModal = lazy(() =>
  import("../features/users/NodeQuotaEditor").then((module) => ({
    default: module.UserNodeRenewModal,
  })),
);

const filters = [
  "all",
  "active",
  "suspended",
  "sharing",
  "expiring",
  "disabled",
  "expired",
  "exhausted",
] as const;
const coreFilters = new Set<(typeof filters)[number]>([
  "all",
  "active",
  "disabled",
]);
const sorts = ["newest", "usage", "expiry", "ips"] as const;
const viewKey = "orbishub.users.view";
const PAGE_SIZE = 25;
type Sort = (typeof sorts)[number];

type BatchResult = {
  succeeded: number[];
  failed: number[];
  skipped?: number[];
  skip_reasons?: Record<
    number,
    "permanent" | "unlimited_traffic" | "multiple_groups"
  >;
};

function compareUsers(a: User, b: User, sort: Sort) {
  let difference = 0;
  if (sort === "usage") difference = b.traffic_used - a.traffic_used;
  if (sort === "ips") difference = b.unique_ips_24h - a.unique_ips_24h;
  if (sort === "expiry")
    difference =
      (effectiveExpiry(a) || Number.POSITIVE_INFINITY) -
      (effectiveExpiry(b) || Number.POSITIVE_INFINITY);
  return (
    difference ||
    Date.parse(b.created_at) - Date.parse(a.created_at) ||
    b.id - a.id
  );
}

export default function UsersPage() {
  const { t } = useTranslation();
  const [params, setParams] = useSearchParams();
  const rawTab = params.get("tab");
  const activeTab: "list" | "logs" | "groups" =
    rawTab === "logs" ? "logs" : rawTab === "groups" ? "groups" : "list";
  const isList = activeTab === "list";
  const users = useResource<User[]>("users", {
    refetchInterval: isList ? 30000 : undefined,
    staleTime: isList ? 3000 : 30000,
  });
  const policyGroups = useResource<PolicyGroup[]>("policy-groups");
  const settings = useResource<Settings>("settings");
  const nodes = useResource<Node[]>("nodes");
  const inbounds = useResource<Inbound[]>("inbounds", { enabled: isList });
  const externalSubs = useResource<ExternalSubscription[]>(
    "external-subscriptions",
    { enabled: isList },
  );
  const nodeNames = useMemo(
    () => new Map(nodes.data?.map((node) => [node.id, node.name])),
    [nodes.data],
  );
  const subNames = useMemo(
    () => new Map(externalSubs.data?.map((sub) => [sub.id, sub.name])),
    [externalSubs.data],
  );
  const inboundNames = useMemo(
    () =>
      new Map(
        inbounds.data?.map((inbound) => [
          inbound.id,
          `${nodeNames.get(inbound.node_id) ?? `#${inbound.node_id}`} / ${inbound.name || inbound.protocol}`,
        ]),
      ),
    [inbounds.data, nodeNames],
  );
  const term = params.get("q") ?? "";
  const logView: UserLogView =
    params.get("log_view") === "access" ? "access" : "activity";
  const rawLogUser = Number(params.get("user_id") ?? "");
  const logUserId =
    Number.isInteger(rawLogUser) && rawLogUser > 0 ? rawLogUser : undefined;
  const filter =
    filters.find((value) => value === params.get("status")) ?? "all";
  const policyFilter =
    policyFilters.find((value) => value === params.get("policy")) ?? "any";
  const sort = sorts.find((value) => value === params.get("sort")) ?? "newest";
  const [page, setPage] = useState(1);
  const [view, setView] = useState<ListView>(() =>
    localStorage.getItem(viewKey) === "cards" ? "cards" : "table",
  );
  const narrow = useNarrowViewport();
  const effectiveView: ListView = narrow ? "cards" : view;
  const [shareUser, setShareUser] = useState<User>();
  const [renewNodeUser, setRenewNodeUser] = useState<User>();
  const [renewNodeId, setRenewNodeId] = useState<number>();
  const nodeOnline = useMemo(
    () => new Map(nodes.data?.map((node) => [node.id, node.online])),
    [nodes.data],
  );
  const [seatReset, setSeatReset] = useState<SeatReset>();
  const resetNodeQuota = useMutation({
    mutationFn: ({ user, quota }: SeatReset) =>
      api(`nodes/${quota.node_id}/allocations/${user.id}`, "PUT", {
        expected_updated_at: user.updated_at,
        enabled: quota.enabled,
        traffic_limit: quota.traffic_limit,
        reset_day: quota.reset_day,
        expire_at: quota.expire_at,
        reset_traffic: true,
      }),
    onSuccess: async () => {
      setSeatReset(undefined);
      await invalidateUserData();
      toast.success(t("nodeQuotas.resetNodeSuccess"));
    },
    onError: (error) => toast.error(error.message),
  });
  const [selected, setSelected] = useState<Set<number>>(() => new Set());
  useEffect(() => {
    if (!users.data) return;
    const ids = new Set(users.data.map((user) => user.id));
    setSelected((current) => {
      const kept = new Set([...current].filter((id) => ids.has(id)));
      return kept.size === current.size ? current : kept;
    });
  }, [users.data]);
  const [pending, setPending] = useState<{
    user: User;
    action: UserConfirmAction;
  }>();
  const toggle = useMutation({
    mutationFn: (user: User) =>
      api(`users/${user.id}`, "PUT", { enabled: !user.enabled }),
    onSuccess: async () => {
      await invalidateUserData();
      toast.success(t("saved"));
    },
    onError: (error) => toast.error(error.message),
  });
  const confirm = useMutation({
    mutationFn: ({
      user,
      action,
    }: { user: User; action: UserConfirmAction }) =>
      action === "delete"
        ? api(`users/${user.id}`, "DELETE")
        : api(`users/${user.id}/${action}`, "POST"),
    onSuccess: async (_, { user, action }) => {
      setPending(undefined);
      await invalidateUserData();
      toast.success(
        action === "reset-credentials"
          ? t("usersUI.form.credentialsReset", {
              name: user.username,
              defaultValue: "Connection credentials reset for {{name}}.",
            })
          : t(action === "delete" ? "deleted" : "saved"),
      );
    },
    onError: (error) => toast.error(error.message),
  });
  function skipMessage({ skipped = [], skip_reasons }: BatchResult) {
    const counts = new Map<string, number>();
    for (const id of skipped) {
      const reason = skip_reasons?.[id] ?? "unknown";
      counts.set(reason, (counts.get(reason) ?? 0) + 1);
    }
    return Array.from(counts, ([reason, count]) =>
      t(
        reason === "permanent"
          ? "usersUI.batch.skippedPermanent"
          : reason === "unlimited_traffic"
            ? "usersUI.batch.skippedUnlimited"
            : reason === "multiple_groups"
              ? "usersUI.batch.skippedMultiGroup"
              : "usersUI.batch.skipped",
        { count },
      ),
    ).join(" ");
  }
  const quick = useMutation({
    mutationFn: async ({
      user,
      change,
    }: { user: User; change: QuickChange }) => {
      const operation =
        change === "capacity"
          ? { action: "add_traffic", delta_bytes: 100 * 1024 ** 3 }
          : { action: "renew", term: change };
      const result = await api<BatchResult>("users/batch", "POST", {
        ids: [user.id],
        ...operation,
      });
      if (result.skipped?.length) throw new Error(skipMessage(result));
      if (!result.succeeded.includes(user.id)) throw new Error(t("failed"));
    },
    onSuccess: async (_, { user, change }) => {
      await invalidateUserData();
      toast.success(
        change === "capacity"
          ? t("usersUI.actions.capacityDone", { name: user.username })
          : t("usersUI.actions.renewed", {
              name: user.username,
              term: t(`usersUI.form.${change}`),
            }),
      );
    },
    onError: (error) => toast.error(error.message),
  });
  const batch = useMutation({
    mutationFn: ({
      targets,
      change,
    }: { targets: User[]; change: BatchChange }) => {
      const payload = {
        ids: targets.map((user) => user.id),
        action: change.type,
        ...(change.type === "renew" && { term: change.term }),
        ...(change.type === "add_traffic" && {
          delta_bytes: change.deltaBytes,
        }),
        ...(change.type === "policy" && { policy: change.policy }),
      };
      return api<BatchResult>("users/batch", "POST", payload);
    },
    onSuccess: async (result) => {
      const { succeeded, failed, skipped = [] } = result;
      setSelected(new Set(failed));
      await invalidateUserData();
      const message = t("usersUI.batch.summary", {
        success: succeeded.length,
        failed: failed.length,
      });
      if (skipped.length) toast.info(skipMessage(result));
      if (failed.length) toast.error(message);
      else if (succeeded.length) toast.success(message);
    },
    onError: (error) => toast.error(error.message),
  });
  const busy =
    resetNodeQuota.isPending ||
    toggle.isPending ||
    quick.isPending ||
    batch.isPending ||
    confirm.isPending;
  const actionLabel =
    pending?.action === "reset-credentials"
      ? t("reset-credentials", "Reset connection credentials")
      : pending
        ? t(pending.action)
        : "";

  const allUsers = useMemo(() => users.data ?? [], [users.data]);
  const create = params.get("create") === "1";
  const modal = create
    ? "create"
    : (["edit", "audit", "user"] as const).find((key) => params.has(key));
  const target =
    modal && modal !== "create"
      ? allUsers.find((user) => String(user.id) === params.get(modal))
      : undefined;

  function setLinkedView(
    key?: "create" | "edit" | "audit" | "user",
    user?: User,
  ) {
    const next = new URLSearchParams(params);
    for (const name of ["create", "edit", "audit", "user"]) next.delete(name);
    if (key) next.set(key, String(user?.id ?? 1));
    setParams(next, { replace: true });
  }
  function switchTab(tab: "list" | "logs" | "groups") {
    const next = new URLSearchParams(params);
    for (const name of ["create", "edit", "audit", "user"]) next.delete(name);
    if (tab === "logs") {
      next.set("tab", "logs");
    } else if (tab === "groups") {
      next.set("tab", tab);
      next.delete("log_view");
      next.delete("user_id");
    } else {
      next.delete("tab");
      next.delete("log_view");
      next.delete("user_id");
    }
    setParams(next, { replace: true });
  }
  function openUserLogs(user: User, view?: UserLogView) {
    const next = new URLSearchParams(params);
    for (const name of ["create", "edit", "audit", "user"]) next.delete(name);
    next.set("tab", "logs");
    next.set("user_id", String(user.id));
    if (view) next.set("log_view", view);
    setParams(next, { replace: true });
  }
  function setLogView(view: UserLogView) {
    const next = new URLSearchParams(params);
    next.set("tab", "logs");
    if (view === "access") next.set("log_view", "access");
    else next.delete("log_view");
    setParams(next, { replace: true });
  }
  function setLogUserId(id?: number) {
    const next = new URLSearchParams(params);
    next.set("tab", "logs");
    if (id) next.set("user_id", String(id));
    else next.delete("user_id");
    setParams(next, { replace: true });
  }
  function setFilters(changes: Record<string, string>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(changes)) {
      if (value) next.set(key, value);
      else next.delete(key);
    }
    setPage(1);
    setParams(next, { replace: true });
  }
  const query = term.trim().toLowerCase();
  const { counts, visible } = useMemo(() => {
    const nextCounts = {
      all: 0,
      active: 0,
      suspended: 0,
      sharing: 0,
      expiring: 0,
      disabled: 0,
      expired: 0,
      exhausted: 0,
    };
    const nextVisible: User[] = [];
    const now = Date.now();
    for (const user of allUsers) {
      if (
        !matchesPolicy(user.policy, policyFilter) ||
        (query &&
          !user.username.toLowerCase().includes(query) &&
          !user.remark.toLowerCase().includes(query))
      )
        continue;
      const state = status(user);
      nextCounts.all++;
      nextCounts[state]++;
      const expiring = isUserExpiring(user, now);
      const sharing = user.unique_ips_24h >= MULTI_IP_ALERT_THRESHOLD;
      if (expiring) nextCounts.expiring++;
      if (sharing) nextCounts.sharing++;
      if (
        filter === "all" ||
        state === filter ||
        (filter === "expiring" && expiring) ||
        (filter === "sharing" && sharing)
      )
        nextVisible.push(user);
    }
    nextVisible.sort((a, b) => compareUsers(a, b, sort));
    return { counts: nextCounts, visible: nextVisible };
  }, [allUsers, policyFilter, query, filter, sort]);
  const pageCount = Math.max(1, Math.ceil(visible.length / PAGE_SIZE));
  const currentPage = Math.min(page, pageCount);
  useEffect(() => {
    setPage((previous) => Math.min(previous, pageCount));
  }, [pageCount]);
  const pageUsers = useMemo(
    () => visible.slice((currentPage - 1) * PAGE_SIZE, currentPage * PAGE_SIZE),
    [visible, currentPage],
  );
  const allSelectedUsers = useMemo(
    () => allUsers.filter((user) => selected.has(user.id)),
    [allUsers, selected],
  );
  const hiddenSelectedCount = useMemo(
    () =>
      allSelectedUsers.length -
      visible.filter((user) => selected.has(user.id)).length,
    [allSelectedUsers.length, visible, selected],
  );

  const viewProps = {
    users: pageUsers,
    nodeNames,
    inboundNames,
    subNames,
    settings: settings.data,
    onEdit: (user: User) => setLinkedView("edit", user),
    onAudit: (user: User) => setLinkedView("audit", user),
    onLogs: (user: User) => openUserLogs(user),
    onShare: setShareUser,
    onTraffic: (user: User) => setLinkedView("user", user),
    onQuickChange: (user: User, change: QuickChange) =>
      quick.mutate({ user, change }),
    nodeOnline,
    onResetNodeQuota: (user: User, quota: UserNodeQuota) =>
      setSeatReset({ user, quota }),
    onRenewNodeQuotas: (user: User, nodeId?: number) => {
      setRenewNodeUser(user);
      setRenewNodeId(nodeId);
    },
    selected,
    onSelect: (id: number) =>
      setSelected((current) => {
        const next = new Set(current);
        if (next.has(id)) next.delete(id);
        else next.add(id);
        return next;
      }),
    onSelectAll: () =>
      setSelected((current) => {
        const next = new Set(current);
        const allChecked = pageUsers.every((user) => current.has(user.id));
        for (const user of pageUsers) {
          if (allChecked) next.delete(user.id);
          else next.add(user.id);
        }
        return next;
      }),
    onToggle: (user: User) => toggle.mutate(user),
    onConfirm: (user: User, action: UserConfirmAction) =>
      setPending({ user, action }),
    busy,
  };

  const visibleFilters = filters.filter(
    (value) =>
      coreFilters.has(value) || filter === value || (counts[value] ?? 0) > 0,
  );
  const hasActiveFilter = Boolean(
    query || filter !== "all" || policyFilter !== "any",
  );

  return (
    <div className="usersPage">
      <PageHeader title={t("users")} desc={t("usersDesc")}>
        <Button className="primary" onClick={() => setLinkedView("create")}>
          <Plus size={15} aria-hidden="true" />
          {t("newUser")}
        </Button>
      </PageHeader>
      <nav className="usersTabs" aria-label={t("users")}>
        <button
          type="button"
          aria-current={activeTab === "list" ? "page" : undefined}
          onClick={() => switchTab("list")}
        >
          <Users size={15} aria-hidden="true" />
          {t("usersUI.tabs.list")}
          {users.data && <span className="tabCount">{users.data.length}</span>}
        </button>
        <button
          type="button"
          aria-current={activeTab === "groups" ? "page" : undefined}
          onClick={() => switchTab("groups")}
        >
          <Layers size={15} aria-hidden="true" />
          {t("usersUI.tabs.groups")}
          {policyGroups.data && (
            <span className="tabCount">{policyGroups.data.length}</span>
          )}
        </button>
        <button
          type="button"
          aria-current={activeTab === "logs" ? "page" : undefined}
          onClick={() => switchTab("logs")}
        >
          <ScrollText size={15} aria-hidden="true" />
          {t("usersUI.tabs.logs")}
        </button>
      </nav>
      {activeTab === "groups" ? (
        <Suspense fallback={<Skeleton />}>
          <PolicyGroupsTab />
        </Suspense>
      ) : activeTab === "logs" ? (
        <Suspense fallback={<Skeleton />}>
          <UserLogsTab
            users={allUsers}
            nodes={nodes.data ?? []}
            view={logView}
            onViewChange={setLogView}
            selectedUserId={logUserId}
            onSelectUserId={setLogUserId}
            onOpenUser={(user) => setLinkedView("user", user)}
          />
        </Suspense>
      ) : (
        <>
          <div className="managementToolbar usersToolbar">
            <fieldset
              className="hostPills usersFilters"
              aria-label={t("usersUI.filterLabel")}
              aria-busy={users.isFetching}
            >
              {visibleFilters.map((value) => (
                <button
                  type="button"
                  key={value}
                  aria-pressed={filter === value}
                  onClick={() =>
                    setFilters({ status: value === "all" ? "" : value })
                  }
                >
                  {value !== "all" && (
                    <span
                      aria-hidden="true"
                      className="statusDot"
                      data-status={value}
                    />
                  )}
                  {value === "expiring"
                    ? t("usersUI.status.expiring", "Expiring within 14 days")
                    : t(`usersUI.status.${value}`)}
                  <span className="pillCount">
                    {users.data ? counts[value] : "–"}
                  </span>
                </button>
              ))}
            </fieldset>
            <div className="toolbarGroup usersToolbarControls">
              <SearchBox
                label={t("userSearch")}
                value={term}
                onChange={(q) => setFilters({ q })}
              />
              <ActionMenu
                aria-label={t("usersUI.display.policy")}
                trigger={
                  <>
                    <ListFilter size={15} />
                    {t(`usersUI.policyFilter.${policyFilter}`)}
                    <ChevronDown size={12} />
                  </>
                }
                groups={[
                  policyFilters.map((value) => ({
                    id: value,
                    label: t(`usersUI.policyFilter.${value}`),
                    icon:
                      policyFilter === value ? <Check size={14} /> : undefined,
                    onSelect: () =>
                      setFilters({ policy: value === "any" ? "" : value }),
                  })),
                ]}
              />
              <ActionMenu
                aria-label={t("usersUI.sortLabel")}
                trigger={
                  <>
                    <ArrowDownWideNarrow size={15} />
                    {t(`usersUI.sort.${sort}`)}
                    <ChevronDown size={12} />
                  </>
                }
                groups={[
                  sorts.map((value) => ({
                    id: value,
                    label: t(`usersUI.sort.${value}`),
                    icon: sort === value ? <Check size={14} /> : undefined,
                    onSelect: () =>
                      setFilters({ sort: value === "newest" ? "" : value }),
                  })),
                ]}
              />
              {hasActiveFilter && (
                <Button
                  className="ghost sm"
                  onClick={() => setFilters({ status: "", policy: "", q: "" })}
                >
                  <X size={13} aria-hidden="true" />
                  {t("usersUI.clear")}
                </Button>
              )}
              {!narrow && (
                <ViewSwitch
                  value={view}
                  onChange={(next) => {
                    setView(next);
                    localStorage.setItem(viewKey, next);
                  }}
                />
              )}
            </div>
          </div>
          {allSelectedUsers.length > 0 && (
            <Suspense fallback={<Skeleton />}>
              <UserBatchBar
                users={allSelectedUsers}
                hiddenSelectedCount={hiddenSelectedCount}
                busy={busy}
                onClear={() => setSelected(new Set())}
                onRun={(targets, change) => batch.mutate({ targets, change })}
              />
            </Suspense>
          )}
          {settings.error && (
            <ErrorState error={settings.error} retry={settings.refetch} />
          )}
          {users.error ? (
            <ErrorState error={users.error} retry={users.refetch} />
          ) : !users.data ? (
            <Skeleton />
          ) : !visible.length ? (
            <div className="usersEmpty">
              <EmptyState
                title={t(
                  allUsers.length ? "usersUI.noMatches" : "usersUI.empty",
                )}
                desc={t(
                  allUsers.length
                    ? "usersUI.noMatchesHint"
                    : "usersUI.emptyHint",
                )}
              />
              {allUsers.length ? (
                <Button
                  className="sm"
                  onClick={() => setFilters({ status: "", policy: "", q: "" })}
                >
                  <X size={14} aria-hidden="true" />
                  {t("usersUI.clear")}
                </Button>
              ) : (
                <Button
                  className="primary sm"
                  onClick={() => setLinkedView("create")}
                >
                  <Plus size={14} aria-hidden="true" />
                  {t("newUser")}
                </Button>
              )}
            </div>
          ) : effectiveView === "table" ? (
            <UserTable {...viewProps} />
          ) : (
            <UserCards {...viewProps} />
          )}
          {pageCount > 1 && (
            <nav
              className="userPagination"
              aria-label={t("usersUI.pagination.label", "User list pages")}
            >
              <Button
                className="sm"
                disabled={currentPage === 1}
                onClick={() => setPage(currentPage - 1)}
              >
                <ChevronLeft size={14} aria-hidden="true" />
                {t("usersUI.pagination.previous", "Previous")}
              </Button>
              <span aria-live="polite">
                {t("usersUI.pagination.page", {
                  page: currentPage,
                  total: pageCount,
                  defaultValue: "Page {{page}} of {{total}}",
                })}
              </span>
              <Button
                className="sm"
                disabled={currentPage === pageCount}
                onClick={() => setPage(currentPage + 1)}
              >
                {t("usersUI.pagination.next", "Next")}
                <ChevronRight size={14} aria-hidden="true" />
              </Button>
            </nav>
          )}
        </>
      )}
      <Suspense fallback={<Skeleton />}>
        {(create || (modal === "edit" && target)) && (
          <UserForm
            key={target?.id ?? "new"}
            user={target}
            onClose={() => setLinkedView()}
          />
        )}
        {modal === "audit" && target && (
          <UserPullLogsModal
            key={target.id}
            user={target}
            onOpenLogs={(user) => openUserLogs(user)}
            onClose={() => setLinkedView()}
          />
        )}
        {shareUser && (
          <UserShareModal
            user={shareUser}
            onClose={() => setShareUser(undefined)}
          />
        )}
        {renewNodeUser && (
          <UserNodeRenewModal
            key={`${renewNodeUser.id}-${renewNodeId ?? "all"}`}
            user={renewNodeUser}
            initialNodeId={renewNodeId}
            onClose={() => {
              setRenewNodeUser(undefined);
              setRenewNodeId(undefined);
            }}
          />
        )}
        {modal === "user" && target && (
          <UserTrafficDrawer
            key={target.id}
            user={target}
            busy={busy}
            onEdit={viewProps.onEdit}
            onAudit={viewProps.onAudit}
            onLogs={viewProps.onLogs}
            onQuickChange={viewProps.onQuickChange}
            onRenewNodeQuotas={(user) => {
              setLinkedView();
              viewProps.onRenewNodeQuotas(user);
            }}
            onClose={() => setLinkedView()}
          />
        )}
      </Suspense>
      {seatReset && (
        <ConfirmDialog
          variant="danger"
          title={t("reset-traffic")}
          confirmLabel={t("reset-traffic")}
          message={t("confirmAction", {
            action: t("reset-traffic"),
            name: `${seatReset.user.username} · ${seatReset.quota.node_name || `#${seatReset.quota.node_id}`}`,
          })}
          busy={resetNodeQuota.isPending}
          onClose={() => setSeatReset(undefined)}
          onConfirm={() => resetNodeQuota.mutate(seatReset)}
        />
      )}
      {pending && (
        <ConfirmDialog
          variant="danger"
          title={actionLabel}
          confirmLabel={actionLabel}
          busy={confirm.isPending}
          onConfirm={() => confirm.mutate(pending)}
          onClose={() => setPending(undefined)}
          message={
            pending.action === "reset-credentials"
              ? t("confirmResetCredentials", {
                  name: pending.user.username,
                  defaultValue:
                    "Reset the UUID and password for {{name}}? Existing connections will be disconnected. Clients must refresh their subscriptions.",
                })
              : t("confirmAction", {
                  action: actionLabel,
                  name: pending.user.username,
                })
          }
        />
      )}
    </div>
  );
}
