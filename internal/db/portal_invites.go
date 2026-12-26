package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/model"
	"strings"
	"time"
)

func migrateSchemaV16(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS alerts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			node_id INTEGER NOT NULL DEFAULT 0,
			rule_key TEXT NOT NULL,
			severity TEXT NOT NULL DEFAULT 'warning',
			status TEXT NOT NULL DEFAULT 'open',
			title TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '',
			muted_until INTEGER NOT NULL DEFAULT 0,
			fired_at INTEGER NOT NULL,
			resolved_at INTEGER NOT NULL DEFAULT 0,
			duration_sec INTEGER NOT NULL DEFAULT 0,
			ack_by TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_alerts_status_fired ON alerts(status, fired_at DESC)`,
		`CREATE TABLE IF NOT EXISTS digest_dispatch_log (
			digest_key TEXT PRIMARY KEY,
			sent_at INTEGER NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS invitations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code_hash TEXT NOT NULL UNIQUE,
			group_id INTEGER NOT NULL REFERENCES policy_groups(id) ON DELETE CASCADE,
			max_uses INTEGER NOT NULL DEFAULT 1,
			used_count INTEGER NOT NULL DEFAULT 0,
			expires_at INTEGER NOT NULL,
			require_approval INTEGER NOT NULL DEFAULT 1,
			allow_waitlist INTEGER NOT NULL DEFAULT 1,
			trial_days INTEGER NOT NULL DEFAULT 0,
			revoked INTEGER NOT NULL DEFAULT 0,
			created_by TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS join_requests (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			invitation_id INTEGER NOT NULL DEFAULT 0,
			group_id INTEGER NOT NULL REFERENCES policy_groups(id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL DEFAULT 0,
			membership_id INTEGER NOT NULL DEFAULT 0,
			requester_name TEXT NOT NULL DEFAULT '',
			contact TEXT NOT NULL DEFAULT '',
			request_type TEXT NOT NULL DEFAULT 'join',
			status TEXT NOT NULL DEFAULT 'pending',
			idempotency_key TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			reviewed_by TEXT NOT NULL DEFAULT '',
			reviewed_at INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_join_requests_idem ON join_requests(idempotency_key) WHERE idempotency_key <> ''`,
		`CREATE INDEX IF NOT EXISTS idx_join_requests_status ON join_requests(status, id DESC)`,
		`CREATE TABLE IF NOT EXISTS waitlist_entries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id INTEGER NOT NULL REFERENCES policy_groups(id) ON DELETE CASCADE,
			request_id INTEGER NOT NULL DEFAULT 0,
			user_id INTEGER NOT NULL DEFAULT 0,
			requester_name TEXT NOT NULL DEFAULT '',
			contact TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'waiting',
			hold_until INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_waitlist_group_status ON waitlist_entries(group_id, status, id ASC)`,
		`CREATE TABLE IF NOT EXISTS rider_pairings (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			code_hash TEXT NOT NULL UNIQUE,
			expires_at INTEGER NOT NULL,
			consumed_at INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS rider_sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			token_hash TEXT NOT NULL UNIQUE,
			expires_at INTEGER NOT NULL,
			revoked INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS rider_bindings (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			channel TEXT NOT NULL DEFAULT 'telegram',
			external_id TEXT NOT NULL,
			external_handle TEXT NOT NULL DEFAULT '',
			notify_expiry INTEGER NOT NULL DEFAULT 1,
			notify_quota INTEGER NOT NULL DEFAULT 1,
			notify_maintenance INTEGER NOT NULL DEFAULT 1,
			notify_requests INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(user_id, channel)
		)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// --- Alerts ---

func (s *Store) UpdateAlertStatus(id int64, status, ackBy string, mutedUntil int64) (model.AlertRecord, error) {
	nowUnix := time.Now().UTC().Unix()
	var firedAt int64
	if err := s.Reader().QueryRow(`SELECT fired_at FROM alerts WHERE id = ?`, id).Scan(&firedAt); err != nil {
		return model.AlertRecord{}, err
	}
	var resolvedAt, dur int64
	if status == "resolved" {
		resolvedAt = nowUnix
		dur = max(int64(0), nowUnix-firedAt)
	}
	_, err := s.DB.Exec(`UPDATE alerts SET status = COALESCE(NULLIF(?,''), status), ack_by = COALESCE(NULLIF(?,''), ack_by),
		muted_until = CASE WHEN ? > 0 THEN ? ELSE muted_until END,
		resolved_at = CASE WHEN ? > 0 THEN ? ELSE resolved_at END,
		duration_sec = CASE WHEN ? > 0 THEN ? ELSE duration_sec END
		WHERE id = ?`, status, ackBy, mutedUntil, mutedUntil, resolvedAt, resolvedAt, dur, dur, id)
	if err != nil {
		return model.AlertRecord{}, err
	}
	var out model.AlertRecord
	err = s.Reader().QueryRow(`SELECT id,node_id,rule_key,severity,status,title,detail,muted_until,fired_at,resolved_at,duration_sec,ack_by FROM alerts WHERE id = ?`, id).
		Scan(&out.ID, &out.NodeID, &out.RuleKey, &out.Severity, &out.Status, &out.Title, &out.Detail, &out.MutedUntil, &out.FiredAt, &out.ResolvedAt, &out.DurationSec, &out.AckBy)
	return out, err
}

func (s *Store) ListAlerts(status string, limit int) ([]model.AlertRecord, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT id,node_id,rule_key,severity,status,title,detail,muted_until,fired_at,resolved_at,duration_sec,ack_by FROM alerts`
	args := []any{}
	if status != "" {
		q += ` WHERE status = ?`
		args = append(args, status)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.Reader().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AlertRecord{}
	for rows.Next() {
		var a model.AlertRecord
		if err := rows.Scan(&a.ID, &a.NodeID, &a.RuleKey, &a.Severity, &a.Status, &a.Title, &a.Detail, &a.MutedUntil, &a.FiredAt, &a.ResolvedAt, &a.DurationSec, &a.AckBy); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) IssueRiderPairingCode(userID int64, ttl time.Duration) (model.RiderPairingCode, error) {
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	code := "PAIR-" + strings.ToUpper(crypto.RandomHex(4))
	exp := time.Now().UTC().Add(ttl).Unix()
	res, err := s.DB.Exec(`INSERT INTO rider_pairings(user_id,code_hash,expires_at) VALUES(?,?,?)`,
		userID, sha256Hex(code), exp)
	if err != nil {
		return model.RiderPairingCode{}, err
	}
	id, _ := res.LastInsertId()
	return model.RiderPairingCode{ID: id, UserID: userID, Code: code, ExpiresAt: exp}, nil
}

func (s *Store) VerifyRiderPairingCode(userID int64, code string) (model.RiderSession, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.RiderSession{}, err
	}
	defer tx.Rollback()

	nowUnix := time.Now().UTC().Unix()
	var pairingID, pUserID, exp int64
	var consumed int64
	err = tx.QueryRow(`SELECT id, user_id, expires_at, consumed_at FROM rider_pairings WHERE code_hash = ?`, sha256Hex(strings.TrimSpace(code))).
		Scan(&pairingID, &pUserID, &exp, &consumed)
	if err != nil {
		return model.RiderSession{}, errors.New("invalid pairing code")
	}
	if userID > 0 && pUserID != userID {
		return model.RiderSession{}, errors.New("pairing code does not match user")
	}
	if consumed > 0 {
		return model.RiderSession{}, errors.New("pairing code already used")
	}
	if nowUnix > exp {
		return model.RiderSession{}, errors.New("pairing code expired")
	}
	if _, err := tx.Exec(`UPDATE rider_pairings SET consumed_at = ? WHERE id = ?`, nowUnix, pairingID); err != nil {
		return model.RiderSession{}, err
	}
	sessToken := "rs_" + crypto.RandomHex(24)
	sessExp := nowUnix + 86400
	res, err := tx.Exec(`INSERT INTO rider_sessions(user_id,token_hash,expires_at,revoked) VALUES(?,?,?,0)`,
		pUserID, sha256Hex(sessToken), sessExp)
	if err != nil {
		return model.RiderSession{}, err
	}
	sid, _ := res.LastInsertId()
	if err := tx.Commit(); err != nil {
		return model.RiderSession{}, err
	}
	return model.RiderSession{ID: sid, UserID: pUserID, Token: sessToken, ExpiresAt: sessExp}, nil
}

func (s *Store) AuthenticateRiderSession(rawToken string) (model.RiderSession, error) {
	var sess model.RiderSession
	var revoked int
	err := s.Reader().QueryRow(`SELECT id,user_id,expires_at,revoked FROM rider_sessions WHERE token_hash = ?`, sha256Hex(strings.TrimSpace(rawToken))).
		Scan(&sess.ID, &sess.UserID, &sess.ExpiresAt, &revoked)
	if err != nil {
		return sess, errors.New("invalid rider session")
	}
	if revoked != 0 || time.Now().UTC().Unix() > sess.ExpiresAt {
		return sess, errors.New("rider session expired or revoked")
	}
	return sess, nil
}

func (s *Store) UpsertRiderBinding(b model.RiderBinding) (model.RiderBinding, error) {
	if b.Channel == "" {
		b.Channel = "telegram"
	}
	_, err := s.DB.Exec(`INSERT INTO rider_bindings(user_id,channel,external_id,external_handle,notify_expiry,notify_quota,notify_maintenance,notify_requests)
		VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(user_id,channel) DO UPDATE SET
			external_id=excluded.external_id, external_handle=excluded.external_handle,
			notify_expiry=excluded.notify_expiry, notify_quota=excluded.notify_quota,
			notify_maintenance=excluded.notify_maintenance, notify_requests=excluded.notify_requests`,
		b.UserID, b.Channel, b.ExternalID, b.ExternalHandle, b.NotifyExpiry, b.NotifyQuota, b.NotifyMaintenance, b.NotifyRequests)
	if err != nil {
		return b, err
	}
	return s.GetRiderBinding(b.UserID, b.Channel)
}

func (s *Store) AlertRiderBindings(channel string) (map[int64]model.RiderBinding, error) {
	rows, err := s.Reader().Query(`SELECT user_id,external_id,notify_expiry,notify_quota FROM rider_bindings WHERE channel=? AND (notify_expiry OR notify_quota)`, channel)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := make(map[int64]model.RiderBinding)
	for rows.Next() {
		var binding model.RiderBinding
		if err := rows.Scan(&binding.UserID, &binding.ExternalID, &binding.NotifyExpiry, &binding.NotifyQuota); err != nil {
			return nil, err
		}
		bindings[binding.UserID] = binding
	}
	return bindings, rows.Err()
}

func (s *Store) GetRiderBinding(userID int64, channel string) (model.RiderBinding, error) {
	var b model.RiderBinding
	var ne, nq, nm, nr int
	err := s.Reader().QueryRow(`SELECT id,user_id,channel,external_id,external_handle,notify_expiry,notify_quota,notify_maintenance,notify_requests,created_at
		FROM rider_bindings WHERE user_id = ? AND channel = ?`, userID, channel).
		Scan(&b.ID, &b.UserID, &b.Channel, &b.ExternalID, &b.ExternalHandle, &ne, &nq, &nm, &nr, &b.CreatedAt)
	if err != nil {
		return b, err
	}
	b.NotifyExpiry = ne != 0
	b.NotifyQuota = nq != 0
	b.NotifyMaintenance = nm != 0
	b.NotifyRequests = nr != 0
	return b, nil
}

func (s *Store) ConsumeRiderPairingCode(code string) (int64, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	nowUnix := time.Now().UTC().Unix()
	var pairingID, pUserID, exp, consumed int64
	err = tx.QueryRow(`SELECT id, user_id, expires_at, consumed_at FROM rider_pairings WHERE code_hash = ?`, sha256Hex(strings.TrimSpace(code))).
		Scan(&pairingID, &pUserID, &exp, &consumed)
	if err != nil {
		return 0, errors.New("invalid pairing code")
	}
	if consumed > 0 {
		return 0, errors.New("pairing code already used")
	}
	if nowUnix > exp {
		return 0, errors.New("pairing code expired")
	}
	if _, err := tx.Exec(`UPDATE rider_pairings SET consumed_at = ? WHERE id = ?`, nowUnix, pairingID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return pUserID, nil
}

func (s *Store) GetRiderBindingByExternalID(channel, externalID string) (model.RiderBinding, error) {
	var b model.RiderBinding
	var ne, nq, nm, nr int
	err := s.Reader().QueryRow(`SELECT id,user_id,channel,external_id,external_handle,notify_expiry,notify_quota,notify_maintenance,notify_requests,created_at
		FROM rider_bindings WHERE channel = ? AND external_id = ? ORDER BY id DESC LIMIT 1`, channel, strings.TrimSpace(externalID)).
		Scan(&b.ID, &b.UserID, &b.Channel, &b.ExternalID, &b.ExternalHandle, &ne, &nq, &nm, &nr, &b.CreatedAt)
	if err != nil {
		return b, err
	}
	b.NotifyExpiry = ne != 0
	b.NotifyQuota = nq != 0
	b.NotifyMaintenance = nm != 0
	b.NotifyRequests = nr != 0
	return b, nil
}

func (s *Store) DeleteRiderBinding(userID int64, channel string) error {
	_, err := s.DB.Exec(`DELETE FROM rider_bindings WHERE user_id = ? AND channel = ?`, userID, channel)
	return err
}
