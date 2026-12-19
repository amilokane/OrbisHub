package hub

import (
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
)

func (s *Server) financeForecastRoutes(a chi.Router) {
	a.Get("/api/calendar", s.getRenewalCalendar)
	a.Get("/api/forecast", s.getTrafficForecast)
}

func (s *Server) getRenewalCalendar(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	events, err := s.store.GetRenewalCalendar(days)
	result(w, events, err)
}

func (s *Server) getTrafficForecast(w http.ResponseWriter, r *http.Request) {
	scope := r.URL.Query().Get("scope")
	id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "valid id required")
		return
	}
	fc, err := s.store.ComputeTrafficForecast(scope, id, time.Now().UTC())
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	reply(w, 200, fc)
}
