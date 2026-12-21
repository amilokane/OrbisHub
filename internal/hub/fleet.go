package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/updater"
	"golang.org/x/sync/errgroup"
)

type fleetOpResult struct {
	NodeID   int64  `json:"node_id"`
	NodeName string `json:"node_name"`
	Kernel   string `json:"kernel_type,omitempty"`
	Status   string `json:"status"` // "ok", "skipped", "failed"
	Message  string `json:"message,omitempty"`
	Version  string `json:"version,omitempty"`
}

func (s *Server) fleetRoutes(a chi.Router) {
	a.Post("/api/fleet/upgrade-agents", s.fleetUpgradeAgents)
	a.Post("/api/fleet/kernels/upgrade", s.fleetUpgradeKernels)
	a.Post("/api/fleet/kernels/sync", s.fleetSyncKernels)
	a.Post("/api/fleet/kernels/restart", s.fleetRestartKernels)
	a.Post("/api/fleet/unlock-probe", s.fleetUnlockProbe)
	a.Get("/api/blueprints", s.listBlueprints)
	a.Post("/api/nodes/{id}/blueprints/preview", s.previewNodeBlueprint)
	a.Post("/api/nodes/{id}/blueprints/apply", s.applyNodeBlueprint)
	a.Post("/api/fleet/blueprints/apply", s.fleetApplyBlueprint)
}

func (s *Server) selectFleetNodes(ids []int64) ([]model.Node, error) {
	all, err := s.store.ListNodes()
	if err != nil {
		return nil, err
	}
	var out []model.Node
	if len(ids) == 0 {
		out = all
	} else {
		want := make(map[int64]bool, len(ids))
		for _, id := range ids {
			want[id] = true
		}
		out = make([]model.Node, 0, len(ids))
		for _, n := range all {
			if want[n.ID] {
				out = append(out, n)
			}
		}
	}
	for i := range out {
		s.WS.merge(&out[i])
	}
	return out, nil
}

var agentReleaseTag = regexp.MustCompile("^v?[0-9]+[.][0-9]+[.][0-9]+([-+][0-9A-Za-z.+-]+)?$")

func resolveAgentRelease(ctx context.Context, version, proxy string, fetch func(context.Context, *http.Client, string, bool) (updater.ReleaseInfo, error)) (string, error) {
	target := strings.TrimSpace(version)
	if target != "" && !strings.EqualFold(target, "latest") {
		return target, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	release, err := fetch(ctx, nil, proxy, false)
	if err != nil {
		return "", err
	}
	if !agentReleaseTag.MatchString(release.TagName) {
		return "", fmt.Errorf("invalid release tag %q", release.TagName)
	}
	return release.TagName, nil
}

func (s *Server) fleetUpgradeAgents(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NodeIDs []int64 `json:"node_ids"`
		Version string  `json:"version"`
		Force   bool    `json:"force"`
	}
	if !optionalBody(w, r, &in) {
		return
	}
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	nodes, err := s.selectFleetNodes(in.NodeIDs)
	if err != nil {
		result(w, nil, err)
		return
	}
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	target, err := resolveAgentRelease(r.Context(), in.Version, settings.GitHubProxy, updater.FetchLatestRelease)
	if err != nil {
		fail(w, http.StatusBadGateway, "resolve latest Agent release: "+err.Error())
		return
	}
	if !agentReleaseTag.MatchString(target) {
		fail(w, http.StatusBadRequest, "expected an Agent release version")
		return
	}
	compareTarget := strings.TrimPrefix(target, "v")

	results := make([]fleetOpResult, len(nodes))
	var wg errgroup.Group
	wg.SetLimit(4)
	for i, n := range nodes {
		idx, node := i, n
		wg.Go(func() error {
			res := fleetOpResult{NodeID: node.ID, NodeName: node.Name}
			session := s.WS.currentPeer(node.ID)
			online, sup := s.WS.agentUpgradeCapabilities(node.ID)
			if !online || session == nil || session.epoch != epoch {
				res.Status = "skipped"
				res.Message = "node is offline"
				results[idx] = res
				return nil
			}
			if !sup {
				res.Status = "skipped"
				res.Message = "agent does not support remote self-upgrade"
				results[idx] = res
				return nil
			}
			if !in.Force && node.AgentVersion != "" && updater.CompareVersions(node.AgentVersion, compareTarget) >= 0 {
				res.Status = "skipped"
				res.Message = "already up to date (" + node.AgentVersion + ")"
				results[idx] = res
				return nil
			}
			cmdCtx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			ack, err := s.WS.sendToPeer(cmdCtx, session, p.UpgradeAgent, p.UpgradeAgentPayload{
				Version:     target,
				GitHubProxy: settings.GitHubProxy,
			})
			if err != nil {
				res.Status = "failed"
				res.Message = err.Error()
				results[idx] = res
				return nil
			}
			var ackPayload p.CommandAckPayload
			if ack.Type != p.CommandAck || json.Unmarshal(ack.Payload, &ackPayload) != nil || !ackPayload.OK {
				res.Status = "failed"
				res.Message = ackPayload.Error
				if res.Message == "" {
					res.Message = "invalid agent upgrade response"
				}
				results[idx] = res
				return nil
			}
			res.Status = "ok"
			res.Message = "restarting"
			res.Version = compareTarget
			results[idx] = res
			return nil
		})
	}
	_ = wg.Wait()
	reply(w, http.StatusOK, map[string]any{
		"target_version": compareTarget,
		"results":        results,
	})
}

func (s *Server) fleetUpgradeKernels(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NodeIDs    []int64 `json:"node_ids"`
		KernelType string  `json:"kernel_type"`
		Version    string  `json:"version"`
		SHA256     string  `json:"sha256"`
	}
	if !body(w, r, &in) {
		return
	}
	a, found := kernel.Default.Get(in.KernelType)
	if !found {
		fail(w, http.StatusBadRequest, "unknown kernel_type")
		return
	}
	if in.SHA256 != "" && !model.ValidSHA256(in.SHA256) {
		fail(w, http.StatusBadRequest, "SHA256 must contain 64 hexadecimal digits")
		return
	}
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	nodes, err := s.selectFleetNodes(in.NodeIDs)
	if err != nil {
		result(w, nil, err)
		return
	}
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	results := make([]fleetOpResult, len(nodes))
	var wg errgroup.Group
	wg.SetLimit(4)
	for i, n := range nodes {
		idx, node := i, n
		wg.Go(func() error {
			res := fleetOpResult{NodeID: node.ID, NodeName: node.Name, Kernel: in.KernelType}
			session := s.WS.currentPeer(node.ID)
			if session == nil || session.epoch != epoch {
				res.Status = "skipped"
				res.Message = "node is offline"
				results[idx] = res
				return nil
			}
			cmdCtx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
			defer cancel()
			env, err := s.WS.sendToPeer(cmdCtx, session, p.InstallKernel, p.InstallKernelPayload{
				KernelType:  in.KernelType,
				Version:     strings.TrimSpace(in.Version),
				SHA256:      strings.TrimSpace(in.SHA256),
				ReleaseRepo: a.Capabilities().ReleaseRepo,
				GitHubProxy: settings.GitHubProxy,
			})
			if err != nil {
				res.Status = "failed"
				res.Message = err.Error()
				results[idx] = res
				return nil
			}
			var ack p.InstallAckPayload
			if env.Type != p.CommandAck || json.Unmarshal(env.Payload, &ack) != nil {
				res.Status = "failed"
				res.Message = "invalid install response"
				results[idx] = res
				return nil
			}
			s.gate.Lock()
			if s.restoreEpoch.Load() != epoch || s.WS.currentPeer(node.ID) != session {
				s.gate.Unlock()
				res.Status, res.Message = "skipped", "node session changed during installation"
				results[idx] = res
				return nil
			}
			k := ack.Runtime
			err = s.store.UpsertKernel(node.ID, model.NodeKernel{
				KernelType: in.KernelType,
				Installed:  k.Installed,
				Version:    k.Version,
				Running:    k.Running,
				ConfigHash: k.ConfigHash,
				Status:     k.Status,
				LastError:  ack.Error,
			})
			s.gate.Unlock()
			if err != nil {
				res.Status, res.Message = "failed", err.Error()
				results[idx] = res
				return nil
			}
			if !ack.OK {
				res.Status = "failed"
				res.Message = ack.Error
				results[idx] = res
				return nil
			}
			nodeID, kt := node.ID, in.KernelType
			s.goBackground(func() { s.syncNodeKinds(nodeID, session, map[string]bool{kt: true}, false) })
			res.Status = "ok"
			res.Version = ack.Runtime.Version
			res.Message = "installed"
			results[idx] = res
			return nil
		})
	}
	_ = wg.Wait()
	reply(w, http.StatusOK, map[string]any{"results": results})
}

func nodeTargetKernels(node model.Node, requested string, inbounds []model.Inbound) []string {
	if requested != "" {
		return []string{requested}
	}
	var kinds []string
	for _, k := range node.Kernels {
		if k.Installed || k.Running {
			kinds = append(kinds, k.KernelType)
		}
	}
	for _, in := range inbounds {
		if in.Enabled && !slices.Contains(kinds, in.KernelType) {
			kinds = append(kinds, in.KernelType)
		}
	}
	if len(kinds) == 0 {
		kinds = []string{spec.TypeSingbox}
	}
	return kinds
}

func (s *Server) fleetSyncKernels(w http.ResponseWriter, r *http.Request) {
	s.fleetKernelBatchOp(w, r, "sync")
}

func (s *Server) fleetRestartKernels(w http.ResponseWriter, r *http.Request) {
	s.fleetKernelBatchOp(w, r, "restart")
}

func (s *Server) fleetKernelBatchOp(w http.ResponseWriter, r *http.Request, op string) {
	var in struct {
		NodeIDs    []int64 `json:"node_ids"`
		KernelType string  `json:"kernel_type"`
	}
	if !optionalBody(w, r, &in) {
		return
	}
	if in.KernelType != "" {
		if _, found := kernel.Default.Get(in.KernelType); !found {
			fail(w, http.StatusBadRequest, "unknown kernel_type")
			return
		}
	}
	nodes, err := s.selectFleetNodes(in.NodeIDs)
	if err != nil {
		result(w, nil, err)
		return
	}
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	var inboundsByNode map[int64][]model.Inbound
	if in.KernelType == "" {
		allIns, err := s.store.ListAllInbounds()
		if err != nil {
			result(w, nil, err)
			return
		}
		inboundsByNode = make(map[int64][]model.Inbound, len(nodes))
		for _, ins := range allIns {
			inboundsByNode[ins.NodeID] = append(inboundsByNode[ins.NodeID], ins)
		}
	}
	var mu sync.Mutex
	results := make([]fleetOpResult, 0, len(nodes))
	var wg errgroup.Group
	wg.SetLimit(8)
	for _, n := range nodes {
		node := n
		for _, kind := range nodeTargetKernels(node, in.KernelType, inboundsByNode[node.ID]) {
			kt := kind
			wg.Go(func() error {
				res := fleetOpResult{NodeID: node.ID, NodeName: node.Name, Kernel: kt}
				session := s.WS.currentPeer(node.ID)
				if session == nil || session.epoch != epoch || !s.WS.online(node.ID) {
					res.Status = "skipped"
					res.Message = "node is offline"
				} else {
					cmdCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
					defer cancel()
					if op == "sync" {
						if hash, err := s.syncPeerKernel(cmdCtx, node.ID, kt, session); err != nil {
							res.Status = "failed"
							res.Message = err.Error()
						} else {
							res.Status = "ok"
							res.Message = hash
						}
					} else {
						env, err := s.WS.sendToPeer(cmdCtx, session, p.RestartKernel, p.RestartKernelPayload{KernelType: kt})
						var ack p.CommandAckPayload
						if err != nil {
							res.Status = "failed"
							res.Message = err.Error()
						} else if env.Type != p.CommandAck || json.Unmarshal(env.Payload, &ack) != nil || !ack.OK {
							res.Status = "failed"
							res.Message = ack.Error
						} else {
							res.Status = "ok"
							res.Message = "restarted"
						}
					}
				}
				mu.Lock()
				results = append(results, res)
				mu.Unlock()
				return nil
			})
		}
	}
	_ = wg.Wait()
	reply(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) fleetUnlockProbe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NodeIDs []int64 `json:"node_ids"`
		Via     string  `json:"via"`
	}
	if !optionalBody(w, r, &in) {
		return
	}
	via := strings.ToLower(strings.TrimSpace(in.Via))
	if via == "" {
		via = "direct"
	}
	if via != "direct" && via != "unlock" {
		fail(w, http.StatusBadRequest, "via must be direct or unlock")
		return
	}
	nodes, err := s.selectFleetNodes(in.NodeIDs)
	if err != nil {
		result(w, nil, err)
		return
	}
	results := make([]fleetOpResult, len(nodes))
	var wg errgroup.Group
	wg.SetLimit(4)
	for i, n := range nodes {
		idx, node := i, n
		wg.Go(func() error {
			res := fleetOpResult{NodeID: node.ID, NodeName: node.Name}
			online, supported := s.WS.unlockProbeSupport(node.ID)
			if !online {
				res.Status = "skipped"
				res.Message = "node is offline"
				results[idx] = res
				return nil
			}
			if !supported {
				res.Status = "skipped"
				res.Message = "agent upgrade required"
				results[idx] = res
				return nil
			}
			probe, _, err := s.runNodeUnlockProbe(r.Context(), node, via)
			if err != nil {
				res.Status = "failed"
				res.Message = err.Error()
				results[idx] = res
				return nil
			}
			unlocked := 0
			for _, svc := range probe.Services {
				if svc.Status == "unlocked" {
					unlocked++
				}
			}
			cc := ""
			if probe.IPv4 != nil && probe.IPv4.CountryCode != "" {
				cc = probe.IPv4.CountryCode
			} else if probe.IPv6 != nil && probe.IPv6.CountryCode != "" {
				cc = probe.IPv6.CountryCode
			}
			if cc != "" {
				res.Message = fmt.Sprintf("%s · %d/%d", cc, unlocked, len(probe.Services))
			} else {
				res.Message = fmt.Sprintf("%d/%d", unlocked, len(probe.Services))
			}
			res.Status = "ok"
			results[idx] = res
			return nil
		})
	}
	_ = wg.Wait()
	reply(w, http.StatusOK, map[string]any{"results": results})
}
