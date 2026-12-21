package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/model"
)

var (
	ErrEnrollmentInvalid  = errors.New("invalid or expired enrollment code")
	ErrEnrollmentConsumed = errors.New("enrollment code already used")
	ErrNodeNotEnrollable  = errors.New("node is disabled or stopping")
)

const enrollmentMaintenanceSchema = `
CREATE TABLE IF NOT EXISTS agent_enrollments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
	code_hash TEXT NOT NULL UNIQUE,
	deploy_method TEXT NOT NULL DEFAULT 'systemd',
	status TEXT NOT NULL DEFAULT 'issued',
	candidate_token TEXT NOT NULL DEFAULT '',
	candidate_expires_at INTEGER NOT NULL DEFAULT 0,
	expires_at INTEGER NOT NULL,
	copied_at INTEGER NOT NULL DEFAULT 0,
	consumed_at INTEGER NOT NULL DEFAULT 0,
	verified_at INTEGER NOT NULL DEFAULT 0,
	session_id TEXT NOT NULL DEFAULT '',
	agent_version TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_agent_enrollments_node ON agent_enrollments(node_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_agent_enrollments_candidate ON agent_enrollments(candidate_token) WHERE candidate_token <> '';

CREATE TABLE IF NOT EXISTS maintenance_windows (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
	reason TEXT NOT NULL DEFAULT '',
	starts_at INTEGER NOT NULL,
	ends_at INTEGER NOT NULL DEFAULT 0,
	pause_alerts INTEGER NOT NULL DEFAULT 1,
	pause_probes INTEGER NOT NULL DEFAULT 0,
	exclude_from_sub INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'active',
	affected_groups_json TEXT NOT NULL DEFAULT '[]',
	affected_user_count INTEGER NOT NULL DEFAULT 0,
	ended_at INTEGER NOT NULL DEFAULT 0,
	created_by TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_maintenance_windows_node ON maintenance_windows(node_id, status, starts_at, ends_at);
`

func migrateSchemaV11(tx *sql.Tx) error {
	if _, err := tx.Exec(enrollmentMaintenanceSchema); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO schema_migrations VALUES(11)`)
	return err
}

func hashEnrollCode(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

func scanEnrollment(r scanner) (e model.AgentEnrollment, err error) {
	err = r.Scan(&e.ID, &e.NodeID, &e.DeployMethod, &e.Status, &e.ExpiresAt, &e.CopiedAt, &e.ConsumedAt, &e.VerifiedAt, &e.HeartbeatAt, &e.ReadyAt, &e.SessionID, &e.SessionBefore, &e.AgentVersion, &e.TargetVersion, &e.ErrorCode, &e.LastError, &e.CreatedAt)
	return
}

const enrollmentSelectCols = `id,node_id,deploy_method,status,expires_at,copied_at,consumed_at,verified_at,heartbeat_at,ready_at,session_id,session_before,agent_version,target_version,error_code,last_error,created_at`

func applyEnrollmentExpiry(e *model.AgentEnrollment) {
	now := time.Now().Unix()
	if e.Status == "consumed" && e.ConsumedAt+900 <= now {
		e.Status = "expired"
	}
	if (e.Status == "issued" || e.Status == "copied") && e.ExpiresAt <= now {
		e.Status = "expired"
	}
}

type IssueEnrollmentOptions struct {
	DeployMethod  string
	TTL           time.Duration
	TargetVersion string
	SessionBefore string
}

func (s *Store) IssueAgentEnrollment(nodeID int64, deployMethod string, ttl time.Duration) (model.AgentEnrollment, error) {
	return s.IssueAgentEnrollmentEx(nodeID, IssueEnrollmentOptions{DeployMethod: deployMethod, TTL: ttl})
}

func (s *Store) IssueAgentEnrollmentEx(nodeID int64, opts IssueEnrollmentOptions) (model.AgentEnrollment, error) {
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	deployMethod := opts.DeployMethod
	if deployMethod == "" {
		deployMethod = "systemd"
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return model.AgentEnrollment{}, err
	}
	defer tx.Rollback()

	n, err := scanNode(tx.QueryRow(`SELECT `+columns+` FROM nodes WHERE id=?`, nodeID))
	if err != nil {
		return model.AgentEnrollment{}, err
	}
	if !n.Enabled || n.PendingAction != "" {
		return model.AgentEnrollment{}, ErrNodeNotEnrollable
	}
	// Revoke any prior unused enrollment codes for this node.
	if _, err := tx.Exec(`UPDATE agent_enrollments SET status='revoked', candidate_token='', event_token_hash='', download_token_hash='' WHERE node_id=? AND status IN ('issued','copied','consumed')`, nodeID); err != nil {
		return model.AgentEnrollment{}, err
	}
	rawCode := "enroll_" + crypto.RandomHex(24)
	eventToken := "ev_" + crypto.RandomHex(24)
	downloadToken := "dl_" + crypto.RandomHex(24)
	now := time.Now().UTC()
	exp := now.Add(ttl).Unix()
	res, err := tx.Exec(`
		INSERT INTO agent_enrollments(node_id,code_hash,deploy_method,status,expires_at,target_version,event_token_hash,download_token_hash,session_before,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?)`,
		nodeID, hashEnrollCode(rawCode), deployMethod, "issued", exp, strings.TrimSpace(opts.TargetVersion),
		HashScopedToken(eventToken), HashScopedToken(downloadToken), strings.TrimSpace(opts.SessionBefore), now)
	if err != nil {
		return model.AgentEnrollment{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.AgentEnrollment{}, err
	}
	e, err := scanEnrollment(tx.QueryRow(`SELECT `+enrollmentSelectCols+` FROM agent_enrollments WHERE id=?`, id))
	if err != nil {
		return model.AgentEnrollment{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.AgentEnrollment{}, err
	}
	e.EnrollCode = rawCode
	e.EventToken = eventToken
	e.DownloadToken = downloadToken
	return e, nil
}

func (s *Store) MarkEnrollmentCopied(nodeID, enrollmentID int64) (model.AgentEnrollment, error) {
	now := time.Now().Unix()
	_, err := s.DB.Exec(`
		UPDATE agent_enrollments
		SET status = CASE WHEN status='issued' THEN 'copied' ELSE status END,
		    copied_at = CASE WHEN copied_at=0 THEN ? ELSE copied_at END
		WHERE id=? AND node_id=?`, now, enrollmentID, nodeID)
	if err != nil {
		return model.AgentEnrollment{}, err
	}
	return scanEnrollment(s.Reader().QueryRow(`SELECT `+enrollmentSelectCols+` FROM agent_enrollments WHERE id=? AND node_id=?`, enrollmentID, nodeID))
}

func (s *Store) RevokeNodeEnrollments(nodeID int64) error {
	_, err := s.DB.Exec(`UPDATE agent_enrollments SET status='revoked', candidate_token='', event_token_hash='', download_token_hash='' WHERE node_id=? AND status IN ('issued','copied','consumed')`, nodeID)
	return err
}

func (s *Store) LatestAgentEnrollment(nodeID int64) (*model.AgentEnrollment, error) {
	e, err := scanEnrollment(s.Reader().QueryRow(`SELECT `+enrollmentSelectCols+` FROM agent_enrollments WHERE node_id=? ORDER BY id DESC LIMIT 1`, nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	applyEnrollmentExpiry(&e)
	return &e, nil
}

// ConsumeAgentEnrollment atomically redeems a one-time enrollment code and binds a
// candidate credential awaiting the Agent's first WebSocket handshake.
func (s *Store) ConsumeAgentEnrollment(code, candidateToken, agentVersion string) (nodeID int64, enrollmentID int64, issuedToken string, err error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return 0, 0, "", ErrEnrollmentInvalid
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, 0, "", err
	}
	defer tx.Rollback()

	var status string
	var expiresAt int64
	err = tx.QueryRow(`SELECT id, node_id, status, expires_at FROM agent_enrollments WHERE code_hash=?`, hashEnrollCode(code)).
		Scan(&enrollmentID, &nodeID, &status, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, "", ErrEnrollmentInvalid
	}
	if err != nil {
		return 0, 0, "", err
	}
	now := time.Now().Unix()
	if status == "consumed" || status == "verified" {
		return 0, 0, "", ErrEnrollmentConsumed
	}
	if status != "issued" && status != "copied" {
		return 0, 0, "", ErrEnrollmentInvalid
	}
	if expiresAt <= now {
		_, _ = tx.Exec(`UPDATE agent_enrollments SET status='expired' WHERE id=?`, enrollmentID)
		_ = tx.Commit()
		return 0, 0, "", ErrEnrollmentInvalid
	}

	n, err := scanNode(tx.QueryRow(`SELECT `+columns+` FROM nodes WHERE id=?`, nodeID))
	if err != nil {
		return 0, 0, "", err
	}
	if !n.Enabled || n.PendingAction != "" {
		return 0, 0, "", ErrNodeNotEnrollable
	}

	issuedToken = strings.TrimSpace(candidateToken)
	if issuedToken == "" {
		issuedToken = crypto.RandomHex(32)
	}
	if len(issuedToken) < 16 || len(issuedToken) > 128 {
		return 0, 0, "", errors.New("invalid candidate token length")
	}
	candExp := now + 15*60
	res, err := tx.Exec(`
		UPDATE agent_enrollments
		SET status='consumed', consumed_at=?, candidate_token=?, candidate_expires_at=?, agent_version=?
		WHERE id=? AND status IN ('issued','copied')`,
		now, issuedToken, candExp, strings.TrimSpace(agentVersion), enrollmentID)
	if err != nil {
		return 0, 0, "", err
	}
	affectedRows, err := res.RowsAffected()
	if err != nil || affectedRows != 1 {
		return 0, 0, "", ErrEnrollmentConsumed
	}
	if err := tx.Commit(); err != nil {
		return 0, 0, "", err
	}
	return nodeID, enrollmentID, issuedToken, nil
}

// NodeByCandidateToken looks up an unexpired consumed enrollment matching candidateToken.
func (s *Store) NodeByCandidateToken(token string) (model.Node, int64, error) {
	if strings.TrimSpace(token) == "" {
		return model.Node{}, 0, sql.ErrNoRows
	}
	now := time.Now().Unix()
	var enrollmentID, nodeID int64
	err := s.Reader().QueryRow(`
		SELECT id, node_id FROM agent_enrollments
		WHERE candidate_token=? AND status='consumed' AND candidate_expires_at>?
		ORDER BY id DESC LIMIT 1`, token, now).Scan(&enrollmentID, &nodeID)
	if err != nil {
		return model.Node{}, 0, err
	}
	n, err := s.GetNode(nodeID)
	if err != nil {
		return model.Node{}, 0, err
	}
	return n, enrollmentID, nil
}

// PromoteCandidateToken atomically promotes the candidate token to nodes.token and
// marks the enrollment as verified once the new Agent completes Hello.
func (s *Store) PromoteCandidateToken(nodeID, enrollmentID int64, token, sessionID, agentVersion string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var currentStatus string
	var storedCandidate string
	err = tx.QueryRow(`SELECT status, candidate_token FROM agent_enrollments WHERE id=? AND node_id=? AND consumed_at>0 AND candidate_expires_at>?`, enrollmentID, nodeID, now.Unix()).
		Scan(&currentStatus, &storedCandidate)
	if err != nil {
		return err
	}
	if token == "" || sessionID == "" || currentStatus != "consumed" || storedCandidate != token {
		return ErrEnrollmentInvalid
	}
	if _, err := tx.Exec(`UPDATE nodes SET token=?, active_enrollment_id=?, updated_at=? WHERE id=?`, token, enrollmentID, now, nodeID); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		UPDATE agent_enrollments
		SET status='verified', verified_at=?, session_id=?, agent_version=?, candidate_token=''
		WHERE id=?`, now.Unix(), sessionID, agentVersion, enrollmentID); err != nil {
		return err
	}
	return tx.Commit()
}

// --- Maintenance Windows (3E) ---

const maintenanceCols = `mw.id,mw.node_id,COALESCE(json_extract(n.config,'$.name'),''),mw.reason,mw.starts_at,mw.ends_at,mw.pause_alerts,mw.pause_probes,mw.exclude_from_sub,mw.status,mw.affected_groups_json,mw.affected_user_count,mw.ended_at,mw.created_by,mw.created_at,mw.updated_at`

func scanMaintenanceWindow(r scanner) (m model.MaintenanceWindow, err error) {
	var groupsJSON string
	err = r.Scan(&m.ID, &m.NodeID, &m.NodeName, &m.Reason, &m.StartsAt, &m.EndsAt, &m.PauseAlerts, &m.PauseProbes, &m.ExcludeFromSub, &m.Status, &groupsJSON, &m.AffectedUserCount, &m.EndedAt, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return m, err
	}
	if groupsJSON != "" {
		_ = json.Unmarshal([]byte(groupsJSON), &m.AffectedGroups)
	}
	if m.AffectedGroups == nil {
		m.AffectedGroups = []string{}
	}
	return m, nil
}

func (s *Store) ActiveMaintenanceMap(now int64) (map[int64]model.MaintenanceWindow, error) {
	rows, err := s.Reader().Query(`
		SELECT `+maintenanceCols+`
		FROM maintenance_windows mw
		LEFT JOIN nodes n ON n.id = mw.node_id
		WHERE mw.status IN ('active','scheduled')
		  AND mw.starts_at <= ?
		  AND (mw.ends_at = 0 OR mw.ends_at > ?)
		ORDER BY mw.id DESC`, now, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]model.MaintenanceWindow)
	for rows.Next() {
		w, err := scanMaintenanceWindow(rows)
		if err != nil {
			return nil, err
		}
		if _, exists := out[w.NodeID]; !exists {
			w.Status = "active"
			out[w.NodeID] = w
		}
	}
	return out, rows.Err()
}

func (s *Store) ActiveMaintenanceForNode(nodeID, now int64) (*model.MaintenanceWindow, error) {
	w, err := scanMaintenanceWindow(s.Reader().QueryRow(`
		SELECT `+maintenanceCols+`
		FROM maintenance_windows mw
		LEFT JOIN nodes n ON n.id = mw.node_id
		WHERE mw.node_id=? AND mw.status IN ('active','scheduled')
		  AND mw.starts_at <= ?
		  AND (mw.ends_at = 0 OR mw.ends_at > ?)
		ORDER BY mw.id DESC LIMIT 1`, nodeID, now, now))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	w.Status = "active"
	return &w, nil
}

func (s *Store) ListMaintenanceWindows(nodeID int64, limit int) ([]model.MaintenanceWindow, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	query := `SELECT ` + maintenanceCols + ` FROM maintenance_windows mw LEFT JOIN nodes n ON n.id = mw.node_id`
	args := []any{}
	if nodeID > 0 {
		query += ` WHERE mw.node_id=?`
		args = append(args, nodeID)
	}
	query += ` ORDER BY mw.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.Reader().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.MaintenanceWindow{}
	for rows.Next() {
		w, err := scanMaintenanceWindow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

func (s *Store) UpsertNodeMaintenance(w model.MaintenanceWindow) (model.MaintenanceWindow, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.MaintenanceWindow{}, err
	}
	defer tx.Rollback()

	nowTime := time.Now().UTC()
	now := nowTime.Unix()
	if w.StartsAt <= 0 {
		w.StartsAt = now
	}
	status := "active"
	if w.StartsAt > now {
		status = "scheduled"
	}
	if w.EndsAt > 0 && w.EndsAt <= now {
		status = "ended"
		w.EndedAt = now
	}
	// End any previously active/scheduled window on this node before inserting the new one.
	if _, err := tx.Exec(`UPDATE maintenance_windows SET status='ended', ended_at=?, updated_at=? WHERE node_id=? AND status IN ('active','scheduled')`,
		now, nowTime, w.NodeID); err != nil {
		return model.MaintenanceWindow{}, err
	}
	groupsRaw, _ := json.Marshal(w.AffectedGroups)
	if w.AffectedGroups == nil {
		groupsRaw = []byte("[]")
	}
	res, err := tx.Exec(`
		INSERT INTO maintenance_windows(
			node_id,reason,starts_at,ends_at,pause_alerts,pause_probes,exclude_from_sub,
			status,affected_groups_json,affected_user_count,ended_at,created_by,created_at,updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		w.NodeID, strings.TrimSpace(w.Reason), w.StartsAt, w.EndsAt, w.PauseAlerts, w.PauseProbes, w.ExcludeFromSub,
		status, string(groupsRaw), w.AffectedUserCount, w.EndedAt, w.CreatedBy, nowTime, nowTime)
	if err != nil {
		return model.MaintenanceWindow{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.MaintenanceWindow{}, err
	}
	created, err := scanMaintenanceWindow(tx.QueryRow(`SELECT `+maintenanceCols+` FROM maintenance_windows mw LEFT JOIN nodes n ON n.id = mw.node_id WHERE mw.id=?`, id))
	if err != nil {
		return model.MaintenanceWindow{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.MaintenanceWindow{}, err
	}
	return created, nil
}

func (s *Store) EndNodeMaintenance(nodeID int64) (int64, error) {
	nowTime := time.Now().UTC()
	res, err := s.DB.Exec(`UPDATE maintenance_windows SET status='ended', ended_at=?, updated_at=? WHERE node_id=? AND status IN ('active','scheduled')`,
		nowTime.Unix(), nowTime, nodeID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ReconcileMaintenanceWindows transitions scheduled->active and active->ended windows
// according to UTC timestamps (survives Hub restarts cleanly).
func (s *Store) ReconcileMaintenanceWindows(now int64) (activated []model.MaintenanceWindow, ended []model.MaintenanceWindow, err error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	nowTime := time.Unix(now, 0).UTC()

	aRows, err := tx.Query(`SELECT `+maintenanceCols+` FROM maintenance_windows mw LEFT JOIN nodes n ON n.id = mw.node_id WHERE mw.status='scheduled' AND mw.starts_at<=? AND (mw.ends_at=0 OR mw.ends_at>?)`, now, now)
	if err != nil {
		return nil, nil, err
	}
	for aRows.Next() {
		w, err := scanMaintenanceWindow(aRows)
		if err != nil {
			aRows.Close()
			return nil, nil, err
		}
		activated = append(activated, w)
	}
	if err := aRows.Err(); err != nil {
		aRows.Close()
		return nil, nil, err
	}
	aRows.Close()
	if len(activated) > 0 {
		if _, err := tx.Exec(`UPDATE maintenance_windows SET status='active', updated_at=? WHERE status='scheduled' AND starts_at<=? AND (ends_at=0 OR ends_at>?)`, nowTime, now, now); err != nil {
			return nil, nil, err
		}
	}

	eRows, err := tx.Query(`SELECT `+maintenanceCols+` FROM maintenance_windows mw LEFT JOIN nodes n ON n.id = mw.node_id WHERE mw.status IN ('active','scheduled') AND mw.ends_at>0 AND mw.ends_at<=?`, now)
	if err != nil {
		return nil, nil, err
	}
	for eRows.Next() {
		w, err := scanMaintenanceWindow(eRows)
		if err != nil {
			eRows.Close()
			return nil, nil, err
		}
		w.Status = "ended"
		w.EndedAt = now
		ended = append(ended, w)
	}
	if err := eRows.Err(); err != nil {
		eRows.Close()
		return nil, nil, err
	}
	eRows.Close()
	if len(ended) > 0 {
		if _, err := tx.Exec(`UPDATE maintenance_windows SET status='ended', ended_at=?, updated_at=? WHERE status IN ('active','scheduled') AND ends_at>0 AND ends_at<=?`, now, nowTime, now); err != nil {
			return nil, nil, err
		}
	}
	return activated, ended, tx.Commit()
}
