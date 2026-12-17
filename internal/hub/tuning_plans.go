package hub

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

type sessionPlan struct {
	actor   int64
	mode    string
	expires time.Time
}

func tuningBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		fail(w, 400, "invalid tuning parameters")
		return false
	}
	return true
}

func (s *Server) tuningArchive(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID   string          `json:"id"`
		Name json.RawMessage `json:"name"`
	}
	if !tuningBody(w, r, &input) {
		return
	}
	change := p.ArchiveEdit{ID: input.ID}
	if input.Name != nil && (json.Unmarshal(input.Name, &change.Name) != nil || change.Name == "") {
		fail(w, 400, "invalid archive name")
		return
	}
	if change.ID != "" && uuid.Validate(change.ID) != nil || len(change.Name) > 128 || (change.ID == "" && change.Name == "") {
		fail(w, 400, "invalid archive")
		return
	}
	n, ok := s.tuningNode(w, r)
	if !ok {
		return
	}
	q, reason := s.tuningPeer(n)
	if q == nil {
		fail(w, 409, reason)
		return
	}
	s.WS.mu.Lock()
	capable := q.supportsTuningPlans && !q.stopping
	s.WS.mu.Unlock()
	if !capable || q.epoch != r.Context().Value(restoreEpochKey{}).(uint64) {
		fail(w, 409, "session changed")
		return
	}
	response, err := s.sendTuning(r.Context(), q, p.TuningRequest{Action: "archive", OperationID: uuid.NewString(), Archive: &change})
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	if !response.OK {
		fail(w, 409, response.Error)
		return
	}
	reply(w, 200, response.Status)
}

func (s *Server) tuningPreview(w http.ResponseWriter, r *http.Request) {
	var options p.TuningOptions
	if !tuningBody(w, r, &options) {
		return
	}
	if !options.Valid() {
		fail(w, 400, "invalid tuning options")
		return
	}
	n, ok := s.tuningNode(w, r)
	if !ok {
		return
	}
	q, reason := s.tuningPeer(n)
	if q == nil {
		fail(w, 409, reason)
		return
	}
	actor := r.Context().Value(adminKey{}).(model.Admin)
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	plan, err := s.prepareTuning(r.Context(), q, epoch, actor.ID, options)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	reply(w, 200, plan)
}

func (s *Server) prepareTuning(ctx context.Context, q *peer, epoch uint64, actor int64, options p.TuningOptions) (*p.TuningPlan, error) {
	s.WS.mu.Lock()
	capable := q.supportsTuningPlans && q.epoch == epoch && !q.stopping
	s.WS.mu.Unlock()
	if !capable {
		return nil, errors.New("agent_upgrade_required")
	}
	start := time.Now()
	response, err := s.sendTuning(ctx, q, p.TuningRequest{Action: "preview", Options: &options})
	if err != nil {
		return nil, err
	}
	if !response.OK {
		return nil, errors.New(response.Error)
	}
	plan := response.Plan
	if plan == nil || plan.Mode != options.Mode || uuid.Validate(plan.ID) != nil || len(plan.Changes) > 256 {
		return nil, errors.New("invalid tuning preview")
	}
	s.tuningMu.Lock()
	defer s.tuningMu.Unlock()
	if s.restoreEpoch.Load() != epoch {
		return nil, errors.New("preview expired")
	}
	if q.plans == nil {
		q.plans = map[string]sessionPlan{}
	}
	for id, entry := range q.plans {
		if !time.Now().Before(entry.expires) {
			delete(q.plans, id)
		}
	}
	if len(q.plans) >= 32 {
		return nil, errors.New("too many pending previews")
	}
	if len(plan.Changes) > 0 {
		q.plans[plan.ID] = sessionPlan{actor, options.Mode, start.Add(120 * time.Second)}
	}
	return plan, nil
}
