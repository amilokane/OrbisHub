package db

import (
	"database/sql"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/model"
	"time"
)

const userCols = `id,username,sub_token,uuid,password,enabled,traffic_limit,traffic_used,upload_used,download_used,reset_day,last_reset_at,expire_at,suspended_until,policy_group_id,policy_json,remark,created_at,updated_at`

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
	cols := []any{&u.ID, &u.Username, &u.SubToken, &u.UUID, &u.Password, &u.Enabled, &u.TrafficLimit, &u.TrafficUsed, &u.UploadUsed, &u.DownloadUsed, &u.ResetDay, &u.LastResetAt, &u.ExpireAt, &u.SuspendedUntil, &u.PolicyGroupID, &p, &u.Remark, &u.CreatedAt, &u.UpdatedAt, &u.PullCount24h, &u.UniqueIPs24h, &u.LastPullAt}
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
	return scanUser(s.Reader().QueryRow(usersWithPullDetails+` WHERE users.id=? GROUP BY users.id`, id), true)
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
	byID := make(map[int64]model.User, len(rows))
	for _, u := range rows {
		byID[u.ID] = u
	}
	return byID, nil
}

func (s *Store) UserByName(name string) (model.User, error) {
	return scanUser(s.Reader().QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE username=?`, name), false)
}

func (s *Store) ResetAndUnsuspendUser(id int64, name string) error {
	now := time.Now().UTC()
	return affected(s.DB.Exec(`UPDATE users SET traffic_used=0,upload_used=0,download_used=0,suspended_until=0,last_reset_at=?,updated_at=? WHERE id=? AND username=?`, now, now, id, name))
}

func (s *Store) UserByToken(t string) (model.User, error) {
	return scanUser(s.Reader().QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE sub_token=?`, t), false)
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
	rows, err := s.Reader().Query(`SELECT id,username,traffic_used,traffic_limit,expire_at,suspended_until FROM users WHERE enabled AND (traffic_limit>0 OR expire_at>0) ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.User
	for rows.Next() {
		u := model.User{Enabled: true}
		if err = rows.Scan(&u.ID, &u.Username, &u.TrafficUsed, &u.TrafficLimit, &u.ExpireAt, &u.SuspendedUntil); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) ListUsers() ([]model.User, error) {
	return s.queryUserRows(usersWithPullDetails+` GROUP BY users.id ORDER BY users.id`, true)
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

// A nil field leaves the corresponding stored value intact, including when
// another writer changes that value after the handler validates the patch.
type UserPatch struct {
	Username      *string             `json:"username"`
	Enabled       *bool               `json:"enabled"`
	TrafficLimit  *int64              `json:"traffic_limit"`
	ResetDay      *int                `json:"reset_day"`
	ExpireAt      *int64              `json:"expire_at"`
	PolicyGroupID *int64              `json:"policy_group_id"`
	ClearGroup    bool                `json:"clear_policy_group,omitempty"`
	Policy        *model.AccessPolicy `json:"policy"`
	Remark        *string             `json:"remark"`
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
	setUserField(&u.Policy, p.Policy)
	setUserField(&u.Remark, p.Remark)
}

func (s *Store) PatchUser(id int64, p UserPatch) (model.User, error) {
	if err := s.WriteUserPatch(id, p); err != nil {
		return model.User{}, err
	}
	return s.GetUser(id)
}

// WriteUserPatch updates just the supplied fields without loading pull statistics.
func (s *Store) WriteUserPatch(id int64, p UserPatch) error {
	var policy *string
	if p.Policy != nil {
		b, err := json.Marshal(p.Policy)
		if err != nil {
			return err
		}
		encoded := string(b)
		policy = &encoded
	}
	var err error
	if p.ClearGroup || (p.PolicyGroupID != nil && *p.PolicyGroupID <= 0) {
		err = affected(s.DB.Exec(`UPDATE users SET username=coalesce(?,username),enabled=coalesce(?,enabled),
			traffic_limit=coalesce(?,traffic_limit),reset_day=coalesce(?,reset_day),expire_at=coalesce(?,expire_at),
			policy_group_id=NULL,policy_json=coalesce(?,policy_json),remark=coalesce(?,remark),updated_at=? WHERE id=?`,
			p.Username, p.Enabled, p.TrafficLimit, p.ResetDay, p.ExpireAt, policy, p.Remark, time.Now().UTC(), id))
	} else {
		err = affected(s.DB.Exec(`UPDATE users SET username=coalesce(?,username),enabled=coalesce(?,enabled),
			traffic_limit=coalesce(?,traffic_limit),reset_day=coalesce(?,reset_day),expire_at=coalesce(?,expire_at),
			policy_group_id=coalesce(?,policy_group_id),policy_json=coalesce(?,policy_json),remark=coalesce(?,remark),updated_at=? WHERE id=?`,
			p.Username, p.Enabled, p.TrafficLimit, p.ResetDay, p.ExpireAt, p.PolicyGroupID, policy, p.Remark, time.Now().UTC(), id))
	}
	return err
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
	now := time.Now().UTC()
	if u.UUID == "" {
		u.UUID = uuid.NewString()
	}
	if u.Password == "" {
		u.Password = crypto.RandomHex(16)
	}
	r, e := s.DB.Exec(`INSERT INTO users(username,sub_token,uuid,password,enabled,traffic_limit,reset_day,expire_at,suspended_until,policy_group_id,policy_json,remark,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		u.Username, crypto.RandomHex(32), u.UUID, u.Password, u.Enabled, u.TrafficLimit, u.ResetDay, u.ExpireAt, u.SuspendedUntil, u.PolicyGroupID, string(p), u.Remark, now, now)
	if e != nil {
		return u, e
	}
	u.ID, e = r.LastInsertId()
	if e != nil {
		return u, e
	}
	return s.GetUser(u.ID)
}
func (s *Store) DeleteUser(id int64) error {
	return affected(s.DB.Exec(`DELETE FROM users WHERE id=?`, id))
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
