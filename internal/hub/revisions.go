package hub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/sub"
)

func (s *Server) revisionRoutes(a chi.Router) {
	a.Get("/api/revisions", s.listRevisions)
	a.Get("/api/revisions/{id}/preview", s.previewRevisionRestore)
	a.Post("/api/revisions/{id}/restore", s.restoreRevision)
}

func (s *Server) listRevisions(w http.ResponseWriter, r *http.Request) {
	objType := r.URL.Query().Get("object_type")
	objID, _ := strconv.ParseInt(r.URL.Query().Get("object_id"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.store.ListConfigRevisions(objType, objID, limit)
	result(w, list, err)
}

func (s *Server) validateAndDiffRevision(rev model.ConfigRevision) (model.RevisionRestorePreview, error) {
	prev := model.RevisionRestorePreview{
		RevisionID:     rev.ID,
		ObjectType:     rev.ObjectType,
		ObjectID:       rev.ObjectID,
		TargetRevision: rev.Revision,
		Valid:          true,
		Diff:           []model.RevisionDiffEntry{},
	}
	switch rev.ObjectType {
	case "sub_template":
		cur, err := s.store.GetTemplate(rev.ObjectID)
		if err != nil {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "template no longer exists")
			return prev, nil
		}
		prev.CurrentRevision = cur.Revision
		var target model.SubTemplate
		if err := json.Unmarshal([]byte(rev.SnapshotJSON), &target); err != nil {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "corrupted template snapshot")
			return prev, nil
		}
		if target.Format != cur.Format {
			usage, err := s.store.TemplateUsageCounts()
			if err != nil {
				return prev, err
			}
			if count := usage[cur.ID]; count > 0 {
				prev.Valid = false
				prev.Errors = append(prev.Errors, fmt.Sprintf("template format is assigned by %d user or policy group references", count))
			}
		}
		if _, err := sub.ParseVisualRules(target.RulesJSON); err != nil {
			prev.Valid = false
			prev.Errors = append(prev.Errors, err.Error())
		}
		if err := sub.ValidateTemplate(target.Format, target.Content); err != nil {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "invalid template syntax: "+err.Error())
		}
		prev.Diff = db.ComputeJSONDiff(db.RedactSnapshotJSON(cur), rev.SnapshotJSON)

	case "policy_group":
		cur, err := s.store.GetPolicyGroup(rev.ObjectID)
		if err != nil {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "policy group no longer exists")
			return prev, nil
		}
		prev.CurrentRevision = cur.Revision
		var target model.PolicyGroup
		if err := json.Unmarshal([]byte(rev.SnapshotJSON), &target); err != nil {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "corrupted policy group snapshot")
			return prev, nil
		}
		if target.QuotaMode != "" && target.QuotaMode != model.TrafficModeFixed {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "only fixed quota mode is supported")
		}
		nodes, _ := s.store.ListNodes()
		nodeExists := map[int64]bool{}
		for _, n := range nodes {
			nodeExists[n.ID] = true
		}
		for _, nid := range target.Policy.NodeIDs {
			if !nodeExists[nid] {
				prev.Valid = false
				prev.Errors = append(prev.Errors, fmt.Sprintf("referenced host #%d has been deleted", nid))
			}
		}
		prev.Diff = db.ComputeJSONDiff(db.RedactSnapshotJSON(cur), rev.SnapshotJSON)

	case "node":
		cur, err := s.store.GetNode(rev.ObjectID)
		if err != nil {
			prev.Valid = false
			prev.Errors = append(prev.Errors, "host no longer exists")
			return prev, nil
		}
		prev.Diff = db.ComputeJSONDiff(db.RedactSnapshotJSON(cur), rev.SnapshotJSON)

	default:
		prev.Valid = false
		prev.Errors = append(prev.Errors, "unsupported revision object type: "+rev.ObjectType)
	}
	return prev, nil
}

func (s *Server) previewRevisionRestore(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid revision id")
		return
	}
	rev, err := s.store.GetConfigRevision(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	prev, err := s.validateAndDiffRevision(rev)
	result(w, prev, err)
}

func (s *Server) restoreRevision(w http.ResponseWriter, r *http.Request) {
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}

	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid revision id")
		return
	}
	rev, err := s.store.GetConfigRevision(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	prev, err := s.validateAndDiffRevision(rev)
	if err != nil {
		result(w, nil, err)
		return
	}
	if !prev.Valid {
		reply(w, http.StatusConflict, map[string]any{
			"error":   "cannot restore revision due to dependency/validation errors",
			"preview": prev,
		})
		return
	}
	actor := ""
	if adm, ok := r.Context().Value(adminKey{}).(model.Admin); ok {
		actor = adm.Username
	}

	var restored any
	var taskID int64
	switch rev.ObjectType {
	case "sub_template":
		cur, err := s.store.GetTemplate(rev.ObjectID)
		if err != nil {
			result(w, nil, err)
			return
		}
		var target model.SubTemplate
		_ = json.Unmarshal([]byte(rev.SnapshotJSON), &target)
		target.ID = cur.ID
		target.CreatedAt = cur.CreatedAt
		saved, err := s.store.SaveTemplateRevision(target, &cur.Revision, actor, "restore", fmt.Sprintf("restored from rev #%d", rev.Revision))
		if err != nil {
			result(w, nil, err)
			return
		}
		restored = saved

	case "policy_group":
		cur, err := s.store.GetPolicyGroup(rev.ObjectID)
		if err != nil {
			result(w, nil, err)
			return
		}
		var target model.PolicyGroup
		_ = json.Unmarshal([]byte(rev.SnapshotJSON), &target)
		target.ID = cur.ID
		saved, err := s.store.UpdatePolicyGroupWithRevision(target, nil)
		if err != nil {
			result(w, nil, err)
			return
		}
		_, _ = s.store.RecordConfigRevision("policy_group", saved.ID, actor, "restore", fmt.Sprintf("restored from rev #%d", rev.Revision), saved)
		restored = saved

	case "node":
		cur, err := s.store.GetNode(rev.ObjectID)
		if err != nil {
			result(w, nil, err)
			return
		}
		var target model.Node
		_ = json.Unmarshal([]byte(rev.SnapshotJSON), &target)
		// Never overwrite credentials/identity/traffic counters when restoring host config!
		cur.Name = target.Name
		cur.Host = target.Host
		cur.Tags = target.Tags
		cur.Remark = target.Remark
		cur.Provider = target.Provider
		cur.Country = target.Country
		cur.City = target.City
		cur.Datacenter = target.Datacenter
		cur.Plan = target.Plan
		cur.UploadMbps = target.UploadMbps
		cur.DownloadMbps = target.DownloadMbps
		cur.Routing = target.Routing
		cur.NodeRole = target.NodeRole
		cur.AccessMode = target.AccessMode
		if err := s.store.UpdateNodeWithRouting(cur); err != nil {
			result(w, nil, err)
			return
		}
		saved, _ := s.store.GetNode(cur.ID)
		_, _ = s.store.RecordConfigRevision("node", saved.ID, actor, "restore", fmt.Sprintf("restored from rev #%d", rev.Revision), saved)
		// Track node config sync via Task Center.
		createdTask, _, taskErr := s.store.CreateTask(model.BackgroundTask{
			Type:        model.TaskTypeConfigRestore,
			Status:      "queued",
			Initiator:   actor,
			PayloadJSON: "{}",
		}, []model.TaskItem{{
			NodeID:      saved.ID,
			NodeName:    saved.Name,
			Status:      model.TaskItemQueued,
			Attempt:     1,
			ExecutionID: crypto.RandomHex(8),
		}})
		if taskErr != nil {
			reply(w, 500, map[string]any{"restored": saved, "error": "configuration saved but sync task creation failed: " + taskErr.Error()})
			return
		} else {
			taskID = createdTask.ID
			epoch := s.restoreEpoch.Load()
			s.goBackground(func() {
				s.runTaskItems(createdTask, epoch, 1)
			})
		}
		restored = saved
	}

	s.recordAudit(r, actor, "config.restore", fmt.Sprintf("%s:%d", rev.ObjectType, rev.ObjectID), "ok", fmt.Sprintf("restored rev %d", rev.Revision))
	reply(w, 200, map[string]any{
		"restored": restored,
		"task_id":  taskID,
	})
}
