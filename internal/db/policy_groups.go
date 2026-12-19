package db

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const policyGroupCols = `id,name,description,color,policy_json,traffic_limit,reset_day,max_members,grace_days,quota_mode,archived,revision,created_at,updated_at`

const policyGroupSchema = `
CREATE TABLE IF NOT EXISTS policy_groups (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	description TEXT NOT NULL DEFAULT '',
	policy_json TEXT NOT NULL DEFAULT '{}',
	traffic_limit INTEGER NOT NULL DEFAULT 0,
	reset_day INTEGER NOT NULL DEFAULT 1,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);`

func migrateSchemaV9(tx *sql.Tx) error {
	if _, err := tx.Exec(policyGroupSchema); err != nil {
		return err
	}
	alters := []struct {
		table, col, def string
	}{
		{"admins", "session_version", "INTEGER NOT NULL DEFAULT 1"},
		{"users", "suspended_until", "INTEGER NOT NULL DEFAULT 0"},
		{"users", "policy_group_id", "INTEGER REFERENCES policy_groups(id) ON DELETE SET NULL"},
		{"relays", "extra_json", "TEXT NOT NULL DEFAULT '{}'"},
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
	_, err := tx.Exec(`INSERT INTO schema_migrations VALUES(9)`)
	return err
}

func tableHasColumn(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

func scanPolicyGroup(r scanner) (g model.PolicyGroup, err error) {
	var raw string
	err = r.Scan(
		&g.ID, &g.Name, &g.Description, &g.Color, &raw,
		&g.TrafficLimit, &g.ResetDay, &g.MaxMembers, &g.GraceDays,
		&g.QuotaMode, &g.Archived, &g.Revision,
		&g.CreatedAt, &g.UpdatedAt, &g.UserCount, &g.OccupiedSeats,
	)
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &g.Policy)
	}
	g.QuotaMode = model.TrafficModeFixed
	return
}

const policyGroupSelectWithCounts = `SELECT pg.id,pg.name,pg.description,pg.color,pg.policy_json,pg.traffic_limit,
	pg.reset_day,pg.max_members,pg.grace_days,pg.quota_mode,pg.archived,pg.revision,pg.created_at,pg.updated_at,
	(SELECT COUNT(*) FROM group_memberships gm WHERE gm.group_id = pg.id AND gm.status <> 'left'),
	(SELECT COUNT(*) FROM group_memberships gm WHERE gm.group_id = pg.id AND gm.status <> 'left'
		AND (gm.status = 'pending_payment'
			OR (gm.status = 'suspended' AND gm.hold_seat = 1)
			OR (gm.status = 'active' AND (gm.expire_at = 0 OR gm.expire_at > ? OR gm.grace_until > ?))))
	FROM policy_groups pg`

func scanPolicyGroupTx(tx *sql.Tx, id int64, now int64) (model.PolicyGroup, error) {
	return scanPolicyGroup(tx.QueryRow(policyGroupSelectWithCounts+` WHERE pg.id=?`, now, now, id))
}

func (s *Store) ListPolicyGroups() ([]model.PolicyGroup, error) {
	return s.ListPolicyGroupsWithArchived(false)
}

func (s *Store) ListPolicyGroupsWithArchived(includeArchived bool) ([]model.PolicyGroup, error) {
	now := time.Now().Unix()
	query := policyGroupSelectWithCounts
	if !includeArchived {
		query += ` WHERE pg.archived = 0`
	}
	query += ` ORDER BY pg.archived, pg.id`
	rows, err := s.Reader().Query(query, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.PolicyGroup{}
	for rows.Next() {
		g, err := scanPolicyGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) GetPolicyGroup(id int64) (model.PolicyGroup, error) {
	now := time.Now().Unix()
	return scanPolicyGroup(s.Reader().QueryRow(policyGroupSelectWithCounts+` WHERE pg.id=?`, now, now, id))
}

func (s *Store) CreatePolicyGroup(g model.PolicyGroup) (model.PolicyGroup, error) {
	raw, err := json.Marshal(g.Policy)
	if err != nil {
		return g, err
	}
	g.QuotaMode = model.TrafficModeFixed
	now := time.Now().UTC()
	res, err := s.DB.Exec(`INSERT INTO policy_groups(name,description,color,policy_json,traffic_limit,reset_day,max_members,grace_days,quota_mode,archived,revision,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.Name, g.Description, g.Color, string(raw), g.TrafficLimit, g.ResetDay, g.MaxMembers, g.GraceDays, g.QuotaMode, g.Archived, int64(1), now, now)
	if err != nil {
		return g, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return g, err
	}
	return s.GetPolicyGroup(id)
}

func (s *Store) UpdatePolicyGroup(g model.PolicyGroup) (model.PolicyGroup, error) {
	return s.UpdatePolicyGroupWithRevision(g, nil)
}

func (s *Store) UpdatePolicyGroupWithRevision(g model.PolicyGroup, expectedRevision *int64) (model.PolicyGroup, error) {
	raw, err := json.Marshal(g.Policy)
	if err != nil {
		return g, err
	}
	g.QuotaMode = model.TrafficModeFixed
	if expectedRevision != nil {
		res, err := s.DB.Exec(`UPDATE policy_groups SET name=?,description=?,color=?,policy_json=?,traffic_limit=?,reset_day=?,max_members=?,grace_days=?,quota_mode=?,archived=?,revision=revision+1,updated_at=? WHERE id=? AND revision=?`,
			g.Name, g.Description, g.Color, string(raw), g.TrafficLimit, g.ResetDay, g.MaxMembers, g.GraceDays, g.QuotaMode, g.Archived, time.Now().UTC(), g.ID, *expectedRevision)
		if err != nil {
			return g, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return g, err
		}
		if n == 0 {
			if _, gerr := s.GetPolicyGroup(g.ID); gerr != nil {
				return g, gerr
			}
			return g, ErrRevisionConflict
		}
		return s.GetPolicyGroup(g.ID)
	}
	err = affected(s.DB.Exec(`UPDATE policy_groups SET name=?,description=?,color=?,policy_json=?,traffic_limit=?,reset_day=?,max_members=?,grace_days=?,quota_mode=?,archived=?,revision=revision+1,updated_at=? WHERE id=?`,
		g.Name, g.Description, g.Color, string(raw), g.TrafficLimit, g.ResetDay, g.MaxMembers, g.GraceDays, g.QuotaMode, g.Archived, time.Now().UTC(), g.ID))
	if err != nil {
		return g, err
	}
	return s.GetPolicyGroup(g.ID)
}

func (s *Store) ArchivePolicyGroup(id int64, archived bool) (model.PolicyGroup, error) {
	err := affected(s.DB.Exec(`UPDATE policy_groups SET archived=?, revision=revision+1, updated_at=? WHERE id=?`, archived, time.Now().UTC(), id))
	if err != nil {
		return model.PolicyGroup{}, err
	}
	return s.GetPolicyGroup(id)
}

// DeletePolicyGroup preserves legacy preset-only deletion semantics (cleaning up
// compat references). Call DeletePolicyGroupChecked from HTTP handlers to protect
// groups that have independent or historical memberships.
func (s *Store) DeletePolicyGroup(id int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Restore personal access for single-group legacy_compat users whose only preset
	// group is deleted, so they don't silently lose their existing configuration.
	if _, err := tx.Exec(`
		UPDATE users SET personal_access_disabled=0
		WHERE id IN (
			SELECT gm.user_id FROM group_memberships gm
			WHERE gm.group_id=? AND gm.source='legacy_compat' AND gm.status<>'left'
			  AND NOT EXISTS (
				SELECT 1 FROM group_memberships other
				WHERE other.user_id = gm.user_id AND other.group_id <> ? AND other.status <> 'left'
			  )
		)`, id, id); err != nil {
		return err
	}
	if err := affected(tx.Exec(`DELETE FROM policy_groups WHERE id=?`, id)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeletePolicyGroupChecked(id int64) error {
	var blocking int
	if err := s.Reader().QueryRow(`
		SELECT COUNT(*) FROM group_memberships
		WHERE group_id=? AND (
			source <> 'legacy_compat'
			OR status = 'left'
			OR expire_at > 0
			OR traffic_used > 0
		)`, id).Scan(&blocking); err != nil {
		return err
	}
	if blocking > 0 {
		return ErrGroupHasActiveMembers
	}
	return s.DeletePolicyGroup(id)
}

func (s *Store) PolicyGroupMembers(id int64) ([]model.User, error) {
	users, err := s.queryUserRows(`
		SELECT `+userCols+`,0,0,NULL FROM users
		WHERE id IN (SELECT DISTINCT user_id FROM group_memberships WHERE group_id=? AND status<>'left')
		ORDER BY id`, false, id)
	if err != nil {
		return nil, err
	}
	if err := s.attachMemberships(users); err != nil {
		return nil, err
	}
	return users, nil
}

func (s *Store) ApplyPolicyGroupToMembers(groupID int64, includeQuota bool, activity model.UserActivityLog) ([]model.User, error) {
	return s.ApplyPolicyGroupToMembersWithScope(groupID, "all", includeQuota, activity)
}

// ApplyPolicyGroupToMembersWithScope applies group defaults to current group members.
// scope == "inherited" updates only non-customized fields; scope == "all" overwrites
// overrides and resets the customized flags.
func (s *Store) ApplyPolicyGroupToMembersWithScope(groupID int64, scope string, includeQuota bool, activity model.UserActivityLog) ([]model.User, error) {
	if scope == "" {
		scope = "all"
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	nowTime := time.Now().UTC()
	now := nowTime.Unix()
	g, err := scanPolicyGroupTx(tx, groupID, now)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(g.Policy)
	if err != nil {
		return nil, err
	}
	unlimited := g.TrafficLimit == 0

	rows, err := tx.Query(membershipJoinSelect+` WHERE gm.group_id=? AND gm.status<>'left' ORDER BY gm.id`, groupID)
	if err != nil {
		return nil, err
	}
	var memberships []model.GroupMembership
	for rows.Next() {
		m, err := scanMembership(rows, true)
		if err != nil {
			rows.Close()
			return nil, err
		}
		memberships = append(memberships, m)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	touchedUserIDs := make([]int64, 0, len(memberships))
	seenUser := make(map[int64]bool, len(memberships))
	for _, m := range memberships {
		updatePolicy := scope == "all" || !m.PolicyCustomized
		updateQuota := includeQuota && (scope == "all" || !m.QuotaCustomized)
		if !updatePolicy && !updateQuota {
			continue
		}
		nextPolicyRaw := ""
		if updatePolicy {
			nextPolicyRaw = string(raw)
		} else {
			b, err := json.Marshal(m.Policy)
			if err != nil {
				return nil, err
			}
			nextPolicyRaw = string(b)
		}
		nextPolicyCustomized := m.PolicyCustomized && !updatePolicy
		nextQuotaCustomized := m.QuotaCustomized && !updateQuota
		nextUnlimited := m.QuotaUnlimited
		nextLimit := m.TrafficLimit
		nextReset := m.ResetDay
		if updateQuota {
			nextUnlimited = unlimited
			nextLimit = g.TrafficLimit
			nextReset = g.ResetDay
		}
		if _, err := tx.Exec(`
			UPDATE group_memberships
			SET policy_json=?, policy_customized=?, quota_unlimited=?, traffic_limit=?, reset_day=?, quota_customized=?, revision=revision+1, updated_at=?
			WHERE id=?`,
			nextPolicyRaw, nextPolicyCustomized, nextUnlimited, nextLimit, nextReset, nextQuotaCustomized, nowTime, m.ID); err != nil {
			return nil, err
		}
		// Keep legacy_user projection mirrored for single-group compat users.
		if m.QuotaSource == model.QuotaSourceLegacyUser {
			if updatePolicy && updateQuota {
				if _, err := tx.Exec(`UPDATE users SET policy_json=?,traffic_limit=?,reset_day=?,updated_at=? WHERE id=?`,
					nextPolicyRaw, nextLimit, nextReset, nowTime, m.UserID); err != nil {
					return nil, err
				}
			} else if updatePolicy {
				if _, err := tx.Exec(`UPDATE users SET policy_json=?,updated_at=? WHERE id=?`,
					nextPolicyRaw, nowTime, m.UserID); err != nil {
					return nil, err
				}
			} else if updateQuota {
				if _, err := tx.Exec(`UPDATE users SET traffic_limit=?,reset_day=?,updated_at=? WHERE id=?`,
					nextLimit, nextReset, nowTime, m.UserID); err != nil {
					return nil, err
				}
			}
		}
		if !seenUser[m.UserID] {
			seenUser[m.UserID] = true
			touchedUserIDs = append(touchedUserIDs, m.UserID)
			if activity.Action != "" {
				if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at) VALUES(?,?,?,?,?,?,?,?)`,
					m.UserID, m.Username, activity.Category, activity.Action, activity.Actor, activity.ClientIP, activity.Detail, now); err != nil {
					return nil, err
				}
			}
			if err := syncUserEntitlementIntervalsTx(tx, m.UserID, nowTime.UnixNano(), "policy_group_apply"); err != nil {
				return nil, err
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if len(touchedUserIDs) == 0 {
		return []model.User{}, nil
	}
	byID, err := s.UsersForBatch(touchedUserIDs)
	if err != nil {
		return nil, err
	}
	updated := make([]model.User, 0, len(touchedUserIDs))
	for _, uid := range touchedUserIDs {
		if u, ok := byID[uid]; ok {
			updated = append(updated, u)
		}
	}
	return updated, nil
}
