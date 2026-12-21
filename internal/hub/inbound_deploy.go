package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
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
)

type inboundSaveRequest struct {
	model.Inbound
	DeployMode      string `json:"deploy_mode,omitempty"` // "" | save_only | deploy | install_and_deploy | queue
	PreviewRevision string `json:"preview_revision,omitempty"`
}

type renderedRuntimePlan struct {
	inboundIDs []int64
	grants     map[int64]map[int64]string
}

type pendingKernelRuntime struct {
	expectedHash string
	inboundIDs   []int64
	grants       map[int64]map[int64]string
	acked        bool
}

func cloneGrantMap(src map[int64]map[int64]string) map[int64]map[int64]string {
	if len(src) == 0 {
		return map[int64]map[int64]string{}
	}
	out := make(map[int64]map[int64]string, len(src))
	for inID, um := range src {
		cp := make(map[int64]string, len(um))
		for uid, fp := range um {
			cp[uid] = fp
		}
		out[inID] = cp
	}
	return out
}

// credentialFingerprint returns a non-reversible SHA-256 fingerprint of the
// credential material exported for (inbound, user) so runtime_auth_snapshots
// can verify that a user's current credential is active in the running kernel
// without storing any plaintext secrets.
func credentialFingerprint(in model.Inbound, u model.User) string {
	var cfg spec.InboundConfig
	_ = json.Unmarshal([]byte(in.ConfigJSON), &cfg)
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%s|%s|%s|%s", in.Protocol, cfg.SSMethod, u.UUID, u.Password, cfg.ServerPassword)
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func installedKernelVersion(n model.Node, kind string) string {
	for _, k := range n.Kernels {
		if k.KernelType == kind && k.Installed {
			return k.Version
		}
	}
	return ""
}

func isKernelInstalled(n model.Node, kind string) bool {
	for _, k := range n.Kernels {
		if k.KernelType == kind && k.Installed {
			return true
		}
	}
	return false
}

func effectiveTLSServerName(cfg spec.InboundConfig, in model.Inbound, node model.Node) string {
	if sni := strings.TrimSpace(cfg.SNI); sni != "" {
		return sni
	}
	if sh := strings.TrimSpace(in.ShareHost); sh != "" {
		return sh
	}
	return strings.TrimSpace(node.Host)
}

func (s *Server) filterInboundsByRuntimeAuth(u model.User, ins []model.Inbound) ([]model.Inbound, error) {
	if len(ins) == 0 {
		return ins, nil
	}
	snaps, err := s.store.ListRuntimeAuthSnapshots()
	if err != nil {
		return nil, err
	}
	out := make([]model.Inbound, 0, len(ins))
	for _, in := range ins {
		snap, hasSnap := snaps[db.NodeKernelRef{NodeID: in.NodeID, KernelType: in.KernelType}]
		if !hasSnap {
			if in.PublishStatus != "" {
				continue
			}
			out = append(out, in)
			continue
		}
		if !slices.Contains(snap.InboundIDs, in.ID) {
			continue
		}
		if u.ID > 0 {
			grants := snap.Grants[in.ID]
			if grants[u.ID] != credentialFingerprint(in, u) {
				continue
			}
		}
		out = append(out, in)
	}
	return out, nil
}

func (s *Server) markPlanInboundsSyncing(nodeID int64, kernelType string, inboundIDs []int64, expectedHash string) {
	nowUnix := time.Now().Unix()
	for _, inID := range inboundIDs {
		_, _ = s.store.DB.Exec(`UPDATE inbound_publish_states
			SET publish_status=CASE WHEN publish_status IN ('pending','unverified','syncing') THEN 'syncing' ELSE publish_status END,
			    expected_hash=?, updated_at=?
			WHERE inbound_id=? AND node_id=? AND kernel_type=? AND isolated=0`,
			expectedHash, nowUnix, inID, nodeID, kernelType)
		_, _ = s.store.DB.Exec(`UPDATE inbound_deployment_items
			SET status=CASE WHEN status IN ('saved','waiting','syncing','unverified') THEN 'syncing' ELSE status END,
			    expected_hash=?, updated_at=?
			WHERE inbound_id=? AND status IN ('saved','waiting','syncing','unverified')`,
			expectedHash, nowUnix, inID)
	}
}

func (s *Server) markPlanInboundsVerifying(nodeID int64, kernelType string, inboundIDs []int64, expectedHash string) {
	nowUnix := time.Now().Unix()
	for _, inID := range inboundIDs {
		_, _ = s.store.DB.Exec(`UPDATE inbound_deployment_items
			SET status=CASE WHEN status IN ('saved','waiting','syncing','unverified') THEN 'verifying' ELSE status END,
			    expected_hash=?, updated_at=?
			WHERE inbound_id=? AND status IN ('saved','waiting','syncing','unverified')`,
			expectedHash, nowUnix, inID)
	}
}

func (s *Server) installKernelAndDeploy(nodeID int64, kernelType string, depID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	session := s.WS.currentPeer(nodeID)
	if session == nil {
		if depID > 0 {
			_ = s.store.UpdateInboundDeploymentStatus(depID, "waiting_host", "node offline", 0)
		}
		return
	}
	adapter, ok := kernel.Default.Get(kernelType)
	if !ok {
		return
	}
	cfg, err := s.store.GetAll()
	if err != nil {
		return
	}
	if depID > 0 {
		_ = s.store.UpdateInboundDeploymentStatus(depID, "installing_kernel", "", 0)
	}
	payload := p.InstallKernelPayload{
		KernelType:  kernelType,
		Version:     "latest",
		ReleaseRepo: adapter.Capabilities().ReleaseRepo,
		GitHubProxy: cfg.GitHubProxy,
	}
	if nodeObj, nerr := s.store.GetNode(nodeID); nerr == nil {
		s.WS.merge(&nodeObj)
		s.attachHubCachedKernelAsset(nodeObj, cfg, &payload)
	}
	env, err := s.WS.sendToPeer(ctx, session, p.InstallKernel, payload)
	if err != nil {
		if depID > 0 {
			_ = s.store.UpdateInboundDeploymentStatus(depID, "failed", "kernel install failed: "+err.Error(), 0)
		}
		return
	}
	var ack p.InstallAckPayload
	if env.Type != p.CommandAck || json.Unmarshal(env.Payload, &ack) != nil || !ack.OK {
		errMsg := "kernel install failed"
		if ack.Error != "" {
			errMsg = ack.Error
		}
		if depID > 0 {
			_ = s.store.UpdateInboundDeploymentStatus(depID, "failed", errMsg, 0)
		}
		return
	}
	k := ack.Runtime
	_ = s.store.UpsertKernel(nodeID, model.NodeKernel{
		KernelType: kernelType, Installed: k.Installed, Version: k.Version,
		Running: k.Running, ConfigHash: k.ConfigHash, Status: k.Status, LastError: ack.Error,
	})
	if depID > 0 {
		_ = s.store.UpdateInboundDeploymentStatus(depID, "syncing", "", 0)
	}
	_, _ = s.syncPeerKernel(ctx, nodeID, kernelType, session)
}

func (s *Server) previewSingleInbound(w http.ResponseWriter, r *http.Request) {
	nodeID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || nodeID <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var req inboundSaveRequest
	req.Inbound = model.Inbound{Enabled: true, Listen: "0.0.0.0", ConfigJSON: "{}"}
	if !body(w, r, &req) {
		return
	}
	node, err := s.store.GetNode(nodeID)
	if err != nil {
		result(w, nil, err)
		return
	}
	existing, err := s.store.ListInboundsByNode(nodeID)
	if err != nil {
		result(w, nil, err)
		return
	}
	in := req.Inbound
	in.NodeID = nodeID
	if in.Listen == "" {
		in.Listen = "0.0.0.0"
	}
	online := s.WS.online(nodeID)
	resp := model.InboundPreviewResponse{
		Valid:       true,
		NodeID:      node.ID,
		NodeName:    node.Name,
		NodeOnline:  online,
		NodeEnabled: node.Enabled && node.PendingAction == "",
		MonitorOnly: node.MonitorOnly,
		Items:       []model.InboundPreviewItem{},
		Warnings:    []model.InboundPreviewIssue{},
		Errors:      []model.InboundPreviewIssue{},
	}

	adapter, found := kernel.Default.Get(in.KernelType)
	if !found {
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "kernel_type", Code: "unknown_kernel", Message: "unknown kernel type"})
		reply(w, 200, resp)
		return
	}

	// Check ShareHost normalization (R11).
	if strings.TrimSpace(in.ShareHost) != "" {
		norm, serr := model.NormalizeConnectHost(in.ShareHost)
		if serr != nil {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "share_host", Code: "invalid_share_host", Message: serr.Error()})
		} else {
			in.ShareHost = norm
		}
	}

	// Parse & check matrix + installed kernel version (R9).
	var parsed spec.InboundConfig
	if perr := json.Unmarshal([]byte(in.ConfigJSON), &parsed); perr != nil {
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "config_json", Code: "invalid_json", Message: perr.Error()})
	} else {
		kVer := installedKernelVersion(node, in.KernelType)
		if cerr := spec.SupportedCombination(in.KernelType, in.Protocol, parsed.Transport, parsed.Security, kVer); cerr != nil {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "security", Code: "unsupported_combination", Message: cerr.Error()})
		}
	}
	if nerr := adapter.NormalizeInbound(&in); nerr != nil {
		resp.Valid = false
		field := "config_json"
		msg := nerr.Error()
		switch {
		case strings.Contains(msg, "share_host"):
			field = "share_host"
		case strings.Contains(msg, "reality_server_names"):
			field = "reality_server_names"
		case strings.Contains(msg, "cert_id"):
			field = "cert_id"
		case strings.Contains(msg, "port") || strings.Contains(msg, "listen"):
			field = "port"
		}
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: field, Code: "invalid_config", Message: msg})
	} else {
		parsed, _ = (spec.Base{Kind: in.KernelType}).Parse(in)
	}

	if in.Protocol == "shadowsocks" && !spec.IndividualSS(parsed.SSMethod) {
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "ss_method", Code: "unsupported_ss_method", Message: "managed Shadowsocks requires a multi-user SS2022 AES method"})
	}

	// Check port conflicts across all kernels, port_forward relays, and Hy2 hop ranges.
	pfPorts, _ := s.portForwardPortsByNode(nodeID)
	wantNets := adapter.PortNetworks(in)
	conflictOwner := ""
	if pfPorts[in.Port] {
		conflictOwner = "port_forward relay"
	}
	if conflictOwner == "" {
		for _, other := range existing {
			if !other.Enabled || other.ID == in.ID || other.Port != in.Port || !overlap(other.Listen, in.Listen) {
				continue
			}
			oa, ok := kernel.Default.Get(other.KernelType)
			if !ok {
				continue
			}
			for _, netProto := range oa.PortNetworks(other) {
				if slices.Contains(wantNets, netProto) {
					conflictOwner = fmt.Sprintf("%s (%s/%s)", other.Name, other.Protocol, strings.ToUpper(netProto))
					break
				}
			}
			if conflictOwner != "" {
				break
			}
		}
	}
	var suggestedPort int
	if conflictOwner != "" {
		suggestedPort = suggestFreeNodePort(existing, pfPorts, in.ID, in.Listen, wantNets, in.Port)
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
			Field:         "port",
			Code:          "port_conflict",
			Message:       fmt.Sprintf("port %d conflicts with %s", in.Port, conflictOwner),
			ConflictOwner: conflictOwner,
			SuggestedPort: suggestedPort,
		})
	}
	if in.Enabled {
		proposed := slices.DeleteFunc(slices.Clone(existing), func(x model.Inbound) bool { return x.ID == in.ID })
		if _, herr := checkedPortHops(append(proposed, in), pfPorts); herr != nil {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "hy2_hop_ports", Code: "port_hop_conflict", Message: herr.Error()})
		}
	}

	// Certificate check (R10).
	certStatus := "not_required"
	certName := ""
	var certNotAfter int64
	if parsed.Security == "tls" || in.Protocol == "hysteria2" || in.Protocol == "tuic" || in.Protocol == "anytls" {
		if in.CertID == nil {
			certStatus = "missing"
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "cert_id", Code: "cert_missing", Message: "TLS certificate is required"})
		} else if c, cerr := s.store.GetCertificate(*in.CertID); cerr != nil {
			certStatus = "missing"
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "cert_id", Code: "cert_not_found", Message: "selected certificate not found"})
		} else {
			EnrichCertificateStatus(&c, time.Now())
			certStatus = c.Status
			certName = c.Name
			certNotAfter = c.NotAfter
			targetSNI := effectiveTLSServerName(parsed, in, node)
			if verr := ValidateCertificateMaterial(c, targetSNI, time.Now()); verr != nil {
				resp.Valid = false
				resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "cert_id", Code: "cert_invalid", Message: verr.Error()})
			} else if c.Status == "expiring" {
				resp.Warnings = append(resp.Warnings, model.InboundPreviewIssue{Field: "cert_id", Code: "cert_expiring", Message: "certificate is expiring within 14 days"})
			}
		}
	}

	// Final connect host & port check (R1 / R11).
	connectHost := in.ShareHost
	if connectHost == "" {
		connectHost = node.Host
	}
	connectPort := in.SharePort
	if connectPort == 0 {
		connectPort = in.Port
	}
	if norm, ok := model.IsConnectableHost(connectHost); ok {
		connectHost = norm
	} else {
		resp.Warnings = append(resp.Warnings, model.InboundPreviewIssue{
			Field:   "share_host",
			Code:    "missing_connect_host",
			Message: "host address is blank or invalid; fill host address or share_host to export client links",
		})
	}

	// Kernel status & authorized scope.
	var kernelInstalled, kernelRunning bool
	var kernelVer string
	for _, k := range node.Kernels {
		if k.KernelType == in.KernelType {
			kernelInstalled = k.Installed
			kernelRunning = k.Running
			kernelVer = k.Version
			break
		}
	}
	resp.RequiredKernels = []string{in.KernelType}
	if !kernelInstalled {
		resp.MissingKernels = []string{in.KernelType}
	}
	var authUserCount int
	accessScope := "direct"
	if authMap, aerr := s.store.AuthorizedUsers(node, []model.Inbound{in}); aerr == nil {
		authUserCount = len(authMap[in.ID])
		switch {
		case !resp.NodeEnabled:
			accessScope = "disabled_host"
		case node.AccessMode == "managed_relay_only":
			accessScope = "relay_only"
		case authUserCount == 0 && in.Protocol == "shadowsocks":
			accessScope = "no_users"
			resp.Warnings = append(resp.Warnings, model.InboundPreviewIssue{
				Code:    "ss2022_no_users",
				Message: "Shadowsocks 2022 requires at least one authorized user before sharing",
			})
		case authUserCount == 0:
			accessScope = "no_users"
		default:
			accessScope = "direct"
		}
	}

	// Recommended primary action.
	switch {
	case !resp.Valid:
		resp.RecommendedAction = "fix_errors"
	case !resp.NodeEnabled:
		resp.RecommendedAction = "enable_host"
	case node.MonitorOnly:
		resp.RecommendedAction = "switch_role"
	case !online:
		resp.RecommendedAction = "queue_offline"
	case !kernelInstalled:
		resp.RecommendedAction = "install_and_deploy"
	default:
		resp.RecommendedAction = "deploy"
	}

	revH := sha256.New()
	_, _ = fmt.Fprintf(revH, "inbprev:%d:%s:%d:%d:%t:%s", nodeID, node.Host, len(existing), in.Port, kernelInstalled, certStatus)
	resp.Revision = hex.EncodeToString(revH.Sum(nil))[:16]
	effSNI := effectiveTLSServerName(parsed, in, node)
	if parsed.Security == "reality" && len(parsed.RealityServerNames) > 0 {
		effSNI = parsed.RealityServerNames[0]
	}
	resp.Items = append(resp.Items, model.InboundPreviewItem{
		Name:            in.Name,
		NodeID:          node.ID,
		NodeName:        node.Name,
		KernelType:      in.KernelType,
		Protocol:        in.Protocol,
		Transport:       parsed.Transport,
		Security:        parsed.Security,
		Listen:          in.Listen,
		Port:            in.Port,
		SuggestedPort:   suggestedPort,
		Networks:        wantNets,
		ConnectHost:     connectHost,
		ConnectPort:     connectPort,
		Action:          resp.RecommendedAction,
		CertStatus:      certStatus,
		CertID:          in.CertID,
		CertName:        certName,
		CertNotAfter:    certNotAfter,
		KernelInstalled: kernelInstalled,
		KernelRunning:   kernelRunning,
		KernelVersion:   kernelVer,
		AuthorizedUsers: authUserCount,
		AccessScope:     accessScope,
		EffectiveSNI:    effSNI,
	})
	reply(w, 200, resp)
}

func suggestFreeNodePort(existing []model.Inbound, pfPorts map[int]bool, excludeID int64, listen string, nets []string, preferred int) int {
	candidates := []int{preferred, 443, 8443, 20443, 2083, 2087, 2096, 10443, 30443}
	isFree := func(port int) bool {
		if port < 1 || port > 65535 || pfPorts[port] {
			return false
		}
		for _, other := range existing {
			if !other.Enabled || other.ID == excludeID || other.Port != port || !overlap(other.Listen, listen) {
				continue
			}
			oa, ok := kernel.Default.Get(other.KernelType)
			if !ok {
				continue
			}
			for _, np := range oa.PortNetworks(other) {
				if slices.Contains(nets, np) {
					return false
				}
			}
		}
		return true
	}
	for _, c := range candidates {
		if isFree(c) {
			return c
		}
	}
	for port := 20444; port < 25000; port++ {
		if isFree(port) {
			return port
		}
	}
	return preferred + 1
}

func (s *Server) getInboundDeployment(w http.ResponseWriter, r *http.Request) {
	nodeID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	depID, err2 := strconv.ParseInt(chi.URLParam(r, "deployment_id"), 10, 64)
	if err != nil || err2 != nil || nodeID <= 0 || depID <= 0 {
		fail(w, http.StatusBadRequest, "invalid id")
		return
	}
	dep, err := s.store.GetInboundDeployment(nodeID, depID)
	result(w, dep, err)
}

func (s *Server) retryInboundDeployment(w http.ResponseWriter, r *http.Request) {
	nodeID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	depID, err2 := strconv.ParseInt(chi.URLParam(r, "deployment_id"), 10, 64)
	if err != nil || err2 != nil || nodeID <= 0 || depID <= 0 {
		fail(w, http.StatusBadRequest, "invalid id")
		return
	}
	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	node, err := s.store.GetNode(nodeID)
	if err != nil {
		result(w, nil, err)
		return
	}
	newExec := crypto.RandomHex(8)
	dep, retryItems, err := s.store.ResetDeploymentItemsForRetry(nodeID, depID, newExec)
	if err != nil {
		result(w, nil, err)
		return
	}
	if len(retryItems) == 0 {
		reply(w, 200, dep)
		return
	}
	// Re-validate certs on retry items and kick sync (or install missing kernel).
	kinds := map[string]bool{}
	for _, it := range retryItems {
		if it.InboundID <= 0 {
			continue
		}
		inb, gerr := s.store.GetInbound(it.InboundID)
		if gerr != nil {
			continue
		}
		if inb.CertID != nil {
			cert, cerr := s.store.GetCertificate(*inb.CertID)
			var parsed spec.InboundConfig
			_ = json.Unmarshal([]byte(inb.ConfigJSON), &parsed)
			if cerr != nil || ValidateCertificateMaterial(cert, effectiveTLSServerName(parsed, inb, node), time.Now()) != nil {
				msg := "certificate is missing, expired, or does not cover host"
				_ = s.store.UpdateInboundDeploymentItemState(depID, it.InboundID, "failed", model.PublishStatusFailed, "", msg)
				continue
			}
		}
		kinds[inb.KernelType] = true
	}
	online := s.WS.online(nodeID)
	for kType := range kinds {
		if !online {
			_ = s.store.UpdateInboundDeploymentStatus(depID, "waiting_host", "waiting for host to come online", 0)
			continue
		}
		if !isKernelInstalled(node, kType) {
			kt := kType
			s.goBackground(func() { s.installKernelAndDeploy(nodeID, kt, depID) })
		} else {
			kt := kType
			s.goBackground(func() { s.backgroundSync(nodeID, kt) })
		}
	}
	updated, err := s.store.GetInboundDeployment(nodeID, depID)
	result(w, updated, err)
}
