import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertCircle,
  Box,
  Copy,
  Download,
  FileCode2,
  FileText,
  RefreshCw,
  RotateCcw,
} from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type Node,
  type NodeKernel,
  api,
  client,
  useResource,
} from "../../api";
import { copyText } from "../../clipboard";
import { CopyButton, ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Dialog,
  Input,
  Label,
  Select,
  Skeleton,
  Switch,
} from "../../components/ui";
import { stackLabel } from "./stackLabels";
import { type KernelCapabilities, displayJSON } from "./types";
import "./kernels.css";

interface KernelPreviewResponse {
  kernel_type: string;
  config: string;
  config_hash: string;
  synced_hash?: string;
  sync_status?: "synced" | "drifted" | "not_synced";
  redacted?: string;
}

const versionTokenRE = /(?:^|[\s(])(v?\d+\.\d+\.\d+(?:[-+][0-9A-Za-z.-]+)?)/;

function formatKernelVersion(raw?: string): string {
  const trimmed = raw?.trim() ?? "";
  if (!trimmed) return "";
  const match = trimmed.match(versionTokenRE);
  if (!match) return trimmed;
  const token = match[1];
  return token.startsWith("v") ? token : `v${token}`;
}

function classifyLogLine(line: string): "error" | "warn" | "info" {
  const lower = line.toLowerCase();
  if (
    lower.includes("error") ||
    lower.includes("fatal") ||
    lower.includes("panic") ||
    lower.includes("failed")
  )
    return "error";
  if (lower.includes("warn")) return "warn";
  return "info";
}

function KernelHash({ hash }: { hash: string }) {
  const { t } = useTranslation();
  async function copyFullHash() {
    try {
      if (await copyText(hash)) toast.success(t("copied"));
      else toast.error(t("failed"));
    } catch {
      toast.error(t("failed"));
    }
  }
  return (
    <button
      type="button"
      className="kernelHash"
      title={hash}
      aria-label={t("hostDetail.kernel.copyHash")}
      onClick={copyFullHash}
    >
      <span>{hash.slice(0, 12)}</span>
      <Copy size={11} aria-hidden="true" />
    </button>
  );
}

function Preview({ path }: { path: string }) {
  const { t } = useTranslation();
  const [redact, setRedact] = useState(true);
  const q = useResource<KernelPreviewResponse>(
    `${path}/preview?redact=${redact ? "1" : "0"}`,
  );
  if (q.error) return <ErrorState error={q.error} retry={q.refetch} />;
  if (!q.data) return <Skeleton />;
  const text = displayJSON(q.data.config);
  const fullHash = q.data.config_hash;
  const inSync = q.data.sync_status === "synced";
  const hasSynced =
    q.data.sync_status === "synced" || q.data.sync_status === "drifted";

  return (
    <div className="kernelModalStack">
      <div className="kernelModalToolbar">
        <div className="row wrap">
          <Badge className={inSync ? "success" : hasSynced ? "warning" : ""}>
            {t(
              inSync
                ? "hostDetail.kernel.inSync"
                : hasSynced
                  ? "hostDetail.kernel.drifted"
                  : "hostDetail.kernel.notSynced",
            )}
          </Badge>
          {fullHash && <KernelHash hash={fullHash} />}
        </div>
        <div className="row wrap">
          <Label className="kernelRedactToggle">
            <Switch
              checked={redact}
              onChange={(e) => setRedact(e.target.checked)}
            />
            <span>{t("hostDetail.kernel.redactSecrets")}</span>
          </Label>
          <CopyButton value={text} className="sm" />
        </div>
      </div>
      <pre className="kernelCodeBlock">{text}</pre>
    </div>
  );
}

function Logs({ path }: { path: string }) {
  const { t } = useTranslation();
  const [lines, setLines] = useState("200");
  const [filter, setFilter] = useState("");
  const [level, setLevel] = useState<"all" | "error" | "warn">("all");
  const [autoRefresh, setAutoRefresh] = useState(false);
  const q = useResource<{ lines: string[]; truncated?: boolean }>(
    `${path}/logs?lines=${lines}`,
    {
      refetchInterval: autoRefresh ? 3000 : undefined,
    },
  );
  const rawLines = q.data?.lines ?? [];
  const query = filter.trim().toLowerCase();
  const filtered = rawLines.filter((line) => {
    const kind = classifyLogLine(line);
    if (level === "error" && kind !== "error") return false;
    if (level === "warn" && kind !== "error" && kind !== "warn") return false;
    if (query && !line.toLowerCase().includes(query)) return false;
    return true;
  });
  return (
    <div className="kernelModalStack">
      <div className="kernelModalToolbar">
        <div className="row wrap">
          <Select
            aria-label={t("lines")}
            value={lines}
            onChange={(e) => setLines(e.target.value)}
          >
            <option value="100">100</option>
            <option value="200">200</option>
            <option value="500">500</option>
          </Select>
          <Select
            aria-label={t("hostDetail.kernel.logLevel")}
            value={level}
            onChange={(e) =>
              setLevel(e.target.value as "all" | "error" | "warn")
            }
          >
            <option value="all">{t("hostsUI.all")}</option>
            <option value="warn">WARN+</option>
            <option value="error">ERROR</option>
          </Select>
          <Input
            type="search"
            className="kernelLogSearch"
            aria-label={t("hostDetail.kernel.filterLogs")}
            placeholder={t("hostDetail.kernel.filterLogs")}
            value={filter}
            onChange={(e) => setFilter(e.target.value)}
          />
        </div>
        <div className="row wrap">
          <Label className="kernelRedactToggle">
            <Switch
              checked={autoRefresh}
              onChange={(e) => setAutoRefresh(e.target.checked)}
            />
            <span>{t("hostDetail.kernel.autoRefresh")}</span>
          </Label>
          <Button
            className="sm"
            disabled={q.isFetching}
            onClick={() => q.refetch()}
          >
            <RefreshCw size={13} aria-hidden="true" />
            {t("refresh")}
          </Button>
          <CopyButton value={filtered.join("\n")} className="sm" />
        </div>
      </div>
      {q.error ? (
        <ErrorState error={q.error} retry={q.refetch} />
      ) : q.data ? (
        <div className="terminal kernelLogViewer">
          {q.data?.truncated && (
            <div>
              {t("hostDetail.kernel.logsTruncated", { count: rawLines.length })}
            </div>
          )}
          {filtered.length ? (
            filtered.map((line, index) => (
              <div
                key={`${index}-${line.slice(0, 24)}`}
                className={`kernelLogLine is-${classifyLogLine(line)}`}
              >
                {line}
              </div>
            ))
          ) : (
            <div className="kernelLogEmpty">{t("noLogs")}</div>
          )}
        </div>
      ) : (
        <Skeleton />
      )}
    </div>
  );
}

export function KernelCard({
  node,
  cap,
  embedded = false,
}: {
  node: Node;
  cap: KernelCapabilities;
  embedded?: boolean;
}) {
  const { t } = useTranslation();
  const state: NodeKernel | undefined = node.kernels?.find(
    (k) => k.kernel_type === cap.type,
  );
  const [modal, open] = useState<"install" | "preview" | "logs" | null>(null);
  const [version, setVersion] = useState("latest");
  const [customVersion, setCustomVersion] = useState(false);
  const [sha256, setSha256] = useState("");
  const path = `nodes/${node.id}/kernels/${cap.type}`;
  const releases = useQuery({
    queryKey: ["kernel-releases", cap.type],
    queryFn: () =>
      api<{
        kernel_type: string;
        releases: { tag: string; name: string; published_at: string }[];
        error?: string;
      }>(`kernels/${cap.type}/releases`),
    enabled: modal === "install",
    staleTime: 10 * 60 * 1000,
  });
  const mutation = useMutation({
    mutationFn: (action: "install" | "restart" | "sync") =>
      api(
        `${path}/${action}`,
        "POST",
        action === "install"
          ? { version: version.trim(), sha256: sha256.trim() || undefined }
          : undefined,
      ),
    onSuccess: () => {
      open(null);
      void client.invalidateQueries({ queryKey: ["nodes"] });
      void client.invalidateQueries({ queryKey: [`nodes/${node.id}`] });
      toast.success(t("saved"));
    },
    onError: (e) => toast.error(e.message),
  });
  const unavailable = !node.online || mutation.isPending;
  const installed = Boolean(state?.installed || state?.running);
  const running = Boolean(state?.running && node.online);
  const rawVersion = state?.version?.trim() ?? "";
  const shortVersion = formatKernelVersion(rawVersion);
  const sync = node.sync_results?.[cap.type];
  const stats = node.access_logs?.[cap.type];
  const installLabel = t(installed ? "install" : "hostDetail.kernel.install");
  const [refreshingReleases, setRefreshingReleases] = useState(false);

  const status = !installed
    ? "notInstalled"
    : !node.online
      ? "offline"
      : running
        ? "running"
        : "stopped";
  const hasError = Boolean(state?.last_error?.trim() || sync?.error);
  const statusTone =
    status === "running"
      ? "success"
      : status === "stopped"
        ? hasError
          ? "danger"
          : "warning"
        : "";

  const configBadge = sync?.error ? (
    <Badge className="danger">
      {t(`hostDetail.syncFailure.${sync.error}`)}
    </Badge>
  ) : sync?.pending ? (
    <Badge className="info">{t("hostDetail.syncPending")}</Badge>
  ) : state?.last_error?.trim() ? (
    <Badge className="danger">{t("hostDetail.kernel.configError")}</Badge>
  ) : sync?.attempted_at || state?.config_hash ? (
    <Badge className="success">
      {t(
        sync?.attempted_at
          ? "hostDetail.syncOK"
          : "hostDetail.kernel.configApplied",
      )}
    </Badge>
  ) : (
    <Badge>{t("hostDetail.kernel.configMissing")}</Badge>
  );

  const protocols = cap.protocols ?? [];
  const visibleProtocols = protocols.slice(0, 6);
  const extraProtocols = protocols.length - visibleProtocols.length;

  return (
    <article
      className={`kernelCard${embedded ? " isEmbedded" : ""}`}
      data-state={status}
      data-error={hasError || undefined}
      aria-label={cap.name}
    >
      <header className="kernelCardHead">
        <div className="kernelCardIdentity">
          <span className="kernelCardIcon" aria-hidden="true">
            <Box size={16} />
          </span>
          <div className="kernelCardTitleGroup">
            <h3>{cap.name}</h3>
            {installed ? (
              <small
                className="kernelVersion"
                title={rawVersion || t("hostsUI.unknown")}
              >
                {shortVersion || t("hostsUI.unknown")}
              </small>
            ) : (
              <small
                className="kernelSubtitle"
                title={cap.release_repo || undefined}
              >
                {cap.release_repo || t("hostDetail.kernel.readyToInstall")}
              </small>
            )}
          </div>
        </div>
        <Badge className={statusTone}>
          {installed && <b />}
          {t(status)}
        </Badge>
      </header>

      <div className="kernelCardBody">
        {installed ? (
          <div className="kernelSpecBar">
            <div className="kernelSpecCell">
              <span className="kernelSpecLabel">
                {t("hostDetail.kernel.syncStatus")}
              </span>
              <div className="kernelSpecValue">
                {configBadge}
                {state?.config_hash && <KernelHash hash={state.config_hash} />}
              </div>
            </div>
            <div className="kernelSpecCell">
              <span className="kernelSpecLabel">
                {t("hostDetail.kernel.accessLog")}
              </span>
              <div className="kernelSpecValue">
                {stats ? (
                  <span
                    className={
                      stats.dropped || stats.delivery_errors
                        ? "kernelLogStat hasDropped"
                        : "kernelLogStat"
                    }
                  >
                    {t("hostDetail.logStats", stats)}
                    {stats.delivery_errors
                      ? t("hostDetail.deliveryErrors", {
                          count: stats.delivery_errors,
                        })
                      : null}
                  </span>
                ) : (
                  <span className="kernelLogStat isMuted">—</span>
                )}
              </div>
            </div>
          </div>
        ) : (
          <div className="kernelSpecBar isUninstalled">
            <div className="kernelSpecCell isFull">
              <span className="kernelSpecLabel">
                {t("hostDetail.kernel.supportedProtocols")}
              </span>
              {visibleProtocols.length > 0 ? (
                <div className="kernelProtocolList">
                  {visibleProtocols.map((p) => (
                    <span key={p.protocol} className="kernelProtocolChip">
                      {stackLabel(p.protocol, t)}
                    </span>
                  ))}
                  {extraProtocols > 0 && (
                    <span className="kernelProtocolChip isMore">
                      +{extraProtocols}
                    </span>
                  )}
                </div>
              ) : (
                <span className="kernelLogStat isMuted">
                  {t("hostDetail.kernel.notInstalledHint")}
                </span>
              )}
            </div>
          </div>
        )}

        {!installed && (sync?.error || sync?.pending) && (
          <div className="kernelSyncNotice">{configBadge}</div>
        )}

        {state?.last_error?.trim() && (
          <p className="kernelError" role="alert">
            <AlertCircle size={14} aria-hidden="true" />
            <span>{state.last_error}</span>
          </p>
        )}
      </div>

      <footer className="kernelCardFoot">
        <div className="kernelOperations">
          {installed ? (
            <>
              <Button
                title={t("sync")}
                aria-label={t("sync")}
                className="sm subtle"
                disabled={unavailable}
                onClick={() => mutation.mutate("sync")}
              >
                <RefreshCw size={13} aria-hidden="true" />
                {t("hostDetail.kernel.sync")}
              </Button>
              <Button
                title={t("restart")}
                aria-label={t("restart")}
                className="sm"
                disabled={unavailable}
                onClick={() => mutation.mutate("restart")}
              >
                <RotateCcw size={13} aria-hidden="true" />
                {t("hostDetail.kernel.restart")}
              </Button>
              <Button
                title={installLabel}
                aria-label={installLabel}
                className="sm"
                disabled={unavailable}
                onClick={() => {
                  setVersion("latest");
                  setCustomVersion(false);
                  setSha256("");
                  open("install");
                }}
              >
                <Download size={13} aria-hidden="true" />
                {t("hostDetail.kernel.upgrade")}
              </Button>
            </>
          ) : (
            <Button
              className="sm primary"
              title={installLabel}
              aria-label={installLabel}
              disabled={unavailable}
              onClick={() => {
                setVersion("latest");
                setCustomVersion(false);
                setSha256("");
                open("install");
              }}
            >
              <Download size={13} aria-hidden="true" />
              {installLabel}
            </Button>
          )}
        </div>
        <div className="kernelDiagnostics">
          <Button
            title={t("preview")}
            aria-label={t("preview")}
            className="sm ghost"
            disabled={mutation.isPending}
            onClick={() => open("preview")}
          >
            <FileCode2 size={14} aria-hidden="true" />
            {t("hostDetail.kernel.preview")}
          </Button>
          <Button
            title={t("logs")}
            aria-label={t("logs")}
            className="sm ghost"
            disabled={unavailable}
            onClick={() => open("logs")}
          >
            <FileText size={14} aria-hidden="true" />
            {t("hostDetail.kernel.logs")}
          </Button>
        </div>
      </footer>

      {modal && (
        <Dialog
          variant="modal"
          size={modal === "install" ? "md" : "xl"}
          title={`${cap.name} · ${modal === "install" ? installLabel : t(modal)}`}
          onClose={() => {
            if (!mutation.isPending) open(null);
          }}
        >
          {modal === "logs" ? (
            <Logs path={path} />
          ) : modal === "preview" ? (
            <Preview path={path} />
          ) : (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                mutation.mutate("install");
              }}
            >
              <Label>
                {t("version")}
                <div className="kernelVersionRow">
                  <Select
                    className="kernelVersionSelect"
                    value={customVersion ? "__custom__" : version}
                    onChange={(e) => {
                      const val = e.target.value;
                      setSha256("");
                      if (val === "__custom__") {
                        setCustomVersion(true);
                        if (version === "latest") setVersion("");
                      } else {
                        setCustomVersion(false);
                        setVersion(val);
                      }
                    }}
                  >
                    <option value="latest">
                      latest ({t("hostDetail.kernel.latestOption")})
                    </option>
                    {!customVersion &&
                      version !== "latest" &&
                      !releases.data?.releases.some(
                        (release) => release.tag === version,
                      ) && <option value={version}>{version}</option>}
                    {(releases.data?.releases ?? []).map((rel) => {
                      const date = rel.published_at
                        ? ` (${rel.published_at.slice(0, 10)})`
                        : "";
                      return (
                        <option key={rel.tag} value={rel.tag}>
                          {rel.tag}
                          {date}
                        </option>
                      );
                    })}
                    <option value="__custom__">
                      {t("hostDetail.kernel.customVersion")}
                    </option>
                  </Select>
                  <Button
                    className="sm ghost"
                    disabled={releases.isFetching || refreshingReleases}
                    aria-label={t("refresh")}
                    title={t("refresh")}
                    onClick={async () => {
                      setRefreshingReleases(true);
                      try {
                        const fresh = await api<{
                          kernel_type: string;
                          releases: {
                            tag: string;
                            name: string;
                            published_at: string;
                          }[];
                          error?: string;
                        }>(`kernels/${cap.type}/releases?force=1`);
                        client.setQueryData(
                          ["kernel-releases", cap.type],
                          fresh,
                        );
                      } catch (err) {
                        toast.error(
                          err instanceof Error ? err.message : String(err),
                        );
                      } finally {
                        setRefreshingReleases(false);
                      }
                    }}
                  >
                    <RefreshCw
                      size={14}
                      className={refreshingReleases ? "uiSpin" : undefined}
                      aria-hidden="true"
                    />
                  </Button>
                </div>
              </Label>
              {releases.isFetching && (
                <small>{t("hostDetail.kernel.loadingVersions")}</small>
              )}
              {releases.data?.error && (
                <small>
                  {t("hostDetail.kernel.versionsUnavailable", {
                    detail: releases.data.error,
                  })}
                </small>
              )}
              {customVersion && (
                <Label>
                  {t("hostDetail.kernel.customVersionInput")}
                  <Input
                    required
                    placeholder="v1.12.0"
                    value={version}
                    onChange={(e) => {
                      setVersion(e.target.value);
                      setSha256("");
                    }}
                  />
                </Label>
              )}
              <Label>
                {t("kernelArchiveSHA256")}
                <Input
                  value={sha256}
                  pattern="[A-Fa-f0-9]{64}"
                  onChange={(e) => setSha256(e.target.value.trim())}
                  spellCheck={false}
                />
              </Label>
              <Button
                className="primary"
                type="submit"
                disabled={unavailable || !version.trim()}
              >
                {installLabel}
              </Button>
            </form>
          )}
        </Dialog>
      )}
    </article>
  );
}
