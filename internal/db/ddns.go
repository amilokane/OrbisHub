package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const ddnsSecretsSchema = `
CREATE TABLE IF NOT EXISTS node_ddns_secrets (
	node_id INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
	dns_config_json TEXT NOT NULL DEFAULT '{}'
);
`

func (s *Store) SetNodeDDNS(nodeID int64, cfg *model.NodeDDNSConfig, secretJSON *string) error {
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := affected(tx.Exec(
		`UPDATE nodes SET config=json_set(config, '$.ddns', json(?)), updated_at=? WHERE id=?`,
		string(data), time.Now().UTC(), nodeID,
	)); err != nil {
		return err
	}
	if secretJSON != nil {
		if _, err := tx.Exec(
			`INSERT INTO node_ddns_secrets(node_id, dns_config_json) VALUES(?, ?)
			 ON CONFLICT(node_id) DO UPDATE SET dns_config_json=excluded.dns_config_json`,
			nodeID, *secretJSON,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) GetNodeDDNSSecret(nodeID int64) (string, error) {
	var raw string
	err := s.Reader().QueryRow(`SELECT dns_config_json FROM node_ddns_secrets WHERE node_id=?`, nodeID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "{}", nil
	}
	return raw, err
}

// SaveDDNSOutcome commits the address and its verified DNS state together.
func (s *Store) SaveDDNSOutcome(nodeID int64, cfg *model.NodeDDNSConfig, host string) error {
	if host == "" {
		return s.SetNodeDDNS(nodeID, cfg, nil)
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return affected(s.DB.Exec(`UPDATE nodes SET config=json_set(config, '$.host', ?, '$.ddns', json(?)), updated_at=? WHERE id=?`, host, string(data), time.Now().UTC(), nodeID))
}
