package hub

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
)

func (s *Server) metricsPoolsRoutes(a chi.Router) {
	a.Get("/api/nodes/{id}/metrics", s.getNodeMetrics)
	a.Get("/api/nodes/{id}/events", s.getNodeEvents)
	a.Get("/api/policy-groups/{id}/usage", s.getPolicyGroupUsage)
	a.Get("/api/memberships/{id}/packs", s.listMembershipPacks)
	a.Post("/api/memberships/{id}/packs", s.createMembershipPack)
}

func (s *Server) getNodeMetrics(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid node id")
		return
	}
	rng := r.URL.Query().Get("range")
	rep, err := s.store.GetNodeMetricsReport(id, rng, time.Now().UTC().Unix())
	result(w, rep, err)
}

func (s *Server) getNodeEvents(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid node id")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := s.store.ListNodeEvents(id, limit)
	result(w, events, err)
}

func (s *Server) getPolicyGroupUsage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid group id")
		return
	}
	rep, err := s.store.GetGroupUsageReport(id)
	result(w, rep, err)
}

func (s *Server) listMembershipPacks(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid membership id")
		return
	}
	packs, err := s.store.ListMembershipTrafficPacks(id)
	result(w, packs, err)
}

func (s *Server) createMembershipPack(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid membership id")
		return
	}
	var in model.TrafficPack
	if !body(w, r, &in) {
		return
	}
	if in.ExpireAt < 0 {
		fail(w, http.StatusBadRequest, "expire_at must be non-negative")
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	member, err := s.store.GetGroupMembership(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	before, err := s.store.GetUser(member.UserID)
	if err != nil {
		result(w, nil, err)
		return
	}
	in.Source = "grant"
	in.CapacityOrigin = "outside_pool"
	in.MembershipID = id
	created, err := s.store.CreateTrafficPack(in)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	s.recordAudit(r, "", "membership.pack_create", fmt.Sprintf("membership:%d", id), "ok", fmt.Sprintf("bytes=%d source=%s", created.TotalBytes, created.Source))
	epoch := s.restoreEpoch.Load()
	if after, err := s.store.GetUser(member.UserID); err == nil {
		s.goBackground(func() { s.syncUser(before, after, false, epoch) })
	}
	reply(w, 201, created)
}

func (s *Server) sampleHostMetrics(now time.Time, nodes []model.Node) {
	nowUnix := now.UTC().Unix()
	samples := make(map[int64]model.NodeMetricSample, len(nodes))
	for _, n := range nodes {
		if !n.Enabled {
			continue
		}
		s.WS.merge(&n)
		memPct := 0.0
		if n.MemTotal > 0 {
			memPct = float64(n.MemUsed) * 100 / float64(n.MemTotal)
		}
		diskPct := 0.0
		if n.DiskTotal > 0 {
			diskPct = float64(n.DiskUsed) * 100 / float64(n.DiskTotal)
		}
		samples[n.ID] = model.NodeMetricSample{
			TS:          nowUnix,
			Online:      n.Online,
			CPUPercent:  n.CPUPercent,
			MemPct:      memPct,
			DiskPct:     diskPct,
			UpRate:      uint64(max(int64(0), n.UpRate)),
			DownRate:    uint64(max(int64(0), n.DownRate)),
			ActiveConns: n.ActiveConnections,
		}
	}
	_ = s.store.RecordNodeMetrics(samples)
	if now.UTC().Minute() != 0 {
		return
	}
	_ = s.store.PruneOldNodeMetrics(now.Add(-35 * 24 * time.Hour).Unix())
}
