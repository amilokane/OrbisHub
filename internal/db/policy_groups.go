package db

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const policyGroupCols = `id,name,description,policy_json,traffic_limit,reset_day,created_at,updated_at`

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
	err = r.Scan(&g.ID, &g.Name, &g.Description, &raw, &g.TrafficLimit, &g.ResetDay, &g.CreatedAt, &g.UpdatedAt, &g.UserCount)
	if err == nil && raw != "" {
		err = json.Unmarshal([]byte(raw), &g.Policy)
	}
	return
}

func (s *Store) ListPolicyGroups() ([]model.PolicyGroup, error) {
	rows, err := s.Reader().Query(`SELECT pg.id,pg.name,pg.description,pg.policy_json,pg.traffic_limit,
        pg.reset_day,pg.created_at,pg.updated_at,COUNT(u.id)
		FROM policy_groups pg
		LEFT JOIN users u ON u.policy_group_id = pg.id
		GROUP BY pg.id
		ORDER BY pg.id`)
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
	return scanPolicyGroup(s.Reader().QueryRow(`SELECT pg.`+policyGroupCols+`,
		(SELECT COUNT(*) FROM users WHERE policy_group_id = pg.id)
		FROM policy_groups pg WHERE pg.id=?`, id))
}

func (s *Store) CreatePolicyGroup(g model.PolicyGroup) (model.PolicyGroup, error) {
	raw, err := json.Marshal(g.Policy)
	if err != nil {
		return g, err
	}
	now := time.Now().UTC()
	res, err := s.DB.Exec(`INSERT INTO policy_groups(name,description,policy_json,traffic_limit,reset_day,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
		g.Name, g.Description, string(raw), g.TrafficLimit, g.ResetDay, now, now)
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
	raw, err := json.Marshal(g.Policy)
	if err != nil {
		return g, err
	}
	err = affected(s.DB.Exec(`UPDATE policy_groups SET name=?,description=?,policy_json=?,traffic_limit=?,reset_day=?,updated_at=? WHERE id=?`,
		g.Name, g.Description, string(raw), g.TrafficLimit, g.ResetDay, time.Now().UTC(), g.ID))
	if err != nil {
		return g, err
	}
	return s.GetPolicyGroup(g.ID)
}

func (s *Store) DeletePolicyGroup(id int64) error {
	return affected(s.DB.Exec(`DELETE FROM policy_groups WHERE id=?`, id))
}

func (s *Store) PolicyGroupMembers(id int64) ([]model.User, error) {
	return s.queryUserRows(`SELECT `+userCols+`,0,0,NULL FROM users WHERE policy_group_id=? ORDER BY id`, false, id)
}

func (s *Store) ApplyPolicyGroupToMembers(groupID int64, includeQuota bool, activity model.UserActivityLog) ([]model.User, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	g, err := scanPolicyGroup(tx.QueryRow(`SELECT pg.`+policyGroupCols+`,
		(SELECT COUNT(*) FROM users WHERE policy_group_id = pg.id)
		FROM policy_groups pg WHERE pg.id=?`, groupID))
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(g.Policy)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if includeQuota {
		_, err = tx.Exec(`UPDATE users SET policy_json=?,traffic_limit=?,reset_day=?,updated_at=? WHERE policy_group_id=?`,
			string(raw), g.TrafficLimit, g.ResetDay, now, groupID)
	} else {
		_, err = tx.Exec(`UPDATE users SET policy_json=?,updated_at=? WHERE policy_group_id=?`,
			string(raw), now, groupID)
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at)
  SELECT id,username,?,?,?,?,?,? FROM users WHERE policy_group_id=?`, activity.Category, activity.Action, activity.Actor, activity.ClientIP, activity.Detail, now.Unix(), groupID); err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT `+userCols+`,0,0,NULL FROM users WHERE policy_group_id=? ORDER BY id`, groupID)
	if err != nil {
		return nil, err
	}
	updated, err := scanUsers(rows, false)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}
