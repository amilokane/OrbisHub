package model

import (
	"math"
	"slices"
	"sort"
	"time"
)

const (
	MembershipSourceLegacyCompat = "legacy_compat"
	MembershipSourceGroup        = "group"
	MembershipSourceInvite       = "invite"

	MembershipStatusActive         = "active"
	MembershipStatusGrace          = "grace"
	MembershipStatusSuspended      = "suspended"
	MembershipStatusPendingPayment = "pending_payment"
	MembershipStatusExpired        = "expired"
	MembershipStatusExhausted      = "exhausted"
	MembershipStatusDisabled       = "disabled"
	MembershipStatusLeft           = "left"

	QuotaSourceLegacyUser = "legacy_user"
	QuotaSourceMembership = "membership"

	TrafficModeFixed = "fixed"
)

type GroupMembership struct {
	ID               int64        `json:"id"`
	UserID           int64        `json:"user_id"`
	Username         string       `json:"username,omitempty"`
	GroupID          int64        `json:"group_id"`
	GroupName        string       `json:"group_name,omitempty"`
	GroupColor       string       `json:"group_color,omitempty"`
	Source           string       `json:"source"`
	Status           string       `json:"status"`
	EffectiveStatus  string       `json:"effective_status,omitempty"`
	OccupiesSeat     bool         `json:"occupies_seat"`
	HoldSeat         bool         `json:"hold_seat"`
	Priority         int          `json:"priority"`
	StartedAt        int64        `json:"started_at"`
	ExpireAt         int64        `json:"expire_at"`
	GraceUntil       int64        `json:"grace_until"`
	TrafficMode      string       `json:"traffic_mode"`
	QuotaSource      string       `json:"quota_source"`
	QuotaUnlimited   bool         `json:"quota_unlimited"`
	TrafficLimit     int64        `json:"traffic_limit"`
	PackRemaining    int64        `json:"pack_remaining,omitempty"`
	TrafficUsed      int64        `json:"traffic_used"`
	UploadUsed       int64        `json:"upload_used"`
	DownloadUsed     int64        `json:"download_used"`
	ResetDay         int          `json:"reset_day"`
	LastResetAt      *time.Time   `json:"last_reset_at"`
	Policy           AccessPolicy `json:"policy"`
	PolicyCustomized bool         `json:"policy_customized"`
	QuotaCustomized  bool         `json:"quota_customized"`
	PriceSnapshot    string       `json:"price_snapshot,omitempty"`
	Note             string       `json:"note,omitempty"`
	Revision         int64        `json:"revision"`
	LeftAt           int64        `json:"left_at,omitempty"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`
}

// EntitlementSource represents one evaluated authorization/quota source for a user:
// either the personal account grant (MembershipID == 0) or a specific GroupMembership.
type EntitlementSource struct {
	CreatedAt      time.Time    `json:"-"` // Bound delayed attribution to the lifetime of the grant.
	MembershipID   int64        `json:"membership_id"`
	GroupID        int64        `json:"group_id"`
	GroupName      string       `json:"group_name,omitempty"`
	NodeQuotaID    int64        `json:"node_quota_id,omitempty"`
	NodeID         int64        `json:"node_id,omitempty"`
	NodeName       string       `json:"node_name,omitempty"`
	Kind           string       `json:"kind"` // "personal" | "group" | "node_quota"
	Source         string       `json:"source"`
	Status         string       `json:"status"`
	Usable         bool         `json:"usable"`
	Priority       int          `json:"priority"`
	ExpireAt       int64        `json:"expire_at"`
	GraceUntil     int64        `json:"grace_until"`
	QuotaSource    string       `json:"quota_source"`
	QuotaUnlimited bool         `json:"quota_unlimited"`
	TrafficLimit   int64        `json:"traffic_limit"`
	TrafficUsed    int64        `json:"traffic_used"`
	UploadUsed     int64        `json:"upload_used"`
	DownloadUsed   int64        `json:"download_used"`
	ResetDay       int          `json:"reset_day"`
	Policy         AccessPolicy `json:"policy"`
}

type EntitlementInterval struct {
	ID            int64     `json:"id"`
	UserID        int64     `json:"user_id"`
	MembershipID  *int64    `json:"membership_id,omitempty"`
	GroupID       *int64    `json:"group_id,omitempty"`
	NodeID        int64     `json:"node_id"`
	InboundID     int64     `json:"inbound_id"`
	Priority      int       `json:"priority"`
	EffectiveFrom int64     `json:"effective_from"`
	EffectiveTo   int64     `json:"effective_to"`
	Reason        string    `json:"reason,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type TrafficLedgerEntry struct {
	ID              int64     `json:"id"`
	NodeID          int64     `json:"node_id"`
	Stream          string    `json:"stream,omitempty"`
	Sequence        int64     `json:"sequence,omitempty"`
	EntryIndex      int       `json:"entry_index"`
	BucketKind      string    `json:"bucket_kind"`
	UserID          int64     `json:"user_id"`
	MembershipID    *int64    `json:"membership_id,omitempty"`
	GroupID         *int64    `json:"group_id,omitempty"`
	InboundID       int64     `json:"inbound_id"`
	CollectedAtNs   int64     `json:"collected_at_ns"`
	Multiplier      float64   `json:"multiplier"`
	RawUpload       int64     `json:"raw_upload"`
	RawDownload     int64     `json:"raw_download"`
	BilledUpload    int64     `json:"billed_upload"`
	BilledDownload  int64     `json:"billed_download"`
	SwitchReason    string    `json:"switch_reason,omitempty"`
	ReconcileStatus string    `json:"reconcile_status"`
	CreatedAt       time.Time `json:"created_at"`
}

type ResourcePreviewItem struct {
	Type              string   `json:"type"` // "inbound" | "external" | "relay"
	ID                int64    `json:"id"`
	NodeID            int64    `json:"node_id,omitempty"`
	NodeName          string   `json:"node_name,omitempty"`
	Name              string   `json:"name"`
	Protocol          string   `json:"protocol,omitempty"`
	Sources           []string `json:"sources,omitempty"`
	AttributionSource string   `json:"attribution_source,omitempty"`
}

type DuplicateRoutePreview struct {
	InboundID         int64    `json:"inbound_id"`
	NodeID            int64    `json:"node_id"`
	NodeName          string   `json:"node_name"`
	InboundName       string   `json:"inbound_name"`
	Protocol          string   `json:"protocol"`
	MatchedSources    []string `json:"matched_sources"`
	AttributionSource string   `json:"attribution_source"`
}

type MembershipChangePreview struct {
	UserID               int64                   `json:"user_id"`
	Username             string                  `json:"username"`
	GroupID              int64                   `json:"group_id,omitempty"`
	GroupName            string                  `json:"group_name,omitempty"`
	AlreadyMember        bool                    `json:"already_member,omitempty"`
	HasPersonalAccess    bool                    `json:"has_personal_access"`
	PersonalAccessAction string                  `json:"personal_access_action,omitempty"`
	MaxMembers           int                     `json:"max_members"`
	OccupiedSeats        int                     `json:"occupied_seats"`
	RemainingSeats       int                     `json:"remaining_seats"`
	GroupFull            bool                    `json:"group_full"`
	CurrentRevision      int64                   `json:"current_revision,omitempty"`
	Sources              []EntitlementSource     `json:"sources"`
	BeforeCount          int                     `json:"before_count"`
	AfterCount           int                     `json:"after_count"`
	AddedResources       []ResourcePreviewItem   `json:"added_resources"`
	RemovedResources     []ResourcePreviewItem   `json:"removed_resources"`
	EffectiveResources   []ResourcePreviewItem   `json:"effective_resources"`
	DuplicateRoutes      []DuplicateRoutePreview `json:"duplicate_routes"`
	AffectedNodeIDs      []int64                 `json:"affected_node_ids"`
}

type GroupApplyMemberDiff struct {
	MembershipID     int64  `json:"membership_id"`
	UserID           int64  `json:"user_id"`
	Username         string `json:"username"`
	PolicyCustomized bool   `json:"policy_customized"`
	QuotaCustomized  bool   `json:"quota_customized"`
	WillUpdatePolicy bool   `json:"will_update_policy"`
	WillUpdateQuota  bool   `json:"will_update_quota"`
	BeforeCount      int    `json:"before_count"`
	AfterCount       int    `json:"after_count"`
}

type GroupApplyPreview struct {
	GroupID            int64                  `json:"group_id"`
	GroupName          string                 `json:"group_name"`
	Scope              string                 `json:"scope"`
	IncludeQuota       bool                   `json:"include_quota"`
	TotalMembers       int                    `json:"total_members"`
	AffectedMembers    int                    `json:"affected_members"`
	SkippedOverrides   int                    `json:"skipped_overrides"`
	MemberDiffs        []GroupApplyMemberDiff `json:"member_diffs"`
	SampleManagedCount int                    `json:"sample_managed_count"`
	SampleExtCount     int                    `json:"sample_external_count"`
	SampleRelayCount   int                    `json:"sample_relay_count"`
}

// EffectiveQuota returns (unlimited, limit, used, upload, download) for a membership,
// resolving legacy_user single-source metering transparently.
func (m GroupMembership) EffectiveQuota(u User) (unlimited bool, limit, used, up, down int64) {
	if m.QuotaSource == QuotaSourceLegacyUser {
		return u.TrafficLimit == 0, u.TrafficLimit, u.TrafficUsed, u.UploadUsed, u.DownloadUsed
	}
	limit = m.TrafficLimit
	if !m.QuotaUnlimited && limit > 0 && m.PackRemaining > 0 {
		limit = max(limit, m.TrafficUsed)
		limit += min(m.PackRemaining, math.MaxInt64-limit)
	}
	return m.QuotaUnlimited, limit, m.TrafficUsed, m.UploadUsed, m.DownloadUsed
}

// MembershipEffectiveStatus evaluates a single membership's live state at unix time `now`.
func MembershipEffectiveStatus(u User, m GroupMembership, now int64) string {
	if m.Status == MembershipStatusLeft {
		return MembershipStatusLeft
	}
	if !u.Enabled {
		return MembershipStatusDisabled
	}
	if u.SuspendedUntil > now {
		return MembershipStatusSuspended
	}
	switch m.Status {
	case MembershipStatusPendingPayment:
		return MembershipStatusPendingPayment
	case MembershipStatusSuspended:
		return MembershipStatusSuspended
	}
	inGrace := false
	if m.ExpireAt > 0 && m.ExpireAt <= now {
		if m.GraceUntil > now {
			inGrace = true
		} else {
			return MembershipStatusExpired
		}
	}
	unlimited, limit, used, _, _ := m.EffectiveQuota(u)
	if !unlimited && (limit <= 0 || used >= limit) {
		return MembershipStatusExhausted
	}
	if inGrace {
		return MembershipStatusGrace
	}
	return MembershipStatusActive
}

// MembershipOccupiesSeat determines whether a membership currently holds a seat at `now`.
// Pending payment, active, grace, exhausted, and suspended-with-hold occupy seats.
// Left and expired-past-grace release their seats.
func MembershipOccupiesSeat(u User, m GroupMembership, now int64) bool {
	if m.Status == MembershipStatusLeft {
		return false
	}
	if m.Status == MembershipStatusPendingPayment {
		return true
	}
	if m.Status == MembershipStatusSuspended {
		return m.HoldSeat
	}
	if m.ExpireAt > 0 && m.ExpireAt <= now && m.GraceUntil <= now {
		return false
	}
	return true
}

func membershipUsableStatus(status string) bool {
	return status == MembershipStatusActive || status == MembershipStatusGrace
}

// UserEntitlementSources returns all non-left entitlement sources (personal + groups)
// sorted deterministically by (Priority ASC, finite ExpireAt ASC with permanent last, MembershipID ASC).
func UserEntitlementSources(u User, memberships []GroupMembership, now int64) []EntitlementSource {
	out := make([]EntitlementSource, 0, len(memberships)+len(u.NodeQuotas)+1)
	if u.HasPersonalAccess() {
		st := u.Status(now)
		out = append(out, EntitlementSource{
			CreatedAt:      u.CreatedAt,
			MembershipID:   0,
			GroupID:        0,
			Kind:           "personal",
			Source:         "personal",
			Status:         st,
			Usable:         st == MembershipStatusActive,
			Priority:       100,
			ExpireAt:       u.ExpireAt,
			QuotaSource:    QuotaSourceLegacyUser,
			QuotaUnlimited: u.TrafficLimit == 0,
			TrafficLimit:   u.TrafficLimit,
			TrafficUsed:    u.TrafficUsed,
			UploadUsed:     u.UploadUsed,
			DownloadUsed:   u.DownloadUsed,
			ResetDay:       u.ResetDay,
			Policy:         u.Policy,
		})
	}
	for _, q := range u.NodeQuotas {
		st := NodeQuotaEffectiveStatus(u, q, now)
		out = append(out, EntitlementSource{
			CreatedAt:      q.CreatedAt,
			NodeQuotaID:    q.ID,
			NodeID:         q.NodeID,
			NodeName:       q.NodeName,
			Kind:           "node_quota",
			Source:         "node_quota",
			Status:         st,
			Usable:         st == MembershipStatusActive,
			Priority:       50,
			ExpireAt:       q.ExpireAt,
			QuotaSource:    "node_quota",
			QuotaUnlimited: q.TrafficLimit == 0,
			TrafficLimit:   q.TrafficLimit,
			TrafficUsed:    q.TrafficUsed,
			UploadUsed:     q.UploadUsed,
			DownloadUsed:   q.DownloadUsed,
			ResetDay:       NodeQuotaEffectiveResetDay(q),
			Policy: AccessPolicy{
				Mode:          "filtered",
				NodeIDs:       []int64{q.NodeID},
				RequireNodeID: true,
			},
		})
	}
	for _, m := range memberships {
		if m.Status == MembershipStatusLeft {
			continue
		}
		st := MembershipEffectiveStatus(u, m, now)
		unlimited, limit, used, up, down := m.EffectiveQuota(u)
		prio := m.Priority
		if prio <= 0 {
			prio = 100
		}
		out = append(out, EntitlementSource{
			CreatedAt:      m.CreatedAt,
			MembershipID:   m.ID,
			GroupID:        m.GroupID,
			GroupName:      m.GroupName,
			Kind:           "group",
			Source:         m.Source,
			Status:         st,
			Usable:         membershipUsableStatus(st),
			Priority:       prio,
			ExpireAt:       m.ExpireAt,
			GraceUntil:     m.GraceUntil,
			QuotaSource:    m.QuotaSource,
			QuotaUnlimited: unlimited,
			TrafficLimit:   limit,
			TrafficUsed:    used,
			UploadUsed:     up,
			DownloadUsed:   down,
			ResetDay:       m.ResetDay,
			Policy:         m.Policy,
		})
	}
	sortEntitlementSources(out)
	return out
}

func sortEntitlementSources(sources []EntitlementSource) {
	sort.SliceStable(sources, func(i, j int) bool {
		a, b := sources[i], sources[j]
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		// Finite expiry precedes permanent (0), earlier expiry precedes later expiry.
		if (a.ExpireAt > 0) != (b.ExpireAt > 0) {
			return a.ExpireAt > 0
		}
		if a.ExpireAt != b.ExpireAt {
			return a.ExpireAt < b.ExpireAt
		}
		// Numbered group memberships sort deterministically by stable ID; personal (0) last on ties.
		if (a.MembershipID > 0) != (b.MembershipID > 0) {
			return a.MembershipID > 0
		}
		return a.MembershipID < b.MembershipID
	})
}

// UserEffectiveStatus computes the overall account status taking all grants into account.
func UserEffectiveStatus(u User, memberships []GroupMembership, now int64) string {
	if !u.Enabled {
		return MembershipStatusDisabled
	}
	if u.SuspendedUntil > now {
		return MembershipStatusSuspended
	}
	sources := UserEntitlementSources(u, memberships, now)
	if len(sources) == 0 {
		if u.HasPersonalAccess() {
			return u.Status(now)
		}
		return MembershipStatusExpired
	}
	hasExhausted, hasExpired, hasSuspended := false, false, false
	for _, src := range sources {
		if src.Usable {
			return MembershipStatusActive
		}
		switch src.Status {
		case MembershipStatusExhausted:
			hasExhausted = true
		case MembershipStatusExpired:
			hasExpired = true
		case MembershipStatusSuspended, MembershipStatusPendingPayment:
			hasSuspended = true
		}
	}
	if hasExhausted {
		return MembershipStatusExhausted
	}
	if hasExpired {
		return MembershipStatusExpired
	}
	if hasSuspended {
		return MembershipStatusSuspended
	}
	return u.Status(now)
}

func userGlobalDeniedInbound(u User, n Node, in Inbound) bool {
	return (in.RestrictedSourceID != 0 && slices.Contains(u.Policy.DenyExternalSubs, in.RestrictedSourceID)) || slices.Contains(u.Policy.GlobalDenyNodes, n.ID) || slices.Contains(u.Policy.GlobalDenyInbounds, in.ID)
}

// UserAllowsInbound evaluates whether ANY usable grant of user `u` permits (n, in),
// checking each grant's full AccessPolicy independently (never cross-combining arrays)
// and applying account-wide global denies afterward.
func UserAllowsInbound(u User, memberships []GroupMembership, n Node, in Inbound, now int64) bool {
	if !u.Enabled || u.SuspendedUntil > now {
		return false
	}
	return SourcesAllowInbound(u, UserEntitlementSources(u, memberships, now), n, in)
}
func SourcesAllowInbound(u User, sources []EntitlementSource, n Node, in Inbound) bool {
	if userGlobalDeniedInbound(u, n, in) {
		return false
	}
	for _, src := range sources {
		if src.Usable && PolicyAllows(src.Policy, n, in) {
			return true
		}
	}
	return false
}

func ValidExternalScope(scope string) bool {
	return scope == "" || scope == "private" || scope == "shared" || scope == "paused"
}

// Only explicit per-line grants can share scoped exits, even for legacy allow-all groups.
func SourceAllowsExternal(u User, src EntitlementSource, n ExternalNode) bool {
	if !src.Usable || !n.Enabled || n.Hidden || !u.Enabled || (n.SubscriptionID != nil && slices.Contains(u.Policy.DenyExternalSubs, *n.SubscriptionID)) {
		return false
	}
	switch n.Scope {
	case "":
		return PolicyAllowsExternal(src.Policy, n)
	case "private", "shared":
		if n.OwnerID == 0 {
			return false
		}
		if u.ID == n.OwnerID {
			return src.Kind == "personal"
		}
		return n.Scope == "shared" && slices.Contains(src.Policy.SharedExternalIDs, n.ID)
	default:
		return false
	}
}

// UserAllowsExternal evaluates whether ANY usable grant of user `u` permits external node `ext`.
func UserAllowsExternal(u User, memberships []GroupMembership, ext ExternalNode, now int64) bool {
	if !u.Enabled || u.SuspendedUntil > now || !ext.Enabled {
		return false
	}
	for _, src := range UserEntitlementSources(u, memberships, now) {
		if SourceAllowsExternal(u, src, ext) {
			return true
		}
	}
	return false
}

// UserAllowsRelay evaluates whether ANY usable grant permits relay `r` together with
// access to its entry and exit resources.
func UserAllowsRelay(u User, memberships []GroupMembership, r Relay, now int64) bool {
	if !u.Enabled || u.SuspendedUntil > now || !r.Enabled {
		return false
	}
	for _, src := range UserEntitlementSources(u, memberships, now) {
		if src.Usable && PolicyAllowsRelay(src.Policy, r) {
			return true
		}
	}
	return false
}

// MatchingSourcesForInbound returns all usable sources (in deterministic attribution priority order)
// that authorize (n, in) at time `now`.
func MatchingSourcesForInbound(u User, memberships []GroupMembership, n Node, in Inbound, now int64) []EntitlementSource {
	if !u.Enabled || u.SuspendedUntil > now || userGlobalDeniedInbound(u, n, in) {
		return nil
	}
	var matched []EntitlementSource
	for _, src := range UserEntitlementSources(u, memberships, now) {
		if src.Usable && PolicyAllows(src.Policy, n, in) {
			matched = append(matched, src)
		}
	}
	return matched
}

// UserSubscriptionUserinfo computes Subscription-Userinfo values without treating
// the first group's expiry as the entire account's expiry for multi-group users.
func UserSubscriptionUserinfo(u User, memberships []GroupMembership, now int64) (upload, download, total, expire int64) {
	sources := UserEntitlementSources(u, memberships, now)
	if len(sources) == 0 {
		return u.UploadUsed, u.DownloadUsed, u.TrafficLimit, u.ExpireAt
	}
	var usable []EntitlementSource
	for _, src := range sources {
		if src.Usable {
			usable = append(usable, src)
		}
	}
	active := usable
	if len(active) == 0 {
		active = sources
	}
	if len(active) == 1 {
		s := active[0]
		limit := s.TrafficLimit
		if s.QuotaUnlimited {
			limit = 0
		}
		return s.UploadUsed, s.DownloadUsed, limit, s.ExpireAt
	}
	// Multiple active entitlements: sum usage; sum total only when every active
	// source is finite; emit expire only when unambiguous (all share the same
	// expiry, or max finite expiry when none is permanent; 0 if any is permanent).
	allFinite := true
	anyPermanent := false
	var maxExpire int64
	for _, s := range active {
		upload += s.UploadUsed
		download += s.DownloadUsed
		if s.QuotaUnlimited {
			allFinite = false
		} else {
			total += s.TrafficLimit
		}
		if s.ExpireAt == 0 {
			anyPermanent = true
		} else if s.ExpireAt > maxExpire {
			maxExpire = s.ExpireAt
		}
	}
	if !allFinite {
		total = 0
	}
	if anyPermanent {
		expire = 0
	} else {
		expire = maxExpire
	}
	return upload, download, total, expire
}

// SummarizeUserMemberships populates computed summary fields on u and its Memberships slice.
func SummarizeUserMemberships(u *User, now int64) {
	if u == nil {
		return
	}
	if u.PersonalAccessDisabled && len(u.Memberships) == 1 && len(u.NodeQuotas) == 0 && u.Memberships[0].QuotaSource == QuotaSourceMembership {
		m := u.Memberships[0]
		u.TrafficUsed, u.UploadUsed, u.DownloadUsed = m.TrafficUsed, m.UploadUsed, m.DownloadUsed
		u.ResetDay, u.LastResetAt, u.ExpireAt, u.TrafficLimit = m.ResetDay, m.LastResetAt, m.ExpireAt, m.TrafficLimit
	}
	var nextExpire int64
	attention := 0
	for i := range u.NodeQuotas {
		q := &u.NodeQuotas[i]
		q.EffectiveResetDay = NodeQuotaEffectiveResetDay(*q)
		q.EffectiveStatus = NodeQuotaEffectiveStatus(*u, *q, now)
		if q.EffectiveStatus == MembershipStatusActive {
			if q.ExpireAt > 0 && (nextExpire == 0 || q.ExpireAt < nextExpire) {
				nextExpire = q.ExpireAt
			}
		} else {
			attention++
		}
	}
	for i := range u.Memberships {
		m := &u.Memberships[i]
		m.EffectiveStatus = MembershipEffectiveStatus(*u, *m, now)
		m.OccupiesSeat = MembershipOccupiesSeat(*u, *m, now)
		if m.QuotaSource == QuotaSourceLegacyUser {
			m.TrafficUsed = u.TrafficUsed
			m.UploadUsed = u.UploadUsed
			m.DownloadUsed = u.DownloadUsed
			m.TrafficLimit = u.TrafficLimit
			m.QuotaUnlimited = u.TrafficLimit == 0
		}
		if m.Status == MembershipStatusLeft {
			continue
		}
		if membershipUsableStatus(m.EffectiveStatus) {
			if m.ExpireAt > 0 && (nextExpire == 0 || m.ExpireAt < nextExpire) {
				nextExpire = m.ExpireAt
			}
			if m.EffectiveStatus == MembershipStatusGrace {
				attention++
			}
		} else {
			attention++
		}
	}
	if u.HasPersonalAccess() && u.ExpireAt > 0 && u.Status(now) == MembershipStatusActive {
		if nextExpire == 0 || u.ExpireAt < nextExpire {
			nextExpire = u.ExpireAt
		}
	}
	u.EffectiveStatus = UserEffectiveStatus(*u, u.Memberships, now)
	u.NextExpireAt = nextExpire
	u.AttentionGroupCount = attention
}
