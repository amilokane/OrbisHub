package spec

import (
	"encoding/json"
	"github.com/orbishub/orbishub/internal/model"
)

const TypeSingbox = "singbox"
const TypeXray = "xray"

type Capabilities struct {
	Type        string        `json:"type"`
	Name        string        `json:"name"`
	ReleaseRepo string        `json:"release_repo"`
	Protocols   []ProtocolCap `json:"protocols"`
}
type ProtocolCap struct {
	Protocol         string         `json:"protocol"`
	MultiUserMethods []string       `json:"multi_user_methods,omitempty"`
	MultiUser        bool           `json:"multi_user"`
	Networks         []string       `json:"networks"`
	Transports       []TransportCap `json:"transports"`
}
type TransportCap struct {
	Type       string   `json:"type"`
	Securities []string `json:"securities"`
}
type InboundConfig struct {
	Transport          string          `json:"transport"`
	WSPath             string          `json:"ws_path"`
	WSHost             string          `json:"ws_host"`
	GRPCServiceName    string          `json:"grpc_service_name"`
	XHTTPPath          string          `json:"xhttp_path"`
	XHTTPHost          string          `json:"xhttp_host"`
	XHTTPMode          string          `json:"xhttp_mode"`
	Security           string          `json:"security"`
	SNI                string          `json:"sni"`
	ALPN               []string        `json:"alpn"`
	RealityDest        string          `json:"reality_dest"`
	RealityServerNames []string        `json:"reality_server_names"`
	RealityPrivateKey  string          `json:"reality_private_key"`
	RealityPublicKey   string          `json:"reality_public_key"`
	RealityShortIDs    []string        `json:"reality_short_ids"`
	Fingerprint        string          `json:"fingerprint"`
	Flow               string          `json:"flow"`
	SSMethod           string          `json:"ss_method"`
	ServerPassword     string          `json:"server_password"`
	DefaultUUID        string          `json:"default_uuid"`
	Hy2UpMbps          int             `json:"hy2_up_mbps"`
	Hy2DownMbps        int             `json:"hy2_down_mbps"`
	Hy2ObfsPass        string          `json:"hy2_obfs_pass"`
	Hy2HopPorts        string          `json:"hy2_hop_ports,omitempty"`
	Hy2HopInterval     int             `json:"hy2_hop_interval,omitempty"`
	TUICCongestion     string          `json:"tuic_congestion"`
	PaddingScheme      []string        `json:"padding_scheme"`
	Sniff              bool            `json:"sniff"`
	ExtraJSON          json.RawMessage `json:"extra_json,omitempty"`
}
type ProxyEndpoint struct {
	Name     string        `json:"name"`
	Protocol string        `json:"protocol"`
	Host     string        `json:"host"`
	Port     int           `json:"port"`
	UUID     string        `json:"uuid"`
	Password string        `json:"password"`
	Config   InboundConfig `json:"config"`
}
type RelayOutbound struct {
	RelayID        int64
	EntryInboundID int64
	Reject         bool
	Target         ProxyEndpoint
	Insecure       bool
}
type PortForward struct {
	RelayID    int64
	ListenPort int
	TargetHost string
	TargetPort int
}

func (e ProxyEndpoint) ServerName() string {
	if e.Config.SNI == "" && len(e.Config.RealityServerNames) > 0 {
		return e.Config.RealityServerNames[0]
	}
	return e.Config.SNI
}

type CertFileRef struct {
	ID      int64  `json:"id"`
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
}
type RenderContext struct {
	Node               model.Node
	Inbounds           []model.Inbound
	Users              map[int64][]model.User
	Relays             []RelayOutbound
	PortForwards       []PortForward
	AllowedSourceCIDRs []string
}
type ExportContext = RenderContext
type Adapter interface {
	Type() string
	Capabilities() Capabilities
	ValidateInbound(model.Inbound) error
	NormalizeInbound(*model.Inbound) error
	PortNetworks(model.Inbound) []string
	RenderServerConfig(RenderContext) ([]byte, error)
	ExportEndpoints(ExportContext) ([]ProxyEndpoint, error)
}
