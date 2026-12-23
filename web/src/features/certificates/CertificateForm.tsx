import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { type Certificate, api } from "../../api";
import { Button, Input, Label, Select, Switch } from "../../components/ui";
import { providers } from "./model";
const credentials = {
  "http-01": [],
  cloudflare: ["CF_DNS_API_TOKEN"],
  alidns: ["ALICLOUD_ACCESS_KEY", "ALICLOUD_SECRET_KEY"],
  dnspod: ["DNSPOD_API_KEY"],
  porkbun: ["PORKBUN_API_KEY", "PORKBUN_SECRET_API_KEY"],
  desec: ["DESEC_TOKEN"],
} as const;
type Challenge = keyof typeof credentials;
interface CertificatePreflight {
  valid: boolean;
  checks: {
    key: string;
    status: "passed" | "failed" | "warning";
    detail:
      | "certPreflight.domainValid"
      | "certPreflight.domainInvalid"
      | "certPreflight.providerValid"
      | "certPreflight.providerInvalid"
      | "certPreflight.sanValid"
      | "certPreflight.sanInvalid"
      | "certPreflight.materialValid"
      | "certPreflight.materialInvalid"
      | "certPreflight.challengeValid"
      | "certPreflight.challengeInvalid"
      | "certHttp01Hint";
  }[];
}
export function CertificateForm({
  item,
  done,
  onCancel,
}: { item?: Certificate; done: () => void; onCancel?: () => void }) {
  const { t } = useTranslation();
  const [provider, setProvider] = useState(item?.provider ?? "acme");
  const storedChallenge = item?.dns_provider || item?.acme_challenge;
  const [challenge, setChallenge] = useState<Challenge>(
    storedChallenge && Object.hasOwn(credentials, storedChallenge)
      ? (storedChallenge as Challenge)
      : "http-01",
  );
  const [clearEmail, setClearEmail] = useState(false);
  const [preflight, setPreflight] = useState<CertificatePreflight>();
  const save = useMutation({
    mutationFn: async (data: FormData) => {
      setPreflight(undefined);
      const get = (key: string) => String(data.get(key) ?? "").trim();
      const dns = Object.fromEntries(
        credentials[challenge].filter((k) => get(k)).map((k) => [k, get(k)]),
      );
      const payload = {
        provider,
        name: get("name"),
        domain: get("domain"),
        ...(provider === "manual"
          ? {
              cert_pem: get("cert_pem") || undefined,
              key_pem: get("key_pem") || undefined,
            }
          : {
              san_domains: get("san")
                .split(",")
                .map((x) => x.trim())
                .filter(Boolean),
            }),
        ...(provider === "acme"
          ? {
              acme_email: clearEmail ? "" : get("email") || undefined,
              acme_challenge: challenge,
              auto_renew: data.has("auto"),
              dns_config: Object.keys(dns).length ? dns : undefined,
            }
          : {}),
      };
      const result = await api<CertificatePreflight>(
        "certificates/preflight",
        "POST",
        {
          id: item?.id,
          ...(provider === "manual"
            ? {
                provider,
                name: payload.name,
                domain: payload.domain,
                has_cert_pem:
                  ("cert_pem" in payload && Boolean(payload.cert_pem)) ||
                  item?.provider === "manual",
                has_key_pem:
                  ("key_pem" in payload && Boolean(payload.key_pem)) ||
                  item?.provider === "manual",
              }
            : payload),
        },
      );
      setPreflight(result);
      if (!result.valid) {
        const message = result.checks
          .filter((check) => check.status === "failed")
          .map((check) => t(check.detail))
          .join(" ");
        throw new Error(message || t("invalid"));
      }
      return api<Certificate>(
        item ? `certificates/${item.id}` : "certificates",
        item ? "PUT" : "POST",
        payload,
      );
    },
    onSuccess: done,
    onError: (e) => toast.error(e.message),
  });
  const retainDNS = item?.provider === "acme" && storedChallenge === challenge;
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate(new FormData(e.currentTarget));
      }}
    >
      <fieldset className="inboundFields stack" disabled={save.isPending}>
        <Label>
          {t("source")}
          <Select
            value={provider}
            onChange={(e) =>
              setProvider(e.target.value as Certificate["provider"])
            }
          >
            {providers.map((p) => (
              <option key={p} value={p}>
                {t(p)}
              </option>
            ))}
          </Select>
        </Label>
        <div className="formGrid">
          <Label>
            {t("name")}
            <Input required name="name" defaultValue={item?.name} />
          </Label>
          <Label>
            {t("domain")}
            <Input required name="domain" defaultValue={item?.domain} />
          </Label>
        </div>
        {provider !== "manual" && (
          <Label>
            {t("san")}
            <Input name="san" defaultValue={item?.san_domains?.join(", ")} />
          </Label>
        )}
        {provider === "acme" && (
          <>
            <Label>
              {t("acmeEmail")}
              <Input
                name="email"
                type="email"
                autoComplete="email"
                disabled={clearEmail}
              />
            </Label>
            {item?.provider === "acme" && (
              <>
                <Label className="row spread">
                  <span>{t("clearAcmeEmail")}</span>
                  <Switch
                    checked={clearEmail}
                    onChange={(e) => setClearEmail(e.target.checked)}
                  />
                </Label>
                {!clearEmail && <small>{t("retainAcmeEmail")}</small>}
              </>
            )}
            <Label>
              {t("challenge")}
              <Select
                value={challenge}
                onChange={(e) => setChallenge(e.target.value as Challenge)}
              >
                {(Object.keys(credentials) as Challenge[]).map((k) => (
                  <option key={k} value={k}>
                    {t(k)}
                  </option>
                ))}
              </Select>
            </Label>
            <small className="certPreflightHint">
              {challenge === "http-01"
                ? t("certHttp01Hint")
                : t("certDNSPreflightHint")}
            </small>
            {preflight && (
              <ul className="certPreflightResults" aria-live="polite">
                {preflight.checks.map((check) => (
                  <li
                    key={check.key}
                    className={`certPreflight-${check.status}`}
                  >
                    {t(check.detail)}
                  </li>
                ))}
              </ul>
            )}
            {credentials[challenge].map((k) => (
              <Label key={k}>
                {t(k)}
                <Input
                  type="password"
                  autoComplete="new-password"
                  required={!retainDNS}
                  name={k}
                />
              </Label>
            ))}
            {retainDNS && credentials[challenge].length > 0 && (
              <small>{t("retainSecret")}</small>
            )}
            <Label>
              {t("autoRenew")}
              <Switch name="auto" defaultChecked={item?.auto_renew ?? true} />
            </Label>
          </>
        )}
        {provider === "manual" && (
          <>
            {(["cert_pem", "key_pem"] as const).map((k) => (
              <Label key={k}>
                {t(k)}
                <textarea
                  className="font-mono"
                  name={k}
                  spellCheck={false}
                  required={item?.provider !== "manual"}
                />
              </Label>
            ))}
            {item?.provider === "manual" && <small>{t("retainSecret")}</small>}
          </>
        )}
      </fieldset>
      <div className="formActions">
        {onCancel && (
          <Button type="button" onClick={onCancel} disabled={save.isPending}>
            {t("cancel")}
          </Button>
        )}
        <Button type="submit" className="primary" disabled={save.isPending}>
          {t(save.isPending ? "loading" : "save")}
        </Button>
      </div>
    </form>
  );
}
