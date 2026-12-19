package hub

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
)

type riderSessionKey struct{}

func (s *Server) portalInvitesRoutes(a chi.Router, r chi.Router) {
	// Admin alerts & digest reports
	a.Get("/api/alerts", s.listAlerts)
	a.Put("/api/alerts/{id}", s.updateAlert)
	a.Get("/api/reports/digest", s.getDigestReport)

	a.Post("/api/users/{id}/pairing-code", s.issueRiderPairingCode)

	// Rider pairing verification & strictly isolated rider session endpoints
	r.Post("/api/public/portal/verify", s.publicVerifyRiderPairing)
	r.Group(func(rp chi.Router) {
		rp.Use(s.requireRiderSession)
		rp.Get("/api/public/portal/me", s.riderPortalMe)
		rp.Post("/api/public/portal/me/telegram-bind", s.riderPortalBindTelegram)
		rp.Delete("/api/public/portal/me/telegram-bind", s.riderPortalUnbindTelegram)
	})
}

func (s *Server) requireRiderSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		epoch := s.restoreEpoch.Load()
		settings, err := s.cachedSettings()
		if err == nil && !settings.FeaturePortal {
			fail(w, http.StatusForbidden, "rider portal is disabled")
			return
		}
		tok := strings.TrimSpace(r.Header.Get("X-Rider-Session"))
		if tok == "" {
			fail(w, http.StatusUnauthorized, "rider pairing verification required")
			return
		}
		sess, err := s.store.AuthenticateRiderSession(tok)
		if err != nil {
			fail(w, http.StatusUnauthorized, err.Error())
			return
		}
		ctx := context.WithValue(context.WithValue(r.Context(), restoreEpochKey{}, epoch), riderSessionKey{}, sess)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.store.ListAlerts(status, limit)
	result(w, list, err)
}

func (s *Server) updateAlert(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid alert id")
		return
	}
	var in struct {
		Status      string `json:"status"`
		MuteMinutes int    `json:"mute_minutes"`
	}
	if !body(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	var mutedUntil int64
	if in.MuteMinutes > 0 {
		mutedUntil = time.Now().UTC().Add(time.Duration(in.MuteMinutes) * time.Minute).Unix()
	}
	actor := ""
	if adm, ok := r.Context().Value(adminKey{}).(model.Admin); ok {
		actor = adm.Username
	}
	updated, err := s.store.UpdateAlertStatus(id, in.Status, actor, mutedUntil)
	result(w, updated, err)
}

func (s *Server) getDigestReport(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	if period != "weekly" {
		period = "daily"
	}
	tz := r.URL.Query().Get("tz")
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
		tz = "UTC"
	}
	now := time.Now().In(loc)
	key := fmt.Sprintf("daily:%s:%s", now.Format("2006-01-02"), tz)
	if period == "weekly" {
		yr, wk := now.ISOWeek()
		key = fmt.Sprintf("weekly:%04d-W%02d:%s", yr, wk, tz)
	}
	nodes, _ := s.store.ListNodes()
	online := 0
	for i := range nodes {
		s.WS.merge(&nodes[i])
		if nodes[i].Online {
			online++
		}
	}
	users, _ := s.store.ListUsers()
	activeRiders, occupiedSeats, expiringSoon := 0, 0, 0
	nowUnix := time.Now().UTC().Unix()
	for _, u := range users {
		if model.UserEffectiveStatus(u, u.Memberships, nowUnix) == model.MembershipStatusActive {
			activeRiders++
		}
		for _, m := range u.Memberships {
			if m.LeftAt == 0 && m.OccupiesSeat {
				occupiedSeats++
			}
			if m.LeftAt == 0 && m.ExpireAt > nowUnix && m.ExpireAt <= nowUnix+7*86400 {
				expiringSoon++
			}
		}
	}
	openAlerts, _ := s.store.ListAlerts("open", 200)

	reply(w, 200, model.DigestReport{
		Period:        period,
		Timezone:      tz,
		DigestKey:     key,
		GeneratedAt:   nowUnix,
		NodesOnline:   online,
		NodesTotal:    len(nodes),
		ActiveRiders:  activeRiders,
		OccupiedSeats: occupiedSeats,
		OpenAlerts:    len(openAlerts),
		ExpiringSoon:  expiringSoon,
	})
}

func (s *Server) issueRiderPairingCode(w http.ResponseWriter, r *http.Request) {
	uid, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		fail(w, 400, "invalid user id")
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	if _, err := s.store.GetUser(uid); err != nil {
		result(w, nil, err)
		return
	}
	pc, err := s.store.IssueRiderPairingCode(uid, 10*time.Minute)
	result(w, pc, err)
}

func (s *Server) publicVerifyRiderPairing(w http.ResponseWriter, r *http.Request) {
	epoch := s.restoreEpoch.Load()
	settings, _ := s.cachedSettings()
	if !settings.FeaturePortal {
		fail(w, http.StatusForbidden, "rider portal is disabled")
		return
	}
	var in struct {
		SubToken    string `json:"sub_token"`
		PairingCode string `json:"pairing_code"`
	}
	if !body(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if epoch != s.restoreEpoch.Load() {
		fail(w, 409, "database restored during request")
		return
	}
	u, err := s.store.UserByToken(strings.TrimSpace(in.SubToken))
	if err != nil {
		fail(w, http.StatusUnauthorized, "invalid subscription token")
		return
	}
	sess, err := s.store.VerifyRiderPairingCode(u.ID, in.PairingCode)
	if err != nil {
		fail(w, http.StatusUnauthorized, err.Error())
		return
	}
	reply(w, 200, map[string]any{
		"session_token": sess.Token,
		"expires_at":    sess.ExpiresAt,
		"user_id":       u.ID,
		"username":      u.Username,
	})
}

func (s *Server) riderPortalMe(w http.ResponseWriter, r *http.Request) {
	sess := r.Context().Value(riderSessionKey{}).(model.RiderSession)
	u, err := s.store.GetUser(sess.UserID)
	if err != nil {
		result(w, nil, err)
		return
	}
	binding, bindErr := s.store.GetRiderBinding(sess.UserID, "telegram")
	var bindPtr *model.RiderBinding
	if bindErr == nil {
		bindPtr = &binding
	}
	maintMap, _ := s.store.ActiveMaintenanceMap(time.Now().UTC().Unix())
	notices := make([]model.MaintenanceWindow, 0, len(maintMap))
	for _, mw := range maintMap {
		notices = append(notices, mw)
	}
	reply(w, 200, map[string]any{
		"user_id":             u.ID,
		"username":            u.Username,
		"effective_status":    u.EffectiveStatus,
		"memberships":         u.Memberships,
		"telegram_binding":    bindPtr,
		"maintenance_notices": notices,
	})
}

func (s *Server) riderPortalBindTelegram(w http.ResponseWriter, r *http.Request) {
	settings, _ := s.cachedSettings()
	if !settings.FeatureTGRiderBind {
		fail(w, http.StatusForbidden, "Telegram rider binding is disabled")
		return
	}
	sess := r.Context().Value(riderSessionKey{}).(model.RiderSession)
	var in struct {
		ExternalID        string `json:"external_id"`
		ExternalHandle    string `json:"external_handle"`
		NotifyExpiry      *bool  `json:"notify_expiry"`
		NotifyQuota       *bool  `json:"notify_quota"`
		NotifyMaintenance *bool  `json:"notify_maintenance"`
		NotifyRequests    *bool  `json:"notify_requests"`
	}
	if !body(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	in.ExternalID = strings.TrimSpace(in.ExternalID)
	if in.ExternalID == "" {
		fail(w, 400, "external_id required")
		return
	}
	b := model.RiderBinding{
		UserID:            sess.UserID,
		Channel:           "telegram",
		ExternalID:        in.ExternalID,
		ExternalHandle:    strings.TrimSpace(in.ExternalHandle),
		NotifyExpiry:      in.NotifyExpiry == nil || *in.NotifyExpiry,
		NotifyQuota:       in.NotifyQuota == nil || *in.NotifyQuota,
		NotifyMaintenance: in.NotifyMaintenance == nil || *in.NotifyMaintenance,
		NotifyRequests:    in.NotifyRequests == nil || *in.NotifyRequests,
	}
	saved, err := s.store.UpsertRiderBinding(b)
	result(w, saved, err)
}

func (s *Server) riderPortalUnbindTelegram(w http.ResponseWriter, r *http.Request) {
	sess := r.Context().Value(riderSessionKey{}).(model.RiderSession)
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, r) {
		return
	}
	result(w, ok, s.store.DeleteRiderBinding(sess.UserID, "telegram"))
}
