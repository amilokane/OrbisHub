package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/orbishub/orbishub/internal/db"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/sub"
)

func (s *Server) cloneAndHostTemplateRoutes(a chi.Router) {
	a.Post("/api/nodes/{id}/clone/preview", s.previewNodeClone)
	a.Post("/api/nodes/{id}/clone", s.applyNodeClone)
	a.Get("/api/host-templates", s.listHostTemplates)
	a.Post("/api/host-templates", s.createHostTemplate)
	a.Delete("/api/host-templates/{id}", s.deleteHostTemplate)
	a.Post("/api/templates/visual-preview", s.visualPreviewTemplate)
}

func (s *Server) previewNodeClone(w http.ResponseWriter, r *http.Request) {
	sourceID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid source node id")
		return
	}
	var req model.HostCloneRequest
	if !body(w, r, &req) {
		return
	}
	prev, err := s.store.PreviewClone(sourceID, req)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	reply(w, 200, prev)
}

func (s *Server) applyNodeClone(w http.ResponseWriter, r *http.Request) {
	sourceID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid source node id")
		return
	}
	var req model.HostCloneRequest
	if !body(w, r, &req) {
		return
	}
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idemKey == "" {
		idemKey = strings.TrimSpace(req.IdempotencyKey)
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	raw, created, err := s.store.CloneNode(sourceID, req, idemKey)
	if errors.Is(err, db.ErrCloneConflict) {
		reply(w, 409, raw)
		return
	}
	if err != nil {
		if !mapMembershipError(w, err) {
			result(w, nil, err)
		}
		return
	}
	if created {
		actor, _ := r.Context().Value(adminKey{}).(model.Admin)
		s.recordAudit(r, actor.Username, "node.clone", fmt.Sprintf("node:%d->%d", sourceID, req.TargetNodeID), "ok", "")
		if req.IncludeLatencyTargets {
			s.WS.mu.Lock()
			delete(s.WS.latency, req.TargetNodeID)
			delete(s.WS.routes, req.TargetNodeID)
			s.WS.mu.Unlock()
		}
		s.syncNodeInbounds(req.TargetNodeID)
	}
	reply(w, 200, raw)
}

func (s *Server) listHostTemplates(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListHostTemplates()
	result(w, list, err)
}

func (s *Server) createHostTemplate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name         string `json:"name"`
		Description  string `json:"description"`
		SourceNodeID int64  `json:"source_node_id"`
	}
	if !body(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		fail(w, 400, "template name required")
		return
	}
	ht := model.HostTemplate{
		Name:         in.Name,
		Description:  strings.TrimSpace(in.Description),
		SourceNodeID: in.SourceNodeID,
		InboundsJSON: "[]",
	}
	if in.SourceNodeID > 0 {
		if src, err := s.store.GetNode(in.SourceNodeID); err == nil {
			if src.Routing != nil {
				b, _ := json.Marshal(src.Routing)
				ht.RoutingJSON = string(b)
			}
			if src.LatencyTargets != nil {
				b, _ := json.Marshal(src.LatencyTargets)
				ht.LatencyTargetsJSON = string(b)
			}
		}
		if ins, err := s.store.ListInboundsByNode(in.SourceNodeID); err == nil {
			b, _ := json.Marshal(ins)
			ht.InboundsJSON = string(b)
		}
	}
	created, err := s.store.CreateHostTemplate(ht)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	reply(w, 201, created)
}

func (s *Server) deleteHostTemplate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid template id")
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	result(w, ok, s.store.DeleteHostTemplate(id))
}

func (s *Server) visualPreviewTemplate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Format  string               `json:"format"`
		Content string               `json:"content"`
		Rules   model.SubVisualRules `json:"rules"`
		UserID  int64                `json:"user_id"`
	}
	if !body(w, r, &in) {
		return
	}
	in.Format = strings.ToLower(strings.TrimSpace(in.Format))
	if in.Format == "" {
		in.Format = "mihomo"
	}
	if strings.TrimSpace(in.Content) != "" {
		if err := sub.ValidateTemplate(in.Format, in.Content); err != nil {
			fail(w, 400, err.Error())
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
		users, _ := s.store.ListUsers()
		for _, cand := range users {
			if model.UserEffectiveStatus(cand, cand.Memberships, now.Unix()) == model.MembershipStatusActive {
				u = cand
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
	rendered, orderedNames, groupCounts, capDiff, err := sub.RenderWithVisualRules(in.Format, eps, in.Content, in.Rules, sub.RenderOptions{
		AutoRegionGroups: autoRegions,
	})
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	reply(w, 200, map[string]any{
		"format":          in.Format,
		"username":        u.Username,
		"endpoint_count":  len(orderedNames),
		"ordered_nodes":   orderedNames,
		"group_counts":    groupCounts,
		"capability_diff": capDiff,
		"rendered":        string(rendered),
	})
}
