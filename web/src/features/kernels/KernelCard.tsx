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
  const q = useResource<{ lines: string[] }>(`${path}/logs?lines=${lines}`, {
    refetchInterval: autoRefresh ? 3000 : undefined,
  });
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
}: { node: Node; cap: KernelCapabilities }) {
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
  const running = state?.running && node.online;
  const versionLabel = state?.version?.trim();
  const sync = node.sync_results?.[cap.type];
  const stats = node.access_logs?.[cap.type];
  const installLabel = t(installed ? "install" : "hostDetail.kernel.install");
  const [refreshingReleases, setRefreshingReleases] = useState(false);

  const status = !node.online
    ? "offline"
    : !installed
      ? "notInstalled"
      : running
        ? "running"
        : "stopped";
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

  return (
    <section className="kernelControl" aria-label={cap.name}>
      <div className="kernelRow">
        <header className="kernelIdentity">
          <span className="sectionCardIcon">
            <Box size={16} aria-hidden="true" />
          </span>
          <div>
            <h3>{cap.name}</h3>
            {installed && (
              <small title={versionLabel}>
                {versionLabel || t("hostsUI.unknown")}
              </small>
            )}
          </div>
        </header>
        <div className="kernelStatus">
          <Badge
            className={
              running ? "success" : status === "stopped" ? "warning" : ""
            }
          >
            <b />
            {t(status)}
          </Badge>
        </div>
        <div className="kernelConfig" title={t("hostDetail.kernel.syncStatus")}>
          {(installed || sync?.error || sync?.pending) && configBadge}
          {installed && state?.config_hash && (
            <KernelHash hash={state.config_hash} />
          )}
        </div>
        {installed && stats && (
          <small
            className={stats.dropped ? "kernelStats hasDropped" : "kernelStats"}
          >
            {t("hostDetail.logStats", stats)}
          </small>
        )}
        <footer className="kernelActions">
          <div className="kernelOperations">
            {installed && (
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
              </>
            )}
            <Button
              className="sm"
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
              {installed ? t("hostDetail.kernel.upgrade") : installLabel}
            </Button>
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
      </div>
      {state?.last_error && (
        <p className="kernelError" role="alert">
          <AlertCircle size={15} aria-hidden="true" />
          <span>{state.last_error}</span>
        </p>
      )}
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
                    onChange={(e) => setVersion(e.target.value)}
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
    </section>
  );
}
