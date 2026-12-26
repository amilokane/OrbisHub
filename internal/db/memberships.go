package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

var (
	ErrGroupFull             = errors.New("group capacity reached")
	ErrAlreadyGroupMember    = errors.New("user is already a member of this group")
	ErrGroupArchived         = errors.New("policy group is archived")
	ErrRevisionConflict      = errors.New("revision conflict")
	ErrIdempotencyConflict   = errors.New("idempotency key reused with different payload")
	ErrGroupHasActiveMembers = errors.New("group has active or historical memberships; archive or migrate members first")
	ErrMultiGroupAmbiguous   = errors.New("user belongs to multiple groups; update a specific membership instead")
)

const membershipCols = `id,user_id,group_id,source,status,occupies_seat,hold_seat,priority,started_at,expire_at,grace_until,traffic_mode,quota_source,quota_unlimited,traffic_limit,traffic_used,upload_used,download_used,reset_day,last_reset_at,policy_json,policy_customized,quota_customized,price_snapshot_json,note,revision,left_at,created_at,updated_at`

const membershipSchema = `
CREATE TABLE IF NOT EXISTS group_memberships (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	group_id INTEGER NOT NULL REFERENCES policy_groups(id) ON DELETE CASCADE,
	source TEXT NOT NULL DEFAULT 'group',
	status TEXT NOT NULL DEFAULT 'active',
	occupies_seat INTEGER NOT NULL DEFAULT 1,
	hold_seat INTEGER NOT NULL DEFAULT 1,
	priority INTEGER NOT NULL DEFAULT 100,
	started_at INTEGER NOT NULL DEFAULT 0,
	expire_at INTEGER NOT NULL DEFAULT 0,
	grace_until INTEGER NOT NULL DEFAULT 0,
	traffic_mode TEXT NOT NULL DEFAULT 'fixed',
	quota_source TEXT NOT NULL DEFAULT 'membership',
	quota_unlimited INTEGER NOT NULL DEFAULT 1,
	traffic_limit INTEGER NOT NULL DEFAULT 0,
	traffic_used INTEGER NOT NULL DEFAULT 0,
	upload_used INTEGER NOT NULL DEFAULT 0,
	download_used INTEGER NOT NULL DEFAULT 0,
	reset_day INTEGER NOT NULL DEFAULT 1,
	last_reset_at DATETIME,
	policy_json TEXT NOT NULL DEFAULT '{}',
	policy_customized INTEGER NOT NULL DEFAULT 0,
	quota_customized INTEGER NOT NULL DEFAULT 0,
	price_snapshot_json TEXT NOT NULL DEFAULT '{}',
	note TEXT NOT NULL DEFAULT '',
	revision INTEGER NOT NULL DEFAULT 1,
	left_at INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_group_memberships_current ON group_memberships(user_id, group_id) WHERE status <> 'left';
CREATE INDEX IF NOT EXISTS idx_group_memberships_user ON group_memberships(user_id, status);
CREATE INDEX IF NOT EXISTS idx_group_memberships_group ON group_memberships(group_id, status);
CREATE INDEX IF NOT EXISTS idx_group_memberships_expire ON group_memberships(expire_at);

CREATE TABLE IF NOT EXISTS entitlement_intervals (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	membership_id INTEGER REFERENCES group_memberships(id) ON DELETE SET NULL,
	group_id INTEGER REFERENCES policy_groups(id) ON DELETE SET NULL,
	node_quota_id INTEGER,
	node_id INTEGER NOT NULL DEFAULT 0,
	inbound_id INTEGER NOT NULL DEFAULT 0,
	priority INTEGER NOT NULL DEFAULT 100,
	effective_from INTEGER NOT NULL,
	effective_to INTEGER NOT NULL DEFAULT 0,
	reason TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_entitlement_intervals_lookup ON entitlement_intervals(user_id, inbound_id, effective_from, effective_to);

CREATE TABLE IF NOT EXISTS traffic_ledger (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	node_id INTEGER NOT NULL,
	stream TEXT NOT NULL DEFAULT '',
	sequence INTEGER NOT NULL DEFAULT 0,
	entry_index INTEGER NOT NULL DEFAULT 0,
	bucket_kind TEXT NOT NULL DEFAULT 'fixed',
	user_id INTEGER NOT NULL,
	membership_id INTEGER,
	group_id INTEGER,
	inbound_id INTEGER NOT NULL DEFAULT 0,
	collected_at_ns INTEGER NOT NULL,
	multiplier REAL NOT NULL DEFAULT 1,
	raw_upload INTEGER NOT NULL DEFAULT 0,
	raw_download INTEGER NOT NULL DEFAULT 0,
	billed_upload INTEGER NOT NULL DEFAULT 0,
	billed_download INTEGER NOT NULL DEFAULT 0,
	switch_reason TEXT NOT NULL DEFAULT '',
	reconcile_status TEXT NOT NULL DEFAULT 'attributed',
	created_at DATETIME NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_traffic_ledger_dedup ON traffic_ledger(node_id, stream, sequence, entry_index, bucket_kind) WHERE stream <> '';
CREATE INDEX IF NOT EXISTS idx_traffic_ledger_user_time ON traffic_ledger(user_id, collected_at_ns);
CREATE INDEX IF NOT EXISTS idx_traffic_ledger_membership ON traffic_ledger(membership_id, collected_at_ns);

CREATE TABLE IF NOT EXISTS membership_idempotency_keys (
	key TEXT PRIMARY KEY,
	fingerprint TEXT NOT NULL,
	membership_id INTEGER NOT NULL,
	created_at INTEGER NOT NULL
);
`

func migrateSchemaV10(tx *sql.Tx) error {
	alters := []struct {
		table, col, def string
	}{
		{"policy_groups", "color", "TEXT NOT NULL DEFAULT ''"},
		{"policy_groups", "max_members", "INTEGER NOT NULL DEFAULT 0"},
		{"policy_groups", "grace_days", "INTEGER NOT NULL DEFAULT 0"},
		{"policy_groups", "quota_mode", "TEXT NOT NULL DEFAULT 'fixed'"},
		{"policy_groups", "archived", "INTEGER NOT NULL DEFAULT 0"},
		{"policy_groups", "revision", "INTEGER NOT NULL DEFAULT 1"},
		{"users", "personal_access_disabled", "INTEGER NOT NULL DEFAULT 0"},
	}
	for _, a := range alters {
		exists, err := tableHasColumn(tx, a.table, a.col)
		if err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec("ALTER TABLE " + a.table + " ADD COLUMN " + a.col + " " + a.def); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(membershipSchema); err != nil {
		return err
	}
	if err := backfillLegacyMemberships(context.Background(), tx); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO schema_migrations VALUES(10)`)
	return err
}

// backfillLegacyMemberships creates a single legacy_compat membership for any user
// whose policy_group_id is set and who does not yet have a current membership in that group.
// It uses quota_source='legacy_user' so usage and limits are never double-counted, and
// disables personal_access_disabled=1 so old mode=all cannot become an extra permanent grant.
func backfillLegacyMemberships(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `
		SELECT u.id, u.policy_group_id, u.traffic_limit, u.reset_day, u.last_reset_at, u.expire_at, u.policy_json, u.created_at, u.updated_at,
		       pg.policy_json, pg.traffic_limit, pg.reset_day
		FROM users u
		JOIN policy_groups pg ON pg.id = u.policy_group_id
		WHERE u.policy_group_id IS NOT NULL
		  AND NOT EXISTS (
		      SELECT 1 FROM group_memberships gm
		      WHERE gm.user_id = u.id AND gm.group_id = u.policy_group_id AND gm.status <> 'left'
		  )
		ORDER BY u.id`)
	if err != nil {
		return err
	}
	type legacyRow struct {
		userID, groupID        int64
		uLimit, gLimit         int64
		uReset, gReset         int
		lastReset              *time.Time
		expireAt               int64
		uPolicyRaw, gPolicyRaw string
		createdAt, updatedAt   time.Time
	}
	var pending []legacyRow
	for rows.Next() {
		var r legacyRow
		if err := rows.Scan(&r.userID, &r.groupID, &r.uLimit, &r.uReset, &r.lastReset, &r.expireAt, &r.uPolicyRaw, &r.createdAt, &r.updatedAt, &r.gPolicyRaw, &r.gLimit, &r.gReset); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, r := range pending {
		var uPol, gPol model.AccessPolicy
		_ = json.Unmarshal([]byte(r.uPolicyRaw), &uPol)
		_ = json.Unmarshal([]byte(r.gPolicyRaw), &gPol)
		uCanon, _ := json.Marshal(uPol)
		gCanon, _ := json.Marshal(gPol)
		policyCustomized := string(uCanon) != string(gCanon)
		quotaCustomized := r.uLimit != r.gLimit || r.uReset != r.gReset
		unlimited := r.uLimit == 0
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO group_memberships(
				user_id,group_id,source,status,occupies_seat,hold_seat,priority,started_at,expire_at,grace_until,
				traffic_mode,quota_source,quota_unlimited,traffic_limit,traffic_used,upload_used,download_used,
				reset_day,last_reset_at,policy_json,policy_customized,quota_customized,price_snapshot_json,note,
				revision,left_at,created_at,updated_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			r.userID, r.groupID, model.MembershipSourceLegacyCompat, model.MembershipStatusActive,
			1, 1, 100, r.createdAt.UTC().Unix(), r.expireAt, int64(0),
			model.TrafficModeFixed, model.QuotaSourceLegacyUser, unlimited, r.uLimit, int64(0), int64(0), int64(0),
			r.uReset, r.lastReset, string(uCanon), policyCustomized, quotaCustomized, "{}", "",
			int64(1), int64(0), r.createdAt.UTC(), r.updatedAt.UTC(),
		); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET personal_access_disabled=1 WHERE id=?`, r.userID); err != nil {
			return err
		}
	}
	return nil
}

func scanMembership(r scanner, withJoins bool) (m model.GroupMembership, err error) {
	var rawPolicy string
	cols := []any{
		&m.ID, &m.UserID, &m.GroupID, &m.Source, &m.Status, &m.OccupiesSeat, &m.HoldSeat,
		&m.Priority, &m.StartedAt, &m.ExpireAt, &m.GraceUntil, &m.TrafficMode, &m.QuotaSource,
		&m.QuotaUnlimited, &m.TrafficLimit, &m.TrafficUsed, &m.UploadUsed, &m.DownloadUsed,
		&m.ResetDay, &m.LastResetAt, &rawPolicy, &m.PolicyCustomized, &m.QuotaCustomized,
		&m.PriceSnapshot, &m.Note, &m.Revision, &m.LeftAt, &m.CreatedAt, &m.UpdatedAt,
	}
	if withJoins {
		cols = append(cols, &m.Username, &m.GroupName, &m.GroupColor, &m.PackRemaining)
	}
	if err = r.Scan(cols...); err != nil {
		return m, err
	}
	if rawPolicy != "" {
		if err = json.Unmarshal([]byte(rawPolicy), &m.Policy); err != nil {
			return m, err
		}
	}
	return m, nil
}

const membershipSelectColumns = `SELECT gm.id,gm.user_id,gm.group_id,gm.source,gm.status,gm.occupies_seat,gm.hold_seat,gm.priority,gm.started_at,gm.expire_at,gm.grace_until,gm.traffic_mode,gm.quota_source,gm.quota_unlimited,gm.traffic_limit,gm.traffic_used,gm.upload_used,gm.download_used,gm.reset_day,gm.last_reset_at,gm.policy_json,gm.policy_customized,gm.quota_customized,gm.price_snapshot_json,gm.note,gm.revision,gm.left_at,gm.created_at,gm.updated_at,COALESCE(u.username,''),COALESCE(pg.name,''),COALESCE(pg.color,''),`
const membershipPackBalance = `(SELECT coalesce(sum(total_bytes-used_bytes),0) FROM traffic_packs WHERE membership_id=gm.id AND used_bytes<total_bytes AND (expire_at=0 OR expire_at>unixepoch()))`
const membershipFrom = ` FROM group_memberships gm
LEFT JOIN users u ON u.id = gm.user_id
LEFT JOIN policy_groups pg ON pg.id = gm.group_id`

const membershipJoinSelect = membershipSelectColumns + membershipPackBalance + membershipFrom

func (s *Store) GetGroupMembership(id int64) (model.GroupMembership, error) {
	m, err := scanMembership(s.Reader().QueryRow(membershipJoinSelect+` WHERE gm.id=?`, id), true)
	if err != nil {
		return m, err
	}
	u, err := s.getUserBare(m.UserID)
	if err == nil {
		now := time.Now().Unix()
		m.EffectiveStatus = model.MembershipEffectiveStatus(u, m, now)
		m.OccupiesSeat = model.MembershipOccupiesSeat(u, m, now)
		if m.QuotaSource == model.QuotaSourceLegacyUser {
			m.TrafficUsed = u.TrafficUsed
			m.UploadUsed = u.UploadUsed
			m.DownloadUsed = u.DownloadUsed
			m.TrafficLimit = u.TrafficLimit
			m.QuotaUnlimited = u.TrafficLimit == 0
		}
	}
	return m, nil
}

func (s *Store) ListPolicyGroupMembers(groupID int64, includeLeft bool) ([]model.GroupMembership, error) {
	where := ` WHERE gm.group_id=?`
	if !includeLeft {
		where += ` AND gm.status <> 'left'`
	}
	rows, err := s.Reader().Query(membershipJoinSelect+where+` ORDER BY gm.priority, gm.id`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.GroupMembership{}
	userIDs := make([]int64, 0)
	for rows.Next() {
		m, err := scanMembership(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
		userIDs = append(userIDs, m.UserID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	usersByID, err := s.loadBareUsersByIDs(userIDs)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	for i := range out {
		if u, ok := usersByID[out[i].UserID]; ok {
			out[i].EffectiveStatus = model.MembershipEffectiveStatus(u, out[i], now)
			out[i].OccupiesSeat = model.MembershipOccupiesSeat(u, out[i], now)
			if out[i].QuotaSource == model.QuotaSourceLegacyUser {
				out[i].TrafficUsed = u.TrafficUsed
				out[i].UploadUsed = u.UploadUsed
				out[i].DownloadUsed = u.DownloadUsed
				out[i].TrafficLimit = u.TrafficLimit
				out[i].QuotaUnlimited = u.TrafficLimit == 0
			}
		}
	}
	return out, nil
}

func (s *Store) ListUserMemberships(userID int64, includeLeft bool) ([]model.GroupMembership, error) {
	u, err := s.getUserBare(userID)
	if err != nil {
		return nil, err
	}
	where := ` WHERE gm.user_id=?`
	if !includeLeft {
		where += ` AND gm.status <> 'left'`
	}
	rows, err := s.Reader().Query(membershipJoinSelect+where+` ORDER BY gm.priority, gm.id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.GroupMembership{}
	now := time.Now().Unix()
	for rows.Next() {
		m, err := scanMembership(rows, true)
		if err != nil {
			return nil, err
		}
		m.EffectiveStatus = model.MembershipEffectiveStatus(u, m, now)
		m.OccupiesSeat = model.MembershipOccupiesSeat(u, m, now)
		if m.QuotaSource == model.QuotaSourceLegacyUser {
			m.TrafficUsed = u.TrafficUsed
			m.UploadUsed = u.UploadUsed
			m.DownloadUsed = u.DownloadUsed
			m.TrafficLimit = u.TrafficLimit
			m.QuotaUnlimited = u.TrafficLimit == 0
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) loadMembershipsByUserIDs(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, userIDs []int64, includeLeft bool) (map[int64][]model.GroupMembership, error) {
	result := make(map[int64][]model.GroupMembership)
	if len(userIDs) == 0 {
		return result, nil
	}
	unique := make([]int64, 0, len(userIDs))
	seen := make(map[int64]bool, len(userIDs))
	for _, id := range userIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return result, nil
	}
	raw, err := json.Marshal(unique)
	if err != nil {
		return nil, err
	}
	where := ` WHERE gm.user_id IN (SELECT value FROM json_each(?))`
	if !includeLeft {
		where += ` AND gm.status <> 'left'`
	}
	rows, err := q.Query(membershipJoinSelect+where+` ORDER BY gm.user_id, gm.priority, gm.id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		m, err := scanMembership(rows, true)
		if err != nil {
			return nil, err
		}
		result[m.UserID] = append(result[m.UserID], m)
	}
	return result, rows.Err()
}

func (s *Store) attachMemberships(users []model.User) error {
	return s.attachMembershipsFrom(s.Reader(), users)
}

func (s *Store) attachMembershipsFrom(query interface {
	Query(string, ...any) (*sql.Rows, error)
}, users []model.User) error {
	if len(users) == 0 {
		return nil
	}
	ids := make([]int64, len(users))
	for i := range users {
		ids[i] = users[i].ID
	}
	byUser, err := s.loadMembershipsByUserIDs(query, ids, false)
	if err != nil {
		return err
	}
	quotasByUser, err := loadNodeQuotasByUserIDs(query, ids)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	for i := range users {
		if ms := byUser[users[i].ID]; len(ms) > 0 {
			users[i].Memberships = ms
		} else {
			users[i].Memberships = nil
		}
		if qs := quotasByUser[users[i].ID]; len(qs) > 0 {
			users[i].NodeQuotas = qs
		} else {
			users[i].NodeQuotas = nil
		}
		model.SummarizeUserMemberships(&users[i], now)
	}
	return nil
}

func (s *Store) getUserBare(id int64) (model.User, error) {
	return scanUser(s.Reader().QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE id=?`, id), false)
}

func (s *Store) loadBareUsersByIDs(ids []int64) (map[int64]model.User, error) {
	out := make(map[int64]model.User)
	if len(ids) == 0 {
		return out, nil
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.Reader().Query(`SELECT `+userCols+`,0,0,NULL FROM users WHERE id IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	users, err := scanUsers(rows, false)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		out[u.ID] = u
	}
	return out, nil
}

func countOccupiedSeatsTx(tx *sql.Tx, groupID int64, now int64) (int, error) {
	var count int
	err := tx.QueryRow(`
		SELECT COUNT(*) FROM group_memberships
		WHERE group_id=? AND status <> 'left'
		  AND (
		      status = 'pending_payment'
		      OR (status = 'suspended' AND hold_seat = 1)
		      OR (status = 'active' AND (expire_at = 0 OR expire_at > ? OR grace_until > ?))
		  )`, groupID, now, now).Scan(&count)
	return count, err
}

// convertLegacyCompatMembershipsTx promotes any legacy_user-metered membership of userID
// to independent membership metering inside the current transaction, transferring existing
// account usage exactly once.
func convertLegacyCompatMembershipsTx(tx *sql.Tx, userID int64) error {
	var uLimit, uUsed, uUp, uDown int64
	var uReset int
	var uLastReset *time.Time
	err := tx.QueryRow(`SELECT traffic_limit,traffic_used,upload_used,download_used,reset_day,last_reset_at FROM users WHERE id=?`, userID).
		Scan(&uLimit, &uUsed, &uUp, &uDown, &uReset, &uLastReset)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT id FROM group_memberships WHERE user_id=? AND status<>'left' AND quota_source='legacy_user' ORDER BY id`, userID)
	if err != nil {
		return err
	}
	var compatIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		compatIDs = append(compatIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(compatIDs) == 0 {
		return nil
	}
	now := time.Now().UTC()
	for idx, mid := range compatIDs {
		up, down, used := int64(0), int64(0), int64(0)
		if idx == 0 {
			up, down, used = uUp, uDown, uUsed
		}
		if _, err := tx.Exec(`
			UPDATE group_memberships
			SET quota_source='membership', quota_unlimited=?, traffic_limit=?, traffic_used=?, upload_used=?, download_used=?, reset_day=?, last_reset_at=?, updated_at=?
			WHERE id=?`,
			uLimit == 0, uLimit, used, up, down, uReset, uLastReset, now, mid); err != nil {
			return err
		}
	}
	return nil
}

func syncUserPolicyGroupProjectionTx(tx *sql.Tx, userID int64) error {
	rows, err := tx.Query(`SELECT group_id, quota_source FROM group_memberships WHERE user_id=? AND status<>'left' ORDER BY id`, userID)
	if err != nil {
		return err
	}
	var groupIDs []int64
	var sources []string
	for rows.Next() {
		var gid int64
		var src string
		if err := rows.Scan(&gid, &src); err != nil {
			rows.Close()
			return err
		}
		groupIDs = append(groupIDs, gid)
		sources = append(sources, src)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	var personalDisabled int
	if err := tx.QueryRow(`SELECT personal_access_disabled FROM users WHERE id=?`, userID).Scan(&personalDisabled); err != nil {
		return err
	}
	// Single-group compatibility projection: set users.policy_group_id when the user has
	// exactly one current membership and no concurrent personal grant; otherwise clear it.
	if len(groupIDs) == 1 && personalDisabled == 1 && (sources[0] == model.QuotaSourceLegacyUser || sources[0] == model.QuotaSourceMembership) {
		_, err = tx.Exec(`UPDATE users SET policy_group_id=? WHERE id=?`, groupIDs[0], userID)
		return err
	}
	_, err = tx.Exec(`UPDATE users SET policy_group_id=NULL WHERE id=?`, userID)
	return err
}

type AddGroupMemberInput struct {
	GroupID              int64
	UserID               int64
	PersonalAccessAction string // "transfer" | "keep" | ""
	TransferUsage        bool
	ExpireAt             *int64
	GraceUntil           *int64
	QuotaUnlimited       *bool
	TrafficLimit         *int64
	ResetDay             *int
	Priority             *int
	Policy               *model.AccessPolicy
	Note                 string
	IdempotencyKey       string
	Fingerprint          string
	Activity             model.UserActivityLog
}

func (s *Store) AddGroupMember(in AddGroupMemberInput) (model.GroupMembership, bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.GroupMembership{}, false, err
	}
	defer tx.Rollback()

	nowTime := time.Now().UTC()
	now := nowTime.Unix()

	if in.IdempotencyKey != "" {
		var storedFP string
		var existingID int64
		err := tx.QueryRow(`SELECT fingerprint, membership_id FROM membership_idempotency_keys WHERE key=?`, in.IdempotencyKey).Scan(&storedFP, &existingID)
		if err == nil {
			if storedFP != in.Fingerprint {
				return model.GroupMembership{}, false, ErrIdempotencyConflict
			}
			m, err := scanMembership(tx.QueryRow(membershipJoinSelect+` WHERE gm.id=?`, existingID), true)
			if err != nil {
				return model.GroupMembership{}, false, err
			}
			return m, true, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return model.GroupMembership{}, false, err
		}
	}

	g, err := scanPolicyGroupTx(tx, in.GroupID, now)
	if err != nil {
		return model.GroupMembership{}, false, err
	}
	if g.Archived {
		return model.GroupMembership{}, false, ErrGroupArchived
	}

	u, err := scanUser(tx.QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE id=?`, in.UserID), false)
	if err != nil {
		return model.GroupMembership{}, false, err
	}

	var already int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM group_memberships WHERE user_id=? AND group_id=? AND status<>'left'`, in.UserID, in.GroupID).Scan(&already); err != nil {
		return model.GroupMembership{}, false, err
	}
	if already > 0 {
		return model.GroupMembership{}, false, ErrAlreadyGroupMember
	}

	if g.MaxMembers > 0 {
		occupied, err := countOccupiedSeatsTx(tx, g.ID, now)
		if err != nil {
			return model.GroupMembership{}, false, err
		}
		if occupied >= g.MaxMembers {
			return model.GroupMembership{}, false, ErrGroupFull
		}
	}

	// If user already has a legacy_compat membership in another group, convert it to
	// independent metering inside this transaction before adding the second group.
	if err := convertLegacyCompatMembershipsTx(tx, u.ID); err != nil {
		return model.GroupMembership{}, false, err
	}

	// Handle personal access transition when adding an existing user who still has personal access.
	var initialUp, initialDown, initialUsed int64
	if !u.PersonalAccessDisabled {
		action := strings.ToLower(strings.TrimSpace(in.PersonalAccessAction))
		if action == "" {
			action = "transfer"
		}
		if action == "transfer" {
			if _, err := tx.Exec(`UPDATE users SET personal_access_disabled=1, updated_at=? WHERE id=?`, nowTime, u.ID); err != nil {
				return model.GroupMembership{}, false, err
			}
			if in.TransferUsage {
				initialUp, initialDown, initialUsed = u.UploadUsed, u.DownloadUsed, u.TrafficUsed
			}
		}
	}

	policy := g.Policy
	policyCustomized := false
	if in.Policy != nil {
		policy = *in.Policy
		gCanon, _ := json.Marshal(g.Policy)
		pCanon, _ := json.Marshal(policy)
		policyCustomized = string(gCanon) != string(pCanon)
	}
	policyRaw, err := json.Marshal(policy)
	if err != nil {
		return model.GroupMembership{}, false, err
	}

	quotaUnlimited := g.TrafficLimit == 0
	trafficLimit := g.TrafficLimit
	resetDay := g.ResetDay
	quotaCustomized := false
	if in.QuotaUnlimited != nil {
		quotaUnlimited = *in.QuotaUnlimited
		if quotaUnlimited {
			trafficLimit = 0
		}
		quotaCustomized = true
	}
	if in.TrafficLimit != nil {
		trafficLimit = *in.TrafficLimit
		if in.QuotaUnlimited == nil {
			quotaUnlimited = trafficLimit == 0
		}
		quotaCustomized = true
	}
	if in.ResetDay != nil {
		resetDay = *in.ResetDay
		quotaCustomized = true
	}
	expireAt := int64(0)
	if in.ExpireAt != nil {
		expireAt = *in.ExpireAt
	}
	graceUntil := int64(0)
	if in.GraceUntil != nil {
		graceUntil = *in.GraceUntil
	} else if expireAt > 0 && g.GraceDays > 0 {
		graceUntil = expireAt + int64(g.GraceDays)*86400
	}
	priority := 100
	if in.Priority != nil && *in.Priority > 0 {
		priority = *in.Priority
	}

	res, err := tx.Exec(`
		INSERT INTO group_memberships(
			user_id,group_id,source,status,occupies_seat,hold_seat,priority,started_at,expire_at,grace_until,
			traffic_mode,quota_source,quota_unlimited,traffic_limit,traffic_used,upload_used,download_used,
			reset_day,last_reset_at,policy_json,policy_customized,quota_customized,price_snapshot_json,note,
			revision,left_at,created_at,updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		u.ID, g.ID, model.MembershipSourceGroup, model.MembershipStatusActive,
		1, 1, priority, now, expireAt, graceUntil,
		model.TrafficModeFixed, model.QuotaSourceMembership, quotaUnlimited, trafficLimit,
		initialUsed, initialUp, initialDown, resetDay, nil,
		string(policyRaw), policyCustomized, quotaCustomized, "{}", strings.TrimSpace(in.Note),
		int64(1), int64(0), nowTime, nowTime,
	)
	if err != nil {
		return model.GroupMembership{}, false, err
	}
	mid, err := res.LastInsertId()
	if err != nil {
		return model.GroupMembership{}, false, err
	}

	if in.IdempotencyKey != "" {
		if _, err := tx.Exec(`INSERT INTO membership_idempotency_keys(key,fingerprint,membership_id,created_at) VALUES(?,?,?,?)`,
			in.IdempotencyKey, in.Fingerprint, mid, now); err != nil {
			return model.GroupMembership{}, false, err
		}
	}

	if err := syncUserPolicyGroupProjectionTx(tx, u.ID); err != nil {
		return model.GroupMembership{}, false, err
	}
	if in.Activity.Action != "" {
		if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at) VALUES(?,?,?,?,?,?,?,?)`,
			u.ID, u.Username, in.Activity.Category, in.Activity.Action, in.Activity.Actor, in.Activity.ClientIP, in.Activity.Detail, now); err != nil {
			return model.GroupMembership{}, false, err
		}
	}
	if err := syncUserEntitlementIntervalsTx(tx, u.ID, nowTime.UnixNano(), "member_added"); err != nil {
		return model.GroupMembership{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return model.GroupMembership{}, false, err
	}
	m, err := s.GetGroupMembership(mid)
	return m, false, err
}

type MembershipPatch struct {
	ExpectedRevision   *int64
	Status             *string // "active" | "suspended"
	HoldSeat           *bool
	Priority           *int
	ExpireAt           *int64
	GraceUntil         *int64
	QuotaUnlimited     *bool
	TrafficLimit       *int64
	ResetDay           *int
	ResetTraffic       bool
	ClearSuspension    bool
	Policy             *model.AccessPolicy
	ResetPolicyToGroup bool
	Note               *string
}

func (s *Store) UpdateGroupMembership(id int64, patch MembershipPatch, activity model.UserActivityLog) (model.GroupMembership, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.GroupMembership{}, err
	}
	defer tx.Rollback()

	nowTime := time.Now().UTC()
	now := nowTime.Unix()

	cur, err := scanMembership(tx.QueryRow(membershipJoinSelect+` WHERE gm.id=?`, id), true)
	if err != nil {
		return model.GroupMembership{}, err
	}
	if cur.Status == model.MembershipStatusLeft {
		return model.GroupMembership{}, errors.New("cannot edit a left membership")
	}
	if patch.ExpectedRevision != nil && *patch.ExpectedRevision != cur.Revision {
		return model.GroupMembership{}, ErrRevisionConflict
	}
	u, err := scanUser(tx.QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE id=?`, cur.UserID), false)
	if err != nil {
		return model.GroupMembership{}, err
	}
	g, err := scanPolicyGroupTx(tx, cur.GroupID, now)
	if err != nil {
		return model.GroupMembership{}, err
	}

	next := cur
	if patch.Status != nil {
		switch *patch.Status {
		case model.MembershipStatusActive, model.MembershipStatusSuspended:
			next.Status = *patch.Status
		default:
			return model.GroupMembership{}, errors.New("invalid membership status")
		}
	}
	if patch.HoldSeat != nil {
		next.HoldSeat = *patch.HoldSeat
	}
	if patch.Priority != nil {
		if *patch.Priority < 1 || *patch.Priority > 10000 {
			return model.GroupMembership{}, errors.New("invalid priority")
		}
		next.Priority = *patch.Priority
	}
	if patch.ExpireAt != nil {
		if *patch.ExpireAt < 0 {
			return model.GroupMembership{}, errors.New("invalid expire_at")
		}
		next.ExpireAt = *patch.ExpireAt
		if patch.GraceUntil == nil {
			if next.ExpireAt > 0 && g.GraceDays > 0 {
				next.GraceUntil = next.ExpireAt + int64(g.GraceDays)*86400
			} else {
				next.GraceUntil = 0
			}
		}
	}
	if patch.GraceUntil != nil {
		if *patch.GraceUntil < 0 {
			return model.GroupMembership{}, errors.New("invalid grace_until")
		}
		next.GraceUntil = *patch.GraceUntil
	}
	if patch.QuotaUnlimited != nil {
		next.QuotaUnlimited = *patch.QuotaUnlimited
		if next.QuotaUnlimited {
			next.TrafficLimit = 0
		}
		next.QuotaCustomized = true
	}
	if patch.TrafficLimit != nil {
		if *patch.TrafficLimit < 0 {
			return model.GroupMembership{}, errors.New("invalid traffic_limit")
		}
		next.TrafficLimit = *patch.TrafficLimit
		if patch.QuotaUnlimited == nil {
			next.QuotaUnlimited = next.TrafficLimit == 0
		}
		next.QuotaCustomized = true
	}
	if patch.ResetDay != nil {
		if *patch.ResetDay < 0 || *patch.ResetDay > 31 {
			return model.GroupMembership{}, errors.New("invalid reset_day")
		}
		next.ResetDay = *patch.ResetDay
		next.QuotaCustomized = true
	}
	if patch.ResetPolicyToGroup {
		next.Policy = g.Policy
		next.PolicyCustomized = false
	} else if patch.Policy != nil {
		next.Policy = *patch.Policy
		gCanon, _ := json.Marshal(g.Policy)
		pCanon, _ := json.Marshal(next.Policy)
		next.PolicyCustomized = string(gCanon) != string(pCanon)
	}
	if patch.Note != nil {
		next.Note = strings.TrimSpace(*patch.Note)
	}
	if patch.ResetTraffic {
		next.TrafficUsed, next.UploadUsed, next.DownloadUsed = 0, 0, 0
		next.LastResetAt = &nowTime
	}

	if err := checkSeatTransition(tx, u, cur, &next, g, now); err != nil {
		return model.GroupMembership{}, err
	}
	next.Revision = cur.Revision + 1

	policyRaw, err := json.Marshal(next.Policy)
	if err != nil {
		return model.GroupMembership{}, err
	}
	if _, err := tx.Exec(`
		UPDATE group_memberships
		SET status=?, occupies_seat=?, hold_seat=?, priority=?, expire_at=?, grace_until=?,
		    quota_unlimited=?, traffic_limit=?, traffic_used=?, upload_used=?, download_used=?,
		    reset_day=?, last_reset_at=?, policy_json=?, policy_customized=?, quota_customized=?,
		    note=?, revision=?, updated_at=?
		WHERE id=? AND revision=?`,
		next.Status, next.OccupiesSeat, next.HoldSeat, next.Priority, next.ExpireAt, next.GraceUntil,
		next.QuotaUnlimited, next.TrafficLimit, next.TrafficUsed, next.UploadUsed, next.DownloadUsed,
		next.ResetDay, next.LastResetAt, string(policyRaw), next.PolicyCustomized, next.QuotaCustomized,
		next.Note, next.Revision, nowTime, id, cur.Revision); err != nil {
		return model.GroupMembership{}, err
	}

	// Mirror updates back to users row for single-group legacy_user compatibility.
	if next.QuotaSource == model.QuotaSourceLegacyUser {
		mirrorLimit := next.TrafficLimit
		if next.QuotaUnlimited {
			mirrorLimit = 0
		}
		if patch.ResetTraffic {
			if _, err := tx.Exec(`UPDATE users SET traffic_used=0,upload_used=0,download_used=0,last_reset_at=?,traffic_limit=?,reset_day=?,expire_at=?,policy_json=?,updated_at=? WHERE id=?`,
				nowTime, mirrorLimit, next.ResetDay, next.ExpireAt, string(policyRaw), nowTime, u.ID); err != nil {
				return model.GroupMembership{}, err
			}
		} else {
			if _, err := tx.Exec(`UPDATE users SET traffic_limit=?,reset_day=?,expire_at=?,policy_json=?,updated_at=? WHERE id=?`,
				mirrorLimit, next.ResetDay, next.ExpireAt, string(policyRaw), nowTime, u.ID); err != nil {
				return model.GroupMembership{}, err
			}
		}
	}

	if patch.ResetTraffic && patch.ClearSuspension {
		if _, err := tx.Exec(`UPDATE users SET suspended_until=0,updated_at=? WHERE id=?`, nowTime, u.ID); err != nil {
			return model.GroupMembership{}, err
		}
	}
	if patch.ResetTraffic && next.QuotaSource == model.QuotaSourceMembership && u.PersonalAccessDisabled {
		if _, err := tx.Exec(`UPDATE users SET (upload_used,download_used,traffic_used)=(SELECT coalesce(sum(upload_used),0),coalesce(sum(download_used),0),coalesce(sum(traffic_used),0) FROM group_memberships WHERE user_id=? AND status<>'left'),last_reset_at=? WHERE id=?`, u.ID, nowTime, u.ID); err != nil {
			return model.GroupMembership{}, err
		}
	}
	if activity.Action != "" {
		if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at) VALUES(?,?,?,?,?,?,?,?)`,
			u.ID, u.Username, activity.Category, activity.Action, activity.Actor, activity.ClientIP, activity.Detail, now); err != nil {
			return model.GroupMembership{}, err
		}
	}
	if err := syncUserEntitlementIntervalsTx(tx, u.ID, nowTime.UnixNano(), "membership_updated"); err != nil {
		return model.GroupMembership{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.GroupMembership{}, err
	}
	return s.GetGroupMembership(id)
}

func (s *Store) LeaveGroupMembership(id int64, expectedRevision *int64, activity model.UserActivityLog) (model.GroupMembership, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.GroupMembership{}, err
	}
	defer tx.Rollback()

	nowTime := time.Now().UTC()
	now := nowTime.Unix()
	cur, err := scanMembership(tx.QueryRow(membershipJoinSelect+` WHERE gm.id=?`, id), true)
	if err != nil {
		return model.GroupMembership{}, err
	}
	if cur.Status == model.MembershipStatusLeft {
		return cur, nil
	}
	if expectedRevision != nil && *expectedRevision != cur.Revision {
		return model.GroupMembership{}, ErrRevisionConflict
	}
	// If leaving a legacy_user membership, snapshot its final usage onto the history row first.
	if cur.QuotaSource == model.QuotaSourceLegacyUser {
		if err := convertLegacyCompatMembershipsTx(tx, cur.UserID); err != nil {
			return model.GroupMembership{}, err
		}
	}
	if _, err := tx.Exec(`
		UPDATE group_memberships
		SET status='left', occupies_seat=0, left_at=?, revision=revision+1, updated_at=?
		WHERE id=?`, now, nowTime, id); err != nil {
		return model.GroupMembership{}, err
	}
	if err := syncUserPolicyGroupProjectionTx(tx, cur.UserID); err != nil {
		return model.GroupMembership{}, err
	}
	if activity.Action != "" {
		if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at) VALUES(?,?,?,?,?,?,?,?)`,
			cur.UserID, cur.Username, activity.Category, activity.Action, activity.Actor, activity.ClientIP, activity.Detail, now); err != nil {
			return model.GroupMembership{}, err
		}
	}
	if err := syncUserEntitlementIntervalsTx(tx, cur.UserID, nowTime.UnixNano(), "membership_left"); err != nil {
		return model.GroupMembership{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.GroupMembership{}, err
	}
	return s.GetGroupMembership(id)
}

// syncUserEntitlementIntervalsTx maintains effective attribution intervals [effective_from, effective_to)
// for each (user, inbound) so delayed traffic reports can resolve historical attribution accurately.
func syncUserEntitlementIntervalsTx(tx *sql.Tx, userID int64, nowNs int64, reason string) error {
	return new(entitlementInventory).syncGrantIntervalsTx(tx, userID, nowNs, reason, nil)
}

// Both IDs are zero for the user's personal allowance.
type grantID struct {
	nodeQuotaID  int64
	membershipID int64
}

type entitlementInventory struct {
	nodes    map[int64]model.Node
	inbounds []model.Inbound
}

func (inventory *entitlementInventory) load(tx *sql.Tx) error {
	if inventory.nodes != nil {
		return nil
	}
	nRows, err := tx.Query(`SELECT ` + columns + ` FROM nodes`)
	if err != nil {
		return err
	}
	nodes := make(map[int64]model.Node)
	for nRows.Next() {
		n, err := scanNode(nRows)
		if err != nil {
			nRows.Close()
			return err
		}
		nodes[n.ID] = n
	}
	if err := nRows.Err(); err != nil {
		nRows.Close()
		return err
	}
	nRows.Close()

	inbounds, err := queryInbounds(tx, "WHERE enabled=1")
	if err != nil {
		return err
	}
	inventory.nodes, inventory.inbounds = nodes, inbounds
	return nil
}

func (inventory *entitlementInventory) syncGrantIntervalsTx(tx *sql.Tx, userID int64, nowNs int64, reason string, exhaustedAt map[grantID]int64) error {
	u, err := scanUser(tx.QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE id=?`, userID), false)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	mRows, err := tx.Query(membershipJoinSelect+` WHERE gm.user_id=? AND gm.status<>'left' ORDER BY gm.priority, gm.id`, userID)
	if err != nil {
		return err
	}
	var memberships []model.GroupMembership
	for mRows.Next() {
		m, err := scanMembership(mRows, true)
		if err != nil {
			mRows.Close()
			return err
		}
		memberships = append(memberships, m)
	}
	if err := mRows.Err(); err != nil {
		mRows.Close()
		return err
	}
	mRows.Close()
	quotasByUser, err := loadNodeQuotasByUserIDs(tx, []int64{userID})
	if err != nil {
		return err
	}
	u.NodeQuotas = quotasByUser[userID]

	// Pure personal accounts with no group memberships do not need interval rows;
	// close any open intervals if the user previously belonged to a group.
	if len(memberships) == 0 && len(u.NodeQuotas) == 0 {
		_, err := tx.Exec(`UPDATE entitlement_intervals SET effective_to=CASE WHEN effective_from>? THEN effective_from ELSE ? END WHERE user_id=? AND effective_to=0`, nowNs, nowNs, userID)
		return err
	}

	if err := inventory.load(tx); err != nil {
		return err
	}
	nowSec := nowNs / int64(time.Second)
	type desiredKey struct {
		inboundID int64
	}
	type desiredVal struct {
		createdAt    time.Time
		nodeID       int64
		membershipID int64 // 0 for personal
		groupID      int64
		nodeQuotaID  int64
		priority     int
	}
	desired := make(map[desiredKey]desiredVal)
	sources := model.UserEntitlementSources(u, memberships, nowSec)
	expiry := make(map[grantID]int64)
	for _, source := range sources {
		if source.ExpireAt > 0 {
			expiry[grantID{source.NodeQuotaID, source.MembershipID}] = max(source.ExpireAt, source.GraceUntil)
		}
	}
	at := time.Unix(0, nowNs)
	for _, in := range inventory.inbounds {
		n, ok := inventory.nodes[in.NodeID]
		if !ok || !n.Enabled {
			continue
		}
		var win model.EntitlementSource
		for index := range sources {
			if !sources[index].CreatedAt.After(at) && model.SourcesAllowInbound(u, sources[index:index+1], n, in) {
				win = sources[index]
				break
			}
		}
		if !win.Usable {
			continue
		}
		desired[desiredKey{inboundID: in.ID}] = desiredVal{
			createdAt:    win.CreatedAt,
			nodeID:       n.ID,
			membershipID: win.MembershipID,
			groupID:      win.GroupID,
			nodeQuotaID:  win.NodeQuotaID,
			priority:     win.Priority,
		}
	}

	openRows, err := tx.Query(`SELECT id, COALESCE(membership_id,0), COALESCE(group_id,0), COALESCE(node_quota_id,0), inbound_id, priority, effective_from FROM entitlement_intervals WHERE user_id=? AND effective_to=0`, userID)
	if err != nil {
		return err
	}
	type openInterval struct {
		id, membershipID, groupID, nodeQuotaID, inboundID, effectiveFrom int64
		priority                                                         int
	}
	var opens []openInterval
	for openRows.Next() {
		var oi openInterval
		if err := openRows.Scan(&oi.id, &oi.membershipID, &oi.groupID, &oi.nodeQuotaID, &oi.inboundID, &oi.priority, &oi.effectiveFrom); err != nil {
			openRows.Close()
			return err
		}
		opens = append(opens, oi)
	}
	if err := openRows.Err(); err != nil {
		openRows.Close()
		return err
	}
	openRows.Close()

	keep := make(map[int64]bool)
	nextFrom := make(map[int64]int64)
	for _, oi := range opens {
		d, ok := desired[desiredKey{inboundID: oi.inboundID}]
		if ok && d.membershipID == oi.membershipID && d.groupID == oi.groupID && d.nodeQuotaID == oi.nodeQuotaID && d.priority == oi.priority {
			keep[oi.inboundID] = true
			continue
		}
		closeAt := nowNs
		// A backlog spans multiple committed batches. The exhausting sample
		// belongs to the old grant, subsequent samples to its successor. Only
		// adjust an interval that actually contained the exhausting sample.
		grant := grantID{nodeQuotaID: oi.nodeQuotaID, membershipID: oi.membershipID}
		if at, ok := exhaustedAt[grant]; ok && at >= oi.effectiveFrom && at < nowNs {
			closeAt = at + 1
			// A newly added fallback cannot be charged for older samples.
			if !d.createdAt.IsZero() {
				closeAt = max(closeAt, min(d.createdAt.UnixNano(), nowNs))
			}
		}
		if cutoff := expiry[grant]; cutoff > 0 && cutoff <= nowSec {
			closeAt = min(closeAt, time.Unix(cutoff, 0).UnixNano())
		}
		if oi.effectiveFrom >= closeAt {
			closeAt = oi.effectiveFrom
			if _, err := tx.Exec(`DELETE FROM entitlement_intervals WHERE id=?`, oi.id); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(`UPDATE entitlement_intervals SET effective_to=? WHERE id=?`, closeAt, oi.id); err != nil {
				return err
			}
		}
		if closeAt > nextFrom[oi.inboundID] {
			nextFrom[oi.inboundID] = closeAt
		}
	}
	for k, d := range desired {
		if keep[k.inboundID] {
			continue
		}
		startNs := nowNs
		if boundary, ok := nextFrom[k.inboundID]; ok {
			startNs = boundary
		}
		if !d.createdAt.IsZero() {
			startNs = max(startNs, d.createdAt.UnixNano())
		}
		startUTC := time.Unix(0, startNs).UTC()
		var mid, gid any
		if d.membershipID > 0 {
			mid = d.membershipID
		}
		if d.groupID > 0 {
			gid = d.groupID
		}
		var quotaID any
		if d.nodeQuotaID > 0 {
			quotaID = d.nodeQuotaID
		}
		if _, err := tx.Exec(`
			INSERT INTO entitlement_intervals(user_id,membership_id,group_id,node_quota_id,node_id,inbound_id,priority,effective_from,effective_to,reason,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
			userID, mid, gid, quotaID, d.nodeID, k.inboundID, d.priority, startNs, int64(0), reason, startUTC); err != nil {
			return err
		}
	}
	return nil
}

// ExpiredMemberships returns active memberships whose expiry (and grace period, if any) has passed at `now`.
type ExpiredMembershipRecord struct {
	MembershipID int64
	UserID       int64
	Username     string
	GroupID      int64
	GroupName    string
	ExpireAt     int64
	GraceUntil   int64
}

func (s *Store) ExpiredMemberships(now int64) ([]ExpiredMembershipRecord, error) {
	rows, err := s.Reader().Query(`
		SELECT gm.id, gm.user_id, u.username, gm.group_id, pg.name, gm.expire_at, gm.grace_until
		FROM group_memberships gm
		JOIN users u ON u.id = gm.user_id
		JOIN policy_groups pg ON pg.id = gm.group_id
		WHERE u.enabled = 1
		  AND gm.status = 'active'
		  AND gm.expire_at > 0
		  AND gm.expire_at <= ?
		  AND (gm.grace_until = 0 OR gm.grace_until <= ?)
		ORDER BY gm.id`, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExpiredMembershipRecord
	for rows.Next() {
		var r ExpiredMembershipRecord
		if err := rows.Scan(&r.MembershipID, &r.UserID, &r.Username, &r.GroupID, &r.GroupName, &r.ExpireAt, &r.GraceUntil); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ReconcileMembershipSeatRelease updates occupies_seat=0 for memberships that have expired past grace.
func (s *Store) ReconcileMembershipSeatRelease(now int64) error {
	_, err := s.DB.Exec(`
		UPDATE group_memberships
		SET occupies_seat = 0
		WHERE status = 'active' AND occupies_seat = 1 AND expire_at > 0 AND expire_at <= ? AND (grace_until = 0 OR grace_until <= ?)`, now, now)
	return err
}

func (s *Store) SyncExpiredEntitlements(ids []int64, now time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var inventory entitlementInventory
	for _, id := range ids {
		if err := inventory.syncGrantIntervalsTx(tx, id, now.UnixNano(), "grant_expired", nil); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func checkSeatTransition(tx *sql.Tx, u model.User, cur model.GroupMembership, next *model.GroupMembership, g model.PolicyGroup, now int64) error {
	// Re-check seat capacity if this edit transitions the membership from non-occupying to occupying.
	wasOccupying := model.MembershipOccupiesSeat(u, cur, now)
	willOccupy := model.MembershipOccupiesSeat(u, *next, now)
	if !wasOccupying && willOccupy && g.MaxMembers > 0 {
		occupied, err := countOccupiedSeatsTx(tx, g.ID, now)
		if err != nil {
			return err
		}
		if occupied >= g.MaxMembers {
			return ErrGroupFull
		}
	}
	next.OccupiesSeat = willOccupy
	return nil
}

func patchMemberQuotaTx(tx *sql.Tx, u model.User, m model.GroupMembership, p UserPatch, now time.Time) error {
	g, err := scanPolicyGroupTx(tx, m.GroupID, now.Unix())
	if err != nil {
		return err
	}
	next := m
	if p.ExpireAt != nil {
		next.ExpireAt = *p.ExpireAt
		next.GraceUntil = 0
		if next.ExpireAt > 0 && g.GraceDays > 0 {
			next.GraceUntil = next.ExpireAt + int64(g.GraceDays)*86400
		}
	}
	if p.TrafficLimit != nil {
		next.TrafficLimit = *p.TrafficLimit
		next.QuotaUnlimited = next.TrafficLimit == 0
		next.QuotaCustomized = true
	}
	if p.ResetDay != nil {
		next.ResetDay = *p.ResetDay
		next.QuotaCustomized = true
	}
	if p.Policy != nil {
		next.Policy = *p.Policy
		next.PolicyCustomized = true
	}
	if err := checkSeatTransition(tx, u, m, &next, g, now.Unix()); err != nil {
		return err
	}
	raw, err := json.Marshal(next.Policy)
	if err != nil {
		return err
	}
	return affected(tx.Exec(`UPDATE group_memberships SET expire_at=?,grace_until=?,occupies_seat=?,traffic_limit=?,quota_unlimited=?,reset_day=?,quota_customized=?,policy_json=?,policy_customized=?,updated_at=?,revision=revision+1 WHERE id=? AND revision=?`, next.ExpireAt, next.GraceUntil, next.OccupiesSeat, next.TrafficLimit, next.QuotaUnlimited, next.ResetDay, next.QuotaCustomized, string(raw), next.PolicyCustomized, now, m.ID, m.Revision))
}

// Reconcile current grants after restoring a snapshot while preserving closed history.
func rebuildEntitlements(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT user_id FROM group_memberships WHERE status<>'left'
        UNION SELECT user_id FROM user_node_quotas
        UNION SELECT user_id FROM entitlement_intervals WHERE effective_to=0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	now := time.Now().UnixNano()
	var inventory entitlementInventory
	for _, id := range ids {
		if err := inventory.syncGrantIntervalsTx(tx, id, now, "restore", nil); err != nil {
			return err
		}
	}
	return nil
}
