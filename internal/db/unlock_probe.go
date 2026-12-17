package db

import (
	"encoding/json"

	"github.com/orbishub/orbishub/internal/model"
)

const unlockProbeSchema = `
CREATE TABLE IF NOT EXISTS node_unlock_probes (
	node_id INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
	result_json TEXT NOT NULL,
	checked_at INTEGER NOT NULL
);
`

func (s *Store) SetNodeUnlockProbe(nodeID int64, res model.NodeUnlockProbe) error {
	if res.Services == nil {
		res.Services = []model.UnlockServiceResult{}
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(
		`INSERT INTO node_unlock_probes(node_id,result_json,checked_at) VALUES(?,?,?)
		 ON CONFLICT(node_id) DO UPDATE SET result_json=excluded.result_json, checked_at=excluded.checked_at`,
		nodeID, string(raw), res.CheckedAt,
	)
	return err
}

func (s *Store) GetNodeUnlockProbe(nodeID int64) (model.NodeUnlockProbe, error) {
	var raw string
	err := s.Reader().QueryRow(`SELECT result_json FROM node_unlock_probes WHERE node_id=?`, nodeID).Scan(&raw)
	if err != nil {
		return model.NodeUnlockProbe{}, err
	}
	var res model.NodeUnlockProbe
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return model.NodeUnlockProbe{}, err
	}
	return res, nil
}

func (s *Store) ListNodeUnlockProbes() (map[int64]model.NodeUnlockProbe, error) {
	rows, err := s.Reader().Query(`SELECT node_id, result_json FROM node_unlock_probes`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]model.NodeUnlockProbe)
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var res model.NodeUnlockProbe
		if err := json.Unmarshal([]byte(raw), &res); err != nil {
			return nil, err
		}
		out[id] = res
	}
	return out, rows.Err()
}
