package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const externalSubCols = `id,name,url,user_agent,tags,filter_info,force_insecure,enabled,sync_interval_minutes,last_synced_at,node_count,last_error,upload_bytes,download_bytes,total_bytes,expire_at,created_at,updated_at`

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
		&sub.CreatedAt, &sub.UpdatedAt,
	)
	if err == nil {
		err = json.Unmarshal([]byte(tags), &sub.Tags)
		if sub.Tags == nil {
			sub.Tags = []string{}
		}
		sub.CreatedAt = sub.CreatedAt.UTC()
		sub.UpdatedAt = sub.UpdatedAt.UTC()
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
	now := time.Now().UTC()
	return scanExternalSubscription(s.DB.QueryRow(`INSERT INTO external_subscriptions
		(name,url,user_agent,tags,filter_info,force_insecure,enabled,sync_interval_minutes,
		 last_synced_at,node_count,last_error,upload_bytes,download_bytes,total_bytes,expire_at,created_at,updated_at)
		VALUES(?,?,?,?,?,?,?,?,0,0,'',0,0,0,0,?,?) RETURNING `+externalSubCols,
		sub.Name, sub.URL, sub.UserAgent, encodeTags(sub.Tags),
		sub.FilterInfo, sub.ForceInsecure, sub.Enabled, sub.SyncIntervalMinutes, now, now))
}

func (s *Store) UpdateExternalSubscription(sub model.ExternalSubscription) error {
	return affected(s.DB.Exec(`UPDATE external_subscriptions
		SET name=?,url=?,user_agent=?,tags=?,filter_info=?,force_insecure=?,enabled=?,sync_interval_minutes=?,updated_at=?
		WHERE id=?`,
		sub.Name, sub.URL, sub.UserAgent, encodeTags(sub.Tags),
		sub.FilterInfo, sub.ForceInsecure, sub.Enabled, sub.SyncIntervalMinutes, time.Now().UTC(), sub.ID))
}

func (s *Store) DeleteExternalSubscription(id int64) error {
	return s.deleteAndPruneUserPolicies(`DELETE FROM external_subscriptions WHERE id=?`, id)
}

var ErrPartialSubscription = errors.New("incomplete subscription would remove existing nodes")

type SubscriptionSyncMeta struct {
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
	var exists int
	if err := tx.QueryRow(`SELECT 1 FROM external_subscriptions WHERE id=?`, subID).Scan(&exists); err != nil {
		return model.ExternalSubscription{}, nil, err
	}
	rows, err := tx.Query(`SELECT `+externalNodeCols+` FROM external_nodes WHERE subscription_id=? ORDER BY id`, subID)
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
		(id,name,protocol,host,port,config_json,raw_uri,tags,enabled,sort_order,remark,created_at,updated_at,subscription_id)
		VALUES(NULLIF(?,0),?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
		 name=excluded.name,protocol=excluded.protocol,host=excluded.host,port=excluded.port,
		 config_json=excluded.config_json,raw_uri=excluded.raw_uri,tags=excluded.tags,
		 sort_order=excluded.sort_order,updated_at=excluded.updated_at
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
			n.RawURI, encodeTags(n.Tags), n.Enabled, sortOrder, n.Remark, now, now, subID))
		if err != nil {
			return model.ExternalSubscription{}, nil, err
		}
		inserted = append(inserted, row)
	}
	var updated model.ExternalSubscription
	if meta.HasUserinfo {
		updated, err = scanExternalSubscription(tx.QueryRow(`UPDATE external_subscriptions
			SET last_synced_at=?,node_count=?,last_error=?,upload_bytes=?,download_bytes=?,total_bytes=?,expire_at=?,updated_at=?
			WHERE id=? RETURNING `+externalSubCols,
			syncedAt, len(inserted), meta.ParseWarning, meta.UploadBytes, meta.DownloadBytes, meta.TotalBytes, meta.ExpireAt, now, subID))
	} else {
		updated, err = scanExternalSubscription(tx.QueryRow(`UPDATE external_subscriptions
			SET last_synced_at=?,node_count=?,last_error=?,updated_at=?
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
	return affected(s.DB.Exec(`UPDATE external_subscriptions SET last_error=?,updated_at=? WHERE id=?`,
		errMsg, time.Now().UTC(), subID))
}
