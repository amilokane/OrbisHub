package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/model"
)

const userCols = `id,username,sub_token,uuid,password,enabled,traffic_limit,traffic_used,upload_used,download_used,reset_day,last_reset_at,expire_at,suspended_until,policy_group_id,personal_access_disabled,policy_json,remark,created_at,updated_at`

const pullSummaryCols = `SELECT users.` + userCols + `, count(p.user_id), count(DISTINCT p.client_ip), latest.pulled_at`

const pullSummaryJoins = ` FROM users LEFT JOIN sub_pull_logs latest ON latest.id=(
 SELECT id FROM sub_pull_logs WHERE user_id=users.id AND format<>'portal' ORDER BY pulled_at DESC, id DESC LIMIT 1
 ) LEFT JOIN sub_pull_logs p ON p.user_id = users.id AND p.format <> 'portal'
	AND p.pulled_at >= unixepoch('now','-24 hours')`

const usersWithPulls = pullSummaryCols + pullSummaryJoins
const usersWithPullDetails = pullSummaryCols + `,coalesce(latest.user_agent,''),coalesce(latest.format,'')` + pullSummaryJoins

type scanner interface{ Scan(...any) error }

func scanUser(r scanner, withPullDetails bool) (u model.User, e error) {
	var p string
	cols := []any{&u.ID, &u.Username, &u.SubToken, &u.UUID, &u.Password, &u.Enabled, &u.TrafficLimit, &u.TrafficUsed, &u.UploadUsed, &u.DownloadUsed, &u.ResetDay, &u.LastResetAt, &u.ExpireAt, &u.SuspendedUntil, &u.PolicyGroupID, &u.PersonalAccessDisabled, &p, &u.Remark, &u.CreatedAt, &u.UpdatedAt, &u.PullCount24h, &u.UniqueIPs24h, &u.LastPullAt}
	if withPullDetails {
		cols = append(cols, &u.LastPullUA, &u.LastPullFormat)
	}
	e = r.Scan(cols...)
	if e == nil {
		e = json.Unmarshal([]byte(p), &u.Policy)
	}
	return
}

func (s *Store) GetUser(id int64) (model.User, error) {
	u, err := scanUser(s.Reader().QueryRow(usersWithPullDetails+` WHERE users.id=? GROUP BY users.id`, id), true)
	if err != nil {
		return u, err
	}
	list := []model.User{u}
	if err := s.attachMemberships(list); err != nil {
		return u, err
	}
	return list[0], nil
}

// UsersForBatch avoids the per-user subscription statistics joins during mutations.
func (s *Store) UsersForBatch(ids []int64) (map[int64]model.User, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.queryUserRows("SELECT "+userCols+",0,0,NULL FROM users WHERE id IN (SELECT value FROM json_each(?))", false, string(raw))
	if err != nil {
		return nil, err
	}
	if err := s.attachMemberships(rows); err != nil {
		return nil, err
	}
	byID := make(map[int64]model.User, len(rows))
	for _, u := range rows {
		byID[u.ID] = u
	}
	return byID, nil
}

func (s *Store) UserByName(name string) (model.User, error) {
	u, err := scanUser(s.Reader().QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE username=?`, name), false)
	if err != nil {
		return u, err
	}
	list := []model.User{u}
	if err := s.attachMemberships(list); err != nil {
		return u, err
	}
	return list[0], nil
}

func (s *Store) ResetAndUnsuspendUser(id int64, name string) error {
	now := time.Now().UTC()
	return affected(s.DB.Exec(`UPDATE users SET traffic_used=0,upload_used=0,download_used=0,suspended_until=0,last_reset_at=?,updated_at=? WHERE id=? AND username=?`, now, now, id, name))
}

func (s *Store) UserByToken(token string) (model.User, error) {
	tx, err := s.Reader().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return model.User{}, err
	}
	defer tx.Rollback()
	user, err := scanUser(tx.QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE sub_token=?`, token), false)
	if err != nil {
		return model.User{}, err
	}
	users := []model.User{user}
	if err := s.attachMembershipsFrom(tx, users); err != nil {
		return model.User{}, err
	}
	return users[0], tx.Commit()
}

func membershipGraceUntil(expiry int64, days int) int64 {
	if expiry <= 0 || days <= 0 {
		return 0
	}
	return expiry + int64(days)*86400
}

// IPGuardUsers fetches only the policy and current suspension for the touched accounts.
func (s *Store) IPGuardUsers(ids []int64) ([]model.User, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.Reader().Query(`SELECT id,username,suspended_until,policy_json FROM users WHERE enabled AND id IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.User
	for rows.Next() {
		var u model.User
		var policy string
		if err = rows.Scan(&u.ID, &u.Username, &u.SuspendedUntil, &policy); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(policy), &u.Policy); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) AlertUsers() ([]model.User, error) {
	rows, err := s.Reader().Query(`
		SELECT ` + userCols + `,0,0,NULL FROM users
		WHERE enabled AND (
			traffic_limit > 0 OR expire_at > 0
			OR EXISTS(
				SELECT 1 FROM group_memberships gm
				WHERE gm.user_id = users.id AND gm.status <> 'left'
				  AND (gm.quota_unlimited = 0 OR gm.expire_at > 0)
			)
			OR EXISTS(
				SELECT 1 FROM user_node_quotas unq
				WHERE unq.user_id = users.id AND unq.enabled = 1
				  AND (unq.traffic_limit > 0 OR unq.expire_at > 0)
			)
		)
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	users, err := scanUsers(rows, false)
	if err != nil {
		return nil, err
	}
	if err := s.attachMemberships(users); err != nil {
		return nil, err
	}
	return users, nil
}

func (s *Store) ListUsers() ([]model.User, error) {
	users, err := s.queryUserRows(usersWithPullDetails+` GROUP BY users.id ORDER BY users.id`, true)
	if err != nil {
		return nil, err
	}
	if err := s.attachMemberships(users); err != nil {
		return nil, err
	}
	return users, nil
}
func (s *Store) queryUsers(query string) ([]model.User, error) {
	return s.queryUserRows(query, false)
}
func (s *Store) queryUserRows(query string, withPullDetails bool, args ...any) ([]model.User, error) {
	r, e := s.Reader().Query(query, args...)
	if e != nil {
		return nil, e
	}
	return scanUsers(r, withPullDetails)
}

func scanUsers(r *sql.Rows, withPullDetails bool) ([]model.User, error) {
	defer r.Close()
	out := []model.User{}
	for r.Next() {
		u, e := scanUser(r, withPullDetails)
		if e != nil {
			return nil, e
		}
		out = append(out, u)
	}
	return out, r.Err()
}

// AccountControls apply to the user even when all grants come from memberships.
type AccountControls struct {
	DenyExternalSubs *[]int64 `json:"deny_external_subs"`
	MaxOnlineIPs     *int     `json:"max_online_ips"`
	IPBurstAction    *string  `json:"ip_burst_action"`
	IPBurstMinutes   *int     `json:"ip_burst_minutes"`
}

// A nil field leaves the corresponding stored value intact, including when
// another writer changes that value after the handler validates the patch.
type UserPatch struct {
	AccountControls        *AccountControls    `json:"account_controls"`
	Username               *string             `json:"username"`
	Enabled                *bool               `json:"enabled"`
	TrafficLimit           *int64              `json:"traffic_limit"`
	ResetDay               *int                `json:"reset_day"`
	ExpireAt               *int64              `json:"expire_at"`
	PolicyGroupID          *int64              `json:"policy_group_id"`
	ClearGroup             bool                `json:"clear_policy_group,omitempty"`
	PersonalAccessDisabled *bool               `json:"personal_access_disabled,omitempty"`
	Policy                 *model.AccessPolicy `json:"policy"`
	NodeQuotas             *[]NodeQuotaInput   `json:"node_quotas,omitempty"`
	Remark                 *string             `json:"remark"`
}

func setUserField[T any](dst *T, value *T) {
	if value != nil {
		*dst = *value
	}
}

func (p UserPatch) Apply(u *model.User) {
	setUserField(&u.Username, p.Username)
	setUserField(&u.Enabled, p.Enabled)
	setUserField(&u.TrafficLimit, p.TrafficLimit)
	setUserField(&u.ResetDay, p.ResetDay)
	setUserField(&u.ExpireAt, p.ExpireAt)
	if p.ClearGroup {
		u.PolicyGroupID = nil
	} else if p.PolicyGroupID != nil {
		if *p.PolicyGroupID <= 0 {
			u.PolicyGroupID = nil
		} else {
			v := *p.PolicyGroupID
			u.PolicyGroupID = &v
		}
	}
	setUserField(&u.PersonalAccessDisabled, p.PersonalAccessDisabled)
	setUserField(&u.Policy, p.Policy)
	if c := p.AccountControls; c != nil {
		setUserField(&u.Policy.DenyExternalSubs, c.DenyExternalSubs)
		setUserField(&u.Policy.MaxOnlineIPs, c.MaxOnlineIPs)
		setUserField(&u.Policy.IPBurstAction, c.IPBurstAction)
		setUserField(&u.Policy.IPBurstMinutes, c.IPBurstMinutes)
	}
	setUserField(&u.Remark, p.Remark)
}

func (s *Store) PatchUser(id int64, p UserPatch) (model.User, error) {
	if err := s.WriteUserPatch(id, p); err != nil {
		return model.User{}, err
	}
	return s.GetUser(id)
}

// WriteUserPatch updates just the supplied fields without loading pull statistics,
// and keeps any single legacy_compat membership synchronized.
func (s *Store) WriteUserPatch(id int64, p UserPatch) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	nowTime := time.Now().UTC()
	now := nowTime.Unix()
	cur, err := scanUser(tx.QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE id=?`, id), false)
	if err != nil {
		return err
	}

	mRows, err := tx.Query(membershipJoinSelect+` WHERE gm.user_id=? AND gm.status<>'left' ORDER BY gm.id`, id)
	if err != nil {
		return err
	}
	var currentMemberships []model.GroupMembership
	for mRows.Next() {
		m, err := scanMembership(mRows, true)
		if err != nil {
			mRows.Close()
			return err
		}
		currentMemberships = append(currentMemberships, m)
	}
	if err := mRows.Err(); err != nil {
		mRows.Close()
		return err
	}
	mRows.Close()

	if cur.PersonalAccessDisabled && (p.PersonalAccessDisabled == nil || *p.PersonalAccessDisabled) && (p.TrafficLimit != nil || p.ExpireAt != nil || p.ResetDay != nil || p.Policy != nil) {
		if len(currentMemberships) > 1 {
			return ErrMultiGroupAmbiguous
		}
		if len(currentMemberships) == 1 && currentMemberships[0].QuotaSource == model.QuotaSourceMembership {
			m := currentMemberships[0]
			if err := patchMemberQuotaTx(tx, cur, m, p, nowTime); err != nil {
				return err
			}
			p.TrafficLimit = nil
			p.ResetDay = nil
			p.ExpireAt = nil
			p.Policy = nil
		}
	}
	next := cur
	p.Apply(&next)
	nextPolicyRaw, err := json.Marshal(next.Policy)
	if err != nil {
		return err
	}
	var policy *string
	if p.Policy != nil || p.AccountControls != nil {
		encoded := string(nextPolicyRaw)
		policy = &encoded
	}

	updatedAt := nextUpdatedAt(cur.UpdatedAt)
	clearGroup := p.ClearGroup || (p.PolicyGroupID != nil && *p.PolicyGroupID <= 0)
	if clearGroup {
		err = affected(tx.Exec(`UPDATE users SET username=coalesce(?,username),enabled=coalesce(?,enabled),
			traffic_limit=coalesce(?,traffic_limit),reset_day=coalesce(?,reset_day),expire_at=coalesce(?,expire_at),
			policy_group_id=NULL,personal_access_disabled=coalesce(?,personal_access_disabled),policy_json=coalesce(?,policy_json),remark=coalesce(?,remark),updated_at=? WHERE id=?`,
			p.Username, p.Enabled, p.TrafficLimit, p.ResetDay, p.ExpireAt, p.PersonalAccessDisabled, policy, p.Remark, updatedAt, id))
	} else {
		err = affected(tx.Exec(`UPDATE users SET username=coalesce(?,username),enabled=coalesce(?,enabled),
			traffic_limit=coalesce(?,traffic_limit),reset_day=coalesce(?,reset_day),expire_at=coalesce(?,expire_at),
			policy_group_id=coalesce(?,policy_group_id),personal_access_disabled=coalesce(?,personal_access_disabled),policy_json=coalesce(?,policy_json),remark=coalesce(?,remark),updated_at=? WHERE id=?`,
			p.Username, p.Enabled, p.TrafficLimit, p.ResetDay, p.ExpireAt, p.PolicyGroupID, p.PersonalAccessDisabled, policy, p.Remark, updatedAt, id))
	}
	if err != nil {
		return err
	}

	// Keep single-group legacy_compat membership synchronized with legacy user edits.
	if len(currentMemberships) == 0 && p.PolicyGroupID != nil && *p.PolicyGroupID > 0 {
		g, err := scanPolicyGroupTx(tx, *p.PolicyGroupID, now)
		if err != nil {
			return err
		}
		if g.Archived {
			return ErrGroupArchived
		}
		if g.MaxMembers > 0 {
			occupied, err := countOccupiedSeatsTx(tx, g.ID, now)
			if err != nil {
				return err
			}
			if occupied >= g.MaxMembers {
				return ErrGroupFull
			}
		}
		gRaw, _ := json.Marshal(g.Policy)
		policyCustomized := string(nextPolicyRaw) != string(gRaw)
		quotaCustomized := next.TrafficLimit != g.TrafficLimit || next.ResetDay != g.ResetDay
		if _, err := tx.Exec(`
			INSERT INTO group_memberships(
				user_id,group_id,source,status,occupies_seat,hold_seat,priority,started_at,expire_at,grace_until,
				traffic_mode,quota_source,quota_unlimited,traffic_limit,traffic_used,upload_used,download_used,
				reset_day,last_reset_at,policy_json,policy_customized,quota_customized,price_snapshot_json,note,
				revision,left_at,created_at,updated_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, g.ID, model.MembershipSourceLegacyCompat, model.MembershipStatusActive,
			1, 1, 100, now, next.ExpireAt, membershipGraceUntil(next.ExpireAt, g.GraceDays),
			model.TrafficModeFixed, model.QuotaSourceLegacyUser, next.TrafficLimit == 0, next.TrafficLimit,
			int64(0), int64(0), int64(0), next.ResetDay, next.LastResetAt,
			string(nextPolicyRaw), policyCustomized, quotaCustomized, "{}", "",
			int64(1), int64(0), nowTime, nowTime); err != nil {
			return err
		}
		if p.PersonalAccessDisabled == nil {
			if _, err := tx.Exec(`UPDATE users SET personal_access_disabled=1 WHERE id=?`, id); err != nil {
				return err
			}
		}
	} else if len(currentMemberships) == 1 && currentMemberships[0].QuotaSource == model.QuotaSourceLegacyUser {
		m := currentMemberships[0]
		if clearGroup {
			// Legacy single-group user detached from preset group: mark compat membership left
			// and keep their standalone personal grant active unless explicitly disabled.
			if _, err := tx.Exec(`UPDATE group_memberships SET status='left', occupies_seat=0, left_at=?, revision=revision+1, updated_at=? WHERE id=?`, now, nowTime, m.ID); err != nil {
				return err
			}
			if p.PersonalAccessDisabled == nil {
				if _, err := tx.Exec(`UPDATE users SET personal_access_disabled=0 WHERE id=?`, id); err != nil {
					return err
				}
			}
		} else if p.PolicyGroupID != nil && *p.PolicyGroupID > 0 && *p.PolicyGroupID != m.GroupID {
			g, err := scanPolicyGroupTx(tx, *p.PolicyGroupID, now)
			if err != nil {
				return err
			}
			if g.Archived {
				return ErrGroupArchived
			}
			if g.MaxMembers > 0 {
				occupied, err := countOccupiedSeatsTx(tx, g.ID, now)
				if err != nil {
					return err
				}
				if occupied >= g.MaxMembers {
					return ErrGroupFull
				}
			}
			if _, err := tx.Exec(`UPDATE group_memberships SET status='left', occupies_seat=0, left_at=?, revision=revision+1, updated_at=? WHERE id=?`, now, nowTime, m.ID); err != nil {
				return err
			}
			gRaw, _ := json.Marshal(g.Policy)
			policyCustomized := string(nextPolicyRaw) != string(gRaw)
			quotaCustomized := next.TrafficLimit != g.TrafficLimit || next.ResetDay != g.ResetDay
			if _, err := tx.Exec(`
				INSERT INTO group_memberships(
					user_id,group_id,source,status,occupies_seat,hold_seat,priority,started_at,expire_at,grace_until,
					traffic_mode,quota_source,quota_unlimited,traffic_limit,traffic_used,upload_used,download_used,
					reset_day,last_reset_at,policy_json,policy_customized,quota_customized,price_snapshot_json,note,
					revision,left_at,created_at,updated_at
				) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				id, g.ID, model.MembershipSourceLegacyCompat, model.MembershipStatusActive,
				1, 1, 100, now, next.ExpireAt, membershipGraceUntil(next.ExpireAt, g.GraceDays),
				model.TrafficModeFixed, model.QuotaSourceLegacyUser, next.TrafficLimit == 0, next.TrafficLimit,
				int64(0), int64(0), int64(0), next.ResetDay, next.LastResetAt,
				string(nextPolicyRaw), policyCustomized, quotaCustomized, "{}", "",
				int64(1), int64(0), nowTime, nowTime); err != nil {
				return err
			}
		} else if p.ExpireAt != nil || p.TrafficLimit != nil || p.ResetDay != nil || p.Policy != nil {
			g, err := scanPolicyGroupTx(tx, m.GroupID, now)
			if err != nil {
				return err
			}
			adjusted := m
			adjusted.ExpireAt = next.ExpireAt
			if p.ExpireAt != nil {
				adjusted.GraceUntil = membershipGraceUntil(next.ExpireAt, g.GraceDays)
			}
			if err := checkSeatTransition(tx, cur, m, &adjusted, g, now); err != nil {
				return err
			}
			gRaw, _ := json.Marshal(g.Policy)
			policyCustomized := string(nextPolicyRaw) != string(gRaw)
			quotaCustomized := next.TrafficLimit != g.TrafficLimit || next.ResetDay != g.ResetDay
			if _, err := tx.Exec(`
				UPDATE group_memberships
				SET grace_until=?,occupies_seat=?,expire_at=?, quota_unlimited=?, traffic_limit=?, reset_day=?, policy_json=?, policy_customized=?, quota_customized=?, revision=revision+1, updated_at=?
				WHERE id=?`,
				adjusted.GraceUntil, adjusted.OccupiesSeat, next.ExpireAt, next.TrafficLimit == 0, next.TrafficLimit, next.ResetDay, string(nextPolicyRaw), policyCustomized, quotaCustomized, nowTime, m.ID); err != nil {
				return err
			}
		}
	}

	if p.NodeQuotas != nil {
		if err := replaceUserNodeQuotasTx(tx, id, *p.NodeQuotas, nowTime); err != nil {
			return err
		}
	}

	if err := syncUserEntitlementIntervalsTx(tx, id, nowTime.UnixNano(), "user_updated"); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SuspendIfActive(id, now, until int64, limit int) (bool, error) {
	result, err := s.DB.Exec(`UPDATE users SET suspended_until=?, updated_at=? WHERE id=? AND enabled AND suspended_until<=? AND json_extract(policy_json,'$.max_online_ips')=? AND json_extract(policy_json,'$.ip_burst_action')='temp_suspend'`, until, time.Now().UTC(), id, now, limit)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) SetUserSuspendedUntil(id int64, until int64) error {
	return affected(s.DB.Exec(`UPDATE users SET suspended_until=?,updated_at=? WHERE id=?`, until, time.Now().UTC(), id))
}

func (s *Store) ClearExpiredSuspensions(now int64) ([]int64, error) {
	rows, err := s.DB.Query(`UPDATE users SET suspended_until=0,updated_at=? WHERE suspended_until>0 AND suspended_until<=? RETURNING id`, time.Now().UTC(), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) CreateUser(u model.User) (model.User, error) {
	p, e := json.Marshal(u.Policy)
	if e != nil {
		return u, e
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return u, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	nowSec := now.Unix()
	var group *model.PolicyGroup
	if u.PolicyGroupID != nil && *u.PolicyGroupID > 0 {
		g, err := scanPolicyGroupTx(tx, *u.PolicyGroupID, nowSec)
		if err != nil {
			return u, err
		}
		if g.Archived {
			return u, ErrGroupArchived
		}
		if g.MaxMembers > 0 {
			occupied, err := countOccupiedSeatsTx(tx, g.ID, nowSec)
			if err != nil {
				return u, err
			}
			if occupied >= g.MaxMembers {
				return u, ErrGroupFull
			}
		}
		group = &g
		u.PersonalAccessDisabled = true
	}

	if u.UUID == "" {
		u.UUID = uuid.NewString()
	}
	if u.Password == "" {
		u.Password = crypto.RandomHex(16)
	}
	r, e := tx.Exec(`INSERT INTO users(username,sub_token,uuid,password,enabled,traffic_limit,reset_day,expire_at,suspended_until,policy_group_id,personal_access_disabled,policy_json,remark,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		u.Username, crypto.RandomHex(32), u.UUID, u.Password, u.Enabled, u.TrafficLimit, u.ResetDay, u.ExpireAt, u.SuspendedUntil, u.PolicyGroupID, u.PersonalAccessDisabled, string(p), u.Remark, now, now)
	if e != nil {
		return u, e
	}
	u.ID, e = r.LastInsertId()
	if e != nil {
		return u, e
	}
	if group != nil {
		gRaw, _ := json.Marshal(group.Policy)
		policyCustomized := string(p) != string(gRaw)
		quotaCustomized := u.TrafficLimit != group.TrafficLimit || u.ResetDay != group.ResetDay
		graceUntil := membershipGraceUntil(u.ExpireAt, group.GraceDays)
		if _, err := tx.Exec(`
			INSERT INTO group_memberships(
				user_id,group_id,source,status,occupies_seat,hold_seat,priority,started_at,expire_at,grace_until,
				traffic_mode,quota_source,quota_unlimited,traffic_limit,traffic_used,upload_used,download_used,
				reset_day,last_reset_at,policy_json,policy_customized,quota_customized,price_snapshot_json,note,
				revision,left_at,created_at,updated_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			u.ID, group.ID, model.MembershipSourceLegacyCompat, model.MembershipStatusActive,
			1, 1, 100, nowSec, u.ExpireAt, graceUntil,
			model.TrafficModeFixed, model.QuotaSourceLegacyUser, u.TrafficLimit == 0, u.TrafficLimit,
			int64(0), int64(0), int64(0), u.ResetDay, nil,
			string(p), policyCustomized, quotaCustomized, "{}", "",
			int64(1), int64(0), now, now); err != nil {
			return u, err
		}
	}
	if err := syncUserEntitlementIntervalsTx(tx, u.ID, now.UnixNano(), "user_created"); err != nil {
		return u, err
	}
	if err := tx.Commit(); err != nil {
		return u, err
	}
	return s.GetUser(u.ID)
}

func (s *Store) CreateUserWithNodeQuotas(u model.User, quotas []NodeQuotaInput) (model.User, error) {
	if len(quotas) == 0 {
		return s.CreateUser(u)
	}
	p, e := json.Marshal(u.Policy)
	if e != nil {
		return u, e
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return u, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	u.PolicyGroupID = nil
	u.PersonalAccessDisabled = true
	if u.UUID == "" {
		u.UUID = uuid.NewString()
	}
	if u.Password == "" {
		u.Password = crypto.RandomHex(16)
	}
	r, e := tx.Exec(`INSERT INTO users(username,sub_token,uuid,password,enabled,traffic_limit,reset_day,expire_at,suspended_until,policy_group_id,personal_access_disabled,policy_json,remark,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		u.Username, crypto.RandomHex(32), u.UUID, u.Password, u.Enabled, int64(0), u.ResetDay, int64(0), u.SuspendedUntil, nil, true, string(p), u.Remark, now, now)
	if e != nil {
		return u, e
	}
	u.ID, e = r.LastInsertId()
	if e != nil {
		return u, e
	}
	if err := replaceUserNodeQuotasTx(tx, u.ID, quotas, now); err != nil {
		return u, err
	}
	if err := syncUserEntitlementIntervalsTx(tx, u.ID, now.UnixNano(), "user_created"); err != nil {
		return u, err
	}
	if err := tx.Commit(); err != nil {
		return u, err
	}
	return s.GetUser(u.ID)
}
func (s *Store) DeleteUser(id int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = affected(tx.Exec(`DELETE FROM users WHERE id=?`, id)); err != nil {
		return err
	}
	for _, table := range []string{"external_nodes", "external_subscriptions"} {
		if _, err = tx.Exec(`UPDATE `+table+` SET scope='paused',owner_id=0,updated_at=? WHERE owner_id=?`, time.Now().UTC(), id); err != nil {
			return err
		}
	}
	if err := pruneUserPolicies(context.Background(), tx); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) ResetUserToken(id int64) error {
	return affected(s.DB.Exec(`UPDATE users SET sub_token=?,updated_at=? WHERE id=?`, crypto.RandomHex(32), time.Now().UTC(), id))
}
func (s *Store) ResetUserCredentials(id int64) error {
	return affected(s.DB.Exec(`UPDATE users SET uuid=?,password=?,updated_at=? WHERE id=?`, uuid.NewString(), crypto.RandomHex(16), time.Now().UTC(), id))
}
func (s *Store) ResetUserTraffic(id int64) error {
	now := time.Now().UTC()
	return affected(s.DB.Exec(`UPDATE users SET traffic_used=0,upload_used=0,download_used=0,last_reset_at=?,updated_at=? WHERE id=?`, now, now, id))
}
