import { useMutation, useQuery } from "@tanstack/react-query";
import {
  AlertTriangle,
  CheckCircle2,
  Layers,
  Loader2,
  RefreshCw,
  Sparkles,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type Certificate,
  type InboundBlueprint,
  type InboundDeployment,
  type InboundPreviewResponse,
  type Node,
  api,
  createIdempotencyKey,
  useResource,
} from "../../api";
import { ErrorState } from "../../components/common";
import {
  Badge,
  Button,
  Dialog,
  Input,
  Label,
  Select,
  Switch,
} from "../../components/ui";
import type { Key } from "../../i18n";
import { invalidateInbounds, useInboundDeployment } from "./invalidateInbounds";
import "./kernels.css";

const blueprintPresetKeys = {
  reality_hy2: {
    name: "blueprints.presets.reality_hy2.name",
    desc: "blueprints.presets.reality_hy2.desc",
  },
  reality_only: {
    name: "blueprints.presets.reality_only.name",
    desc: "blueprints.presets.reality_only.desc",
  },
  full_stack: {
    name: "blueprints.presets.full_stack.name",
    desc: "blueprints.presets.full_stack.desc",
  },
  residential_exit: {
    name: "blueprints.presets.residential_exit.name",
    desc: "blueprints.presets.residential_exit.desc",
  },
} as const satisfies Record<string, { name: Key; desc: Key }>;

export function localizedBlueprint(
  t: (key: Key) => string,
  bp: InboundBlueprint,
): { name: string; desc: string } {
  if (Object.hasOwn(blueprintPresetKeys, bp.id)) {
    const keys = blueprintPresetKeys[bp.id as keyof typeof blueprintPresetKeys];
    return { name: t(keys.name), desc: t(keys.desc) };
  }
  return { name: bp.name, desc: bp.description };
}

function isCertUsable(cert: Certificate): boolean {
  if (
    cert.status === "expired" ||
    cert.status === "not_yet_valid" ||
    cert.status === "invalid"
  ) {
    return false;
  }
  if (cert.not_after > 0 && cert.not_after * 1000 <= Date.now()) {
    return false;
  }
  return true;
}

export function BlueprintModal({
  hosts,
  defaultNodeId,
  onClose,
}: {
  hosts: Node[];
  defaultNodeId?: number;
  onClose: () => void;
}) {
  const { t } = useTranslation();
  const blueprints = useResource<InboundBlueprint[]>("blueprints");
  const certs = useResource<Certificate[]>("certificates");
  const [nodeId, setNodeId] = useState<number>(
    defaultNodeId ?? hosts[0]?.id ?? 0,
  );
  const [blueprintId, setBlueprintId] = useState("reality_hy2");
  const [certId, setCertId] = useState("");
  const [autoSni, setAutoSni] = useState(true);
  const [realitySni, setRealitySni] = useState("");
  const [hy2HopPorts, setHy2HopPorts] = useState("");
  const [hy2Obfs, setHy2Obfs] = useState(false);
  const [skipTlsWithoutCert, setSkipTlsWithoutCert] = useState(false);
  const [deploymentId, setDeploymentId] = useState<number | null>(null);
  const idemKeyRef = useRef(createIdempotencyKey());
  const prevFingerprintRef = useRef("");

  const requestFingerprint = JSON.stringify({
    nodeId,
    blueprintId,
    certId,
    autoSni,
    realitySni: realitySni.trim(),
    hy2HopPorts: hy2HopPorts.trim(),
    hy2Obfs,
    skipTlsWithoutCert,
  });
  useEffect(() => {
    if (
      prevFingerprintRef.current &&
      prevFingerprintRef.current !== requestFingerprint
    ) {
      idemKeyRef.current = createIdempotencyKey();
    }
    prevFingerprintRef.current = requestFingerprint;
  }, [requestFingerprint]);

  const selected = (blueprints.data ?? []).find((b) => b.id === blueprintId);

  const previewQ = useQuery({
    queryKey: ["blueprint-preview", nodeId, requestFingerprint],
    enabled: nodeId > 0 && !deploymentId,
    queryFn: () =>
      api<InboundPreviewResponse>(
        `nodes/${nodeId}/blueprints/preview`,
        "POST",
        {
          blueprint_id: blueprintId,
          cert_id: certId ? Number(certId) : null,
          auto_sni: autoSni,
          reality_sni: autoSni ? undefined : realitySni.trim() || undefined,
          hy2_hop_ports: hy2HopPorts.trim() || undefined,
          hy2_obfs: hy2Obfs,
          skip_tls_without_cert: skipTlsWithoutCert,
        },
      ),
    retry: false,
  });

  const deploymentQ = useInboundDeployment(nodeId, deploymentId);

  const apply = useMutation({
    mutationFn: () =>
      api<{
        created: { name: string; port: number }[];
        reality_sni?: string;
        skipped?: string[];
        deployment_id?: number;
        deployment_status?: string;
      }>(
        `nodes/${nodeId}/blueprints/apply`,
        "POST",
        {
          blueprint_id: blueprintId,
          cert_id: certId ? Number(certId) : null,
          auto_sni: autoSni,
          reality_sni: autoSni ? undefined : realitySni.trim() || undefined,
          hy2_hop_ports: hy2HopPorts.trim() || undefined,
          hy2_obfs: hy2Obfs,
          skip_tls_without_cert: skipTlsWithoutCert,
          preview_revision: previewQ.data?.revision || undefined,
        },
        { idempotencyKey: idemKeyRef.current },
      ),
    onSuccess: (res) => {
      invalidateInbounds(nodeId);
      if (res.deployment_id && res.deployment_id > 0) {
        setDeploymentId(res.deployment_id);
        return;
      }
      if (res.skipped?.length)
        toast.warning(
          t("blueprints.partial", {
            count: res.created.length,
            reasons: res.skipped.join(", "),
          }),
        );
      else
        toast.success(
          t("blueprints.applied", {
            count: res.created.length,
            sni: res.reality_sni || "—",
          }),
        );
      onClose();
    },
    onError: (e) => toast.error(e.message),
  });

  const retryMut = useMutation({
    mutationFn: () =>
      api<InboundDeployment>(
        `nodes/${nodeId}/inbound-deployments/${deploymentId}/retry`,
        "POST",
      ),
    onSuccess: () => {
      void deploymentQ.refetch();
      invalidateInbounds(nodeId);
      toast.success(t("blueprints.retryStarted"));
    },
    onError: (e) => toast.error(e.message),
  });

  const hasHy2 = selected?.items.some((i) => i.protocol === "hysteria2");
  const preview =
    previewQ.isSuccess && !previewQ.isFetching ? previewQ.data : undefined;
  const deployableCount =
    preview?.items?.filter((i) => i.action === "create").length ?? 0;
  const allSkipped = Boolean(preview?.valid && deployableCount === 0);
  const canDeploy =
    nodeId > 0 && !apply.isPending && !!preview?.valid && !allSkipped;

  if (deploymentId !== null) {
    const dep = deploymentQ.data;
    const canRetry =
      Boolean(dep) &&
      ((dep?.failed_count ?? 0) > 0 ||
        dep?.status === "failed" ||
        dep?.status === "partial_failed" ||
        dep?.status === "unverified");
    return (
      <Dialog title={t("blueprints.deployProgressTitle")} onClose={onClose}>
        <div className="stack" style={{ gap: 12 }}>
          {deploymentQ.error ? (
            <ErrorState error={deploymentQ.error} retry={deploymentQ.refetch} />
          ) : !dep ? (
            <div className="row" style={{ gap: 8 }}>
              <Loader2 size={15} className="uiSpin" aria-hidden="true" />
              <span>{t("loading")}</span>
            </div>
          ) : (
            <>
              <div className="row spread" style={{ flexWrap: "wrap", gap: 8 }}>
                <div className="row" style={{ gap: 6 }}>
                  {dep.status === "deployed" ? (
                    <CheckCircle2
                      size={16}
                      style={{ color: "var(--success)" }}
                      aria-hidden="true"
                    />
                  ) : deploymentQ.terminal ? (
                    <AlertTriangle
                      size={16}
                      style={{ color: "var(--destructive)" }}
                      aria-hidden="true"
                    />
                  ) : (
                    <Loader2 size={15} className="uiSpin" aria-hidden="true" />
                  )}
                  <strong>
                    {t(`wizard.deployStatus.${dep.status}`, {
                      defaultValue: dep.status,
                    })}
                  </strong>
                </div>
                <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                  <Badge className="success">
                    {t("blueprints.counts.deployed", {
                      count: dep.deployed_count ?? 0,
                    })}
                  </Badge>
                  <Badge className="warning">
                    {t("blueprints.counts.waiting", {
                      count: dep.waiting_count ?? 0,
                    })}
                  </Badge>
                  <Badge>
                    {t("blueprints.counts.skipped", {
                      count: dep.skipped_count ?? 0,
                    })}
                  </Badge>
                  {(dep.failed_count ?? 0) > 0 && (
                    <Badge className="danger">
                      {t("blueprints.counts.failed", {
                        count: dep.failed_count ?? 0,
                      })}
                    </Badge>
                  )}
                </div>
              </div>
              {dep.last_error && (
                <div
                  role="alert"
                  style={{ fontSize: 12, color: "var(--destructive)" }}
                >
                  {dep.last_error}
                </div>
              )}
              <div className="stack" style={{ gap: 6 }}>
                {(dep.items ?? []).map((it) => (
                  <div
                    key={it.id}
                    className="panelMuted row spread"
                    style={{ padding: "8px 10px", gap: 8, flexWrap: "wrap" }}
                  >
                    <div className="stack" style={{ gap: 2 }}>
                      <div className="row" style={{ gap: 6 }}>
                        <strong>{it.name}</strong>
                        <small className="muted">
                          {it.kernel_type} · {it.protocol}
                          {it.port ? ` :${it.port}` : ""}
                        </small>
                      </div>
                      {(it.error || it.reason) && (
                        <small
                          style={{
                            color: it.error
                              ? "var(--destructive)"
                              : "var(--muted-foreground)",
                          }}
                        >
                          {it.error || it.reason}
                        </small>
                      )}
                    </div>
                    <Badge
                      className={
                        it.status === "deployed"
                          ? "success"
                          : it.status === "failed"
                            ? "danger"
                            : it.status === "skipped"
                              ? undefined
                              : "warning"
                      }
                    >
                      {t(`wizard.deployStatus.${it.status}`, {
                        defaultValue: it.status,
                      })}
                    </Badge>
                  </div>
                ))}
              </div>
            </>
          )}
          <div className="row" style={{ justifyContent: "flex-end", gap: 8 }}>
            {!deploymentQ.error && canRetry && (
              <Button
                type="button"
                className="subtle"
                disabled={retryMut.isPending}
                onClick={() => retryMut.mutate()}
              >
                <RefreshCw size={14} aria-hidden="true" />
                {t("blueprints.retryFailed")}
              </Button>
            )}
            <Button type="button" className="primary" onClick={onClose}>
              {t("close")}
            </Button>
          </div>
        </div>
      </Dialog>
    );
  }

  return (
    <Dialog title={t("blueprints.title")} onClose={onClose}>
      <form
        className="stack"
        style={{ gap: 14 }}
        onSubmit={(e) => {
          e.preventDefault();
          if (canDeploy) apply.mutate();
        }}
      >
        <p className="muted" style={{ margin: 0 }}>
          {t("blueprints.desc")}
        </p>

        {!defaultNodeId && (
          <div className="stack" style={{ gap: 4 }}>
            <Label>{t("ownerHost")}</Label>
            <Select
              value={String(nodeId)}
              onChange={(e) => setNodeId(Number(e.target.value))}
            >
              {hosts.map((h) => (
                <option key={h.id} value={String(h.id)}>
                  {h.name} {h.host ? `(${h.host})` : ""}
                </option>
              ))}
            </Select>
          </div>
        )}

        <div className="stack" style={{ gap: 8 }}>
          <Label>{t("blueprints.choose")}</Label>
          <div className="stack" style={{ gap: 8 }}>
            {(blueprints.data ?? []).map((bp) => {
              const active = bp.id === blueprintId;
              const label = localizedBlueprint(t, bp);
              return (
                <button
                  key={bp.id}
                  type="button"
                  className="blueprintOption"
                  aria-pressed={active}
                  onClick={() => setBlueprintId(bp.id)}
                >
                  <div className="row spread" style={{ gap: 8 }}>
                    <strong>
                      <Layers
                        size={14}
                        aria-hidden="true"
                        style={{ verticalAlign: "-2px", marginRight: 6 }}
                      />
                      {label.name}
                    </strong>
                    {bp.requires_cert && (
                      <Badge>{t("blueprints.needsCert")}</Badge>
                    )}
                  </div>
                  <small className="muted">{label.desc}</small>
                </button>
              );
            })}
          </div>
        </div>

        {selected?.requires_cert && (
          <div className="stack" style={{ gap: 6 }}>
            <Label>{t("certificates")}</Label>
            <Select value={certId} onChange={(e) => setCertId(e.target.value)}>
              <option value="">{t("blueprints.autoMatchCert")}</option>
              {(certs.data ?? []).map((c) => {
                const usable = isCertUsable(c);
                return (
                  <option key={c.id} value={String(c.id)} disabled={!usable}>
                    {c.name} ({c.domain}){!usable ? ` · ${t("expired")}` : ""}
                  </option>
                );
              })}
            </Select>
            <Label className="row spread">
              <span>{t("blueprints.skipTlsWithoutCert")}</span>
              <Switch
                checked={skipTlsWithoutCert}
                onChange={(e) => setSkipTlsWithoutCert(e.target.checked)}
              />
            </Label>
          </div>
        )}

        <div className="stack" style={{ gap: 6 }}>
          <Label className="row spread">
            <span>
              <Sparkles
                size={14}
                aria-hidden="true"
                style={{ verticalAlign: "-2px", marginRight: 4 }}
              />
              {t("blueprints.autoSni")}
            </span>
            <Switch
              checked={autoSni}
              onChange={(e) => setAutoSni(e.target.checked)}
            />
          </Label>
          {autoSni ? (
            <small className="muted">{t("blueprints.autoSniHint")}</small>
          ) : (
            <div className="stack" style={{ gap: 4 }}>
              <Label>{t("blueprints.customSni")}</Label>
              <Input
                value={realitySni}
                placeholder="www.openssl.org"
                onChange={(e) => setRealitySni(e.target.value)}
              />
            </div>
          )}
        </div>

        {hasHy2 && (
          <div className="stack" style={{ gap: 8 }}>
            <div className="stack" style={{ gap: 4 }}>
              <Label>{t("hy2_hop_ports")}</Label>
              <Input
                value={hy2HopPorts}
                placeholder="20000-20999"
                onChange={(e) => setHy2HopPorts(e.target.value)}
              />
            </div>
            <Label className="row spread">
              <span>{t("blueprints.hy2Obfs")}</span>
              <Switch
                checked={hy2Obfs}
                onChange={(e) => setHy2Obfs(e.target.checked)}
              />
            </Label>
          </div>
        )}

        {/* Per-item preflight preview */}
        {previewQ.error && (
          <ErrorState error={previewQ.error} retry={previewQ.refetch} />
        )}
        {previewQ.isFetching && (
          <Loader2 size={15} className="uiSpin" aria-label={t("loading")} />
        )}
        {preview && (
          <div className="panelMuted stack" style={{ padding: 10, gap: 8 }}>
            <div className="row spread">
              <strong style={{ fontSize: 12 }}>
                {t("blueprints.previewTitle")}
              </strong>
              <div className="row" style={{ gap: 6 }}>
                {!preview.node_online && (
                  <Badge className="warning">
                    {t("blueprints.offlineQueueHint")}
                  </Badge>
                )}
                {(preview.missing_kernels?.length ?? 0) > 0 && (
                  <Badge className="info">
                    {t("blueprints.autoInstallKernels", {
                      kernels: preview.missing_kernels?.join(", "),
                    })}
                  </Badge>
                )}
              </div>
            </div>
            {(preview.errors?.length ?? 0) > 0 && (
              <div className="stack" style={{ gap: 4 }}>
                {preview.errors?.map((err) => (
                  <div
                    key={`${err.code}-${err.field ?? ""}`}
                    role="alert"
                    style={{ fontSize: 12, color: "var(--destructive)" }}
                  >
                    {err.message}
                  </div>
                ))}
              </div>
            )}
            {allSkipped && (
              <small style={{ color: "var(--warning)" }}>
                {t("blueprints.allSkipped")}
              </small>
            )}
            <div className="stack" style={{ gap: 6 }}>
              {(preview.items ?? []).map((it) => (
                <div
                  key={it.key ?? it.name}
                  className="row spread"
                  style={{ gap: 8, flexWrap: "wrap", fontSize: 12 }}
                >
                  <div className="stack" style={{ gap: 2 }}>
                    <div className="row" style={{ gap: 6 }}>
                      <strong>{it.name}</strong>
                      <span className="muted">
                        {it.kernel_type} · {it.protocol} · {it.listen}:{it.port}
                        {it.networks?.length
                          ? ` (${it.networks.join("/").toUpperCase()})`
                          : ""}
                      </span>
                    </div>
                    {it.reason && <small className="muted">{it.reason}</small>}
                  </div>
                  <Badge
                    className={
                      it.action === "create"
                        ? "success"
                        : it.action === "conflict"
                          ? "danger"
                          : "warning"
                    }
                  >
                    {t(`blueprints.actions.${it.action}`, {
                      defaultValue: it.action,
                    })}
                  </Badge>
                </div>
              ))}
            </div>
          </div>
        )}

        <div className="row" style={{ justifyContent: "flex-end", gap: 8 }}>
          <Button
            className="ghost"
            onClick={onClose}
            disabled={apply.isPending}
          >
            {t("cancel")}
          </Button>
          <Button type="submit" className="primary" disabled={!canDeploy}>
            {t(apply.isPending ? "loading" : "blueprints.deploy")}
          </Button>
        </div>
      </form>
    </Dialog>
  );
}
