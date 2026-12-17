package sub

import (
	"cmp"
	"strconv"
	"strings"
	"unicode"
)

func profileValue(value string) string {
	if strings.ContainsAny(value, ",#;") || value != strings.TrimSpace(value) {
		return `"` + value + `"`
	}
	return value
}

// Profile arguments support quoted commas, but embedded quotes and line
// breaks have no portable escape. Skip that endpoint instead of producing
// another argument or section from a user-supplied label or credential.
func profileText(values ...string) bool {
	for _, value := range values {
		if strings.ContainsAny(value, "\"\u2028\u2029") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

func (e Endpoint) profileLine(format string) string {
	c := e.Config
	if e.Name == "" || e.Name != strings.TrimSpace(e.Name) || strings.ContainsAny(e.Name, "=,[]#;") ||
		strings.HasPrefix(e.Name, "//") || !profileText(e.Name, e.Host, e.UUID, e.Password, e.DialerProxy,
		e.ServerName(), c.SSMethod, c.Flow, c.WSPath, c.WSHost, c.GRPCServiceName,
		c.XHTTPPath, c.XHTTPHost, c.XHTTPMode, c.Hy2ObfsPass, c.Hy2HopPorts, c.RealityPublicKey, first(c.RealityShortIDs),
		strings.Join(c.ALPN, ",")) {
		return ""
	}
	kind := e.Protocol
	fields := []string{kind, profileValue(e.Host), strconv.Itoa(e.Port)}
	add := func(key, value string) {
		if value != "" {
			fields = append(fields, key+"="+profileValue(value))
		}
	}
	loon := format == "loon"
	tls := c.Security == "tls" || c.Security == "reality"
	if !loon && c.Security == "reality" {
		return ""
	}
	switch kind {
	case "vmess", "vless", "trojan":
		if loon {
			switch kind {
			case "vmess":
				fields[0] = "VMess"
				fields = append(fields, "auto", `"`+e.UUID+`"`, "alterId=0")
			case "vless":
				fields[0] = "VLESS"
				fields = append(fields, `"`+e.UUID+`"`)
				add("flow", c.Flow)
			case "trojan":
				fields[0] = "Trojan"
				fields = append(fields, `"`+e.Password+`"`)
			}
			add("transport", cmp.Or(c.Transport, "tcp"))
			add("over-tls", strconv.FormatBool(tls))
			switch c.Transport {
			case "", "tcp":
			case "ws":
				add("path", c.WSPath)
				add("host", c.WSHost)
			case "grpc":
				if e.DialerProxy != "" {
					return ""
				}
				add("grpc-service-name", c.GRPCServiceName)
			case "xhttp":
				add("path", c.XHTTPPath)
				add("host", c.XHTTPHost)
				add("xhttp-mode", c.XHTTPMode)
			default:
				return ""
			}
		} else {
			if kind == "vless" || kind == "trojan" && !tls {
				return ""
			}
			if kind == "vmess" {
				add("username", e.UUID)
				add("vmess-aead", "true")
				add("tls", strconv.FormatBool(tls))
			} else {
				add("password", e.Password)
			}
			switch c.Transport {
			case "", "tcp":
			case "ws":
				add("ws", "true")
				add("ws-path", c.WSPath)
				if c.WSHost != "" {
					if strings.Contains(c.WSHost, "|") {
						return ""
					}
					add("ws-headers", "Host:"+c.WSHost)
				}
			default:
				return ""
			}
		}
	case "shadowsocks":
		if loon {
			fields[0] = "Shadowsocks"
			fields = append(fields, profileValue(c.SSMethod), `"`+e.Password+`"`)
		} else {
			fields[0] = "ss"
			add("encrypt-method", c.SSMethod)
			add("password", e.Password)
			add("udp-relay", "true")
		}
	case "anytls", "hysteria2":
		if loon {
			if kind == "anytls" {
				fields[0] = "AnyTLS"
			} else {
				fields[0] = "Hysteria2"
			}
			fields = append(fields, `"`+e.Password+`"`)
		} else {
			add("password", e.Password)
		}
		if kind == "hysteria2" {
			add("salamander-password", c.Hy2ObfsPass)
			if c.Hy2DownMbps > 0 {
				add("download-bandwidth", strconv.Itoa(c.Hy2DownMbps))
			}
			if c.Hy2HopPorts != "" {
				add("port-hopping", c.Hy2HopPorts)
				if c.Hy2HopInterval > 0 {
					add("port-hopping-interval", strconv.Itoa(c.Hy2HopInterval))
				}
			}
		}
	case "tuic":
		if loon {
			return ""
		}
		fields[0] = "tuic-v5"
		add("uuid", e.UUID)
		add("password", e.Password)
	default:
		return ""
	}
	if tls {
		add("sni", e.ServerName())
		if c.Security == "reality" {
			fields = append(fields, `public-key="`+c.RealityPublicKey+`"`)
			add("short-id", first(c.RealityShortIDs))
		} else if e.Insecure {
			add("skip-cert-verify", "true")
		}
		add("alpn", strings.Join(c.ALPN, ","))
	}
	if loon {
		add("udp", "true")
	} else {
		add("underlying-proxy", e.DialerProxy)
	}
	return strings.Join(fields, ", ")
}
