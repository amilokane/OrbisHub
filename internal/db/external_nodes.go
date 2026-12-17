package db

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const externalNodeCols = `id,name,protocol,host,port,config_json,raw_uri,tags,enabled,sort_order,remark,created_at,updated_at,subscription_id`

func encodeTags(tags []string) string {
	if tags == nil {
		return "[]"
	}
	data, _ := json.Marshal(tags)
	return string(data)
}

func scanExternalNode(row interface{ Scan(...any) error }) (model.ExternalNode, error) {
	return scanExternalNodeFields(row, false)
}

func scanExternalNodeFields(row interface{ Scan(...any) error }, withSubscriptionName bool) (model.ExternalNode, error) {
	var n model.ExternalNode
	var tags string
	var subID sql.NullInt64
	fields := []any{&n.ID, &n.Name, &n.Protocol, &n.Host, &n.Port, &n.ConfigJSON,
		&n.RawURI, &tags, &n.Enabled, &n.SortOrder, &n.Remark, &n.CreatedAt, &n.UpdatedAt, &subID}
	if withSubscriptionName {
		fields = append(fields, &n.SubscriptionName)
	}
	err := row.Scan(fields...)
	if err == nil {
		err = json.Unmarshal([]byte(tags), &n.Tags)
		if subID.Valid {
			v := subID.Int64
			n.SubscriptionID = &v
		}
	}
	return n, err
}

func (s *Store) ListExternalNodes() ([]model.ExternalNode, error) {
	rows, err := s.Reader().Query(`SELECT ` + externalNodeCols + ` FROM external_nodes ORDER BY sort_order,id`)
	if err != nil {
		return nil, err
	}
	return readExternalNodes(rows)
}

func readExternalNodes(rows *sql.Rows) ([]model.ExternalNode, error) {
	defer rows.Close()
	out := []model.ExternalNode{}
	for rows.Next() {
		n, err := scanExternalNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) GetExternalNode(id int64) (model.ExternalNode, error) {
	return scanExternalNode(s.Reader().QueryRow(`SELECT `+externalNodeCols+` FROM external_nodes WHERE id=?`, id))
}

func (s *Store) CreateExternalNode(n model.ExternalNode) (model.ExternalNode, error) {
	rows, err := s.CreateExternalNodes([]model.ExternalNode{n})
	if err != nil {
		return model.ExternalNode{}, err
	}
	return rows[0], nil
}

// CreateExternalNodes commits all successfully parsed subscription entries together.
func (s *Store) CreateExternalNodes(nodes []model.ExternalNode) ([]model.ExternalNode, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO external_nodes
		(name,protocol,host,port,config_json,raw_uri,tags,enabled,sort_order,remark,created_at,updated_at,subscription_id)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING ` + externalNodeCols)
	if err != nil {
		return nil, err
	}
	defer stmt.Close()
	now := time.Now().UTC()
	out := make([]model.ExternalNode, 0, len(nodes))
	for _, n := range nodes {
		row, err := scanExternalNode(stmt.QueryRow(n.Name, n.Protocol, n.Host, n.Port, n.ConfigJSON,
			n.RawURI, encodeTags(n.Tags), n.Enabled, n.SortOrder, n.Remark, now, now, n.SubscriptionID))
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Store) UpdateExternalNode(n model.ExternalNode) error {
	return affected(s.DB.Exec(`UPDATE external_nodes SET name=?,protocol=?,host=?,port=?,config_json=?,
		raw_uri=?,tags=?,enabled=?,sort_order=?,remark=?,updated_at=? WHERE id=?`,
		n.Name, n.Protocol, n.Host, n.Port, n.ConfigJSON, n.RawURI, encodeTags(n.Tags),
		n.Enabled, n.SortOrder, n.Remark, time.Now().UTC(), n.ID))
}

func (s *Store) DeleteExternalNode(id int64) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var subID sql.NullInt64
	if err := tx.QueryRow(`DELETE FROM external_nodes WHERE id=? RETURNING subscription_id`, id).Scan(&subID); err != nil {
		return err
	}
	if subID.Valid {
		if _, err := tx.Exec(`UPDATE external_subscriptions SET node_count=(SELECT COUNT(*) FROM external_nodes WHERE subscription_id=?) WHERE id=?`, subID.Int64, subID.Int64); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) DeleteExternalNodes(ids []int64) (int64, error) {
	seen := make(map[int64]struct{}, len(ids))
	clean := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if len(clean) == 0 {
		return 0, nil
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var total int64
	const chunkSize = 400
	for start := 0; start < len(clean); start += chunkSize {
		end := start + chunkSize
		if end > len(clean) {
			end = len(clean)
		}
		chunk := clean[start:end]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")
		res, err := tx.Exec(`DELETE FROM external_nodes WHERE id IN (`+marks+`)`, args...)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		total += n
	}
	if _, err := tx.Exec(`UPDATE external_subscriptions SET node_count=(SELECT COUNT(*) FROM external_nodes WHERE subscription_id=external_subscriptions.id)`); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return total, nil
}

func (s *Store) DeleteAllExternalNodes() (int64, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM external_nodes`)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`UPDATE external_subscriptions SET node_count=0`); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}
