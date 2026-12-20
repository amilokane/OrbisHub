import { type ExternalNodeConfig, client } from "../../api";

export const protocols = [
  "vless",
  "vmess",
  "trojan",
  "shadowsocks",
  "hysteria2",
  "tuic",
  "anytls",
] as const;
interface Address {
  name: string;
  host: string;
  port: number;
}

export function splitTags(value: string) {
  return [
    ...new Set(
      value
        .split(/[,，]/)
        .map((tag) => tag.trim())
        .filter(Boolean),
    ),
  ];
}

export function invalidateExternalNodes() {
  return Promise.all(
    [
      "external-nodes",
      "external-subscriptions",
      "relays",
      "inbounds",
      "users",
      "policy-groups",
    ].map((key) => client.invalidateQueries({ queryKey: [key] })),
  );
}

export function hostPort(host: string, port: number) {
  return `${host.includes(":") ? `[${host}]` : host}:${port}`;
}

function encodeBase64(value: string) {
  return btoa(
    Array.from(new TextEncoder().encode(value), (c) =>
      String.fromCharCode(c),
    ).join(""),
  );
}

function decodeBase64(value: string) {
  return new TextDecoder("utf-8", { fatal: true }).decode(
    Uint8Array.from(atob(value.replace(/-/g, "+").replace(/_/g, "/")), (c) =>
      c.charCodeAt(0),
    ),
  );
}

// Only preview the address here. The API parses and validates the full configuration.
function readShare(raw: string) {
  const scheme = raw.slice(0, raw.indexOf("://")).toLowerCase();
  const protocol =
    scheme === "hy2" ? "hysteria2" : scheme === "ss" ? "shadowsocks" : scheme;
  if (!protocols.some((value) => value === protocol)) throw new Error();
  const body = raw.slice(scheme.length + 3);
  if (protocol === "vmess") {
    const data = JSON.parse(decodeBase64(body));
    const host = String(data.add || "");
    const port = Number(data.port);
    return {
      protocol,
      host,
      port,
      name: String(data.ps || hostPort(host, port)),
      withAddress: (address: Address) =>
        `vmess://${encodeBase64(JSON.stringify({ ...data, ps: address.name, add: address.host, port: String(address.port) }))}`,
    };
  }
  const authority = body.split(/[?#]/, 1)[0];
  if (protocol === "shadowsocks" && !authority.includes("@")) {
    const decoded = decodeBase64(authority);
    const at = decoded.lastIndexOf("@");
    if (at < 0) throw new Error();
    const address = new URL(`ss://${decoded.slice(at + 1)}`);
    const host = address.hostname.replace(/^\[|\]$/g, "");
    const port = Number(address.port);
    const fragment = body.indexOf("#");
    const name =
      fragment < 0 ? "" : decodeURIComponent(body.slice(fragment + 1));
    const query = body.slice(authority.length).split("#", 1)[0];
    return {
      protocol,
      host,
      port,
      name: name || hostPort(host, port),
      withAddress: (next: Address) =>
        `ss://${encodeBase64(decoded.slice(0, at + 1) + hostPort(next.host, next.port))}${query}#${encodeURIComponent(next.name)}`,
    };
  }
  const parsed = new URL(raw);
  const host = parsed.hostname.replace(/^\[|\]$/g, "");
  const port = Number(parsed.port);
  return {
    protocol,
    host,
    port,
    name: decodeURIComponent(parsed.hash.slice(1)) || hostPort(host, port),
    withAddress: (address: Address) => {
      const updated = new URL(parsed);
      updated.host = hostPort(address.host, address.port);
      updated.hash = encodeURIComponent(address.name);
      return updated.href;
    },
  };
}

export function previewShare(raw: string) {
  try {
    if (!raw || /[\r\n]/.test(raw)) return null;
    const share = readShare(raw);
    return share.host &&
      Number.isInteger(share.port) &&
      share.port >= 1 &&
      share.port <= 65535
      ? share
      : null;
  } catch {
    return null;
  }
}

export function manualShare(
  protocol: string,
  address: Address,
  cfg: ExternalNodeConfig,
) {
  if (protocol === "vmess") {
    return `vmess://${encodeBase64(
      JSON.stringify({
        v: "2",
        ps: address.name,
        add: address.host,
        port: String(address.port),
        id: cfg.uuid,
        aid: "0",
        scy: "auto",
        net: cfg.transport,
        type: cfg.transport === "grpc" ? "gun" : "none",
        path: cfg.transport === "grpc" ? cfg.grpc_service_name : cfg.ws_path,
        host: cfg.ws_host,
        tls: cfg.security === "tls" ? "tls" : "",
        sni: cfg.sni,
        allowInsecure: cfg.insecure,
      }),
    )}`;
  }
  const query = new URLSearchParams();
  let auth = encodeURIComponent(cfg.password || "");
  let scheme = protocol;
  if (protocol === "shadowsocks") {
    scheme = "ss";
    auth = cfg.ss_method?.startsWith("2022-")
      ? `${encodeURIComponent(cfg.ss_method)}:${auth}`
      : encodeBase64(`${cfg.ss_method}:${cfg.password}`)
          .replace(/\+/g, "-")
          .replace(/\//g, "_")
          .replace(/=+$/, "");
  } else if (protocol === "tuic") {
    auth = `${encodeURIComponent(cfg.uuid || "")}:${auth}`;
  } else if (protocol === "vless") {
    auth = encodeURIComponent(cfg.uuid || "");
    query.set("encryption", "none");
  }
  const options = {
    type: cfg.transport,
    security: cfg.security,
    sni: cfg.sni,
    pbk: cfg.reality_public_key,
    sid: cfg.reality_short_id,
    path: cfg.ws_path || cfg.xhttp_path,
    host: cfg.ws_host || cfg.xhttp_host,
    serviceName: cfg.grpc_service_name,
  };
  for (const [key, value] of Object.entries(options))
    if (value) query.set(key, value);
  if (cfg.insecure)
    query.set(
      protocol === "anytls" || protocol === "hysteria2"
        ? "insecure"
        : "allowInsecure",
      "1",
    );
  return `${scheme}://${auth}@${hostPort(address.host, address.port)}?${query}#${encodeURIComponent(address.name)}`;
}
