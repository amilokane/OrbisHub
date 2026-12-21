import type { TFunction } from "i18next";
import { Loader2, RefreshCw } from "lucide-react";
import { useCallback, useId, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
  type RealityCheckItem,
  type RealitySNIProbeResponse,
  type RealitySNIVerifyResponse,
  api,
} from "../../api";

export function normalizeRealitySNIInput(raw: string): string {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[,\s]+/)) {
    const cleaned = part
      .trim()
      .replace(/^[a-zA-Z][a-zA-Z0-9+.-]*:\/\//, "")
      .replace(/^[^@/]*@/, "")
      .split(/[/?#]/)[0]
      .replace(/:\d+$/, "")
      .replace(/\.+$/, "")
      .trim()
      .toLowerCase();
    if (!cleaned || seen.has(cleaned)) continue;
    seen.add(cleaned);
    out.push(cleaned);
  }
  return out.join(", ");
}

export function primaryDomain(raw: string): string {
  const first = normalizeRealitySNIInput(raw)
    .split(",")
    .map((s) => s.trim())
    .find(Boolean);
  return first ?? "";
}

function verificationIssues(result: RealitySNIVerifyResponse, t: TFunction) {
  const { tls13_h2, non_cf, no_cn_cdn, cn_reachable } = result.checks;
  const issue = (check: RealityCheckItem) =>
    check.status === "warn" || check.status === "fail";
  const issues: string[] = [];
  if (issue(tls13_h2))
    issues.push(t("wizard.realitySni.tlsFailed", "TLS 1.3 + H2 failed"));
  if (issue(non_cf))
    issues.push(t("wizard.realitySni.cloudflare", "Cloudflare detected"));
  if (issue(no_cn_cdn))
    issues.push(
      no_cn_cdn.ip
        ? t("wizard.realitySni.checks.cnCdnDetected", { ip: no_cn_cdn.ip })
        : t("wizard.realitySni.cnCdn", "Mainland China CDN detected"),
    );
  if (issue(cn_reachable))
    issues.push(
      cn_reachable.total
        ? t("wizard.realitySni.checks.cnReachableCount", {
            ok: cn_reachable.reachable ?? 0,
            total: cn_reachable.total,
          })
        : t("wizard.realitySni.checks.cnTimeout"),
    );
  if (result.is_redirect)
    issues.push(
      t("wizard.realitySni.redirect", "HTTP {{status}} redirect", {
        status: result.http_status ?? "3xx",
      }),
    );
  return (
    issues.join(t("management.separator")) ||
    result.error ||
    t(`wizard.realitySni.overall.${result.overall}`)
  );
}

type Status =
  | { kind: "idle" | "probing" | "picked" | "verifying" | "unavailable" }
  | { kind: "verified"; result: RealitySNIVerifyResponse }
  | { kind: "error"; reason: string };

export function RealitySNIPicker({
  nodeId,
  isEdit,
  serverNames,
  onChangeServerNames,
}: {
  nodeId?: number;
  isEdit: boolean;
  serverNames: string;
  onChangeServerNames: (value: string) => void;
}) {
  const { t, i18n } = useTranslation();
  const inputId = useId();
  const [probe, setProbe] = useState<RealitySNIProbeResponse>();
  const [status, setStatus] = useState<Status>({ kind: "idle" });
  const manual = useRef(false);
  const probeSeq = useRef(0);
  const verifySeq = useRef(0);

  const runProbe = useCallback(
    async (id: number) => {
      const seq = ++probeSeq.current;
      if (!manual.current) setStatus({ kind: "probing" });
      try {
        const res = await api<RealitySNIProbeResponse>(
          `nodes/${id}/reality-sni/probe`,
          "POST",
          { region: "auto" },
        );
        if (seq !== probeSeq.current) return;
        setProbe(res);
        if (manual.current) return;
        const domain =
          res.recommended || res.candidates.find((c) => c.clean)?.domain;
        if (domain) onChangeServerNames(domain);
        setStatus({ kind: domain ? "picked" : "unavailable" });
      } catch (error) {
        if (seq === probeSeq.current && !manual.current)
          setStatus({ kind: "error", reason: String(error) });
      }
    },
    [onChangeServerNames],
  );

  useLayoutEffect(() => {
    manual.current = false;
    setProbe(undefined);
    setStatus({ kind: "idle" });
    const timer = window.setTimeout(() => {
      if (!isEdit && nodeId) void runProbe(nodeId);
    }, 0);
    return () => {
      window.clearTimeout(timer);
      probeSeq.current++;
    };
  }, [nodeId, isEdit, runProbe]);

  useLayoutEffect(() => {
    if (!manual.current) return;
    const domain = primaryDomain(serverNames);
    if (!nodeId || !domain) return;
    const seq = ++verifySeq.current;
    const timer = window.setTimeout(async () => {
      if (seq !== verifySeq.current) return;
      setStatus({ kind: "verifying" });
      try {
        const result = await api<RealitySNIVerifyResponse>(
          `nodes/${nodeId}/reality-sni/verify`,
          "POST",
          { domain, check_cn: true },
        );
        if (seq === verifySeq.current) setStatus({ kind: "verified", result });
      } catch (error) {
        if (seq === verifySeq.current)
          setStatus({ kind: "error", reason: String(error) });
      }
    }, 650);
    return () => {
      window.clearTimeout(timer);
      verifySeq.current++;
    };
  }, [nodeId, serverNames]);

  const domain = primaryDomain(serverNames).toLowerCase();
  const clean = probe?.candidates.filter((c) => c.clean) ?? [];
  const hasNext = clean.length > 0;
  function cycle() {
    if (!nodeId) return;
    manual.current = false;
    verifySeq.current++;
    if (!hasNext) {
      void runProbe(nodeId);
      return;
    }
    const current = clean.findIndex((c) => c.domain.toLowerCase() === domain);
    onChangeServerNames(clean[(current + 1) % clean.length].domain);
    setStatus({ kind: "picked" });
  }

  const actionLabel = hasNext
    ? t("wizard.realitySni.nextShort", "换一个")
    : t("wizard.realitySni.reprobeShort", "测速");
  const actionTitle = hasNext
    ? t("wizard.realitySni.next", "Next clean SNI")
    : t("wizard.realitySni.reprobe");
  const location = probe?.country || probe?.region;
  const picked =
    status.kind === "picked"
      ? probe?.candidates.find((c) => c.domain.toLowerCase() === domain)
      : undefined;
  const result = status.kind === "verified" ? status.result : undefined;
  const warning =
    result && result.overall !== "pass" ? verificationIssues(result, t) : "";
  const pending = status.kind === "probing" || status.kind === "verifying";
  const curated = status.kind === "picked" && !probe?.probed;
  const tone = result?.overall ?? (picked?.clean ? "pass" : "warn");
  const details = [
    domain,
    location,
    probe?.region !== location && probe?.region,
    picked?.probed && `${picked.rtt_ms} ms`,
    i18n.language.startsWith("zh") ? picked?.label_zh : picked?.label_en,
    picked?.tls_version ?? result?.tls_version,
    picked?.alpn ?? result?.alpn,
    picked?.http_status ?? result?.http_status,
    result && t(`wizard.realitySni.overall.${result.overall}`),
    result?.error || warning,
    status.kind === "error" && status.reason,
    status.kind === "unavailable" && t("wizard.realitySni.failed"),
    curated && t("wizard.realitySni.curated"),
    curated && probe?.fallback_reason === "offline" && t("offline"),
  ]
    .filter(Boolean)
    .join(t("management.separator"));

  const metaClass =
    pending || status.kind === "idle"
      ? "omFieldMeta"
      : tone === "pass"
        ? "omFieldMeta isOk"
        : tone === "fail"
          ? "omFieldMeta isDanger"
          : "omFieldMeta isWarn";

  const metaText = pending
    ? t(
        status.kind === "probing"
          ? "wizard.realitySni.probing"
          : "wizard.realitySni.verifying",
      )
    : status.kind === "picked"
      ? picked?.probed
        ? `✓ ${picked.rtt_ms} ms`
        : probe?.fallback_reason === "offline"
          ? t("wizard.realitySni.offlineCuratedShort")
          : `✓ ${t("wizard.realitySni.curated")}`
      : status.kind === "verified"
        ? result?.overall === "pass"
          ? `✓ ${t("wizard.realitySni.overall.pass")}`
          : warning
        : status.kind === "unavailable"
          ? t("wizard.realitySni.failed")
          : status.kind === "error"
            ? t("wizard.realitySni.overall.warn")
            : location ||
              (!isEdit && nodeId ? t("wizard.realitySni.auto") : "");

  return (
    <div className="omField">
      <div className="omFieldLabel">
        <label htmlFor={inputId}>
          {t("wizard.realitySni.domain", "Camouflage domain (SNI)")}
        </label>
        <span className={metaClass} title={details || undefined}>
          {pending && (
            <Loader2
              size={11}
              className="uiSpin"
              aria-hidden="true"
              style={{ marginInlineEnd: 3, verticalAlign: "-1px" }}
            />
          )}
          {metaText}
        </span>
      </div>
      <div className="omInputGroup">
        <input
          id={inputId}
          name="reality_server_names"
          required
          value={serverNames}
          placeholder="addons.mozilla.org"
          spellCheck={false}
          autoComplete="off"
          onChange={(e) => {
            manual.current = true;
            setStatus({ kind: "idle" });
            onChangeServerNames(e.target.value);
          }}
          onBlur={() => {
            const normalized = normalizeRealitySNIInput(serverNames);
            if (normalized !== serverNames) {
              onChangeServerNames(normalized);
            }
          }}
        />
        <button
          type="button"
          className="omInputAddonBtn"
          title={actionTitle}
          aria-label={actionTitle}
          disabled={!nodeId || status.kind === "probing"}
          onClick={cycle}
        >
          <RefreshCw size={12} aria-hidden="true" />
          <span>{actionLabel}</span>
        </button>
      </div>
    </div>
  );
}
