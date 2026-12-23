package hub

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/sub"
)

func (s *Server) templateRoutes(a chi.Router) {
	a.Get("/api/templates", func(w http.ResponseWriter, r *http.Request) {
		v, e := s.store.ListTemplates()
		if e == nil {
			var usage map[int64]int
			usage, e = s.store.TemplateUsageCounts()
			if e == nil {
				for i := range v {
					v[i].InUseCount = usage[v[i].ID]
				}
			}
		}
		result(w, v, e)
	})
	a.Post("/api/templates/preview", s.previewTemplate)
	a.Post("/api/templates", s.template)
	a.Put("/api/templates/{id}", s.template)
	a.Delete("/api/templates/{id}", s.template)
}
func (s *Server) template(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	var input json.RawMessage
	if r.Method != http.MethodDelete && !body(w, r, &input) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if epoch != s.restoreEpoch.Load() {
		fail(w, http.StatusConflict, "database restored during template request")
		return
	}
	var t model.SubTemplate
	var e error
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if r.Method == "DELETE" {
		usage, err := s.store.TemplateUsageCounts()
		if err != nil {
			result(w, nil, err)
			return
		}
		if count := usage[id]; count > 0 {
			reply(w, http.StatusConflict, map[string]any{
				"error":        "template is assigned by user or policy group",
				"in_use_count": count,
			})
			return
		}
		result(w, ok, s.store.DeleteTemplate(id))
		return
	}
	code := 201
	var beforeTemplate model.SubTemplate
	if r.Method == "PUT" {
		t, e = s.store.GetTemplate(id)
		if e != nil {
			result(w, nil, e)
			return
		}

		beforeTemplate = t
		code = 200
	}
	var revMeta struct {
		ExpectedRevision *int64 `json:"expected_revision"`
	}
	if json.Unmarshal(input, &revMeta) != nil {
		fail(w, 400, "invalid expected_revision")
		return
	}
	created := t.CreatedAt
	if err := json.Unmarshal(input, &t); err != nil {
		fail(w, http.StatusBadRequest, "invalid template")
		return
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(input, &fields)
	if string(fields["rules_json"]) == "null" {
		t.RulesJSON = ""
	}
	t.ID = id
	t.CreatedAt = created
	if r.Method == http.MethodPut && beforeTemplate.Format != t.Format {
		usage, err := s.store.TemplateUsageCounts()
		if err != nil {
			result(w, nil, err)
			return
		}
		if count := usage[id]; count > 0 {
			reply(w, http.StatusConflict, map[string]any{
				"error":        "template format is assigned by user or policy group",
				"in_use_count": count,
			})
			return
		}
	}
	if r.Method == "PUT" && revMeta.ExpectedRevision != nil && *revMeta.ExpectedRevision > 0 && beforeTemplate.Revision != *revMeta.ExpectedRevision {
		diff := db.ComputeJSONDiff(db.RedactSnapshotJSON(beforeTemplate), db.RedactSnapshotJSON(t))
		reply(w, http.StatusConflict, map[string]any{
			"error":            "template was modified concurrently; review diff and merge your draft",
			"current_revision": beforeTemplate.Revision,
			"current":          beforeTemplate,
			"diff":             diff,
		})
		return
	}
	if err := sub.ValidateTemplate(t.Format, t.Content); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if _, err := sub.ParseVisualRules(t.RulesJSON); err != nil {
		fail(w, 400, err.Error())
		return
	}
	t.InUseCount = 0
	actor := ""
	if adm, ok := r.Context().Value(adminKey{}).(model.Admin); ok {
		actor = adm.Username
	}
	t, e = s.store.SaveTemplateRevision(t, revMeta.ExpectedRevision, actor, "api", "template saved: "+t.Name)
	if e != nil {
		if !mapMembershipError(w, e) {
			result(w, nil, e)
		}
		return
	}
	reply(w, code, t)
}

func (s *Server) previewTemplate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Format    string `json:"format"`
		Content   string `json:"content"`
		RulesJSON string `json:"rules_json"`
		UserID    int64  `json:"user_id"`
	}
	if !body(w, r, &in) {
		return
	}
	in.Format = strings.ToLower(strings.TrimSpace(in.Format))
	if strings.TrimSpace(in.Content) != "" {
		if err := sub.ValidateTemplate(in.Format, in.Content); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	now := time.Now()
	var u model.User
	if in.UserID > 0 {
		found, err := s.store.GetUser(in.UserID)
		if err != nil {
			result(w, nil, err)
			return
		}
		u = found
	} else {
		users, err := s.store.ListUsers()
		if err != nil {
			result(w, nil, err)
			return
		}
		for _, candidate := range users {
			if model.UserEffectiveStatus(candidate, candidate.Memberships, now.Unix()) == model.MembershipStatusActive {
				u = candidate
				break
			}
		}
		if u.ID == 0 {
			u = model.User{
				Username: "preview",
				UUID:     "00000000-0000-4000-8000-000000000000",
				Password: "preview-password",
				Enabled:  true,
				Policy:   model.AccessPolicy{Mode: "all"},
			}
		}
	}
	eps, err := s.endpoints(u, now)
	if err != nil {
		result(w, nil, err)
		return
	}
	autoRegions := false
	if settings, err := s.cachedSettings(); err == nil {
		autoRegions = settings.SubAutoRegionGroups
	}
	data, count, err := renderSubscriptionTemplate(in.Format, eps, model.SubTemplate{Content: in.Content, RulesJSON: in.RulesJSON}, sub.RenderOptions{
		AutoRegionGroups: autoRegions,
	})
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	reply(w, http.StatusOK, map[string]any{
		"format":         in.Format,
		"username":       u.Username,
		"endpoint_count": count,
		"rendered":       string(data),
	})
}
