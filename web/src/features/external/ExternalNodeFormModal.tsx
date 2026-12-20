import { useMutation } from "@tanstack/react-query";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { toast } from "sonner";
import { type ExternalNode, type ExternalNodeConfig, api } from "../../api";
import {
  Badge,
  Button,
  Dialog,
  Input,
  Label,
  Select,
  Switch,
} from "../../components/ui";
import { stackLabel } from "../kernels/stackLabels";
import {
  hostPort,
  invalidateExternalNodes,
  manualShare,
  previewShare,
  protocols,
  splitTags,
} from "./model";

import { ExternalAccessFields, initialAccess } from "./ExternalAccessFields";
export function ExternalNodeFormModal({
  item,
  onClose,
}: { item: ExternalNode; onClose: () => void }) {
  const { t } = useTranslation();
  return (
    <Dialog title={t("externalNodes.edit")} onClose={onClose}>
      <ExternalNodeForm item={item} onClose={onClose} />
    </Dialog>
  );
}
export function ExternalNodeForm({
  item,
  onClose,
}: { item?: ExternalNode; onClose: () => void }) {
  const { t } = useTranslation();
  const [mode, setMode] = useState<"manual" | "uri">("manual");
  const [access, setAccess] = useState(initialAccess(item));
  const [raw, setRaw] = useState("");
  const [protocol, setProtocol] = useState(item?.protocol || "vless");
  const udp = protocol === "tuic" || protocol === "hysteria2";
  const [transport, setTransport] = useState("tcp");
  const [security, setSecurity] = useState("none");
  const uri = raw.trim();
  const preview = mode === "uri" && previewShare(uri);
  const save = useMutation({
    mutationFn: (form: FormData) => {
      const field = (key: string) => String(form.get(key) ?? "");
      const meta = {
        ...access,
        updated_at: item?.updated_at,
        alias: field("alias").trim(),
        hidden: form.has("hidden"),
        favorite: form.has("favorite"),
        remark: field("remark").trim(),
        tags: splitTags(field("tags")),
        enabled: form.has("enabled"),
      };
      const path = item ? `external-nodes/${item.id}` : "external-nodes";
      const method = item ? "PUT" : "POST";
      if (mode === "uri") {
        if (!uri || !preview) throw new Error(t("externalNodes.invalidUri"));
        return api<ExternalNode>(path, method, { ...meta, raw_uri: uri });
      }
      const address = {
        name: field("name").trim(),
        host: field("host")
          .trim()
          .replace(/^\[|\]$/g, ""),
        port: Number(field("port")),
      };
      if (!address.name) throw new Error(t("externalNodes.nameRequired"));
      if (!address.host || /[\s/?#@\[\]]/.test(address.host))
        throw new Error(t("externalNodes.hostInvalid"));
      if (
        !Number.isInteger(address.port) ||
        address.port < 1 ||
        address.port > 65535
      )
        throw new Error(t("latencySettings.portInvalid"));
      if (item) {
        const changed =
          address.name !== item.name ||
          address.host !== item.host ||
          address.port !== item.port;
        const original = changed && previewShare(item.raw_uri);
        const update = original
          ? {
              raw_uri: original.withAddress(address),
              config_json: item.config_json,
            }
          : {};
        return api<ExternalNode>(path, method, {
          ...meta,
          ...address,
          ...update,
        });
      }
      const cfg: ExternalNodeConfig = { transport, security };
      for (const key of [
        "uuid",
        "ss_method",
        "ws_host",
        "ws_path",
        "grpc_service_name",
        "xhttp_host",
        "xhttp_path",
        "sni",
        "reality_public_key",
        "reality_short_id",
      ] as const) {
        if (field(key).trim()) cfg[key] = field(key).trim();
      }
      if (field("password")) cfg.password = field("password");
      if (form.has("insecure")) cfg.insecure = true;
      return api<ExternalNode>(path, method, {
        ...meta,
        ...address,
        protocol,
        config_json: cfg,
        raw_uri: manualShare(protocol, address, cfg),
      });
    },
    onSuccess: async () => {
      await invalidateExternalNodes();
      toast.success(t("saved"));
      onClose();
    },
  });
  function chooseProtocol(value: string) {
    setProtocol(value);
    const quic = value === "tuic" || value === "hysteria2";
    setTransport(quic ? "udp" : "tcp");
    setSecurity(
      ["vless", "vmess", "shadowsocks"].includes(value) ? "none" : "tls",
    );
  }
  const usesUuid = ["vless", "vmess", "tuic"].includes(protocol);
  const hasPassword = !["vless", "vmess"].includes(protocol);
  return (
    <form
      className="externalForm"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate(new FormData(e.currentTarget));
      }}
    >
      {item && (
        <fieldset
          className="segmented"
          aria-label={t("externalNodes.inputMode")}
        >
          {(["manual", "uri"] as const).map((v) => (
            <button
              key={v}
              type="button"
              aria-pressed={mode === v}
              onClick={() => {
                setMode(v);
                save.reset();
              }}
            >
              {t(
                v === "manual" ? "externalNodes.manual" : "externalNodes.paste",
              )}
            </button>
          ))}
        </fieldset>
      )}
      {mode === "uri" ? (
        <>
          <Label>
            {t("externalNodes.shareUri")}
            <textarea
              required
              className="externalCode"
              rows={3}
              value={raw}
              spellCheck={false}
              onChange={(e) => setRaw(e.target.value)}
            />
          </Label>
          {preview ? (
            <div className="externalPreview">
              <Badge>{stackLabel(preview.protocol, t)}</Badge>
              <strong>{preview.name}</strong>
              <code>{hostPort(preview.host, preview.port)}</code>
            </div>
          ) : (
            uri && <p role="alert">{t("externalNodes.invalidUri")}</p>
          )}
        </>
      ) : (
        <>
          <div className="formGrid">
            <Label>
              {t("name")}
              <Input name="name" required defaultValue={item?.name} />
            </Label>
            <Label>
              {t("protocol")}
              <Select
                value={protocol}
                disabled={!!item}
                onChange={(e) => chooseProtocol(e.target.value)}
              >
                {protocols.map((p) => (
                  <option key={p} value={p}>
                    {stackLabel(p, t)}
                  </option>
                ))}
              </Select>
            </Label>
            <Label>
              {t("externalNodes.address")}
              <Input
                name="host"
                required
                autoCapitalize="none"
                spellCheck={false}
                defaultValue={item?.host}
              />
            </Label>
            <Label>
              {t("port")}
              <Input
                name="port"
                required
                type="number"
                min={1}
                max={65535}
                defaultValue={item?.port}
              />
            </Label>
          </div>
          {!item && (
            <div className="formGrid" key={protocol}>
              {usesUuid && (
                <Label>
                  {t("externalNodes.uuid")}
                  <Input name="uuid" required spellCheck={false} />
                </Label>
              )}
              {protocol === "shadowsocks" && (
                <Label>
                  {t("ss_method")}
                  <Input name="ss_method" required defaultValue="aes-128-gcm" />
                </Label>
              )}
              {hasPassword && (
                <Label>
                  {t("password")}
                  <Input
                    name="password"
                    type="password"
                    autoComplete="new-password"
                    required
                  />
                </Label>
              )}
              <Label>
                {t("transport")}
                <Select
                  value={transport}
                  onChange={(e) => setTransport(e.target.value)}
                >
                  {(udp
                    ? ["udp"]
                    : ["vless", "vmess", "trojan"].includes(protocol)
                      ? [
                          "tcp",
                          "ws",
                          "grpc",
                          ...(protocol === "vmess" ? [] : ["xhttp"]),
                        ]
                      : ["tcp"]
                  ).map((v) => (
                    <option key={v} value={v}>
                      {stackLabel(v, t)}
                    </option>
                  ))}
                </Select>
              </Label>
              <Label>
                {t("securityLayer")}
                <Select
                  value={security}
                  onChange={(e) => setSecurity(e.target.value)}
                >
                  {(protocol === "vless" || protocol === "trojan"
                    ? ["none", "tls", "reality"]
                    : protocol === "vmess"
                      ? ["none", "tls"]
                      : protocol === "shadowsocks"
                        ? ["none"]
                        : ["tls"]
                  ).map((v) => (
                    <option key={v} value={v}>
                      {stackLabel(v, t)}
                    </option>
                  ))}
                </Select>
              </Label>
              {(transport === "ws" || transport === "xhttp") && (
                <>
                  <Label>
                    {t(transport === "ws" ? "ws_path" : "xhttp_path")}
                    <Input name={`${transport}_path`} />
                  </Label>
                  <Label>
                    {t(transport === "ws" ? "ws_host" : "xhttp_host")}
                    <Input name={`${transport}_host`} />
                  </Label>
                </>
              )}
              {transport === "grpc" && (
                <Label>
                  {t("grpc_service_name")}
                  <Input name="grpc_service_name" />
                </Label>
              )}
              {security === "reality" && (
                <>
                  <Label>
                    {t("reality_public_key")}
                    <Input name="reality_public_key" required />
                  </Label>
                  <Label>
                    {t("externalNodes.shortId")}
                    <Input name="reality_short_id" />
                  </Label>
                </>
              )}
              {security !== "none" && (
                <Label>
                  {t("sni")}
                  <Input name="sni" />
                </Label>
              )}
              {security === "tls" && (
                <Label className="row">
                  {t("externalNodes.insecure")}
                  <Switch role="switch" name="insecure" />
                </Label>
              )}
            </div>
          )}
        </>
      )}
      {item && (
        <>
          <Label>
            {t("externalNodes.alias")}
            <Input
              name="alias"
              placeholder={item.name}
              defaultValue={item.alias}
            />
          </Label>
          <div className="row wrap">
            <Label className="row">
              <Switch name="favorite" defaultChecked={item.favorite} />
              {t("externalNodes.favorite")}
            </Label>
            <Label className="row">
              <Switch name="hidden" defaultChecked={item.hidden} />
              {t("externalNodes.hide")}
            </Label>
          </div>
        </>
      )}
      <Label>
        {t("tags")}
        <Input name="tags" defaultValue={item?.tags?.join(", ")} />
      </Label>
      <Label>
        {t("remark")}
        <textarea rows={2} name="remark" defaultValue={item?.remark} />
      </Label>
      <Label className="row spread">
        {t("enabled")}
        <Switch
          role="switch"
          name="enabled"
          defaultChecked={item?.enabled ?? true}
        />
      </Label>
      {!item?.subscription_id && (
        <ExternalAccessFields value={access} set={setAccess} />
      )}
      {item?.scope === "shared" &&
        (access.scope !== item.scope || access.owner_id !== item.owner_id) && (
          <p role="alert">{t("externalNodes.grantsReset")}</p>
        )}
      {save.error && <p role="alert">{save.error.message}</p>}
      <div className="externalFooter">
        <Button onClick={onClose}>{t("cancel")}</Button>
        <Button
          className="primary"
          type="submit"
          disabled={save.isPending || (mode === "uri" && !preview)}
        >
          {t("save")}
        </Button>
      </div>
    </form>
  );
}
