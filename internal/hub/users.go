package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	p "github.com/orbishub/orbishub/internal/protocol"
	"golang.org/x/sync/errgroup"
)

func (s *Server) userRoutes(a chi.Router) {
	a.Get("/api/users", func(w http.ResponseWriter, r *http.Request) {
		v, e := s.store.ListUsers()
		if e == nil && s.ipGuard != nil {
			counts := s.ipGuard.counts(time.Now().Unix())
			for i := range v {
				v[i].OnlineIPs = counts[v[i].ID]
			}
		}
		result(w, v, e)
	})
	a.Post("/api/users", s.user)
	a.Post("/api/users/batch", s.batchUsers)
	a.Post("/api/users/{id}/preview", s.previewSubscription)
	a.Get("/api/users/logs/activity", s.listUserActivityLogs)
	a.Get("/api/users/logs/activity/export", s.exportUserActivityLogs)
	a.Get("/api/users/logs/access", s.listUserAccessLogs)
	a.Get("/api/users/logs/access/export", s.exportUserAccessLogs)
	a.Get("/api/users/{id}", s.user)
	a.Put("/api/users/{id}", s.user)
	a.Delete("/api/users/{id}", s.user)
	a.Get("/api/users/{id}/online-ips", s.userOnlineIPs)
	a.Post("/api/users/{id}/unsuspend", s.unsuspendUser)
	a.Post("/api/users/{id}/reset-token", s.user)
	a.Post("/api/users/{id}/reset-credentials", s.user)
	a.Post("/api/users/{id}/reset-traffic", s.user)
}
func (s *Server) userPullLogs(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id < 1 {
		fail(w, http.StatusNotFound, "user not found")
		return
	}
	q := r.URL.Query()
	period := q.Get("range")
	window := 24 * time.Hour
	switch period {
	case "":
		period = "24h"
	case "24h":
	case "7d":
		window *= 7
	default:
		fail(w, http.StatusBadRequest, "range must be 24h or 7d")
		return
	}
	limit := 100
	if raw := q.Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 {
			fail(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		limit = min(limit, 500)
	}
	history, err := s.store.SubPullHistory(id, time.Now().Add(-window).Unix(), limit)
	history.Range = period
	result(w, history, err)
}

func (s *Server) user(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	var input json.RawMessage
	raw := chi.URLParam(r, "id")
	if r.Method == http.MethodPut || r.Method == http.MethodPost && raw == "" {
		if !body(w, r, &input) {
			return
		}
	}
	if r.Method != http.MethodGet {
		// Read the request body before taking gate. Hold it across the account
		// lookup, validation, and write, including the readback for resets.
		s.gate.Lock()
		defer s.gate.Unlock()
		if s.restoreEpoch.Load() != epoch {
			fail(w, http.StatusConflict, "database restored during user request")
			return
		}
	}
	u := model.User{Enabled: true, ResetDay: 1}
	var e error
	if raw != "" {
		id, _ := strconv.ParseInt(raw, 10, 64)
		u, e = s.store.GetUser(id)
		if e != nil {
			result(w, nil, e)
			return
		}
	}
	old := u
	code := 200
	switch {
	case r.Method == "GET":
		if s.ipGuard != nil {
			u.OnlineIPs = len(s.ipGuard.listForUser(u.ID, time.Now().Unix()))
		}
		reply(w, 200, u)
		return
	case r.Method == "DELETE":
		e = s.store.DeleteUser(u.ID)
		if e == nil {
			if s.ipGuard != nil {
				s.ipGuard.clearUser(old.ID)
			}
			s.recordUserActivity(r, old.ID, old.Username, "admin", "delete", fmt.Sprintf("deleted account (total used %s)", notify.FormatBytes(old.TrafficUsed)))
			s.goBackground(func() { s.syncUser(old, model.User{}, true, epoch) })
		}
		result(w, ok, e)
		return
	case strings.HasSuffix(r.URL.Path, "/reset-token"):
		e = s.store.ResetUserToken(u.ID)
		if e == nil {
			u, e = s.store.GetUser(u.ID)
		}
		if e == nil {
			s.recordUserActivity(r, u.ID, u.Username, "admin", "reset_token", "subscription token rotated")
		}
		result(w, u, e)
		return
	case strings.HasSuffix(r.URL.Path, "/reset-credentials"):
		e = s.store.ResetUserCredentials(u.ID)
		if e == nil {
			u, e = s.store.GetUser(u.ID)
		}
		if e == nil {
			s.recordUserActivity(r, u.ID, u.Username, "admin", "reset_credentials", "connection credentials (UUID/password) rotated")
			s.goBackground(func() { s.syncUser(old, u, true, epoch) })
		}
		result(w, u, e)
		return
	case strings.HasSuffix(r.URL.Path, "/reset-traffic"):
		u, e = resetAccountTraffic(s.store, u)
		if e == nil {
			s.recordUserActivity(r, u.ID, u.Username, "admin", "reset_traffic", fmt.Sprintf("manual traffic reset (prev %s)", notify.FormatBytes(old.TrafficUsed)))
		}
	default:
		var req struct {
			db.UserPatch
			ExpectedUpdatedAt *time.Time `json:"expected_updated_at"`
			UUID              string     `json:"uuid"`
			Password          string     `json:"password"`
		}
		if json.Unmarshal(input, &req) != nil {
			fail(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if req.ExpectedUpdatedAt != nil && !u.UpdatedAt.Equal(*req.ExpectedUpdatedAt) {
			fail(w, 409, "account changed, reload and preview again")
			return
		}
		if req.NodeQuotas != nil {
			if _, ok := s.nodeQuotaTargets(w, *req.NodeQuotas); !ok {
				return
			}
		}
		if u.ID == 0 {
			u.UUID, u.Password = req.UUID, req.Password
			if (req.NodeQuotas == nil || len(*req.NodeQuotas) == 0) && req.PolicyGroupID != nil && *req.PolicyGroupID > 0 {
				pg, err := s.store.GetPolicyGroup(*req.PolicyGroupID)
				if err != nil {
					fail(w, http.StatusBadRequest, "policy group not found")
					return
				}
				if req.TrafficLimit == nil {
					u.TrafficLimit = pg.TrafficLimit
				}
				if req.ResetDay == nil {
					u.ResetDay = pg.ResetDay
				}
				if req.Policy == nil {
					u.Policy = pg.Policy
				}
			}
		} else if req.PolicyGroupID != nil && *req.PolicyGroupID > 0 {
			if _, err := s.store.GetPolicyGroup(*req.PolicyGroupID); err != nil {
				fail(w, http.StatusBadRequest, "policy group not found")
				return
			}
		}
		// Guard against ambiguous legacy single-group / quota / expiry mutations on multi-group users.
		if u.ID != 0 {
			ambiguousField := req.ClearGroup || req.PolicyGroupID != nil || req.ExpireAt != nil || req.TrafficLimit != nil || req.ResetDay != nil || req.Policy != nil
			if ambiguousField && req.NodeQuotas == nil && old.PersonalAccessDisabled && ambiguousAccountTarget(old) && (req.PersonalAccessDisabled == nil || *req.PersonalAccessDisabled) {
				mapMembershipError(w, db.ErrMultiGroupAmbiguous)
				return
			}
		}
		req.Apply(&u)
		if strings.HasPrefix(u.Username, "@orbishub-relay:") && (u.ID == 0 || u.Username != old.Username) {
			fail(w, 400, "username prefix reserved for relay identities")
			return
		}
		if strings.TrimSpace(u.Username) == "" || u.ResetDay < 0 || u.ResetDay > 31 || u.TrafficLimit < 0 || u.ExpireAt < 0 || !validAccessPolicy(u.Policy) {
			fail(w, 400, "invalid user or policy")
			return
		}
		if u.UUID != "" {
			if _, err := uuid.Parse(u.UUID); err != nil {
				fail(w, 400, "invalid uuid")
				return
			}
		}
		if u.ID == 0 {
			code = 201
		} else if u.Password == "" || u.UUID == "" {
			fail(w, 400, "missing credentials")
			return
		}
		if u.ID == 0 {
			if req.NodeQuotas != nil && len(*req.NodeQuotas) > 0 {
				u, e = s.store.CreateUserWithNodeQuotas(u, *req.NodeQuotas)
			} else {
				u, e = s.store.CreateUser(u)
			}
			if e == nil {
				s.recordUserActivity(r, u.ID, u.Username, "admin", "create", describeUserCreate(u))
			}
		} else {
			u, e = s.store.PatchUser(u.ID, req.UserPatch)
			if e == nil {
				act, det := classifyUserUpdate(old, u)
				s.recordUserActivity(r, u.ID, u.Username, "admin", act, det)
			}
		}
	}
	if e != nil {
		if mapMembershipError(w, e) {
			return
		}
		result(w, nil, e)
		return
	}
	now := time.Now().Unix()
	identityChanged := old.Username != u.Username || old.UUID != u.UUID || old.Password != u.Password
	oldStatus := model.UserEffectiveStatus(old, old.Memberships, now)
	newStatus := model.UserEffectiveStatus(u, u.Memberships, now)
	if old.ID == 0 || identityChanged || oldStatus != newStatus || old.Status(now) != u.Status(now) || !reflect.DeepEqual(old.Policy, u.Policy) || !reflect.DeepEqual(old.Memberships, u.Memberships) || !reflect.DeepEqual(old.NodeQuotas, u.NodeQuotas) || old.PersonalAccessDisabled != u.PersonalAccessDisabled {
		kick := newStatus != model.MembershipStatusActive || identityChanged
		s.goBackground(func() { s.syncUser(old, u, kick, epoch) })
	}
	reply(w, code, u)
}

func validPolicyMode(mode string) bool {
	return mode == "" || mode == "all" || mode == "filtered"
}

func validAccessPolicy(p model.AccessPolicy) bool {
	if !validPolicyMode(p.Mode) || !model.ValidExternalMode(p.ExternalMode) {
		return false
	}
	if p.MaxOnlineIPs < 0 || p.MaxOnlineIPs > 1000 {
		return false
	}
	switch p.IPBurstAction {
	case "", "alert_only", "temp_suspend":
	default:
		return false
	}
	if p.IPBurstMinutes < 0 || p.IPBurstMinutes > 1440 {
		return false
	}
	for fmtKey, tplID := range p.TemplateIDs {
		switch fmtKey {
		case "mihomo", "singbox", "egern", "surge", "loon":
		default:
			return false
		}
		if tplID < 0 {
			return false
		}
	}
	return true
}

type batchUsersRequest struct {
	IDs        []int64             `json:"ids"`
	Action     string              `json:"action"`
	Term       string              `json:"term,omitempty"`
	DeltaBytes int64               `json:"delta_bytes,omitempty"`
	Policy     *model.AccessPolicy `json:"policy,omitempty"`
}

func (req *batchUsersRequest) validate() error {
	if len(req.IDs) == 0 {
		return errors.New("at least one user ID is required")
	}
	seen := make(map[int64]bool, len(req.IDs))
	ids := req.IDs[:0]
	for _, id := range req.IDs {
		if id < 1 {
			return errors.New("user IDs must be positive")
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	req.IDs = ids

	switch req.Action {
	case "enable", "disable", "reset_traffic", "delete":
	case "renew":
		if req.Term != "plus30" && req.Term != "plus90" && req.Term != "plusYear" {
			return errors.New("invalid renewal term")
		}
	case "add_traffic":
		if req.DeltaBytes <= 0 {
			return errors.New("delta_bytes must be positive")
		}
	case "policy":
		if req.Policy == nil || !validAccessPolicy(*req.Policy) {
			return errors.New("invalid access policy")
		}
	default:
		return errors.New("invalid batch action")
	}
	return nil
}

func ambiguousAccountTarget(u model.User) bool {
	return len(u.NodeQuotas) > 0 || len(u.Memberships) > 1 || len(u.Memberships) == 1 && !u.PersonalAccessDisabled && u.Memberships[0].QuotaSource == model.QuotaSourceMembership
}
func resetAccountTraffic(store *db.Store, u model.User) (model.User, error) {
	return resetAccountQuota(store, u, false)
}

func resetAccountQuota(store *db.Store, u model.User, clearSuspension bool) (model.User, error) {
	if ambiguousAccountTarget(u) {
		return u, db.ErrMultiGroupAmbiguous
	}
	if u.PersonalAccessDisabled && len(u.Memberships) == 1 {
		m := u.Memberships[0]
		if _, err := store.UpdateGroupMembership(m.ID, db.MembershipPatch{ResetTraffic: true, ClearSuspension: clearSuspension, ExpectedRevision: &m.Revision}, model.UserActivityLog{}); err != nil {
			return u, err
		}
	} else if clearSuspension {
		if err := store.ResetAndUnsuspendUser(u.ID, u.Username); err != nil {
			return u, err
		}
	} else if err := store.ResetUserTraffic(u.ID); err != nil {
		return u, err
	}
	return store.GetUser(u.ID)
}
func (req batchUsersRequest) skipReason(u model.User) string {
	if ambiguousAccountTarget(u) {
		switch req.Action {
		case "renew", "add_traffic", "reset_traffic", "policy":
			return "multiple_groups"
		}
	}
	if req.Action == "renew" && u.ExpireAt == 0 {
		return "permanent"
	}
	if req.Action == "add_traffic" && u.TrafficLimit == 0 {
		return "unlimited_traffic"
	}
	return ""
}

func (s *Server) batchUsers(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	var req batchUsersRequest
	if !body(w, r, &req) {
		return
	}
	if err := req.validate(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}

	succeeded, failed, skipped := []int64{}, []int64{}, []int64{}
	skipReasons := make(map[int64]string)
	var changes []userSyncChange
	// Bound lock hold time without letting the rest of a batch cross a restore.
	for ids := range slices.Chunk(req.IDs, 100) {
		s.gate.Lock()
		if s.restoreEpoch.Load() != epoch {
			s.gate.Unlock()
			fail(w, http.StatusConflict, "database restored during user request")
			return
		}
		now := time.Now().Unix()
		byID, err := s.store.UsersForBatch(ids)
		if err != nil {
			s.gate.Unlock()
			failed = append(failed, ids...)
			continue
		}
		for _, id := range ids {
			old, ok := byID[id]
			if !ok {
				failed = append(failed, id)
				continue
			}
			if reason := req.skipReason(old); reason != "" {
				skipReasons[id] = reason
				skipped = append(skipped, id)
				continue
			}
			next, err := req.apply(s.store, old, now)
			if err != nil {
				failed = append(failed, id)
				continue
			}
			succeeded = append(succeeded, id)
			if req.Action == "delete" && s.ipGuard != nil {
				s.ipGuard.clearUser(old.ID)
			}
			act, det := describeUserBatchAction(req, old, next)
			uname := next.Username
			if uname == "" {
				uname = old.Username
			}
			s.recordUserActivity(r, old.ID, uname, "admin", act, det)
			oldStatus := model.UserEffectiveStatus(old, old.Memberships, now)
			status := model.UserEffectiveStatus(next, next.Memberships, now)
			if req.Action == "delete" || oldStatus != status || old.Status(now) != next.Status(now) || !reflect.DeepEqual(old.Policy, next.Policy) || !reflect.DeepEqual(old.Memberships, next.Memberships) {
				changes = append(changes, userSyncChange{old: old, next: next, kick: req.Action == "delete" || status != model.MembershipStatusActive})
			}
		}
		s.gate.Unlock()
	}

	if len(changes) > 0 {
		s.goBackground(func() { s.syncUsersBatch(changes, epoch) })
	}
	reply(w, http.StatusOK, map[string]any{
		"succeeded": succeeded, "failed": failed,
		"skipped": skipped, "skip_reasons": skipReasons,
	})
}

func (req batchUsersRequest) apply(store *db.Store, old model.User, now int64) (model.User, error) {
	var patch db.UserPatch
	switch req.Action {
	case "enable", "disable":
		enabled := req.Action == "enable"
		patch.Enabled = &enabled
	case "renew":
		base := time.Unix(max(now, old.ExpireAt), 0).UTC()
		var expiry time.Time
		switch req.Term {
		case "plus30":
			expiry = base.AddDate(0, 0, 30)
		case "plus90":
			expiry = base.AddDate(0, 0, 90)
		case "plusYear":
			expiry = base.AddDate(1, 0, 0)
			if expiry.Month() != base.Month() { // February 29 normalizes to March 1.
				expiry = expiry.AddDate(0, 0, -1)
			}
		}
		expireAt := expiry.Unix()
		if expireAt <= base.Unix() {
			return model.User{}, errors.New("renewed expiry exceeds the supported range")
		}
		patch.ExpireAt = &expireAt
	case "reset_traffic":
		return resetAccountTraffic(store, old)
	case "add_traffic":
		if old.TrafficLimit > math.MaxInt64-req.DeltaBytes {
			return model.User{}, errors.New("traffic limit exceeds the supported range")
		}
		limit := old.TrafficLimit + req.DeltaBytes
		patch.TrafficLimit = &limit
	case "policy":
		patch.Policy = req.Policy
	case "delete":
		return model.User{}, store.DeleteUser(old.ID)
	}
	if err := store.WriteUserPatch(old.ID, patch); err != nil {
		return model.User{}, err
	}
	return store.GetUser(old.ID)
}

type userSyncChange struct {
	old, next model.User
	kick      bool
}

func (s *Server) syncUser(old, next model.User, kick bool, epoch uint64) {
	s.syncUsersBatch([]userSyncChange{{old: old, next: next, kick: kick}}, epoch)
}

func (c userSyncChange) collectTargets(n model.Node, inbounds []model.Inbound, now int64, targets map[db.NodeKernelRef]p.KickUserPayload) {
	c.withSources(now).collect(n, inbounds, targets)
}

type preparedUserChange struct {
	userSyncChange
	before, after []model.EntitlementSource
}

func (change userSyncChange) withSources(now int64) preparedUserChange {
	return preparedUserChange{change, model.UserEntitlementSources(change.old, change.old.Memberships, now), model.UserEntitlementSources(change.next, change.next.Memberships, now)}
}

func (c preparedUserChange) collect(n model.Node, inbounds []model.Inbound, targets map[db.NodeKernelRef]p.KickUserPayload) {
	identityChanged := c.old.ID != 0 && c.next.ID != 0 &&
		(c.old.Username != c.next.Username || c.old.UUID != c.next.UUID || c.old.Password != c.next.Password)
	needsSync := map[string]bool{}
	needsKick := map[string]bool{}
	retained := map[string]bool{}
	for _, in := range inbounds {
		if !in.Enabled {
			continue
		}
		before := c.old.ID != 0 && model.SourcesAllowInbound(c.old, c.before, n, in)
		after := c.next.ID != 0 && model.SourcesAllowInbound(c.next, c.after, n, in)
		if after {
			retained[in.KernelType] = true
		}
		if !before && !after {
			continue
		}
		// Skip untouched node+kernel pairs when authorization and credentials did not change.
		if before == after && !identityChanged {
			continue
		}
		needsSync[in.KernelType] = true
		if ((before && !after) || (identityChanged && before) || (c.kick && !after)) && c.old.ID != 0 && in.KernelType == "singbox" {
			needsKick[in.KernelType] = true
		}
	}
	for kind := range needsSync {
		ref := db.NodeKernelRef{NodeID: n.ID, KernelType: kind}
		payload := targets[ref]
		if needsKick[kind] && (!retained[kind] || identityChanged) {
			payload.UserIDs = append(payload.UserIDs, c.old.ID)
			payload.Identifiers = append(payload.Identifiers, c.old.Username)
		}
		targets[ref] = payload
	}
}

func (s *Server) syncUsersBatch(changes []userSyncChange, epoch uint64) {
	ns, e := s.store.ListNodes()
	if e != nil {
		return
	}
	allInbounds, e := s.store.ListAllInbounds()
	if e != nil {
		return
	}
	inboundsByNode := make(map[int64][]model.Inbound, len(ns))
	for _, in := range allInbounds {
		if in.Enabled {
			inboundsByNode[in.NodeID] = append(inboundsByNode[in.NodeID], in)
		}
	}
	now := time.Now().Unix()
	targets := map[db.NodeKernelRef]p.KickUserPayload{}
	for _, change := range changes {
		if change.next.ID == 0 {
			for _, in := range allInbounds {
				if in.RestrictedRelayID != 0 {
					targets[db.NodeKernelRef{NodeID: in.NodeID, KernelType: in.KernelType}] = p.KickUserPayload{}
				}
			}
			break
		}
	}
	for _, change := range changes {
		prepared := change.withSources(now)
		for _, node := range ns {
			if ins := inboundsByNode[node.ID]; len(ins) > 0 {
				prepared.collect(node, ins, targets)
			}
		}
	}
	s.syncTargets(targets, epoch)
}

// Serialize both kernels for a node while sharing one authorization snapshot.
func (s *Server) syncTargets(targets map[db.NodeKernelRef]p.KickUserPayload, epoch uint64) {
	byNode := map[int64]map[string]bool{}
	for ref := range targets {
		if byNode[ref.NodeID] == nil {
			byNode[ref.NodeID] = map[string]bool{}
		}
		byNode[ref.NodeID][ref.KernelType] = true
	}
	var group errgroup.Group
	group.SetLimit(8)
	for id, kinds := range byNode {
		group.Go(func() error {
			session := s.WS.currentPeer(id)
			if session == nil || session.epoch != epoch || s.restoreEpoch.Load() != epoch {
				return nil
			}
			pl := targets[db.NodeKernelRef{NodeID: id, KernelType: "singbox"}]
			if pl.All || len(pl.UserIDs) > 0 {
				if len(pl.UserIDs) == 1 && len(pl.Identifiers) == 1 {
					pl.UserID, pl.Username = pl.UserIDs[0], pl.Identifiers[0]
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				_, _ = s.WS.sendToPeer(ctx, session, p.KickUser, pl)
				cancel()
			}
			s.syncNodeKinds(id, session, kinds, false)
			return nil
		})
	}
	_ = group.Wait()
}
