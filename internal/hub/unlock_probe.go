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
	p "github.com/orbishub/orbishub/internal/protocol"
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

	cmdCtx, cancel := context.WithTimeout(ctx, 28*time.Second)
	defer cancel()
	ack, err := s.WS.SendCommand(cmdCtx, n.ID, p.ProbeUnlock, payload)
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
