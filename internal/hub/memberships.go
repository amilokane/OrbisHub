package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
)

func (s *Server) membershipRoutes(a chi.Router) {
	a.Get("/api/policy-groups/{id}/members", s.listPolicyGroupMembers)
	a.Post("/api/policy-groups/{id}/members/preview", s.previewAddGroupMember)
	a.Post("/api/policy-groups/{id}/members", s.addGroupMember)
	a.Post("/api/policy-groups/{id}/apply/preview", s.previewApplyPolicyGroup)
	a.Post("/api/policy-groups/{id}/preview-access", s.previewPolicyGroupAccess)
	a.Post("/api/policy-groups/{id}/archive", s.archivePolicyGroup)

	a.Get("/api/users/{id}/memberships", s.listUserMemberships)
	a.Post("/api/memberships/{id}/preview", s.previewUpdateMembership)
	a.Put("/api/memberships/{id}", s.updateMembership)
	a.Delete("/api/memberships/{id}", s.leaveMembership)
}

func mapMembershipError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, db.ErrGroupFull):
		fail(w, http.StatusConflict, "group capacity reached")
		return true
	case errors.Is(err, db.ErrAlreadyGroupMember):
		fail(w, http.StatusConflict, "user is already a member of this group")
		return true
	case errors.Is(err, db.ErrGroupArchived):
		fail(w, http.StatusConflict, "policy group is archived")
		return true
	case errors.Is(err, db.ErrRevisionConflict):
		fail(w, http.StatusConflict, "revision conflict: refresh and retry")
		return true
	case errors.Is(err, db.ErrIdempotencyConflict):
		fail(w, http.StatusConflict, "idempotency key reused with different payload")
		return true
	case errors.Is(err, db.ErrGroupHasActiveMembers):
		fail(w, http.StatusConflict, "group has active or historical memberships; archive or migrate members first")
		return true
	case errors.Is(err, db.ErrMultiGroupAmbiguous):
		fail(w, http.StatusConflict, "user belongs to multiple groups; update a specific membership instead")
		return true
	}
	return false
}

type addMemberRequest struct {
	UserID               int64               `json:"user_id"`
	PersonalAccessAction string              `json:"personal_access_action"` // "transfer" | "keep"
	TransferUsage        bool                `json:"transfer_usage"`
	ExpireAt             *int64              `json:"expire_at"`
	GraceUntil           *int64              `json:"grace_until"`
	QuotaUnlimited       *bool               `json:"quota_unlimited"`
	TrafficLimit         *int64              `json:"traffic_limit"`
	ResetDay             *int                `json:"reset_day"`
	Priority             *int                `json:"priority"`
	Policy               *model.AccessPolicy `json:"policy"`
	Note                 string              `json:"note"`
	RequestID            string              `json:"request_id,omitempty"`
}

func (req addMemberRequest) validate() error {
	if req.UserID <= 0 {
		return errors.New("valid user_id is required")
	}
	switch strings.ToLower(strings.TrimSpace(req.PersonalAccessAction)) {
	case "", "transfer", "keep":
	default:
		return errors.New("personal_access_action must be transfer or keep")
	}
	if req.ExpireAt != nil && *req.ExpireAt < 0 {
		return errors.New("expire_at must be non-negative")
	}
	if req.GraceUntil != nil && *req.GraceUntil < 0 {
		return errors.New("grace_until must be non-negative")
	}
	if req.TrafficLimit != nil && *req.TrafficLimit < 0 {
		return errors.New("traffic_limit must be non-negative")
	}
	if req.ResetDay != nil && (*req.ResetDay < 0 || *req.ResetDay > 31) {
		return errors.New("reset_day must be between 0 and 31")
	}
	if req.Priority != nil && (*req.Priority < 1 || *req.Priority > 10000) {
		return errors.New("priority must be between 1 and 10000")
	}
	if req.Policy != nil && !validAccessPolicy(*req.Policy) {
		return errors.New("invalid access policy")
	}
	return nil
}

type updateMembershipRequest struct {
	ExpectedRevision   *int64              `json:"expected_revision"`
	Status             *string             `json:"status"`
	HoldSeat           *bool               `json:"hold_seat"`
	Priority           *int                `json:"priority"`
	ExpireAt           *int64              `json:"expire_at"`
	GraceUntil         *int64              `json:"grace_until"`
	QuotaUnlimited     *bool               `json:"quota_unlimited"`
	TrafficLimit       *int64              `json:"traffic_limit"`
	ResetDay           *int                `json:"reset_day"`
	ResetTraffic       bool                `json:"reset_traffic"`
	Policy             *model.AccessPolicy `json:"policy"`
	ResetPolicyToGroup bool                `json:"reset_policy_to_group"`
	Note               *string             `json:"note"`
	Action             string              `json:"action,omitempty"` // "leave" for previewing removal
}

func (req updateMembershipRequest) validate() error {
	if req.Status != nil && *req.Status != model.MembershipStatusActive && *req.Status != model.MembershipStatusSuspended {
		return errors.New("status must be active or suspended")
	}
	if req.Priority != nil && (*req.Priority < 1 || *req.Priority > 10000) {
		return errors.New("priority must be between 1 and 10000")
	}
	if req.ExpireAt != nil && *req.ExpireAt < 0 {
		return errors.New("expire_at must be non-negative")
	}
	if req.GraceUntil != nil && *req.GraceUntil < 0 {
		return errors.New("grace_until must be non-negative")
	}
	if req.TrafficLimit != nil && *req.TrafficLimit < 0 {
		return errors.New("traffic_limit must be non-negative")
	}
	if req.ResetDay != nil && (*req.ResetDay < 0 || *req.ResetDay > 31) {
		return errors.New("reset_day must be between 0 and 31")
	}
	if req.Policy != nil && !validAccessPolicy(*req.Policy) {
		return errors.New("invalid access policy")
	}
	return nil
}

type previewInventory struct {
	nodes    []model.Node
	nodeByID map[int64]model.Node
	inbounds []model.Inbound
	exts     []model.ExternalNode
	relays   []model.Relay
}

func (s *Server) loadPreviewInventory(now time.Time) (previewInventory, error) {
	inv := previewInventory{nodeByID: make(map[int64]model.Node)}
	ns, err := s.store.SubscriptionNodes()
	if err != nil {
		return inv, err
	}
	for _, n := range ns {
		if n.Enabled && (n.ExpireAt == nil || n.ExpireAt.After(now)) && (n.TrafficLimit == 0 || n.TrafficUsed < n.TrafficLimit) {
			inv.nodes = append(inv.nodes, n)
			inv.nodeByID[n.ID] = n
		}
	}
	inv.inbounds, err = s.store.SubscriptionInbounds()
	if err != nil {
		return inv, err
	}
	inv.exts, err = s.store.SubscriptionExternalNodes(model.AccessPolicy{ExternalMode: "all"})
	if err != nil {
		return inv, err
	}
	inv.relays, err = s.store.SubscriptionRelays()
	if err != nil {
		return inv, err
	}
	return inv, nil
}

func sourceLabel(src model.EntitlementSource) string {
	if src.Kind == "personal" {
		return "personal"
	}
	if src.GroupName != "" {
		return src.GroupName
	}
	return fmt.Sprintf("group#%d", src.GroupID)
}

func evaluateInventoryForUser(inv previewInventory, u model.User, memberships []model.GroupMembership, nowUnix int64) (
	items []model.ResourcePreviewItem,
	keySet map[string]model.ResourcePreviewItem,
	duplicates []model.DuplicateRoutePreview,
) {
	keySet = make(map[string]model.ResourcePreviewItem)
	if model.UserEffectiveStatus(u, memberships, nowUnix) != model.MembershipStatusActive {
		return []model.ResourcePreviewItem{}, keySet, []model.DuplicateRoutePreview{}
	}
	managedAllowed := make(map[int64]bool)
	extAllowed := make(map[int64]bool)
	sources := model.UserEntitlementSources(u, memberships, nowUnix)

	for _, in := range inv.inbounds {
		n, ok := inv.nodeByID[in.NodeID]
		if !ok || !in.Enabled {
			continue
		}
		matched := model.MatchingSourcesForInbound(u, memberships, n, in, nowUnix)
		if len(matched) == 0 {
			continue
		}
		managedAllowed[in.ID] = true
		labels := make([]string, 0, len(matched))
		for _, src := range matched {
			labels = append(labels, sourceLabel(src))
		}
		item := model.ResourcePreviewItem{
			Type:              "inbound",
			ID:                in.ID,
			NodeID:            n.ID,
			NodeName:          n.Name,
			Name:              in.Name,
			Protocol:          in.Protocol,
			Sources:           labels,
			AttributionSource: labels[0],
		}
		if item.Name == "" {
			item.Name = n.Name + "-" + in.Protocol
		}
		key := fmt.Sprintf("inbound:%d", in.ID)
		keySet[key] = item
		items = append(items, item)
		if len(matched) > 1 {
			duplicates = append(duplicates, model.DuplicateRoutePreview{
				InboundID:         in.ID,
				NodeID:            n.ID,
				NodeName:          n.Name,
				InboundName:       item.Name,
				Protocol:          in.Protocol,
				MatchedSources:    labels,
				AttributionSource: labels[0],
			})
		}
	}
	for _, ext := range inv.exts {
		if ext.Alias != "" {
			ext.Name = ext.Alias
		}
		var matched []string
		for _, src := range sources {
			if model.SourceAllowsExternal(u, src, ext) {
				matched = append(matched, sourceLabel(src))
			}
		}
		if len(matched) == 0 {
			continue
		}
		extAllowed[ext.ID] = true
		item := model.ResourcePreviewItem{
			Type:              "external",
			ID:                ext.ID,
			Name:              ext.Name,
			Protocol:          ext.Protocol,
			Sources:           matched,
			AttributionSource: matched[0],
		}
		keySet[fmt.Sprintf("external:%d", ext.ID)] = item
		items = append(items, item)
	}
	for _, r := range inv.relays {
		if !r.Enabled || !managedAllowed[r.EntryInboundID] || !model.UserAllowsRelay(u, memberships, r, nowUnix) {
			continue
		}
		exitOK := false
		switch {
		case r.ExitType == "inbound" && r.ExitInboundID != nil:
			exitOK = managedAllowed[*r.ExitInboundID]
		case r.ExitType == "external" && r.ExitExternalID != nil:
			exitOK = extAllowed[*r.ExitExternalID]
		}
		if !exitOK {
			continue
		}
		item := model.ResourcePreviewItem{
			Type: "relay",
			ID:   r.ID,
			Name: r.Name,
		}
		keySet[fmt.Sprintf("relay:%d", r.ID)] = item
		items = append(items, item)
	}
	if items == nil {
		items = []model.ResourcePreviewItem{}
	}
	if duplicates == nil {
		duplicates = []model.DuplicateRoutePreview{}
	}
	return items, keySet, duplicates
}

func buildMembershipDiffPreview(
	inv previewInventory,
	beforeUser model.User,
	beforeMemberships []model.GroupMembership,
	afterUser model.User,
	afterMemberships []model.GroupMembership,
	group *model.PolicyGroup,
	personalAction string,
	nowUnix int64,
) model.MembershipChangePreview {
	_, beforeMap, _ := evaluateInventoryForUser(inv, beforeUser, beforeMemberships, nowUnix)
	afterItems, afterMap, duplicates := evaluateInventoryForUser(inv, afterUser, afterMemberships, nowUnix)

	added := []model.ResourcePreviewItem{}
	removed := []model.ResourcePreviewItem{}
	affectedNodes := []int64{}
	seenNode := make(map[int64]bool)

	for k, item := range afterMap {
		if _, existed := beforeMap[k]; !existed {
			added = append(added, item)
			if item.NodeID > 0 && !seenNode[item.NodeID] {
				seenNode[item.NodeID] = true
				affectedNodes = append(affectedNodes, item.NodeID)
			}
		}
	}
	for k, item := range beforeMap {
		if _, exists := afterMap[k]; !exists {
			removed = append(removed, item)
			if item.NodeID > 0 && !seenNode[item.NodeID] {
				seenNode[item.NodeID] = true
				affectedNodes = append(affectedNodes, item.NodeID)
			}
		}
	}
	slices.Sort(affectedNodes)

	preview := model.MembershipChangePreview{
		UserID:               beforeUser.ID,
		Username:             beforeUser.Username,
		HasPersonalAccess:    beforeUser.HasPersonalAccess(),
		PersonalAccessAction: personalAction,
		Sources:              model.UserEntitlementSources(afterUser, afterMemberships, nowUnix),
		BeforeCount:          len(beforeMap),
		AfterCount:           len(afterMap),
		AddedResources:       added,
		RemovedResources:     removed,
		EffectiveResources:   afterItems,
		DuplicateRoutes:      duplicates,
		AffectedNodeIDs:      affectedNodes,
	}
	if group != nil {
		preview.GroupID = group.ID
		preview.GroupName = group.Name
		preview.MaxMembers = group.MaxMembers
		preview.OccupiedSeats = group.OccupiedSeats
		if group.MaxMembers > 0 {
			preview.RemainingSeats = max(0, group.MaxMembers-group.OccupiedSeats)
			preview.GroupFull = group.OccupiedSeats >= group.MaxMembers
		}
	}
	return preview
}

func (s *Server) listPolicyGroupMembers(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid policy group id")
		return
	}
	if _, err := s.store.GetPolicyGroup(id); err != nil {
		result(w, nil, err)
		return
	}
	includeLeft := r.URL.Query().Get("include_left") == "1"
	members, err := s.store.ListPolicyGroupMembers(id, includeLeft)
	result(w, members, err)
}

func (s *Server) listUserMemberships(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid user id")
		return
	}
	u, err := s.store.GetUser(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	includeLeft := r.URL.Query().Get("include_left") == "1"
	memberships, err := s.store.ListUserMemberships(id, includeLeft)
	if err != nil {
		result(w, nil, err)
		return
	}
	now := time.Now()
	inv, err := s.loadPreviewInventory(now)
	if err != nil {
		result(w, nil, err)
		return
	}
	items, _, duplicates := evaluateInventoryForUser(inv, u, u.Memberships, now.Unix())
	reply(w, http.StatusOK, map[string]any{
		"user_id":                 u.ID,
		"username":                u.Username,
		"effective_status":        u.EffectiveStatus,
		"personal_access_enabled": u.HasPersonalAccess(),
		"sources":                 model.UserEntitlementSources(u, u.Memberships, now.Unix()),
		"memberships":             memberships,
		"effective_resources":     items,
		"duplicate_routes":        duplicates,
	})
}

func (s *Server) previewAddGroupMember(w http.ResponseWriter, r *http.Request) {
	groupID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || groupID <= 0 {
		fail(w, http.StatusBadRequest, "invalid policy group id")
		return
	}
	var req addMemberRequest
	if !body(w, r, &req) {
		return
	}
	if err := req.validate(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	g, err := s.store.GetPolicyGroup(groupID)
	if err != nil {
		result(w, nil, err)
		return
	}
	u, err := s.store.GetUser(req.UserID)
	if err != nil {
		result(w, nil, err)
		return
	}
	now := time.Now()
	nowUnix := now.Unix()
	inv, err := s.loadPreviewInventory(now)
	if err != nil {
		result(w, nil, err)
		return
	}

	already := false
	for _, m := range u.Memberships {
		if m.GroupID == groupID && m.Status != model.MembershipStatusLeft {
			already = true
			break
		}
	}

	action := strings.ToLower(strings.TrimSpace(req.PersonalAccessAction))
	if action == "" {
		action = "transfer"
	}
	afterUser := u
	if u.HasPersonalAccess() && action == "transfer" {
		afterUser.PersonalAccessDisabled = true
	}

	afterMemberships := slices.Clone(u.Memberships)
	if !already {
		pol := g.Policy
		if req.Policy != nil {
			pol = *req.Policy
		}
		limit := g.TrafficLimit
		unlimited := g.TrafficLimit == 0
		if req.QuotaUnlimited != nil {
			unlimited = *req.QuotaUnlimited
			if unlimited {
				limit = 0
			}
		}
		if req.TrafficLimit != nil {
			limit = *req.TrafficLimit
			if req.QuotaUnlimited == nil {
				unlimited = limit == 0
			}
		}
		exp := int64(0)
		if req.ExpireAt != nil {
			exp = *req.ExpireAt
		}
		grace := int64(0)
		if req.GraceUntil != nil {
			grace = *req.GraceUntil
		} else if exp > 0 && g.GraceDays > 0 {
			grace = exp + int64(g.GraceDays)*86400
		}
		prio := 100
		if req.Priority != nil {
			prio = *req.Priority
		}
		var initUsed, initUp, initDown int64
		if u.HasPersonalAccess() && action == "transfer" && req.TransferUsage {
			initUsed, initUp, initDown = u.TrafficUsed, u.UploadUsed, u.DownloadUsed
		}
		afterMemberships = append(afterMemberships, model.GroupMembership{
			ID:             999999999,
			UserID:         u.ID,
			Username:       u.Username,
			GroupID:        g.ID,
			GroupName:      g.Name,
			GroupColor:     g.Color,
			Source:         model.MembershipSourceGroup,
			Status:         model.MembershipStatusActive,
			OccupiesSeat:   true,
			HoldSeat:       true,
			Priority:       prio,
			StartedAt:      nowUnix,
			ExpireAt:       exp,
			GraceUntil:     grace,
			TrafficMode:    model.TrafficModeFixed,
			QuotaSource:    model.QuotaSourceMembership,
			QuotaUnlimited: unlimited,
			TrafficLimit:   limit,
			TrafficUsed:    initUsed,
			UploadUsed:     initUp,
			DownloadUsed:   initDown,
			ResetDay:       g.ResetDay,
			Policy:         pol,
		})
	}

	preview := buildMembershipDiffPreview(inv, u, u.Memberships, afterUser, afterMemberships, &g, action, nowUnix)
	preview.AlreadyMember = already
	reply(w, http.StatusOK, preview)
}

func (s *Server) addGroupMember(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	groupID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || groupID <= 0 {
		fail(w, http.StatusBadRequest, "invalid policy group id")
		return
	}
	var raw json.RawMessage
	if !body(w, r, &raw) {
		return
	}
	var req addMemberRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		fail(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if err := req.validate(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}

	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idemKey == "" {
		idemKey = strings.TrimSpace(req.RequestID)
	}
	fingerprint := ""
	if idemKey != "" {
		canon, _ := json.Marshal(struct {
			GroupID int64 `json:"group_id"`
			addMemberRequest
		}{GroupID: groupID, addMemberRequest: req})
		sum := sha256.Sum256(canon)
		fingerprint = hex.EncodeToString(sum[:])
	}

	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	oldUser, err := s.store.GetUser(req.UserID)
	if err != nil {
		result(w, nil, err)
		return
	}
	g, err := s.store.GetPolicyGroup(groupID)
	if err != nil {
		result(w, nil, err)
		return
	}
	activity := s.userActivity(r, "admin", "group_member_add", fmt.Sprintf("added to group %s (#%d)", g.Name, g.ID))
	m, replayed, err := s.store.AddGroupMember(db.AddGroupMemberInput{
		GroupID:              groupID,
		UserID:               req.UserID,
		PersonalAccessAction: req.PersonalAccessAction,
		TransferUsage:        req.TransferUsage,
		ExpireAt:             req.ExpireAt,
		GraceUntil:           req.GraceUntil,
		QuotaUnlimited:       req.QuotaUnlimited,
		TrafficLimit:         req.TrafficLimit,
		ResetDay:             req.ResetDay,
		Priority:             req.Priority,
		Policy:               req.Policy,
		Note:                 req.Note,
		IdempotencyKey:       idemKey,
		Fingerprint:          fingerprint,
		Activity:             activity,
	})
	if err != nil {
		if mapMembershipError(w, err) {
			return
		}
		result(w, nil, err)
		return
	}
	if !replayed {
		nextUser, uerr := s.store.GetUser(req.UserID)
		if uerr == nil {
			s.goBackground(func() { s.syncUser(oldUser, nextUser, false, epoch) })
		}
		reply(w, http.StatusCreated, m)
		return
	}
	reply(w, http.StatusOK, m)
}

func (s *Server) previewUpdateMembership(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid membership id")
		return
	}
	var req updateMembershipRequest
	if !optionalBody(w, r, &req) {
		return
	}
	if err := req.validate(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	cur, err := s.store.GetGroupMembership(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	u, err := s.store.GetUser(cur.UserID)
	if err != nil {
		result(w, nil, err)
		return
	}
	g, err := s.store.GetPolicyGroup(cur.GroupID)
	if err != nil {
		result(w, nil, err)
		return
	}
	now := time.Now()
	nowUnix := now.Unix()
	inv, err := s.loadPreviewInventory(now)
	if err != nil {
		result(w, nil, err)
		return
	}
	afterMemberships := make([]model.GroupMembership, 0, len(u.Memberships))
	for _, m := range u.Memberships {
		if m.ID != id {
			afterMemberships = append(afterMemberships, m)
			continue
		}
		if req.Action == "leave" {
			m.Status = model.MembershipStatusLeft
			afterMemberships = append(afterMemberships, m)
			continue
		}
		if req.Status != nil {
			m.Status = *req.Status
		}
		if req.HoldSeat != nil {
			m.HoldSeat = *req.HoldSeat
		}
		if req.Priority != nil {
			m.Priority = *req.Priority
		}
		if req.ExpireAt != nil {
			m.ExpireAt = *req.ExpireAt
			if req.GraceUntil == nil {
				if m.ExpireAt > 0 && g.GraceDays > 0 {
					m.GraceUntil = m.ExpireAt + int64(g.GraceDays)*86400
				} else {
					m.GraceUntil = 0
				}
			}
		}
		if req.GraceUntil != nil {
			m.GraceUntil = *req.GraceUntil
		}
		if req.QuotaUnlimited != nil {
			m.QuotaUnlimited = *req.QuotaUnlimited
			if m.QuotaUnlimited {
				m.TrafficLimit = 0
			}
		}
		if req.TrafficLimit != nil {
			m.TrafficLimit = *req.TrafficLimit
			if req.QuotaUnlimited == nil {
				m.QuotaUnlimited = m.TrafficLimit == 0
			}
		}
		if req.ResetTraffic {
			m.TrafficUsed, m.UploadUsed, m.DownloadUsed = 0, 0, 0
		}
		if req.ResetPolicyToGroup {
			m.Policy = g.Policy
		} else if req.Policy != nil {
			m.Policy = *req.Policy
		}
		afterMemberships = append(afterMemberships, m)
	}
	afterUser := u
	if cur.QuotaSource == model.QuotaSourceLegacyUser {
		for _, m := range afterMemberships {
			if m.ID == id {
				afterUser.ExpireAt = m.ExpireAt
				afterUser.TrafficLimit = m.TrafficLimit
				if m.QuotaUnlimited {
					afterUser.TrafficLimit = 0
				}
				if req.ResetTraffic {
					afterUser.TrafficUsed, afterUser.UploadUsed, afterUser.DownloadUsed = 0, 0, 0
				}
				break
			}
		}
	}
	preview := buildMembershipDiffPreview(inv, u, u.Memberships, afterUser, afterMemberships, &g, "", nowUnix)
	preview.CurrentRevision = cur.Revision
	reply(w, http.StatusOK, preview)
}

func (s *Server) updateMembership(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid membership id")
		return
	}
	var req updateMembershipRequest
	if !body(w, r, &req) {
		return
	}
	if err := req.validate(); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	cur, err := s.store.GetGroupMembership(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	oldUser, err := s.store.GetUser(cur.UserID)
	if err != nil {
		result(w, nil, err)
		return
	}
	activity := s.userActivity(r, "admin", "group_member_update", fmt.Sprintf("updated membership #%d in group %s", cur.ID, cur.GroupName))
	updated, err := s.store.UpdateGroupMembership(id, db.MembershipPatch{
		ExpectedRevision:   req.ExpectedRevision,
		Status:             req.Status,
		HoldSeat:           req.HoldSeat,
		Priority:           req.Priority,
		ExpireAt:           req.ExpireAt,
		GraceUntil:         req.GraceUntil,
		QuotaUnlimited:     req.QuotaUnlimited,
		TrafficLimit:       req.TrafficLimit,
		ResetDay:           req.ResetDay,
		ResetTraffic:       req.ResetTraffic,
		Policy:             req.Policy,
		ResetPolicyToGroup: req.ResetPolicyToGroup,
		Note:               req.Note,
	}, activity)
	if err != nil {
		if mapMembershipError(w, err) {
			return
		}
		result(w, nil, err)
		return
	}
	nextUser, uerr := s.store.GetUser(cur.UserID)
	if uerr == nil {
		s.goBackground(func() { s.syncUser(oldUser, nextUser, false, epoch) })
	}
	reply(w, http.StatusOK, updated)
}

func (s *Server) leaveMembership(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid membership id")
		return
	}
	var expectedRev *int64
	if raw := r.URL.Query().Get("expected_revision"); raw != "" {
		rev, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || rev < 1 {
			fail(w, http.StatusBadRequest, "invalid expected_revision")
			return
		}
		expectedRev = &rev
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	cur, err := s.store.GetGroupMembership(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	oldUser, err := s.store.GetUser(cur.UserID)
	if err != nil {
		result(w, nil, err)
		return
	}
	activity := s.userActivity(r, "admin", "group_member_leave", fmt.Sprintf("removed from group %s (#%d)", cur.GroupName, cur.GroupID))
	left, err := s.store.LeaveGroupMembership(id, expectedRev, activity)
	if err != nil {
		if mapMembershipError(w, err) {
			return
		}
		result(w, nil, err)
		return
	}
	nextUser, uerr := s.store.GetUser(cur.UserID)
	if uerr == nil {
		s.goBackground(func() { s.syncUser(oldUser, nextUser, false, epoch) })
	}
	reply(w, http.StatusOK, left)
}

func (s *Server) archivePolicyGroup(w http.ResponseWriter, r *http.Request) {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid policy group id")
		return
	}
	var in struct {
		Archived bool `json:"archived"`
	}
	in.Archived = true
	if !optionalBody(w, r, &in) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return
	}
	g, err := s.store.ArchivePolicyGroup(id, in.Archived)
	result(w, g, err)
}

func (s *Server) previewPolicyGroupAccess(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid policy group id")
		return
	}
	var override struct {
		Policy *model.AccessPolicy `json:"policy"`
	}
	if !optionalBody(w, r, &override) {
		return
	}
	g, err := s.store.GetPolicyGroup(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	pol := g.Policy
	if override.Policy != nil {
		if !validAccessPolicy(*override.Policy) {
			fail(w, http.StatusBadRequest, "invalid access policy")
			return
		}
		pol = *override.Policy
	}
	now := time.Now()
	inv, err := s.loadPreviewInventory(now)
	if err != nil {
		result(w, nil, err)
		return
	}
	sampleUser := model.User{
		ID:                     0,
		Username:               "sample-member",
		Enabled:                true,
		PersonalAccessDisabled: true,
	}
	sampleMemberships := []model.GroupMembership{{
		ID:             1,
		GroupID:        g.ID,
		GroupName:      g.Name,
		Status:         model.MembershipStatusActive,
		QuotaSource:    model.QuotaSourceMembership,
		QuotaUnlimited: true,
		Policy:         pol,
	}}
	items, _, _ := evaluateInventoryForUser(inv, sampleUser, sampleMemberships, now.Unix())
	managed, ext, relays := 0, 0, 0
	for _, item := range items {
		switch item.Type {
		case "inbound":
			managed++
		case "external":
			ext++
		case "relay":
			relays++
		}
	}
	reply(w, http.StatusOK, map[string]any{
		"group_id":       g.ID,
		"group_name":     g.Name,
		"managed_count":  managed,
		"external_count": ext,
		"relay_count":    relays,
		"total_count":    len(items),
		"resources":      items,
	})
}

func (s *Server) previewApplyPolicyGroup(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid policy group id")
		return
	}
	var in struct {
		Scope        string `json:"scope"` // "inherited" | "all"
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
	g, err := s.store.GetPolicyGroup(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	members, err := s.store.ListPolicyGroupMembers(id, false)
	if err != nil {
		result(w, nil, err)
		return
	}
	now := time.Now()
	nowUnix := now.Unix()
	inv, err := s.loadPreviewInventory(now)
	if err != nil {
		result(w, nil, err)
		return
	}
	sampleUser := model.User{Enabled: true, PersonalAccessDisabled: true}
	sampleItems, _, _ := evaluateInventoryForUser(inv, sampleUser, []model.GroupMembership{{
		ID: 1, GroupID: g.ID, GroupName: g.Name, Status: model.MembershipStatusActive,
		QuotaSource: model.QuotaSourceMembership, QuotaUnlimited: true, Policy: g.Policy,
	}}, nowUnix)
	sampleManaged, sampleExt, sampleRelay := 0, 0, 0
	for _, it := range sampleItems {
		switch it.Type {
		case "inbound":
			sampleManaged++
		case "external":
			sampleExt++
		case "relay":
			sampleRelay++
		}
	}

	userIDs := make([]int64, 0, len(members))
	for _, m := range members {
		userIDs = append(userIDs, m.UserID)
	}
	usersByID := map[int64]model.User{}
	if len(userIDs) > 0 {
		usersByID, err = s.store.UsersForBatch(userIDs)
		if err != nil {
			result(w, nil, err)
			return
		}
	}

	preview := model.GroupApplyPreview{
		GroupID:            g.ID,
		GroupName:          g.Name,
		Scope:              in.Scope,
		IncludeQuota:       in.IncludeQuota,
		TotalMembers:       len(members),
		MemberDiffs:        make([]model.GroupApplyMemberDiff, 0, len(members)),
		SampleManagedCount: sampleManaged,
		SampleExtCount:     sampleExt,
		SampleRelayCount:   sampleRelay,
	}
	for _, m := range members {
		willPol := in.Scope == "all" || !m.PolicyCustomized
		willQuota := in.IncludeQuota && (in.Scope == "all" || !m.QuotaCustomized)
		if willPol || willQuota {
			preview.AffectedMembers++
		} else {
			preview.SkippedOverrides++
		}
		u := usersByID[m.UserID]
		_, beforeMap, _ := evaluateInventoryForUser(inv, u, u.Memberships, nowUnix)
		afterMemberships := slices.Clone(u.Memberships)
		for i := range afterMemberships {
			if afterMemberships[i].ID == m.ID {
				if willPol {
					afterMemberships[i].Policy = g.Policy
				}
				if willQuota {
					afterMemberships[i].QuotaUnlimited = g.TrafficLimit == 0
					afterMemberships[i].TrafficLimit = g.TrafficLimit
					afterMemberships[i].ResetDay = g.ResetDay
				}
			}
		}
		_, afterMap, _ := evaluateInventoryForUser(inv, u, afterMemberships, nowUnix)
		preview.MemberDiffs = append(preview.MemberDiffs, model.GroupApplyMemberDiff{
			MembershipID:     m.ID,
			UserID:           m.UserID,
			Username:         m.Username,
			PolicyCustomized: m.PolicyCustomized,
			QuotaCustomized:  m.QuotaCustomized,
			WillUpdatePolicy: willPol,
			WillUpdateQuota:  willQuota,
			BeforeCount:      len(beforeMap),
			AfterCount:       len(afterMap),
		})
	}
	reply(w, http.StatusOK, preview)
}
