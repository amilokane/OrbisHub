package hub

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
)

func (s *Server) scheduleAutomaticProbes(id int64) {
	window, err := s.store.ActiveMaintenanceForNode(id, time.Now().Unix())
	if err != nil || window != nil && window.PauseProbes {
		return
	}
	s.goBackground(func() { s.probeInBackground(id) })
	s.goBackground(func() { s.routeInBackground(id) })
}

func (s *Server) probeNow(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if !s.WS.online(id) {
		if _, err := s.store.GetNode(id); err != nil {
			result(w, nil, err)
			return
		}
		fail(w, http.StatusBadGateway, "node is offline")
		return
	}
	res, err := s.ProbeNode(r.Context(), id)
	if errors.Is(err, errProbeAgent) {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	result(w, res, err)
}

func (s *Server) nodeLatencyTargets(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var in struct {
		Custom *bool    `json:"custom"`
		Points []string `json:"points"`
	}
	if !body(w, r, &in) {
		return
	}
	if in.Custom == nil || (*in.Custom && in.Points == nil) {
		fail(w, 400, "provide custom and a points array for custom selections")
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	node, err := s.store.GetNode(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	settings, err := s.store.GetAll()
	if err != nil {
		result(w, nil, err)
		return
	}
	previous := resolveNodeTargets(settings.LatencyTargets, node)
	node.LatencyTargets = nil
	if *in.Custom {
		available := make(map[string]bool, len(settings.LatencyTargets))
		for _, pt := range settings.LatencyTargets {
			available[pt.Name] = true
		}
		for _, name := range in.Points {
			if !available[name] {
				fail(w, 400, "unknown or duplicate latency point")
				return
			}
			delete(available, name)
		}
		node.LatencyTargets = &model.NodeLatencyTargets{Points: in.Points}
	}
	current := resolveNodeTargets(settings.LatencyTargets, node)
	changed := !slices.Equal(previous, current)
	var latest *model.NodeLatency
	if changed || len(current) == 0 {
		res := s.retainedLatency(id, current)
		latest = &res
	}
	if err = s.store.SetNodeLatencyTargets(id, node.LatencyTargets, latest); err != nil {
		result(w, nil, err)
		return
	}
	if latest != nil {
		s.WS.setLatency(id, *latest)
		s.WS.setRoute(id, model.NodeRoute{})
	}
	node, err = s.store.GetNode(id)
	if err == nil {
		s.WS.merge(&node)
		if changed && node.Online && len(current) > 0 {
			s.scheduleAutomaticProbes(id)
		}
	}
	result(w, node, err)
}

func (s *Server) latencyHistory(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	period := r.URL.Query().Get("range")
	duration := 24 * time.Hour
	switch period {
	case "", "24h":
		period = "24h"
	case "3d":
		duration *= 3
	case "7d":
		duration *= 7
	default:
		fail(w, 400, "range must be 24h, 3d or 7d")
		return
	}
	if _, err := s.store.GetNode(id); err != nil {
		result(w, nil, err)
		return
	}
	samples, err := s.store.QueryLatencyHistory(id, time.Now().Add(-duration).Unix())
	if err != nil {
		result(w, nil, err)
		return
	}
	type point struct {
		TS        int64   `json:"ts"`
		OK        bool    `json:"ok"`
		LatencyMs int64   `json:"latency_ms"`
		LossPct   float64 `json:"loss_pct"`
	}
	type series struct {
		Name     string  `json:"name"`
		Endpoint string  `json:"endpoint,omitempty"`
		Points   []point `json:"points"`
	}
	type target struct{ name, endpoint string }
	seriesByTarget := make(map[target]int)
	seriesList := []series{}
	for _, row := range samples {
		key := target{row.TargetName, row.Endpoint}
		i, found := seriesByTarget[key]
		if !found {
			i = len(seriesList)
			seriesByTarget[key] = i
			seriesList = append(seriesList, series{Name: row.TargetName, Endpoint: row.Endpoint})
		}
		seriesList[i].Points = append(seriesList[i].Points, point{row.SampledAt, row.OK, row.LatencyMs, row.LossPct})
	}
	reply(w, 200, map[string]any{"node_id": id, "range": period, "series": seriesList})
}
