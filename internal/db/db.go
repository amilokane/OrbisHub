package db

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/version"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

//go:embed schema_v5.sql
var schemaV5 string

const SchemaVersion = 26

type Store struct {
	DB          *sql.DB
	readDB      *sql.DB
	adminMu     sync.RWMutex
	admins      map[int64]model.Admin
	settingsGen atomic.Uint64
}

// Reader returns the concurrent read-only pool for WAL databases (or DB for
// in-memory/custom DSN stores).
func (s *Store) Reader() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.DB
}

func (s *Store) invalidateAdmin(id int64) {
	s.adminMu.Lock()
	delete(s.admins, id)
	s.adminMu.Unlock()
}

func (s *Store) clearAdminCache() {
	s.adminMu.Lock()
	clear(s.admins)
	s.adminMu.Unlock()
}

func (s *Store) SettingsGeneration() uint64 {
	return s.settingsGen.Load()
}

func Open(path string) (*Store, error) {
	isPlainFile := path != "" && path != ":memory:" && !strings.Contains(path, ":memory:") && !strings.HasPrefix(path, "file:") && !strings.Contains(path, "?")
	openDSN := path
	if isPlainFile {
		if f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600); err == nil {
			_ = f.Chmod(0600)
			_ = f.Close()
		}
		if abs, err := filepath.Abs(path); err == nil {
			slashed := filepath.ToSlash(abs)
			openDSN = "file:" + (&url.URL{Path: slashed}).EscapedPath() + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=synchronous(NORMAL)"
		}
	}
	d, e := sql.Open("sqlite", openDSN)
	if e != nil {
		return nil, e
	}
	d.SetMaxOpenConns(1)
	d.SetMaxIdleConns(1)
	s := &Store{DB: d, readDB: d, admins: make(map[int64]model.Admin)}
	if _, e = d.Exec(`PRAGMA journal_mode=WAL;PRAGMA synchronous=NORMAL;PRAGMA busy_timeout=5000;PRAGMA foreign_keys=ON;CREATE TABLE IF NOT EXISTS schema_migrations(version INTEGER PRIMARY KEY)`); e == nil {
		var v int
		e = d.QueryRow("SELECT COALESCE(MAX(version),0) FROM schema_migrations").Scan(&v)
		if e == nil && v > 0 && v < SchemaVersion {
			e = s.snapshot(context.Background(), "upgrade")
		}
		if e == nil {
			e = s.migrate()
		}
	}
	if e != nil {
		d.Close()
		return nil, e
	}
	if isPlainFile {
		if abs, err := filepath.Abs(path); err == nil {
			slashed := filepath.ToSlash(abs)
			dsn := "file:" + (&url.URL{Path: slashed}).EscapedPath() + "?_pragma=busy_timeout(5000)&_pragma=query_only(ON)"
			if rd, err := sql.Open("sqlite", dsn); err == nil {
				rd.SetMaxOpenConns(4)
				rd.SetMaxIdleConns(4)
				if err := rd.Ping(); err == nil {
					s.readDB = rd
				} else {
					_ = rd.Close()
				}
			}
		}
	}
	return s, nil
}
func (s *Store) migrate() error {
	tx, e := s.DB.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var v int
	if e = tx.QueryRow(`SELECT COALESCE(MAX(version),0) FROM schema_migrations`).Scan(&v); e != nil {
		return e
	}
	if v > SchemaVersion {
		return errors.New("unsupported schema version")
	}
	// Phase 1 never populates the future-feature tables. Refuse to discard
	// manually inserted records if upgrading a non-standard database.
	if v == 1 {
		for _, table := range []string{"traffic_hourly", "inbounds", "certificates", "users", "sub_templates"} {
			var populated bool
			if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM " + table + ")").Scan(&populated); e != nil {
				return e
			}
			if populated {
				return errors.New("manual migration required for nonempty legacy table: " + table)
			}
			if _, e = tx.Exec("DROP TABLE " + table); e != nil {
				return e
			}
		}
	}
	if v < 2 {
		if _, e = tx.Exec(schema + latencySchema); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(2)`); e != nil {
			return e
		}
	}
	if v < 3 {
		if _, e = tx.Exec(`ALTER TABLE certificates ADD COLUMN acme_email TEXT NOT NULL DEFAULT ''; INSERT INTO schema_migrations VALUES(3)`); e != nil {
			return e
		}
	}
	if v < 4 {
		// Already-deployed v2/v3 databases predate the latency tables.
		if v >= 2 {
			if _, e = tx.Exec(latencySchema); e != nil {
				return e
			}
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(4)`); e != nil {
			return e
		}
	}
	if v < 5 {
		if _, e = tx.Exec(schemaV5); e != nil {
			return e
		}
	}
	if v < 6 {
		if _, e = tx.Exec(routeSchema + `INSERT INTO schema_migrations VALUES(6)`); e != nil {
			return e
		}
	}
	if v < 7 {
		if _, e = tx.Exec(`CREATE TABLE pending_stop_tokens(token TEXT NOT NULL PRIMARY KEY);
			INSERT INTO schema_migrations VALUES(7)`); e != nil {
			return e
		}
	}
	if v < 8 {
		if _, e = tx.Exec(preserveDetours); e != nil {
			return e
		}
		if _, e = tx.Exec(`CREATE TABLE IF NOT EXISTS traffic_streams(node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE, stream TEXT NOT NULL, sequence INTEGER NOT NULL, PRIMARY KEY(node_id,stream))`); e != nil {
			return e
		}
		if e = migrateExternalSubscriptions(tx); e != nil {
			return e
		}
		if e = migrateAdminSecurityAndAudit(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(unlockProbeSchema); e != nil {
			return e
		}
		if _, e = tx.Exec(ddnsSecretsSchema); e != nil {
			return e
		}
		if _, e = tx.Exec(userLogsSchema); e != nil {
			return e
		}
		if _, e = tx.Exec(`CREATE INDEX IF NOT EXISTS idx_traffic_node_hour ON traffic_hourly(node_id, bucket_hour);
			CREATE INDEX IF NOT EXISTS idx_traffic_user_hour ON traffic_hourly(user_id, bucket_hour);
			INSERT INTO schema_migrations VALUES(8)`); e != nil {
			return e
		}
	}
	if v < 9 {
		if e = migrateSchemaV9(tx); e != nil {
			return e
		}
	}
	if v < 10 {
		if e = migrateSchemaV10(tx); e != nil {
			return e
		}
	}
	if v < 11 {
		if e = migrateSchemaV11(tx); e != nil {
			return e
		}
	}
	if v < 12 {
		if e = migrateSchemaV12(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(12)`); e != nil {
			return e
		}
	}
	if v < 13 {
		if e = migrateSchemaV13(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(13)`); e != nil {
			return e
		}
	}
	if v < 14 {
		if e = migrateSchemaV14(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(14)`); e != nil {
			return e
		}
	}
	if v < 15 {
		if e = migrateSchemaV15(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(15)`); e != nil {
			return e
		}
	}
	if v < 16 {
		if e = migrateSchemaV16(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(16)`); e != nil {
			return e
		}
	}
	if v < 17 {
		if e = migrateSchemaV17(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(17)`); e != nil {
			return e
		}
	}
	if v < 18 {
		if e = ensureTableColumn(tx, "clone_idempotency_keys", "fingerprint", "TEXT NOT NULL DEFAULT ''"); e != nil {
			return e
		}
		if _, e = tx.Exec("CREATE TABLE IF NOT EXISTS traffic_cycle_totals(kind TEXT NOT NULL CHECK(kind IN ('node','user')),account_id INTEGER NOT NULL,day INTEGER NOT NULL,upload INTEGER NOT NULL,download INTEGER NOT NULL,PRIMARY KEY(kind,account_id,day)); INSERT INTO schema_migrations VALUES(18)"); e != nil {
			return e
		}
		if e = normalizeFixedQuotas(tx); e != nil {
			return e
		}
	}
	if v < 19 {
		for _, table := range []string{"external_nodes", "external_subscriptions"} {
			if e = ensureTableColumn(tx, table, "scope", "TEXT NOT NULL DEFAULT ''"); e != nil {
				return e
			}
			if e = ensureTableColumn(tx, table, "owner_id", "INTEGER NOT NULL DEFAULT 0"); e != nil {
				return e
			}
		}
		for _, column := range []struct{ table, name, definition string }{
			{"external_nodes", "alias", "TEXT NOT NULL DEFAULT ''"},
			{"external_nodes", "favorite", "INTEGER NOT NULL DEFAULT 0"},
			{"external_nodes", "hidden", "INTEGER NOT NULL DEFAULT 0"},
			{"external_subscriptions", "failures", "INTEGER NOT NULL DEFAULT 0"},
		} {
			if e = ensureTableColumn(tx, column.table, column.name, column.definition); e != nil {
				return e
			}
		}
		if _, e = tx.Exec(`CREATE TABLE IF NOT EXISTS external_snapshots(
 id INTEGER PRIMARY KEY,subscription_id INTEGER NOT NULL REFERENCES external_subscriptions(id) ON DELETE CASCADE,
 created_at DATETIME NOT NULL,snapshot_json TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS external_snapshot_source ON external_snapshots(subscription_id,id);
 INSERT INTO schema_migrations VALUES(19)`); e != nil {
			return e
		}
	}
	if v < 20 {
		if _, e = tx.Exec(`DROP TABLE IF EXISTS tuning_operations;
 INSERT INTO schema_migrations VALUES(20)`); e != nil {
			return e
		}
	}
	if v < 21 {
		if e = migrateSchemaV21(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(21)`); e != nil {
			return e
		}
	}
	if e = migrateLatencyEndpoints(tx); e != nil {
		return e
	}
	if v < 22 {
		if e = migrateSchemaV22(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(22)`); e != nil {
			return e
		}
	}
	if v < 23 {
		for _, column := range []struct{ name, definition string }{
			{"last_renewal_attempt_at", "INTEGER NOT NULL DEFAULT 0"},
			{"last_renewal_success_at", "INTEGER NOT NULL DEFAULT 0"},
			{"next_renewal_at", "INTEGER NOT NULL DEFAULT 0"},
			{"renewal_failures", "INTEGER NOT NULL DEFAULT 0"},
			{"last_sync_at", "INTEGER NOT NULL DEFAULT 0"},
			{"sync_status", "TEXT NOT NULL DEFAULT 'unknown'"},
			{"sync_error", "TEXT NOT NULL DEFAULT ''"},
		} {
			if e = ensureTableColumn(tx, "certificates", column.name, column.definition); e != nil {
				return e
			}
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(23)`); e != nil {
			return e
		}
	}
	if v < 24 {
		if e = migrateSchemaV24(tx); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(24)`); e != nil {
			return e
		}
	}
	if v < 25 {
		if e = ensureTableColumn(tx, "entitlement_intervals", "node_quota_id", "INTEGER"); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(25)`); e != nil {
			return e
		}
	}
	if v < 26 {
		if e = ensureTableColumn(tx, "inbound_publish_states", "desired_revision", "INTEGER NOT NULL DEFAULT 1"); e != nil {
			return e
		}
		if e = ensureTableColumn(tx, "inbound_deployment_items", "expected_revision", "INTEGER NOT NULL DEFAULT 0"); e != nil {
			return e
		}
		if _, e = tx.Exec(`UPDATE entitlement_intervals SET node_quota_id=NULL WHERE node_quota_id=0`); e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO schema_migrations VALUES(26)`); e != nil {
			return e
		}
	}
	if e = migrateSharedPasswords(tx); e != nil {
		return e
	}
	if _, e = tx.Exec(`CREATE TABLE IF NOT EXISTS access_log_receipts(node_id INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,batch_id TEXT NOT NULL)`); e != nil {
		return e
	}
	if e = ensureIndexes(tx); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	s.settingsGen.Add(1)
	return nil
}

func ensureIndexes(tx *sql.Tx) error {
	_, err := tx.Exec(`
		CREATE INDEX IF NOT EXISTS idx_traffic_packs_user ON traffic_packs(user_id,expire_at,id);
		CREATE INDEX IF NOT EXISTS idx_traffic_packs_expiry ON traffic_packs(expire_at) WHERE used_bytes<total_bytes;
		CREATE INDEX IF NOT EXISTS idx_task_queue ON task_items(task_id,status,id);
		CREATE INDEX IF NOT EXISTS idx_traffic_ledger_attributed_time ON traffic_ledger(collected_at_ns) WHERE reconcile_status='attributed';
		CREATE INDEX IF NOT EXISTS idx_entitlement_intervals_closed ON entitlement_intervals(effective_to) WHERE effective_to>0;
		CREATE INDEX IF NOT EXISTS idx_task_waiting_reconnect ON task_items(updated_at,task_id) WHERE status='waiting_reconnect' AND updated_at>0;
		CREATE INDEX IF NOT EXISTS idx_audit_action_id ON audit_logs(action,id DESC);
		CREATE INDEX IF NOT EXISTS idx_nodes_ddns_cert ON nodes(json_extract(config,'$.ddns.cert_id'));
		DROP INDEX IF EXISTS idx_install_events_enroll;
		CREATE INDEX IF NOT EXISTS idx_metrics_ts ON node_metrics_history(ts);
		DROP INDEX IF EXISTS traffic_user;
		CREATE INDEX IF NOT EXISTS idx_sub_pull_time ON sub_pull_logs(pulled_at DESC, id DESC);
		CREATE INDEX IF NOT EXISTS idx_latency_sampled_at ON node_latency_history(sampled_at);
		CREATE INDEX IF NOT EXISTS idx_relays_entry ON relays(entry_inbound_id);
		CREATE INDEX IF NOT EXISTS idx_relays_exit_inbound ON relays(exit_inbound_id);
		CREATE INDEX IF NOT EXISTS idx_relays_exit_external ON relays(exit_external_id);
		CREATE INDEX IF NOT EXISTS idx_users_policy_group ON users(policy_group_id);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_group_memberships_current ON group_memberships(user_id, group_id) WHERE status <> 'left';
		CREATE INDEX IF NOT EXISTS idx_group_memberships_user ON group_memberships(user_id, status);
		CREATE INDEX IF NOT EXISTS idx_group_memberships_group ON group_memberships(group_id, status);
		CREATE INDEX IF NOT EXISTS idx_group_memberships_expire ON group_memberships(expire_at);
		CREATE INDEX IF NOT EXISTS idx_entitlement_intervals_lookup ON entitlement_intervals(user_id, inbound_id, effective_from, effective_to);
	`)
	return err
}
func (s *Store) Close() error {
	var rerr error
	if s.readDB != nil && s.readDB != s.DB {
		rerr = s.readDB.Close()
	}
	return errors.Join(rerr, s.DB.Close())
}
func (s *Store) AdminCount() (int, error) {
	var n int
	e := s.Reader().QueryRow(`SELECT COUNT(*) FROM admins`).Scan(&n)
	return n, e
}
func (s *Store) CreateAdmin(user, hash string) (model.Admin, error) {
	a := model.Admin{Username: user, PasswordHash: hash, CreatedAt: time.Now().UTC()}
	r, e := s.DB.Exec(`INSERT INTO admins(username,password_hash,created_at) VALUES(?,?,?)`, user, hash, a.CreatedAt)
	if e == nil {
		a.ID, e = r.LastInsertId()
		if e == nil {
			s.invalidateAdmin(a.ID)
		}
	}
	return a, e
}
func scanAdmin(r *sql.Row) (a model.Admin, e error) {
	var enabled int
	var hashesJSON string
	e = r.Scan(&a.ID, &a.Username, &a.PasswordHash, &a.TOTPSecret, &enabled, &hashesJSON, &a.TOTPLastStep, &a.SessionVersion, &a.CreatedAt)
	if e != nil {
		return
	}
	if a.SessionVersion <= 0 {
		a.SessionVersion = 1
	}
	a.TOTPEnabled = enabled != 0
	a.TOTPRecoveryHashesRaw = hashesJSON
	if hashesJSON != "" {
		_ = json.Unmarshal([]byte(hashesJSON), &a.TOTPRecoveryHashes)
	}
	a.RecoveryCodesRemaining = len(a.TOTPRecoveryHashes)
	return
}
func cloneAdmin(a model.Admin) model.Admin {
	if a.TOTPRecoveryHashes != nil {
		a.TOTPRecoveryHashes = slices.Clone(a.TOTPRecoveryHashes)
	}
	return a
}
func (s *Store) AdminByUsername(u string) (model.Admin, error) {
	return scanAdmin(s.Reader().QueryRow(`SELECT id,username,password_hash,totp_secret,totp_enabled,totp_recovery_hashes,totp_last_step,session_version,created_at FROM admins WHERE username=?`, u))
}
func (s *Store) AdminByID(id int64) (model.Admin, error) {
	s.adminMu.RLock()
	cached, ok := s.admins[id]
	s.adminMu.RUnlock()
	if ok {
		return cloneAdmin(cached), nil
	}
	s.adminMu.Lock()
	defer s.adminMu.Unlock()
	if cached, ok := s.admins[id]; ok {
		return cloneAdmin(cached), nil
	}
	a, e := scanAdmin(s.Reader().QueryRow(`SELECT id,username,password_hash,totp_secret,totp_enabled,totp_recovery_hashes,totp_last_step,session_version,created_at FROM admins WHERE id=?`, id))
	if e == nil {
		if s.admins == nil {
			s.admins = make(map[int64]model.Admin)
		}
		s.admins[id] = cloneAdmin(a)
	}
	return a, e
}
func (s *Store) BumpAdminSessionVersion(id int64) (int64, error) {
	var next int64
	err := s.DB.QueryRow(`UPDATE admins SET session_version = COALESCE(session_version, 1) + 1 WHERE id=? RETURNING session_version`, id).Scan(&next)
	if err == nil {
		s.invalidateAdmin(id)
	}
	return next, err
}

// Editors use updated_at as a revision. Successive commits can share a clock
// tick, or the local clock can lag a timestamp read from a restored backup.
func nextUpdatedAt(previous time.Time) time.Time {
	now := time.Now().UTC()
	if !now.After(previous) {
		return previous.UTC().Add(time.Nanosecond)
	}
	return now
}

func affected(r sql.Result, e error) error {
	if e != nil {
		return e
	}
	n, e := r.RowsAffected()
	if n == 0 && e == nil {
		return sql.ErrNoRows
	}
	return e
}
func (s *Store) UpdatePassword(id int64, oldHash, hash string) error {
	err := affected(s.DB.Exec(`UPDATE admins SET password_hash=? WHERE id=? AND password_hash=?`, hash, id, oldHash))
	if err == nil {
		s.invalidateAdmin(id)
	}
	return err
}

const nodeColumns = `id,token,config,os,arch,agent_version,last_seen_at,created_at,updated_at`
const nodeSelectColumns = nodeColumns + `,COALESCE(active_enrollment_id,0)`
const columns = nodeSelectColumns + `,(SELECT COUNT(*) FROM inbounds WHERE node_id=nodes.id)`

func scanNode(r interface{ Scan(...any) error }) (n model.Node, e error) {
	var b string
	var cfg model.Node
	e = r.Scan(&n.ID, &n.Token, &b, &n.OS, &n.Arch, &n.AgentVersion, &n.LastSeenAt, &n.CreatedAt, &n.UpdatedAt, &n.ActiveEnrollmentID, &n.InboundCount)
	if e != nil {
		return
	}
	if e = json.Unmarshal([]byte(b), &cfg); e != nil {
		return
	}
	cfg.ID, cfg.Token, cfg.OS, cfg.Arch, cfg.AgentVersion, cfg.LastSeenAt, cfg.CreatedAt, cfg.UpdatedAt = n.ID, n.Token, n.OS, n.Arch, n.AgentVersion, n.LastSeenAt, n.CreatedAt, n.UpdatedAt
	cfg.ActiveEnrollmentID = n.ActiveEnrollmentID
	cfg.InboundCount = n.InboundCount
	cfg.TrafficMultiplier = model.EffectiveTrafficMultiplier(cfg.TrafficMultiplier)
	return cfg, nil
}
func prepareNodeConfig(n *model.Node) {
	n.Latency, n.Route, n.UnlockProbe, n.DiskUsed, n.DiskTotal = nil, nil, nil, 0, 0
	n.SyncResults, n.AccessLogs, n.TrafficOutbox = nil, nil, nil
	n.Lifecycle, n.DeploymentSummary, n.Initialization = nil, nil, nil
	n.TrafficMultiplier = model.EffectiveTrafficMultiplier(n.TrafficMultiplier)
}

func (s *Store) CreateNode(n model.Node) (model.Node, error) {
	if err := n.ValidateAccess(); err != nil {
		return n, err
	}
	prepareNodeConfig(&n)
	b, e := json.Marshal(n)
	if e != nil {
		return n, e
	}
	t, now := crypto.RandomHex(32), time.Now().UTC()
	r, e := s.DB.Exec(`INSERT INTO nodes(token,config,created_at,updated_at)VALUES(?,?,?,?)`, t, string(b), now, now)
	if e != nil {
		return n, e
	}
	id, e := r.LastInsertId()
	if e != nil {
		return n, e
	}
	return s.GetNode(id)
}
func (s *Store) getNode(r *sql.Row) (model.Node, error) {
	n, e := scanNode(r)
	if e == nil {
		n.Kernels, e = s.ListKernels(n.ID)
	}
	return n, e
}

// GetNodeConfig omits kernel inventory and inbound counts for routing decisions.
func (s *Store) GetNodeConfig(id int64) (model.Node, error) {
	return scanNode(s.Reader().QueryRow(`SELECT `+nodeSelectColumns+`,0 FROM nodes WHERE id=?`, id))
}

func (s *Store) GetNode(id int64) (model.Node, error) {
	return s.getNode(s.Reader().QueryRow(`SELECT `+columns+` FROM nodes WHERE id=?`, id))
}
func (s *Store) GetByToken(t string) (model.Node, error) {
	return s.getNode(s.Reader().QueryRow(`SELECT `+columns+` FROM nodes WHERE token=?`, t))
}
func (s *Store) ListNodes() ([]model.Node, error) {
	out := []model.Node{}
	r, e := s.Reader().Query(`SELECT ` + nodeSelectColumns + `, COALESCE(counts.total, 0)
		FROM nodes LEFT JOIN (SELECT node_id, COUNT(*) AS total FROM inbounds GROUP BY node_id) counts
		ON counts.node_id = nodes.id ORDER BY created_at, id`)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	byID := make(map[int64]int)
	for r.Next() {
		n, e := scanNode(r)
		if e != nil {
			return nil, e
		}
		n.Kernels = []model.NodeKernel{}
		byID[n.ID] = len(out)
		out = append(out, n)
	}
	if e = r.Err(); e != nil {
		return nil, e
	}
	if len(out) == 0 {
		return out, nil
	}
	kernels, e := s.Reader().Query(`SELECT node_id, state FROM node_kernels ORDER BY node_id, kernel_type`)
	if e != nil {
		return nil, e
	}
	defer kernels.Close()
	for kernels.Next() {
		var id int64
		var state string
		var kernel model.NodeKernel
		if e = kernels.Scan(&id, &state); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(state), &kernel); e != nil {
			return nil, e
		}
		if i, ok := byID[id]; ok {
			out[i].Kernels = append(out[i].Kernels, kernel)
		}
	}
	return out, kernels.Err()
}
func (s *Store) UpdateNode(n model.Node) error {
	return s.updateNode(n, false)
}

func (s *Store) UpdateNodeWithRouting(n model.Node) error {
	return s.updateNode(n, true)
}

func (s *Store) updateNode(n model.Node, replaceRouting bool) error {
	if err := n.ValidateAccess(); err != nil {
		return err
	}
	prepareNodeConfig(&n)
	n.Token = ""
	n.Kernels = nil
	b, e := json.Marshal(n)
	if e != nil {
		return e
	}
	return affected(s.DB.Exec(`UPDATE nodes SET config=json_set(?1,
		'$.routing',json(CASE WHEN ?2 THEN json_extract(?1,'$.routing') ELSE json_extract(config,'$.routing') END),
		'$.ddns',json_extract(config,'$.ddns'),
		'$.upload_used',json_extract(config,'$.upload_used'),
		'$.download_used',json_extract(config,'$.download_used'),
		'$.traffic_used',json_extract(config,'$.traffic_used'),
		'$.last_reset_at',json_extract(config,'$.last_reset_at'),
		'$.last_reset_month',json_extract(config,'$.last_reset_month')),updated_at=?3 WHERE id=?4`, string(b), replaceRouting, time.Now().UTC(), n.ID))
}
func (s *Store) SetNodeRouting(nodeID int64, routing *model.NodeRouting) error {
	return setNodeRouting(s.DB, nodeID, routing)
}
func setNodeRouting(q interface {
	Exec(string, ...any) (sql.Result, error)
}, nodeID int64, routing *model.NodeRouting) error {
	if err := routing.ValidateAllowedSources(); err != nil {
		return err
	}
	data, err := json.Marshal(routing)
	if err != nil {
		return err
	}
	return affected(q.Exec(`UPDATE nodes SET config=json_set(config, '$.routing', json(?)),updated_at=? WHERE id=?`,
		string(data), time.Now().UTC(), nodeID))
}
func setNodeLatencyTargets(tx *sql.Tx, nodeID int64, targets *model.NodeLatencyTargets) error {
	data, err := json.Marshal(targets)
	if err != nil {
		return err
	}
	return affected(tx.Exec(`UPDATE nodes SET config=json_set(config,'$.latency_targets',json(?)),updated_at=? WHERE id=?`, string(data), time.Now().UTC(), nodeID))
}

func (s *Store) DeleteNode(id int64) error {
	return s.deleteAndPruneUserPolicies("DELETE FROM nodes WHERE id=?", id)
}
func (s *Store) ResetToken(id int64) (string, error) {
	t := crypto.RandomHex(32)
	return t, affected(s.DB.Exec(`UPDATE nodes SET token=?,active_enrollment_id=0,updated_at=? WHERE id=?`, t, time.Now().UTC(), id))
}
func (s *Store) UpdateLastSeenAndMeta(id int64, os, arch, version string) error {
	return affected(s.DB.Exec(`UPDATE nodes SET last_seen_at=?,os=coalesce(nullif(?,''),os),arch=coalesce(nullif(?,''),arch),agent_version=coalesce(nullif(?,''),agent_version) WHERE id=?`, time.Now().UTC(), os, arch, version, id))
}
func (s *Store) ListKernels(id int64) ([]model.NodeKernel, error) {
	out := []model.NodeKernel{}
	r, e := s.Reader().Query(`SELECT state FROM node_kernels WHERE node_id=? ORDER BY kernel_type`, id)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	for r.Next() {
		var b string
		var k model.NodeKernel
		if e = r.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal([]byte(b), &k); e != nil {
			return nil, e
		}
		out = append(out, k)
	}
	return out, r.Err()
}
func (s *Store) UpsertKernel(id int64, k model.NodeKernel) error { return upsertKernel(s.DB, id, k) }

func upsertKernel(q interface {
	Exec(string, ...any) (sql.Result, error)
}, id int64, k model.NodeKernel) error {
	b, e := json.Marshal(k)
	if e != nil {
		return e
	}
	_, e = q.Exec(`INSERT INTO node_kernels VALUES(?,?,?) ON CONFLICT(node_id,kernel_type) DO UPDATE SET state=excluded.state`, id, k.KernelType, string(b))
	return e
}
func (s *Store) GetAll() (model.SystemSettings, error) {
	m := model.SystemSettings{SubPath: "sub", DefaultTheme: "system", TrafficRetentionDays: 365, LatencyTargets: []model.LatencyTarget{}, FeaturePortal: true, Version: version.Version}
	m.Telegram = model.DefaultTelegramConfig()
	m.Bark = model.DefaultBarkConfig()
	m.BackupSchedule = model.DefaultBackupScheduleConfig()
	r, e := s.Reader().Query(`SELECT key,value FROM settings`)
	if e != nil {
		return m, e
	}
	defer r.Close()
	for r.Next() {
		var k, v string
		if e = r.Scan(&k, &v); e != nil {
			return m, e
		}
		switch k {
		case "telegram_config":
			if e = json.Unmarshal([]byte(v), &m.Telegram); e != nil {
				return m, e
			}
		case "webhook_config":
			if v != "" {
				if e = json.Unmarshal([]byte(v), &m.Webhook); e != nil {
					return m, e
				}
			}
		case "bark_config":
			if v != "" {
				if e = json.Unmarshal([]byte(v), &m.Bark); e != nil {
					return m, e
				}
			}
		case "backup_schedule":
			if v != "" {
				if e = json.Unmarshal([]byte(v), &m.BackupSchedule); e != nil {
					return m, e
				}
			}
		case "sub_path":
			m.SubPath = v
		case "sub_auto_region_groups":
			m.SubAutoRegionGroups = v == "1" || v == "true"
		case "unlock_probe_schedule_hours":
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				m.UnlockProbeScheduleHours = n
			}
		case "portal_announcement":
			m.PortalAnnouncement = v
		case "portal_allow_token_reset":
			m.PortalAllowTokenReset = v == "1" || v == "true"
		case "feature_tg_rider_bind":
			m.FeatureTGRiderBind = v == "1" || v == "true"
		case "feature_portal":
			m.FeaturePortal = v == "1" || v == "true"
		case "github_proxy":
			m.GitHubProxy = v
		case "hub_public_url":
			m.HubPublicURL = v
		case "default_theme":
			m.DefaultTheme = v
		case "latency_targets":
			if e = json.Unmarshal([]byte(v), &m.LatencyTargets); e != nil {
				return m, e
			}
		case "traffic_retention_days":
			m.TrafficRetentionDays, e = strconv.Atoi(v)
			if e != nil {
				return m, e
			}
		}
	}
	return m, r.Err()
}

// Store the target pool and invalidate snapshots in the same transaction so
// that even a restart immediately after a settings change sees current routes.
func (s *Store) SetManyWithProbeChanges(m model.SystemSettings, changed map[int64]model.NodeLatency) error {
	if m.LatencyTargets == nil {
		m.LatencyTargets = []model.LatencyTarget{}
	}
	targets, e := json.Marshal(m.LatencyTargets)
	if e != nil {
		return e
	}
	telegram, e := json.Marshal(m.Telegram)
	if e != nil {
		return e
	}
	webhook, e := json.Marshal(m.Webhook)
	if e != nil {
		return e
	}
	bark, e := json.Marshal(m.Bark)
	if e != nil {
		return e
	}
	backupSched, e := json.Marshal(m.BackupSchedule)
	if e != nil {
		return e
	}
	boolStr := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	tx, e := s.DB.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for k, v := range map[string]string{
		"sub_path": m.SubPath, "github_proxy": m.GitHubProxy, "hub_public_url": m.HubPublicURL,
		"default_theme": m.DefaultTheme, "traffic_retention_days": strconv.Itoa(m.TrafficRetentionDays),
		"latency_targets": string(targets), "telegram_config": string(telegram),
		"webhook_config": string(webhook), "bark_config": string(bark), "backup_schedule": string(backupSched),
		"sub_auto_region_groups":      boolStr(m.SubAutoRegionGroups),
		"unlock_probe_schedule_hours": strconv.Itoa(m.UnlockProbeScheduleHours),
		"portal_announcement":         m.PortalAnnouncement,
		"portal_allow_token_reset":    boolStr(m.PortalAllowTokenReset),
		"feature_tg_rider_bind":       boolStr(m.FeatureTGRiderBind),
		"feature_portal":              boolStr(m.FeaturePortal),
	} {
		if _, e = tx.Exec(`INSERT INTO settings VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); e != nil {
			return e
		}
	}
	for id, latest := range changed {
		if _, e = tx.Exec(`DELETE FROM node_routes WHERE node_id=?`, id); e != nil {
			return e
		}
		if e = writeLatestLatency(tx, id, latest); e != nil {
			return e
		}
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	s.settingsGen.Add(1)
	return nil
}
func (s *Store) DashboardCounts() (m model.DashboardSummary, e error) {
	e = s.Reader().QueryRow(`
		SELECT (SELECT COUNT(*) FROM nodes),
			(SELECT COUNT(*) FROM inbounds),
			(SELECT COUNT(*) FROM inbounds WHERE enabled),
			(SELECT COUNT(*) FROM external_nodes),
			(SELECT COUNT(*) FROM external_nodes WHERE enabled),
			(SELECT COUNT(*) FROM users),
			(SELECT COUNT(*) FROM sub_pull_logs WHERE format <> 'portal' AND pulled_at >= unixepoch() - 86400),
			(SELECT COUNT(DISTINCT client_ip) FROM sub_pull_logs WHERE format <> 'portal' AND pulled_at >= unixepoch() - 86400),
			(SELECT COUNT(*) FROM certificates),
			(SELECT COUNT(*) FROM certificates WHERE not_after BETWEEN unixepoch() AND unixepoch('now','+30 days')),
			(SELECT COUNT(*) FROM certificates WHERE not_after > unixepoch() AND not_after <= unixepoch('now','+14 days')),
			(SELECT COUNT(*) FROM certificates WHERE last_error <> '' OR not_after <= unixepoch())`).
		Scan(&m.NodesTotal, &m.InboundsTotal, &m.InboundsEnabled, &m.ExternalNodesTotal, &m.ExternalNodesEnabled,
			&m.UsersTotal,
			&m.Pulls24h, &m.PullIPs24h, &m.CertsTotal, &m.CertsExpiring, &m.CertsExpiring14d, &m.CertsFailed)
	if e == nil {
		var alertUsers []model.DashboardAlertUser
		m.UsersActive, m.UsersExpiring, m.UsersExpiring14d, m.UsersExhausted, alertUsers, e = s.dashboardUserMetrics()
		m.AlertUsers = alertUsers
		_ = s.Reader().QueryRow(`SELECT
			(SELECT COUNT(DISTINCT user_id) FROM group_memberships WHERE occupies_seat = 1 AND left_at = 0),
			(SELECT COUNT(*) FROM group_memberships WHERE occupies_seat = 1 AND left_at = 0),
			(SELECT COUNT(*) FROM policy_groups WHERE archived = 0)`).
			Scan(&m.ActiveRiders, &m.OccupiedSeats, &m.GroupsTotal)
	}
	if e == nil {
		m.TopUsers, e = s.queryUsers(usersWithPulls + ` WHERE users.id IN (SELECT id FROM users ORDER BY traffic_used DESC, id LIMIT 5)
			GROUP BY users.id ORDER BY traffic_used DESC, users.id`)
		if e == nil {
			e = s.attachMemberships(m.TopUsers)
		}
	}
	if e == nil {
		m.RecentPulls, e = s.recentPulls()
	}
	if e == nil {
		m.Relays, e = s.dashboardRelays()
	}
	if e == nil {
		m.RecentNotifications, e = s.NotificationLogs(6)
	}
	if e == nil {
		m.AlertCerts, e = s.dashboardAlertCerts()
	}
	return
}

func (s *Store) dashboardUserMetrics() (active, expiring7d, expiring14d, exhausted int, alerts []model.DashboardAlertUser, err error) {
	alerts = make([]model.DashboardAlertUser, 0)
	users, err := s.queryUserRows(`SELECT `+userCols+`,0,0,NULL FROM users ORDER BY id`, false)
	if err != nil {
		return 0, 0, 0, 0, nil, err
	}
	if err = s.attachMemberships(users); err != nil {
		return 0, 0, 0, 0, nil, err
	}
	now := time.Now().Unix()
	cut7 := now + 7*86400
	cut14 := now + 14*86400
	for _, u := range users {
		eff := u.EffectiveStatus
		if eff == "" {
			eff = model.UserEffectiveStatus(u, u.Memberships, now)
		}
		if eff == model.MembershipStatusActive {
			active++
			nextExp := u.NextExpireAt
			if nextExp > now && nextExp <= cut7 {
				expiring7d++
			}
			if nextExp > now && nextExp <= cut14 {
				expiring14d++
			}
		}
		sources := model.UserEntitlementSources(u, u.Memberships, now)
		anyExhausted := false
		anyExpiring14 := false
		var alertExp, alertLimit, alertUsed int64
		for _, src := range sources {
			if src.Status == model.MembershipStatusExhausted {
				anyExhausted = true
				alertLimit = src.TrafficLimit
				alertUsed = src.TrafficUsed
			}
			if src.Usable && src.ExpireAt > now && src.ExpireAt <= cut14 {
				anyExpiring14 = true
				if alertExp == 0 || src.ExpireAt < alertExp {
					alertExp = src.ExpireAt
				}
			}
		}
		if u.Enabled && anyExhausted {
			exhausted++
		}
		if u.Enabled && (anyExpiring14 || anyExhausted) {
			if alertExp == 0 {
				alertExp = u.NextExpireAt
				if alertExp == 0 {
					alertExp = u.ExpireAt
				}
			}
			if alertLimit == 0 {
				alertLimit = u.TrafficLimit
				alertUsed = u.TrafficUsed
			}
			alerts = append(alerts, model.DashboardAlertUser{
				ID:           u.ID,
				Username:     u.Username,
				Enabled:      u.Enabled,
				ExpireAt:     alertExp,
				TrafficLimit: alertLimit,
				TrafficUsed:  alertUsed,
			})
		}
	}
	return active, expiring7d, expiring14d, exhausted, alerts, nil
}

func (s *Store) dashboardAlertCerts() ([]model.DashboardAlertCert, error) {
	rows, err := s.Reader().Query(`SELECT id, name, domain, not_after, last_error
		FROM certificates
		WHERE last_error <> '' OR not_after <= unixepoch('now', '+14 days')
		ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.DashboardAlertCert, 0)
	for rows.Next() {
		var c model.DashboardAlertCert
		if err := rows.Scan(&c.ID, &c.Name, &c.Domain, &c.NotAfter, &c.LastError); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) recentPulls() ([]model.DashboardPullLog, error) {
	rows, err := s.Reader().Query(`SELECT p.id, p.user_id, u.username, p.client_ip, p.user_agent, p.format, p.endpoint_count, p.pulled_at,
			(SELECT COUNT(DISTINCT s.client_ip) FROM sub_pull_logs s WHERE s.user_id = p.user_id AND s.format <> 'portal' AND s.pulled_at >= unixepoch() - 86400)
		FROM sub_pull_logs p JOIN users u ON u.id = p.user_id
		WHERE p.format <> 'portal'
		ORDER BY p.pulled_at DESC, p.id DESC LIMIT 8`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pulls := make([]model.DashboardPullLog, 0, 8)
	for rows.Next() {
		var p model.DashboardPullLog
		if err := rows.Scan(&p.ID, &p.UserID, &p.Username, &p.ClientIP, &p.UserAgent, &p.Format, &p.EndpointCount, &p.PulledAt, &p.UniqueIPs24h); err != nil {
			return nil, err
		}
		pulls = append(pulls, p)
	}
	return pulls, rows.Err()
}

func (s *Store) dashboardRelays() ([]model.DashboardRelay, error) {
	rows, err := s.Reader().Query(`SELECT r.id, r.name, r.mode, r.enabled,
			entry.node_id, COALESCE(json_extract(en.config, '$.name'), ''),
			entry.name, entry.protocol,
			CASE WHEN json_extract(en.config, '$.enabled') AND entry.enabled THEN 1 ELSE 0 END,
			r.exit_type,
			COALESCE(dest.node_id, 0),
			CASE WHEN r.exit_type = 'external' THEN COALESCE(ext.host, '') ELSE COALESCE(json_extract(dn.config, '$.name'), '') END,
			CASE WHEN r.exit_type = 'external' THEN COALESCE(ext.name, '') ELSE COALESCE(dest.name, '') END,
			CASE WHEN r.exit_type = 'external' THEN COALESCE(ext.protocol, '') ELSE COALESCE(dest.protocol, '') END,
			CASE WHEN r.exit_type = 'external' THEN ext.id IS NOT NULL ELSE dest.id IS NOT NULL END,
			CASE
				WHEN r.exit_type = 'external' THEN CASE WHEN ext.enabled THEN 1 ELSE 0 END
				ELSE CASE WHEN dest.enabled AND json_extract(dn.config, '$.enabled') THEN 1 ELSE 0 END
			END
		FROM relays r
		JOIN inbounds entry ON entry.id = r.entry_inbound_id
		JOIN nodes en ON en.id = entry.node_id
		LEFT JOIN inbounds dest ON r.exit_type = 'inbound' AND dest.id = r.exit_inbound_id
		LEFT JOIN nodes dn ON dn.id = dest.node_id
		LEFT JOIN external_nodes ext ON r.exit_type = 'external' AND ext.id = r.exit_external_id
		ORDER BY r.sort_order, r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]model.DashboardRelay, 0)
	for rows.Next() {
		var item model.DashboardRelay
		if err := rows.Scan(
			&item.ID, &item.Name, &item.Mode, &item.Enabled,
			&item.EntryNodeID, &item.EntryHost, &item.EntryInbound, &item.EntryProto, &item.EntryEnabled,
			&item.ExitType, &item.ExitNodeID, &item.ExitHost, &item.ExitName, &item.ExitProto,
			&item.ExitExists, &item.ExitEnabled,
		); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
