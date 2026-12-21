import { RefreshCw } from "lucide-react";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { type Certificate, useResource } from "../../api";
import { ErrorState } from "../../components/common";
import { Button, Label, Select } from "../../components/ui";
import { expiry } from "./model";

function isCertificateUsable(c: Certificate, nowMs: number): boolean {
  if (
    c.status === "expired" ||
    c.status === "not_yet_valid" ||
    c.status === "invalid" ||
    c.status === "missing"
  ) {
    return false;
  }
  if (c.not_after > 0 && c.not_after * 1000 <= nowMs) return false;
  if (c.not_before && c.not_before * 1000 > nowMs) return false;
  return true;
}

function certMatchesHost(c: Certificate, host: string): boolean {
  const h = host.toLowerCase().trim().replace(/\.$/, "");
  if (!h) return false;
  return [c.domain, ...(c.san_domains ?? [])].some((raw) => {
    const pattern = raw.toLowerCase().trim().replace(/\.$/, "");
    if (!pattern) return false;
    if (h === pattern) return true;
    if (pattern.startsWith("*.")) {
      const suffix = pattern.slice(1); // ".example.com"
      if (h.endsWith(suffix)) {
        const prefix = h.slice(0, h.length - suffix.length);
        return prefix.length > 0 && !prefix.includes(".");
      }
    }
    return false;
  });
}

export function CertificateSelect({
  initial,
  matchHost,
  required,
  compact,
  onNavigate,
  onServerName,
  onCertChange,
}: {
  initial?: number | null;
  matchHost?: string;
  required?: boolean;
  compact?: boolean;
  onNavigate?: () => void;
  onServerName?: (name: string) => void;
  onCertChange?: (certId: number | null) => void;
}) {
  const { t } = useTranslation();
  const q = useResource<Certificate[]>("certificates");
  const nowMs = Date.now();
  const usableCerts =
    q.data?.filter((c) => isCertificateUsable(c, nowMs)) ?? [];
  const host = matchHost?.trim().toLowerCase() ?? "";
  // Strictly match usable certs covering the target host — never blindly preselect
  // an unrelated sole certificate (R10).
  const matches = host
    ? usableCerts.filter((c) => certMatchesHost(c, host))
    : [];
  const suggested = matches.length === 1 ? matches[0] : undefined;

  const [selection, select] = useState<string>();
  const selected =
    selection ??
    (initial ? String(initial) : undefined) ??
    (matchHost !== undefined && suggested ? String(suggested.id) : "");

  const selectedNum = Number(selected) || null;
  const selectedCert = q.data?.find((c) => c.id === selectedNum);
  const selectedUsable = selectedCert
    ? isCertificateUsable(selectedCert, nowMs)
    : false;
  const domain =
    [selectedCert?.domain, ...(selectedCert?.san_domains ?? [])].find(
      (name) => name && !name.includes("*"),
    ) ?? "";
  const serverName =
    host && selectedCert && certMatchesHost(selectedCert, host) ? host : domain;

  useEffect(() => {
    onServerName?.(serverName);
  }, [onServerName, serverName]);

  useEffect(() => {
    onCertChange?.(selectedNum);
  }, [onCertChange, selectedNum]);

  if (compact) {
    const needsCertLink =
      !q.isLoading && (!q.data?.length || (host && matches.length === 0));
    return (
      <div className="omField">
        <div className="omFieldLabel">
          <span>{t("certSelect")}</span>
          {selectedCert && !selectedUsable ? (
            <span className="omFieldMeta isDanger" role="alert">
              {t("wizard.certUnusableShort")}
            </span>
          ) : needsCertLink ? (
            <Link
              to="/certificates"
              onClick={onNavigate}
              className="omFieldMetaBtn"
            >
              {t("createCertLink")}
            </Link>
          ) : suggested && selected === String(suggested.id) ? (
            <span className="omFieldMeta isOk">
              ✓ {t("wizard.certAutoMatched")}
            </span>
          ) : null}
        </div>
        <div className="omInputGroup">
          <select
            value={selected}
            onChange={(e) => select(e.target.value)}
            name="cert_id"
            required={required}
            style={{
              flex: 1,
              minWidth: 0,
              height: "100%",
              minHeight: 0,
              border: 0,
              background: "transparent",
              padding: "0 8px",
              outline: "none",
            }}
          >
            <option value="">{t("noSelection")}</option>
            {initial && !q.data?.some((c) => c.id === initial) && (
              <option value={initial}>
                {t("cert_id")} · {initial}
              </option>
            )}
            {q.data?.map((c) => {
              const usable = isCertificateUsable(c, nowMs);
              const hostMatch = !host || certMatchesHost(c, host);
              const statusSuffix = !usable
                ? ` [${c.status || t("expired")}]`
                : !hostMatch
                  ? ` [${t("wizard.certMismatch")}]`
                  : "";
              return (
                <option
                  key={c.id}
                  value={c.id}
                  disabled={!usable && c.id !== initial}
                >
                  {t("certOption", {
                    name: c.name,
                    domain: c.domain,
                    expiry: expiry(c).label,
                  })}
                  {statusSuffix}
                </option>
              );
            })}
          </select>
          <button
            type="button"
            className="omInputAddonBtn"
            title={t("refresh")}
            aria-label={t("refresh")}
            disabled={q.isFetching}
            onClick={() => void q.refetch()}
          >
            <RefreshCw size={12} aria-hidden="true" />
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className="stack">
      <div className="row spread">
        <Label style={{ flex: 1 }}>
          {t("certSelect")}
          <div className="row" style={{ gap: 6 }}>
            <Select
              value={selected}
              onChange={(e) => select(e.target.value)}
              name="cert_id"
              required={required}
              style={{ flex: 1 }}
            >
              <option value="">{t("noSelection")}</option>
              {initial && !q.data?.some((c) => c.id === initial) && (
                <option value={initial}>
                  {t("cert_id")} · {initial}
                </option>
              )}
              {q.data?.map((c) => {
                const usable = isCertificateUsable(c, nowMs);
                const hostMatch = !host || certMatchesHost(c, host);
                const statusSuffix = !usable
                  ? ` [${c.status || t("expired")}]`
                  : !hostMatch
                    ? ` [${t("wizard.certMismatch")}]`
                    : "";
                return (
                  <option
                    key={c.id}
                    value={c.id}
                    disabled={!usable && c.id !== initial}
                  >
                    {t("certOption", {
                      name: c.name,
                      domain: c.domain,
                      expiry: expiry(c).label,
                    })}
                    {statusSuffix}
                  </option>
                );
              })}
            </Select>
            <Button
              type="button"
              className="ghost iconBtn"
              title={t("refresh")}
              aria-label={t("refresh")}
              disabled={q.isFetching}
              onClick={() => void q.refetch()}
            >
              <RefreshCw size={14} aria-hidden="true" />
            </Button>
          </div>
        </Label>
      </div>
      {selectedCert && !selectedUsable && (
        <div role="alert" style={{ fontSize: 12, color: "var(--destructive)" }}>
          {t("wizard.certUnusable")}
        </div>
      )}
      {q.error ? (
        <ErrorState error={q.error} retry={q.refetch} />
      ) : q.isLoading ? (
        <small>{t("loading")}</small>
      ) : (
        (!q.data?.length || (host && matches.length === 0)) && (
          <Link to="/certificates" onClick={onNavigate}>
            {t("createCertLink")}
          </Link>
        )
      )}
    </div>
  );
}
