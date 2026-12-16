import { useMutation } from "@tanstack/react-query";
import { RefreshCw, Waypoints } from "lucide-react";
import { useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import {
  type Certificate,
  type Node,
  type NodeDDNSConfig,
  api,
  useResource,
} from "../../api";
import { UnsavedBar } from "../../components/common";
import {
  Badge,
  Button,
  Card,
  Input,
  Label,
  Select,
  Switch,
} from "../../components/ui";
import { updateNodeCaches } from "../latency/latencyModel";
import "./routing.css";

interface DDNSFormState {
  enabled: boolean;
  mode: "host_only" | "dns_record" | "both";
  ip_family: "ipv4" | "ipv6" | "dual";
  interval_minutes: string;
  dns_provider: "" | "cloudflare" | "alidns" | "dnspod" | "porkbun" | "desec";
  record_domain: string;
  cert_id: string;
  cf_token: string;
  ali_id: string;
  ali_secret: string;
  pod_token: string;
  pb_key: string;
  pb_secret: string;
  desec_token: string;
}

function initialDDNS(cfg?: NodeDDNSConfig | null): DDNSFormState {
  return {
    enabled: cfg?.enabled ?? false,
    mode: cfg?.mode ?? "host_only",
    ip_family: cfg?.ip_family ?? "ipv4",
    interval_minutes: String(cfg?.interval_minutes || 5),
    dns_provider: cfg?.dns_provider ?? "cloudflare",
    record_domain: cfg?.record_domain ?? "",
    cert_id: cfg?.cert_id ? String(cfg.cert_id) : "",
    cf_token: "",
    ali_id: "",
    ali_secret: "",
    pod_token: "",
    pb_key: "",
    pb_secret: "",
    desec_token: "",
  };
}

export function HostDDNSCard({ node }: { node: Node }) {
  const { t, i18n } = useTranslation();
  const id = useId();
  const certs = useResource<Certificate[]>("certificates");
  const dnsCerts = (certs.data ?? []).filter(
    (c) => c.provider === "acme" && c.acme_challenge === "dns-01",
  );
  const [draft, setDraft] = useState<DDNSFormState | null>(null);
  const form = draft ?? initialDDNS(node.ddns);
  const patch = (p: Partial<DDNSFormState>) =>
    setDraft((cur) => ({ ...(cur ?? form), ...p }));

  const save = useMutation({
    mutationFn: () => {
      const dns_config: Record<string, string> = {};
      if (!form.cert_id) {
        if (form.dns_provider === "cloudflare" && form.cf_token.trim()) {
          dns_config.api_token = form.cf_token.trim();
        } else if (form.dns_provider === "alidns") {
          if (form.ali_id.trim()) dns_config.access_key_id = form.ali_id.trim();
          if (form.ali_secret.trim())
            dns_config.access_key_secret = form.ali_secret.trim();
        } else if (form.dns_provider === "dnspod" && form.pod_token.trim()) {
          dns_config.login_token = form.pod_token.trim();
        } else if (form.dns_provider === "porkbun") {
          if (form.pb_key.trim()) dns_config.api_key = form.pb_key.trim();
          if (form.pb_secret.trim())
            dns_config.secret_api_key = form.pb_secret.trim();
        } else if (form.dns_provider === "desec" && form.desec_token.trim()) {
          dns_config.api_token = form.desec_token.trim();
        }
      }
      return api<Node>(`nodes/${node.id}/ddns`, "PUT", {
        enabled: form.enabled,
        mode: form.mode,
        ip_family: form.ip_family,
        interval_minutes: Number(form.interval_minutes) || 5,
        dns_provider: form.dns_provider,
        record_domain: form.record_domain.trim(),
        cert_id: form.cert_id ? Number(form.cert_id) : null,
        dns_config: Object.keys(dns_config).length ? dns_config : undefined,
      });
    },
    onSuccess: async (updated) => {
      await updateNodeCaches(updated, (cur) => ({
        ...cur,
        host: updated.host,
        ddns: updated.ddns,
      }));
      setDraft(null);
      toast.success(t("ddns.saved"));
    },
    onError: (e) => toast.error(e.message),
  });

  const syncNow = useMutation({
    mutationFn: () =>
      api<{ changed: boolean; node: Node }>(
        `nodes/${node.id}/ddns/sync`,
        "POST",
      ),
    onSuccess: async (res) => {
      await updateNodeCaches(res.node, (cur) => ({
        ...cur,
        host: res.node.host,
        ddns: res.node.ddns,
      }));
      toast.success(t(res.changed ? "ddns.syncUpdated" : "ddns.syncUnchanged"));
    },
    onError: (e) => toast.error(e.message),
  });

  const needsDNS = form.mode === "dns_record" || form.mode === "both";
  const status = node.ddns;
  const hasStatusBar = Boolean(
    status && (status.last_ipv4 || status.last_ipv6 || status.last_error),
  );

  return (
    <Card className="routingPanel">
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (!draft || save.isPending) return;
          save.mutate();
        }}
      >
        <header className="routingPanelHead">
          <span className="routingPanelIcon">
            <Waypoints size={18} aria-hidden="true" />
          </span>
          <div className="routingToggleCopy">
            <h2>
              <label htmlFor={`${id}-ddns-enabled`}>{t("ddns.title")}</label>
            </h2>
            <small>{t("ddns.desc")}</small>
          </div>
          <div className="routingPanelActions">
            {status?.enabled && (
              <Button
                className="sm subtle"
                disabled={!node.online || syncNow.isPending}
                onClick={() => syncNow.mutate()}
              >
                <RefreshCw size={14} aria-hidden="true" />
                {t(syncNow.isPending ? "loading" : "ddns.syncNow")}
              </Button>
            )}
            <Switch
              id={`${id}-ddns-enabled`}
              checked={form.enabled}
              disabled={save.isPending}
              onChange={(e) => patch({ enabled: e.target.checked })}
            />
          </div>
        </header>

        {(form.enabled || hasStatusBar) && (
          <div className="routingPanelBody">
            {hasStatusBar && status && (
              <div className="ddnsStatusBar">
                {status.last_ipv4 && <Badge>IPv4: {status.last_ipv4}</Badge>}
                {status.last_ipv6 && <Badge>IPv6: {status.last_ipv6}</Badge>}
                {status.last_checked_at ? (
                  <small className="muted">
                    {t("ddns.lastChecked", {
                      time: new Date(
                        status.last_checked_at * 1000,
                      ).toLocaleString(i18n.language),
                    })}
                  </small>
                ) : null}
                {status.last_error && (
                  <Badge className="danger">{status.last_error}</Badge>
                )}
              </div>
            )}

            {form.enabled && (
              <>
                <div className="routingFields3">
                  <div className="routingField">
                    <Label>{t("ddns.mode")}</Label>
                    <Select
                      value={form.mode}
                      onChange={(e) =>
                        patch({ mode: e.target.value as DDNSFormState["mode"] })
                      }
                    >
                      <option value="host_only">
                        {t("ddns.modeHostOnly")}
                      </option>
                      <option value="dns_record">
                        {t("ddns.modeDnsRecord")}
                      </option>
                      <option value="both">{t("ddns.modeBoth")}</option>
                    </Select>
                  </div>
                  <div className="routingField">
                    <Label>{t("ddns.ipFamily")}</Label>
                    <Select
                      value={form.ip_family}
                      onChange={(e) =>
                        patch({
                          ip_family: e.target
                            .value as DDNSFormState["ip_family"],
                        })
                      }
                    >
                      <option value="ipv4">IPv4</option>
                      <option value="ipv6">IPv6</option>
                      <option value="dual">{t("ddns.dualStack")}</option>
                    </Select>
                  </div>
                  <div className="routingField">
                    <Label>{t("ddns.interval")}</Label>
                    <Input
                      type="number"
                      min={1}
                      max={1440}
                      value={form.interval_minutes}
                      onChange={(e) =>
                        patch({ interval_minutes: e.target.value })
                      }
                    />
                  </div>
                </div>

                {needsDNS && (
                  <div className="routingFields">
                    <div className="routingField">
                      <Label>{t("ddns.recordDomain")}</Label>
                      <Input
                        value={form.record_domain}
                        placeholder="home.example.com"
                        onChange={(e) =>
                          patch({ record_domain: e.target.value })
                        }
                      />
                    </div>
                    <div className="routingField">
                      <Label>{t("ddns.reuseCert")}</Label>
                      <Select
                        value={form.cert_id}
                        onChange={(e) => patch({ cert_id: e.target.value })}
                      >
                        <option value="">{t("ddns.manualCredentials")}</option>
                        {dnsCerts.map((c) => (
                          <option key={c.id} value={String(c.id)}>
                            {c.name} ({c.dns_provider || "DNS-01"})
                          </option>
                        ))}
                      </Select>
                    </div>
                    {!form.cert_id && (
                      <>
                        <div className="routingField">
                          <Label>{t("ddns.provider")}</Label>
                          <Select
                            value={form.dns_provider}
                            onChange={(e) =>
                              patch({
                                dns_provider: e.target
                                  .value as DDNSFormState["dns_provider"],
                              })
                            }
                          >
                            <option value="cloudflare">Cloudflare</option>
                            <option value="alidns">AliDNS</option>
                            <option value="dnspod">DNSPod</option>
                            <option value="porkbun">Porkbun</option>
                            <option value="desec">deSEC</option>
                          </Select>
                        </div>
                        {form.dns_provider === "cloudflare" && (
                          <div className="routingField">
                            <Label>Cloudflare API Token</Label>
                            <Input
                              type="password"
                              value={form.cf_token}
                              placeholder={
                                status?.dns_configured
                                  ? t("ddns.secretKeepHint")
                                  : "CF_DNS_API_TOKEN"
                              }
                              onChange={(e) =>
                                patch({ cf_token: e.target.value })
                              }
                            />
                          </div>
                        )}
                        {form.dns_provider === "alidns" && (
                          <>
                            <div className="routingField">
                              <Label>AliDNS AccessKey ID</Label>
                              <Input
                                value={form.ali_id}
                                placeholder={
                                  status?.dns_configured
                                    ? t("ddns.secretKeepHint")
                                    : ""
                                }
                                onChange={(e) =>
                                  patch({ ali_id: e.target.value })
                                }
                              />
                            </div>
                            <div className="routingField">
                              <Label>AliDNS AccessKey Secret</Label>
                              <Input
                                type="password"
                                value={form.ali_secret}
                                placeholder={
                                  status?.dns_configured
                                    ? t("ddns.secretKeepHint")
                                    : ""
                                }
                                onChange={(e) =>
                                  patch({ ali_secret: e.target.value })
                                }
                              />
                            </div>
                          </>
                        )}
                        {form.dns_provider === "dnspod" && (
                          <div className="routingField">
                            <Label>DNSPod Login Token</Label>
                            <Input
                              type="password"
                              value={form.pod_token}
                              placeholder={
                                status?.dns_configured
                                  ? t("ddns.secretKeepHint")
                                  : "id,token"
                              }
                              onChange={(e) =>
                                patch({ pod_token: e.target.value })
                              }
                            />
                          </div>
                        )}
                        {form.dns_provider === "porkbun" && (
                          <>
                            <div className="routingField">
                              <Label>Porkbun API Key</Label>
                              <Input
                                value={form.pb_key}
                                placeholder={
                                  status?.dns_configured
                                    ? t("ddns.secretKeepHint")
                                    : "pk1_..."
                                }
                                onChange={(e) =>
                                  patch({ pb_key: e.target.value })
                                }
                              />
                            </div>
                            <div className="routingField">
                              <Label>Porkbun Secret API Key</Label>
                              <Input
                                type="password"
                                value={form.pb_secret}
                                placeholder={
                                  status?.dns_configured
                                    ? t("ddns.secretKeepHint")
                                    : "sk1_..."
                                }
                                onChange={(e) =>
                                  patch({ pb_secret: e.target.value })
                                }
                              />
                            </div>
                          </>
                        )}
                        {form.dns_provider === "desec" && (
                          <div className="routingField">
                            <Label>deSEC API Token</Label>
                            <Input
                              type="password"
                              value={form.desec_token}
                              placeholder={
                                status?.dns_configured
                                  ? t("ddns.secretKeepHint")
                                  : "DESEC_TOKEN"
                              }
                              onChange={(e) =>
                                patch({ desec_token: e.target.value })
                              }
                            />
                          </div>
                        )}
                      </>
                    )}
                  </div>
                )}
              </>
            )}
          </div>
        )}

        <UnsavedBar
          dirty={Boolean(draft)}
          busy={save.isPending}
          onDiscard={() => setDraft(null)}
        />
      </form>
    </Card>
  );
}
