package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/updater"
	"github.com/orbishub/orbishub/internal/version"
)

type agentUpgradeStatus struct {
	ID              int64  `json:"id"`
	Name            string `json:"name"`
	AgentVersion    string `json:"agent_version"`
	Online          bool   `json:"online"`
	SupportsUpgrade bool   `json:"supports_upgrade"`
	Outdated        bool   `json:"outdated"`
}

func (m *WSManager) agentUpgradeCapabilities(id int64) (online, supportsUpgrade bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.peers[id]
	if q == nil || !q.hello || q.stopping {
		return false, false
	}
	return true, q.supportsUpgrade
}

func (s *Server) systemUpdateStatus(w http.ResponseWriter, r *http.Request) {
	force := r.URL.Query().Get("force") == "1" || strings.EqualFold(r.URL.Query().Get("force"), "true")
	canSelf, mode := updater.CanSelfUpgrade()
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	rel, checkErr := updater.FetchLatestRelease(ctx, nil, settings.GitHubProxy, force)
	latest := strings.TrimPrefix(rel.TagName, "v")
	updateAvailable := checkErr == nil && latest != "" && updater.CompareVersions(version.Version, latest) < 0

	targetForAgents := version.Version
	if updateAvailable {
		targetForAgents = latest
	}
	nodes, err := s.store.ListNodes()
	if err != nil {
		result(w, nil, err)
		return
	}
	agents := make([]agentUpgradeStatus, 0, len(nodes))
	for _, n := range nodes {
		online, sup := s.WS.agentUpgradeCapabilities(n.ID)
		outdated := online && n.AgentVersion != "" && updater.CompareVersions(n.AgentVersion, targetForAgents) < 0
		agents = append(agents, agentUpgradeStatus{
			ID:              n.ID,
			Name:            n.Name,
			AgentVersion:    n.AgentVersion,
			Online:          online,
			SupportsUpgrade: sup,
			Outdated:        outdated,
		})
	}
	resp := map[string]any{
		"current_version":  version.Version,
		"commit":           version.Commit,
		"build_time":       version.BuildTime,
		"deployment_mode":  mode,
		"can_self_upgrade": canSelf,
		"latest_version":   latest,
		"release_tag":      rel.TagName,
		"release_notes":    rel.Body,
		"published_at":     rel.PublishedAt,
		"release_url":      rel.HTMLURL,
		"update_available": updateAvailable,
		"upgrade_command":  systemUpgradeCommand(settings.GitHubProxy),
		"agents":           agents,
	}
	if checkErr != nil {
		resp["check_error"] = checkErr.Error()
	}
	reply(w, http.StatusOK, resp)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func systemUpgradeCommand(proxy string) string {
	const script = "https://raw.githubusercontent.com/amilokane/OrbisHub/main/deploy/install.sh"
	const upgrade = " | sudo bash -s -- --upgrade"
	if proxy == "" || !model.ValidGitHubProxy(proxy) {
		return "curl -fsSLg " + script + upgrade
	}
	return "curl -fsSLg " + shellQuote(strings.TrimRight(proxy, "/")+"/"+script) + upgrade + " --github-proxy " + shellQuote(proxy)
}

func (s *Server) triggerSystemUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.updateInFlight.CompareAndSwap(false, true) {
		fail(w, http.StatusConflict, "system upgrade already in progress")
		return
	}
	restarting := false
	defer func() {
		if !restarting {
			s.updateInFlight.Store(false)
		}
	}()
	canSelf, mode := updater.CanSelfUpgrade()
	if !canSelf {
		fail(w, http.StatusBadRequest, "in-place self-upgrade is unavailable in "+mode+" mode; run the upgrade command on the host")
		return
	}
	var in struct {
		Version string `json:"version"`
	}
	if !optionalBody(w, r, &in) {
		return
	}
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	target, err := updater.DownloadAndReplaceSelf(ctx, nil, strings.TrimSpace(in.Version), settings.GitHubProxy)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	reply(w, http.StatusOK, map[string]string{
		"status":  "restarting",
		"version": strings.TrimPrefix(target, "v"),
	})
	updater.RequestRestart()
	restarting = true
	if s.OnRestart != nil {
		time.AfterFunc(400*time.Millisecond, s.OnRestart)
	}
}

func (s *Server) upgradeNodeAgent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var in struct {
		Version string `json:"version"`
	}
	if !optionalBody(w, r, &in) {
		return
	}
	online, sup := s.WS.agentUpgradeCapabilities(id)
	if !online {
		fail(w, http.StatusBadGateway, "node is offline")
		return
	}
	if !sup {
		fail(w, http.StatusBadRequest, "node does not support remote self-upgrade (reinstall using systemd installer or pull new Docker image)")
		return
	}
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	target := strings.TrimSpace(in.Version)
	if target == "" {
		target = "latest"
	}
	cmdCtx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	ack, err := s.WS.SendCommand(cmdCtx, id, p.UpgradeAgent, p.UpgradeAgentPayload{
		Version:     target,
		GitHubProxy: settings.GitHubProxy,
	})
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	var ackPayload p.CommandAckPayload
	if err := json.Unmarshal(ack.Payload, &ackPayload); err != nil {
		fail(w, http.StatusBadGateway, "invalid agent upgrade response")
		return
	}
	if !ackPayload.OK {
		fail(w, http.StatusBadGateway, ackPayload.Error)
		return
	}
	reply(w, http.StatusOK, map[string]string{"status": "restarting"})
}
