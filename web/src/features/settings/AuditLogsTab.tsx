import { useQuery } from "@tanstack/react-query";
import {
  CheckCircle2,
  Download,
  FileText,
  RefreshCw,
  RotateCcw,
  XCircle,
} from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { type AuditLog, api, downloadAuditLogs } from "../../api";
import {
  Badge,
  Button,
  Card,
  Input,
  Select,
  Skeleton,
} from "../../components/ui";
import { useDebouncedValue } from "../../hooks/useDebouncedValue";
import { relativeTime } from "../../relativeTime";
import "./audit.css";

const AUDIT_PAGE_SIZE = 50;

const auditActionCategories = [
  { value: "", labelKey: "auditLogs.filterAllActions" },
  { value: "auth.", labelKey: "auditLogs.catAuth" },
  { value: "node.", labelKey: "auditLogs.catNode" },
  { value: "inbound.", labelKey: "auditLogs.catInbound" },
  { value: "kernel.", labelKey: "auditLogs.catKernel" },
  { value: "user.", labelKey: "auditLogs.catUser" },
  { value: "fleet.", labelKey: "auditLogs.catFleet" },
  { value: "settings.", labelKey: "auditLogs.catSettings" },
  { value: "backup.", labelKey: "auditLogs.catBackup" },
] as const;

export function AuditLogsTab({ embedded = false }: { embedded?: boolean }) {
  const { t, i18n } = useTranslation();
  const [auditQuery, setAuditQuery] = useState("");
  const [auditAction, setAuditAction] = useState("");
  const [auditStatus, setAuditStatus] = useState("");
  const [extraAudit, setExtraAudit] = useState<{
    key: string;
    items: AuditLog[];
    hasMore?: boolean;
  }>({ key: "", items: [] });
  const [loadingMore, setLoadingMore] = useState(false);
  const [exporting, setExporting] = useState<"csv" | "json" | null>(null);
  const debouncedQuery = useDebouncedValue(auditQuery, 250);
  const loadSeqRef = useRef(0);

  const hasFilters = Boolean(auditAction || auditStatus || auditQuery.trim());
  const buildAuditParams = (
    extra?: Record<string, string>,
    searchQuery = debouncedQuery,
  ) => {
    const q = new URLSearchParams();
    if (auditAction) q.set("action", auditAction);
    if (auditStatus) q.set("status", auditStatus);
    if (searchQuery.trim()) q.set("q", searchQuery.trim());
    if (extra) {
      for (const [k, v] of Object.entries(extra)) q.set(k, v);
    }
    return q;
  };

  const auditLogs = useQuery({
    queryKey: ["audit-logs", auditAction, auditStatus, debouncedQuery],
    queryFn: async () => {
      const q = buildAuditParams({ limit: String(AUDIT_PAGE_SIZE) });
      return api<AuditLog[]>(`audit-logs?${q.toString()}`);
    },
    staleTime: 10000,
  });

  const filterKey = JSON.stringify([
    auditAction,
    auditStatus,
    debouncedQuery,
    auditLogs.data?.map((entry) => entry.id),
  ]);
  const filterKeyRef = useRef(filterKey);

  useEffect(() => {
    filterKeyRef.current = filterKey;
    loadSeqRef.current += 1;
    setLoadingMore(false);
  }, [filterKey]);

  const olderEntries = extraAudit.key === filterKey ? extraAudit.items : [];
  const hasMore =
    extraAudit.key === filterKey && extraAudit.hasMore !== undefined
      ? extraAudit.hasMore
      : (auditLogs.data?.length ?? 0) >= AUDIT_PAGE_SIZE;
  const combinedLogs = useMemo(() => {
    const head = auditLogs.data ?? [];
    if (!olderEntries.length) return head;
    const seen = new Set(head.map((x) => x.id));
    return [...head, ...olderEntries.filter((x) => !seen.has(x.id))];
  }, [auditLogs.data, olderEntries]);
  const failedCount = combinedLogs.filter((x) => x.status !== "ok").length;
  const uniqueActors = new Set(combinedLogs.map((x) => x.actor).filter(Boolean))
    .size;

  async function loadMoreAudit() {
    const last = combinedLogs[combinedLogs.length - 1];
    if (!last || loadingMore || !hasMore) return;
    const reqSeq = ++loadSeqRef.current;
    const reqKey = filterKey;
    setLoadingMore(true);
    try {
      const q = buildAuditParams({
        limit: String(AUDIT_PAGE_SIZE),
        before_id: String(last.id),
      });
      const rows = await api<AuditLog[]>(`audit-logs?${q.toString()}`);
      if (loadSeqRef.current !== reqSeq || filterKeyRef.current !== reqKey) {
        return;
      }
      setExtraAudit((prev) => {
        const base = prev.key === reqKey ? prev.items : [];
        const seen = new Set([
          ...(auditLogs.data ?? []).map((x) => x.id),
          ...base.map((x) => x.id),
        ]);
        return {
          key: reqKey,
          items: [...base, ...rows.filter((x) => !seen.has(x.id))],
          hasMore: rows.length >= AUDIT_PAGE_SIZE,
        };
      });
    } catch (e) {
      if (loadSeqRef.current === reqSeq) {
        toast.error((e as Error).message);
      }
    } finally {
      if (loadSeqRef.current === reqSeq) {
        setLoadingMore(false);
      }
    }
  }

  async function handleExport(format: "csv" | "json") {
    if (exporting) return;
    setExporting(format);
    try {
      const count = await downloadAuditLogs(
        buildAuditParams({ format, all: "1" }, auditQuery),
      );
      toast.success(
        count === null
          ? t("auditLogs.exported")
          : t("auditLogs.exportCount", { count }),
      );
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setExporting(null);
    }
  }

  return (
    <div className={embedded ? "auditDrawerBody" : "auditPage"}>
      {embedded ? (
        <div className="auditHeadActions">
          <Button
            className="subtle sm"
            disabled={exporting !== null}
            onClick={() => void handleExport("csv")}
          >
            <Download size={13} aria-hidden="true" />
            {t("auditLogs.exportCsv")}
          </Button>
          <Button
            className="subtle sm"
            disabled={exporting !== null}
            onClick={() => void handleExport("json")}
          >
            <Download size={13} aria-hidden="true" />
            {t("auditLogs.exportJson")}
          </Button>
          <Button
            className="subtle sm"
            disabled={auditLogs.isFetching}
            onClick={() => {
              loadSeqRef.current += 1;
              setLoadingMore(false);
              setExtraAudit({ key: "", items: [] });
              void auditLogs.refetch();
            }}
          >
            <RefreshCw size={13} aria-hidden="true" />
            {t("refresh")}
          </Button>
        </div>
      ) : (
        <Card
          className="settingsCard auditHeroCard"
          aria-labelledby="settings-audit-title"
        >
          <div className="auditHeroTop">
            <div className="auditHeroTitle">
              <span className="auditIconTile">
                <FileText size={17} aria-hidden="true" />
              </span>
              <div>
                <h2 id="settings-audit-title">{t("auditLogs.title")}</h2>
                <p>{t("auditLogs.desc")}</p>
              </div>
            </div>
            <div className="auditHeadActions">
              <Button
                className="subtle sm"
                disabled={exporting !== null}
                onClick={() => void handleExport("csv")}
              >
                <Download size={14} aria-hidden="true" />
                {t("auditLogs.exportCsv")}
              </Button>
              <Button
                className="subtle sm"
                disabled={exporting !== null}
                onClick={() => void handleExport("json")}
              >
                <Download size={14} aria-hidden="true" />
                {t("auditLogs.exportJson")}
              </Button>
              <Button
                className="subtle sm"
                disabled={auditLogs.isFetching}
                onClick={() => {
                  loadSeqRef.current += 1;
                  setLoadingMore(false);
                  setExtraAudit({ key: "", items: [] });
                  void auditLogs.refetch();
                }}
              >
                <RefreshCw size={14} aria-hidden="true" />
                {t("refresh")}
              </Button>
            </div>
          </div>

          <dl className="auditStatStrip">
            <div className="auditStatBox">
              <dt>{t("auditLogs.metricLoaded")}</dt>
              <dd>{combinedLogs.length}</dd>
            </div>
            <div className="auditStatBox">
              <dt>{t("auditLogs.metricFailed")}</dt>
              <dd data-tone={failedCount > 0 ? "danger" : "success"}>
                {failedCount}
              </dd>
            </div>
            <div className="auditStatBox">
              <dt>{t("auditLogs.metricActors")}</dt>
              <dd>{uniqueActors}</dd>
            </div>
            <div className="auditStatBox">
              <dt>{t("auditLogs.metricRetention")}</dt>
              <dd>{t("auditLogs.retentionDays")}</dd>
            </div>
          </dl>
        </Card>
      )}

      <div
        className={
          embedded ? "auditDrawerList" : "card settingsCard auditListCard"
        }
      >
        <fieldset className="auditPills" aria-label={t("auditLogs.action")}>
          {auditActionCategories.map((cat) => (
            <button
              type="button"
              key={cat.value || "all"}
              className="auditPill"
              aria-pressed={auditAction === cat.value}
              onClick={() => setAuditAction(cat.value)}
            >
              {t(cat.labelKey)}
            </button>
          ))}
        </fieldset>

        <div className="auditFilters">
          <Select
            aria-label={t("auditLogs.status")}
            value={auditStatus}
            onChange={(e) => setAuditStatus(e.target.value)}
          >
            <option value="">{t("auditLogs.filterAllStatuses")}</option>
            <option value="ok">{t("auditLogs.ok")}</option>
            <option value="failed">{t("auditLogs.failed")}</option>
          </Select>
          <Input
            className="auditSearch"
            value={auditQuery}
            onChange={(e) => setAuditQuery(e.target.value)}
            placeholder={t("auditLogs.searchPlaceholder")}
          />
          {hasFilters && (
            <Button
              className="ghost sm"
              onClick={() => {
                setAuditAction("");
                setAuditStatus("");
                setAuditQuery("");
              }}
            >
              <RotateCcw size={13} aria-hidden="true" />
              {t("auditLogs.resetFilters")}
            </Button>
          )}
        </div>

        {auditLogs.error && (
          <p className="settingsFieldError" role="alert">
            {auditLogs.error.message}
          </p>
        )}

        {auditLogs.isPending ? (
          <Skeleton />
        ) : !combinedLogs.length ? (
          <div className="auditEmpty">
            <FileText size={20} aria-hidden="true" />
            <p>{t("auditLogs.empty")}</p>
          </div>
        ) : (
          <>
            <div className="auditTableWrap">
              <table className="auditTable" aria-label={t("auditLogs.title")}>
                <thead>
                  <tr>
                    <th scope="col">{t("auditLogs.time")}</th>
                    <th scope="col">{t("auditLogs.actor")}</th>
                    <th scope="col">{t("auditLogs.action")}</th>
                    <th scope="col">{t("auditLogs.target")}</th>
                    <th scope="col">{t("auditLogs.ip")}</th>
                    <th scope="col">{t("auditLogs.status")}</th>
                  </tr>
                </thead>
                <tbody>
                  {combinedLogs.map((entry) => {
                    const dt = new Date(entry.created_at * 1000);
                    const actionKey = entry.action.replace(/\./g, "_");
                    const actionTitle = t(
                      `auditLogs.actionNames.${actionKey}`,
                      {
                        defaultValue: entry.action,
                      },
                    );
                    return (
                      <tr key={entry.id}>
                        <td className="auditTime">
                          <time
                            dateTime={dt.toISOString()}
                            title={dt.toLocaleString(i18n.language)}
                          >
                            {dt.toLocaleString(i18n.language, {
                              month: "2-digit",
                              day: "2-digit",
                              hour: "2-digit",
                              minute: "2-digit",
                              second: "2-digit",
                            })}
                          </time>
                          <small>
                            {relativeTime(dt.getTime(), i18n.language)}
                          </small>
                        </td>
                        <td>{entry.actor || "—"}</td>
                        <td className="auditEvent">
                          <strong>{actionTitle}</strong>
                          {actionTitle !== entry.action && (
                            <code>{entry.action}</code>
                          )}
                        </td>
                        <td className="auditTarget">
                          <code>{entry.target || "—"}</code>
                          {entry.detail && (
                            <div className="auditDetail">{entry.detail}</div>
                          )}
                        </td>
                        <td className="font-mono tabular-nums">
                          {entry.client_ip || "—"}
                        </td>
                        <td>
                          <Badge
                            className={`auditStatus ${
                              entry.status === "ok" ? "success" : "danger"
                            }`}
                          >
                            {entry.status === "ok" ? (
                              <CheckCircle2 size={12} aria-hidden="true" />
                            ) : (
                              <XCircle size={12} aria-hidden="true" />
                            )}
                            {entry.status === "ok"
                              ? t("auditLogs.ok")
                              : t("auditLogs.failed")}
                          </Badge>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
            {hasMore && (
              <div className="auditFooter">
                <Button
                  className="subtle sm"
                  disabled={loadingMore}
                  onClick={() => void loadMoreAudit()}
                >
                  {t(loadingMore ? "loading" : "auditLogs.loadMore")}
                </Button>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
