package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/model"
)

var (
	ErrNodeIdempotencyConflict    = errors.New("idempotency key reused with different request")
	ErrNodeIdempotencyDeleted     = errors.New("original host was deleted")
	ErrInboundIdempotencyConflict = errors.New("idempotency key reused with different request")
	ErrInitVersionConflict        = errors.New("initialization plan changed; reload and retry")
)

const schemaV21Tables = `
CREATE TABLE IF NOT EXISTS node_idempotency_keys (
	admin_id INTEGER NOT NULL,
	key TEXT NOT NULL,
	request_hash TEXT NOT NULL,
	node_id INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (admin_id, key)
);
CREATE INDEX IF NOT EXISTS idx_node_idempotency_created ON node_idempotency_keys(created_at);

CREATE TABLE IF NOT EXISTS inbound_idempotency_keys (
	admin_id INTEGER NOT NULL,
	scope TEXT NOT NULL,
	target_id INTEGER NOT NULL,
	key TEXT NOT NULL,
	request_hash TEXT NOT NULL,
	deployment_id INTEGER NOT NULL DEFAULT 0,
	result_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (admin_id, scope, target_id, key)
);
CREATE INDEX IF NOT EXISTS idx_inbound_idempotency_created ON inbound_idempotency_keys(created_at);

CREATE TABLE IF NOT EXISTS inbound_publish_states (
	inbound_id INTEGER PRIMARY KEY REFERENCES inbounds(id) ON DELETE CASCADE,
	node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
	kernel_type TEXT NOT NULL,
	publish_status TEXT NOT NULL DEFAULT 'published',
	isolated INTEGER NOT NULL DEFAULT 0,
	deployment_id INTEGER NOT NULL DEFAULT 0,
	expected_hash TEXT NOT NULL DEFAULT '',
	confirmed_hash TEXT NOT NULL DEFAULT '',
	cert_fingerprint TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_inbound_publish_node_kernel ON inbound_publish_states(node_id, kernel_type, publish_status);

CREATE TABLE IF NOT EXISTS runtime_auth_snapshots (
	node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
	kernel_type TEXT NOT NULL,
	confirmed_hash TEXT NOT NULL,
	session_id TEXT NOT NULL DEFAULT '',
	confirmed_at INTEGER NOT NULL,
	inbounds_json TEXT NOT NULL DEFAULT '[]',
	grants_json TEXT NOT NULL DEFAULT '{}',
	PRIMARY KEY (node_id, kernel_type)
);

CREATE TABLE IF NOT EXISTS inbound_deployments (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
	kind TEXT NOT NULL DEFAULT 'single',
	blueprint_id TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'saved',
	execution_id TEXT NOT NULL DEFAULT '',
	task_id INTEGER NOT NULL DEFAULT 0,
	summary_json TEXT NOT NULL DEFAULT '{}',
	last_error TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_inbound_deployments_node ON inbound_deployments(node_id, id DESC);

CREATE TABLE IF NOT EXISTS inbound_deployment_items (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	deployment_id INTEGER NOT NULL REFERENCES inbound_deployments(id) ON DELETE CASCADE,
	node_id INTEGER NOT NULL,
	inbound_id INTEGER NOT NULL DEFAULT 0,
	item_key TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	kernel_type TEXT NOT NULL DEFAULT '',
	protocol TEXT NOT NULL DEFAULT '',
	port INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'saved',
	publish_status TEXT NOT NULL DEFAULT '',
	expected_hash TEXT NOT NULL DEFAULT '',
	cert_fingerprint TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_inbound_deploy_items_dep ON inbound_deployment_items(deployment_id, id);
CREATE INDEX IF NOT EXISTS idx_inbound_deploy_items_inb ON inbound_deployment_items(inbound_id);

CREATE TABLE IF NOT EXISTS node_initializations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	node_id INTEGER NOT NULL UNIQUE REFERENCES nodes(id) ON DELETE CASCADE,
	version INTEGER NOT NULL DEFAULT 1,
	mode TEXT NOT NULL DEFAULT 'agent_only',
	status TEXT NOT NULL DEFAULT 'draft',
	enrollment_id INTEGER NOT NULL DEFAULT 0,
	execution_id TEXT NOT NULL DEFAULT '',
	session_id TEXT NOT NULL DEFAULT '',
	spec_json TEXT NOT NULL DEFAULT '{}',
	progress_json TEXT NOT NULL DEFAULT '{}',
	failed_stage TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_node_init_status ON node_initializations(status, node_id);

CREATE TABLE IF NOT EXISTS agent_install_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	enrollment_id INTEGER NOT NULL REFERENCES agent_enrollments(id) ON DELETE CASCADE,
	node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
	seq INTEGER NOT NULL,
	stage TEXT NOT NULL,
	result TEXT NOT NULL,
	error_code TEXT NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	detail TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	UNIQUE (enrollment_id, seq)
);
`

func migrateSchemaV21(tx *sql.Tx) error {
	if _, err := tx.Exec(schemaV21Tables); err != nil {
		return err
	}
	for _, col := range []struct{ table, name, definition string }{
		{"nodes", "active_enrollment_id", "INTEGER NOT NULL DEFAULT 0"},
		{"agent_enrollments", "heartbeat_at", "INTEGER NOT NULL DEFAULT 0"},
		{"agent_enrollments", "ready_at", "INTEGER NOT NULL DEFAULT 0"},
		{"agent_enrollments", "target_version", "TEXT NOT NULL DEFAULT ''"},
		{"agent_enrollments", "event_token_hash", "TEXT NOT NULL DEFAULT ''"},
		{"agent_enrollments", "download_token_hash", "TEXT NOT NULL DEFAULT ''"},
		{"agent_enrollments", "session_before", "TEXT NOT NULL DEFAULT ''"},
		{"agent_enrollments", "error_code", "TEXT NOT NULL DEFAULT ''"},
		{"host_templates", "schema_version", "INTEGER NOT NULL DEFAULT 1"},
		{"host_templates", "revision", "TEXT NOT NULL DEFAULT ''"},
		{"host_templates", "profile_json", "TEXT NOT NULL DEFAULT '{}'"},
	} {
		if err := ensureTableColumn(tx, col.table, col.name, col.definition); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_enroll_event_token ON agent_enrollments(event_token_hash) WHERE event_token_hash <> '';
		CREATE INDEX IF NOT EXISTS idx_enroll_download_token ON agent_enrollments(download_token_hash) WHERE download_token_hash <> '';
	`); err != nil {
		return err
	}
	return nil
}

// --- Batch A: Idempotent Host Creation (with optional initialization plan) ---

const idempotencyRetentionSeconds = 24 * 3600

func (s *Store) CreateNodeIdempotent(adminID int64, key, requestHash string, n model.Node, initSpec *model.NodeInitializationSpec) (created model.Node, deduped bool, err error) {
	if err := n.ValidateAccess(); err != nil {
		return n, false, err
	}
	prepareNodeConfig(&n)
	n.Tags = model.NormalizeTags(n.Tags)
	b, err := json.Marshal(n)
	if err != nil {
		return n, false, err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return n, false, err
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	nowUnix := now.Unix()
	key = strings.TrimSpace(key)
	if key != "" {
		_, _ = tx.Exec(`DELETE FROM node_idempotency_keys WHERE created_at < ?`, nowUnix-idempotencyRetentionSeconds)
		var savedHash string
		var savedNodeID int64
		qerr := tx.QueryRow(`SELECT request_hash, node_id FROM node_idempotency_keys WHERE admin_id=? AND key=?`, adminID, key).Scan(&savedHash, &savedNodeID)
		if qerr == nil {
			if savedHash != requestHash {
				return model.Node{}, false, ErrNodeIdempotencyConflict
			}
			existing, getErr := scanNode(tx.QueryRow(`SELECT `+columns+` FROM nodes WHERE id=?`, savedNodeID))
			if errors.Is(getErr, sql.ErrNoRows) {
				return model.Node{}, false, ErrNodeIdempotencyDeleted
			}
			if getErr != nil {
				return model.Node{}, false, getErr
			}
			_ = tx.Rollback()
			existing.Kernels, _ = s.ListKernels(existing.ID)
			if initObj, ierr := s.GetNodeInitialization(existing.ID); ierr == nil {
				existing.Initialization = initObj
			}
			return existing, true, nil
		}
		if !errors.Is(qerr, sql.ErrNoRows) {
			return model.Node{}, false, qerr
		}
	}

	tok := crypto.RandomHex(32)
	res, err := tx.Exec(`INSERT INTO nodes(token,config,created_at,updated_at) VALUES(?,?,?,?)`, tok, string(b), now, now)
	if err != nil {
		return model.Node{}, false, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return model.Node{}, false, err
	}
	if key != "" {
		if _, err := tx.Exec(`INSERT INTO node_idempotency_keys(admin_id,key,request_hash,node_id,created_at) VALUES(?,?,?,?,?)`,
			adminID, key, requestHash, id, nowUnix); err != nil {
			return model.Node{}, false, err
		}
	}
	if initSpec != nil && initSpec.Mode != "" && initSpec.Mode != "agent_only" {
		specBytes, merr := json.Marshal(initSpec)
		if merr != nil {
			return model.Node{}, false, merr
		}
		initStatus := "draft"
		if initSpec.AutoStart && n.Enabled {
			initStatus = "waiting_agent"
		}
		if _, err := tx.Exec(`INSERT INTO node_initializations(node_id,version,mode,status,spec_json,progress_json,created_at,updated_at)
			VALUES(?,1,?,?,?,'{}',?,?)`, id, initSpec.Mode, initStatus, string(specBytes), nowUnix, nowUnix); err != nil {
			return model.Node{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return model.Node{}, false, err
	}
	out, err := s.GetNode(id)
	if err == nil {
		if initObj, ierr := s.GetNodeInitialization(id); ierr == nil {
			out.Initialization = initObj
		}
	}
	return out, false, err
}

// --- Batch H / I: Inbound & Blueprint Idempotency ---

func (s *Store) LookupInboundIdempotency(adminID int64, scope string, targetID int64, key, requestHash string) (json.RawMessage, int64, bool, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, 0, false, nil
	}
	var savedHash, resultJSON string
	var depID int64
	var createdAt int64
	err := s.Reader().QueryRow(`SELECT request_hash, deployment_id, result_json, created_at FROM inbound_idempotency_keys WHERE admin_id=? AND scope=? AND target_id=? AND key=?`,
		adminID, scope, targetID, key).Scan(&savedHash, &depID, &resultJSON, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	if time.Now().Unix()-createdAt > idempotencyRetentionSeconds {
		_, _ = s.DB.Exec(`DELETE FROM inbound_idempotency_keys WHERE admin_id=? AND scope=? AND target_id=? AND key=?`, adminID, scope, targetID, key)
		return nil, 0, false, nil
	}
	if savedHash != requestHash {
		return nil, 0, false, ErrInboundIdempotencyConflict
	}
	return json.RawMessage(resultJSON), depID, true, nil
}

func saveInboundIdempotencyTx(tx *sql.Tx, adminID int64, scope string, targetID int64, key, requestHash string, deploymentID int64, result any) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	nowUnix := time.Now().Unix()
	if _, err = tx.Exec(`DELETE FROM inbound_idempotency_keys WHERE created_at < ?`, nowUnix-idempotencyRetentionSeconds); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO inbound_idempotency_keys(admin_id,scope,target_id,key,request_hash,deployment_id,result_json,created_at)
		VALUES(?,?,?,?,?,?,?,?)`,
		adminID, scope, targetID, key, requestHash, deploymentID, string(raw), nowUnix)
	return err
}

// --- Batch J: Inbound Publish State & Runtime Authorization Snapshot ---

type inboundPublishStateWriter interface {
	Exec(string, ...any) (sql.Result, error)
}

func upsertInboundPublishState(q inboundPublishStateWriter, st model.InboundPublishState) error {
	if st.UpdatedAt == 0 {
		st.UpdatedAt = time.Now().Unix()
	}
	if st.PublishStatus == "" {
		st.PublishStatus = model.PublishStatusPending
	}
	rev := st.DesiredRevision
	if rev <= 0 {
		rev = 1
	}
	isolated := 0
	if st.Isolated {
		isolated = 1
	}
	_, err := q.Exec(`INSERT INTO inbound_publish_states
		(inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,desired_revision,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(inbound_id) DO UPDATE SET
			node_id=excluded.node_id,
			kernel_type=excluded.kernel_type,
			publish_status=excluded.publish_status,
			isolated=excluded.isolated,
			deployment_id=CASE WHEN excluded.deployment_id>0 THEN excluded.deployment_id ELSE inbound_publish_states.deployment_id END,
			desired_revision=CASE WHEN ?>0 THEN ? ELSE inbound_publish_states.desired_revision END,
			expected_hash=excluded.expected_hash,
			confirmed_hash=CASE WHEN excluded.confirmed_hash<>'' THEN excluded.confirmed_hash ELSE inbound_publish_states.confirmed_hash END,
			cert_fingerprint=CASE WHEN excluded.cert_fingerprint<>'' THEN excluded.cert_fingerprint ELSE inbound_publish_states.cert_fingerprint END,
			last_error=excluded.last_error,
			updated_at=excluded.updated_at`,
		st.InboundID, st.NodeID, st.KernelType, st.PublishStatus, isolated, st.DeploymentID, rev,
		st.ExpectedHash, st.ConfirmedHash, st.CertFingerprint, st.LastError, st.UpdatedAt,
		st.DesiredRevision, st.DesiredRevision)
	return err
}

func bumpInboundPublishStatePendingTx(q inboundPublishStateWriter, st model.InboundPublishState) error {
	if st.UpdatedAt == 0 {
		st.UpdatedAt = time.Now().Unix()
	}
	if st.PublishStatus == "" {
		st.PublishStatus = model.PublishStatusPending
	}
	_, err := q.Exec(`INSERT INTO inbound_publish_states
		(inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,desired_revision,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at)
		VALUES(?,?,?,?,0,?,2,'','',?,'',?)
		ON CONFLICT(inbound_id) DO UPDATE SET
			node_id=excluded.node_id,
			kernel_type=excluded.kernel_type,
			publish_status=excluded.publish_status,
			isolated=0,
			deployment_id=CASE WHEN excluded.deployment_id>0 THEN excluded.deployment_id ELSE inbound_publish_states.deployment_id END,
			desired_revision=inbound_publish_states.desired_revision+1,
			expected_hash='',
			last_error='',
			updated_at=excluded.updated_at`,
		st.InboundID, st.NodeID, st.KernelType, st.PublishStatus, st.DeploymentID, st.CertFingerprint, st.UpdatedAt)
	return err
}

func (s *Store) UpsertInboundPublishState(st model.InboundPublishState) error {
	return upsertInboundPublishState(s.DB, st)
}

func (s *Store) GetInboundPublishState(inboundID int64) (*model.InboundPublishState, error) {
	var st model.InboundPublishState
	var iso int
	err := s.Reader().QueryRow(`SELECT inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,desired_revision,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at
		FROM inbound_publish_states WHERE inbound_id=?`, inboundID).Scan(
		&st.InboundID, &st.NodeID, &st.KernelType, &st.PublishStatus, &iso, &st.DeploymentID, &st.DesiredRevision,
		&st.ExpectedHash, &st.ConfirmedHash, &st.CertFingerprint, &st.LastError, &st.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st.Isolated = iso != 0
	return &st, nil
}

func (s *Store) ListInboundPublishStatesByNode(nodeID int64) (map[int64]model.InboundPublishState, error) {
	rows, err := s.Reader().Query(`SELECT inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,desired_revision,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at
		FROM inbound_publish_states WHERE node_id=?`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]model.InboundPublishState)
	for rows.Next() {
		var st model.InboundPublishState
		var iso int
		if err := rows.Scan(&st.InboundID, &st.NodeID, &st.KernelType, &st.PublishStatus, &iso, &st.DeploymentID, &st.DesiredRevision,
			&st.ExpectedHash, &st.ConfirmedHash, &st.CertFingerprint, &st.LastError, &st.UpdatedAt); err != nil {
			return nil, err
		}
		st.Isolated = iso != 0
		out[st.InboundID] = st
	}
	return out, rows.Err()
}

func (s *Store) ListAllInboundPublishStates() (map[int64]model.InboundPublishState, error) {
	rows, err := s.Reader().Query(`SELECT inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,desired_revision,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at
		FROM inbound_publish_states`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]model.InboundPublishState)
	for rows.Next() {
		var st model.InboundPublishState
		var iso int
		if err := rows.Scan(&st.InboundID, &st.NodeID, &st.KernelType, &st.PublishStatus, &iso, &st.DeploymentID, &st.DesiredRevision,
			&st.ExpectedHash, &st.ConfirmedHash, &st.CertFingerprint, &st.LastError, &st.UpdatedAt); err != nil {
			return nil, err
		}
		st.Isolated = iso != 0
		out[st.InboundID] = st
	}
	return out, rows.Err()
}

// MarkPlanInboundsSyncing conditionally transitions planned inbounds to syncing
// only when each inbound's desired_revision still matches the rendered plan.
func (s *Store) MarkPlanInboundsSyncing(nodeID int64, kernelType string, revisions map[int64]int64, expectedHash string) (bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	nowUnix := time.Now().Unix()
	parents := deploymentParents{}
	allFresh := true
	for inID, rev := range revisions {
		if rev <= 0 {
			rev = 1
		}
		var curRev int64
		var isolated int
		err := tx.QueryRow(`SELECT desired_revision, isolated FROM inbound_publish_states WHERE inbound_id=? AND node_id=? AND kernel_type=?`,
			inID, nodeID, kernelType).Scan(&curRev, &isolated)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, err
		}
		if isolated != 0 || curRev != rev {
			allFresh = false
			continue
		}
		if _, err := tx.Exec(`UPDATE inbound_publish_states
			SET publish_status=CASE WHEN publish_status IN ('pending','unverified','syncing') THEN 'syncing' ELSE publish_status END,
			    expected_hash=?, updated_at=?
			WHERE inbound_id=? AND node_id=? AND kernel_type=? AND isolated=0 AND desired_revision=?`,
			expectedHash, nowUnix, inID, nodeID, kernelType, rev); err != nil {
			return false, err
		}
		if err := parents.update(tx, `UPDATE inbound_deployment_items
 SET status=CASE WHEN status IN ('saved','waiting','syncing','unverified') THEN 'syncing' ELSE status END,
			    expected_hash=?, expected_revision=?, updated_at=?
			WHERE inbound_id=? AND status IN ('saved','waiting','syncing','unverified')
			  AND (expected_revision=0 OR expected_revision=?)`,
			expectedHash, rev, nowUnix, inID, rev); err != nil {
			return false, err
		}
	}
	if err := parents.recompute(tx, nowUnix); err != nil {
		return false, err
	}
	return allFresh, tx.Commit()
}

// MarkPlanInboundsVerifying conditionally transitions planned deployment items
// to verifying only when desired_revision and expected_hash still match.
func (s *Store) MarkPlanInboundsVerifying(nodeID int64, kernelType string, revisions map[int64]int64, expectedHash string) (bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	nowUnix := time.Now().Unix()
	parents := deploymentParents{}
	allFresh := true
	for inID, rev := range revisions {
		if rev <= 0 {
			rev = 1
		}
		var curRev int64
		var curExpected string
		var isolated int
		err := tx.QueryRow(`SELECT desired_revision, expected_hash, isolated FROM inbound_publish_states WHERE inbound_id=? AND node_id=? AND kernel_type=?`,
			inID, nodeID, kernelType).Scan(&curRev, &curExpected, &isolated)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return false, err
		}
		if isolated != 0 || curRev != rev || (curExpected != "" && curExpected != expectedHash) {
			allFresh = false
			continue
		}
		if err := parents.update(tx, `UPDATE inbound_deployment_items
 SET status=CASE WHEN status IN ('saved','waiting','syncing','unverified') THEN 'verifying' ELSE status END,
			    expected_hash=?, expected_revision=?, updated_at=?
			WHERE inbound_id=? AND status IN ('saved','waiting','syncing','unverified')
			  AND (expected_hash='' OR expected_hash=?)
			  AND (expected_revision=0 OR expected_revision=?)`,
			expectedHash, rev, nowUnix, inID, expectedHash, rev); err != nil {
			return false, err
		}
	}
	if err := parents.recompute(tx, nowUnix); err != nil {
		return false, err
	}
	return allFresh, tx.Commit()
}

// ConfirmKernelRuntimeSnapshot atomically commits the confirmed running
// authorization snapshot AND promotes all non-stale inbounds whose revision and
// expected hash still match to publish_status='published'.
func (s *Store) ConfirmKernelRuntimeSnapshot(snap model.RuntimeAuthSnapshot) error {
	_, err := s.ConfirmKernelRuntimePlan(snap)
	return err
}

// ConfirmKernelRuntimePlan reports whether every inbound still matches the
// rendered plan. The caller can refresh a superseded plan immediately.
func (s *Store) ConfirmKernelRuntimePlan(snap model.RuntimeAuthSnapshot) (bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	nowUnix := snap.ConfirmedAt
	if nowUnix == 0 {
		nowUnix = time.Now().Unix()
	}
	if snap.Grants == nil {
		snap.Grants = map[int64]map[int64]string{}
	}

	confirmedInbounds := make([]int64, 0, len(snap.InboundIDs))
	confirmedGrants := make(map[int64]map[int64]string, len(snap.Grants))
	parents := deploymentParents{}
	touchedCertIDs := make(map[int64]bool)

	for _, inID := range snap.InboundIDs {
		var curRev int64
		var curExpected string
		var isolated bool
		var certID sql.NullInt64
		err := tx.QueryRow(`SELECT COALESCE(ps.desired_revision,0), COALESCE(ps.expected_hash,''),
			COALESCE(ps.isolated,0), i.cert_id
			FROM inbounds i LEFT JOIN inbound_publish_states ps ON ps.inbound_id=i.id
			WHERE i.id=? AND i.node_id=? AND i.kernel_type=? AND i.enabled=1`,
			inID, snap.NodeID, snap.KernelType).Scan(&curRev, &curExpected, &isolated, &certID)
		if errors.Is(err, sql.ErrNoRows) {
			// Deleted, disabled or moved to another kernel while in flight.
			continue
		}
		if err != nil {
			return false, err
		}
		wantRev := snap.InboundRevisions[inID]
		hasRow := curRev > 0
		if isolated || (hasRow && wantRev > 0 && curRev != wantRev) || (curExpected != "" && curExpected != snap.ConfirmedHash) {
			continue
		}

		certFP := ""
		if snap.CertFingerprints != nil {
			certFP = snap.CertFingerprints[inID]
		}
		if hasRow {
			if _, err := tx.Exec(`UPDATE inbound_publish_states
				SET publish_status='published',
				    isolated=0,
				    confirmed_hash=?,
				    cert_fingerprint=CASE WHEN ?<>'' THEN ? ELSE cert_fingerprint END,
				    last_error='',
				    updated_at=?
				WHERE inbound_id=? AND node_id=? AND kernel_type=? AND isolated=0
				  AND desired_revision=? AND (expected_hash='' OR expected_hash=?)`,
				snap.ConfirmedHash, certFP, certFP, nowUnix, inID, snap.NodeID, snap.KernelType, curRev, snap.ConfirmedHash); err != nil {
				return false, err
			}
		} else {
			insertRev := int64(1)
			if wantRev > 0 {
				insertRev = wantRev
			}
			if _, err := tx.Exec(`INSERT INTO inbound_publish_states
				(inbound_id,node_id,kernel_type,publish_status,isolated,desired_revision,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at)
				VALUES(?,?,?,'published',0,?,?,?,?,'',?)`,
				inID, snap.NodeID, snap.KernelType, insertRev, snap.ConfirmedHash, snap.ConfirmedHash, certFP, nowUnix); err != nil {
				return false, err
			}
		}

		depRev := curRev
		if !hasRow {
			depRev = wantRev
		}
		if err := parents.update(tx, `UPDATE inbound_deployment_items
 SET status='deployed', publish_status='published', error='', updated_at=?
			WHERE inbound_id=? AND status IN ('saved','waiting','syncing','verifying','unverified')
			  AND (expected_hash='' OR expected_hash=?)
			  AND (expected_revision=0 OR ?=0 OR expected_revision=?)`,
			nowUnix, inID, snap.ConfirmedHash, depRev, depRev); err != nil {
			return false, err
		}

		confirmedInbounds = append(confirmedInbounds, inID)
		if g, ok := snap.Grants[inID]; ok {
			confirmedGrants[inID] = g
		}
		if certID.Valid && certID.Int64 > 0 {
			touchedCertIDs[certID.Int64] = true
		}
	}

	// Only write runtime_auth_snapshots when confirming an empty desired set or at
	// least one non-stale inbound; never let a fully-stale ACK clobber state.
	if len(snap.InboundIDs) == 0 || len(confirmedInbounds) > 0 {
		inbJSON, err := json.Marshal(confirmedInbounds)
		if err != nil {
			return false, err
		}
		grantsJSON, err := json.Marshal(confirmedGrants)
		if err != nil {
			return false, err
		}
		if _, err := tx.Exec(`INSERT INTO runtime_auth_snapshots(node_id,kernel_type,confirmed_hash,session_id,confirmed_at,inbounds_json,grants_json)
			VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(node_id,kernel_type) DO UPDATE SET
				confirmed_hash=excluded.confirmed_hash,
				session_id=excluded.session_id,
				confirmed_at=excluded.confirmed_at,
				inbounds_json=excluded.inbounds_json,
				grants_json=excluded.grants_json`,
			snap.NodeID, snap.KernelType, snap.ConfirmedHash, snap.SessionID, nowUnix, string(inbJSON), string(grantsJSON)); err != nil {
			return false, err
		}
	}
	if len(confirmedInbounds) > 0 {
		if err := parents.recompute(tx, nowUnix); err != nil {
			return false, err
		}
		for certID := range touchedCertIDs {
			if err := recomputeCertificateSyncStateTx(tx, certID, nowUnix); err != nil {
				return false, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return len(confirmedInbounds) == len(snap.InboundIDs), nil
}

func (s *Store) GetRuntimeAuthSnapshot(nodeID int64, kernelType string) (*model.RuntimeAuthSnapshot, error) {
	var snap model.RuntimeAuthSnapshot
	var inbRaw, grantsRaw string
	err := s.Reader().QueryRow(`SELECT node_id,kernel_type,confirmed_hash,session_id,confirmed_at,inbounds_json,grants_json
		FROM runtime_auth_snapshots WHERE node_id=? AND kernel_type=?`, nodeID, kernelType).Scan(
		&snap.NodeID, &snap.KernelType, &snap.ConfirmedHash, &snap.SessionID, &snap.ConfirmedAt, &inbRaw, &grantsRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(inbRaw), &snap.InboundIDs)
	_ = json.Unmarshal([]byte(grantsRaw), &snap.Grants)
	if snap.Grants == nil {
		snap.Grants = map[int64]map[int64]string{}
	}
	return &snap, nil
}

func (s *Store) ListRuntimeAuthSnapshots() (map[NodeKernelRef]model.RuntimeAuthSnapshot, error) {
	rows, err := s.Reader().Query(`SELECT node_id,kernel_type,confirmed_hash,session_id,confirmed_at,inbounds_json,grants_json FROM runtime_auth_snapshots`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[NodeKernelRef]model.RuntimeAuthSnapshot)
	for rows.Next() {
		var snap model.RuntimeAuthSnapshot
		var inbRaw, grantsRaw string
		if err := rows.Scan(&snap.NodeID, &snap.KernelType, &snap.ConfirmedHash, &snap.SessionID, &snap.ConfirmedAt, &inbRaw, &grantsRaw); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(inbRaw), &snap.InboundIDs)
		_ = json.Unmarshal([]byte(grantsRaw), &snap.Grants)
		if snap.Grants == nil {
			snap.Grants = map[int64]map[int64]string{}
		}
		out[NodeKernelRef{NodeID: snap.NodeID, KernelType: snap.KernelType}] = snap
	}
	return out, rows.Err()
}

// IsolatePlanInbounds isolates only the explicitly targeted inbounds belonging
// to a failing sync plan whose desired_revision (and expected_hash when set)
// still match, avoiding false isolation of unrelated or concurrently edited inbounds.
func (s *Store) IsolatePlanInbounds(nodeID int64, kernelType string, targets map[int64]int64, expectedHash, errMsg string) ([]int64, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	nowUnix := time.Now().Unix()
	var ids []int64
	parents := deploymentParents{}
	touchedCertIDs := make(map[int64]bool)
	for inID, rev := range targets {
		if rev <= 0 {
			rev = 1
		}
		res, err := tx.Exec(`UPDATE inbound_publish_states
			SET publish_status='failed', isolated=1, last_error=?, updated_at=?
			WHERE inbound_id=? AND node_id=? AND kernel_type=?
			  AND publish_status IN ('pending','syncing','unverified')
			  AND isolated=0
			  AND desired_revision=?
			  AND (?='' OR expected_hash='' OR expected_hash=?)`,
			errMsg, nowUnix, inID, nodeID, kernelType, rev, expectedHash, expectedHash)
		if err != nil {
			return nil, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		ids = append(ids, inID)
		if err := parents.update(tx, `UPDATE inbound_deployment_items
 SET status='failed', publish_status='failed', error=?, updated_at=?
			WHERE inbound_id=? AND status IN ('saved','waiting','syncing','verifying','unverified')
			  AND (expected_revision=0 OR expected_revision=?)
			  AND (?='' OR expected_hash='' OR expected_hash=?)`,
			errMsg, nowUnix, inID, rev, expectedHash, expectedHash); err != nil {
			return nil, err
		}
		var certID sql.NullInt64
		if err := tx.QueryRow(`SELECT cert_id FROM inbounds WHERE id=?`, inID).Scan(&certID); err == nil && certID.Valid && certID.Int64 > 0 {
			touchedCertIDs[certID.Int64] = true
		}
	}
	if len(ids) > 0 {
		if err := parents.recompute(tx, nowUnix); err != nil {
			return nil, err
		}
		for certID := range touchedCertIDs {
			if err := recomputeCertificateSyncStateTx(tx, certID, nowUnix); err != nil {
				return nil, err
			}
		}
	}
	return ids, tx.Commit()
}

// --- Batch H / I: Inbound Deployment Tracking ---

func (s *Store) CreateInboundDeployment(dep model.InboundDeployment) (model.InboundDeployment, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.InboundDeployment{}, err
	}
	defer tx.Rollback()
	dep, err = createInboundDeploymentTx(tx, dep)
	if err != nil {
		return model.InboundDeployment{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.InboundDeployment{}, err
	}
	return s.GetInboundDeployment(dep.NodeID, dep.ID)
}

func createInboundDeploymentTx(tx *sql.Tx, dep model.InboundDeployment) (model.InboundDeployment, error) {
	nowUnix := time.Now().Unix()
	if dep.CreatedAt == 0 {
		dep.CreatedAt = nowUnix
	}
	if dep.UpdatedAt == 0 {
		dep.UpdatedAt = nowUnix
	}
	if dep.ExecutionID == "" {
		dep.ExecutionID = crypto.RandomHex(8)
	}
	res, err := tx.Exec(`INSERT INTO inbound_deployments(node_id,kind,blueprint_id,status,execution_id,task_id,summary_json,last_error,created_at,updated_at)
		VALUES(?,?,?,?,?,?,'{}',?,?,?)`,
		dep.NodeID, dep.Kind, dep.BlueprintID, dep.Status, dep.ExecutionID, dep.TaskID, dep.LastError, dep.CreatedAt, dep.UpdatedAt)
	if err != nil {
		return model.InboundDeployment{}, err
	}
	depID, err := res.LastInsertId()
	if err != nil {
		return model.InboundDeployment{}, err
	}
	dep.ID = depID
	for i := range dep.Items {
		it := &dep.Items[i]
		it.DeploymentID = depID
		it.NodeID = dep.NodeID
		if it.UpdatedAt == 0 {
			it.UpdatedAt = nowUnix
		}
		var curRev int64
		if it.InboundID > 0 {
			if err := tx.QueryRow(`SELECT desired_revision FROM inbound_publish_states WHERE inbound_id=?`, it.InboundID).Scan(&curRev); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return model.InboundDeployment{}, err
			}
			if curRev <= 0 {
				curRev = 1
			}
		}
		r, err := tx.Exec(`INSERT INTO inbound_deployment_items(deployment_id,node_id,inbound_id,item_key,name,kernel_type,protocol,port,status,publish_status,expected_hash,expected_revision,cert_fingerprint,reason,error,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			depID, it.NodeID, it.InboundID, it.ItemKey, it.Name, it.KernelType, it.Protocol, it.Port,
			it.Status, it.PublishStatus, it.ExpectedHash, curRev, it.CertFingerprint, it.Reason, it.Error, it.UpdatedAt)
		if err != nil {
			return model.InboundDeployment{}, err
		}
		it.ID, _ = r.LastInsertId()
		if it.InboundID > 0 && it.PublishStatus != "" {
			isolated := 0
			if it.PublishStatus == model.PublishStatusFailed {
				isolated = 1
			}
			if _, err := tx.Exec(`INSERT INTO inbound_publish_states
				(inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,desired_revision,expected_hash,cert_fingerprint,last_error,updated_at)
				VALUES(?,?,?,?,?,?,1,?,?,?,?)
				ON CONFLICT(inbound_id) DO UPDATE SET
					publish_status=excluded.publish_status,
					isolated=excluded.isolated,
					deployment_id=excluded.deployment_id,
					expected_hash=excluded.expected_hash,
					cert_fingerprint=CASE WHEN excluded.cert_fingerprint<>'' THEN excluded.cert_fingerprint ELSE inbound_publish_states.cert_fingerprint END,
					last_error=excluded.last_error,
					updated_at=excluded.updated_at`,
				it.InboundID, it.NodeID, it.KernelType, it.PublishStatus, isolated, depID,
				it.ExpectedHash, it.CertFingerprint, it.Error, nowUnix); err != nil {
				return model.InboundDeployment{}, err
			}
		}
	}
	if err := recomputeDeploymentTx(tx, depID, nowUnix); err != nil {
		return model.InboundDeployment{}, err
	}
	err = tx.QueryRow(`SELECT status FROM inbound_deployments WHERE id=?`, depID).Scan(&dep.Status)
	return dep, err
}

func (s *Store) GetInboundDeployment(nodeID, depID int64) (model.InboundDeployment, error) {
	var dep model.InboundDeployment
	err := s.Reader().QueryRow(`SELECT d.id,d.node_id,COALESCE(json_extract(n.config,'$.name'),''),d.kind,d.blueprint_id,d.status,d.execution_id,d.task_id,d.last_error,d.created_at,d.updated_at
		FROM inbound_deployments d LEFT JOIN nodes n ON n.id=d.node_id
		WHERE d.id=? AND (?=0 OR d.node_id=?)`, depID, nodeID, nodeID).Scan(
		&dep.ID, &dep.NodeID, &dep.NodeName, &dep.Kind, &dep.BlueprintID, &dep.Status,
		&dep.ExecutionID, &dep.TaskID, &dep.LastError, &dep.CreatedAt, &dep.UpdatedAt)
	if err != nil {
		return dep, err
	}
	rows, err := s.Reader().Query(`SELECT id,deployment_id,node_id,inbound_id,item_key,name,kernel_type,protocol,port,status,publish_status,expected_hash,cert_fingerprint,reason,error,updated_at
		FROM inbound_deployment_items WHERE deployment_id=? ORDER BY id`, depID)
	if err != nil {
		return dep, err
	}
	defer rows.Close()
	dep.Items = []model.InboundDeploymentItem{}
	for rows.Next() {
		var it model.InboundDeploymentItem
		if err := rows.Scan(&it.ID, &it.DeploymentID, &it.NodeID, &it.InboundID, &it.ItemKey, &it.Name,
			&it.KernelType, &it.Protocol, &it.Port, &it.Status, &it.PublishStatus, &it.ExpectedHash,
			&it.CertFingerprint, &it.Reason, &it.Error, &it.UpdatedAt); err != nil {
			return dep, err
		}
		switch it.Status {
		case "deployed":
			dep.DeployedCnt++
		case "saved", "waiting", "syncing", "verifying", "unverified":
			dep.WaitingCnt++
		case "skipped":
			dep.SkippedCnt++
		case "failed":
			dep.FailedCnt++
		}
		dep.Items = append(dep.Items, it)
	}
	return dep, rows.Err()
}

func (s *Store) UpdateInboundDeploymentStatus(depID int64, status, lastError string, taskID int64) error {
	nowUnix := time.Now().Unix()
	_, err := s.DB.Exec(`UPDATE inbound_deployments
		SET status=?, last_error=?, task_id=CASE WHEN ?>0 THEN ? ELSE task_id END, updated_at=?
		WHERE id=?`, status, lastError, taskID, taskID, nowUnix, depID)
	return err
}

func (s *Store) BeginDeploymentInstall(dep model.InboundDeployment, kernelType string) error {
	return affected(s.DB.Exec(`UPDATE inbound_deployments SET status='installing_kernel',updated_at=?
 WHERE id=? AND node_id=? AND execution_id=? AND status NOT IN ('deployed','cancelled')
 AND EXISTS(SELECT 1 FROM inbound_deployment_items WHERE deployment_id=? AND kernel_type=? AND status IN ('syncing','waiting','unverified'))`, time.Now().Unix(), dep.ID, dep.NodeID, dep.ExecutionID, dep.ID, kernelType))
}

func (s *Store) FinishDeploymentInstall(dep model.InboundDeployment, runtime model.NodeKernel, failure string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if err := affected(tx.Exec(`UPDATE inbound_deployments SET updated_at=?,last_error=CASE WHEN ?<>'' THEN ? ELSE last_error END WHERE id=? AND node_id=? AND execution_id=? AND status NOT IN ('cancelled','deployed')`, now, failure, failure, dep.ID, dep.NodeID, dep.ExecutionID)); err != nil {
		return err
	}
	if failure != "" {
		if _, err = tx.Exec(`UPDATE inbound_deployment_items SET status='failed',publish_status='failed',error=?,updated_at=? WHERE deployment_id=? AND kernel_type=? AND status IN ('waiting','syncing','unverified')`, failure, now, dep.ID, runtime.KernelType); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE inbound_publish_states SET publish_status='failed',last_error=?,updated_at=? WHERE deployment_id=? AND kernel_type=? AND inbound_id IN (SELECT inbound_id FROM inbound_deployment_items WHERE deployment_id=? AND status='failed' AND expected_revision=inbound_publish_states.desired_revision)`, failure, now, dep.ID, runtime.KernelType, dep.ID); err != nil {
			return err
		}
	} else {
		if err := upsertKernel(tx, dep.NodeID, runtime); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE inbound_deployment_items SET status='syncing',updated_at=? WHERE deployment_id=? AND kernel_type=? AND status IN ('waiting','unverified')`, now, dep.ID, runtime.KernelType); err != nil {
			return err
		}
	}
	if err := recomputeDeploymentTx(tx, dep.ID, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) UpdateInboundDeploymentItemState(depID, inboundID int64, status, publishStatus, expectedHash, errMsg string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowUnix := time.Now().Unix()
	if _, err := tx.Exec(`UPDATE inbound_deployment_items
		SET status=?, publish_status=COALESCE(NULLIF(?,''), publish_status),
		    expected_hash=COALESCE(NULLIF(?,''), expected_hash),
		    error=?, updated_at=?
		WHERE deployment_id=? AND inbound_id=?`,
		status, publishStatus, expectedHash, errMsg, nowUnix, depID, inboundID); err != nil {
		return err
	}
	if err := recomputeDeploymentTx(tx, depID, nowUnix); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) ResetDeploymentItemsForRetry(nodeID, depID int64, newExecID string) (model.InboundDeployment, []model.InboundDeploymentItem, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.InboundDeployment{}, nil, err
	}
	defer tx.Rollback()
	nowUnix := time.Now().Unix()
	var status string
	if err := tx.QueryRow(`SELECT status FROM inbound_deployments WHERE id=? AND node_id=?`, depID, nodeID).Scan(&status); err != nil {
		return model.InboundDeployment{}, nil, err
	}
	if _, err = tx.Exec(`UPDATE inbound_deployment_items SET status='skipped',reason='inbound deleted',updated_at=? WHERE deployment_id=? AND inbound_id>0 AND status NOT IN ('deployed','cancelled','skipped') AND NOT EXISTS (SELECT 1 FROM inbounds WHERE id=inbound_deployment_items.inbound_id AND node_id=?)`, nowUnix, depID, nodeID); err != nil {
		return model.InboundDeployment{}, nil, err
	}
	rows, err := tx.Query(`SELECT id,deployment_id,node_id,inbound_id,item_key,name,kernel_type,protocol,port,status,publish_status,expected_hash,cert_fingerprint,reason,error,updated_at
 FROM inbound_deployment_items WHERE deployment_id=? AND inbound_id>0 AND (status IN ('failed','unverified','waiting','saved') OR (status='syncing' AND (? IN ('failed','partial_failed','unverified') OR updated_at<=?)))`, depID, status, nowUnix-4*60)
	if err != nil {
		return model.InboundDeployment{}, nil, err
	}
	var retried []model.InboundDeploymentItem
	for rows.Next() {
		var it model.InboundDeploymentItem
		if err := rows.Scan(&it.ID, &it.DeploymentID, &it.NodeID, &it.InboundID, &it.ItemKey, &it.Name,
			&it.KernelType, &it.Protocol, &it.Port, &it.Status, &it.PublishStatus, &it.ExpectedHash,
			&it.CertFingerprint, &it.Reason, &it.Error, &it.UpdatedAt); err != nil {
			rows.Close()
			return model.InboundDeployment{}, nil, err
		}
		retried = append(retried, it)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return model.InboundDeployment{}, nil, err
	}
	rows.Close()
	if len(retried) == 0 {
		if err := recomputeDeploymentTx(tx, depID, nowUnix); err != nil {
			return model.InboundDeployment{}, nil, err
		}
		if err := tx.Commit(); err != nil {
			return model.InboundDeployment{}, nil, err
		}
		dep, gerr := s.GetInboundDeployment(nodeID, depID)
		return dep, nil, gerr
	}
	if _, err := tx.Exec(`UPDATE inbound_deployments SET execution_id=?, status='syncing', last_error='', updated_at=? WHERE id=?`,
		newExecID, nowUnix, depID); err != nil {
		return model.InboundDeployment{}, nil, err
	}
	for _, it := range retried {
		if _, err := tx.Exec(`UPDATE inbound_publish_states SET publish_status='syncing', isolated=0, desired_revision=desired_revision+1, expected_hash='', last_error='', updated_at=? WHERE inbound_id=?`,
			nowUnix, it.InboundID); err != nil {
			return model.InboundDeployment{}, nil, err
		}
		var nextRev int64
		if err := tx.QueryRow(`SELECT desired_revision FROM inbound_publish_states WHERE inbound_id=?`, it.InboundID).Scan(&nextRev); err != nil {
			return model.InboundDeployment{}, nil, err
		}
		if _, err := tx.Exec(`UPDATE inbound_deployment_items SET status='syncing', publish_status='syncing', expected_hash='', expected_revision=?, error='', updated_at=? WHERE id=?`,
			nextRev, nowUnix, it.ID); err != nil {
			return model.InboundDeployment{}, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return model.InboundDeployment{}, nil, err
	}
	dep, err := s.GetInboundDeployment(nodeID, depID)
	return dep, retried, err
}

type deploymentParents map[int64]bool

func (parents deploymentParents) update(tx *sql.Tx, query string, args ...any) error {
	rows, err := tx.Query(query+" RETURNING deployment_id", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		parents[id] = true
	}
	return rows.Err()
}

func (parents deploymentParents) recompute(tx *sql.Tx, nowUnix int64) error {
	for id := range parents {
		if err := recomputeDeploymentTx(tx, id, nowUnix); err != nil {
			return err
		}
	}
	return nil
}

func recomputeDeploymentTx(tx *sql.Tx, depID, nowUnix int64) error {
	var total, deployed, waiting, syncing, verifying, skipped, failed, cancelled, saved, unverified int
	err := tx.QueryRow(`SELECT
		COUNT(*),
		CAST(total(status='deployed') AS INTEGER),
		CAST(total(status='waiting') AS INTEGER),
		CAST(total(status='syncing') AS INTEGER),
		CAST(total(status='verifying') AS INTEGER),
		CAST(total(status='skipped') AS INTEGER),
		CAST(total(status='failed') AS INTEGER),
		CAST(total(status='cancelled') AS INTEGER),
		CAST(total(status='saved') AS INTEGER),
		CAST(total(status='unverified') AS INTEGER)
		FROM inbound_deployment_items WHERE deployment_id=?`, depID).Scan(
		&total, &deployed, &waiting, &syncing, &verifying, &skipped, &failed, &cancelled, &saved, &unverified)
	if err != nil {
		return err
	}
	if total == 0 {
		return nil
	}
	status := "saved"
	switch {
	case cancelled == total:
		status = "cancelled"
	case syncing > 0:
		status = "syncing"
	case verifying > 0:
		status = "verifying"
	case waiting > 0:
		status = "waiting_host"
	case unverified > 0:
		status = "unverified"
	case failed > 0 && deployed > 0:
		status = "partial_failed"
	case failed > 0:
		status = "failed"
	case deployed > 0 || skipped == total:
		status = "deployed"
	case saved == total:
		status = "saved"
	}
	_, err = tx.Exec(`UPDATE inbound_deployments SET status=?, updated_at=? WHERE id=?`, status, nowUnix, depID)
	return err
}

func (s *Store) ListQueuedDeploymentsForNode(nodeID int64) ([]model.InboundDeployment, error) {
	rows, err := s.Reader().Query(`SELECT id FROM inbound_deployments WHERE node_id=? AND status IN ('waiting_host','installing_kernel','unverified') ORDER BY id ASC`, nodeID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	out := make([]model.InboundDeployment, 0, len(ids))
	for _, id := range ids {
		dep, err := s.GetInboundDeployment(nodeID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, dep)
	}
	return out, nil
}

// --- Batch F: Persistent Node Initializations ---

func scanNodeInitialization(r scanner) (model.NodeInitialization, error) {
	var initObj model.NodeInitialization
	var specRaw, progRaw string
	err := r.Scan(&initObj.ID, &initObj.NodeID, &initObj.Version, &initObj.Mode, &initObj.Status,
		&initObj.EnrollmentID, &initObj.ExecutionID, &initObj.SessionID, &specRaw, &progRaw,
		&initObj.FailedStage, &initObj.LastError, &initObj.CreatedAt, &initObj.UpdatedAt)
	if err != nil {
		return initObj, err
	}
	if specRaw != "" {
		_ = json.Unmarshal([]byte(specRaw), &initObj.Spec)
	}
	if progRaw != "" {
		_ = json.Unmarshal([]byte(progRaw), &initObj.Progress)
	}
	return initObj, nil
}

const initSelectCols = `id,node_id,version,mode,status,enrollment_id,execution_id,session_id,spec_json,progress_json,failed_stage,last_error,created_at,updated_at`

func (s *Store) GetNodeInitialization(nodeID int64) (*model.NodeInitialization, error) {
	v, err := scanNodeInitialization(s.Reader().QueryRow(`SELECT `+initSelectCols+` FROM node_initializations WHERE node_id=?`, nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Store) ListAllNodeInitializations() (map[int64]model.NodeInitialization, error) {
	rows, err := s.Reader().Query(`SELECT ` + initSelectCols + ` FROM node_initializations`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]model.NodeInitialization)
	for rows.Next() {
		v, err := scanNodeInitialization(rows)
		if err != nil {
			return nil, err
		}
		out[v.NodeID] = v
	}
	return out, rows.Err()
}

func (s *Store) BindInitializationEnrollment(nodeID, enrollmentID int64) error {
	nowUnix := time.Now().Unix()
	_, err := s.DB.Exec(`UPDATE node_initializations
		SET enrollment_id=?,
		    status=CASE WHEN status='draft' THEN 'waiting_agent' ELSE status END,
		    version=version+1,
		    updated_at=?
		WHERE node_id=? AND status NOT IN ('completed','cancelled')`,
		enrollmentID, nowUnix, nodeID)
	return err
}

// ClaimNodeInitialization atomically claims a waiting/pending initialization
// plan for a specific session and execution ID.
func (s *Store) ClaimNodeInitialization(nodeID, enrollmentID int64, sessionID, execID string, forceStart bool) (*model.NodeInitialization, bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	cur, err := scanNodeInitialization(tx.QueryRow(`SELECT `+initSelectCols+` FROM node_initializations WHERE node_id=?`, nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if cur.Mode == "" || cur.Mode == "agent_only" {
		return nil, false, nil
	}
	if cur.Status == "completed" || cur.Status == "cancelled" || cur.Status == "running" || cur.Status == "verifying" {
		return &cur, false, nil
	}
	if !forceStart {
		if cur.Status != "waiting_agent" && cur.Status != "unverified" {
			return &cur, false, nil
		}
		if cur.EnrollmentID > 0 && enrollmentID > 0 && cur.EnrollmentID != enrollmentID {
			return &cur, false, nil
		}
	}
	nowUnix := time.Now().Unix()
	res, err := tx.Exec(`UPDATE node_initializations
		SET status='running', execution_id=?, session_id=?, version=version+1, failed_stage='', last_error='', updated_at=?
		WHERE id=? AND version=?`,
		execID, sessionID, nowUnix, cur.ID, cur.Version)
	if err != nil {
		return nil, false, err
	}
	n, _ := res.RowsAffected()
	if n != 1 {
		return &cur, false, nil
	}
	updated, err := scanNodeInitialization(tx.QueryRow(`SELECT `+initSelectCols+` FROM node_initializations WHERE id=?`, cur.ID))
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return &updated, true, nil
}

func (s *Store) UpsertInitializationKernel(nodeID int64, execID string, runtime model.NodeKernel) error {
	raw, err := json.Marshal(runtime)
	if err != nil {
		return err
	}
	return affected(s.DB.Exec(`INSERT INTO node_kernels(node_id,kernel_type,state)
 SELECT node_id,?,? FROM node_initializations WHERE node_id=? AND execution_id=? AND status='running'
 ON CONFLICT(node_id,kernel_type) DO UPDATE SET state=excluded.state`, runtime.KernelType, string(raw), nodeID, execID))
}

func (s *Store) UpdateNodeInitializationProgress(nodeID int64, execID, status, failedStage, lastError string, prog model.NodeInitProgress) (bool, error) {
	progBytes, err := json.Marshal(prog)
	if err != nil {
		return false, err
	}
	nowUnix := time.Now().Unix()
	res, err := s.DB.Exec(`UPDATE node_initializations
		SET status=?, failed_stage=?, last_error=?, progress_json=?, version=version+1, updated_at=?
		WHERE node_id=? AND execution_id=? AND status NOT IN ('cancelled')`,
		status, failedStage, lastError, string(progBytes), nowUnix, nodeID, execID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *Store) TransitionNodeInitialization(nodeID int64, expectedVersion int, action string) (model.NodeInitialization, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.NodeInitialization{}, err
	}
	defer tx.Rollback()
	cur, err := scanNodeInitialization(tx.QueryRow(`SELECT `+initSelectCols+` FROM node_initializations WHERE node_id=?`, nodeID))
	if err != nil {
		return model.NodeInitialization{}, err
	}
	if expectedVersion > 0 && cur.Version != expectedVersion {
		return model.NodeInitialization{}, ErrInitVersionConflict
	}
	nowUnix := time.Now().Unix()
	var nextStatus string
	switch action {
	case "start":
		if cur.Status == "completed" {
			return cur, nil
		}
		nextStatus = "waiting_agent"
	case "retry":
		if cur.Status != "failed" && cur.Status != "waiting_input" && cur.Status != "unverified" && cur.Status != "cancelled" {
			return model.NodeInitialization{}, ErrInitVersionConflict
		}
		nextStatus = "waiting_agent"
	case "cancel":
		if cur.Status == "completed" {
			return model.NodeInitialization{}, ErrInitVersionConflict
		}
		nextStatus = "cancelled"
	default:
		return model.NodeInitialization{}, fmt.Errorf("unsupported initialization action %q", action)
	}
	if _, err := tx.Exec(`UPDATE node_initializations
		SET status=?, execution_id='', failed_stage=CASE WHEN ?='cancelled' THEN failed_stage ELSE '' END,
		    last_error=CASE WHEN ?='cancelled' THEN last_error ELSE '' END,
		    version=version+1, updated_at=?
		WHERE id=? AND version=?`,
		nextStatus, nextStatus, nextStatus, nowUnix, cur.ID, cur.Version); err != nil {
		return model.NodeInitialization{}, err
	}
	updated, err := scanNodeInitialization(tx.QueryRow(`SELECT `+initSelectCols+` FROM node_initializations WHERE id=?`, cur.ID))
	if err != nil {
		return model.NodeInitialization{}, err
	}
	return updated, tx.Commit()
}

func (s *Store) ReconcileInitializationsOnStartup() error {
	nowUnix := time.Now().Unix()
	_, err := s.DB.Exec(`UPDATE node_initializations SET status='unverified', updated_at=? WHERE status IN ('running','verifying')`, nowUnix)
	return err
}

// --- Batch G: Install Events & Enrollment Scoped Tokens ---

func HashScopedToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func (s *Store) LookupEnrollmentByEventToken(rawToken string) (model.AgentEnrollment, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return model.AgentEnrollment{}, sql.ErrNoRows
	}
	return scanEnrollment(s.Reader().QueryRow(`SELECT `+enrollmentSelectCols+` FROM agent_enrollments WHERE event_token_hash=? ORDER BY id DESC LIMIT 1`, HashScopedToken(rawToken)))
}

func (s *Store) LookupEnrollmentByDownloadToken(rawToken string) (model.AgentEnrollment, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return model.AgentEnrollment{}, sql.ErrNoRows
	}
	return scanEnrollment(s.Reader().QueryRow(`SELECT `+enrollmentSelectCols+` FROM agent_enrollments WHERE download_token_hash=? ORDER BY id DESC LIMIT 1`, HashScopedToken(rawToken)))
}

func (s *Store) RecordInstallEvent(ev model.InstallEvent) (bool, error) {
	if ev.CreatedAt == 0 {
		ev.CreatedAt = time.Now().Unix()
	}
	res, err := s.DB.Exec(`INSERT OR IGNORE INTO agent_install_events(enrollment_id,node_id,seq,stage,result,error_code,duration_ms,detail,created_at)
		VALUES(?,?,?,?,?,?,?,?,?)`,
		ev.EnrollmentID, ev.NodeID, ev.Seq, ev.Stage, ev.Result, ev.ErrorCode, ev.DurationMs, ev.Detail, ev.CreatedAt)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 && ev.Result == "failed" && ev.ErrorCode != "" {
		_, _ = s.DB.Exec(`UPDATE agent_enrollments SET error_code=?, last_error=? WHERE id=? AND status NOT IN ('verified')`,
			ev.ErrorCode, ev.Detail, ev.EnrollmentID)
	}
	return n > 0, nil
}

func (s *Store) ListInstallEvents(enrollmentID int64) ([]model.InstallEvent, error) {
	rows, err := s.Reader().Query(`SELECT id,enrollment_id,node_id,seq,stage,result,error_code,duration_ms,detail,created_at
		FROM agent_install_events WHERE enrollment_id=? ORDER BY seq ASC, id ASC`, enrollmentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.InstallEvent{}
	for rows.Next() {
		var ev model.InstallEvent
		if err := rows.Scan(&ev.ID, &ev.EnrollmentID, &ev.NodeID, &ev.Seq, &ev.Stage, &ev.Result,
			&ev.ErrorCode, &ev.DurationMs, &ev.Detail, &ev.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) GetNodeActiveEnrollmentID(nodeID int64) (int64, error) {
	var eid int64
	err := s.Reader().QueryRow(`SELECT active_enrollment_id FROM nodes WHERE id=?`, nodeID).Scan(&eid)
	return eid, err
}

func (s *Store) GetAgentEnrollmentByID(nodeID, enrollmentID int64) (*model.AgentEnrollment, error) {
	e, err := scanEnrollment(s.Reader().QueryRow(`SELECT `+enrollmentSelectCols+` FROM agent_enrollments WHERE id=? AND node_id=?`, enrollmentID, nodeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	applyEnrollmentExpiry(&e)
	return &e, nil
}

func (s *Store) LatestAgentEnrollmentsMap() (map[int64]model.AgentEnrollment, error) {
	rows, err := s.Reader().Query(`SELECT ` + enrollmentSelectCols + ` FROM agent_enrollments
		WHERE id IN (SELECT MAX(id) FROM agent_enrollments GROUP BY node_id)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]model.AgentEnrollment)
	for rows.Next() {
		e, err := scanEnrollment(rows)
		if err != nil {
			return nil, err
		}
		applyEnrollmentExpiry(&e)
		out[e.NodeID] = e
	}
	return out, rows.Err()
}

func (s *Store) RecordEnrollmentHeartbeatReady(nodeID, enrollmentID int64, sessionID, agentVersion string) error {
	nowUnix := time.Now().Unix()
	if enrollmentID > 0 {
		_, err := s.DB.Exec(`UPDATE agent_enrollments
			SET heartbeat_at=CASE WHEN heartbeat_at=0 THEN ? ELSE heartbeat_at END,
			    ready_at=CASE WHEN ready_at=0 THEN ? ELSE ready_at END,
			    session_id=CASE WHEN session_id='' THEN ? ELSE session_id END,
			    agent_version=COALESCE(NULLIF(?,''), agent_version)
			WHERE id=? AND node_id=? AND status='verified'`,
			nowUnix, nowUnix, sessionID, agentVersion, enrollmentID, nodeID)
		return err
	}
	_, err := s.DB.Exec(`UPDATE agent_enrollments
		SET heartbeat_at=CASE WHEN heartbeat_at=0 THEN ? ELSE heartbeat_at END,
		    ready_at=CASE WHEN ready_at=0 THEN ? ELSE ready_at END
		WHERE node_id=? AND status='verified' AND session_id=?`,
		nowUnix, nowUnix, nodeID, sessionID)
	return err
}
