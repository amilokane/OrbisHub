package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	p "github.com/orbishub/orbishub/internal/protocol"
	"golang.org/x/sync/errgroup"
)

func (m *WSManager) unlockProbeSupport(id int64) (online, supported bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.peers[id]
	if q == nil || !q.hello || q.stopping || q.stopOnly.Load() {
		return false, false
	}
	return true, q.supportsUnlockProbe
}

func (m *WSManager) ipDetectSupport(id int64) (online, supported bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.peers[id]
	if q == nil || !q.hello || q.stopping || q.stopOnly.Load() {
		return false, false
	}
	return true, q.supportsIPDetect
}

func (m *WSManager) setUnlockProbe(id int64, res model.NodeUnlockProbe) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unlockProbes == nil {
		m.unlockProbes = make(map[int64]model.NodeUnlockProbe)
	}
	m.unlockProbes[id] = res
}

func (m *WSManager) deleteUnlockProbe(id int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.unlockProbes, id)
}

func (m *WSManager) getUnlockProbe(id int64) (model.NodeUnlockProbe, bool) {
	if m.unlockProbes == nil {
		return model.NodeUnlockProbe{}, false
	}
	res, ok := m.unlockProbes[id]
	return res, ok
}

func (s *Server) getNodeUnlockProbe(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	res, err := s.store.GetNodeUnlockProbe(id)
	if errors.Is(err, sql.ErrNoRows) {
		reply(w, http.StatusOK, nil)
		return
	}
	result(w, res, err)
}

func (s *Server) runNodeUnlockProbe(ctx context.Context, n model.Node, via string) (model.NodeUnlockProbe, int, error) {
	online, supported := s.WS.unlockProbeSupport(n.ID)
	if !online {
		return model.NodeUnlockProbe{}, http.StatusBadGateway, errors.New("node is offline")
	}
	if !supported {
		return model.NodeUnlockProbe{}, http.StatusBadRequest, errors.New("Agent upgrade required to run exit IP & unlock probes")
	}

	payload := p.ProbeUnlockPayload{Via: via, TimeoutMs: 6000}
	if via == "unlock" {
		if n.Routing == nil || n.Routing.Unlock == nil || !n.Routing.Unlock.Enabled {
			return model.NodeUnlockProbe{}, http.StatusBadRequest, errors.New("node does not have an active unlock outbound configured")
		}
		u := n.Routing.Unlock
		switch u.Type {
		case "socks5", "http":
			proxyURL := &url.URL{
				Scheme: u.Type,
				Host:   net.JoinHostPort(u.Server, strconv.Itoa(u.Port)),
			}
			if u.Username != "" || u.Password != "" {
				proxyURL.User = url.UserPassword(u.Username, u.Password)
			}
			payload.ProxyURL = proxyURL.String()
		default:
			return model.NodeUnlockProbe{}, http.StatusBadRequest, fmt.Errorf("unlock probe via %s is not directly dialable; use direct probe or SOCKS5/HTTP unlock outbound", u.Type)
		}
	}

	release, err := s.unlockProbes.acquire(ctx, n.ID)
	if err != nil {
		return model.NodeUnlockProbe{}, http.StatusConflict, errors.New("an unlock probe is already running for this node")
	}
	defer release()

	epoch := s.restoreEpoch.Load()
	session := s.WS.currentPeer(n.ID)
	cmdCtx, cancel := context.WithTimeout(ctx, 28*time.Second)
	defer cancel()
	ack, err := s.WS.sendToPeer(cmdCtx, session, p.ProbeUnlock, payload)
	if err != nil {
		return model.NodeUnlockProbe{}, http.StatusBadGateway, err
	}
	var resp p.ProbeUnlockAckPayload
	if err := json.Unmarshal(ack.Payload, &resp); err != nil {
		return model.NodeUnlockProbe{}, http.StatusBadGateway, errors.New("invalid unlock probe response")
	}
	if !resp.OK {
		return model.NodeUnlockProbe{}, http.StatusBadGateway, errors.New(resp.Error)
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch || s.WS.currentPeer(n.ID) != session {
		return model.NodeUnlockProbe{}, http.StatusConflict, errors.New("node session changed during unlock probe")
	}
	if err := s.store.SetNodeUnlockProbe(n.ID, resp.Result); err != nil {
		return model.NodeUnlockProbe{}, http.StatusInternalServerError, err
	}
	s.WS.setUnlockProbe(n.ID, resp.Result)
	return resp.Result, http.StatusOK, nil
}

func (s *Server) probeNodeUnlock(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var in struct {
		Via string `json:"via"` // "direct" or "unlock"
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
	n, err := s.store.GetNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	res, status, err := s.runNodeUnlockProbe(r.Context(), n, via)
	if err != nil {
		if status == http.StatusInternalServerError {
			result(w, nil, err)
			return
		}
		fail(w, status, err.Error())
		return
	}
	reply(w, http.StatusOK, res)
}

func (m *WSManager) snapshotUnlockProbe(id int64) (model.NodeUnlockProbe, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.getUnlockProbe(id)
}

func (s *Server) runScheduledUnlockProbes(ctx context.Context, now time.Time) error {
	settings, err := s.cachedSettings()
	if err != nil || settings.UnlockProbeScheduleHours <= 0 {
		return err
	}
	intervalSec := int64(settings.UnlockProbeScheduleHours) * 3600
	nodes, err := s.store.ListNodes()
	if err != nil {
		return err
	}
	var group errgroup.Group
	group.SetLimit(4)
	for _, node := range nodes {
		if ctx.Err() != nil {
			break
		}
		if !node.Enabled {
			continue
		}
		online, supported := s.WS.unlockProbeSupport(node.ID)
		if !online || !supported {
			continue
		}
		prev, hasPrev := s.WS.snapshotUnlockProbe(node.ID)
		if hasPrev && now.Unix()-prev.CheckedAt < intervalSec {
			continue
		}
		n := node
		prevProbe := prev
		hadPrev := hasPrev
		via := "direct"
		if hadPrev && prevProbe.Via == "unlock" && n.Routing != nil && n.Routing.Unlock != nil && n.Routing.Unlock.Enabled && (n.Routing.Unlock.Type == "socks5" || n.Routing.Unlock.Type == "http") {
			via = "unlock"
		}
		group.Go(func() error {
			res, _, err := s.runNodeUnlockProbe(ctx, n, via)
			if err != nil {
				return nil
			}
			if !hadPrev {
				return nil
			}
			prevUnlocked := make(map[string]string, len(prevProbe.Services))
			for _, svc := range prevProbe.Services {
				if svc.Status == "unlocked" {
					prevUnlocked[svc.Key] = svc.Name
				}
			}
			var degraded []string
			for _, svc := range res.Services {
				if prevName, wasUnlocked := prevUnlocked[svc.Key]; wasUnlocked && (svc.Status == "blocked" || svc.Status == "originals") {
					label := svc.Name
					if label == "" {
						label = prevName
					}
					degraded = append(degraded, fmt.Sprintf("%s (%s)", label, svc.Status))
				}
			}
			if len(degraded) == 0 {
				return nil
			}
			current, err := s.store.GetNodeConfig(n.ID)
			if err == nil && !s.nodeAlertSuppressed(current, "unlock_alert", time.Now().Unix()) {
				s.notifyRendered(
					"unlock_alert",
					fmt.Sprintf("unlock:%d", current.ID),
					func(st model.SystemSettings, ts time.Time) notify.Message {
						return notify.BuildUnlockDegraded(current.ID, current.Name, degraded, st.HubPublicURL, ts)
					},
					6*time.Hour,
				)
			}
			return nil
		})
	}
	return group.Wait()
}
