package db

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const auditSchema = `
CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	actor TEXT NOT NULL,
	action TEXT NOT NULL,
	target TEXT NOT NULL DEFAULT '',
	client_ip TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'ok',
	detail TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_created ON audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_action ON audit_logs(action, created_at DESC);
`

func migrateAdminSecurityAndAudit(tx *sql.Tx) error {
	rows, err := tx.Query(`PRAGMA table_info(admins)`)
	if err != nil {
		return err
	}
	cols := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		cols[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	alters := []struct {
		col string
		sql string
	}{
		{"totp_secret", `ALTER TABLE admins ADD COLUMN totp_secret TEXT NOT NULL DEFAULT ''`},
		{"totp_enabled", `ALTER TABLE admins ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0`},
		{"totp_recovery_hashes", `ALTER TABLE admins ADD COLUMN totp_recovery_hashes TEXT NOT NULL DEFAULT '[]'`},
		{"totp_last_step", `ALTER TABLE admins ADD COLUMN totp_last_step INTEGER NOT NULL DEFAULT 0`},
	}
	for _, a := range alters {
		if !cols[a.col] {
			if _, err := tx.Exec(a.sql); err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec(auditSchema)
	return err
}

func (s *Store) EnableAdminTOTP(id int64, secret string, recoveryHashes []string, lastStep int64) error {
	if recoveryHashes == nil {
		recoveryHashes = []string{}
	}
	raw, err := json.Marshal(recoveryHashes)
	if err != nil {
		return err
	}
	err = affected(s.DB.Exec(
		`UPDATE admins SET totp_secret=?, totp_enabled=1, totp_recovery_hashes=?, totp_last_step=? WHERE id=?`,
		secret, string(raw), lastStep, id,
	))
	if err == nil {
		s.invalidateAdmin(id)
	}
	return err
}

func (s *Store) DisableAdminTOTP(id int64) error {
	err := affected(s.DB.Exec(
		`UPDATE admins SET totp_secret='', totp_enabled=0, totp_recovery_hashes='[]', totp_last_step=0 WHERE id=?`,
		id,
	))
	if err == nil {
		s.invalidateAdmin(id)
	}
	return err
}

// ConsumeAdminTOTPStep atomically records a used TOTP time step and returns
// false if the step (or a newer one) was already consumed.
func (s *Store) ConsumeAdminTOTPStep(id, step int64) (bool, error) {
	r, err := s.DB.Exec(
		`UPDATE admins SET totp_last_step=? WHERE id=? AND totp_last_step<?`,
		step, id, step,
	)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	if err == nil && n > 0 {
		s.invalidateAdmin(id)
	}
	return n > 0, err
}

func (s *Store) UpdateAdminRecoveryHashes(id int64, hashes []string) error {
	if hashes == nil {
		hashes = []string{}
	}
	raw, err := json.Marshal(hashes)
	if err != nil {
		return err
	}
	err = affected(s.DB.Exec(
		`UPDATE admins SET totp_recovery_hashes=? WHERE id=?`,
		string(raw), id,
	))
	if err == nil {
		s.invalidateAdmin(id)
	}
	return err
}

// ConsumeAdminRecoveryHashes atomically updates recovery hashes only if the
// stored JSON still matches expectedRaw, preventing concurrent replay of a
// single-use recovery code.
func (s *Store) ConsumeAdminRecoveryHashes(id int64, expectedRaw string, hashes []string) (bool, error) {
	if hashes == nil {
		hashes = []string{}
	}
	raw, err := json.Marshal(hashes)
	if err != nil {
		return false, err
	}
	r, err := s.DB.Exec(
		`UPDATE admins SET totp_recovery_hashes=? WHERE id=? AND totp_recovery_hashes=?`,
		string(raw), id, expectedRaw,
	)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	if err == nil && n > 0 {
		s.invalidateAdmin(id)
	}
	return n > 0, err
}

func (s *Store) AddAuditLog(entry model.AuditLog) error {
	if entry.CreatedAt == 0 {
		entry.CreatedAt = time.Now().Unix()
	}
	if entry.Status == "" {
		entry.Status = "ok"
	}
	_, err := s.DB.Exec(
		`INSERT INTO audit_logs(actor,action,target,client_ip,user_agent,status,detail,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		entry.Actor, entry.Action, entry.Target, entry.ClientIP, entry.UserAgent, entry.Status, entry.Detail, entry.CreatedAt,
	)
	return err
}

type AuditLogFilter struct {
	All      bool
	Visit    func(model.AuditLog) error
	Limit    int
	BeforeID int64
	Action   string
	Status   string
	Query    string
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func escapeLike(s string) string {
	return likeEscaper.Replace(s)
}

func (s *Store) QueryAuditLogs(filter AuditLogFilter, maxLimit int) ([]model.AuditLog, error) {
	if maxLimit <= 0 {
		maxLimit = 200
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	var where []string
	var args []any
	if filter.BeforeID > 0 {
		where = append(where, `id < ?`)
		args = append(args, filter.BeforeID)
	}
	if a := strings.TrimSpace(filter.Action); a != "" {
		if strings.HasSuffix(a, ".") {
			where = append(where, `action LIKE ? ESCAPE '\'`)
			args = append(args, escapeLike(a)+"%")
		} else {
			where = append(where, `action = ?`)
			args = append(args, a)
		}
	}
	if st := strings.TrimSpace(filter.Status); st != "" {
		where = append(where, `status = ?`)
		args = append(args, st)
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		like := "%" + escapeLike(q) + "%"
		where = append(where, `(actor LIKE ? ESCAPE '\' OR action LIKE ? ESCAPE '\' OR target LIKE ? ESCAPE '\' OR client_ip LIKE ? ESCAPE '\' OR detail LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like, like)
	}
	stmt := `SELECT id,actor,action,target,client_ip,user_agent,status,detail,created_at FROM audit_logs`
	if len(where) > 0 {
		stmt += ` WHERE ` + strings.Join(where, " AND ")
	}
	stmt += ` ORDER BY id DESC LIMIT ?`
	if filter.Visit != nil && filter.All {
		limit = -1
	}
	args = append(args, limit)
	rows, err := s.Reader().Query(stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AuditLog{}
	for rows.Next() {
		var item model.AuditLog
		if err := rows.Scan(&item.ID, &item.Actor, &item.Action, &item.Target, &item.ClientIP, &item.UserAgent, &item.Status, &item.Detail, &item.CreatedAt); err != nil {
			return nil, err
		}
		if filter.Visit != nil {
			if err := filter.Visit(item); err != nil {
				return nil, err
			}
		} else {
			out = append(out, item)
		}
	}
	return out, rows.Err()
}

func (s *Store) PruneAuditLogs(beforeUnix int64) error {
	_, err := s.DB.Exec(`DELETE FROM audit_logs WHERE created_at < ?`, beforeUnix)
	return err
}
