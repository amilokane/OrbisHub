package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/orbishub/orbishub/internal/model"
)

const MaxRevisionsPerObject = 30

func ensureTableColumn(tx *sql.Tx, table, column, def string) error {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = tx.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, def))
	return err
}

func migrateSchemaV14(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS config_revisions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			object_type TEXT NOT NULL,
			object_id INTEGER NOT NULL,
			revision INTEGER NOT NULL,
			actor TEXT NOT NULL DEFAULT '',
			source TEXT NOT NULL DEFAULT 'api',
			summary TEXT NOT NULL DEFAULT '',
			snapshot_json TEXT NOT NULL,
			affected_summary TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(object_type, object_id, revision)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_config_revisions_obj ON config_revisions(object_type, object_id, revision DESC)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	if err := ensureTableColumn(tx, "sub_templates", "revision", "INTEGER NOT NULL DEFAULT 1"); err != nil {
		return err
	}
	if err := ensureTableColumn(tx, "sub_templates", "rules_json", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return err
	}
	return nil
}

var sensitiveFieldSubstrings = []string{"password", "secret", "private_key", "token", "key_pem", "passphrase", "api_key"}

func isSensitiveKey(k string) bool {
	lk := strings.ToLower(k)
	for _, sub := range sensitiveFieldSubstrings {
		if strings.Contains(lk, sub) {
			return true
		}
	}
	return false
}

func redactValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if isSensitiveKey(k) {
				if s, ok := val.(string); ok && s != "" && !strings.HasPrefix(s, "[REDACTED_REF:") {
					sum := sha256.Sum256([]byte(s))
					out[k] = "[REDACTED_REF:" + hex.EncodeToString(sum[:4]) + "]"
					continue
				}
			}
			out[k] = redactValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = redactValue(item)
		}
		return out
	default:
		return v
	}
}

func RedactSnapshotJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	var parsed any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return string(raw)
	}
	redacted, err := json.Marshal(redactValue(parsed))
	if err != nil {
		return string(raw)
	}
	return string(redacted)
}

func ComputeJSONDiff(beforeJSON, afterJSON string) []model.RevisionDiffEntry {
	var bMap, aMap map[string]any
	_ = json.Unmarshal([]byte(beforeJSON), &bMap)
	_ = json.Unmarshal([]byte(afterJSON), &aMap)
	if bMap == nil {
		bMap = map[string]any{}
	}
	if aMap == nil {
		aMap = map[string]any{}
	}
	keysMap := map[string]bool{}
	for k := range bMap {
		keysMap[k] = true
	}
	for k := range aMap {
		keysMap[k] = true
	}
	keys := make([]string, 0, len(keysMap))
	for k := range keysMap {
		if k == "updated_at" || k == "created_at" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var diffs []model.RevisionDiffEntry
	for _, k := range keys {
		bv, _ := json.Marshal(bMap[k])
		av, _ := json.Marshal(aMap[k])
		if string(bv) != string(av) {
			diffs = append(diffs, model.RevisionDiffEntry{
				Field:  k,
				Before: string(bv),
				After:  string(av),
			})
		}
	}
	return diffs
}

func (s *Store) RecordConfigRevision(objectType string, objectID int64, actor, source, summary string, snapshot any) (model.ConfigRevision, error) {

	tx, err := s.DB.Begin()
	if err != nil {
		return model.ConfigRevision{}, err
	}
	defer tx.Rollback()

	id, err := recordRevisionTx(tx, objectType, objectID, actor, source, summary, snapshot)
	if err != nil {
		return model.ConfigRevision{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.ConfigRevision{}, err
	}
	return s.GetConfigRevision(id)
}

func (s *Store) ListConfigRevisions(objectType string, objectID int64, limit int) ([]model.ConfigRevision, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	q := `SELECT id,object_type,object_id,revision,actor,source,summary,snapshot_json,affected_summary,created_at FROM config_revisions WHERE 1=1`
	args := []any{}
	if objectType != "" {
		q += ` AND object_type = ?`
		args = append(args, objectType)
	}
	if objectID > 0 {
		q += ` AND object_id = ?`
		args = append(args, objectID)
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.Reader().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ConfigRevision{}
	for rows.Next() {
		var r model.ConfigRevision
		if err := rows.Scan(&r.ID, &r.ObjectType, &r.ObjectID, &r.Revision, &r.Actor, &r.Source, &r.Summary, &r.SnapshotJSON, &r.AffectedSummary, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetConfigRevision(id int64) (model.ConfigRevision, error) {
	var r model.ConfigRevision
	err := s.Reader().QueryRow(`SELECT id,object_type,object_id,revision,actor,source,summary,snapshot_json,affected_summary,created_at
		FROM config_revisions WHERE id = ?`, id).Scan(
		&r.ID, &r.ObjectType, &r.ObjectID, &r.Revision, &r.Actor, &r.Source, &r.Summary, &r.SnapshotJSON, &r.AffectedSummary, &r.CreatedAt)
	return r, err
}

func recordRevisionTx(tx *sql.Tx, objectType string, objectID int64, actor, source, summary string, snapshot any) (int64, error) {
	snapJSON := RedactSnapshotJSON(snapshot)
	var maxRev int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(revision), 0) FROM config_revisions WHERE object_type = ? AND object_id = ?`, objectType, objectID).Scan(&maxRev); err != nil {
		return 0, err
	}
	nextRev := maxRev + 1
	if source == "" {
		source = "api"
	}
	res, err := tx.Exec(`INSERT INTO config_revisions(object_type,object_id,revision,actor,source,summary,snapshot_json)
		VALUES(?,?,?,?,?,?,?)`, objectType, objectID, nextRev, actor, source, summary, snapJSON)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()

	// Retain latest 30 revisions per object.
	_, err = tx.Exec(`DELETE FROM config_revisions
		WHERE object_type = ? AND object_id = ? AND id NOT IN (
			SELECT id FROM config_revisions WHERE object_type = ? AND object_id = ? ORDER BY revision DESC LIMIT ?
		)`, objectType, objectID, objectType, objectID, MaxRevisionsPerObject)

	return id, err
}
