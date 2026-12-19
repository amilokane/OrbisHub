package hub

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
)

func (s *Server) policyGroupRoutes(a chi.Router) {
	a.Get("/api/policy-groups", func(w http.ResponseWriter, r *http.Request) {
		includeArchived := r.URL.Query().Get("include_archived") == "1"
		groups, err := s.store.ListPolicyGroupsWithArchived(includeArchived)
		result(w, groups, err)
	})
	a.Post("/api/policy-groups", s.policyGroup)
	a.Put("/api/policy-groups/{id}", s.policyGroup)
	a.Delete("/api/policy-groups/{id}", s.policyGroup)
	a.Post("/api/policy-groups/{id}/apply", s.applyPolicyGroup)
	s.membershipRoutes(a)
}

func (s *Server) policyGroup(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	var raw json.RawMessage
	if r.Method != http.MethodDelete && !body(w, r, &raw) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during policy group request")
		return
	}
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if r.Method == http.MethodDelete {
		err := s.store.DeletePolicyGroupChecked(id)
		if err != nil && mapMembershipError(w, err) {
			return
		}
		result(w, ok, err)
		return
	}
	g := model.PolicyGroup{ResetDay: 1, QuotaMode: model.TrafficModeFixed, Policy: model.AccessPolicy{Mode: "all"}}
	status := http.StatusCreated
	if r.Method == http.MethodPut {
		var err error
		g, err = s.store.GetPolicyGroup(id)
		if err != nil {
			result(w, nil, err)
			return
		}
		status = http.StatusOK
	}
	var meta struct {
		ExpectedRevision *int64 `json:"expected_revision"`
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		fail(w, http.StatusBadRequest, "invalid policy group payload")
		return
	}
	_ = json.Unmarshal(raw, &meta)
	g.ID = id
	g.Name = strings.TrimSpace(g.Name)
	g.Description = strings.TrimSpace(g.Description)
	g.Color = strings.TrimSpace(g.Color)
	if g.QuotaMode == "" {
		g.QuotaMode = model.TrafficModeFixed
	}
	validQuotaMode := g.QuotaMode == model.TrafficModeFixed
	if g.Name == "" || g.TrafficLimit < 0 || g.ResetDay < 0 || g.ResetDay > 31 || g.MaxMembers < 0 || g.GraceDays < 0 || g.GraceDays > 365 || !validQuotaMode || !validAccessPolicy(g.Policy) {
		fail(w, http.StatusBadRequest, "invalid policy group fields")
		return
	}
	var err error
	if r.Method == http.MethodPost {
		g, err = s.store.CreatePolicyGroup(g)
	} else {
		g, err = s.store.UpdatePolicyGroupWithRevision(g, meta.ExpectedRevision)
	}
	if err != nil {
		if mapMembershipError(w, err) {
			return
		}
		result(w, nil, err)
		return
	}
	actor := ""
	if adm, ok := r.Context().Value(adminKey{}).(model.Admin); ok {
		actor = adm.Username
	}
	_, _ = s.store.RecordConfigRevision("policy_group", g.ID, actor, "api", "policy group saved: "+g.Name, g)
	reply(w, status, g)
}

func (s *Server) applyPolicyGroup(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid policy group id")
		return
	}
	var in struct {
		Scope        string `json:"scope"` // "all" (default) | "inherited"
		IncludeQuota bool   `json:"include_quota"`
	}
	if !optionalBody(w, r, &in) {
		return
	}
	if in.Scope == "" {
		in.Scope = "all"
	}
	if in.Scope != "all" && in.Scope != "inherited" {
		fail(w, http.StatusBadRequest, "scope must be all or inherited")
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	beforeUsers, err := s.store.PolicyGroupMembers(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	beforeMap := make(map[int64]model.User, len(beforeUsers))
	for _, u := range beforeUsers {
		beforeMap[u.ID] = u
	}
	activity := s.userActivity(r, "admin", "policy_group_apply", "policy updated from group #"+strconv.FormatInt(id, 10))
	updated, err := s.store.ApplyPolicyGroupToMembersWithScope(id, in.Scope, in.IncludeQuota, activity)
	if err != nil {
		result(w, nil, err)
		return
	}
	changes := make([]userSyncChange, 0, len(updated))
	for _, next := range updated {
		old := beforeMap[next.ID]
		changes = append(changes, userSyncChange{old: old, next: next})
	}
	if len(changes) > 0 {
		s.goBackground(func() { s.syncUsersBatch(changes, epoch) })
	}
	reply(w, http.StatusOK, map[string]any{"status": "ok", "updated": len(updated)})
}
