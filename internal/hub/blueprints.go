package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/db"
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
	KernelType         string  `json:"kernel_type,omitempty"`
	CertID             *int64  `json:"cert_id,omitempty"`
	RealitySNI         string  `json:"reality_sni,omitempty"`
	AutoSNI            bool    `json:"auto_sni,omitempty"`
	Hy2HopPorts        string  `json:"hy2_hop_ports,omitempty"`
	Hy2UpMbps          int     `json:"hy2_up_mbps,omitempty"`
	Hy2DownMbps        int     `json:"hy2_down_mbps,omitempty"`
	Hy2Obfs            bool    `json:"hy2_obfs,omitempty"`
	NamePrefix         string  `json:"name_prefix,omitempty"`
	SkipTLSWithoutCert bool    `json:"skip_tls_without_cert,omitempty"`
	PreviewRevision    string  `json:"preview_revision,omitempty"`
	DeployMode         string  `json:"deploy_mode,omitempty"` // "" | save_only | deploy | install_and_deploy | queue
}

type blueprintNodeResult struct {
	NodeID           int64           `json:"node_id"`
	NodeName         string          `json:"node_name"`
	SNI              string          `json:"reality_sni,omitempty"`
	Created          []model.Inbound `json:"created"`
	Skipped          []string        `json:"skipped,omitempty"`
	DeploymentID     int64           `json:"deployment_id,omitempty"`
	DeploymentStatus string          `json:"deployment_status,omitempty"`
	Error            string          `json:"error,omitempty"`
}

var (
	errBlueprintRestore        = errors.New("database restored during blueprint deployment")
	errBlueprintPreviewChanged = errors.New("blueprint preview is outdated; refresh preview and retry")
	errBlueprintIdemConflict   = errors.New("idempotency key reused with different blueprint request")
)

func hashBlueprintRequest(nodeID int64, req applyBlueprintRequest) string {
	norm := req
	norm.NodeIDs = nil
	norm.PreviewRevision = ""
	b, _ := json.Marshal(struct {
		NodeID int64                 `json:"node_id"`
		Req    applyBlueprintRequest `json:"req"`
	}{NodeID: nodeID, Req: norm})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func computeBlueprintPreviewRevision(node model.Node, existing []model.Inbound, pfPorts map[int]bool, cert *model.Certificate, bpID string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "bp:%s:%d:%s:%t:%d", bpID, node.ID, node.Host, node.Enabled, len(existing))
	for _, inb := range existing {
		_, _ = fmt.Fprintf(h, "|%d:%s:%d:%s:%t:%d", inb.ID, inb.KernelType, inb.Port, inb.Listen, inb.Enabled, inb.UpdatedAt.Unix())
	}
	if len(pfPorts) > 0 {
		ports := make([]int, 0, len(pfPorts))
		for pt := range pfPorts {
			ports = append(ports, pt)
		}
		sort.Ints(ports)
		_, _ = fmt.Fprintf(h, "|pf:%v", ports)
	}
	if cert != nil {
		_, _ = fmt.Fprintf(h, "|cert:%d:%d", cert.ID, cert.NotAfter)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (s *Server) autoMatchCert(node model.Node, reqCertID *int64) (*model.Certificate, error) {
	c, _, err := s.autoMatchValidCert(node, reqCertID, time.Now())
	return c, err
}

// autoMatchValidCert strictly enforces R10: neither explicit nor auto-matched
// certificates may be expired, not-yet-valid, have mismatched private keys, or
// fail to cover the target TLS server name.
func (s *Server) autoMatchValidCert(node model.Node, reqCertID *int64, now time.Time) (cert *model.Certificate, invalidReason string, err error) {
	if reqCertID != nil && *reqCertID > 0 {
		c, gerr := s.store.GetCertificate(*reqCertID)
		if gerr != nil {
			return nil, "cert_not_found", errors.New("selected certificate not found")
		}
		targetSNI := certSNIForNode(&c, node.Host)
		if verr := ValidateCertificateMaterial(c, targetSNI, now); verr != nil {
			return nil, verr.Error(), verr
		}
		return &c, "", nil
	}
	certs, err := s.store.ListCertificates()
	if err != nil {
		return nil, "", err
	}
	host := strings.ToLower(strings.TrimSpace(node.Host))
	if host == "" {
		return nil, "missing_host", nil
	}
	var hostMatchedInvalid string
	for i := range certs {
		c := certs[i]
		coversHost := matchCertHost(c.Domain, host)
		if !coversHost {
			for _, san := range c.SANDomains {
				if matchCertHost(san, host) {
					coversHost = true
					break
				}
			}
		}
		if !coversHost {
			continue
		}
		if verr := ValidateCertificateMaterial(c, host, now); verr == nil {
			cp := c
			return &cp, "", nil
		} else if hostMatchedInvalid == "" {
			hostMatchedInvalid = verr.Error()
		}
	}
	return nil, hostMatchedInvalid, nil
}

func (s *Server) previewNodeBlueprint(w http.ResponseWriter, r *http.Request) {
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
	node, err := s.store.GetNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	existing, err := s.store.ListInboundsByNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	pfPorts, err := s.portForwardPortsByNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	now := time.Now()
	online := s.WS.online(id)
	resp := model.InboundPreviewResponse{
		Valid:       true,
		NodeID:      node.ID,
		NodeName:    node.Name,
		NodeOnline:  online,
		NodeEnabled: node.Enabled && node.PendingAction == "",
		MonitorOnly: node.MonitorOnly,
		Items:       []model.InboundPreviewItem{},
		Errors:      []model.InboundPreviewIssue{},
		Warnings:    []model.InboundPreviewIssue{},
	}

	if strings.TrimSpace(req.Hy2HopPorts) != "" {
		if _, _, herr := spec.ParsePortHopRanges(req.Hy2HopPorts); herr != nil {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
				Field: "hy2_hop_ports", Code: "invalid_hop_ports", Message: herr.Error(),
			})
		}
	}
	sni := "www.openssl.org"
	if strings.TrimSpace(req.RealitySNI) != "" {
		snis, serr := model.NormalizeRealitySNIList([]string{req.RealitySNI})
		if serr != nil {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
				Field: "reality_sni", Code: "invalid_sni", Message: serr.Error(),
			})
		} else if len(snis) > 0 {
			sni = snis[0]
		}
	}

	cert, certInvalidReason, certErr := s.autoMatchValidCert(node, req.CertID, now)
	if certErr != nil && !req.SkipTLSWithoutCert {
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
			Field: "cert_id", Code: "cert_invalid", Message: certErr.Error(),
		})
	} else if certInvalidReason != "" && cert == nil && bp.RequiresCert {
		if req.SkipTLSWithoutCert {
			resp.Warnings = append(resp.Warnings, model.InboundPreviewIssue{
				Field: "cert_id", Code: "cert_unusable_skipped", Message: certInvalidReason,
			})
		} else {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
				Field: "cert_id", Code: "cert_invalid", Message: certInvalidReason,
			})
		}
	}
	if cert == nil && bp.RequiresCert && !req.SkipTLSWithoutCert && certErr == nil && certInvalidReason == "" {
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
			Field: "cert_id", Code: "cert_missing", Message: fmt.Sprintf("blueprint %q requires a valid TLS certificate", bp.Name),
		})
	}

	prefix := strings.TrimSpace(req.NamePrefix)
	if prefix == "" {
		prefix = node.Name
	}
	tlsSNI := certSNIForNode(cert, node.Host)
	simulated := slices.Clone(existing)
	reqKernelsMap := map[string]bool{}
	missingKernelsMap := map[string]bool{}
	createCount := 0

	for _, item := range bp.Items {
		kt := item.KernelType
		if req.KernelType != "" && (req.KernelType == spec.TypeSingbox || req.KernelType == spec.TypeXray) {
			if spec.SupportsRelay(req.KernelType, item.Protocol, item.Transport) {
				kt = req.KernelType
			}
		}
		adapter, ok := kernel.Default.Get(kt)
		var kInst, kRun bool
		var kVer string
		for _, k := range node.Kernels {
			if k.KernelType == kt {
				kInst, kRun, kVer = k.Installed, k.Running, k.Version
				break
			}
		}
		prevItem := model.InboundPreviewItem{
			Key:             item.Key,
			Name:            fmt.Sprintf("%s-%s", prefix, item.NameSuffix),
			NodeID:          node.ID,
			NodeName:        node.Name,
			KernelType:      kt,
			Protocol:        item.Protocol,
			Transport:       item.Transport,
			Security:        item.Security,
			Listen:          "0.0.0.0",
			Port:            item.PreferredPort,
			ConnectPort:     item.PreferredPort,
			KernelInstalled: kInst,
			KernelRunning:   kRun,
			KernelVersion:   kVer,
			CertStatus:      "not_required",
			Action:          "create",
		}
		if hostNorm, okHost := model.IsConnectableHost(node.Host); okHost {
			prevItem.ConnectHost = hostNorm
		}
		if !ok {
			prevItem.Action = "skip"
			prevItem.Reason = "unsupported kernel"
			resp.Items = append(resp.Items, prevItem)
			continue
		}
		if cerr := spec.SupportedCombination(kt, item.Protocol, item.Transport, item.Security, kVer); cerr != nil {
			prevItem.Action = "skip"
			prevItem.Reason = cerr.Error()
			resp.Items = append(resp.Items, prevItem)
			continue
		}
		if item.RequiresCert {
			if cert == nil {
				prevItem.CertStatus = "missing"
				if certInvalidReason != "" && certInvalidReason != "missing_host" {
					prevItem.CertStatus = "invalid"
				}
				if req.SkipTLSWithoutCert {
					prevItem.Action = "skip"
					if certInvalidReason != "" {
						prevItem.Reason = "TLS certificate unusable: " + certInvalidReason
					} else {
						prevItem.Reason = "no valid TLS certificate available"
					}
				} else {
					prevItem.Action = "conflict"
					prevItem.Reason = "valid TLS certificate required"
				}
				resp.Items = append(resp.Items, prevItem)
				continue
			}
			EnrichCertificateStatus(cert, now)
			cid := cert.ID
			prevItem.CertID = &cid
			prevItem.CertStatus = cert.Status
			prevItem.CertName = cert.Name
			prevItem.CertNotAfter = cert.NotAfter
			prevItem.EffectiveSNI = tlsSNI
			if tlsSNI == "" {
				prevItem.Action = "conflict"
				prevItem.Reason = fmt.Sprintf("certificate does not cover host %q", node.Host)
				resp.Valid = false
				resp.Items = append(resp.Items, prevItem)
				continue
			}
		} else if item.Security == "reality" {
			prevItem.EffectiveSNI = sni
		}

		probeInbound := model.Inbound{
			NodeID:     node.ID,
			KernelType: kt,
			Name:       prevItem.Name,
			Protocol:   item.Protocol,
			Listen:     "0.0.0.0",
			Port:       item.PreferredPort,
			ConfigJSON: "{}",
			Enabled:    true,
		}
		if item.Protocol == "hysteria2" && strings.TrimSpace(req.Hy2HopPorts) != "" {
			cfgRaw, _ := json.Marshal(spec.InboundConfig{
				Transport:   item.Transport,
				Security:    item.Security,
				Hy2HopPorts: strings.TrimSpace(req.Hy2HopPorts),
			})
			probeInbound.ConfigJSON = string(cfgRaw)
		}
		nets := adapter.PortNetworks(probeInbound)
		prevItem.Networks = nets
		port, aerr := allocateFreePort(simulated, pfPorts, item.PreferredPort, nets)
		if aerr != nil {
			prevItem.Action = "conflict"
			prevItem.Reason = aerr.Error()
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "port", Code: "port_error", Message: aerr.Error()})
			resp.Items = append(resp.Items, prevItem)
			continue
		}
		if port == 0 {
			prevItem.Action = "skip"
			prevItem.Reason = "no free port available"
			resp.Items = append(resp.Items, prevItem)
			continue
		}
		prevItem.Port = port
		prevItem.ConnectPort = port
		if port != item.PreferredPort {
			prevItem.SuggestedPort = port
			prevItem.Reason = fmt.Sprintf("preferred port %d occupied; adjusted to %d", item.PreferredPort, port)
		}
		probeInbound.Port = port
		simulated = append(simulated, probeInbound)
		reqKernelsMap[kt] = true
		if !kInst {
			missingKernelsMap[kt] = true
		}
		if authMap, aerr := s.store.AuthorizedUsers(node, []model.Inbound{probeInbound}); aerr == nil {
			prevItem.AuthorizedUsers = len(authMap[probeInbound.ID])
			switch {
			case !resp.NodeEnabled:
				prevItem.AccessScope = "disabled_host"
			case node.AccessMode == "managed_relay_only":
				prevItem.AccessScope = "relay_only"
			case prevItem.AuthorizedUsers == 0:
				prevItem.AccessScope = "no_users"
			default:
				prevItem.AccessScope = "direct"
			}
		}
		createCount++
		resp.Items = append(resp.Items, prevItem)
	}

	if _, herr := checkedPortHops(simulated, pfPorts); herr != nil {
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
			Field: "hy2_hop_ports", Code: "port_hop_conflict", Message: herr.Error(),
		})
	}
	if createCount == 0 && len(resp.Errors) == 0 {
		resp.Warnings = append(resp.Warnings, model.InboundPreviewIssue{
			Code:    "all_items_skipped",
			Message: "no deployable items remain in this blueprint",
		})
	}
	for k := range reqKernelsMap {
		resp.RequiredKernels = append(resp.RequiredKernels, k)
	}
	for k := range missingKernelsMap {
		resp.MissingKernels = append(resp.MissingKernels, k)
	}
	sort.Strings(resp.RequiredKernels)
	sort.Strings(resp.MissingKernels)
	resp.Revision = computeBlueprintPreviewRevision(node, existing, pfPorts, cert, bp.ID)

	switch {
	case !resp.Valid:
		resp.RecommendedAction = "fix_errors"
	case createCount == 0:
		resp.RecommendedAction = "save_only"
	case !resp.NodeEnabled:
		resp.RecommendedAction = "enable_host"
	case node.MonitorOnly:
		resp.RecommendedAction = "switch_role"
	case !online:
		resp.RecommendedAction = "queue_offline"
	case len(resp.MissingKernels) > 0:
		resp.RecommendedAction = "install_and_deploy"
	default:
		resp.RecommendedAction = "deploy"
	}
	reply(w, http.StatusOK, resp)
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
	actor, _ := r.Context().Value(adminKey{}).(model.Admin)
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	reqHash := hashBlueprintRequest(id, req)
	if idemKey != "" {
		raw, _, found, ierr := s.store.LookupInboundIdempotency(actor.ID, "blueprint", id, idemKey, reqHash)
		if errors.Is(ierr, db.ErrInboundIdempotencyConflict) {
			failCode(w, http.StatusConflict, "idempotency_conflict", ierr.Error())
			return
		}
		if ierr != nil {
			result(w, nil, ierr)
			return
		}
		if found {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write(raw)
			return
		}
	}
	res, err := s.deployBlueprintToNodeIdempotent(r.Context(), epoch, actor.ID, idemKey, reqHash, id, bp, req)
	if err != nil {
		if errors.Is(err, errBlueprintRestore) {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		if errors.Is(err, errBlueprintPreviewChanged) {
			failCode(w, http.StatusConflict, "preview_changed", err.Error())
			return
		}
		if errors.Is(err, errBlueprintIdemConflict) || errors.Is(err, db.ErrInboundIdempotencyConflict) {
			failCode(w, http.StatusConflict, "idempotency_conflict", err.Error())
			return
		}
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	reply(w, http.StatusCreated, res)
}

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
	actor, _ := r.Context().Value(adminKey{}).(model.Admin)
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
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
			reqHash := hashBlueprintRequest(node.ID, req)
			res, err := s.deployBlueprintToNodeIdempotent(r.Context(), epoch, actor.ID, idemKey, reqHash, node.ID, bp, req)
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
	return s.deployBlueprintToNodeIdempotent(ctx, epoch, 0, "", "", nodeID, bp, req)
}

func (s *Server) deployBlueprintToNodeIdempotent(ctx context.Context, epoch uint64, adminID int64, idemKey, reqHash string, nodeID int64, bp InboundBlueprint, req applyBlueprintRequest) (blueprintNodeResult, error) {
	node, err := s.store.GetNode(nodeID)
	if err != nil {
		return blueprintNodeResult{}, err
	}
	if strings.TrimSpace(req.Hy2HopPorts) != "" {
		if _, _, err := spec.ParsePortHopRanges(req.Hy2HopPorts); err != nil {
			return blueprintNodeResult{}, err
		}
	}
	now := time.Now()
	cert, certInvalidReason, err := s.autoMatchValidCert(node, req.CertID, now)
	if err != nil && !req.SkipTLSWithoutCert {
		return blueprintNodeResult{}, err
	}
	if cert == nil && !req.SkipTLSWithoutCert {
		for _, item := range bp.Items {
			if item.RequiresCert {
				if certInvalidReason != "" && certInvalidReason != "missing_host" {
					return blueprintNodeResult{}, fmt.Errorf("blueprint %q requires a valid TLS certificate for %s (%s)", bp.Name, item.Protocol, certInvalidReason)
				}
				return blueprintNodeResult{}, fmt.Errorf("blueprint %q requires a TLS certificate for %s", bp.Name, item.Protocol)
			}
		}
	}
	sni := strings.TrimSpace(req.RealitySNI)
	if sni != "" {
		snis, serr := model.NormalizeRealitySNIList([]string{sni})
		if serr != nil {
			return blueprintNodeResult{}, serr
		}
		sni = snis[0]
	}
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

	// Re-check idempotency INSIDE the inbound mutex BEFORE port allocation & credential generation (fixes R6 race!).
	if idemKey != "" {
		raw, _, found, ierr := s.store.LookupInboundIdempotency(adminID, "blueprint", nodeID, idemKey, reqHash)
		if errors.Is(ierr, db.ErrInboundIdempotencyConflict) {
			return blueprintNodeResult{}, errBlueprintIdemConflict
		}
		if ierr != nil {
			return blueprintNodeResult{}, ierr
		}
		if found {
			var cached blueprintNodeResult
			if json.Unmarshal(raw, &cached) == nil {
				return cached, nil
			}
		}
	}

	existing, err := s.store.ListInboundsByNode(nodeID)
	if err != nil {
		return blueprintNodeResult{}, err
	}
	reservedPorts, err := s.portForwardPortsByNode(nodeID)
	if err != nil {
		return blueprintNodeResult{}, err
	}
	if req.PreviewRevision != "" {
		curRev := computeBlueprintPreviewRevision(node, existing, reservedPorts, cert, bp.ID)
		if curRev != req.PreviewRevision {
			return blueprintNodeResult{}, errBlueprintPreviewChanged
		}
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
	saveOnly := req.DeployMode == "save_only"
	planned := make([]model.Inbound, 0, len(bp.Items))
	plannedKeys := make([]string, 0, len(bp.Items))
	skippedItems := make([]model.InboundDeploymentItem, 0)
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
			reason := "unsupported kernel"
			res.Skipped = append(res.Skipped, item.Key+": "+reason)
			skippedItems = append(skippedItems, model.InboundDeploymentItem{
				NodeID: nodeID, ItemKey: item.Key, Name: fmt.Sprintf("%s-%s", prefix, item.NameSuffix),
				KernelType: kt, Protocol: item.Protocol, Port: item.PreferredPort, Status: "skipped", Reason: reason,
			})
			continue
		}
		kVer := installedKernelVersion(node, kt)
		if cerr := spec.SupportedCombination(kt, item.Protocol, item.Transport, item.Security, kVer); cerr != nil {
			res.Skipped = append(res.Skipped, item.Key+": "+cerr.Error())
			skippedItems = append(skippedItems, model.InboundDeploymentItem{
				NodeID: nodeID, ItemKey: item.Key, Name: fmt.Sprintf("%s-%s", prefix, item.NameSuffix),
				KernelType: kt, Protocol: item.Protocol, Port: item.PreferredPort, Status: "skipped", Reason: cerr.Error(),
			})
			continue
		}
		if item.RequiresCert && cert == nil {
			reason := "no valid TLS certificate selected"
			if certInvalidReason != "" && certInvalidReason != "missing_host" {
				reason = "TLS certificate unusable: " + certInvalidReason
			}
			res.Skipped = append(res.Skipped, item.Key+": "+reason)
			skippedItems = append(skippedItems, model.InboundDeploymentItem{
				NodeID: nodeID, ItemKey: item.Key, Name: fmt.Sprintf("%s-%s", prefix, item.NameSuffix),
				KernelType: kt, Protocol: item.Protocol, Port: item.PreferredPort, Status: "skipped", Reason: reason,
			})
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
			Enabled:    !saveOnly,
		}
		port, err := allocateFreePort(simulated, reservedPorts, item.PreferredPort, adapter.PortNetworks(probeInbound))
		if err != nil {
			return blueprintNodeResult{}, err
		}
		if port == 0 {
			reason := "no free port"
			res.Skipped = append(res.Skipped, item.Key+": "+reason)
			skippedItems = append(skippedItems, model.InboundDeploymentItem{
				NodeID: nodeID, ItemKey: item.Key, Name: probeInbound.Name,
				KernelType: kt, Protocol: item.Protocol, Port: item.PreferredPort, Status: "skipped", Reason: reason,
			})
			continue
		}
		probeInbound.Port = port
		if err := adapter.NormalizeInbound(&probeInbound); err != nil {
			return blueprintNodeResult{}, err
		}
		simulated = append(simulated, probeInbound)
		planned = append(planned, probeInbound)
		plannedKeys = append(plannedKeys, item.Key)
		hasHy2 = hasHy2 || probeInbound.Protocol == "hysteria2"
	}

	if _, err := checkedPortHops(simulated, reservedPorts); err != nil {
		return blueprintNodeResult{}, err
	}
	createdEntries, err := s.store.CreateInboundsWithPendingPublishState(planned)
	if err != nil {
		return blueprintNodeResult{}, err
	}
	res.Created = createdEntries

	online := s.WS.online(nodeID)
	depStatus := "saved"
	itemInitStatus := "saved"
	if len(createdEntries) == 0 {
		depStatus = "deployed"
	} else if !saveOnly {
		if !online || req.DeployMode == "queue" {
			depStatus = "waiting_host"
			itemInitStatus = "waiting"
		} else {
			depStatus = "syncing"
			itemInitStatus = "syncing"
		}
	}

	depItems := make([]model.InboundDeploymentItem, 0, len(createdEntries)+len(skippedItems))
	certFP := ""
	if cert != nil {
		certFP = CertificateFingerprint(*cert)
	}
	for i, ci := range createdEntries {
		itemKey := ""
		if i < len(plannedKeys) {
			itemKey = plannedKeys[i]
		}
		fp := ""
		if ci.CertID != nil {
			fp = certFP
		}
		depItems = append(depItems, model.InboundDeploymentItem{
			NodeID:          nodeID,
			InboundID:       ci.ID,
			ItemKey:         itemKey,
			Name:            ci.Name,
			KernelType:      ci.KernelType,
			Protocol:        ci.Protocol,
			Port:            ci.Port,
			Status:          itemInitStatus,
			PublishStatus:   model.PublishStatusPending,
			CertFingerprint: fp,
		})
	}
	depItems = append(depItems, skippedItems...)
	dep, depErr := s.store.CreateInboundDeployment(model.InboundDeployment{
		NodeID:      nodeID,
		Kind:        "blueprint",
		BlueprintID: bp.ID,
		Status:      depStatus,
		ExecutionID: crypto.RandomHex(8),
		Items:       depItems,
	})
	if depErr == nil {
		res.DeploymentID = dep.ID
		res.DeploymentStatus = dep.Status
	}

	// Register pending publish states for every created enabled inbound (Batch J gate).
	for i, ci := range createdEntries {
		if !ci.Enabled {
			continue
		}
		fp := ""
		if ci.CertID != nil {
			fp = certFP
		}
		_ = s.store.UpsertInboundPublishState(model.InboundPublishState{
			InboundID:       ci.ID,
			NodeID:          nodeID,
			KernelType:      ci.KernelType,
			PublishStatus:   model.PublishStatusPending,
			DeploymentID:    dep.ID,
			CertFingerprint: fp,
		})
		res.Created[i].PublishStatus = model.PublishStatusPending
		res.Created[i].DeploymentID = dep.ID
	}

	if idemKey != "" {
		_ = s.store.SaveInboundIdempotency(adminID, "blueprint", nodeID, idemKey, reqHash, dep.ID, res)
	}

	// Trigger kernel install or sync when online and not save_only/queue.
	if len(createdEntries) > 0 && !saveOnly && req.DeployMode != "queue" && online {
		needInstall := map[string]bool{}
		syncReady := make([]model.Inbound, 0, len(createdEntries))
		for _, ci := range createdEntries {
			if !isKernelInstalled(node, ci.KernelType) {
				needInstall[ci.KernelType] = true
			} else {
				syncReady = append(syncReady, ci)
			}
		}
		if len(syncReady) > 0 {
			s.syncEntries(syncReady)
		}
		for kt := range needInstall {
			kType := kt
			depID := dep.ID
			s.goBackground(func() { s.installKernelAndDeploy(nodeID, kType, depID) })
		}
		if hasHy2 {
			s.syncNodePortHoppingAsync(nodeID)
		}
	}
	return res, nil
}
