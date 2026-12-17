package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/sub"
	"github.com/orbishub/orbishub/internal/version"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	BackupFormat       = "orbishub-backup"
	legacyBackupFormat = "nodahub-backup"
)

var ErrInvalidBackup = errors.New("invalid backup")

type Backup struct {
	Format        string         `json:"format"`
	SchemaVersion int            `json:"schema_version"`
	AppVersion    string         `json:"app_version"`
	ExportedAt    time.Time      `json:"exported_at"`
	Counts        map[string]int `json:"counts"`
	Data          *BackupData    `json:"data"`
}

// Rows use SQLite column names and types. The decoder uses json.Number to
// retain all 64 bits of IDs and traffic counters in a JSON round trip.
type BackupRow map[string]any

type BackupData struct {
	Sequences             map[string]int64             `json:"sequences,omitempty"`
	TrafficStreams        []backupTrafficStream        `json:"traffic_streams,omitempty"`
	ExternalSubscriptions []model.ExternalSubscription `json:"external_subscriptions,omitempty"`
	NodeDDNSSecrets       []backupNodeDDNSSecret       `json:"node_ddns_secrets,omitempty"`
	PolicyGroups          []BackupRow                  `json:"policy_groups,omitempty"`
	Settings              map[string]string            `json:"settings"`
	Certificates          []BackupRow                  `json:"certificates"`
	Nodes                 []BackupRow                  `json:"nodes"`
	NodeRoutes            []BackupRow                  `json:"node_routes"`
	Inbounds              []BackupRow                  `json:"inbounds"`
	Users                 []BackupRow                  `json:"users"`
	Templates             []BackupRow                  `json:"sub_templates"`
	ExternalNodes         []BackupRow                  `json:"external_nodes"`
	Relays                []BackupRow                  `json:"relays"`
}

type backupNodeDDNSSecret struct {
	NodeID        int64  `json:"node_id"`
	DNSConfigJSON string `json:"dns_config_json"`
}

// Only configuration tables with AUTOINCREMENT travel in a backup.
var backupSequenceTables = []string{"certificates", "nodes", "inbounds", "users", "sub_templates", "external_subscriptions", "external_nodes", "relays", "policy_groups"}

// Watermarks belong to the quota snapshot: an unacknowledged batch can be
// replayed after restoring a backup on another Hub.
type backupTrafficStream struct {
	Node     int64  `json:"node_id"`
	Stream   string `json:"stream"`
	Sequence int64  `json:"sequence"`
}
type backupTable struct {
	name, columns string
	rows          *[]BackupRow
}

// SQL identifiers always come from this allowlist, never from the upload.
func (d *BackupData) tables() []backupTable {
	return []backupTable{
		{"certificates", "id,name,domain,san_domains,provider,acme_challenge,acme_email,dns_config_json,cert_pem,key_pem,not_after,auto_renew,last_error,created_at,updated_at", &d.Certificates},
		{"nodes", nodeColumns, &d.Nodes},
		{"node_routes", "node_id,result_json,checked_at", &d.NodeRoutes},
		{"inbounds", inCols, &d.Inbounds},
		{"users", userCols, &d.Users},
		{"sub_templates", templateCols, &d.Templates},
		{"external_nodes", externalNodeCols, &d.ExternalNodes},
		{"relays", relayCols, &d.Relays},
	}
}
func (d *BackupData) Counts() map[string]int {
	counts := make(map[string]int)
	for _, table := range d.tables() {
		counts[table.name] = len(*table.rows)
	}
	counts["external_subscriptions"] = len(d.ExternalSubscriptions)
	if len(d.NodeDDNSSecrets) > 0 {
		counts["node_ddns_secrets"] = len(d.NodeDDNSSecrets)
	}
	if len(d.PolicyGroups) > 0 {
		counts["policy_groups"] = len(d.PolicyGroups)
	}
	return counts
}
func (s *Store) ExportBackup(ctx context.Context) (*Backup, error) {
	tx, err := s.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	data := BackupData{Settings: make(map[string]string)}
	data.Sequences = make(map[string]int64)
	for _, table := range backupSequenceTables {
		var seq int64
		err := tx.QueryRowContext(ctx, "SELECT seq FROM sqlite_sequence WHERE name=?", table).Scan(&seq)
		if err == nil {
			data.Sequences[table] = seq
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT key,value FROM settings")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		data.Settings[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	marks, err := tx.QueryContext(ctx, "SELECT node_id,stream,sequence FROM traffic_streams ORDER BY node_id,stream")
	if err != nil {
		return nil, err
	}
	defer marks.Close()
	for marks.Next() {
		var mark backupTrafficStream
		if err = marks.Scan(&mark.Node, &mark.Stream, &mark.Sequence); err != nil {
			return nil, err
		}
		data.TrafficStreams = append(data.TrafficStreams, mark)
	}
	if err = marks.Err(); err != nil {
		return nil, err
	}
	extSubs, err := queryExternalSubscriptions(ctx, tx)
	if err != nil {
		return nil, err
	}
	if len(extSubs) > 0 {
		data.ExternalSubscriptions = extSubs
	}
	ddnsRows, err := tx.QueryContext(ctx, "SELECT node_id,dns_config_json FROM node_ddns_secrets ORDER BY node_id")
	if err != nil {
		return nil, err
	}
	defer ddnsRows.Close()
	for ddnsRows.Next() {
		var sec backupNodeDDNSSecret
		if err = ddnsRows.Scan(&sec.NodeID, &sec.DNSConfigJSON); err != nil {
			return nil, err
		}
		data.NodeDDNSSecrets = append(data.NodeDDNSSecrets, sec)
	}
	if err = ddnsRows.Err(); err != nil {
		return nil, err
	}
	for _, table := range data.tables() {
		if err := exportRows(ctx, tx, table); err != nil {
			return nil, err
		}
	}
	var pgRows []BackupRow
	if err := exportRows(ctx, tx, backupTable{"policy_groups", policyGroupCols, &pgRows}); err != nil {
		return nil, err
	}
	if len(pgRows) > 0 {
		data.PolicyGroups = pgRows
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Backup{Format: BackupFormat, SchemaVersion: SchemaVersion, AppVersion: version.Version, ExportedAt: time.Now().UTC(), Counts: data.Counts(), Data: &data}, nil
}
func exportRows(ctx context.Context, tx *sql.Tx, table backupTable) error {
	// Each allowlisted projection begins with the table's primary key.
	rows, err := tx.QueryContext(ctx, "SELECT "+table.columns+" FROM "+table.name+" ORDER BY 1")
	if err != nil {
		return err
	}
	defer rows.Close()
	columns := strings.Split(table.columns, ",")
	values, ptrs := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		ptrs[i] = &values[i]
	}
	*table.rows = []BackupRow{}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		row := make(BackupRow, len(columns))
		for i, col := range columns {
			if t, ok := values[i].(time.Time); ok {
				row[col] = t.UTC().Format(time.RFC3339Nano)
			} else {
				row[col] = values[i]
			}
		}
		*table.rows = append(*table.rows, row)
	}
	return rows.Err()
}
func invalidField(table, field string) error {
	return fmt.Errorf("%w: invalid %s.%s", ErrInvalidBackup, table, field)
}
func backupInteger(value any) (int64, bool) {
	switch v := value.(type) {
	case int64:
		return v, true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

// SQLite affinity permits arbitrary text in integer and datetime columns.
// Validate every required column before binding it to an INSERT.
func validBackupValue(col string, value any) bool {
	if value == nil {
		switch col {
		case "cert_id", "exit_inbound_id", "exit_external_id", "subscription_id", "last_seen_at", "last_reset_at", "policy_group_id":
			return true
		default:
			return false
		}
	}
	n, integer := backupInteger(value)
	switch col {
	case "id", "node_id", "cert_id", "entry_inbound_id", "exit_inbound_id", "exit_external_id", "subscription_id", "policy_group_id":
		return integer && n > 0 && n < math.MaxInt64
	case "port", "share_port":
		return integer && n >= 0 && n <= 65535 && (n > 0 || col == "share_port")
	case "auto_renew", "enabled", "is_default":
		return integer && (n == 0 || n == 1)
	case "traffic_limit", "traffic_used", "upload_used", "download_used", "not_after", "expire_at", "reset_day", "checked_at", "suspended_until":
		return integer && n >= 0 && (col != "reset_day" || n <= 31)
	case "sort_order":
		return integer
	}
	s, ok := value.(string)
	if !ok {
		return false
	}
	switch col {
	case "created_at", "updated_at", "last_seen_at", "last_reset_at":
		t, err := time.Parse(time.RFC3339Nano, s)
		return err == nil && !t.IsZero()
	case "uuid":
		_, err := uuid.Parse(s)
		return err == nil
	case "token", "username", "sub_token", "password", "domain", "protocol", "kernel_type", "host", "mode", "exit_type":
		return strings.TrimSpace(s) != ""
	case "config":
		var node *model.Node
		if json.Unmarshal([]byte(s), &node) != nil || node == nil {
			return false
		}
		return node.ValidateAccess() == nil && strings.TrimSpace(node.Name) != "" && node.TrafficLimit >= 0 && node.TrafficMultiplier >= 0 &&
			node.UploadUsed >= 0 && node.DownloadUsed >= 0 && node.TrafficUsed >= 0 && node.ResetDay >= 0 && node.ResetDay <= 31
	case "policy_json":
		var policy *model.AccessPolicy
		return json.Unmarshal([]byte(s), &policy) == nil && policy != nil && (policy.Mode == "all" || policy.Mode == "filtered") && model.ValidExternalMode(policy.ExternalMode)
	case "san_domains", "tags":
		var tags []string
		return json.Unmarshal([]byte(s), &tags) == nil && tags != nil
	case "dns_config_json":
		// Certificates created without DNS credentials can use an empty string.
		var credentials map[string]string
		return s == "" || json.Unmarshal([]byte(s), &credentials) == nil && credentials != nil
	case "config_json", "extra_json":
		var obj map[string]json.RawMessage
		return json.Unmarshal([]byte(s), &obj) == nil && obj != nil
	}
	return true
}

// Called after checking the types of every column in the row.
func validateBackupRow(table string, row BackupRow) error {
	switch table {
	case "external_nodes":
		port, _ := backupInteger(row["port"])
		node := model.ExternalNode{Name: row["name"].(string), Host: row["host"].(string), Port: int(port),
			Protocol: row["protocol"].(string), ConfigJSON: row["config_json"].(string), RawURI: row["raw_uri"].(string)}
		if strings.TrimSpace(node.Name) == "" {
			return invalidField(table, "name")
		}
		if _, err := sub.ExternalNodeToEndpoint(node); err != nil {
			return fmt.Errorf("%w: %s", ErrInvalidBackup, err)
		}
	case "node_routes":
		var route model.NodeRoute
		checkedAt, _ := backupInteger(row["checked_at"])
		if json.Unmarshal([]byte(row["result_json"].(string)), &route) != nil || route.Points == nil || route.CheckedAt != checkedAt {
			return invalidField(table, "result_json")
		}
	case "sub_templates":
		if err := sub.ValidateTemplate(row["format"].(string), row["content"].(string)); err != nil {
			return invalidField(table, "template")
		}
	case "inbounds":
		a, ok := kernel.Default.Get(row["kernel_type"].(string))
		if !ok {
			return invalidField(table, "kernel_type")
		}
		port, _ := backupInteger(row["port"])
		enabled, _ := backupInteger(row["enabled"])
		in := model.Inbound{Protocol: row["protocol"].(string), ConfigJSON: row["config_json"].(string), Listen: row["listen"].(string), Port: int(port)}
		// Deleting a certificate disables the inbound and nulls its reference.
		// Permit that saved state while validating all protocol settings.
		if cert, ok := backupInteger(row["cert_id"]); ok || enabled == 0 {
			in.CertID = &cert
		}
		if err := a.NormalizeInbound(&in); err != nil {
			return fmt.Errorf("%w: %v", invalidField(table, "configuration"), err)
		}
		row["config_json"] = in.ConfigJSON
	case "relays":
		mode, exitType := row["mode"], row["exit_type"]
		if mode != "client_chain" && mode != "server_detour" && mode != "port_forward" || exitType != "external" && exitType != "inbound" {
			return invalidField(table, "mode or exit_type")
		}
		external := row["exit_external_id"] != nil
		inbound := row["exit_inbound_id"] != nil
		if !external && !inbound && mode == "server_detour" {
			// The referenced exit was deleted. This entry rejects traffic.
			return nil
		}
		if external == inbound || (exitType == "external") != external {
			return invalidField(table, "exit_type")
		}
	}
	return nil
}

func (b *Backup) Validate() error {
	if b == nil || (b.Format != BackupFormat && b.Format != legacyBackupFormat) || b.SchemaVersion < 5 || b.SchemaVersion > SchemaVersion || b.Data == nil || b.Data.Settings == nil {
		return ErrInvalidBackup
	}
	// Older backups omit both the optional subscription list and its count.
	if b.Counts != nil && b.Counts["external_subscriptions"] != len(b.Data.ExternalSubscriptions) {
		return invalidField("counts", "external_subscriptions")
	}
	if b.Counts != nil && b.Counts["node_ddns_secrets"] != len(b.Data.NodeDDNSSecrets) {
		return invalidField("counts", "node_ddns_secrets")
	}
	if b.Counts != nil && b.Counts["policy_groups"] != len(b.Data.PolicyGroups) {
		return invalidField("counts", "policy_groups")
	}
	if len(b.Data.PolicyGroups) > 0 {
		pgCols := strings.Split(policyGroupCols, ",")
		for _, row := range b.Data.PolicyGroups {
			if len(row) != len(pgCols) {
				return invalidField("policy_groups", "row")
			}
			for _, col := range pgCols {
				v, ok := row[col]
				if !ok || !validBackupValue(col, v) {
					return invalidField("policy_groups", col)
				}
			}
		}
	}
	for _, sec := range b.Data.NodeDDNSSecrets {
		var creds map[string]string
		if sec.NodeID <= 0 || sec.NodeID == math.MaxInt64 || json.Unmarshal([]byte(sec.DNSConfigJSON), &creds) != nil || creds == nil {
			return invalidField("node_ddns_secrets", "row")
		}
	}
	for _, m := range b.Data.TrafficStreams {
		if _, err := uuid.Parse(m.Stream); err != nil || m.Sequence <= 0 || m.Node <= 0 {
			return invalidField("traffic_streams", "watermark")
		}
	}
	for _, es := range b.Data.ExternalSubscriptions {
		if es.ID <= 0 || es.ID == math.MaxInt64 || strings.TrimSpace(es.Name) == "" || strings.TrimSpace(es.URL) == "" ||
			es.SyncIntervalMinutes < 0 || es.LastSyncedAt < 0 || es.NodeCount < 0 ||
			es.UploadBytes < 0 || es.DownloadBytes < 0 || es.TotalBytes < 0 || es.ExpireAt < 0 ||
			es.CreatedAt.IsZero() || es.UpdatedAt.IsZero() {
			return invalidField("external_subscriptions", "row")
		}
	}
	for table, seq := range b.Data.Sequences {
		if !slices.Contains(backupSequenceTables, table) || seq < 0 || seq == math.MaxInt64 {
			return invalidField("sequences", table)
		}
	}
	for key := range b.Data.Settings {
		if strings.TrimSpace(key) == "" {
			return invalidField("settings", "key")
		}
	}
	for _, table := range b.Data.tables() {
		// Version 5 backups predate route snapshots. Their absence restores
		// an empty table together with the rest of the configuration.
		if b.SchemaVersion == 5 && table.name == "node_routes" && *table.rows == nil {
			continue
		}
		if *table.rows == nil {
			return invalidField("data", table.name)
		}
		if b.Counts != nil {
			if n, ok := b.Counts[table.name]; !ok || n != len(*table.rows) {
				return invalidField("counts", table.name)
			}
		}
		cols := strings.Split(table.columns, ",")
		colSet := make(map[string]bool, len(cols))
		for _, col := range cols {
			colSet[col] = true
		}
		isOptionalCol := func(tbl, col string) bool {
			return (tbl == "external_nodes" && col == "subscription_id") ||
				(tbl == "users" && (col == "suspended_until" || col == "policy_group_id")) ||
				(tbl == "relays" && col == "extra_json")
		}
		for _, row := range *table.rows {
			id, _ := backupInteger(row[cols[0]])
			for key := range row {
				if !colSet[key] {
					return fmt.Errorf("%s row %d: %w", table.name, id, invalidField("data", table.name))
				}
			}
			for _, col := range cols {
				v, exists := row[col]
				if !exists {
					if isOptionalCol(table.name, col) {
						continue
					}
					return fmt.Errorf("%s row %d: %w", table.name, id, invalidField(table.name, col))
				}
				if !validBackupValue(col, v) {
					return fmt.Errorf("%s row %d: %w", table.name, id, invalidField(table.name, col))
				}
			}
			if err := validateBackupRow(table.name, row); err != nil {
				return fmt.Errorf("%s row %d: %w", table.name, id, err)
			}
		}
	}
	graph := detourGraph{}
	for _, row := range b.Data.Relays {
		if enabled, _ := backupInteger(row["enabled"]); enabled == 0 || row["mode"] != "server_detour" {
			continue
		}
		entry, _ := backupInteger(row["entry_inbound_id"])
		exit, _ := backupInteger(row["exit_inbound_id"])
		exits := make([]int64, 0, 1)
		if exit > 0 {
			exits = append(exits, exit)
		}
		if extraRaw, ok := row["extra_json"].(string); ok {
			exits = append(exits, parseRelayBackupInboundIDs(extraRaw)...)
		}
		if err := graph.add(entry, exits...); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidBackup, err)
		}
	}
	if err := graph.validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidBackup, err)
	}
	return nil
}
func (s *Store) RestoreBackup(ctx context.Context, b *Backup, connectedTokens ...string) error {
	if err := b.Validate(); err != nil {
		return err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := retainStopTokens(ctx, tx, b.Data.Nodes, connectedTokens); err != nil {
		return err
	}
	for _, name := range []string{"relays", "external_nodes", "external_subscriptions", "inbounds", "node_kernels", "node_latency_latest", "node_latency_history", "node_routes", "node_unlock_probes", "node_ddns_secrets", "traffic_hourly", "sub_pull_logs", "user_activity_logs", "user_access_logs", "nodes", "certificates", "users", "policy_groups", "sub_templates", "settings"} {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+name); err != nil {
			return err
		}
	}
	for k, v := range b.Data.Settings {
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?)", k, v); err != nil {
			return err
		}
	}
	for _, es := range b.Data.ExternalSubscriptions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO external_subscriptions
			(id,name,url,user_agent,tags,filter_info,force_insecure,enabled,sync_interval_minutes,
			 last_synced_at,node_count,last_error,upload_bytes,download_bytes,total_bytes,expire_at,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			es.ID, es.Name, es.URL, es.UserAgent, encodeTags(es.Tags), es.FilterInfo, es.ForceInsecure,
			es.Enabled, es.SyncIntervalMinutes, es.LastSyncedAt, es.NodeCount, es.LastError,
			es.UploadBytes, es.DownloadBytes, es.TotalBytes, es.ExpireAt, es.CreatedAt.UTC(), es.UpdatedAt.UTC()); err != nil {
			var se *sqlite.Error
			if errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_CONSTRAINT {
				return fmt.Errorf("%w: conflicting data in external_subscriptions", ErrInvalidBackup)
			}
			return err
		}
	}
	if len(b.Data.PolicyGroups) > 0 {
		pgRows := b.Data.PolicyGroups
		if err := restoreRows(ctx, tx, backupTable{"policy_groups", policyGroupCols, &pgRows}); err != nil {
			return err
		}
	}
	for _, table := range b.Data.tables() {
		if err := restoreRows(ctx, tx, table); err != nil {
			return err
		}
	}
	for _, sec := range b.Data.NodeDDNSSecrets {
		if _, err := tx.ExecContext(ctx, `INSERT INTO node_ddns_secrets(node_id,dns_config_json) VALUES(?,?)`, sec.NodeID, sec.DNSConfigJSON); err != nil {
			var se *sqlite.Error
			if errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_CONSTRAINT {
				return invalidField("node_ddns_secrets", "node_id")
			}
			return err
		}
	}
	if err := reconcileStopTokens(ctx, tx); err != nil {
		return err
	}
	for _, m := range b.Data.TrafficStreams {
		if _, err := tx.ExecContext(ctx, "INSERT INTO traffic_streams VALUES(?,?,?)", m.Node, m.Stream, m.Sequence); err != nil {
			var se *sqlite.Error
			if errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_CONSTRAINT {
				return invalidField("traffic_streams", "node or stream")
			}
			return err
		}
	}
	if err := migrateSharedPasswords(tx); err != nil {
		return err
	}
	if err := pruneUserPolicies(ctx, tx); err != nil {
		return err
	}
	// DELETE leaves the destination high-water mark intact. Explicit ID
	// inserts have already raised it to at least the largest restored row.
	for table, seq := range b.Data.Sequences {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sqlite_sequence(name,seq)
			SELECT ?,? WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name=?)`, table, seq, table); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE sqlite_sequence SET seq=? WHERE name=? AND seq<?", seq, table, seq); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.clearAdminCache()
	s.settingsGen.Add(1)
	return nil
}
func restoreRows(ctx context.Context, tx *sql.Tx, table backupTable) error {
	cols := strings.Split(table.columns, ",")
	marks := strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",")
	stmt, err := tx.PrepareContext(ctx, "INSERT INTO "+table.name+"("+table.columns+") VALUES("+marks+")")
	if err != nil {
		return err
	}
	defer stmt.Close()
	args := make([]any, len(cols))
	for _, row := range *table.rows {
		for i, col := range cols {
			v, exists := row[col]
			if !exists {
				switch col {
				case "suspended_until":
					v = int64(0)
				case "extra_json":
					v = "{}"
				}
			}
			args[i] = v
			if n, ok := args[i].(json.Number); ok {
				args[i], _ = n.Int64()
			}
		}
		if _, err := stmt.ExecContext(ctx, args...); err != nil {
			var sqlErr *sqlite.Error
			if errors.As(err, &sqlErr) && sqlErr.Code()&0xff == sqlite3.SQLITE_CONSTRAINT {
				return fmt.Errorf("%w: conflicting data or missing reference in %s", ErrInvalidBackup, table.name)
			}
			return err
		}
	}
	return nil
}
