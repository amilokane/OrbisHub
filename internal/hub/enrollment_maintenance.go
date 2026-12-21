package hub

import (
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
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/version"
)

func (s *Server) enrollmentMaintenanceRoutes(a chi.Router) {
	a.Post("/api/nodes/{id}/enrollments", s.issueNodeEnrollment)
	a.Post("/api/nodes/{id}/enrollments/{eid}/copied", s.markNodeEnrollmentCopied)
	a.Get("/api/nodes/{id}/deployment-status", s.nodeDeploymentStatus)

	a.Get("/api/nodes/{id}/maintenance/preview", s.previewNodeMaintenance)
	a.Get("/api/nodes/{id}/maintenance", s.getNodeMaintenance)
	a.Put("/api/nodes/{id}/maintenance", s.putNodeMaintenance)

	a.Post("/api/nodes/{id}/import-config/preview", s.previewImportNodeConfig)
	a.Post("/api/nodes/{id}/import-config/apply", s.applyImportNodeConfig)
}

func (s *Server) sendIdentityConfirmAsync(q *peer, payload p.IdentityConfirmPayload) {
	if q == nil {
		return
	}
	env, err := p.NewEnvelope(p.IdentityConfirm, "", payload)
	if err != nil {
		return
	}
	s.goBackground(func() {
		select {
		case <-q.done:
			return
		default:
		}
		q.write.Lock()
		defer q.write.Unlock()
		if q.stopOnly.Load() || q.c == nil {
			return
		}
		_ = q.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_ = q.c.WriteJSON(env)
	})
}

// onAgentSessionReady is triggered on the first post-Hello heartbeat of an
// authenticated, non-stopping Agent session. Batch F/I hooks into this.
func (s *Server) onAgentSessionReady(nodeID int64, sessionID string, enrollmentID int64, epoch uint64) {
	s.goBackground(func() {
		if s.restoreEpoch.Load() != epoch {
			return
		}
		s.triggerPendingNodeWork(nodeID, sessionID, enrollmentID, epoch)
	})
}

func normalizeAgentVer(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}

func (s *Server) buildEnrollmentInstallInfo(url string, settings model.SystemSettings, nodeID int64, enroll model.AgentEnrollment) model.InstallInfo {
	code := enroll.EnrollCode
	binURL := url
	if strings.ContainsAny(binURL, "[]") {
		binURL = shellQuote(binURL)
	}
	args := "agent --hub-url " + binURL + " --enroll-code " + code
	compose := fmt.Sprintf(`services:
  agent:
    image: ghcr.io/amilokane/orbishub-agent:latest
    restart: unless-stopped
    network_mode: host
    cap_add:
      - NET_RAW
      - NET_BIND_SERVICE
    environment:
      ORBISHUB_HUB_URL: %q
      ORBISHUB_ENROLL_CODE: %q
      ORBISHUB_NODE_ID: %q
      ORBISHUB_DATA_DIR: /agent-data
      ORBISHUB_HOST_NETWORK: "1"
    volumes:
      - agent-data:/agent-data
volumes:
  agent-data:
`, url, code, strconv.FormatInt(nodeID, 10))
	systemdCmd := "curl -fsSLg " + shellQuote(url+"/install/agent.sh") + " | sudo bash -s -- --hub-url " + shellQuote(url) + " --enroll-code " + shellQuote(code)
	if enroll.EventToken != "" {
		systemdCmd += " --event-token " + shellQuote(enroll.EventToken)
	}
	if enroll.DownloadToken != "" {
		systemdCmd += " --asset-token " + shellQuote(enroll.DownloadToken)
	}
	if enroll.TargetVersion != "" && enroll.TargetVersion != "latest" {
		systemdCmd += " --version " + shellQuote(enroll.TargetVersion)
	}
	if settings.GitHubProxy != "" && model.ValidGitHubProxy(settings.GitHubProxy) {
		systemdCmd += " --github-proxy " + shellQuote(settings.GitHubProxy)
	}
	dockerRunCmd := fmt.Sprintf(
		"docker run -d --name orbishub-agent-node-%d --restart unless-stopped --network host -e ORBISHUB_HOST_NETWORK=1 --cap-add NET_RAW --cap-add NET_BIND_SERVICE -e ORBISHUB_HUB_URL=%s -e ORBISHUB_ENROLL_CODE=%s -e ORBISHUB_NODE_ID=%d -v orbishub-agent-node-%d-data:/agent-data ghcr.io/amilokane/orbishub-agent:latest",
		nodeID, shellQuote(url), shellQuote(code), nodeID, nodeID,
	)
	plainDockerCmd := fmt.Sprintf(
		"curl -fsSLg %s | sudo bash -s -- --plain --hub-url %s --node-id %d --enroll-code %s",
		shellQuote(url+"/install/agent-docker.sh"), shellQuote(url), nodeID, shellQuote(code),
	)
	if enroll.EventToken != "" {
		plainDockerCmd += " --event-token " + shellQuote(enroll.EventToken)
	}
	if enroll.TargetVersion != "" && enroll.TargetVersion != "latest" {
		plainDockerCmd += " --version " + shellQuote(enroll.TargetVersion)
	}
	dockerManagedCmd := fmt.Sprintf(
		"curl -fsSLg %s | sudo bash -s -- --managed --hub-url %s --node-id %d --enroll-code %s",
		shellQuote(url+"/install/agent-docker.sh"), shellQuote(url), nodeID, shellQuote(code),
	)
	if enroll.EventToken != "" {
		dockerManagedCmd += " --event-token " + shellQuote(enroll.EventToken)
	}
	if enroll.DownloadToken != "" {
		dockerManagedCmd += " --asset-token " + shellQuote(enroll.DownloadToken)
	}
	if enroll.TargetVersion != "" && enroll.TargetVersion != "latest" {
		dockerManagedCmd += " --version " + shellQuote(enroll.TargetVersion)
	}
	if settings.GitHubProxy != "" && model.ValidGitHubProxy(settings.GitHubProxy) {
		dockerManagedCmd += " --github-proxy " + shellQuote(settings.GitHubProxy)
	}
	return model.InstallInfo{
		PlainDockerCmd:   plainDockerCmd,
		DockerManagedCmd: dockerManagedCmd,
		HubURL:           url,
		NodeToken:        code,
		BinaryCmd:        "orbishub " + args,
		SystemdCmd:       systemdCmd,
		DockerRunCmd:     dockerRunCmd,
		DockerCompose:    compose,
		TargetVersion:    enroll.TargetVersion,
	}
}

func (s *Server) issueNodeEnrollment(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var in struct {
		DeployMethod  string `json:"deploy_method"`
		TargetVersion string `json:"target_version"`
	}
	if !optionalBody(w, r, &in) {
		return
	}
	switch in.DeployMethod {
	case "", "systemd", "docker", "managed", "compose", "binary", "manual":
	default:
		fail(w, http.StatusBadRequest, "invalid deploy_method")
		return
	}
	if in.DeployMethod == "" {
		in.DeployMethod = "systemd"
	}
	targetVer := strings.TrimSpace(in.TargetVersion)
	if targetVer != "" && targetVer != "latest" {
		if strings.ContainsAny(targetVer, "+ ") || !strictAssetVersionRe.MatchString(targetVer) {
			fail(w, http.StatusBadRequest, "target_version must be a release version such as v1.7.0 or latest")
			return
		}
		if !strings.HasPrefix(targetVer, "v") {
			targetVer = "v" + targetVer
		}
	} else if targetVer == "" {
		// If Hub holds a verified cached orbishub binary matching its own clean
		// release version, pin it so restricted networks can fetch from Hub cache.
		if strictAssetVersionRe.MatchString(version.Version) {
			vTag := "v" + strings.TrimPrefix(version.Version, "v")
			if _, _, ok, _ := s.readVerifiedCachedAsset("orbishub", vTag, "linux", "amd64"); ok {
				targetVer = vTag
			} else if _, _, ok, _ := s.readVerifiedCachedAsset("orbishub", vTag, "linux", "arm64"); ok {
				targetVer = vTag
			}
		}
	}
	// Capture the current live session before issuing a new enrollment so an old
	// online session cannot falsely satisfy the new deployment.
	sessionBefore := ""
	s.WS.mu.Lock()
	if cur := s.WS.peers[id]; cur != nil && !cur.stopping && !cur.stopOnly.Load() {
		sessionBefore = cur.sessionID
	}
	s.WS.mu.Unlock()

	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	pubURL, ok := s.publicURL(w, r, settings)
	if !ok {
		return
	}
	enroll, err := s.store.IssueAgentEnrollmentEx(id, db.IssueEnrollmentOptions{
		DeployMethod:  in.DeployMethod,
		TTL:           10 * time.Minute,
		TargetVersion: targetVer,
		SessionBefore: sessionBefore,
	})
	if err != nil {
		if errors.Is(err, db.ErrNodeNotEnrollable) {
			failCode(w, http.StatusConflict, "node_not_enrollable", "node is disabled or stopping; cannot enroll")
			return
		}
		result(w, nil, err)
		return
	}
	_ = s.store.BindInitializationEnrollment(id, enroll.ID)
	info := s.buildEnrollmentInstallInfo(pubURL, settings, id, enroll)
	enroll.InstallInfo = &info
	reply(w, http.StatusCreated, enroll)
}

func (s *Server) markNodeEnrollmentCopied(w http.ResponseWriter, r *http.Request) {
	nodeID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	eid, err2 := strconv.ParseInt(chi.URLParam(r, "eid"), 10, 64)
	if err != nil || err2 != nil || nodeID <= 0 || eid <= 0 {
		fail(w, http.StatusBadRequest, "invalid id")
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	enroll, err := s.store.MarkEnrollmentCopied(nodeID, eid)
	result(w, enroll, err)
}

// Public endpoint called by new Agents to redeem a one-time enrollment code.
func (s *Server) agentEnroll(w http.ResponseWriter, r *http.Request) {
	epoch := s.restoreEpoch.Load()
	if s.wsLimiter != nil {
		if ok, retry := s.wsLimiter.allow(s.subscriptionClientIP(r), time.Now()); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	var in struct {
		Code           string `json:"code"`
		CandidateToken string `json:"candidate_token"`
		AgentVersion   string `json:"agent_version"`
		OS             string `json:"os"`
		Arch           string `json:"arch"`
		Hostname       string `json:"hostname"`
	}
	if !body(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if epoch != s.restoreEpoch.Load() {
		fail(w, 409, "database restored during request")
		return
	}
	nodeID, enrollID, token, err := s.store.ConsumeAgentEnrollment(in.Code, in.CandidateToken, in.AgentVersion)
	if err != nil {
		switch {
		case errors.Is(err, db.ErrEnrollmentConsumed):
			failCode(w, http.StatusConflict, "enrollment_consumed", "enrollment code already used")
		case errors.Is(err, db.ErrNodeNotEnrollable):
			failCode(w, http.StatusConflict, "node_not_enrollable", "node is disabled or stopping")
		case errors.Is(err, db.ErrEnrollmentInvalid):
			failCode(w, http.StatusUnauthorized, "enrollment_invalid", "invalid or expired enrollment code")
		default:
			fail(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	reply(w, http.StatusOK, map[string]any{
		"node_id":       nodeID,
		"enrollment_id": enrollID,
		"node_token":    token,
	})
}

func (s *Server) nodeDeploymentStatus(w http.ResponseWriter, r *http.Request) {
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
	latest, err := s.store.LatestAgentEnrollment(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	tracked := latest
	var trackedID int64
	superseded := false
	if rawEID := strings.TrimSpace(r.URL.Query().Get("enrollment_id")); rawEID != "" {
		if eid, perr := strconv.ParseInt(rawEID, 10, 64); perr == nil && eid > 0 {
			trackedID = eid
			if byID, gerr := s.store.GetAgentEnrollmentByID(id, eid); gerr == nil && byID != nil {
				tracked = byID
				if latest != nil && latest.ID != byID.ID {
					superseded = true
				}
			}
		}
	}
	if tracked != nil && trackedID == 0 {
		trackedID = tracked.ID
	}

	s.WS.mu.Lock()
	q := s.WS.peers[id]
	var online, hasHello, supportsConfirm bool
	var sessionID, agentVer, osName, archName string
	var connAt, helloAt, hbAt, hbCount, peerActiveEnrollID int64
	if q != nil && !q.stopping && !q.stopOnly.Load() {
		online = true
		hasHello = q.hello
		supportsConfirm = q.supportsIdentityConfirm
		sessionID = q.sessionID
		agentVer = q.agentVersion
		osName = q.os
		archName = q.arch
		peerActiveEnrollID = q.activeEnrollmentID
		if !q.connectedAt.IsZero() {
			connAt = q.connectedAt.Unix()
		}
		if !q.helloAt.IsZero() {
			helloAt = q.helloAt.Unix()
		}
		if !q.lastHeartbeatAt.IsZero() {
			hbAt = q.lastHeartbeatAt.Unix()
		}
		hbCount = q.heartbeatCount
	}
	s.WS.mu.Unlock()
	if agentVer == "" {
		agentVer = n.AgentVersion
	}
	if osName == "" {
		osName = n.OS
	}
	if archName == "" {
		archName = n.Arch
	}

	now := time.Now().Unix()
	method := "systemd"
	if tracked != nil && tracked.DeployMethod != "" {
		method = tracked.DeployMethod
	}
	var waitSec int64
	if tracked != nil && tracked.Status != "verified" && tracked.Status != "revoked" && tracked.Status != "expired" {
		base := tracked.CreatedAt.Unix()
		if tracked.CopiedAt > 0 {
			base = tracked.CopiedAt
		}
		waitSec = max(0, now-base)
	}

	// Determine enrollment confirmation & agent readiness without letting an old
	// session falsely confirm a newly issued enrollment.
	enrollmentConfirmed := false
	sessionMatchesTracked := false
	if tracked == nil {
		enrollmentConfirmed = online && hasHello
		sessionMatchesTracked = online && hasHello
	} else {
		newSessionOK := tracked.SessionBefore == "" || (tracked.SessionID != "" && tracked.SessionID != tracked.SessionBefore)
		enrollmentConfirmed = tracked.Status == "verified" && tracked.ConsumedAt > 0 && newSessionOK
		if enrollmentConfirmed && online && hasHello {
			sessionMatchesTracked = (tracked.SessionID != "" && sessionID == tracked.SessionID) ||
				(peerActiveEnrollID == tracked.ID) ||
				(tracked.SessionBefore == "" || sessionID != tracked.SessionBefore)
		}
	}
	versionOK := true
	if tracked != nil && tracked.TargetVersion != "" && tracked.TargetVersion != "latest" {
		versionOK = normalizeAgentVer(agentVer) == normalizeAgentVer(tracked.TargetVersion)
	}
	heartbeatAfterHello := hbCount > 0 && hbAt >= helloAt && helloAt > 0
	if tracked != nil && tracked.HeartbeatAt > 0 && enrollmentConfirmed {
		heartbeatAfterHello = heartbeatAfterHello || (online && hasHello && sessionMatchesTracked)
	}
	agentReady := online && hasHello && sessionMatchesTracked && enrollmentConfirmed && heartbeatAfterHello && versionOK
	// Keep backwards-compatible ready_for_kernels: for legacy agents without
	// identity_confirm support, Hello confirmation suffices; for v1.7+ agents,
	// require full post-Hello heartbeat readiness.
	readyForKernels := agentReady || (!supportsConfirm && online && hasHello && sessionMatchesTracked && enrollmentConfirmed && versionOK)
	verified := readyForKernels

	steps := []model.DeploymentStep{
		{Key: "generated", Status: "pending"},
		{Key: "copied", Status: "pending"},
		{Key: "waiting_register", Status: "pending"},
		{Key: "handshake_received", Status: "pending"},
		{Key: "version_verified", Status: "pending"},
		{Key: "ready", Status: "pending"},
	}
	currentStep := "generated"
	errCode := ""
	if tracked != nil {
		errCode = tracked.ErrorCode
		steps[0] = model.DeploymentStep{Key: "generated", Status: "done", At: tracked.CreatedAt.Unix()}
		if tracked.CopiedAt > 0 || tracked.Status == "copied" || tracked.Status == "consumed" || tracked.Status == "verified" {
			steps[1] = model.DeploymentStep{Key: "copied", Status: "done", At: tracked.CopiedAt}
			currentStep = "waiting_register"
		} else {
			steps[1].Status = "active"
			currentStep = "copied"
		}
		if tracked.Status == "expired" || tracked.Status == "revoked" {
			steps[2] = model.DeploymentStep{Key: "waiting_register", Status: "error", Detail: tracked.Status}
			currentStep = "waiting_register"
			if errCode == "" {
				errCode = "enrollment_" + tracked.Status
			}
		} else if tracked.ConsumedAt > 0 || tracked.Status == "consumed" || tracked.Status == "verified" {
			steps[2] = model.DeploymentStep{Key: "waiting_register", Status: "done", At: tracked.ConsumedAt}
			currentStep = "handshake_received"
		} else if steps[1].Status == "done" {
			steps[2].Status = "active"
		}
	} else if enrollmentConfirmed {
		steps[0].Status = "done"
		steps[1].Status = "done"
		steps[2].Status = "done"
	}
	if enrollmentConfirmed && sessionMatchesTracked {
		steps[3] = model.DeploymentStep{Key: "handshake_received", Status: "done", At: helloAt, Detail: sessionID}
		if agentVer != "" && versionOK {
			steps[4] = model.DeploymentStep{Key: "version_verified", Status: "done", At: helloAt, Detail: agentVer}
			if agentReady || readyForKernels {
				steps[5] = model.DeploymentStep{Key: "ready", Status: "done", At: max(helloAt, hbAt)}
				currentStep = "ready"
			} else {
				steps[5] = model.DeploymentStep{Key: "ready", Status: "active", Detail: "waiting_heartbeat"}
				currentStep = "waiting_heartbeat"
			}
		} else if agentVer != "" && !versionOK {
			steps[4] = model.DeploymentStep{Key: "version_verified", Status: "error", Detail: fmt.Sprintf("expected %s, got %s", tracked.TargetVersion, agentVer)}
			currentStep = "version_verified"
			if errCode == "" {
				errCode = "version_mismatch"
			}
		} else {
			steps[4].Status = "active"
			currentStep = "version_verified"
		}
	} else if tracked != nil && tracked.Status == "consumed" {
		steps[3].Status = "active"
		currentStep = "handshake_received"
	}

	var installEvents []model.InstallEvent
	if tracked != nil {
		installEvents, _ = s.store.ListInstallEvents(tracked.ID)
	}
	initObj, _ := s.store.GetNodeInitialization(id)

	var actions []string
	if superseded || (tracked != nil && (tracked.Status == "expired" || tracked.Status == "revoked")) {
		actions = append(actions, "reissue")
	}
	if initObj != nil && (initObj.Status == "failed" || initObj.Status == "unverified" || initObj.Status == "waiting_input") {
		actions = append(actions, "retry_init")
	}
	if agentReady && !n.MonitorOnly {
		actions = append(actions, "open_kernels")
	}

	slow := !verified && waitSec >= 60
	var tips []string
	if slow || errCode != "" {
		switch method {
		case "docker":
			tips = []string{
				fmt.Sprintf("docker ps -a --filter name=orbishub-agent-node-%d", id),
				fmt.Sprintf("docker logs --tail 80 orbishub-agent-node-%d", id),
				"Verify Hub public URL reachability and TLS certificate from the host.",
			}
		case "managed", "compose":
			tips = []string{
				fmt.Sprintf("docker compose --project-name orbishub-agent-node-%d logs --tail 80 agent", id),
				"systemctl status orbishub-host --no-pager",
				"Verify Hub public URL reachability, host socket group permissions, and TLS certificate.",
			}
		case "binary", "manual":
			tips = []string{
				"Check the foreground stdout/stderr logs of the orbishub agent process.",
				"Verify Hub public URL, node token / enrollment code, and outbound HTTPS/WSS connectivity.",
			}
		default:
			tips = []string{
				"systemctl status orbishub-agent --no-pager",
				"journalctl -u orbishub-agent -n 80 --no-pager",
				"Verify Hub public URL reachability, firewall rules, and system clock.",
			}
		}
	}
	_ = version.Version
	reply(w, http.StatusOK, model.DeploymentStatus{
		NodeID:              id,
		Online:              online,
		SessionID:           sessionID,
		ConnectedAt:         connAt,
		HelloAt:             helloAt,
		LastHeartbeatAt:     hbAt,
		HeartbeatCount:      hbCount,
		AgentVersion:        agentVer,
		OS:                  osName,
		Arch:                archName,
		ReadyForKernels:     readyForKernels,
		EnrollmentConfirmed: enrollmentConfirmed && sessionMatchesTracked,
		AgentReady:          agentReady,
		CurrentStep:         currentStep,
		ErrorCode:           errCode,
		TrackedEnrollmentID: trackedID,
		Superseded:          superseded,
		WaitSeconds:         waitSec,
		SlowWarning:         slow,
		DeployMethod:        method,
		Troubleshooting:     tips,
		LatestEnrollment:    tracked,
		Steps:               steps,
		InstallEvents:       installEvents,
		Initialization:      initObj,
		Actions:             actions,
	})
}

// --- Maintenance Mode (3E) ---

func (s *Server) computeNodeMaintenanceImpact(n model.Node, now int64) (model.MaintenanceImpactPreview, error) {
	ins, err := s.store.ListInboundsByNode(n.ID)
	if err != nil {
		return model.MaintenanceImpactPreview{}, err
	}
	users, err := s.store.ListUsers()
	if err != nil {
		return model.MaintenanceImpactPreview{}, err
	}
	groupSet := make(map[string]bool)
	userIDSet := make(map[int64]bool)
	for _, u := range users {
		if model.UserEffectiveStatus(u, u.Memberships, now) != model.MembershipStatusActive {
			continue
		}
		for _, in := range ins {
			if !in.Enabled {
				continue
			}
			matched := model.MatchingSourcesForInbound(u, u.Memberships, n, in, now)
			if len(matched) == 0 {
				continue
			}
			userIDSet[u.ID] = true
			for _, src := range matched {
				if src.Kind == "group" && src.GroupName != "" {
					groupSet[src.GroupName] = true
				}
			}
		}
	}
	groups := make([]string, 0, len(groupSet))
	for name := range groupSet {
		groups = append(groups, name)
	}
	sort.Strings(groups)
	userIDs := make([]int64, 0, len(userIDSet))
	for uid := range userIDSet {
		userIDs = append(userIDs, uid)
	}
	slices.Sort(userIDs)
	return model.MaintenanceImpactPreview{
		NodeID:            n.ID,
		NodeName:          n.Name,
		AffectedGroups:    groups,
		AffectedUserIDs:   userIDs,
		AffectedUserCount: len(userIDs),
	}, nil
}

func (s *Server) previewNodeMaintenance(w http.ResponseWriter, r *http.Request) {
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
	impact, err := s.computeNodeMaintenanceImpact(n, time.Now().Unix())
	result(w, impact, err)
}

func (s *Server) getNodeMaintenance(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	if _, err := s.store.GetNode(id); err != nil {
		result(w, nil, err)
		return
	}
	active, err := s.store.ActiveMaintenanceForNode(id, time.Now().Unix())
	if err != nil {
		result(w, nil, err)
		return
	}
	history, err := s.store.ListMaintenanceWindows(id, 20)
	if err != nil {
		result(w, nil, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{
		"active":  active,
		"history": history,
	})
}

func (s *Server) putNodeMaintenance(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var in struct {
		Action         string `json:"action"` // "" | "start" | "end"
		Reason         string `json:"reason"`
		StartsAt       int64  `json:"starts_at"`
		EndsAt         int64  `json:"ends_at"`
		PauseAlerts    *bool  `json:"pause_alerts"`
		PauseProbes    bool   `json:"pause_probes"`
		ExcludeFromSub bool   `json:"exclude_from_sub"`
	}
	if !body(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	n, err := s.store.GetNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	if in.Action == "end" {
		_, err := s.store.EndNodeMaintenance(id)
		if err != nil {
			result(w, nil, err)
			return
		}
		reply(w, http.StatusOK, map[string]any{"status": "ended", "node_id": id})
		return
	}
	if in.EndsAt > 0 && in.StartsAt > 0 && in.EndsAt <= in.StartsAt {
		fail(w, http.StatusBadRequest, "ends_at must be after starts_at")
		return
	}
	pauseAlerts := true
	if in.PauseAlerts != nil {
		pauseAlerts = *in.PauseAlerts
	}
	impact, err := s.computeNodeMaintenanceImpact(n, time.Now().Unix())
	if err != nil {
		result(w, nil, err)
		return
	}
	actor := ""
	if adm, ok := r.Context().Value(adminKey{}).(model.Admin); ok {
		actor = adm.Username
	}
	mw, err := s.store.UpsertNodeMaintenance(model.MaintenanceWindow{
		NodeID:            id,
		Reason:            in.Reason,
		StartsAt:          in.StartsAt,
		EndsAt:            in.EndsAt,
		PauseAlerts:       pauseAlerts,
		PauseProbes:       in.PauseProbes,
		ExcludeFromSub:    in.ExcludeFromSub,
		AffectedGroups:    impact.AffectedGroups,
		AffectedUserCount: impact.AffectedUserCount,
		CreatedBy:         actor,
	})
	if err != nil {
		result(w, nil, err)
		return
	}
	if mw.Status == "active" && mw.PauseAlerts {
		s.clearOfflineAlert(id)
	}
	reply(w, http.StatusOK, mw)
}

// --- Config Import (3E: sing-box / Xray JSON preview & atomic apply) ---

func parseImportedServerConfig(kernelType, rawJSON string, existing []model.Inbound) (model.ConfigImportPreview, error) {
	kernelType = strings.ToLower(strings.TrimSpace(kernelType))
	if kernelType != "singbox" && kernelType != "xray" {
		return model.ConfigImportPreview{}, errors.New("kernel_type must be singbox or xray")
	}
	adapter, ok := kernel.Default.Get(kernelType)
	if !ok {
		return model.ConfigImportPreview{}, errors.New("unsupported kernel")
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rawJSON), &doc); err != nil {
		return model.ConfigImportPreview{}, errors.New("invalid JSON configuration")
	}
	var rawInbounds []map[string]any
	if err := json.Unmarshal(doc["inbounds"], &rawInbounds); err != nil || len(rawInbounds) == 0 {
		return model.ConfigImportPreview{}, errors.New("configuration contains no inbounds array")
	}
	existingPorts := make(map[int]string, len(existing))
	for _, ex := range existing {
		existingPorts[ex.Port] = ex.Name
	}

	preview := model.ConfigImportPreview{
		KernelType: kernelType,
		Supported:  []model.ImportedInboundCandidate{},
		Conflicts:  []model.ImportedInboundCandidate{},
		Ignored:    []string{},
		TotalFound: len(rawInbounds),
	}
	seenPorts := make(map[int]bool)

	for idx, entry := range rawInbounds {
		proto := ""
		if kernelType == "singbox" {
			proto, _ = entry["type"].(string)
		} else {
			proto, _ = entry["protocol"].(string)
		}
		proto = strings.ToLower(strings.TrimSpace(proto))
		tag, _ := entry["tag"].(string)
		if tag == "" {
			tag = fmt.Sprintf("imported-%s-%d", proto, idx+1)
		}
		switch proto {
		case "vless", "vmess", "trojan", "shadowsocks", "hysteria2", "tuic", "anytls":
		default:
			preview.Ignored = append(preview.Ignored, fmt.Sprintf("%s (%s)", tag, proto))
			continue
		}
		listen := "0.0.0.0"
		if s, ok := entry["listen"].(string); ok && s != "" {
			listen = s
		}
		port := 0
		if f, ok := entry["listen_port"].(float64); ok {
			port = int(f)
		} else if f, ok := entry["port"].(float64); ok {
			port = int(f)
		}
		if port < 1 || port > 65535 {
			preview.Ignored = append(preview.Ignored, fmt.Sprintf("%s (invalid port %d)", tag, port))
			continue
		}

		// Build a normalized InboundConfig JSON from common fields.
		cfg := map[string]any{}
		if kernelType == "singbox" {
			if tr, ok := entry["transport"].(map[string]any); ok {
				if ttype, _ := tr["type"].(string); ttype != "" {
					cfg["transport"] = ttype
				}
				if p, _ := tr["path"].(string); p != "" {
					cfg["ws_path"] = p
				}
				if sn, _ := tr["service_name"].(string); sn != "" {
					cfg["grpc_service_name"] = sn
				}
			}
			if tlsObj, ok := entry["tls"].(map[string]any); ok {
				if enabled, _ := tlsObj["enabled"].(bool); enabled {
					cfg["security"] = "tls"
					if sn, _ := tlsObj["server_name"].(string); sn != "" {
						cfg["sni"] = sn
					}
					if realObj, ok := tlsObj["reality"].(map[string]any); ok {
						if re, _ := realObj["enabled"].(bool); re {
							cfg["security"] = "reality"
							if pk, _ := realObj["private_key"].(string); pk != "" {
								cfg["reality_private_key"] = pk
							}
						}
					}
				}
			}
			if m, _ := entry["method"].(string); m != "" {
				cfg["ss_method"] = m
			}
		} else {
			if ss, ok := entry["streamSettings"].(map[string]any); ok {
				if netw, _ := ss["network"].(string); netw != "" {
					cfg["transport"] = netw
				}
				if sec, _ := ss["security"].(string); sec != "" && sec != "none" {
					cfg["security"] = sec
				}
			}
		}
		cfgRaw, _ := json.Marshal(cfg)
		candidate := model.ImportedInboundCandidate{
			Name:       tag,
			KernelType: kernelType,
			Protocol:   proto,
			Listen:     listen,
			Port:       port,
			ConfigJSON: string(cfgRaw),
		}
		probeIn := model.Inbound{
			KernelType: kernelType,
			Protocol:   proto,
			Listen:     listen,
			Port:       port,
			ConfigJSON: string(cfgRaw),
		}
		if err := adapter.NormalizeInbound(&probeIn); err != nil {
			preview.Ignored = append(preview.Ignored, fmt.Sprintf("%s (%v)", tag, err))
			continue
		}
		candidate.ConfigJSON = probeIn.ConfigJSON
		if existingName, clash := existingPorts[port]; clash {
			candidate.Conflict = fmt.Sprintf("port %d already used by %s", port, existingName)
			preview.Conflicts = append(preview.Conflicts, candidate)
			continue
		}
		if seenPorts[port] {
			candidate.Conflict = fmt.Sprintf("duplicate port %d in imported file", port)
			preview.Conflicts = append(preview.Conflicts, candidate)
			continue
		}
		seenPorts[port] = true
		preview.Supported = append(preview.Supported, candidate)
	}
	return preview, nil
}

func (s *Server) previewImportNodeConfig(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var in struct {
		KernelType string `json:"kernel_type"`
		Content    string `json:"content"`
	}
	if !body(w, r, &in) {
		return
	}
	if _, err := s.store.GetNode(id); err != nil {
		result(w, nil, err)
		return
	}
	existing, err := s.store.ListInboundsByNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	preview, err := parseImportedServerConfig(in.KernelType, in.Content, existing)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	reply(w, http.StatusOK, preview)
}

func (s *Server) applyImportNodeConfig(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var in struct {
		KernelType string `json:"kernel_type"`
		Content    string `json:"content"`
	}
	if !body(w, r, &in) {
		return
	}
	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	if _, err := s.store.GetNode(id); err != nil {
		result(w, nil, err)
		return
	}
	existing, err := s.store.ListInboundsByNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	preview, err := parseImportedServerConfig(in.KernelType, in.Content, existing)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(preview.Supported) == 0 {
		fail(w, http.StatusBadRequest, "no importable inbounds without conflicts")
		return
	}
	planned := make([]model.Inbound, 0, len(preview.Supported))
	for _, cand := range preview.Supported {
		planned = append(planned, model.Inbound{
			NodeID:     id,
			KernelType: cand.KernelType,
			Name:       cand.Name,
			Protocol:   cand.Protocol,
			Listen:     cand.Listen,
			Port:       cand.Port,
			ConfigJSON: cand.ConfigJSON,
			Enabled:    true,
		})
	}
	created, err := s.store.CreateInboundsWithPendingPublishState(planned)
	if err != nil {
		result(w, nil, err)
		return
	}
	s.syncEntries(created)
	reply(w, http.StatusCreated, map[string]any{
		"imported":  created,
		"conflicts": preview.Conflicts,
		"ignored":   preview.Ignored,
	})
}
