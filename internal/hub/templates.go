package hub

import (
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/sub"
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (s *Server) templateRoutes(a chi.Router) {
	a.Get("/api/templates", func(w http.ResponseWriter, r *http.Request) { v, e := s.store.ListTemplates(); result(w, v, e) })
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
		result(w, ok, s.store.DeleteTemplate(id))
		return
	}
	code := 201
	if r.Method == "PUT" {
		t, e = s.store.GetTemplate(id)
		if e != nil {
			result(w, nil, e)
			return
		}
		code = 200
	}
	created := t.CreatedAt
	if err := json.Unmarshal(input, &t); err != nil {
		fail(w, http.StatusBadRequest, "invalid template")
		return
	}
	t.ID = id
	t.CreatedAt = created
	if err := sub.ValidateTemplate(t.Format, t.Content); err != nil {
		fail(w, 400, err.Error())
		return
	}
	t, e = s.store.SaveTemplate(t)
	if e != nil {
		result(w, nil, e)
		return
	}
	reply(w, code, t)
}

func (s *Server) previewTemplate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Format  string `json:"format"`
		Content string `json:"content"`
		UserID  int64  `json:"user_id"`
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
			if candidate.Status(now.Unix()) == "active" {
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
	data, count, err := sub.RenderWithOptions(in.Format, eps, in.Content, sub.RenderOptions{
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
