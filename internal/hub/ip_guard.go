package hub

import (
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
)

const ipGuardWindow = 5 * time.Minute

type ipGuardEntry struct {
	rawIP    string
	nodeID   int64
	nodeName string
	lastSeen int64
}

type ipGuardTracker struct {
	mu      sync.Mutex
	byUser  map[int64]map[string]ipGuardEntry
	nodeIPs map[string]bool
	nodeTS  time.Time
}

func newIPGuardTracker() *ipGuardTracker {
	return &ipGuardTracker{
		byUser:  make(map[int64]map[string]ipGuardEntry),
		nodeIPs: make(map[string]bool),
	}
}

// NormalizeSourceIP reduces IPv4 to its single public address and IPv6 to its /64
// prefix so ephemeral SLAAC/privacy IPv6 addresses from one household are never
// miscounted as separate devices. Private/loopback/invalid addresses return "".
func NormalizeSourceIP(raw string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	if notify.IsBlockedOutboundAddr(addr) {
		return ""
	}
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

func (g *ipGuardTracker) refreshNodeIPs(store *db.Store, now time.Time) map[string]bool {
	g.mu.Lock()
	if now.Sub(g.nodeTS) < time.Minute && g.nodeIPs != nil {
		cp := g.nodeIPs
		g.mu.Unlock()
		return cp
	}
	g.mu.Unlock()

	nodes, err := store.ListNodes()
	next := make(map[string]bool)
	if err == nil {
		for _, n := range nodes {
			if k := NormalizeSourceIP(n.Host); k != "" {
				next[k] = true
			}
			if n.DDNS != nil {
				if k := NormalizeSourceIP(n.DDNS.LastIPv4); k != "" {
					next[k] = true
				}
				if k := NormalizeSourceIP(n.DDNS.LastIPv6); k != "" {
					next[k] = true
				}
			}
		}
	}
	g.mu.Lock()
	g.nodeIPs = next
	g.nodeTS = now
	g.mu.Unlock()
	return next
}

func (g *ipGuardTracker) observe(userID int64, rawIP string, nodeID int64, nodeName string, now int64, excluded map[string]bool) (count int, keys []string) {
	key := NormalizeSourceIP(rawIP)
	if key == "" || excluded[key] {
		return 0, nil
	}
	cutoff := now - int64(ipGuardWindow/time.Second)
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.byUser[userID]
	if m == nil {
		m = make(map[string]ipGuardEntry)
		g.byUser[userID] = m
	}
	m[key] = ipGuardEntry{rawIP: rawIP, nodeID: nodeID, nodeName: nodeName, lastSeen: now}
	for k, v := range m {
		if v.lastSeen < cutoff {
			delete(m, k)
		}
	}
	keys = make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return len(keys), keys
}

func (g *ipGuardTracker) listForUser(userID int64, now int64) []model.OnlineIPEntry {
	cutoff := now - int64(ipGuardWindow/time.Second)
	g.mu.Lock()
	defer g.mu.Unlock()
	m := g.byUser[userID]
	if len(m) == 0 {
		return []model.OnlineIPEntry{}
	}
	out := make([]model.OnlineIPEntry, 0, len(m))
	for k, v := range m {
		if v.lastSeen < cutoff {
			delete(m, k)
			continue
		}
		out = append(out, model.OnlineIPEntry{
			Key:      k,
			RawIP:    v.rawIP,
			NodeID:   v.nodeID,
			NodeName: v.nodeName,
			LastSeen: v.lastSeen,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].LastSeen > out[j].LastSeen
	})
	return out
}

func (g *ipGuardTracker) counts(now int64) map[int64]int {
	cutoff := now - int64(ipGuardWindow/time.Second)
	g.mu.Lock()
	defer g.mu.Unlock()
	res := make(map[int64]int, len(g.byUser))
	for uid, m := range g.byUser {
		n := 0
		for k, v := range m {
			if v.lastSeen < cutoff {
				delete(m, k)
				continue
			}
			n++
		}
		if n > 0 {
			res[uid] = n
		} else {
			delete(g.byUser, uid)
		}
	}
	return res
}

func (g *ipGuardTracker) clearUser(userID int64) {
	g.mu.Lock()
	delete(g.byUser, userID)
	g.mu.Unlock()
}

func (g *ipGuardTracker) clearAll() {
	g.mu.Lock()
	clear(g.byUser)
	clear(g.nodeIPs)
	g.nodeTS = time.Time{}
	g.mu.Unlock()
}

func (s *Server) processIPGuardBatch(nodeID int64, inserts []db.AccessLogInsert) {
	if s.ipGuard == nil || len(inserts) == 0 {
		return
	}
	now := time.Now()
	nowUnix := now.Unix()
	excluded := s.ipGuard.refreshNodeIPs(s.store, now)
	nodeName := fmt.Sprintf("node #%d", nodeID)
	if n, err := s.store.GetNode(nodeID); err == nil && n.Name != "" {
		nodeName = n.Name
	}
	touched := make(map[int64][]string)
	for _, ins := range inserts {
		if ins.UserID <= 0 || ins.SourceIP == "" {
			continue
		}
		cnt, keys := s.ipGuard.observe(ins.UserID, ins.SourceIP, nodeID, nodeName, nowUnix, excluded)
		if cnt > 0 {
			touched[ins.UserID] = keys
		}
	}
	for uid, keys := range touched {
		u, err := s.store.GetUser(uid)
		if err != nil || !u.Enabled {
			continue
		}
		limit := u.Policy.MaxOnlineIPs
		if limit <= 0 || len(keys) <= limit {
			continue
		}
		action := u.Policy.IPBurstAction
		if action == "" {
			action = "alert_only"
		}
		suspendedMins := 0
		if action == "temp_suspend" && u.SuspendedUntil <= nowUnix {
			mins := u.Policy.IPBurstMinutes
			if mins <= 0 {
				mins = 15
			}
			mins = min(mins, 1440)
			until := nowUnix + int64(mins*60)
			if err := s.store.SetUserSuspendedUntil(u.ID, until); err == nil {
				suspendedMins = mins
				s.enforce(0, db.Crossing{Users: []string{u.Username}, UserIDs: []int64{u.ID}})
			}
		}
		detail := fmt.Sprintf("active IPs %d > limit %d (%s)", len(keys), limit, strings.Join(keys[:min(len(keys), 5)], ", "))
		if suspendedMins > 0 {
			detail += fmt.Sprintf(" · suspended %dm", suspendedMins)
		}
		s.recordUserActivity(nil, u.ID, u.Username, "system", "ip_burst", detail)
		ipCopy := slices.Clone(keys)
		userCopy := u
		s.notifyRendered(
			"ip_burst_alert",
			fmt.Sprintf("user_ip_burst:%d", userCopy.ID),
			func(settings model.SystemSettings, ts time.Time) notify.Message {
				return notify.BuildUserIPBurst(userCopy.ID, userCopy.Username, len(ipCopy), limit, ipCopy, suspendedMins, settings.HubPublicURL, ts)
			},
			0,
		)
	}
}

func (s *Server) userOnlineIPs(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		fail(w, http.StatusNotFound, "user not found")
		return
	}
	u, err := s.store.GetUser(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	now := time.Now().Unix()
	var ips []model.OnlineIPEntry
	if s.ipGuard != nil {
		ips = s.ipGuard.listForUser(u.ID, now)
	} else {
		ips = []model.OnlineIPEntry{}
	}
	reply(w, http.StatusOK, map[string]any{
		"user_id":         u.ID,
		"username":        u.Username,
		"max_online_ips":  u.Policy.MaxOnlineIPs,
		"ip_burst_action": u.Policy.IPBurstAction,
		"suspended_until": u.SuspendedUntil,
		"online_ips":      ips,
		"window_seconds":  int(ipGuardWindow / time.Second),
	})
}

func (s *Server) unsuspendUser(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		fail(w, http.StatusNotFound, "user not found")
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	old, err := s.store.GetUser(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	if err := s.store.SetUserSuspendedUntil(id, 0); err != nil {
		result(w, nil, err)
		return
	}
	if s.ipGuard != nil {
		s.ipGuard.clearUser(id)
	}
	u, err := s.store.GetUser(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	s.recordUserActivity(r, u.ID, u.Username, "admin", "unsuspend", "lifted temporary IP burst suspension")
	s.goBackground(func() { s.syncUser(old, u, true, epoch) })
	reply(w, http.StatusOK, u)
}
