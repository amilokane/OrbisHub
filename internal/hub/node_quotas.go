package hub

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
)

func (s *Server) nodeQuotaRoutes(a chi.Router) {
	a.Get("/api/nodes/{id}/allocations", s.getNodeAllocations)
	a.Put("/api/nodes/{id}/allocations/{userId}", s.upsertNodeAllocation)
	a.Delete("/api/nodes/{id}/allocations/{userId}", s.deleteNodeAllocation)
	a.Post("/api/users/{id}/node-quotas/renew", s.renewUserNodeQuotas)
}

func validateNodeQuotaInputs(items []db.NodeQuotaInput) error {
	seen := make(map[int64]bool, len(items))
	for _, item := range items {
		if item.NodeID <= 0 {
			return errors.New("valid node_id is required")
		}
		if seen[item.NodeID] {
			return errors.New("duplicate node_id in node_quotas")
		}
		seen[item.NodeID] = true
		if item.TrafficLimit < 0 {
			return errors.New("traffic_limit must be non-negative")
		}
		if item.ResetDay < 0 || item.ResetDay > 31 {
			return errors.New("reset_day must be between 0 and 31")
		}
		if item.ExpireAt < 0 {
			return errors.New("expire_at must be non-negative")
		}
	}
	return nil
}

func (s *Server) nodeQuotaTargets(w http.ResponseWriter, items []db.NodeQuotaInput) (map[int64]model.UserNodeQuota, bool) {
	if err := validateNodeQuotaInputs(items); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	targets, err := s.store.NodeQuotaTargets(items)
	if err != nil {
		result(w, nil, err)
		return nil, false
	}
	if len(targets) != len(items) {
		fail(w, http.StatusBadRequest, "node not found")
		return nil, false
	}
	return targets, true
}

func (s *Server) getNodeAllocations(w http.ResponseWriter, r *http.Request) {
	nodeID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || nodeID <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	summary, err := s.store.NodeAllocations(nodeID)
	result(w, summary, err)
}

func (s *Server) upsertNodeAllocation(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	nodeID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || nodeID <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	userID, err := strconv.ParseInt(chi.URLParam(r, "userId"), 10, 64)
	if err != nil || userID <= 0 {
		fail(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		db.NodeQuotaInput
		ExpectedUpdatedAt *time.Time `json:"expected_updated_at"`
	}
	if !body(w, r, &req) {
		return
	}
	req.NodeID = nodeID
	if err := validateNodeQuotaInputs([]db.NodeQuotaInput{req.NodeQuotaInput}); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}

	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	oldUser, err := s.store.GetUser(userID)
	if err != nil {
		result(w, nil, err)
		return
	}
	if req.ExpectedUpdatedAt != nil && !oldUser.UpdatedAt.Equal(*req.ExpectedUpdatedAt) {
		fail(w, http.StatusConflict, "account changed, reload and preview again")
		return
	}
	activity := s.userActivity(r, "admin", "node_quota_update", "")
	quota, err := s.store.UpsertUserNodeQuota(userID, nodeID, req.NodeQuotaInput, activity)
	if err != nil {
		result(w, nil, err)
		return
	}
	nextUser, err := s.store.GetUser(userID)
	if err == nil {
		now := time.Now().Unix()
		kick := model.UserEffectiveStatus(nextUser, nextUser.Memberships, now) != model.MembershipStatusActive
		s.goBackground(func() { s.syncUser(oldUser, nextUser, kick, epoch) })
	}
	reply(w, http.StatusOK, quota)
}

func (s *Server) deleteNodeAllocation(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	nodeID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || nodeID <= 0 {
		fail(w, http.StatusBadRequest, "invalid node id")
		return
	}
	userID, err := strconv.ParseInt(chi.URLParam(r, "userId"), 10, 64)
	if err != nil || userID <= 0 {
		fail(w, http.StatusBadRequest, "invalid user id")
		return
	}

	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	oldUser, err := s.store.GetUser(userID)
	if err != nil {
		result(w, nil, err)
		return
	}
	activity := s.userActivity(r, "admin", "node_quota_remove", "")
	if err := s.store.DeleteUserNodeQuota(userID, nodeID, activity); err != nil {
		result(w, nil, err)
		return
	}
	nextUser, err := s.store.GetUser(userID)
	if err == nil {
		s.goBackground(func() { s.syncUser(oldUser, nextUser, false, epoch) })
	}
	reply(w, http.StatusOK, ok)
}

func (s *Server) renewUserNodeQuotas(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	userID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || userID <= 0 {
		fail(w, http.StatusBadRequest, "invalid user id")
		return
	}
	var req struct {
		NodeIDs           []int64    `json:"node_ids"`
		Term              string     `json:"term"`
		ExpireAt          *int64     `json:"expire_at"`
		ExpectedUpdatedAt *time.Time `json:"expected_updated_at"`
	}
	if !body(w, r, &req) {
		return
	}
	if (req.Term == "") == (req.ExpireAt == nil) {
		fail(w, http.StatusBadRequest, "provide either term or expire_at")
		return
	}
	if req.Term != "" && req.Term != "plus30" && req.Term != "plus90" && req.Term != "plusYear" {
		fail(w, http.StatusBadRequest, "invalid renewal term")
		return
	}
	if req.ExpireAt != nil && *req.ExpireAt < 0 {
		fail(w, http.StatusBadRequest, "expire_at must be non-negative")
		return
	}
	for _, nid := range req.NodeIDs {
		if nid <= 0 {
			fail(w, http.StatusBadRequest, "invalid node_id")
			return
		}
	}

	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	oldUser, err := s.store.GetUser(userID)
	if err != nil {
		result(w, nil, err)
		return
	}
	if req.ExpectedUpdatedAt != nil && !oldUser.UpdatedAt.Equal(*req.ExpectedUpdatedAt) {
		fail(w, http.StatusConflict, "account changed, reload and preview again")
		return
	}
	now := time.Now().Unix()
	detail := fmt.Sprintf("renewed per-host quotas (%s)", req.Term)
	if req.ExpireAt != nil {
		if *req.ExpireAt == 0 {
			detail = "updated per-host quotas expiry to never"
		} else {
			detail = fmt.Sprintf("updated per-host quotas expiry to %s", time.Unix(*req.ExpireAt, 0).UTC().Format("2006-01-02"))
		}
	}
	activity := s.userActivity(r, "admin", "node_quota_renew", detail)
	updatedCount, err := s.store.RenewUserNodeQuotas(userID, req.NodeIDs, req.Term, req.ExpireAt, now, activity)
	if err != nil {
		if errors.Is(err, db.ErrNodeQuotaNotFound) {
			fail(w, http.StatusNotFound, "node quota not found")
			return
		}
		result(w, nil, err)
		return
	}
	nextUser, err := s.store.GetUser(userID)
	if err != nil {
		result(w, nil, err)
		return
	}
	if updatedCount > 0 {
		oldStatus := model.UserEffectiveStatus(oldUser, oldUser.Memberships, now)
		newStatus := model.UserEffectiveStatus(nextUser, nextUser.Memberships, now)
		kick := newStatus != model.MembershipStatusActive
		if oldStatus != newStatus || !reflect.DeepEqual(oldUser.NodeQuotas, nextUser.NodeQuotas) {
			s.goBackground(func() { s.syncUser(oldUser, nextUser, kick, epoch) })
		}
	}
	reply(w, http.StatusOK, map[string]any{
		"user":    nextUser,
		"updated": updatedCount,
	})
}
