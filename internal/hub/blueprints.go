package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"golang.org/x/sync/errgroup"
)

type blueprintItemSpec struct {
	Key           string `json:"key"`
	NameSuffix    string `json:"name_suffix"`
	KernelType    string `json:"kernel_type"`
	Protocol      string `json:"protocol"`
	Transport     string `json:"transport"`
	Security      string `json:"security"`
	PreferredPort int    `json:"preferred_port"`
	RequiresCert  bool   `json:"requires_cert"`
	SupportsHop   bool   `json:"supports_hop,omitempty"`
}

type InboundBlueprint struct {
	ID           string              `json:"id"`
	Name         string              `json:"name"`
	Description  string              `json:"description"`
	RequiresCert bool                `json:"requires_cert"`
	Items        []blueprintItemSpec `json:"items"`
}

var builtinBlueprints = []InboundBlueprint{
	{
		ID:           "reality_hy2",
		Name:         "VLESS Reality + Hysteria2",
		Description:  "Balanced TCP anti-censorship + high-throughput UDP stack (sing-box).",
		RequiresCert: true,
		Items: []blueprintItemSpec{
			{Key: "vless_reality", NameSuffix: "Reality", KernelType: spec.TypeSingbox, Protocol: "vless", Transport: "tcp", Security: "reality", PreferredPort: 443},
			{Key: "hysteria2", NameSuffix: "Hy2", KernelType: spec.TypeSingbox, Protocol: "hysteria2", Transport: "udp", Security: "tls", PreferredPort: 443, RequiresCert: true, SupportsHop: true},
		},
	},
	{
		ID:           "reality_only",
		Name:         "VLESS Reality Vision",
		Description:  "Zero-certificate VLESS + Reality + Vision setup, ready in one click.",
		RequiresCert: false,
		Items: []blueprintItemSpec{
			{Key: "vless_reality", NameSuffix: "Reality", KernelType: spec.TypeSingbox, Protocol: "vless", Transport: "tcp", Security: "reality", PreferredPort: 443},
		},
	},
	{
		ID:           "full_stack",
		Name:         "Full Stack (Reality + Hy2 + AnyTLS + SS2022)",
		Description:  "Complete multi-protocol bundle covering desktop, mobile, and router clients.",
		RequiresCert: true,
		Items: []blueprintItemSpec{
			{Key: "vless_reality", NameSuffix: "Reality", KernelType: spec.TypeSingbox, Protocol: "vless", Transport: "tcp", Security: "reality", PreferredPort: 443},
			{Key: "hysteria2", NameSuffix: "Hy2", KernelType: spec.TypeSingbox, Protocol: "hysteria2", Transport: "udp", Security: "tls", PreferredPort: 443, RequiresCert: true, SupportsHop: true},
			{Key: "anytls", NameSuffix: "AnyTLS", KernelType: spec.TypeSingbox, Protocol: "anytls", Transport: "tcp", Security: "tls", PreferredPort: 8443, RequiresCert: true},
			{Key: "ss2022", NameSuffix: "SS2022", KernelType: spec.TypeSingbox, Protocol: "shadowsocks", Transport: "tcp", Security: "none", PreferredPort: 20443},
		},
	},
	{
		ID:           "residential_exit",
		Name:         "Residential Exit (SS2022 + Reality)",
		Description:  "Certificate-free landing stack tailored for residential / relay exits.",
		RequiresCert: false,
		Items: []blueprintItemSpec{
			{Key: "ss2022", NameSuffix: "SS2022", KernelType: spec.TypeSingbox, Protocol: "shadowsocks", Transport: "tcp", Security: "none", PreferredPort: 20443},
			{Key: "vless_reality", NameSuffix: "Reality", KernelType: spec.TypeSingbox, Protocol: "vless", Transport: "tcp", Security: "reality", PreferredPort: 443},
		},
	},
}

func findBlueprint(id string) (InboundBlueprint, bool) {
	for _, bp := range builtinBlueprints {
		if bp.ID == id {
			return bp, true
		}
	}
	return InboundBlueprint{}, false
}

func (s *Server) listBlueprints(w http.ResponseWriter, r *http.Request) {
	reply(w, http.StatusOK, builtinBlueprints)
}

type applyBlueprintRequest struct {
	BlueprintID        string  `json:"blueprint_id"`
	NodeIDs            []int64 `json:"node_ids,omitempty"`
	KernelType         string  `json:"kernel_type,omitempty"` // optional override for reality_only / residential_exit
	CertID             *int64  `json:"cert_id,omitempty"`
	RealitySNI         string  `json:"reality_sni,omitempty"`
	AutoSNI            bool    `json:"auto_sni,omitempty"`
	Hy2HopPorts        string  `json:"hy2_hop_ports,omitempty"`
	Hy2UpMbps          int     `json:"hy2_up_mbps,omitempty"`
	Hy2DownMbps        int     `json:"hy2_down_mbps,omitempty"`
	Hy2Obfs            bool    `json:"hy2_obfs,omitempty"`
	NamePrefix         string  `json:"name_prefix,omitempty"`
	SkipTLSWithoutCert bool    `json:"skip_tls_without_cert,omitempty"`
}

type blueprintNodeResult struct {
	NodeID   int64           `json:"node_id"`
	NodeName string          `json:"node_name"`
	SNI      string          `json:"reality_sni,omitempty"`
	Created  []model.Inbound `json:"created"`
	Skipped  []string        `json:"skipped,omitempty"`
	Error    string          `json:"error,omitempty"`
}

func (s *Server) applyNodeBlueprint(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var req applyBlueprintRequest
	if !body(w, r, &req) {
		return
	}
	bp, ok := findBlueprint(req.BlueprintID)
	if !ok {
		fail(w, http.StatusBadRequest, "unknown blueprint_id")
		return
	}
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	res, err := s.deployBlueprintToNode(r.Context(), epoch, id, bp, req)
	if err != nil {
		if errors.Is(err, errBlueprintRestore) {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	reply(w, http.StatusCreated, res)
}

var errBlueprintRestore = errors.New("database restored during blueprint deployment")

func (s *Server) fleetApplyBlueprint(w http.ResponseWriter, r *http.Request) {
	var req applyBlueprintRequest
	if !body(w, r, &req) {
		return
	}
	bp, ok := findBlueprint(req.BlueprintID)
	if !ok {
		fail(w, http.StatusBadRequest, "unknown blueprint_id")
		return
	}
	if len(req.NodeIDs) == 0 {
		fail(w, http.StatusBadRequest, "select at least one node")
		return
	}
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	nodes, err := s.selectFleetNodes(req.NodeIDs)
	if err != nil {
		result(w, nil, err)
		return
	}
	results := make([]blueprintNodeResult, len(nodes))
	var group errgroup.Group
	group.SetLimit(4)
	for i, n := range nodes {
		idx, node := i, n
		group.Go(func() error {
			res, err := s.deployBlueprintToNode(r.Context(), epoch, node.ID, bp, req)
			if err != nil {
				results[idx] = blueprintNodeResult{NodeID: node.ID, NodeName: node.Name, Created: []model.Inbound{}, Error: err.Error()}
				return nil
			}
			results[idx] = res
			return nil
		})
	}
	_ = group.Wait()
	reply(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) pickAutoRealitySNI(ctx context.Context, nodeID int64) string {
	online, supported := s.WS.realityProbeSupport(nodeID)
	if !online || !supported {
		return ""
	}
	pools := realityRegionalDomainMap()
	global := realityGlobalDomainList()
	cmdCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ack, err := s.WS.SendCommand(cmdCtx, nodeID, p.ProbeRealitySNI, p.ProbeRealitySNIPayload{
		RegionalPools: pools,
		GlobalPool:    global,
		DetectCountry: true,
		CheckHTTP:     true,
		TimeoutMs:     3000,
	})
	if err != nil {
		return ""
	}
	var resp p.ProbeRealitySNIAckPayload
	if json.Unmarshal(ack.Payload, &resp) != nil || !resp.OK {
		return ""
	}
	var best string
	var bestRTT int64 = 1<<62 - 1
	for _, item := range resp.Results {
		if item.OK && !item.IsCloudflare && !item.IsRedirect && (item.TLSVersion == "TLSv1.3" || item.TLSVersion == "TLS 1.3") {
			if item.RTTMs > 0 && item.RTTMs < bestRTT {
				bestRTT = item.RTTMs
				best = item.Domain
			}
		}
	}
	if best == "" {
		for _, item := range resp.Results {
			if item.OK {
				return item.Domain
			}
		}
	}
	return best
}

func matchCertHost(pattern, host string) bool {
	pattern = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(pattern), "."))
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if pattern == "" || host == "" {
		return false
	}
	if pattern == host {
		return true
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:]
		if len(host) > len(suffix) && strings.HasSuffix(host, suffix) {
			label := host[:len(host)-len(suffix)]
			return label != "" && !strings.Contains(label, ".")
		}
	}
	return false
}

func (s *Server) autoMatchCert(node model.Node, reqCertID *int64) (*model.Certificate, error) {
	if reqCertID != nil && *reqCertID > 0 {
		c, err := s.store.GetCertificate(*reqCertID)
		if err != nil {
			return nil, errors.New("selected certificate not found")
		}
		return &c, nil
	}
	certs, err := s.store.ListCertificates()
	if err != nil {
		return nil, err
	}
	host := strings.ToLower(strings.TrimSpace(node.Host))
	if host != "" {
		for i := range certs {
			c := certs[i]
			if matchCertHost(c.Domain, host) {
				return &c, nil
			}
			for _, san := range c.SANDomains {
				if matchCertHost(san, host) {
					return &c, nil
				}
			}
		}
	}
	return nil, nil
}

func allocateFreePort(existing []model.Inbound, reservedPorts map[int]bool, preferred int, nets []string) (int, error) {
	occupied := make(map[int]bool, len(existing))
	var hops []spec.PortHopRange
	udp := slices.Contains(nets, "udp")
	for _, other := range existing {
		if !other.Enabled {
			continue
		}
		if udp {
			ranges, _, err := inboundHopRanges(other)
			if err != nil {
				return 0, fmt.Errorf("%s: %w", other.Name, err)
			}
			hops = append(hops, ranges...)
		}
		if adapter, ok := kernel.Default.Get(other.KernelType); ok {
			for _, network := range adapter.PortNetworks(other) {
				if slices.Contains(nets, network) {
					occupied[other.Port] = true
					break
				}
			}
		}
	}
	free := func(port int) bool {
		if reservedPorts[port] || occupied[port] {
			return false
		}
		for _, r := range hops {
			if port >= r.Start && port <= r.End {
				return false
			}
		}
		return true
	}
	for _, port := range []int{preferred, 8443, 20443, 20843, 24443, 30443} {
		if port >= 1 && port <= 65535 && free(port) {
			return port, nil
		}
	}
	for port := 21000; port <= 60000; port++ {
		if free(port) {
			return port, nil
		}
	}
	return 0, nil
}

func certSNIForNode(cert *model.Certificate, nodeHost string) string {
	if cert == nil {
		return ""
	}
	host := strings.TrimSuffix(strings.TrimSpace(nodeHost), ".")
	if matchCertHost(cert.Domain, host) {
		return host
	}
	for _, san := range cert.SANDomains {
		if matchCertHost(san, host) {
			return host
		}
	}
	if strings.HasPrefix(cert.Domain, "*.") {
		return ""
	}
	return cert.Domain
}

func (s *Server) deployBlueprintToNode(ctx context.Context, epoch uint64, nodeID int64, bp InboundBlueprint, req applyBlueprintRequest) (blueprintNodeResult, error) {
	node, err := s.store.GetNode(nodeID)
	if err != nil {
		return blueprintNodeResult{}, err
	}
	if strings.TrimSpace(req.Hy2HopPorts) != "" {
		if _, _, err := spec.ParsePortHopRanges(req.Hy2HopPorts); err != nil {
			return blueprintNodeResult{}, err
		}
	}
	cert, err := s.autoMatchCert(node, req.CertID)
	if err != nil {
		return blueprintNodeResult{}, err
	}
	// Pre-validate certificate requirement before any DB writes so a missing TLS
	// certificate never commits partial inbounds.
	if cert == nil && !req.SkipTLSWithoutCert {
		for _, item := range bp.Items {
			if item.RequiresCert {
				return blueprintNodeResult{}, fmt.Errorf("blueprint %q requires a TLS certificate for %s", bp.Name, item.Protocol)
			}
		}
	}
	sni := strings.TrimSpace(req.RealitySNI)
	if sni == "" && req.AutoSNI {
		sni = s.pickAutoRealitySNI(ctx, nodeID)
	}
	if sni == "" {
		sni = "www.openssl.org"
	}

	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	if s.restoreEpoch.Load() != epoch {
		return blueprintNodeResult{}, errBlueprintRestore
	}

	existing, err := s.store.ListInboundsByNode(nodeID)
	if err != nil {
		return blueprintNodeResult{}, err
	}
	reservedPorts, err := s.portForwardPortsByNode(nodeID)
	if err != nil {
		return blueprintNodeResult{}, err
	}
	prefix := strings.TrimSpace(req.NamePrefix)
	if prefix == "" {
		prefix = node.Name
	}

	res := blueprintNodeResult{
		NodeID:   node.ID,
		NodeName: node.Name,
		SNI:      sni,
		Created:  []model.Inbound{},
	}
	tlsSNI := certSNIForNode(cert, node.Host)
	planned := make([]model.Inbound, 0, len(bp.Items))
	simulated := slices.Clone(existing)
	hasHy2 := false

	for _, item := range bp.Items {
		kt := item.KernelType
		if req.KernelType != "" && (req.KernelType == spec.TypeSingbox || req.KernelType == spec.TypeXray) {
			if spec.SupportsRelay(req.KernelType, item.Protocol, item.Transport) {
				kt = req.KernelType
			}
		}
		adapter, ok := kernel.Default.Get(kt)
		if !ok {
			res.Skipped = append(res.Skipped, item.Key+": unsupported kernel")
			continue
		}
		if item.RequiresCert && cert == nil {
			res.Skipped = append(res.Skipped, item.Key+": no TLS certificate selected")
			continue
		}

		if item.RequiresCert && tlsSNI == "" {
			return blueprintNodeResult{}, fmt.Errorf("certificate does not cover node host %q, choose a matching certificate", node.Host)
		}
		cfg := spec.InboundConfig{
			Transport: item.Transport,
			Security:  item.Security,
			Sniff:     true,
		}
		var certID *int64
		switch item.Protocol {
		case "vless":
			priv, pub, err := crypto.RealityKeyPair()
			if err != nil {
				return blueprintNodeResult{}, err
			}
			cfg.Flow = "xtls-rprx-vision"
			cfg.Fingerprint = "chrome"
			cfg.RealityDest = sni + ":443"
			cfg.RealityServerNames = []string{sni}
			cfg.RealityPrivateKey = priv
			cfg.RealityPublicKey = pub
			cfg.RealityShortIDs = []string{crypto.RandomHex(8)}
		case "hysteria2":
			cid := cert.ID
			certID = &cid
			cfg.SNI = tlsSNI
			cfg.Hy2UpMbps = req.Hy2UpMbps
			cfg.Hy2DownMbps = req.Hy2DownMbps
			if req.Hy2Obfs {
				cfg.Hy2ObfsPass = crypto.RandomHex(12)
			}
			if strings.TrimSpace(req.Hy2HopPorts) != "" {
				cfg.Hy2HopPorts = strings.TrimSpace(req.Hy2HopPorts)
			}
		case "anytls":
			cid := cert.ID
			certID = &cid
			cfg.SNI = tlsSNI
		case "shadowsocks":
			psk, err := crypto.SS2022PSK(32)
			if err != nil {
				return blueprintNodeResult{}, err
			}
			cfg.SSMethod = "2022-blake3-aes-256-gcm"
			cfg.ServerPassword = psk
		}

		cfgRaw, err := json.Marshal(cfg)
		if err != nil {
			return blueprintNodeResult{}, err
		}
		probeInbound := model.Inbound{
			NodeID:     nodeID,
			KernelType: kt,
			Name:       fmt.Sprintf("%s-%s", prefix, item.NameSuffix),
			Protocol:   item.Protocol,
			Listen:     "0.0.0.0",
			Port:       item.PreferredPort,
			CertID:     certID,
			ConfigJSON: string(cfgRaw),
			Enabled:    true,
		}
		port, err := allocateFreePort(simulated, reservedPorts, item.PreferredPort, adapter.PortNetworks(probeInbound))
		if err != nil {
			return blueprintNodeResult{}, err
		}
		if port == 0 {
			res.Skipped = append(res.Skipped, item.Key+": no free port")
			continue
		}
		probeInbound.Port = port
		if err := adapter.NormalizeInbound(&probeInbound); err != nil {
			return blueprintNodeResult{}, err
		}
		simulated = append(simulated, probeInbound)
		planned = append(planned, probeInbound)
		hasHy2 = hasHy2 || probeInbound.Protocol == "hysteria2"
	}

	if _, err := checkedPortHops(simulated, reservedPorts); err != nil {
		return blueprintNodeResult{}, err
	}
	createdEntries, err := s.store.CreateInbounds(planned)
	if err != nil {
		return blueprintNodeResult{}, err
	}
	res.Created = createdEntries
	if len(createdEntries) > 0 {
		s.syncEntries(createdEntries)
	}
	if hasHy2 && len(createdEntries) > 0 {
		s.syncNodePortHoppingAsync(nodeID, false)
	}
	return res, nil
}
