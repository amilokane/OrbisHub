package db

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// VACUUM INTO includes committed WAL pages. Reserve the single writer
// connection through verification to keep local row counts stable.
func (s *Store) snapshot(ctx context.Context, reason string) error {
	conn, err := s.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var index int
	var name, path string
	if err = conn.QueryRowContext(ctx, "PRAGMA database_list").Scan(&index, &name, &path); err != nil {
		return err
	}
	if path == "" {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".before-"+reason+"-*.sqlite")
	if err != nil {
		return err
	}
	dst := f.Name()
	verified := false
	defer func() {
		if !verified {
			os.Remove(dst)
		}
	}()
	if err = f.Close(); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "VACUUM INTO ?", dst); err != nil {
		return err
	}
	copyDB, err := sql.Open("sqlite", dst)
	if err != nil {
		return err
	}
	defer copyDB.Close()
	var result string
	if err = copyDB.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("snapshot verification: %s", result)
	}
	rows, err := conn.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type='table'")
	if err != nil {
		return err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var table string
		if err = rows.Scan(&table); err != nil {
			return err
		}
		tables = append(tables, table)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, table := range tables {
		query := `SELECT COUNT(*) FROM "` + strings.ReplaceAll(table, `"`, `""`) + `"`
		var live, copied int64
		if err = conn.QueryRowContext(ctx, query).Scan(&live); err != nil {
			return err
		}
		if err = copyDB.QueryRowContext(ctx, query).Scan(&copied); err != nil {
			return err
		}
		if copied != live {
			return fmt.Errorf("snapshot count mismatch for %s", table)
		}
	}
	verified = true
	log.Printf("verified SQLite snapshot %s", dst)
	return nil
}

var retiredTables = []string{"quota_threshold_alerts", "host_cost_allocations", "host_expenses", "payments", "group_price_versions", "waitlist_entries", "join_requests", "invitations", "traffic_unattributed", "traffic_pools"}

func retiredSetting(key string) bool {
	switch key {
	case "feature_billing", "feature_invites", "feature_shared_pools", "feature_self_renewal", "feature_host_costs":
		return true
	}
	return false
}
func tableExists(tx *sql.Tx, name string) (bool, error) {
	var found bool
	err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)", name).Scan(&found)
	return found, err
}

func (s *Store) RestoreImpact(ctx context.Context) (map[string]int, error) {
	tx, err := s.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	counts := map[string]int{}
	for _, name := range retiredTables {
		exists, err := tableExists(tx, name)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		var n int
		if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+name).Scan(&n); err != nil {
			return nil, err
		}
		if n > 0 {
			counts[name] = n
		}
	}
	return counts, nil
}
func clearForRestore(ctx context.Context, tx *sql.Tx, d *BackupData) error {
	for _, name := range retiredTables {
		exists, err := tableExists(tx, name)
		if err != nil {
			return err
		}
		if exists {
			if _, err = tx.ExecContext(ctx, "DELETE FROM "+name); err != nil {
				return err
			}
		}
	}
	clear := []string{"rider_sessions", "rider_pairings", "digest_dispatch_log", "alerts", "node_events", "node_metrics_history", "task_attempts", "task_items", "tasks", "agent_install_events", "agent_enrollments", "node_initializations", "inbound_deployment_items", "inbound_deployments", "runtime_auth_snapshots", "node_idempotency_keys", "inbound_idempotency_keys", "node_kernels", "node_latency_latest", "node_latency_history", "node_unlock_probes", "traffic_hourly", "sub_pull_logs", "user_activity_logs", "user_access_logs", "traffic_streams", "node_ddns_secrets"}
	tables := d.tables()
	for i := len(tables) - 1; i >= 0; i-- {
		clear = append(clear, tables[i].name)
	}
	for _, name := range append(clear, "external_subscriptions", "settings") {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+name); err != nil {
			return err
		}
	}
	return nil
}

// Shared totals cannot be used as individual allowances. Unknown limits
// remain exhausted until an administrator assigns a quota.
func normalizeFixedQuotas(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT group_id,id,traffic_used,traffic_limit FROM group_memberships WHERE (traffic_mode<>'fixed' OR group_id IN (SELECT id FROM policy_groups WHERE quota_mode<>'fixed')) AND status<>'left' ORDER BY group_id,id")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var group, id, used, limit int64
		if err = rows.Scan(&group, &id, &used, &limit); err != nil {
			return err
		}
		log.Printf("fixed quota migration group=%d membership=%d used=%d limit=%d review=%t", group, id, used, limit, limit == 0)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	_, err = tx.Exec(`UPDATE group_memberships SET traffic_mode='fixed',quota_unlimited=0
 WHERE quota_source='membership' AND (traffic_mode<>'fixed' OR group_id IN (SELECT id FROM policy_groups WHERE quota_mode<>'fixed'));
 UPDATE policy_groups SET quota_mode='fixed' WHERE quota_mode<>'fixed';
 DELETE FROM settings WHERE key IN ('feature_billing','feature_invites','feature_shared_pools','feature_self_renewal','feature_host_costs');`)
	return err
}
