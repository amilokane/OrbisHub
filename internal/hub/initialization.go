package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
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
)

func (s *Server) getNodeInitialization(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	if _, err := s.store.GetNode(id); err != nil {
		result(w, nil, err)
		return
	}
	initObj, err := s.store.GetNodeInitialization(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	reply(w, http.StatusOK, initObj)
}

func (s *Server) actionNodeInitialization(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	action := strings.TrimSpace(chi.URLParam(r, "action"))
	switch action {
	case "start", "retry", "cancel":
	default:
		fail(w, http.StatusBadRequest, "unsupported initialization action")
		return
	}
	var in struct {
		Version int `json:"version"`
	}
	if !optionalBody(w, r, &in) {
		return
	}
	s.gate.Lock()
	if !s.requestEpochCurrent(w, r) {
		s.gate.Unlock()
		return
	}
	updated, err := s.store.TransitionNodeInitialization(id, in.Version, action)
	if err == nil {
		if cancel := s.initCancels[id]; cancel != nil {
			cancel()
		}
	}
	epoch := s.restoreEpoch.Load()
	s.gate.Unlock()

	if errors.Is(err, db.ErrInitVersionConflict) {
		failCode(w, http.StatusConflict, "init_version_conflict", err.Error())
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	actor, _ := r.Context().Value(adminKey{}).(model.Admin)
	s.recordAudit(r, actor.Username, "node.init."+action, fmt.Sprintf("node:%d", id), "ok", updated.Status)

	if action == "start" || action == "retry" {
		if peer := s.WS.currentPeer(id); peer != nil && peer.epoch == epoch {
			sessID := peer.sessionID
			s.goBackground(func() {
				s.runNodeInitialization(id, sessID, updated.EnrollmentID, epoch, true)
			})
		}
	}
	reply(w, http.StatusOK, updated)
}

func (s *Server) triggerPendingNodeWork(nodeID int64, sessionID string, enrollmentID int64, epoch uint64) {
	if s.restoreEpoch.Load() != epoch {
		return
	}
	s.runNodeInitialization(nodeID, sessionID, enrollmentID, epoch, false)
	s.resumeQueuedInboundDeployments(nodeID, epoch)
}

func (s *Server) resumeQueuedInboundDeployments(nodeID int64, epoch uint64) {
	if s.restoreEpoch.Load() != epoch {
		return
	}
	queued, err := s.store.ListQueuedDeploymentsForNode(nodeID)
	if err != nil || len(queued) == 0 {
		return
	}
	node, err := s.store.GetNode(nodeID)
	if err != nil || !node.Enabled || node.PendingAction != "" {
		return
	}
	session := s.WS.currentPeer(nodeID)
	if session == nil || session.epoch != epoch {
		return
	}
	for _, dep := range queued {
		if s.restoreEpoch.Load() != epoch {
			return
		}
		kinds := map[string]bool{}
		for _, it := range dep.Items {
			if it.InboundID > 0 && (it.Status == "waiting" || it.Status == "unverified" || it.Status == "syncing") {
				kinds[it.KernelType] = true
			}
		}
		for kt := range kinds {
			if !isKernelInstalled(node, kt) {
				s.installKernelAndDeploy(epoch, session, dep, kt)
			} else {
				syncCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				_, _ = s.syncPeerKernel(syncCtx, nodeID, kt, session)
				cancel()
			}
		}
	}
}

func (s *Server) deriveInitRequiredKernels(specObj model.NodeInitializationSpec) []string {
	if (specObj.Mode == "clone" || specObj.Mode == "template") && len(specObj.SelectedItems) > 0 && !slices.Contains(specObj.SelectedItems, "inbounds") {
		return nil
	}
	kSet := map[string]bool{}
	for _, k := range specObj.Kernels {
		k = strings.TrimSpace(k)
		if k != "" {
			kSet[k] = true
		}
	}
	switch specObj.Mode {
	case "blueprint":
		if bp, ok := findBlueprint(specObj.BlueprintID); ok {
			for _, it := range bp.Items {
				kSet[it.KernelType] = true
			}
		}
	case "template":
		if ht, err := s.store.GetHostTemplate(specObj.TemplateID); err == nil {
			var ins []model.Inbound
			if json.Unmarshal([]byte(ht.InboundsJSON), &ins) == nil {
				for _, inb := range ins {
					if inb.KernelType != "" {
						kSet[inb.KernelType] = true
					}
				}
			}
		}
	case "clone":
		if ins, err := s.store.ListInboundsByNode(specObj.SourceNodeID); err == nil {
			for _, inb := range ins {
				if inb.KernelType != "" {
					kSet[inb.KernelType] = true
				}
			}
		}
	}
	out := make([]string, 0, len(kSet))
	for k := range kSet {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *Server) runNodeInitialization(nodeID int64, sessionID string, enrollmentID int64, epoch uint64, forceStart bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	release, err := s.initLocks.acquire(ctx, nodeID)
	if err != nil {
		return
	}
	defer release()
	s.gate.Lock()
	if s.restoreEpoch.Load() != epoch || ctx.Err() != nil {
		s.gate.Unlock()
		return
	}
	execID := crypto.RandomHex(8)
	initObj, claimed, err := s.store.ClaimNodeInitialization(nodeID, enrollmentID, sessionID, execID, forceStart)
	if err != nil || !claimed || initObj == nil {
		s.gate.Unlock()
		return
	}
	if s.initCancels == nil {
		s.initCancels = make(map[int64]context.CancelFunc)
	}
	s.initCancels[nodeID] = cancel
	s.gate.Unlock()
	defer func() { s.gate.Lock(); delete(s.initCancels, nodeID); s.gate.Unlock() }()
	prog := initObj.Progress
	if prog.InstalledKernels == nil {
		prog.InstalledKernels = map[string]string{}
	}
	if prog.FailedKernels == nil {
		prog.FailedKernels = map[string]string{}
	}

	commitProg := func(status, failedStage, lastError string) bool {
		s.restoreMu.RLock()
		defer s.restoreMu.RUnlock()
		if s.restoreEpoch.Load() != epoch {
			return false
		}
		ok, uerr := s.store.UpdateNodeInitializationProgress(nodeID, execID, status, failedStage, lastError, prog)
		if uerr != nil {
			log.Printf("update node %d initialization progress: %v", nodeID, uerr)
		}
		return ok
	}

	node, err := s.store.GetNode(nodeID)
	if err != nil || !node.Enabled || node.PendingAction != "" {
		commitProg("failed", "preflight", "host is disabled or stopping")
		return
	}
	if node.MonitorOnly {
		prog.CurrentStage = "completed"
		prog.Notes = append(prog.Notes, "monitor-only host skipped business initialization")
		commitProg("completed", "", "")
		return
	}

	// Stage 1: Install required kernels (skipping already-installed ones; retrying only failed ones).
	reqKernels := s.deriveInitRequiredKernels(initObj.Spec)
	settings, err := s.store.GetAll()
	if err != nil {
		commitProg("failed", "preflight", err.Error())
		return
	}
	for _, kt := range reqKernels {
		if s.restoreEpoch.Load() != epoch || ctx.Err() != nil {
			return
		}
		targetVer := strings.TrimSpace(initObj.Spec.KernelVersions[kt])
		if targetVer == "" {
			targetVer = "latest"
		}
		if existingVer := installedKernelVersion(node, kt); existingVer != "" && (targetVer == "latest" || strings.TrimPrefix(existingVer, "v") == strings.TrimPrefix(targetVer, "v")) {
			prog.InstalledKernels[kt] = existingVer
			delete(prog.FailedKernels, kt)
			continue
		}
		if prevVer, done := prog.InstalledKernels[kt]; done && prevVer != "" {
			continue
		}

		prog.CurrentStage = "install_kernel:" + kt
		if !commitProg("running", "", "") {
			return // cancelled or superseded
		}

		session := s.WS.currentPeer(nodeID)
		if session == nil || session.epoch != epoch {
			commitProg("unverified", "install_kernel", "agent session disconnected before installing "+kt)
			return
		}
		adapter, ok := kernel.Default.Get(kt)
		if !ok {
			prog.FailedKernels[kt] = "unknown kernel type"
			commitProg("failed", "install_kernel", "unknown kernel type: "+kt)
			return
		}
		taskExec := crypto.RandomHex(8)
		var taskRec model.BackgroundTask
		if !s.withInstallPeer(epoch, nodeID, session, func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var createErr error
			taskRec, _, createErr = s.store.CreateTask(model.BackgroundTask{
				Type:          model.TaskTypeKernelInstall,
				Status:        "running",
				Initiator:     "init",
				TargetVersion: strings.TrimPrefix(targetVer, "v"),
				KernelType:    kt,
				PayloadJSON:   "{}",
			}, []model.TaskItem{{
				NodeID:        nodeID,
				NodeName:      node.Name,
				Status:        model.TaskItemRunning,
				Attempt:       1,
				ExecutionID:   taskExec,
				TargetVersion: strings.TrimPrefix(targetVer, "v"),
				StartedAt:     time.Now().Unix(),
			}})
			return createErr
		}) {
			commitProg("unverified", "install_kernel", "could not dispatch kernel installation")
			return
		}
		prog.TaskIDs = append(prog.TaskIDs, taskRec.ID)
		if !commitProg("running", "", "") {
			if len(taskRec.Items) > 0 {
				item := taskRec.Items[0]
				item.Status = model.TaskItemCancelled
				s.commitTaskItem(item, epoch)
			}
			return
		}

		installCtx, installCancel := context.WithTimeout(ctx, 3*time.Minute)
		installPayload := p.InstallKernelPayload{
			KernelType:  kt,
			Version:     targetVer,
			ReleaseRepo: adapter.Capabilities().ReleaseRepo,
			GitHubProxy: settings.GitHubProxy,
		}
		s.WS.merge(&node)
		s.attachHubCachedKernelAsset(installCtx, node, settings, &installPayload)
		env, ierr := s.WS.sendToPeer(installCtx, session, p.InstallKernel, installPayload)
		installCancel()
		var ack p.InstallAckPayload
		failedMsg := ""
		if ierr != nil {
			failedMsg = ierr.Error()
		} else if env.Type != p.CommandAck || json.Unmarshal(env.Payload, &ack) != nil || !ack.OK {
			failedMsg = ack.Error
			if failedMsg == "" {
				failedMsg = "kernel install failed"
			}
		}
		runtime := ack.Runtime
		if !s.withInstallPeer(epoch, nodeID, session, func() error {
			if len(taskRec.Items) > 0 {
				it := taskRec.Items[0]
				if failedMsg != "" {
					it.Status = model.TaskItemFailed
					it.Error = failedMsg
				} else {
					it.Status = model.TaskItemVerified
					it.ActualVersion = ack.Runtime.Version
					it.Detail = "kernel installed by host initialization"
				}
				if ctx.Err() != nil {
					it.Status = model.TaskItemCancelled
					it.Error = ctx.Err().Error()
				}
				applied, err := s.store.UpdateTaskItem(it, it.ExecutionID)
				if err != nil {
					return err
				}
				if !applied {
					return context.Canceled
				}
			}
			if ctx.Err() != nil || failedMsg != "" {
				return nil
			}
			return s.store.UpsertInitializationKernel(nodeID, execID, model.NodeKernel{KernelType: kt, Installed: runtime.Installed, Version: runtime.Version, Running: runtime.Running, ConfigHash: runtime.ConfigHash, Status: runtime.Status})
		}) {
			commitProg("unverified", "install_kernel", "kernel result no longer matches active session")
			return
		}
		if failedMsg != "" || ctx.Err() != nil {
			prog.FailedKernels[kt] = failedMsg
			commitProg("failed", "install_kernel", kt+": "+failedMsg)
			return
		}

		delete(prog.FailedKernels, kt)
		prog.InstalledKernels[kt] = runtime.Version
		if !commitProg("running", "", "") {
			return
		}
	}

	if initObj.Spec.Mode == "kernels" {
		prog.CurrentStage = "completed"
		commitProg("completed", "", "")
		return
	}

	// Stage 2: Apply blueprint / template / clone configuration if not already created.
	if len(prog.CreatedInbounds) == 0 {
		prog.CurrentStage = "apply_config"
		if !commitProg("running", "", "") {
			return
		}
		switch initObj.Spec.Mode {
		case "blueprint":
			bp, ok := findBlueprint(initObj.Spec.BlueprintID)
			if !ok {
				commitProg("failed", "apply_config", "unknown blueprint "+initObj.Spec.BlueprintID)
				return
			}
			var bpReq applyBlueprintRequest
			if len(initObj.Spec.BlueprintOptions) > 0 {
				_ = json.Unmarshal(initObj.Spec.BlueprintOptions, &bpReq)
			}
			bpReq.initExecutionID = execID
			bpReq.BlueprintID = bp.ID
			bpReq.DeployMode = "deploy"
			if bp.RequiresCert && !bpReq.SkipTLSWithoutCert {
				if c, _, cerr := s.autoMatchValidCert(node, bpReq.CertID, time.Now()); cerr != nil || c == nil {
					prog.MissingFields = []string{"tls_certificate"}
					prog.CurrentStage = "waiting_input"
					commitProg("waiting_input", "preflight", "valid TLS certificate required before applying "+bp.Name)
					return
				}
			}
			res, berr := s.deployBlueprintToNode(ctx, epoch, nodeID, bp, bpReq)
			if berr != nil {
				commitProg("failed", "apply_config", berr.Error())
				return
			}
			for _, ci := range res.Created {
				prog.CreatedInbounds = append(prog.CreatedInbounds, ci.ID)
			}
			prog.DeploymentID = res.DeploymentID
			prog.MissingFields = nil
			if !commitProg("verifying", "", "") {
				return
			}

		case "template", "clone":
			missing, depID, createdIDs, appliedRouting, appliedLatency, aerr := s.applySourceConfigToNode(ctx, epoch, execID, node, initObj.Spec)
			if len(missing) > 0 {
				prog.MissingFields = missing
				prog.CurrentStage = "waiting_input"
				commitProg("waiting_input", "preflight", "missing required fields: "+strings.Join(missing, ", "))
				return
			}
			if aerr != nil {
				commitProg("failed", "apply_config", aerr.Error())
				return
			}
			prog.CreatedInbounds = createdIDs
			prog.DeploymentID = depID
			prog.AppliedRouting = appliedRouting
			prog.AppliedLatency = appliedLatency
			prog.MissingFields = nil
			if !commitProg("verifying", "", "") {
				return
			}
		}
	}

	// Stage 3: Verify publish states of created inbounds.
	if len(prog.CreatedInbounds) == 0 {
		prog.CurrentStage = "completed"
		commitProg("completed", "", "")
		return
	}
	prog.CurrentStage = "verify"
	if !commitProg("verifying", "", "") {
		return
	}
	// Trigger explicit sync for each kernel with created inbounds, then wait for publish confirmation.
	createdInbs := make([]model.Inbound, 0, len(prog.CreatedInbounds))
	kinds := map[string]bool{}
	for _, inID := range prog.CreatedInbounds {
		if inb, gerr := s.store.GetInbound(inID); gerr == nil && inb.Enabled {
			createdInbs = append(createdInbs, inb)
			kinds[inb.KernelType] = true
		}
	}
	if len(createdInbs) == 0 {
		prog.CurrentStage = "completed"
		commitProg("completed", "", "")
		return
	}
	session := s.WS.currentPeer(nodeID)
	if session == nil || session.epoch != epoch {
		commitProg("unverified", "verify", "agent disconnected before config verification")
		return
	}
	for _, inbound := range createdInbs {
		if inbound.Protocol != "hysteria2" {
			continue
		}
		ranges, _, err := inboundHopRanges(inbound)
		if err != nil {
			commitProg("failed", "sync", err.Error())
			return
		}
		if len(ranges) == 0 {
			continue
		}
		if current, attempt := s.beginPortHops(nodeID); current == session {
			if err := s.applyPortHops(ctx, nodeID, session, attempt, 0); err != nil {
				commitProg("failed", "sync", err.Error())
				return
			}
		}
		break
	}
	for kt := range kinds {
		syncCtx, syncCancel := context.WithTimeout(ctx, 30*time.Second)
		_, serr := s.syncPeerKernel(syncCtx, nodeID, kt, session)
		syncCancel()
		if serr != nil {
			commitProg("failed", "sync", kt+": "+serr.Error())
			return
		}
	}
	// Wait up to 15s for post-sync heartbeat confirmation to transition publish_status -> published.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if s.restoreEpoch.Load() != epoch {
			return
		}
		states, err := s.store.ListInboundPublishStatesByNode(nodeID)
		if err != nil {
			commitProg("unverified", "verify", err.Error())
			return
		}
		allPublished := true
		var failedErr string
		for _, inb := range createdInbs {
			st, ok := states[inb.ID]
			if !ok {
				allPublished = false
				continue
			}
			if st.PublishStatus == model.PublishStatusFailed {
				failedErr = st.LastError
				if failedErr == "" {
					failedErr = "inbound failed runtime verification"
				}
				break
			}
			if st.PublishStatus != model.PublishStatusPublished {
				allPublished = false
			}
		}
		if failedErr != "" {
			commitProg("failed", "verify", failedErr)
			return
		}
		if allPublished {
			prog.CurrentStage = "completed"
			commitProg("completed", "", "")
			return
		}
		select {
		case <-ctx.Done():
			commitProg("unverified", "verify", "context cancelled while waiting for runtime verification")
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
	commitProg("unverified", "verify", "timed out waiting for heartbeat confirmation of applied config")
}

// regenerateInboundCredentials ensures every inbound instantiated from a
// template or cloned host receives fresh per-instance credentials and clears
// source-specific ShareHost.
func regenerateInboundCredentials(inb *model.Inbound) error {
	inb.ID = 0
	inb.ShareHost = ""
	inb.PublishStatus = ""
	inb.Isolated = false
	inb.DeploymentID = 0

	var cfg spec.InboundConfig
	if strings.TrimSpace(inb.ConfigJSON) != "" {
		_ = json.Unmarshal([]byte(inb.ConfigJSON), &cfg)
	}
	switch inb.Protocol {
	case "vless":
		if strings.EqualFold(cfg.Security, "reality") {
			priv, pub, err := crypto.RealityKeyPair()
			if err != nil {
				return err
			}
			cfg.RealityPrivateKey = priv
			cfg.RealityPublicKey = pub
			cfg.RealityShortIDs = []string{crypto.RandomHex(8)}
			if len(cfg.RealityServerNames) == 0 {
				cfg.RealityServerNames = []string{"www.openssl.org"}
			}
			if cfg.RealityDest == "" {
				cfg.RealityDest = cfg.RealityServerNames[0] + ":443"
			}
		}
	case "shadowsocks":
		if cfg.SSMethod == "" {
			cfg.SSMethod = "2022-blake3-aes-256-gcm"
		}
		keyLen := 32
		if strings.Contains(cfg.SSMethod, "128") {
			keyLen = 16
		}
		psk, err := crypto.SS2022PSK(keyLen)
		if err != nil {
			return err
		}
		cfg.ServerPassword = psk
	case "hysteria2":
		if cfg.Hy2ObfsPass != "" {
			cfg.Hy2ObfsPass = crypto.RandomHex(12)
		}
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	inb.ConfigJSON = string(raw)
	return nil
}

func (s *Server) applySourceConfigToNode(ctx context.Context, epoch uint64, execID string, target model.Node, specObj model.NodeInitializationSpec) (missing []string, depID int64, createdIDs []int64, appliedRouting, appliedLatency bool, err error) {
	selectedAll := len(specObj.SelectedItems) == 0
	want := func(key string) bool {
		return selectedAll || slices.Contains(specObj.SelectedItems, key)
	}
	var srcInbounds []model.Inbound
	var srcRouting *model.NodeRouting
	var srcLatency *model.NodeLatencyTargets

	switch specObj.Mode {
	case "template":
		ht, gerr := s.store.GetHostTemplate(specObj.TemplateID)
		if gerr != nil {
			return nil, 0, nil, false, false, fmt.Errorf("load host template: %w", gerr)
		}
		if strings.TrimSpace(ht.InboundsJSON) != "" {
			if uerr := json.Unmarshal([]byte(ht.InboundsJSON), &srcInbounds); uerr != nil {
				return nil, 0, nil, false, false, fmt.Errorf("parse template inbounds: %w", uerr)
			}
		}
		if strings.TrimSpace(ht.RoutingJSON) != "" && strings.TrimSpace(ht.RoutingJSON) != "null" {
			var rt model.NodeRouting
			if json.Unmarshal([]byte(ht.RoutingJSON), &rt) == nil {
				srcRouting = sanitizeRoutingForTemplate(&rt)
			}
		}
		if strings.TrimSpace(ht.LatencyTargetsJSON) != "" && strings.TrimSpace(ht.LatencyTargetsJSON) != "null" {
			_ = json.Unmarshal([]byte(ht.LatencyTargetsJSON), &srcLatency)
		}
	case "clone":
		src, gerr := s.store.GetNode(specObj.SourceNodeID)
		if gerr != nil {
			return nil, 0, nil, false, false, fmt.Errorf("load source host: %w", gerr)
		}
		if want("inbounds") {
			srcInbounds, err = s.store.ListInboundsByNode(specObj.SourceNodeID)
			if err != nil {
				return nil, 0, nil, false, false, err
			}
		}
		srcRouting = sanitizeRoutingForTemplate(src.Routing)
		srcLatency = src.LatencyTargets
	}

	now := time.Now()
	cert, _, _ := s.autoMatchValidCert(target, nil, now)
	tlsSNI := certSNIForNode(cert, target.Host)

	if want("inbounds") {
		for _, inb := range srcInbounds {
			if inboundNeedsTLS(inb) && (cert == nil || tlsSNI == "") {
				if specObj.ConflictMode != "skip" {
					missing = append(missing, "tls_certificate:"+inb.Name)
				}
			}
		}
		if len(missing) > 0 {
			return missing, 0, nil, false, false, nil
		}
	}

	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	if s.restoreEpoch.Load() != epoch {
		return nil, 0, nil, false, false, errBlueprintRestore
	}

	plan := db.InboundPlan{InitExecutionID: execID, Deployment: model.InboundDeployment{NodeID: target.ID}}
	if want("routing") {
		plan.Routing = srcRouting
	}
	if want("latency_targets") {
		plan.Latency = srcLatency
	}
	appliedRouting, appliedLatency = plan.Routing != nil, plan.Latency != nil
	if !want("inbounds") || len(srcInbounds) == 0 {
		_, _, err = s.store.CommitInboundPlan(ctx, plan)
		return nil, 0, nil, appliedRouting, appliedLatency, err
	}

	existing, err := s.store.ListInboundsByNode(target.ID)
	if err != nil {
		return nil, 0, nil, appliedRouting, appliedLatency, err
	}
	reservedPorts, err := s.portForwardPortsByNode(target.ID)
	if err != nil {
		return nil, 0, nil, appliedRouting, appliedLatency, err
	}
	simulated := slices.Clone(existing)
	planned := make([]model.Inbound, 0, len(srcInbounds))
	skippedItems := make([]model.InboundDeploymentItem, 0)

	for _, rawInb := range srcInbounds {
		adapter, ok := kernel.Default.Get(rawInb.KernelType)
		if !ok {
			skippedItems = append(skippedItems, model.InboundDeploymentItem{
				NodeID: target.ID, Name: rawInb.Name, KernelType: rawInb.KernelType, Protocol: rawInb.Protocol, Port: rawInb.Port,
				Status: "skipped", Reason: "unsupported kernel",
			})
			continue
		}
		cp := rawInb
		cp.NodeID = target.ID
		if err := regenerateInboundCredentials(&cp); err != nil {
			return nil, 0, nil, appliedRouting, appliedLatency, err
		}
		if inboundNeedsTLS(cp) {
			if cert == nil || tlsSNI == "" {
				skippedItems = append(skippedItems, model.InboundDeploymentItem{
					NodeID: target.ID, Name: cp.Name, KernelType: cp.KernelType, Protocol: cp.Protocol, Port: cp.Port,
					Status: "skipped", Reason: "no valid TLS certificate matching target host",
				})
				continue
			}
			cid := cert.ID
			cp.CertID = &cid
			var cfg spec.InboundConfig
			_ = json.Unmarshal([]byte(cp.ConfigJSON), &cfg)
			cfg.SNI = tlsSNI
			if b, merr := json.Marshal(cfg); merr == nil {
				cp.ConfigJSON = string(b)
			}
		} else {
			cp.CertID = nil
		}

		nets := adapter.PortNetworks(cp)
		port, aerr := allocatePort(simulated, reservedPorts, cp.Port, nets, specObj.ConflictMode != "skip" && specObj.ConflictMode != "fail")
		if aerr != nil || port == 0 {
			if specObj.ConflictMode == "skip" {
				skippedItems = append(skippedItems, model.InboundDeploymentItem{
					NodeID: target.ID, Name: cp.Name, KernelType: cp.KernelType, Protocol: cp.Protocol, Port: cp.Port,
					Status: "skipped", Reason: "no free port available",
				})
				continue
			}
			return nil, 0, nil, appliedRouting, appliedLatency, fmt.Errorf("port %d unavailable for %s", cp.Port, cp.Name)
		}
		cp.Port = port
		if nerr := adapter.NormalizeInbound(&cp); nerr != nil {
			return nil, 0, nil, appliedRouting, appliedLatency, nerr
		}
		simulated = append(simulated, cp)
		planned = append(planned, cp)
	}

	if _, herr := checkedPortHops(simulated, reservedPorts); herr != nil {
		return nil, 0, nil, appliedRouting, appliedLatency, herr
	}
	plan.Inbounds = planned
	plan.ItemStatus = "syncing"
	plan.Deployment.Kind = "init"
	plan.Deployment.Status = "syncing"
	plan.Deployment.Items = skippedItems
	if cert != nil {
		plan.CertFingerprint = CertificateFingerprint(*cert)
	}
	created, dep, err := s.store.CommitInboundPlan(ctx, plan)
	if err != nil {
		return nil, 0, nil, false, false, err
	}
	for _, inbound := range created {
		createdIDs = append(createdIDs, inbound.ID)
	}
	return nil, dep.ID, createdIDs, appliedRouting, appliedLatency, nil
}
