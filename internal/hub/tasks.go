package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/updater"
	"golang.org/x/sync/errgroup"
)

func (s *Server) taskRoutes(a chi.Router) {
	a.Get("/api/tasks", s.listTasks)
	a.Post("/api/tasks", s.createTask)
	a.Get("/api/tasks/{id}", s.getTask)
	a.Post("/api/tasks/{id}/retry", s.retryTask)
	a.Post("/api/tasks/{id}/cancel", s.cancelTask)
	a.Get("/api/auto-update", s.getAutoUpdatePolicy)
	a.Put("/api/auto-update", s.putAutoUpdatePolicy)
}

type createTaskRequest struct {
	Type           string  `json:"type"`
	NodeIDs        []int64 `json:"node_ids"`
	TargetVersion  string  `json:"target_version"`
	Version        string  `json:"version"`
	KernelType     string  `json:"kernel_type"`
	SHA256         string  `json:"sha256"`
	Force          bool    `json:"force"`
	IdempotencyKey string  `json:"idempotency_key"`
	Payload        any     `json:"payload,omitempty"`
}

func taskRequestHash(req createTaskRequest, nodeIDs []int64, target string) string {
	norm := struct {
		Type       string  `json:"type"`
		NodeIDs    []int64 `json:"node_ids"`
		Target     string  `json:"target"`
		KernelType string  `json:"kernel_type"`
		Force      bool    `json:"force"`
		SHA256     string  `json:"sha256"`
		Payload    any     `json:"payload"`
	}{
		Type:       req.Type,
		NodeIDs:    nodeIDs,
		Target:     target,
		KernelType: req.KernelType,
		Force:      req.Force,
		SHA256:     req.SHA256, Payload: req.Payload,
	}
	b, _ := json.Marshal(norm)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	tasks, err := s.store.ListTasks(limit)
	result(w, tasks, err)
}

func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid id")
		return
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	task, err := s.store.GetTask(id, offset, limit)
	result(w, task, err)
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	var in createTaskRequest
	if !body(w, r, &in) {
		return
	}
	in.Type = strings.TrimSpace(in.Type)
	switch in.Type {
	case model.TaskTypeAgentUpgrade, model.TaskTypeKernelInstall, model.TaskTypeKernelUpgrade,
		model.TaskTypeKernelSync, model.TaskTypeKernelRestart, model.TaskTypeConfigRestore,
		model.TaskTypeBlueprint:
	default:
		fail(w, 400, "unsupported task type")
		return
	}
	target := strings.TrimSpace(in.TargetVersion)
	if target == "" {
		target = strings.TrimSpace(in.Version)
	}
	if in.Type == model.TaskTypeAgentUpgrade {
		settings, err := s.store.GetAll()
		if err != nil {
			result(w, nil, err)
			return
		}
		if target == "" || strings.EqualFold(target, "latest") {
			resolved, err := resolveAgentRelease(r.Context(), target, settings.GitHubProxy, updater.FetchLatestRelease)
			if err != nil {
				fail(w, http.StatusBadGateway, "resolve latest Agent release: "+err.Error())
				return
			}
			target = resolved
		}
		if !agentReleaseTag.MatchString(target) {
			fail(w, 400, "expected an Agent release version")
			return
		}
	}
	if in.Type == model.TaskTypeKernelInstall || in.Type == model.TaskTypeKernelUpgrade || in.Type == model.TaskTypeKernelRestart {
		in.KernelType = strings.TrimSpace(in.KernelType)
		if in.KernelType == "" {
			fail(w, 400, "kernel_type is required")
			return
		}
		if _, found := kernel.Default.Get(in.KernelType); !found {
			fail(w, 400, "unknown kernel_type")
			return
		}
		if in.SHA256 != "" && !model.ValidSHA256(in.SHA256) {
			fail(w, 400, "SHA256 must contain 64 hexadecimal digits")
			return
		}
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	nodes, err := s.selectFleetNodes(in.NodeIDs)
	if err != nil {
		result(w, nil, err)
		return
	}
	if len(nodes) == 0 {
		fail(w, 400, "no target hosts selected")
		return
	}
	nodeIDs := make([]int64, 0, len(nodes))
	items := make([]model.TaskItem, 0, len(nodes))
	for _, n := range nodes {
		nodeIDs = append(nodeIDs, n.ID)
		fromVer := n.AgentVersion
		if in.KernelType != "" {
			for _, k := range n.Kernels {
				if k.KernelType == in.KernelType {
					fromVer = k.Version
					break
				}
			}
		}
		items = append(items, model.TaskItem{
			NodeID:        n.ID,
			NodeName:      n.Name,
			Status:        model.TaskItemQueued,
			Attempt:       1,
			ExecutionID:   crypto.RandomHex(8),
			FromVersion:   fromVer,
			TargetVersion: strings.TrimPrefix(target, "v"),
		})
	}
	slices.Sort(nodeIDs)

	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idemKey == "" {
		idemKey = strings.TrimSpace(in.IdempotencyKey)
	}
	payloadBytes, _ := json.Marshal(in)
	adminName := ""
	if adm, ok := r.Context().Value(adminKey{}).(model.Admin); ok {
		adminName = adm.Username
	}
	task := model.BackgroundTask{
		Type:           in.Type,
		Status:         "queued",
		Initiator:      adminName,
		IdempotencyKey: idemKey,
		RequestHash:    taskRequestHash(in, nodeIDs, target),
		TargetVersion:  strings.TrimPrefix(target, "v"),
		KernelType:     in.KernelType,
		PayloadJSON:    string(payloadBytes),
	}
	created, deduped, err := s.store.CreateTask(task, items)
	if errors.Is(err, db.ErrTaskIdempotencyConflict) {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	if !deduped {
		s.recordAudit(r, adminName, "task.create", fmt.Sprintf("task:%d:%s", created.ID, created.Type), "ok", fmt.Sprintf("%d hosts", created.TotalItems))
		epoch := s.restoreEpoch.Load()
		s.goBackground(func() {
			s.runTaskItems(created, epoch, 4)
		})
	}
	reply(w, http.StatusAccepted, created)
}

func (s *Server) retryTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid id")
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	task, err := s.store.GetTask(id, 0, 500)
	if err != nil {
		result(w, nil, err)
		return
	}
	retried, err := s.store.RetryFailedTaskItems(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	if len(retried) > 0 {
		epoch := s.restoreEpoch.Load()
		s.goBackground(func() {
			s.runTaskItems(task, epoch, 4)
		})
	}
	updated, err := s.store.GetTask(id, 0, 500)
	if err != nil {
		result(w, nil, err)
		return
	}
	reply(w, http.StatusAccepted, updated)
}

func (s *Server) cancelTask(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid id")
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	cancelled, err := s.store.CancelQueuedTaskItems(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	task, err := s.store.GetTask(id, 0, 500)
	if err != nil {
		result(w, nil, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{
		"cancelled": cancelled,
		"task":      task,
	})
}

func (s *Server) resumeQueuedTasks(ids []int64, epoch uint64) {
	for _, id := range ids {
		task, err := s.store.GetTask(id, 0, 1)
		if err != nil {
			log.Printf("resume task %d: %v", id, err)
			continue
		}
		s.runTaskItems(task, epoch, 4)
	}
}

func (s *Server) commitTaskItem(it model.TaskItem, epoch uint64) bool {
	s.restoreMu.RLock()
	defer s.restoreMu.RUnlock()
	if epoch != s.restoreEpoch.Load() {
		return false
	}
	applied, err := s.store.UpdateTaskItem(it, it.ExecutionID)
	if err != nil {
		log.Printf("update task item %d: %v", it.ID, err)
	}
	if applied && it.Status == model.TaskItemWaitingReconnect {
		s.pendingUpgrades.invalidate(it.NodeID)
	}
	return applied
}

func (s *Server) runTaskItems(task model.BackgroundTask, epoch uint64, concurrency int) {
	var req createTaskRequest
	_ = json.Unmarshal([]byte(task.PayloadJSON), &req)
	settings, _ := s.store.GetAll()
	var afterID int64
	var wg errgroup.Group
	wg.SetLimit(max(1, concurrency))
	for s.restoreEpoch.Load() == epoch {
		items, err := s.store.QueuedTaskItems(task.ID, afterID)
		if err != nil {
			log.Printf("load task %d queue: %v", task.ID, err)
			break
		}
		if len(items) == 0 {
			break
		}
		for _, it := range items {
			afterID = it.ID
			wg.Go(func() error {
				unlock := s.syncLocks.lock(it.NodeID)
				defer unlock()
				it.Status = model.TaskItemRunning
				it.StartedAt = time.Now().Unix()
				if s.commitTaskItem(it, epoch) {
					s.executeSingleTaskItem(task, req, settings, it, epoch)
				}
				return nil
			})
		}
	}
	_ = wg.Wait()
}

func (s *Server) executeSingleTaskItem(task model.BackgroundTask, req createTaskRequest, settings model.SystemSettings, it model.TaskItem, epoch uint64) {
	session := s.WS.currentPeer(it.NodeID)
	ctx := context.WithValue(context.Background(), restoreEpochKey{}, epoch)

	switch task.Type {
	case model.TaskTypeAgentUpgrade:
		online, sup := s.WS.agentUpgradeCapabilities(it.NodeID)
		if !online || session == nil || session.epoch != epoch {
			it.Status = model.TaskItemSkipped
			it.Detail = "host is offline"
			s.commitTaskItem(it, epoch)
			return
		}
		if !sup {
			it.Status = model.TaskItemSkipped
			it.Detail = "agent does not support remote self-upgrade (use container image update)"
			s.commitTaskItem(it, epoch)
			return
		}
		compareTarget := strings.TrimPrefix(task.TargetVersion, "v")
		if !req.Force && it.FromVersion != "" && updater.CompareVersions(it.FromVersion, compareTarget) >= 0 {
			it.Status = model.TaskItemSkipped
			it.ActualVersion = it.FromVersion
			it.Detail = "already up to date"
			s.commitTaskItem(it, epoch)
			return
		}
		it.SessionIDBefore = session.sessionID
		cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		ack, err := s.WS.sendToPeer(cmdCtx, session, p.UpgradeAgent, p.UpgradeAgentPayload{
			Version:     task.TargetVersion,
			GitHubProxy: settings.GitHubProxy,
		})
		if err != nil {
			it.Status = model.TaskItemFailed
			it.Error = err.Error()
			s.commitTaskItem(it, epoch)
			return
		}
		var ackPayload p.CommandAckPayload
		if ack.Type != p.CommandAck || json.Unmarshal(ack.Payload, &ackPayload) != nil || !ackPayload.OK {
			it.Status = model.TaskItemFailed
			it.Error = ackPayload.Error
			if it.Error == "" {
				it.Error = "invalid agent upgrade response"
			}
			s.commitTaskItem(it, epoch)
			return
		}
		it.Status = model.TaskItemWaitingReconnect
		it.Detail = "restarting; waiting for new session & target version verification"
		s.commitTaskItem(it, epoch)

	case model.TaskTypeKernelInstall, model.TaskTypeKernelUpgrade:
		if session == nil || session.epoch != epoch {
			it.Status = model.TaskItemSkipped
			it.Detail = "host is offline"
			s.commitTaskItem(it, epoch)
			return
		}
		a, found := kernel.Default.Get(task.KernelType)
		if !found {
			it.Status = model.TaskItemFailed
			it.Error = "unknown kernel_type"
			s.commitTaskItem(it, epoch)
			return
		}
		cmdCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		installPayload := p.InstallKernelPayload{
			KernelType:  task.KernelType,
			Version:     strings.TrimSpace(task.TargetVersion),
			SHA256:      strings.TrimSpace(req.SHA256),
			ReleaseRepo: a.Capabilities().ReleaseRepo,
			GitHubProxy: settings.GitHubProxy,
		}
		if nodeObj, nerr := s.store.GetNode(it.NodeID); nerr == nil {
			s.WS.merge(&nodeObj)
			s.attachHubCachedKernelAsset(cmdCtx, nodeObj, settings, &installPayload)
		}
		env, err := s.WS.sendToPeer(cmdCtx, session, p.InstallKernel, installPayload)
		if err != nil {
			it.Status = model.TaskItemFailed
			it.Error = err.Error()
			s.commitTaskItem(it, epoch)
			return
		}
		var ack p.InstallAckPayload
		if env.Type != p.CommandAck || json.Unmarshal(env.Payload, &ack) != nil || !ack.OK {
			it.Status = model.TaskItemFailed
			it.Error = ack.Error
			if it.Error == "" {
				it.Error = "kernel install failed"
			}
			s.commitTaskItem(it, epoch)
			return
		}
		it.Status = model.TaskItemVerified
		it.ActualVersion = ack.Runtime.Version
		it.Detail = "kernel installed"
		s.commitTaskItem(it, epoch)

	case model.TaskTypeKernelSync, model.TaskTypeConfigRestore:
		if session == nil || session.epoch != epoch {
			it.Status = model.TaskItemSkipped
			it.Detail = "host is offline"
			s.commitTaskItem(it, epoch)
			return
		}
		kinds := []string{task.KernelType}
		if task.KernelType == "" {
			kinds = []string{"singbox"}
			if task.Type == model.TaskTypeConfigRestore {
				ins, err := s.store.ListInboundsByNode(it.NodeID)
				if err != nil {
					it.Status = model.TaskItemFailed
					it.Error = err.Error()
					s.commitTaskItem(it, epoch)
					return
				}
				kinds = nil
				for _, in := range ins {
					if !slices.Contains(kinds, in.KernelType) {
						kinds = append(kinds, in.KernelType)
					}
				}
				if len(kinds) == 0 {
					it.Status = model.TaskItemSkipped
					it.Detail = "no managed inbounds"
					s.commitTaskItem(it, epoch)
					return
				}
			}
		}
		inputs := &nodeRenderInputs{}
		for _, kind := range kinds {
			cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			_, err := s.syncKernelLocked(cmdCtx, it.NodeID, kind, session, false, inputs)
			cancel()
			if err != nil {
				it.Status = model.TaskItemFailed
				it.Error = err.Error()
				s.commitTaskItem(it, epoch)
				return
			}
		}
		it.Status = model.TaskItemVerified
		it.Detail = "config synced"
		s.commitTaskItem(it, epoch)

	case model.TaskTypeKernelRestart:
		if session == nil || session.epoch != epoch {
			it.Status = model.TaskItemSkipped
			it.Detail = "host is offline"
			s.commitTaskItem(it, epoch)
			return
		}
		cmdCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		env, err := s.WS.sendToPeer(cmdCtx, session, p.RestartKernel, p.RestartKernelPayload{KernelType: task.KernelType})
		if err != nil {
			it.Status = model.TaskItemFailed
			it.Error = err.Error()
			s.commitTaskItem(it, epoch)
			return
		}
		var ack p.CommandAckPayload
		if env.Type != p.CommandAck || json.Unmarshal(env.Payload, &ack) != nil || !ack.OK {
			it.Status = model.TaskItemFailed
			it.Error = ack.Error
			if it.Error == "" {
				it.Error = "restart failed"
			}
			s.commitTaskItem(it, epoch)
			return
		}
		it.Status = model.TaskItemVerified
		it.Detail = "kernel restarted"
		s.commitTaskItem(it, epoch)

	case model.TaskTypeBlueprint:
		rawPayload, _ := json.Marshal(req.Payload)
		var bpReq applyBlueprintRequest
		_ = json.Unmarshal(rawPayload, &bpReq)
		if bpReq.BlueprintID == "" {
			it.Status = model.TaskItemFailed
			it.Error = "blueprint_id is required in task payload"
			s.commitTaskItem(it, epoch)
			return
		}
		bp, ok := findBlueprint(bpReq.BlueprintID)
		if !ok {
			it.Status = model.TaskItemFailed
			it.Error = "unknown blueprint_id: " + bpReq.BlueprintID
			s.commitTaskItem(it, epoch)
			return
		}
		res, err := s.deployBlueprintToNode(ctx, epoch, it.NodeID, bp, bpReq)
		if err != nil {
			it.Status = model.TaskItemFailed
			it.Error = err.Error()
			s.commitTaskItem(it, epoch)
			return
		}
		it.Status = model.TaskItemVerified
		it.Detail = fmt.Sprintf("created %d inbound(s), deployment #%d (%s)", len(res.Created), res.DeploymentID, res.DeploymentStatus)
		s.commitTaskItem(it, epoch)

	default:
		it.Status = model.TaskItemFailed
		it.Error = "no executor for task type"
		s.commitTaskItem(it, epoch)
	}
}

type pendingUpgradeIndex struct {
	mu    sync.Mutex
	epoch uint64
	nodes map[int64][]model.TaskItem
}

func (index *pendingUpgradeIndex) invalidate(nodeID int64) {
	index.mu.Lock()
	defer index.mu.Unlock()
	if nodeID == 0 {
		index.nodes = nil
	} else {
		delete(index.nodes, nodeID)
	}
}

// reconcileUpgradeTasks verifies an in-flight agent_upgrade task item when a new
// session connects with Hello or sends a subsequent Heartbeat.
// Stale sessions (session_id == session_id_before) cannot mark an upgrade verified!
func (s *Server) reconcileUpgradeTasks(nodeID int64, sessionID, agentVersion string, isHeartbeat bool) {
	if sessionID == "" {
		return
	}
	index := &s.pendingUpgrades
	index.mu.Lock()
	defer index.mu.Unlock()
	epoch := s.restoreEpoch.Load()
	if index.nodes == nil || index.epoch != epoch {
		index.nodes = make(map[int64][]model.TaskItem)
		index.epoch = epoch
	}
	items, known := index.nodes[nodeID]
	if !known || !isHeartbeat {
		var err error
		items, err = s.store.ListWaitingUpgradeItems(nodeID)
		if err != nil {
			log.Printf("pending upgrades for node %d: %v", nodeID, err)
			delete(index.nodes, nodeID)
			return
		}
		index.nodes[nodeID] = items
	}
	if len(items) == 0 {
		return
	}
	save := func(item model.TaskItem) {
		if _, err := s.store.UpdateTaskItem(item, item.ExecutionID); err != nil {
			log.Printf("reconcile upgrade %d: %v", item.ID, err)
		}
		delete(index.nodes, nodeID)
	}
	for _, it := range items {
		// Reject stale session acks from the pre-upgrade session.
		if it.SessionIDBefore != "" && sessionID == it.SessionIDBefore {
			continue
		}
		target := strings.TrimPrefix(it.TargetVersion, "v")
		actual := strings.TrimPrefix(agentVersion, "v")
		if actual == "" {
			continue
		}
		if updater.CompareVersions(actual, target) >= 0 {
			if isHeartbeat {
				it.Status = model.TaskItemVerified
				it.SessionIDAfter = sessionID
				it.ActualVersion = agentVersion
				it.Detail = "verified on new session with heartbeat"
				save(it)
			} else {
				// First Hello on new session with target version: record session_id_after and await heartbeat confirmation.
				it.SessionIDAfter = sessionID
				it.ActualVersion = agentVersion
				it.Detail = "new session connected with target version; awaiting heartbeat"
				save(it)
			}
		} else if it.FromVersion != "" && strings.TrimPrefix(it.FromVersion, "v") == actual && isHeartbeat {
			// New session came back on the old version after upgrade was triggered -> rollback evidence.
			it.Status = model.TaskItemRolledBack
			it.SessionIDAfter = sessionID
			it.ActualVersion = agentVersion
			it.Error = fmt.Sprintf("agent reconnected on previous version %s instead of %s", agentVersion, it.TargetVersion)
			it.Detail = "rolled back to previous release"
			save(it)
		}
	}
}

func (s *Server) reconcilePendingTasks(now time.Time) error {
	// Transition waiting_reconnect items older than 3 minutes to pending_verify.
	changed, err := s.store.MarkStaleWaitingItemsPendingVerify(now.Add(-3 * time.Minute).Unix())
	if changed > 0 {
		s.pendingUpgrades.invalidate(0)
	}
	return err
}

func (s *Server) getAutoUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetAutoUpdatePolicy()
	result(w, p, err)
}

func (s *Server) putAutoUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	var in model.AutoUpdatePolicy
	if !body(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	saved, err := s.store.SaveAutoUpdatePolicy(in)
	if err != nil {
		result(w, nil, err)
		return
	}
	s.recordAudit(r, "", "auto_update.update", "auto_update_policy", "ok", fmt.Sprintf("enabled=%v channel=%s", saved.Enabled, saved.Channel))
	reply(w, 200, saved)
}

// runCanaryAutoUpdate evaluates auto-update policy: runs canary first (default 1 host),
// pauses on failure/rollback, and expands to concurrency (default 2) once canary succeeds.
func (s *Server) evaluateAutoUpdatePolicy(now time.Time) {
	epoch := s.restoreEpoch.Load()
	pol, err := s.store.GetAutoUpdatePolicy()
	if err != nil || !pol.Enabled || pol.PausedReason != "" {
		return
	}
	if pol.LastRunAt > 0 && now.Unix()-pol.LastRunAt < 3600 {
		return
	}
	// Check maintenance window / schedule window in configured timezone.
	loc := time.UTC
	if pol.Timezone != "" {
		if l, err := time.LoadLocation(pol.Timezone); err == nil {
			loc = l
		}
	}
	localNow := now.In(loc)
	if pol.WindowStart != "" && pol.WindowEnd != "" {
		hhmm := localNow.Format("15:04")
		if pol.WindowStart <= pol.WindowEnd {
			if hhmm < pol.WindowStart || hhmm > pol.WindowEnd {
				return
			}
		} else {
			if hhmm < pol.WindowStart && hhmm > pol.WindowEnd {
				return
			}
		}
	}
	target := strings.TrimSpace(pol.TargetVersion)
	if pol.Channel != "pinned" || target == "" {
		settings, err := s.store.GetAll()
		if err != nil {
			return
		}
		resolved, err := resolveAgentRelease(context.Background(), "latest", settings.GitHubProxy, updater.FetchLatestRelease)
		if err != nil {
			return
		}
		target = resolved
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if epoch != s.restoreEpoch.Load() {
		return
	}
	current, err := s.store.GetAutoUpdatePolicy()
	if err != nil || !reflect.DeepEqual(current, pol) {
		return
	}
	compareTarget := strings.TrimPrefix(target, "v")
	nodes, err := s.store.ListNodes()
	if err != nil {
		return
	}
	maintMap, err := s.store.ActiveMaintenanceMap(now.Unix())
	if err != nil {
		log.Printf("auto upgrade maintenance: %v", err)
		return
	}
	var candidates []model.Node
	for _, n := range nodes {
		if !n.Enabled {
			continue
		}
		if _, inMaint := maintMap[n.ID]; inMaint {
			continue
		}
		s.WS.merge(&n)
		online, sup := s.WS.agentUpgradeCapabilities(n.ID)
		if !online || !sup {
			continue
		}
		if n.AgentVersion != "" && updater.CompareVersions(n.AgentVersion, compareTarget) >= 0 {
			continue
		}
		if len(pol.TargetTags) > 0 {
			matched := false
			for _, tag := range pol.TargetTags {
				if slices.Contains(n.Tags, tag) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		candidates = append(candidates, n)
	}
	if len(candidates) == 0 {
		return
	}
	// Select canary batch first (pol.CanaryCount), or if a canary for this version already passed, expand by concurrency.
	batchLimit := pol.CanaryCount
	history, err := s.store.AutoUpgradeHistory(compareTarget)
	if err != nil {
		log.Printf("auto upgrade history: %v", err)
		return
	}
	if history.Active {
		return
	}
	if history.Failures > 0 && pol.PauseOnFailure {
		pol.PausedReason = fmt.Sprintf("paused after task #%d reported %d failure(s)", history.FailedTaskID, history.Failures)
		if _, err = s.store.SaveAutoUpdatePolicy(pol); err != nil {
			log.Printf("pause auto upgrade: %v", err)
		}
		return
	}
	if history.Passed {
		batchLimit = pol.Concurrency
	}
	if batchLimit > len(candidates) {
		batchLimit = len(candidates)
	}
	selected := candidates[:batchLimit]
	items := make([]model.TaskItem, 0, len(selected))
	for _, n := range selected {
		items = append(items, model.TaskItem{
			NodeID:        n.ID,
			NodeName:      n.Name,
			Status:        model.TaskItemQueued,
			Attempt:       1,
			ExecutionID:   crypto.RandomHex(8),
			FromVersion:   n.AgentVersion,
			TargetVersion: compareTarget,
		})
	}
	pol.LastRunAt = now.Unix()
	if _, err = s.store.SaveAutoUpdatePolicy(pol); err != nil {
		log.Printf("record auto upgrade: %v", err)
		return
	}
	created, _, err := s.store.CreateTask(model.BackgroundTask{
		Type:          model.TaskTypeAgentUpgrade,
		Status:        "queued",
		Initiator:     "auto_update",
		TargetVersion: compareTarget,
		PayloadJSON:   "{}",
	}, items)
	if err != nil {
		log.Printf("create auto upgrade: %v", err)
		return
	}
	s.goBackground(func() { s.runTaskItems(created, epoch, pol.Concurrency) })
}
