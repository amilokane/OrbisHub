package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/sub"
)

const externalSubCols = `id,name,url,user_agent,tags,filter_info,force_insecure,enabled,sync_interval_minutes,last_synced_at,node_count,last_error,upload_bytes,download_bytes,total_bytes,expire_at,created_at,updated_at,scope,owner_id,failures`

func migrateExternalSubscriptions(tx *sql.Tx) error {
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS external_subscriptions(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		url TEXT NOT NULL,
		user_agent TEXT NOT NULL DEFAULT '',
		tags TEXT NOT NULL DEFAULT '[]',
		filter_info INTEGER NOT NULL DEFAULT 1,
		force_insecure INTEGER NOT NULL DEFAULT 0,
		enabled INTEGER NOT NULL DEFAULT 1,
		sync_interval_minutes INTEGER NOT NULL DEFAULT 360,
		last_synced_at INTEGER NOT NULL DEFAULT 0,
		node_count INTEGER NOT NULL DEFAULT 0,
		last_error TEXT NOT NULL DEFAULT '',
		upload_bytes INTEGER NOT NULL DEFAULT 0,
		download_bytes INTEGER NOT NULL DEFAULT 0,
		total_bytes INTEGER NOT NULL DEFAULT 0,
		expire_at INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	)`); err != nil {
		return err
	}
	var hasCol int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('external_nodes') WHERE name='subscription_id'`).Scan(&hasCol); err != nil {
		return err
	}
	if hasCol == 0 {
		if _, err := tx.Exec(`ALTER TABLE external_nodes ADD COLUMN subscription_id INTEGER REFERENCES external_subscriptions(id) ON DELETE CASCADE`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS idx_external_nodes_subscription ON external_nodes(subscription_id)`); err != nil {
		return err
	}
	return nil
}

func scanExternalSubscription(row interface{ Scan(...any) error }) (model.ExternalSubscription, error) {
	var sub model.ExternalSubscription
	var tags string
	err := row.Scan(
		&sub.ID, &sub.Name, &sub.URL, &sub.UserAgent, &tags,
		&sub.FilterInfo, &sub.ForceInsecure, &sub.Enabled, &sub.SyncIntervalMinutes,
		&sub.LastSyncedAt, &sub.NodeCount, &sub.LastError,
		&sub.UploadBytes, &sub.DownloadBytes, &sub.TotalBytes, &sub.ExpireAt,
		&sub.CreatedAt, &sub.UpdatedAt, &sub.Scope, &sub.OwnerID, &sub.Failures,
	)
	if err == nil {
		err = json.Unmarshal([]byte(tags), &sub.Tags)
		if sub.Tags == nil {
			sub.Tags = []string{}
		}
		sub.CreatedAt = sub.CreatedAt.UTC()
		sub.UpdatedAt = sub.UpdatedAt.UTC()
		sub.ReviewPending = sub.LastError == ErrReviewSubscription.Error()
	}
	return sub, err
}

func queryExternalSubscriptions(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]model.ExternalSubscription, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+externalSubCols+` FROM external_subscriptions ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ExternalSubscription{}
	for rows.Next() {
		sub, err := scanExternalSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *Store) ListExternalSubscriptions() ([]model.ExternalSubscription, error) {
	return queryExternalSubscriptions(context.Background(), s.Reader())
}

func (s *Store) GetExternalSubscription(id int64) (model.ExternalSubscription, error) {
	return scanExternalSubscription(s.Reader().QueryRow(`SELECT `+externalSubCols+` FROM external_subscriptions WHERE id=?`, id))
}

func (s *Store) CreateExternalSubscription(sub model.ExternalSubscription) (model.ExternalSubscription, error) {
	return insertExternalSubscription(s.DB, sub)
}
func insertExternalSubscription(q interface{ QueryRow(string, ...any) *sql.Row }, sub model.ExternalSubscription) (model.ExternalSubscription, error) {
	now := time.Now().UTC()
	return scanExternalSubscription(q.QueryRow(`INSERT INTO external_subscriptions
		(name,url,user_agent,tags,filter_info,force_insecure,enabled,sync_interval_minutes,
		 last_synced_at,node_count,last_error,upload_bytes,download_bytes,total_bytes,expire_at,created_at,updated_at,scope,owner_id)
		VALUES(?,?,?,?,?,?,?,?,0,0,'',0,0,0,0,?,?,?,?) RETURNING `+externalSubCols,
		sub.Name, sub.URL, sub.UserAgent, encodeTags(sub.Tags),
		sub.FilterInfo, sub.ForceInsecure, sub.Enabled, sub.SyncIntervalMinutes, now, now, sub.Scope, sub.OwnerID))
}

func (s *Store) UpdateExternalSubscription(sub model.ExternalSubscription) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = affected(tx.Exec(`UPDATE external_subscriptions
		SET name=?,url=?,user_agent=?,tags=?,filter_info=?,force_insecure=?,enabled=?,sync_interval_minutes=?,updated_at=?,scope=?,owner_id=?
		WHERE id=?`,
		sub.Name, sub.URL, sub.UserAgent, encodeTags(sub.Tags),
		sub.FilterInfo, sub.ForceInsecure, sub.Enabled, sub.SyncIntervalMinutes, time.Now().UTC(), sub.Scope, sub.OwnerID, sub.ID)); err != nil {
		return err
	}
	transferred, err := policyTargetIDs(context.Background(), tx, `UPDATE external_nodes SET scope=?,owner_id=?,updated_at=?
		WHERE subscription_id=? AND (scope<>? OR owner_id<>?) RETURNING id`,
		sub.Scope, sub.OwnerID, time.Now().UTC(), sub.ID, sub.Scope, sub.OwnerID)
	if err != nil {
		return err
	}
	if len(transferred) > 0 {
		if err := prunePolicies(context.Background(), tx, transferred); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteExternalSubscription(id int64) error {
	return s.deleteAndPruneUserPolicies(`DELETE FROM external_subscriptions WHERE id=?`, id)
}

var ErrPartialSubscription = errors.New("incomplete subscription would remove existing nodes")

type SubscriptionSyncMeta struct {
	Expected      *SubscriptionChanges
	PreviewOnly   bool
	Guard         bool
	Rollback      bool
	Changes       *SubscriptionChanges
	ParseWarning  string
	SyncedAt      int64
	HasUserinfo   bool
	UploadBytes   int64
	DownloadBytes int64
	TotalBytes    int64
	ExpireAt      int64
}

type subscriptionEndpoint struct {
	protocol, host string
	port           int
	name, config   string
}

// Feed formats have no persistent node ID. Preserve exact matches first,
// including repeated entries. A rename or credential rotation can be matched
// when the remaining name or configuration identifies just one endpoint.
func matchSubscriptionNodes(old, fresh []model.ExternalNode) (ids []int64, removed []int64) {
	ids = make([]int64, len(fresh))
	used := make([]bool, len(old))
	match := func(name, config, exact bool) {
		key := func(n model.ExternalNode) subscriptionEndpoint {
			k := subscriptionEndpoint{protocol: n.Protocol, host: strings.ToLower(n.Host), port: n.Port}
			if name {
				k.name = n.Name
			}
			if config {
				k.config = n.ConfigJSON
			}
			return k
		}
		existing := make(map[subscriptionEndpoint][]int)
		for i, n := range old {
			if !used[i] {
				k := key(n)
				existing[k] = append(existing[k], i)
			}
		}
		pending := make(map[subscriptionEndpoint][]int)
		for i, n := range fresh {
			if ids[i] == 0 {
				k := key(n)
				pending[k] = append(pending[k], i)
			}
		}
		for k, next := range pending {
			prev := existing[k]
			if !exact && (len(prev) != 1 || len(next) != 1) {
				continue
			}
			for i := range min(len(prev), len(next)) {
				ids[next[i]] = old[prev[i]].ID
				used[prev[i]] = true
			}
		}
	}
	match(true, true, true)
	match(true, false, false)
	match(false, true, false)
	for i, n := range old {
		if !used[i] {
			removed = append(removed, n.ID)
		}
	}
	return ids, removed
}

// ReplaceSubscriptionNodes reconciles a complete feed in one transaction.
// Retained IDs keep both client chains and server detours bound to their exit.
func (s *Store) ReplaceSubscriptionNodes(subID int64, nodes []model.ExternalNode, meta SubscriptionSyncMeta) (model.ExternalSubscription, []model.ExternalNode, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	defer tx.Rollback()
	return replaceSubscriptionNodes(tx, subID, nodes, meta)
}

// ImportSubscription commits the source and its previewed snapshot together.
func (s *Store) ImportSubscription(source model.ExternalSubscription, nodes []model.ExternalNode, meta SubscriptionSyncMeta) (model.ExternalSubscription, []model.ExternalNode, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	defer tx.Rollback()
	created, err := insertExternalSubscription(tx, source)
	if err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	return replaceSubscriptionNodes(tx, created.ID, nodes, meta)
}

func replaceSubscriptionNodes(tx *sql.Tx, subID int64, nodes []model.ExternalNode, meta SubscriptionSyncMeta) (model.ExternalSubscription, []model.ExternalNode, error) {
	var scope string
	var owner int64
	if err := tx.QueryRow(`SELECT scope,owner_id FROM external_subscriptions WHERE id=?`, subID).Scan(&scope, &owner); err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	rows, err := tx.Query(`SELECT `+externalNodeCols+` FROM external_nodes WHERE subscription_id=? ORDER BY sort_order,id`, subID)
	if err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	old, err := readExternalNodes(rows)
	if err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	ids, removed := matchSubscriptionNodes(old, nodes)
	// Only a complete snapshot is allowed to cascade deletes into relays.
	if meta.ParseWarning != "" && len(removed) > 0 {
		return model.ExternalSubscription{}, nil, ErrPartialSubscription
	}
	if meta.Rollback {
		missing := map[int64]bool{}
		for _, n := range old {
			missing[n.ID] = true
		}
		for i, n := range nodes {
			ids[i] = n.ID
			delete(missing, n.ID)
		}
		removed = nil
		for _, n := range old {
			if missing[n.ID] {
				removed = append(removed, n.ID)
			}
		}
	}
	changes, err := subscriptionChanges(tx, old, nodes, ids, removed)
	if err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	if meta.Expected != nil && !changes.sameAs(*meta.Expected) {
		return model.ExternalSubscription{}, nil, ErrReviewSubscription
	}
	if meta.Changes != nil {
		*meta.Changes = changes
	}
	if meta.PreviewOnly {
		return model.ExternalSubscription{}, nil, nil
	}
	if meta.Guard && len(removed) > 0 && (len(removed)*2 >= len(old) || len(changes.Relays) > 0) {
		return model.ExternalSubscription{}, nil, ErrReviewSubscription
	}
	if changes.Blocked {
		return model.ExternalSubscription{}, nil, ErrDedicatedExit
	}
	if len(old) > 0 && (changes.Added+changes.Modified+len(removed) > 0) {
		if err := saveExternalSnapshot(tx, subID, old); err != nil {
			return model.ExternalSubscription{}, nil, err
		}
	}
	const chunkSize = 400
	for start := 0; start < len(removed); start += chunkSize {
		end := min(start+chunkSize, len(removed))
		chunk := removed[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		if _, err := tx.Exec("DELETE FROM external_nodes WHERE id IN ("+marks+")", args...); err != nil {
			return model.ExternalSubscription{}, nil, err
		}
	}
	stmt, err := tx.Prepare(`INSERT INTO external_nodes
		(id,name,protocol,host,port,config_json,raw_uri,tags,enabled,sort_order,remark,created_at,updated_at,subscription_id,scope,owner_id,alias,favorite,hidden)
		VALUES(NULLIF(?,0),?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
		 name=excluded.name,protocol=excluded.protocol,host=excluded.host,port=excluded.port,
		 config_json=excluded.config_json,raw_uri=excluded.raw_uri,tags=excluded.tags,
		 sort_order=excluded.sort_order,updated_at=excluded.updated_at WHERE external_nodes.subscription_id=excluded.subscription_id
		RETURNING ` + externalNodeCols)
	if err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	defer stmt.Close()
	now := time.Now().UTC()
	syncedAt := meta.SyncedAt
	if syncedAt == 0 {
		syncedAt = now.Unix()
	}
	inserted := make([]model.ExternalNode, 0, len(nodes))
	for i, n := range nodes {
		sortOrder := n.SortOrder
		if sortOrder == 0 {
			sortOrder = i
		}
		row, err := scanExternalNode(stmt.QueryRow(ids[i], n.Name, n.Protocol, n.Host, n.Port, n.ConfigJSON,
			n.RawURI, encodeTags(n.Tags), n.Enabled, sortOrder, n.Remark, now, now, subID, scope, owner, n.Alias, n.Favorite, n.Hidden))
		if err != nil {
			return model.ExternalSubscription{}, nil, err
		}
		inserted = append(inserted, row)
	}
	if len(removed) > 0 {
		if err := pruneUserPolicies(context.Background(), tx); err != nil {
			return model.ExternalSubscription{}, nil, err
		}
	}
	if meta.Rollback {
		if _, err := tx.Exec("UPDATE external_subscriptions SET enabled=0 WHERE id=?", subID); err != nil {
			return model.ExternalSubscription{}, nil, err
		}
	}
	var updated model.ExternalSubscription
	if meta.HasUserinfo {
		updated, err = scanExternalSubscription(tx.QueryRow(`UPDATE external_subscriptions
			SET failures=0,last_synced_at=?,node_count=?,last_error=?,upload_bytes=?,download_bytes=?,total_bytes=?,expire_at=?,updated_at=?
			WHERE id=? RETURNING `+externalSubCols,
			syncedAt, len(inserted), meta.ParseWarning, meta.UploadBytes, meta.DownloadBytes, meta.TotalBytes, meta.ExpireAt, now, subID))
	} else {
		updated, err = scanExternalSubscription(tx.QueryRow(`UPDATE external_subscriptions
			SET failures=0,last_synced_at=?,node_count=?,last_error=?,updated_at=?
			WHERE id=? RETURNING `+externalSubCols,
			syncedAt, len(inserted), meta.ParseWarning, now, subID))
	}
	if err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	return updated, inserted, nil
}

func (s *Store) RecordSubscriptionSyncError(subID int64, errMsg string) error {
	return affected(s.DB.Exec(`UPDATE external_subscriptions SET failures=failures+1,last_error=?,updated_at=? WHERE id=?`,
		errMsg, time.Now().UTC(), subID))
}

var ErrReviewSubscription = errors.New("large removal or relay dependency; review before applying")
var ErrDedicatedExit = errors.New("detach active airport relays before removing their exits")

type SubscriptionChanges struct {
	Blocked   bool     `json:"blocked,omitempty"`
	Added     int      `json:"added"`
	Modified  int      `json:"modified"`
	Unchanged int      `json:"unchanged"`
	Removed   []string `json:"removed"`
	Relays    []string `json:"relays"`
}

func (c SubscriptionChanges) sameAs(other SubscriptionChanges) bool {
	return c.Blocked == other.Blocked && c.Added == other.Added && c.Modified == other.Modified && c.Unchanged == other.Unchanged && slices.Equal(c.Removed, other.Removed) && slices.Equal(c.Relays, other.Relays)
}

func subscriptionChanges(tx *sql.Tx, old, nodes []model.ExternalNode, ids, removed []int64) (SubscriptionChanges, error) {
	changes := SubscriptionChanges{Removed: []string{}, Relays: []string{}}
	prev := make(map[int64]model.ExternalNode, len(old))
	for _, n := range old {
		prev[n.ID] = n
	}
	for i, n := range nodes {
		a, exists := prev[ids[i]]
		switch {
		case !exists:
			changes.Added++
		case a.Name != n.Name || a.Protocol != n.Protocol || a.Host != n.Host || a.Port != n.Port || a.ConfigJSON != n.ConfigJSON || !slices.Equal(a.Tags, n.Tags) || a.SortOrder != i:
			changes.Modified++
		default:
			changes.Unchanged++
		}
	}
	if len(removed) == 0 {
		return changes, nil
	}
	gone := map[int64]bool{}
	for _, id := range removed {
		gone[id] = true
		changes.Removed = append(changes.Removed, prev[id].Name)
	}
	rows, err := tx.Query("SELECT " + relayCols + " FROM relays ORDER BY id")
	if err != nil {
		return changes, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRelay(rows)
		if err != nil {
			return changes, err
		}
		for _, id := range relayExternalExitIDs(r) {
			if gone[id] {
				if r.Enabled && r.Mode == "server_detour" && prev[id].Scope != "" {
					changes.Blocked = true
				}
				changes.Relays = append(changes.Relays, r.Name)
				break
			}
		}
	}
	return changes, rows.Err()
}

type ExternalVersion struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Count     int       `json:"count"`
}

func saveExternalSnapshot(tx *sql.Tx, source int64, nodes []model.ExternalNode) error {
	// Scope and local preferences are read from the live source on rollback.
	for i := range nodes {
		n := &nodes[i]
		n.OwnerID, n.Scope = 0, ""
		n.SubscriptionID = nil
		n.CreatedAt, n.UpdatedAt = time.Time{}, time.Time{}
	}
	raw, err := json.Marshal(nodes)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO external_snapshots(subscription_id,created_at,snapshot_json) VALUES(?,?,?)", source, time.Now().UTC(), string(raw)); err != nil {
		return err
	}
	_, err = tx.Exec("DELETE FROM external_snapshots WHERE subscription_id=? AND id NOT IN (SELECT id FROM external_snapshots WHERE subscription_id=? ORDER BY id DESC LIMIT 5)", source, source)
	return err
}
func (s *Store) ExternalVersions(source int64) ([]ExternalVersion, error) {
	rows, err := s.Reader().Query("SELECT id,created_at,json_array_length(snapshot_json) FROM external_snapshots WHERE subscription_id=? ORDER BY id DESC", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ExternalVersion{}
	for rows.Next() {
		var v ExternalVersion
		if err := rows.Scan(&v.ID, &v.CreatedAt, &v.Count); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func decodeExternalSnapshot(raw string) ([]model.ExternalNode, error) {
	var nodes []model.ExternalNode
	if json.Unmarshal([]byte(raw), &nodes) != nil || len(nodes) == 0 {
		return nil, ErrInvalidBackup
	}
	seen := map[int64]bool{}
	for _, n := range nodes {
		if seen[n.ID] || n.ID <= 0 || strings.TrimSpace(n.Name) == "" {
			return nil, ErrInvalidBackup
		}
		seen[n.ID] = true
		if _, err := sub.ExternalNodeToEndpoint(n); err != nil {
			return nil, ErrInvalidBackup
		}
	}
	return nodes, nil
}
func (s *Store) ExternalSnapshot(source, version int64) ([]model.ExternalNode, error) {
	var raw string
	if err := s.Reader().QueryRow("SELECT snapshot_json FROM external_snapshots WHERE id=? AND subscription_id=?", version, source).Scan(&raw); err != nil {
		return nil, err
	}
	return decodeExternalSnapshot(raw)
}
