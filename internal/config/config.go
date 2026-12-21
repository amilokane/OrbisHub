package config

import (
	"flag"
	"fmt"
	"github.com/orbishub/orbishub/internal/crypto"
	"gopkg.in/yaml.v3"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type HubConfig struct {
	Host           string         `yaml:"host"`
	Port           int            `yaml:"port"`
	DataDir        string         `yaml:"data_dir"`
	AdminUser      string         `yaml:"admin_user"`
	AdminPass      string         `yaml:"admin_pass,omitempty"`
	JWTSecret      string         `yaml:"jwt_secret"`
	TrustProxy     bool           `yaml:"trust_proxy"`
	TrustedProxies []netip.Prefix `yaml:"trusted_proxies"`
	CORSOrigins    []string       `yaml:"cors_origins"`
}
type AgentConfig struct {
	HubURL            string        `yaml:"hub_url"`
	NodeToken         string        `yaml:"node_token"`
	EnrollCode        string        `yaml:"enroll_code,omitempty"`
	DataDir           string        `yaml:"data_dir"`
	TrafficInterval   time.Duration `yaml:"traffic_interval"`
	HeartbeatInterval time.Duration `yaml:"heartbeat_interval"`
}

func layers(args []string, defaults map[string]string) (map[string]string, map[string]any, error) {
	f := flag.NewFlagSet("orbishub", flag.ContinueOnError)
	for k := range defaults {
		f.String(strings.ReplaceAll(k, "_", "-"), "", k)
	}
	if e := f.Parse(args); e != nil {
		return nil, nil, e
	}
	if f.NArg() != 0 {
		return nil, nil, fmt.Errorf("unexpected argument")
	}
	over := map[string]string{}
	for k := range defaults {
		upper := strings.ToUpper(k)
		if v, ok := os.LookupEnv("ORBISHUB_" + upper); ok {
			over[k] = v
		} else if v, ok := os.LookupEnv("NODAHUB_" + upper); ok {
			over[k] = v
		}
	}
	f.Visit(func(v *flag.Flag) { over[strings.ReplaceAll(v.Name, "-", "_")] = v.Value.String() })
	dir := defaults["data_dir"]
	if v, ok := over["data_dir"]; ok {
		dir = v
	}
	raw := map[string]any{}
	b, e := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if e == nil {
		if e = yaml.Unmarshal(b, &raw); e != nil {
			return nil, nil, e
		}
	} else if !os.IsNotExist(e) {
		return nil, nil, e
	}
	if raw == nil {
		raw = map[string]any{}
	}
	for k, v := range raw {
		if v == nil {
			continue
		}
		if a, ok := v.([]any); ok {
			s := []string{}
			for _, i := range a {
				s = append(s, fmt.Sprint(i))
			}
			defaults[k] = strings.Join(s, ",")
		} else {
			defaults[k] = fmt.Sprint(v)
		}
	}
	for k, v := range over {
		defaults[k] = v
	}
	return defaults, raw, nil
}
func LoadHub(args []string) (HubConfig, error) {
	m, raw, e := layers(args, map[string]string{"host": "0.0.0.0", "port": "8080", "data_dir": "./data", "admin_user": "admin", "admin_pass": "", "jwt_secret": "", "trust_proxy": "false", "trusted_proxies": "", "cors_origins": ""})
	var c HubConfig
	if e != nil {
		return c, e
	}
	c.Host = m["host"]
	c.Port, e = strconv.Atoi(m["port"])
	if e != nil || c.Port < 1 || c.Port > 65535 {
		return c, fmt.Errorf("invalid port")
	}
	c.DataDir = m["data_dir"]
	c.AdminUser = m["admin_user"]
	c.AdminPass = m["admin_pass"]
	c.JWTSecret = m["jwt_secret"]
	c.TrustProxy, e = strconv.ParseBool(m["trust_proxy"])
	if e != nil {
		return c, e
	}
	if m["trusted_proxies"] != "" {
		for _, part := range strings.Split(m["trusted_proxies"], ",") {
			item := strings.TrimSpace(part)
			prefix, err := netip.ParsePrefix(item)
			if err != nil {
				addr, err := netip.ParseAddr(item)
				if err != nil || addr.Zone() != "" {
					return c, fmt.Errorf("invalid trusted_proxies entry %q", item)
				}
				addr = addr.Unmap()
				prefix = netip.PrefixFrom(addr, addr.BitLen())
			}
			c.TrustedProxies = append(c.TrustedProxies, prefix)
		}
	}
	if m["cors_origins"] != "" {
		c.CORSOrigins = strings.Split(m["cors_origins"], ",")
	}
	if c.JWTSecret == "" {
		c.JWTSecret = crypto.RandomHex(32)
		raw["jwt_secret"] = c.JWTSecret
		delete(raw, "admin_pass")
		b, e := yaml.Marshal(raw)
		if e != nil {
			return c, e
		}
		if e = os.MkdirAll(c.DataDir, 0700); e != nil {
			return c, e
		}
		f, e := os.CreateTemp(c.DataDir, "config-*")
		if e != nil {
			return c, e
		}
		defer os.Remove(f.Name())
		_ = f.Chmod(0600)
		_, e = f.Write(b)
		ce := f.Close()
		if e != nil {
			return c, e
		}
		if ce != nil {
			return c, ce
		}
		e = os.Rename(f.Name(), filepath.Join(c.DataDir, "config.yaml"))
		return c, e
	}
	if len(c.JWTSecret) < 32 {
		return c, fmt.Errorf("jwt_secret must be at least 32 characters")
	}
	return c, nil
}
func LoadAgent(args []string) (AgentConfig, error) {
	m, _, e := layers(args, map[string]string{"data_dir": "./agent-data", "hub_url": "", "node_token": "", "enroll_code": "", "heartbeat_interval": "10s", "traffic_interval": "10s"})
	if e != nil {
		return AgentConfig{}, e
	}
	d, e := time.ParseDuration(m["heartbeat_interval"])
	if e != nil || d <= 0 || m["hub_url"] == "" || (m["node_token"] == "" && m["enroll_code"] == "") {
		// Also permit starting without CLI token/code if persisted runtime identity already exists.
		if e != nil || d <= 0 || m["hub_url"] == "" {
			return AgentConfig{}, fmt.Errorf("hub-url, node-token (or enroll-code) and positive heartbeat-interval required")
		}
		_, errConfirmed := os.Stat(filepath.Join(m["data_dir"], "agent-identity.json"))
		_, errCandidate := os.Stat(filepath.Join(m["data_dir"], "agent-identity.candidate.json"))
		if errConfirmed != nil && errCandidate != nil {
			return AgentConfig{}, fmt.Errorf("hub-url, node-token (or enroll-code) and positive heartbeat-interval required")
		}
	}
	interval, e := time.ParseDuration(m["traffic_interval"])
	if e != nil || interval <= 0 {
		return AgentConfig{}, fmt.Errorf("positive traffic interval required")
	}
	return AgentConfig{
		HubURL:            m["hub_url"],
		NodeToken:         m["node_token"],
		EnrollCode:        m["enroll_code"],
		DataDir:           m["data_dir"],
		TrafficInterval:   interval,
		HeartbeatInterval: d,
	}, nil
}
