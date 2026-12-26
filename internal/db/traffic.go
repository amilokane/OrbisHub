package db

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

type Crossing struct {
	Node          bool
	Users         []string
	UserIDs       []int64
	QuotaRestored bool
	Before        map[int64]model.User
}

type trafficSource struct {
	nodeQuotaID  int64
	membershipID int64
	personal     bool
	switchReason string
}

func resolveTrafficSource(tx *sql.Tx, u model.User, n model.Node, inID int64, in model.Inbound, tag string, quota *model.UserNodeQuota, singleSource bool, at time.Time) (trafficSource, error) {
	var source trafficSource
	var end int64
	historical := false
	if inID > 0 {
		err := tx.QueryRow(`SELECT COALESCE(node_quota_id,0), COALESCE(membership_id,0), effective_to
			FROM entitlement_intervals WHERE user_id=? AND node_id=? AND inbound_id=?
			AND effective_from<=? AND (effective_to=0 OR effective_to>?)
			ORDER BY effective_from DESC,id DESC LIMIT 1`,
			u.ID, n.ID, inID, at.UnixNano(), at.UnixNano()).Scan(&source.nodeQuotaID, &source.membershipID, &end)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return source, err
		}
		historical = err == nil
	}
	sec := at.Unix()
	if historical && (end != 0 || source.validAt(u, quota, at)) {
		// Closed intervals own delayed reports, even after a grant was removed.
		source.personal = source.nodeQuotaID == 0 && source.membershipID == 0
		if end != 0 || in.ID == 0 || !source.exhausted(u, quota, sec) {
			return source, nil
		}
		// An earlier sample in this batch may have exhausted the open grant.
		// Only switch when another usable source authorizes this same inbound.
		for _, match := range model.MatchingSourcesForInbound(u, u.Memberships, n, in, sec) {
			if match.CreatedAt.After(at) {
				continue
			}
			source = billingSource(match)
			source.switchReason = "prior_source_exhausted"
			break
		}
		return source, nil
	}
	if in.ID != 0 && (quota != nil || !singleSource) {
		for _, match := range model.MatchingSourcesForInbound(u, u.Memberships, n, in, sec) {
			if !match.CreatedAt.After(at) {
				return billingSource(match), nil
			}
		}
	}
	source = trafficSource{}
	if quota != nil && !quota.CreatedAt.After(at) {
		status := model.NodeQuotaEffectiveStatus(u, *quota, sec)
		if status == model.MembershipStatusExhausted || (in.ID == 0 && status == model.MembershipStatusActive) {
			return trafficSource{nodeQuotaID: quota.ID}, nil
		}
	}
	if singleSource {
		if u.HasPersonalAccess() && !u.CreatedAt.After(at) && (u.ExpireAt == 0 || u.ExpireAt > sec) {
			return trafficSource{personal: true}, nil
		}
		for _, member := range u.Memberships {
			if member.QuotaSource == model.QuotaSourceLegacyUser && member.Status != model.MembershipStatusLeft && !member.CreatedAt.After(at) && (member.ExpireAt == 0 || max(member.ExpireAt, member.GraceUntil) > sec) {
				return trafficSource{membershipID: member.ID}, nil
			}
		}
		return trafficSource{}, nil
	}
	for _, src := range model.UserEntitlementSources(u, u.Memberships, sec) {
		if src.NodeQuotaID != 0 || src.CreatedAt.After(at) || (!src.Usable && src.Status != model.MembershipStatusExhausted) {
			continue
		}
		if in.ID != 0 && model.PolicyAllows(src.Policy, n, in) {
			return billingSource(src), nil // overage on an exhausted grant
		}
		if tag == "" && src.Usable {
			// A legacy report without an inbound tag needs a unique source.
			if source.personal || source.membershipID != 0 {
				return trafficSource{}, nil
			}
			source = billingSource(src)
		}
	}
	return source, nil
}

func billingSource(src model.EntitlementSource) trafficSource {
	return trafficSource{nodeQuotaID: src.NodeQuotaID, membershipID: src.MembershipID, personal: src.Kind == "personal"}
}

func (src trafficSource) validAt(user model.User, quota *model.UserNodeQuota, at time.Time) bool {
	if src.nodeQuotaID != 0 {
		return quota != nil && quota.ID == src.nodeQuotaID && !quota.CreatedAt.After(at) && (quota.ExpireAt == 0 || quota.ExpireAt > at.Unix())
	}
	if src.membershipID == 0 {
		return !user.CreatedAt.After(at) && (user.ExpireAt == 0 || user.ExpireAt > at.Unix())
	}
	for _, member := range user.Memberships {
		if member.ID == src.membershipID {
			return !member.CreatedAt.After(at) && (member.ExpireAt == 0 || max(member.ExpireAt, member.GraceUntil) > at.Unix())
		}
	}
	return false
}

func packEligible(pack model.TrafficPack, at time.Time) bool {
	return !pack.CreatedAt.After(at) && (pack.ExpireAt == 0 || pack.ExpireAt > at.Unix())
}

func (src trafficSource) exhausted(u model.User, quota *model.UserNodeQuota, at int64) bool {
	if src.nodeQuotaID != 0 {
		return quota != nil && src.nodeQuotaID == quota.ID && model.NodeQuotaEffectiveStatus(u, *quota, at) == model.MembershipStatusExhausted
	}
	if src.personal {
		return u.Status(at) == model.MembershipStatusExhausted
	}
	for _, m := range u.Memberships {
		if m.ID == src.membershipID {
			return model.MembershipEffectiveStatus(u, m, at) == model.MembershipStatusExhausted
		}
	}
	return false
}

func (s *Store) BookTraffic(node int64, entries []p.TrafficReportPayload, now time.Time) (cross Crossing, err error) {
	return s.bookTraffic(node, "", 0, entries, now)
}
func (s *Store) BookBatch(node int64, batch p.TrafficBatchPayload, now time.Time) (Crossing, error) {
	if _, err := uuid.Parse(batch.Stream); err != nil || batch.Sequence <= 0 || len(batch.Entries) == 0 {
		return Crossing{}, errors.New("invalid traffic batch")
	}
	return s.bookTraffic(node, batch.Stream, batch.Sequence, batch.Entries, now)
}
func (s *Store) bookTraffic(node int64, stream string, sequence int64, entries []p.TrafficReportPayload, now time.Time) (cross Crossing, err error) {
	tx, e := s.DB.Begin()
	if e != nil {
		return cross, e
	}
	defer tx.Rollback()
	if stream != "" {
		res, err := tx.Exec(`INSERT INTO traffic_streams(node_id,stream,sequence) VALUES(?,?,?) ON CONFLICT(node_id,stream) DO UPDATE SET sequence=excluded.sequence WHERE sequence < excluded.sequence`, node, stream, sequence)
		if err != nil {
			return cross, err
		}
		changed, err := res.RowsAffected()
		if err != nil || changed == 0 {
			return cross, err
		}
	}
	n, e := scanNode(tx.QueryRow(`SELECT `+columns+` FROM nodes WHERE id=?`, node))
	if e != nil {
		return cross, e
	}
	m := n.TrafficMultiplier
	if m <= 0 {
		m = 1
	}
	nodeReset := nodeTrafficReset(n)
	if boundary := monthlyBoundary(now, n.ResetDay); boundary.After(nodeReset) && n.CreatedAt.Before(boundary) {
		used, err := resetMonthlyAccount(tx, true, n.ID, boundary)
		if err != nil {
			return cross, err
		}
		cross.QuotaRestored = n.TrafficLimit > 0 && n.TrafficUsed >= n.TrafficLimit && used.up+used.down < n.TrafficLimit
		n.UploadUsed, n.DownloadUsed, n.TrafficUsed = used.up, used.down, used.up+used.down
		nodeReset = boundary
	}
	// Preload valid inbounds for this node once per batch.
	inboundsByID := make(map[int64]model.Inbound)
	inbounds, err := queryInbounds(tx, "WHERE node_id=?", node)
	if err != nil {
		return cross, err
	}
	for _, in := range inbounds {
		inboundsByID[in.ID] = in
	}
	type membershipTrafficState struct {
		m         *model.GroupMembership
		deltaUp   int64
		deltaDown int64
		packs     []model.TrafficPack
	}
	type nodeQuotaTrafficState struct {
		q         *model.UserNodeQuota
		deltaUp   int64
		deltaDown int64
	}
	type userTrafficState struct {
		user               model.User
		used               int64
		limit              int64
		userReset          *time.Time
		created            time.Time
		day                int
		deltaUp            int64
		deltaDown          int64
		memberships        []*membershipTrafficState
		hasIndepMembership bool
		hasLegacyCompat    bool
		byID               map[int64]*membershipTrafficState
		nodeQuota          *nodeQuotaTrafficState
		before             model.User
	}
	type hourlyKey struct {
		bucket    int64
		userID    int64
		inboundID int64
	}
	type hourlyDelta struct {
		up, down int64
	}
	type ledgerInsert struct {
		entryIndex      int
		bucketKind      string
		userID          int64
		membershipID    *int64
		groupID         *int64
		inboundID       int64
		collectedNs     int64
		rawUp           int64
		rawDown         int64
		billedUp        int64
		billedDown      int64
		switchReason    string
		reconcileStatus string
	}
	type exhaustionEvent struct {
		userID    int64
		username  string
		groupName string
		used      int64
		limit     int64
	}

	const userQuery = `SELECT id,username,uuid,password,enabled,traffic_used,upload_used,download_used,traffic_limit,last_reset_at,created_at,reset_day,expire_at,suspended_until,personal_access_disabled,policy_json FROM users WHERE `
	usersByID := make(map[int64]*userTrafficState)
	usersByName := make(map[string]*userTrafficState)
	var touchedUsers []*userTrafficState
	touchedSet := make(map[int64]bool)
	var touchedMemberships []*membershipTrafficState
	touchedMemSet := make(map[int64]bool)
	var touchedNodeQuotas []*nodeQuotaTrafficState
	touchedNQSet := make(map[int64]bool)
	hourly := make(map[hourlyKey]hourlyDelta)
	var ledgers []ledgerInsert
	var exhaustions []exhaustionEvent
	exhaustedAt := make(map[int64]map[grantID]int64)

	addCrossedUser := func(uid int64, grant grantID, collectedNs int64) {
		if cross.Before == nil {
			cross.Before = make(map[int64]model.User)
		}
		if exhaustedAt[uid] == nil {
			exhaustedAt[uid] = make(map[grantID]int64)
			cross.Before[uid] = usersByID[uid].before
			cross.Users = append(cross.Users, usersByID[uid].user.Username)
			cross.UserIDs = append(cross.UserIDs, uid)
		}
		exhaustedAt[uid][grant] = collectedNs
	}

	var inventory entitlementInventory
	loadUser := func(uid int64, ident string, collected time.Time) (*userTrafficState, error) {
		var row *sql.Row
		if uid != 0 {
			if st, cached := usersByID[uid]; cached {
				return st, nil
			}
			row = tx.QueryRow(userQuery+"id=?", uid)
		} else {
			// Only stable IDs disambiguate a personal account named "default".
			if ident == "" || ident == "default" || strings.HasPrefix(ident, "@orbishub-relay:") {
				return nil, nil
			}
			if st, cached := usersByName[ident]; cached {
				return st, nil
			}
			row = tx.QueryRow(userQuery+"username=?", ident)
		}
		var st userTrafficState
		var policyRaw string
		err := row.Scan(&st.user.ID, &st.user.Username, &st.user.UUID, &st.user.Password, &st.user.Enabled, &st.used, &st.user.UploadUsed, &st.user.DownloadUsed, &st.limit, &st.userReset, &st.created, &st.day, &st.user.ExpireAt, &st.user.SuspendedUntil, &st.user.PersonalAccessDisabled, &policyRaw)
		if errors.Is(err, sql.ErrNoRows) {
			if uid != 0 {
				usersByID[uid] = nil
			} else {
				usersByName[ident] = nil
			}
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(policyRaw), &st.user.Policy)
		st.user.TrafficLimit = st.limit
		st.user.TrafficUsed = st.used
		st.user.ResetDay = st.day
		st.user.LastResetAt = st.userReset
		st.user.CreatedAt = st.created

		var resetBoundaries []time.Time
		if boundary := monthlyBoundary(now, st.day); st.created.Before(boundary) && (st.userReset == nil || boundary.After(*st.userReset)) {
			usage, err := resetMonthlyAccount(tx, false, st.user.ID, boundary)
			if err != nil {
				return nil, err
			}
			cross.QuotaRestored = cross.QuotaRestored || st.limit > 0 && st.used >= st.limit && usage.up+usage.down < st.limit
			st.used = usage.up + usage.down
			st.user.UploadUsed, st.user.DownloadUsed, st.user.TrafficUsed = usage.up, usage.down, st.used
			st.userReset = &boundary
			st.user.LastResetAt = &boundary
			resetBoundaries = append(resetBoundaries, boundary)
		}

		// Load current memberships for this user inside the same transaction.
		mRows, err := tx.Query(membershipSelectColumns+"0"+membershipFrom+` WHERE gm.user_id=? ORDER BY gm.priority, gm.id`, st.user.ID)
		if err != nil {
			return nil, err
		}
		for mRows.Next() {
			gm, err := scanMembership(mRows, true)
			if err != nil {
				mRows.Close()
				return nil, err
			}
			if gm.QuotaSource == model.QuotaSourceMembership {
				st.hasIndepMembership = true
			}
			if gm.QuotaSource == model.QuotaSourceLegacyUser {
				st.hasLegacyCompat = true
			}
			st.user.Memberships = append(st.user.Memberships, gm)
		}
		if err := mRows.Err(); err != nil {
			mRows.Close()
			return nil, err
		}
		mRows.Close()

		if len(st.user.Memberships) > 0 {

			st.byID = make(map[int64]*membershipTrafficState, len(st.user.Memberships))
			for i := range st.user.Memberships {
				gm := &st.user.Memberships[i]
				ms := &membershipTrafficState{m: gm}
				st.byID[gm.ID] = ms
				st.memberships = append(st.memberships, ms)
			}
		}
		// Roll over any due independent memberships once on load.
		for _, ms := range st.memberships {
			if ms.m.Status == model.MembershipStatusLeft || ms.m.QuotaSource != model.QuotaSourceMembership || ms.m.ResetDay < 1 || ms.m.ResetDay > 31 {
				continue
			}
			if boundary := monthlyBoundary(now, ms.m.ResetDay); ms.m.CreatedAt.Before(boundary) && (ms.m.LastResetAt == nil || boundary.After(*ms.m.LastResetAt)) {
				usage, err := resetMonthlyMembership(tx, ms.m.ID, boundary)
				if err != nil {
					return nil, err
				}
				wasExhausted := !ms.m.QuotaUnlimited && ms.m.TrafficLimit > 0 && ms.m.TrafficUsed >= ms.m.TrafficLimit
				nextUsed := usage.up + usage.down
				cross.QuotaRestored = cross.QuotaRestored || (wasExhausted && nextUsed < ms.m.TrafficLimit)
				ms.m.UploadUsed, ms.m.DownloadUsed, ms.m.TrafficUsed = usage.up, usage.down, nextUsed
				ms.m.LastResetAt = &boundary
				resetBoundaries = append(resetBoundaries, boundary)
			}
		}

		if st.hasIndepMembership {
			rows, err := tx.Query(`SELECT id,membership_id,total_bytes,used_bytes,expire_at,created_at FROM traffic_packs WHERE user_id=? AND used_bytes<total_bytes AND (expire_at=0 OR expire_at>?) ORDER BY expire_at=0,expire_at,id`, st.user.ID, min(collected.Unix(), now.Unix()))
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			for rows.Next() {
				var pack model.TrafficPack
				if err := rows.Scan(&pack.ID, &pack.MembershipID, &pack.TotalBytes, &pack.UsedBytes, &pack.ExpireAt, &pack.CreatedAt); err != nil {
					return nil, err
				}
				if ms := st.byID[pack.MembershipID]; ms != nil {
					if packEligible(pack, now) {
						ms.m.PackRemaining += min(pack.TotalBytes-pack.UsedBytes, math.MaxInt64-ms.m.PackRemaining)
					}

					ms.packs = append(ms.packs, pack)
				}
			}
			if err = rows.Err(); err != nil {
				return nil, err
			}
		}
		// Load node quotas for this user so authorization snapshots and per-node accounting are exact.
		nqRows, err := tx.Query(nodeQuotaSelect+` WHERE unq.user_id=? ORDER BY unq.node_id`, st.user.ID)
		if err != nil {
			return nil, err
		}
		for nqRows.Next() {
			q, err := scanNodeQuota(nqRows)
			if err != nil {
				nqRows.Close()
				return nil, err
			}
			st.user.NodeQuotas = append(st.user.NodeQuotas, q)
		}
		if err := nqRows.Err(); err != nil {
			nqRows.Close()
			return nil, err
		}
		nqRows.Close()
		for i := range st.user.NodeQuotas {
			q := &st.user.NodeQuotas[i]
			if q.NodeID != node {
				continue
			}
			effDay := model.NodeQuotaEffectiveResetDay(*q)
			if boundary := monthlyBoundary(now, effDay); q.CreatedAt.Before(boundary) && (q.LastResetAt == nil || boundary.After(*q.LastResetAt)) {
				usage, err := resetMonthlyNodeQuota(tx, q.ID, boundary)
				if err != nil {
					return nil, err
				}
				wasExhausted := q.TrafficLimit > 0 && q.TrafficUsed >= q.TrafficLimit
				nextUsed := usage.up + usage.down
				cross.QuotaRestored = cross.QuotaRestored || (wasExhausted && nextUsed < q.TrafficLimit)
				q.UploadUsed, q.DownloadUsed, q.TrafficUsed = usage.up, usage.down, nextUsed
				q.LastResetAt = &boundary
				resetBoundaries = append(resetBoundaries, boundary)
			}
			st.nodeQuota = &nodeQuotaTrafficState{q: q}
			break
		}
		if len(resetBoundaries) > 0 {
			if err := inventory.syncUserResetIntervalsTx(tx, map[int64][]time.Time{st.user.ID: resetBoundaries}, now.UTC()); err != nil {
				return nil, err
			}
		}

		st.before = st.user
		st.before.Memberships = append([]model.GroupMembership(nil), st.user.Memberships...)
		st.before.NodeQuotas = append([]model.UserNodeQuota(nil), st.user.NodeQuotas...)
		usersByID[st.user.ID] = &st
		usersByName[st.user.Username] = &st
		return &st, nil
	}

	// Older Agents serialize pending samples in map iteration order. Apply them
	// in collection order while preserving each original index for deduplication.
	collectedTime := func(v p.TrafficReportPayload) int64 {
		if v.CollectedAt == 0 {
			return now.UnixNano()
		}
		return v.CollectedAt
	}
	order := make([]int, len(entries))
	for i := range entries {
		order[i] = i
	}
	slices.SortStableFunc(order, func(i, j int) int {
		return cmp.Compare(collectedTime(entries[i]), collectedTime(entries[j]))
	})

	var up, down int64
	packDeltas := make(map[int64]int64)
	for _, entryIdx := range order {
		v := entries[entryIdx]
		collectedNs := collectedTime(v)
		collected := time.Unix(0, collectedNs)
		bucket := collected.UTC().Truncate(time.Hour).Unix()
		if v.Upload < 0 || v.Download < 0 {
			return cross, errors.New("negative traffic")
		}
		u, d := int64(float64(v.Upload)*m), int64(float64(v.Download)*m)
		if u < 0 || d < 0 || u > math.MaxInt64-d {
			return cross, errors.New("traffic overflow")
		}
		if !collected.Before(nodeReset) {
			if up > math.MaxInt64-u || down > math.MaxInt64-d {
				return cross, errors.New("node traffic overflow")
			}
			up += u
			down += d
		}
		if v.UserID == 0 {
			if raw, ok := strings.CutPrefix(v.UserIdentifier, model.DefaultAccountStatsPrefix); ok {
				if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
					v.UserID = id
				}
			}
		}
		var inID int64
		if tag, ok := strings.CutPrefix(v.InboundTag, "in-"); ok {
			id, _ := strconv.ParseInt(tag, 10, 64)
			if id > 0 {
				inID = id
			}
		}

		st, err := loadUser(v.UserID, v.UserIdentifier, collected)
		if err != nil {
			return cross, err
		}
		var uid int64
		if st != nil {
			uid = st.user.ID
			var quota *model.UserNodeQuota
			if st.nodeQuota != nil {
				quota = st.nodeQuota.q
			}
			for _, state := range st.memberships {
				if len(state.packs) == 0 {
					continue
				}
				state.m.PackRemaining = 0
				for _, pack := range state.packs {
					if packEligible(pack, collected) {
						remaining := pack.TotalBytes - pack.UsedBytes
						if remaining > math.MaxInt64-state.m.PackRemaining {
							return cross, errors.New("traffic pack overflow")
						}
						state.m.PackRemaining += remaining
					}
				}
			}
			singleSource := !st.hasIndepMembership && (!st.user.PersonalAccessDisabled || st.hasLegacyCompat)
			source, err := resolveTrafficSource(tx, st.user, n, inID, inboundsByID[inID], v.InboundTag, quota, singleSource, collected)
			if err != nil {
				return cross, err
			}
			chosenMS := st.byID[source.membershipID]
			switchReason := source.switchReason
			useNodeQuota := quota != nil && source.nodeQuotaID == quota.ID
			if useNodeQuota {
				q := st.nodeQuota.q
				if q.LastResetAt == nil || !collected.Before(*q.LastResetAt) {
					if q.TrafficUsed > math.MaxInt64-(u+d) || st.nodeQuota.deltaUp > math.MaxInt64-u || st.nodeQuota.deltaDown > math.MaxInt64-d {
						return cross, errors.New("node quota traffic overflow")
					}
					prevUsed := q.TrafficUsed
					nextUsed := prevUsed + u + d
					if q.Enabled && q.TrafficLimit > 0 && prevUsed < q.TrafficLimit && nextUsed >= q.TrafficLimit {
						addCrossedUser(st.user.ID, grantID{nodeQuotaID: q.ID}, collectedNs)
						exhaustions = append(exhaustions, exhaustionEvent{
							userID: st.user.ID, username: st.user.Username,
							groupName: n.Name, used: nextUsed, limit: q.TrafficLimit,
						})
					}
					q.TrafficUsed = nextUsed
					q.UploadUsed += u
					q.DownloadUsed += d
					st.nodeQuota.deltaUp += u
					st.nodeQuota.deltaDown += d
					if !touchedNQSet[q.ID] {
						touchedNQSet[q.ID] = true
						touchedNodeQuotas = append(touchedNodeQuotas, st.nodeQuota)
					}
					if st.user.PersonalAccessDisabled && st.used <= math.MaxInt64-(u+d) && st.deltaUp <= math.MaxInt64-u && st.deltaDown <= math.MaxInt64-d {
						st.used += u + d
						st.user.TrafficUsed = st.used
						st.deltaUp += u
						st.deltaDown += d
						if !touchedSet[st.user.ID] {
							touchedSet[st.user.ID] = true
							touchedUsers = append(touchedUsers, st)
						}
					}
				}
				ledgers = append(ledgers, ledgerInsert{
					entryIndex: entryIdx, bucketKind: "node_quota", userID: st.user.ID,
					inboundID: inID, collectedNs: collectedNs, rawUp: v.Upload, rawDown: v.Download,
					billedUp: u, billedDown: d, switchReason: switchReason, reconcileStatus: "attributed",
				})
			} else if chosenMS != nil && !singleSource {
				gm := chosenMS.m
				_, limitBefore, _, _, _ := gm.EffectiveQuota(st.user)
				late := gm.LastResetAt != nil && collected.Before(*gm.LastResetAt) || gm.Status == model.MembershipStatusLeft && collected.Before(monthlyBoundary(now, gm.ResetDay))
				if !late {
					if chosenMS.m.TrafficUsed > math.MaxInt64-(u+d) || chosenMS.deltaUp > math.MaxInt64-u || chosenMS.deltaDown > math.MaxInt64-d {
						return cross, errors.New("membership traffic overflow")
					}
					prevUsed := chosenMS.m.TrafficUsed
					nextUsed := prevUsed + u + d
					limit := limitBefore
					if gm.Status != model.MembershipStatusLeft && !gm.QuotaUnlimited && gm.TrafficLimit > 0 && nextUsed > gm.TrafficLimit {
						need := min(u+d, nextUsed-gm.TrafficLimit)
						for i := range chosenMS.packs {
							if need == 0 {
								break
							}
							pack := &chosenMS.packs[i]
							if !packEligible(*pack, collected) {
								continue
							}
							take := min(need, pack.TotalBytes-pack.UsedBytes)
							if take <= 0 {
								continue
							}
							packDeltas[pack.ID] += take
							need -= take
							gm.PackRemaining -= take
							pack.UsedBytes += take
						}
					}
					if gm.Status != model.MembershipStatusLeft && !gm.QuotaUnlimited && limit > 0 && prevUsed < limit && nextUsed >= limit {
						addCrossedUser(st.user.ID, grantID{membershipID: gm.ID}, collectedNs)
						exhaustions = append(exhaustions, exhaustionEvent{
							userID: st.user.ID, username: st.user.Username,
							groupName: chosenMS.m.GroupName, used: nextUsed, limit: chosenMS.m.TrafficLimit,
						})
					}
					chosenMS.m.TrafficUsed = nextUsed
					chosenMS.m.UploadUsed += u
					chosenMS.m.DownloadUsed += d
					chosenMS.deltaUp += u
					chosenMS.deltaDown += d
					if !touchedMemSet[chosenMS.m.ID] {
						touchedMemSet[chosenMS.m.ID] = true
						touchedMemberships = append(touchedMemberships, chosenMS)
					}
				}
				mid := chosenMS.m.ID
				gid := chosenMS.m.GroupID
				bucketKind := "fixed"
				if late {
					bucketKind = "late_cycle_adjustment"
				} else if !gm.QuotaUnlimited && gm.TrafficLimit > 0 && gm.TrafficUsed > gm.TrafficLimit {
					bucketKind = "pack"
					if gm.PackRemaining == 0 && gm.TrafficUsed > limitBefore {
						bucketKind = "overage"
					}
				}
				ledgers = append(ledgers, ledgerInsert{
					entryIndex: entryIdx, bucketKind: bucketKind, userID: st.user.ID,
					membershipID: &mid, groupID: &gid, inboundID: inID,
					collectedNs: collectedNs, rawUp: v.Upload, rawDown: v.Download,
					billedUp: u, billedDown: d, switchReason: switchReason, reconcileStatus: "attributed",
				})
				// If account has no concurrent personal grant, mirror aggregate traffic on users for dashboard display.
				if st.user.PersonalAccessDisabled && gm.Status != model.MembershipStatusLeft && (gm.LastResetAt == nil || !collected.Before(*gm.LastResetAt)) {
					if st.used <= math.MaxInt64-(u+d) && st.deltaUp <= math.MaxInt64-u && st.deltaDown <= math.MaxInt64-d {
						st.used += u + d
						st.user.TrafficUsed = st.used
						st.deltaUp += u
						st.deltaDown += d
						if !touchedSet[st.user.ID] {
							touchedSet[st.user.ID] = true
							touchedUsers = append(touchedUsers, st)
						}
					}
				}
			} else if source.personal || (singleSource && chosenMS != nil && chosenMS.m.QuotaSource == model.QuotaSourceLegacyUser) {
				if st.userReset == nil || !collected.Before(*st.userReset) {
					if st.used > math.MaxInt64-(u+d) || st.deltaUp > math.MaxInt64-u || st.deltaDown > math.MaxInt64-d {
						return cross, errors.New("user traffic overflow")
					}
					if st.limit > 0 && st.used < st.limit && st.used+u+d >= st.limit {
						addCrossedUser(st.user.ID, grantID{}, collectedNs)
						exhaustions = append(exhaustions, exhaustionEvent{
							userID: st.user.ID, username: st.user.Username,
							used: st.used + u + d, limit: st.limit,
						})
					}
					st.used += u + d
					st.user.TrafficUsed = st.used
					st.deltaUp += u
					st.deltaDown += d
					if !touchedSet[st.user.ID] {
						touchedSet[st.user.ID] = true
						touchedUsers = append(touchedUsers, st)
					}
				}
				if !singleSource {
					ledgers = append(ledgers, ledgerInsert{
						entryIndex: entryIdx, bucketKind: "personal", userID: st.user.ID,
						inboundID: inID, collectedNs: collectedNs, rawUp: v.Upload, rawDown: v.Download,
						billedUp: u, billedDown: d, switchReason: switchReason, reconcileStatus: "attributed",
					})
				}
			} else {
				// Ambiguous or unmatched entry: retain the sample for reconciliation.
				ledgers = append(ledgers, ledgerInsert{
					entryIndex: entryIdx, bucketKind: "unassigned", userID: st.user.ID,
					inboundID: inID, collectedNs: collectedNs, rawUp: v.Upload, rawDown: v.Download,
					billedUp: u, billedDown: d, reconcileStatus: "pending_review",
				})
			}
		}

		// History can outlive a user row. A delayed report for a deleted
		// account retains its identity just like bytes booked before deletion.
		historyUser := uid
		if v.UserID > 0 {
			historyUser = v.UserID
		}
		hk := hourlyKey{bucket: bucket, userID: historyUser, inboundID: inID}
		cur := hourly[hk]
		if cur.up > math.MaxInt64-u || cur.down > math.MaxInt64-d {
			return cross, errors.New("traffic overflow")
		}
		hourly[hk] = hourlyDelta{up: cur.up + u, down: cur.down + d}
	}

	for id, delta := range packDeltas {
		if _, err := tx.Exec("UPDATE traffic_packs SET used_bytes=used_bytes+? WHERE id=?", delta, id); err != nil {
			return cross, err
		}
	}
	if len(touchedUsers) > 0 {
		userStmt, err := tx.Prepare(`UPDATE users SET upload_used=upload_used+?,download_used=download_used+?,traffic_used=traffic_used+? WHERE id=?`)
		if err != nil {
			return cross, err
		}
		defer userStmt.Close()
		for _, st := range touchedUsers {
			if st.deltaUp == 0 && st.deltaDown == 0 {
				continue
			}
			if _, e = userStmt.Exec(st.deltaUp, st.deltaDown, st.deltaUp+st.deltaDown, st.user.ID); e != nil {
				return cross, e
			}
		}
	}
	if len(touchedMemberships) > 0 {
		memStmt, err := tx.Prepare(`UPDATE group_memberships SET upload_used=upload_used+?,download_used=download_used+?,traffic_used=traffic_used+? WHERE id=?`)
		if err != nil {
			return cross, err
		}
		defer memStmt.Close()
		for _, ms := range touchedMemberships {
			if ms.deltaUp == 0 && ms.deltaDown == 0 {
				continue
			}
			if _, e = memStmt.Exec(ms.deltaUp, ms.deltaDown, ms.deltaUp+ms.deltaDown, ms.m.ID); e != nil {
				return cross, e
			}
		}
	}
	if len(touchedNodeQuotas) > 0 {
		nqStmt, err := tx.Prepare(`UPDATE user_node_quotas SET upload_used=upload_used+?,download_used=download_used+?,traffic_used=traffic_used+? WHERE id=?`)
		if err != nil {
			return cross, err
		}
		defer nqStmt.Close()
		for _, nqs := range touchedNodeQuotas {
			if nqs.deltaUp == 0 && nqs.deltaDown == 0 {
				continue
			}
			if _, e = nqStmt.Exec(nqs.deltaUp, nqs.deltaDown, nqs.deltaUp+nqs.deltaDown, nqs.q.ID); e != nil {
				return cross, e
			}
		}
	}
	if len(ledgers) > 0 {
		ledgerStmt, err := tx.Prepare(`
			INSERT INTO traffic_ledger(
				node_id,stream,sequence,entry_index,bucket_kind,user_id,membership_id,group_id,inbound_id,
				collected_at_ns,multiplier,raw_upload,raw_download,billed_upload,billed_download,switch_reason,reconcile_status,created_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
		if err != nil {
			return cross, err
		}
		defer ledgerStmt.Close()
		nowUTC := now.UTC()
		for _, l := range ledgers {
			if _, e = ledgerStmt.Exec(node, stream, sequence, l.entryIndex, l.bucketKind, l.userID,
				l.membershipID, l.groupID, l.inboundID, l.collectedNs, m,
				l.rawUp, l.rawDown, l.billedUp, l.billedDown, l.switchReason, l.reconcileStatus, nowUTC); e != nil {
				return cross, e
			}
		}
	}
	for _, uid := range cross.UserIDs {
		if err := inventory.syncGrantIntervalsTx(tx, uid, now.UnixNano(), "quota_exhausted", exhaustedAt[uid]); err != nil {
			return cross, err
		}
	}
	// The stream watermark, counters and exhaustion events commit together.
	for _, ev := range exhaustions {
		detail := fmt.Sprintf("quota exhausted (%s / %s); proxy access suspended", formatBytesShort(ev.used), formatBytesShort(ev.limit))
		if ev.groupName != "" {
			detail = fmt.Sprintf("group %s quota exhausted (%s / %s); group access suspended", ev.groupName, formatBytesShort(ev.used), formatBytesShort(ev.limit))
		}
		if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at) VALUES(?,?,'system','quota_exhausted','system','',?,?)`, ev.userID, ev.username, detail, now.Unix()); err != nil {
			return cross, err
		}
	}
	if len(hourly) > 0 {
		hourlyStmt, err := tx.Prepare(`INSERT INTO traffic_hourly VALUES(?,?,?,?,?,?) ON CONFLICT(bucket_hour,node_id,user_id,inbound_id) DO UPDATE SET upload=upload+excluded.upload, download=download+excluded.download`)
		if err != nil {
			return cross, err
		}
		defer hourlyStmt.Close()
		for hk, hd := range hourly {
			if _, e = hourlyStmt.Exec(hk.bucket, node, hk.userID, hk.inboundID, hd.up, hd.down); e != nil {
				return cross, e
			}
		}
	}
	if up > math.MaxInt64-down || n.TrafficUsed > math.MaxInt64-(up+down) {
		return cross, errors.New("node traffic overflow")
	}
	used := n.TrafficUsed + up + down
	cross.Node = n.TrafficUsed < n.TrafficLimit && used >= n.TrafficLimit
	_, e = tx.Exec(`UPDATE nodes SET config=json_set(config,'$.upload_used',?,'$.download_used',?,'$.traffic_used',?) WHERE id=?`, n.UploadUsed+up, n.DownloadUsed+down, used, node)
	if e != nil {
		return cross, e
	}
	return cross, tx.Commit()
}
