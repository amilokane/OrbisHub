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
	BackupRevision     = 1
	BackupFormat       = "orbishub-backup"
	legacyBackupFormat = "nodahub-backup"
)

var ErrInvalidBackup = errors.New("invalid backup")

type Backup struct {
	FormatRevision int            `json:"format_revision"`
	Format         string         `json:"format"`
	SchemaVersion  int            `json:"schema_version"`
	AppVersion     string         `json:"app_version"`
	ExportedAt     time.Time      `json:"exported_at"`
	Counts         map[string]int `json:"counts"`
	Data           *BackupData    `json:"data"`
}

// Rows use SQLite column names and types. The decoder uses json.Number to
// retain all 64 bits of IDs and traffic counters in a JSON round trip.
type BackupRow map[string]any

type BackupData struct {
	TrafficLedger         []BackupRow                  `json:"traffic_ledger"`
	CycleTotals           []BackupRow                  `json:"traffic_cycle_totals"`
	TrafficPacks          []BackupRow                  `json:"traffic_packs"`
	ConfigRevisions       []BackupRow                  `json:"config_revisions"`
	HostTemplates         []BackupRow                  `json:"host_templates"`
	MaintenanceWindows    []BackupRow                  `json:"maintenance_windows"`
	AutoUpdatePolicy      []BackupRow                  `json:"auto_update_policy"`
	RiderBindings         []BackupRow                  `json:"rider_bindings"`
	MembershipKeys        []BackupRow                  `json:"membership_idempotency_keys"`
	CloneKeys             []BackupRow                  `json:"clone_idempotency_keys"`
	Sequences             map[string]int64             `json:"sequences"`
	TrafficStreams        []backupTrafficStream        `json:"traffic_streams"`
	ExternalSubscriptions []model.ExternalSubscription `json:"external_subscriptions"`
	NodeDDNSSecrets       []backupNodeDDNSSecret       `json:"node_ddns_secrets"`
	PolicyGroups          []BackupRow                  `json:"policy_groups"`
	GroupMemberships      []BackupRow                  `json:"group_memberships"`
	UserNodeQuotas        []BackupRow                  `json:"user_node_quotas"`
	EntitlementIntervals  []BackupRow                  `json:"entitlement_intervals"`
	Settings              map[string]string            `json:"settings"`
	Certificates          []BackupRow                  `json:"certificates"`
	Nodes                 []BackupRow                  `json:"nodes"`
	NodeRoutes            []BackupRow                  `json:"node_routes"`
	Inbounds              []BackupRow                  `json:"inbounds"`
	InboundPublishStates  []BackupRow                  `json:"inbound_publish_states"`
	Users                 []BackupRow                  `json:"users"`
	Templates             []BackupRow                  `json:"sub_templates"`
	ExternalSnapshots     []BackupRow                  `json:"external_snapshots"`
	ExternalNodes         []BackupRow                  `json:"external_nodes"`
	Relays                []BackupRow                  `json:"relays"`
}

type backupNodeDDNSSecret struct {
	NodeID        int64  `json:"node_id"`
	DNSConfigJSON string `json:"dns_config_json"`
}

const entitlementIntervalCols = `id,user_id,membership_id,group_id,node_quota_id,node_id,inbound_id,priority,effective_from,effective_to,reason,created_at`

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
	sequence      bool
}

// SQL identifiers always come from this allowlist, never from the upload.
func (d *BackupData) tables() []backupTable {
	return []backupTable{
		{"certificates", "id,name,domain,san_domains,provider,acme_challenge,acme_email,dns_config_json,cert_pem,key_pem,not_after,auto_renew,last_error,last_renewal_attempt_at,last_renewal_success_at,next_renewal_at,renewal_failures,last_sync_at,sync_status,sync_error,created_at,updated_at", &d.Certificates, true},
		{"nodes", nodeColumns, &d.Nodes, true},
		{"node_routes", "node_id,result_json,checked_at", &d.NodeRoutes, false},
		{"inbounds", inCols, &d.Inbounds, true},
		{"inbound_publish_states", "inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at", &d.InboundPublishStates, false},
		{"policy_groups", policyGroupCols, &d.PolicyGroups, true},
		{"users", userCols, &d.Users, true},
		{"sub_templates", templateCols, &d.Templates, true},
		{"external_snapshots", "id,subscription_id,created_at,snapshot_json", &d.ExternalSnapshots, false},
		{"external_nodes", externalNodeCols, &d.ExternalNodes, true},
		{"relays", relayCols, &d.Relays, true},
		{"group_memberships", membershipCols, &d.GroupMemberships, true},
		{"user_node_quotas", "id,user_id,node_id,enabled,traffic_limit,traffic_used,upload_used,download_used,reset_day,last_reset_at,expire_at,remark,created_at,updated_at", &d.UserNodeQuotas, true},
		{"entitlement_intervals", entitlementIntervalCols, &d.EntitlementIntervals, true},
		{"traffic_ledger", "id,node_id,stream,sequence,entry_index,bucket_kind,user_id,membership_id,group_id,inbound_id,collected_at_ns,multiplier,raw_upload,raw_download,billed_upload,billed_download,switch_reason,reconcile_status,created_at", &d.TrafficLedger, true},
		{"traffic_cycle_totals", "kind,account_id,day,upload,download", &d.CycleTotals, false},
		{"traffic_packs", "id,membership_id,user_id,group_id,total_bytes,used_bytes,source,capacity_origin,expire_at,note,created_at", &d.TrafficPacks, true},
		{"config_revisions", "id,object_type,object_id,revision,actor,source,summary,snapshot_json,affected_summary,created_at", &d.ConfigRevisions, true},
		{"host_templates", "id,name,description,source_node_id,schema_version,revision,profile_json,routing_json,inbounds_json,latency_targets_json,created_at,updated_at", &d.HostTemplates, true},
		{"maintenance_windows", "id,node_id,reason,starts_at,ends_at,pause_alerts,pause_probes,exclude_from_sub,status,affected_groups_json,affected_user_count,ended_at,created_by,created_at,updated_at", &d.MaintenanceWindows, true},
		{"auto_update_policy", "id,enabled,channel,target_version,window_start,window_end,timezone,target_tags,canary_count,concurrency,pause_on_failure,paused_reason,last_run_at,updated_at", &d.AutoUpdatePolicy, false},
		{"rider_bindings", "id,user_id,channel,external_id,external_handle,notify_expiry,notify_quota,notify_maintenance,notify_requests,created_at", &d.RiderBindings, true},
		{"membership_idempotency_keys", "key,fingerprint,membership_id,created_at", &d.MembershipKeys, false},
		{"clone_idempotency_keys", "key,source_node_id,target_node_id,fingerprint,result_json,created_at", &d.CloneKeys, false},
	}
}
func (d *BackupData) sequenceTables() []string {
	names := []string{"external_subscriptions"}
	for _, t := range d.tables() {
		if t.sequence {
			names = append(names, t.name)
		}
	}
	return names
}
func (d *BackupData) Counts() map[string]int {
	counts := map[string]int{"external_subscriptions": len(d.ExternalSubscriptions), "node_ddns_secrets": len(d.NodeDDNSSecrets), "traffic_streams": len(d.TrafficStreams), "settings": len(d.Settings), "sequences": len(d.Sequences)}
	for _, t := range d.tables() {
		counts[t.name] = len(*t.rows)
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
	data.TrafficStreams = []backupTrafficStream{}
	data.NodeDDNSSecrets = []backupNodeDDNSSecret{}
	data.ExternalSubscriptions = []model.ExternalSubscription{}
	data.Sequences = make(map[string]int64)
	for _, table := range data.sequenceTables() {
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
		if !retiredSetting(key) {
			data.Settings[key] = value
		}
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
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &Backup{FormatRevision: BackupRevision, Format: BackupFormat, SchemaVersion: SchemaVersion, AppVersion: version.Version, ExportedAt: time.Now().UTC(), Counts: data.Counts(), Data: &data}, nil
}
func exportRows(ctx context.Context, tx *sql.Tx, table backupTable) error {
	// Each allowlisted projection begins with the table's primary key.
	query := "SELECT " + table.columns + " FROM " + table.name
	switch table.name {
	case "membership_idempotency_keys":
		query += " WHERE membership_id IN (SELECT id FROM group_memberships)"
	case "clone_idempotency_keys":
		query += " WHERE source_node_id IN (SELECT id FROM nodes) AND target_node_id IN (SELECT id FROM nodes)"
	case "traffic_cycle_totals":
		query = cycleTotalsQuery
	}
	rows, err := tx.QueryContext(ctx, query+" ORDER BY 1")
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
func legacyOptionalTable(name string, schema int) bool {
	switch name {
	case "certificates", "nodes", "users", "inbounds", "sub_templates", "external_nodes", "relays":
		return false
	case "node_routes":
		return schema == 5
	}
	return true
}
func validBackupValue(table, col string, value any) bool {
	if value == nil {
		switch col {
		case "cert_id", "exit_inbound_id", "exit_external_id", "subscription_id", "last_seen_at", "last_reset_at", "policy_group_id", "membership_id", "group_id", "node_quota_id":
			return true
		default:
			return false
		}
	}
	n, integer := backupInteger(value)
	if col == "created_at" && table == "membership_idempotency_keys" {
		return integer && n >= 0
	}
	if col == "updated_at" && table == "inbound_publish_states" {
		return integer && n >= 0
	}
	if col == "revision" && table == "host_templates" {
		_, ok := value.(string)
		return ok
	}
	if col == "inbound_id" || col == "node_id" && table == "entitlement_intervals" {
		return integer && n >= 0
	}
	switch col {
	case "multiplier":
		var f float64
		switch v := value.(type) {
		case float64:
			f = v
		case json.Number:
			var err error
			f, err = v.Float64()
			if err != nil {
				return false
			}
		default:
			return false
		}
		return f > 0 && !math.IsInf(f, 0)
	case "owner_id", "sequence", "entry_index", "collected_at_ns", "raw_upload", "raw_download", "billed_upload", "billed_download", "source_node_id", "target_node_id", "object_id", "starts_at", "ends_at", "ended_at", "affected_user_count", "canary_count", "concurrency", "last_run_at", "total_bytes", "used_bytes", "account_id", "day", "upload", "download", "deployment_id", "schema_version", "renewal_failures":
		return integer && n >= 0
	case "notify_expiry", "notify_quota", "notify_maintenance", "notify_requests", "pause_alerts", "pause_probes", "exclude_from_sub", "pause_on_failure", "isolated":
		return integer && (n == 0 || n == 1)
	case "id", "node_id", "cert_id", "entry_inbound_id", "exit_inbound_id", "exit_external_id", "subscription_id", "policy_group_id", "user_id", "group_id", "membership_id", "inbound_id":
		return integer && n > 0 && n < math.MaxInt64
	case "port", "share_port":
		return integer && n >= 0 && n <= 65535 && (n > 0 || col == "share_port")
	case "favorite", "hidden", "auto_renew", "enabled", "is_default", "personal_access_disabled", "archived", "occupies_seat", "hold_seat", "quota_unlimited", "policy_customized", "quota_customized":
		return integer && (n == 0 || n == 1)
	case "traffic_limit", "traffic_used", "upload_used", "download_used", "not_after", "expire_at", "reset_day", "checked_at", "suspended_until", "max_members", "grace_days", "revision", "priority", "started_at", "grace_until", "left_at", "effective_from", "effective_to", "last_renewal_attempt_at", "last_renewal_success_at", "next_renewal_at", "last_sync_at":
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
	case "scope":
		return model.ValidExternalScope(s)
	case "uuid":
		_, err := uuid.Parse(s)
		return err == nil
	case "token", "username", "sub_token", "password", "domain", "protocol", "kernel_type", "host", "mode", "exit_type", "source", "status", "traffic_mode", "quota_source", "quota_mode", "publish_status", "sync_status":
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
	case "rules_json":
		_, err := sub.ParseVisualRules(s)
		return err == nil
	case "result_json", "snapshot_json", "inbounds_json", "affected_groups_json":
		return json.Valid([]byte(s))
	case "routing_json", "latency_targets_json", "profile_json":
		return s == "" || json.Valid([]byte(s))
	case "san_domains", "tags", "target_tags":
		var tags []string
		return json.Unmarshal([]byte(s), &tags) == nil && tags != nil
	case "dns_config_json":
		// Certificates created without DNS credentials can use an empty string.
		var credentials map[string]string
		return s == "" || json.Unmarshal([]byte(s), &credentials) == nil && credentials != nil
	case "config_json", "extra_json", "price_snapshot_json":
		var obj map[string]json.RawMessage
		return json.Unmarshal([]byte(s), &obj) == nil && obj != nil
	}
	return true
}

// Called after checking the types of every column in the row.
func validateBackupRow(table string, row BackupRow) error {
	switch table {
	case "external_snapshots":
		if row["subscription_id"] == nil {
			return invalidField(table, "subscription_id")
		}
		_, err := decodeExternalSnapshot(row["snapshot_json"].(string))
		return err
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
	case "traffic_packs":
		total, _ := backupInteger(row["total_bytes"])
		used, _ := backupInteger(row["used_bytes"])
		if used > total {
			return invalidField(table, "used_bytes")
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
	if b.FormatRevision < 0 || b.FormatRevision > BackupRevision || b.SchemaVersion >= 18 && b.FormatRevision == 0 {
		return invalidField("backup", "format_revision")
	}
	strict := b.FormatRevision > 0
	if strict && (b.Data.Sequences == nil || b.Data.NodeDDNSSecrets == nil || b.Data.ExternalSubscriptions == nil || b.Data.TrafficStreams == nil) {
		return invalidField("data", "collections")
	}
	for name, n := range b.Data.Counts() {
		if b.SchemaVersion < 24 && name == "user_node_quotas" && b.Data.UserNodeQuotas == nil {
			continue
		}
		if b.SchemaVersion < 19 && name == "external_snapshots" && b.Data.ExternalSnapshots == nil {
			continue
		}
		if b.SchemaVersion < 21 && name == "inbound_publish_states" && b.Data.InboundPublishStates == nil {
			continue
		}
		if !strict && (name == "sequences" || name == "settings" || name == "traffic_streams" || name == "node_routes" && b.SchemaVersion == 5 && b.Data.NodeRoutes == nil) {
			continue
		}
		count, ok := b.Counts[name]
		if strict && !ok || ok && n != count {
			return invalidField("counts", name)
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
		if !model.ValidExternalScope(es.Scope) || es.OwnerID < 0 || es.ID <= 0 || es.ID == math.MaxInt64 || strings.TrimSpace(es.Name) == "" || strings.TrimSpace(es.URL) == "" ||
			es.SyncIntervalMinutes < 0 || es.LastSyncedAt < 0 || es.NodeCount < 0 || es.Failures < 0 ||
			es.UploadBytes < 0 || es.DownloadBytes < 0 || es.TotalBytes < 0 || es.ExpireAt < 0 ||
			es.CreatedAt.IsZero() || es.UpdatedAt.IsZero() {
			return invalidField("external_subscriptions", "row")
		}
	}
	for table, seq := range b.Data.Sequences {
		if !slices.Contains(b.Data.sequenceTables(), table) || seq < 0 || seq == math.MaxInt64 {
			return invalidField("sequences", table)
		}
	}
	for key := range b.Data.Settings {
		if strings.TrimSpace(key) == "" {
			return invalidField("settings", "key")
		}
	}
	for _, table := range b.Data.tables() {
		if *table.rows == nil {
			if b.SchemaVersion < 19 && table.name == "external_snapshots" ||
				b.SchemaVersion < 24 && table.name == "user_node_quotas" ||
				b.SchemaVersion < 21 && table.name == "inbound_publish_states" ||
				!strict && legacyOptionalTable(table.name, b.SchemaVersion) {
				continue
			}
			return invalidField("data", table.name)
		}
		cols := strings.Split(table.columns, ",")
		colSet := make(map[string]bool, len(cols))
		for _, col := range cols {
			colSet[col] = true
		}
		isOptionalCol := func(tbl, col string) bool {
			if b.SchemaVersion < 25 && tbl == "entitlement_intervals" && col == "node_quota_id" {
				return true
			}
			if b.SchemaVersion < 23 && tbl == "certificates" && slices.Contains([]string{"last_renewal_attempt_at", "last_renewal_success_at", "next_renewal_at", "renewal_failures", "last_sync_at", "sync_status", "sync_error"}, col) {
				return true
			}
			if b.SchemaVersion < 19 && tbl == "external_nodes" && slices.Contains([]string{"scope", "owner_id", "alias", "favorite", "hidden"}, col) {
				return true
			}
			if b.SchemaVersion < 21 && tbl == "host_templates" && slices.Contains([]string{"schema_version", "revision", "profile_json"}, col) {
				return true
			}
			if strict {
				return false
			}
			if tbl == "policy_groups" {
				return slices.Contains([]string{"color", "max_members", "grace_days", "quota_mode", "archived", "revision"}, col)
			}
			return tbl == "sub_templates" && (col == "revision" || col == "rules_json") || (tbl == "external_nodes" && col == "subscription_id") ||
				(tbl == "users" && (col == "suspended_until" || col == "policy_group_id" || col == "personal_access_disabled")) ||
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
				if !validBackupValue(table.name, col, v) {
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
	if err := s.snapshot(ctx, "restore"); err != nil {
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
	if err := clearForRestore(ctx, tx, b.Data); err != nil {
		return err
	}
	for k, v := range b.Data.Settings {
		if retiredSetting(k) {
			continue
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?)", k, v); err != nil {
			return err
		}
	}
	for _, es := range b.Data.ExternalSubscriptions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO external_subscriptions
			(id,name,url,user_agent,tags,filter_info,force_insecure,enabled,sync_interval_minutes,
			 last_synced_at,node_count,last_error,upload_bytes,download_bytes,total_bytes,expire_at,created_at,updated_at,scope,owner_id,failures)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			es.ID, es.Name, es.URL, es.UserAgent, encodeTags(es.Tags), es.FilterInfo, es.ForceInsecure,
			es.Enabled, es.SyncIntervalMinutes, es.LastSyncedAt, es.NodeCount, es.LastError,
			es.UploadBytes, es.DownloadBytes, es.TotalBytes, es.ExpireAt, es.CreatedAt.UTC(), es.UpdatedAt.UTC(), es.Scope, es.OwnerID, es.Failures); err != nil {
			var se *sqlite.Error
			if errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_CONSTRAINT {
				return fmt.Errorf("%w: conflicting data in external_subscriptions", ErrInvalidBackup)
			}
			return err
		}
	}
	for _, table := range b.Data.tables() {
		if err := restoreRows(ctx, tx, table); err != nil {
			return err
		}
	}
	if b.FormatRevision == 0 && len(b.Data.GroupMemberships) == 0 {
		if err := backfillLegacyMemberships(ctx, tx); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE external_subscriptions SET scope='paused',owner_id=0 WHERE owner_id>0 AND owner_id NOT IN (SELECT id FROM users);
UPDATE external_nodes SET (scope,owner_id)=(SELECT scope,owner_id FROM external_subscriptions WHERE id=subscription_id) WHERE subscription_id IS NOT NULL;
UPDATE external_nodes SET scope='paused',owner_id=0 WHERE owner_id>0 AND owner_id NOT IN (SELECT id FROM users)`); err != nil {
		return err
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
	if _, err := tx.ExecContext(ctx, `UPDATE nodes SET active_enrollment_id=0;
		UPDATE inbound_publish_states
		SET publish_status='unverified', deployment_id=0, expected_hash='', confirmed_hash='', last_error='runtime confirmation required after restore'
		WHERE isolated=0;
		INSERT OR IGNORE INTO inbound_publish_states
			(inbound_id,node_id,kernel_type,publish_status,isolated,deployment_id,expected_hash,confirmed_hash,cert_fingerprint,last_error,updated_at)
			SELECT id,node_id,kernel_type,'unverified',0,0,'','','','runtime confirmation required after restore',unixepoch()
			FROM inbounds;`); err != nil {
		return err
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
	if err := normalizeFixedQuotas(tx); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE maintenance_windows SET status=CASE WHEN ends_at>0 AND ends_at<=unixepoch() THEN 'ended' WHEN starts_at>unixepoch() THEN 'scheduled' ELSE 'active' END WHERE status IN ('scheduled','active')"); err != nil {
		return err
	}
	if err := migrateSharedPasswords(tx); err != nil {
		return err
	}
	if err := pruneUserPolicies(ctx, tx); err != nil {
		return err
	}
	if err := rebuildEntitlements(ctx, tx); err != nil {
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
	if table.rows == nil || *table.rows == nil {
		return nil
	}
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
				case "favorite", "hidden", "owner_id", "suspended_until", "personal_access_disabled", "max_members", "grace_days", "archived", "last_renewal_attempt_at", "last_renewal_success_at", "next_renewal_at", "renewal_failures", "last_sync_at", "node_quota_id":
					v = int64(0)
				case "sync_status":
					v = "unknown"
				case "revision":
					if table.name == "host_templates" {
						v = ""
					} else {
						v = int64(1)
					}
				case "schema_version":
					v = int64(1)
				case "profile_json":
					v = "{}"
				case "alias", "scope", "color", "rules_json", "sync_error":
					v = ""
				case "quota_mode":
					v = model.TrafficModeFixed
				case "extra_json":
					v = "{}"
				}
			}
			args[i] = v
			if n, ok := args[i].(json.Number); ok {
				if col == "multiplier" {
					args[i], _ = n.Float64()
				} else {
					args[i], _ = n.Int64()
				}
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
