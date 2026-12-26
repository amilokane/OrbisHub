package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func computeEnrollmentStep(e *model.AgentEnrollment) string {
	if e == nil {
		return ""
	}
	switch e.Status {
	case "issued":
		return "generated"
	case "copied":
		return "copied"
	case "consumed":
		return "waiting_register"
	case "verified":
		if e.ReadyAt > 0 {
			return "ready"
		}
		if e.AgentVersion != "" {
			return "version_verified"
		}
		return "handshake_received"
	default:
		return e.Status
	}
}

func computeHostLifecycle(node model.Node, latestEnroll *model.AgentEnrollment, initObj *model.NodeInitialization, nodePubStates []model.InboundPublishState) (*model.HostLifecycleSummary, *model.NodeDeploymentSummary) {
	hasConnected := node.Online || node.LastSeenAt != nil || strings.TrimSpace(node.AgentVersion) != ""

	pendingInbounds := 0
	failedInbounds := 0
	for _, st := range nodePubStates {
		switch st.PublishStatus {
		case model.PublishStatusPending, model.PublishStatusSyncing, model.PublishStatusUnverified:
			pendingInbounds++
		case model.PublishStatusFailed:
			failedInbounds++
		}
	}

	var depSum *model.NodeDeploymentSummary
	deployActive := false
	deployState := ""
	if latestEnroll != nil {
		agentReady := latestEnroll.Status == "verified" && latestEnroll.ReadyAt > 0
		updatedAt := latestEnroll.CreatedAt.Unix()
		for _, ts := range []int64{latestEnroll.CopiedAt, latestEnroll.ConsumedAt, latestEnroll.VerifiedAt, latestEnroll.HeartbeatAt, latestEnroll.ReadyAt} {
			if ts > updatedAt {
				updatedAt = ts
			}
		}
		depSum = &model.NodeDeploymentSummary{
			EnrollmentID: latestEnroll.ID,
			Status:       latestEnroll.Status,
			DeployMethod: latestEnroll.DeployMethod,
			AgentReady:   agentReady,
			CurrentStep:  computeEnrollmentStep(latestEnroll),
			ErrorCode:    latestEnroll.ErrorCode,
			UpdatedAt:    updatedAt,
		}
		switch latestEnroll.Status {
		case "issued":
			deployActive = true
			deployState = "waiting_copy"
		case "copied":
			deployActive = true
			deployState = "waiting_register"
		case "consumed":
			deployActive = true
			deployState = "waiting_handshake"
		case "verified":
			if latestEnroll.ReadyAt == 0 {
				deployActive = true
				deployState = "waiting_heartbeat"
			}
		}
	}

	lc := &model.HostLifecycleSummary{
		HasConnected:    hasConnected,
		MonitorOnly:     node.MonitorOnly,
		PendingInbounds: pendingInbounds,
		FailedInbounds:  failedInbounds,
	}
	if deployActive {
		lc.DeployState = deployState
	}
	if initObj != nil {
		lc.InitStatus = initObj.Status
	}

	switch {
	case node.PendingAction == "delete":
		lc.State = "deleting"
	case node.PendingAction == "disable":
		lc.State = "disabling"
	case !node.Enabled:
		lc.State = "disabled"
	case !hasConnected:
		if deployActive {
			lc.State = "deploying"
		} else {
			lc.State = "pending_deploy"
			lc.NeedsDeploy = true
		}
	case !node.Online:
		lc.State = "offline"
	default:
		// Online and enabled.
		if initObj != nil {
			switch initObj.Status {
			case "running", "verifying", "waiting_agent":
				lc.State = "initializing"
				return lc, depSum
			case "waiting_input":
				lc.State = "pending_config"
				return lc, depSum
			case "failed":
				lc.State = "error"
				return lc, depSum
			}
		}
		if node.MonitorOnly {
			lc.State = "running"
			return lc, depSum
		}
		hasKernelErr := false
		hasKernelRunning := false
		for _, k := range node.Kernels {
			if strings.TrimSpace(k.LastError) != "" {
				hasKernelErr = true
			}
			if k.Running {
				hasKernelRunning = true
			}
		}
		switch {
		case failedInbounds > 0 || hasKernelErr:
			lc.State = "error"
		case pendingInbounds > 0:
			lc.State = "pending_config"
		case hasKernelRunning:
			lc.State = "running"
		default:
			lc.State = "connected"
		}
	}
	return lc, depSum
}

func (s *Server) enrichNodes(nodes []model.Node) {
	if len(nodes) == 0 {
		return
	}
	nowUnix := time.Now().Unix()
	maint, _ := s.store.ActiveMaintenanceMap(nowUnix)
	badges, _ := s.store.ListNodeTaskBadges(nowUnix - 86400)
	enrolls, _ := s.store.LatestAgentEnrollmentsMap()
	inits, _ := s.store.ListAllNodeInitializations()
	pubStates, _ := s.store.ListAllInboundPublishStates()

	pubByNode := make(map[int64][]model.InboundPublishState)
	for _, st := range pubStates {
		pubByNode[st.NodeID] = append(pubByNode[st.NodeID], st)
	}

	for i := range nodes {
		n := &nodes[i]
		s.WS.merge(n)
		if !n.AlertMute.Active(nowUnix) {
			n.AlertMute = nil
		}
		if mw, ok := maint[n.ID]; ok {
			cp := mw
			n.Maintenance = &cp
		}
		if b, ok := badges[n.ID]; ok {
			cp := b
			n.ActiveTask = &cp
		}
		var latestEnroll *model.AgentEnrollment
		if e, ok := enrolls[n.ID]; ok {
			cp := e
			latestEnroll = &cp
		}
		var initObj *model.NodeInitialization
		if in, ok := inits[n.ID]; ok {
			cp := in
			initObj = &cp
			n.Initialization = &cp
		}
		lc, depSum := computeHostLifecycle(*n, latestEnroll, initObj, pubByNode[n.ID])
		n.Lifecycle = lc
		n.DeploymentSummary = depSum
	}
}

func (s *Server) enrichNode(n *model.Node) {
	if n == nil {
		return
	}
	nowUnix := time.Now().Unix()
	s.WS.merge(n)
	if !n.AlertMute.Active(nowUnix) {
		n.AlertMute = nil
	}
	if mw, err := s.store.ActiveMaintenanceForNode(n.ID, nowUnix); err == nil && mw != nil {
		n.Maintenance = mw
	}
	if badge, err := s.store.NodeTaskBadge(n.ID, nowUnix-86400); err == nil {
		n.ActiveTask = badge
	}
	latestEnroll, _ := s.store.LatestAgentEnrollment(n.ID)
	initObj, _ := s.store.GetNodeInitialization(n.ID)
	n.Initialization = initObj
	pubMap, _ := s.store.ListInboundPublishStatesByNode(n.ID)
	pubList := make([]model.InboundPublishState, 0, len(pubMap))
	for _, st := range pubMap {
		pubList = append(pubList, st)
	}
	lc, depSum := computeHostLifecycle(*n, latestEnroll, initObj, pubList)
	n.Lifecycle = lc
	n.DeploymentSummary = depSum
}

// POST /api/nodes/{id}/detect-addresses
// Read-only: detects dual-stack public IPs via Agent and merges any direct
// egress profile without mutating node.Host or DDNS settings.
func (s *Server) detectNodeAddresses(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	n, err := s.store.GetNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	online, supported := s.WS.ipDetectSupport(id)
	if !online {
		failCode(w, http.StatusConflict, "node_offline", "node is offline")
		return
	}
	if !supported {
		failCode(w, http.StatusBadRequest, "unsupported_agent", "Agent upgrade required for public address detection")
		return
	}

	cmdCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	ack, err := s.WS.SendCommand(cmdCtx, id, p.DetectPublicIP, p.DetectPublicIPPayload{
		Family:    "dual",
		TimeoutMs: 6000,
	})
	nowUnix := time.Now().Unix()
	out := model.DetectedAddressResult{
		NodeID:      id,
		Source:      "agent_detect",
		DetectedAt:  nowUnix,
		CurrentHost: n.Host,
		DDNSEnabled: n.DDNS != nil && n.DDNS.Enabled,
	}
	if err != nil {
		out.Error = err.Error()
		reply(w, http.StatusOK, out)
		return
	}
	var resp p.DetectPublicIPAckPayload
	if err := json.Unmarshal(ack.Payload, &resp); err != nil {
		out.Error = "invalid address detection response"
		reply(w, http.StatusOK, out)
		return
	}
	if !resp.OK && resp.Error != "" {
		out.Error = resp.Error
	}
	if resp.DetectedAt > 0 {
		out.DetectedAt = resp.DetectedAt
	}
	if ip, perr := netip.ParseAddr(strings.TrimSpace(resp.IPv4)); perr == nil && ip.Is4() {
		out.IPv4 = ip.String()
	}
	if ip, perr := netip.ParseAddr(strings.TrimSpace(resp.IPv6)); perr == nil && ip.Is6() {
		out.IPv6 = ip.String()
	}

	// Reuse existing direct egress geo/ISP metadata if available.
	s.WS.mu.Lock()
	probe, hasProbe := s.WS.getUnlockProbe(id)
	s.WS.mu.Unlock()
	if !hasProbe {
		if dbProbe, derr := s.store.GetNodeUnlockProbe(id); derr == nil {
			probe = dbProbe
			hasProbe = true
		}
	}
	if hasProbe && (probe.Via == "" || probe.Via == "direct") {
		if probe.IPv4 != nil {
			cp := *probe.IPv4
			out.EgressIPv4 = &cp
			if out.IPv4 == "" {
				if ip, perr := netip.ParseAddr(strings.TrimSpace(cp.IP)); perr == nil && ip.Is4() {
					out.IPv4 = ip.String()
				}
			}
		}
		if probe.IPv6 != nil {
			cp := *probe.IPv6
			out.EgressIPv6 = &cp
			if out.IPv6 == "" {
				if ip, perr := netip.ParseAddr(strings.TrimSpace(cp.IP)); perr == nil && ip.Is6() {
					out.IPv6 = ip.String()
				}
			}
		}
	}
	reply(w, http.StatusOK, out)
}
