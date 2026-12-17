package db

import (
	"context"
	"database/sql"
	"encoding/json"
)

// This queue belongs to the Hub accepting Agent connections. Keep it across
// configuration restores, including when the same numeric node ID changes owner.
func retainStopTokens(ctx context.Context, tx *sql.Tx, restoredNodes []BackupRow, connectedTokens []string) error {
	// A previously confirmed stop still applies if the snapshot keeps that
	// identity. Removed identities with connection history remain eligible.
	restored := make([]string, 0, len(restoredNodes))
	for _, row := range restoredNodes {
		if tok, ok := row["token"].(string); ok {
			restored = append(restored, tok)
		}
	}
	tokens, err := json.Marshal(restored)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO pending_stop_tokens(token)
		SELECT token FROM nodes WHERE (last_seen_at IS NOT NULL
			OR coalesce(json_extract(config,'$.pending_action'),'') != ''
			OR EXISTS(SELECT 1 FROM node_kernels WHERE node_id=nodes.id))
		AND (coalesce(json_extract(config,'$.enabled'),0)
			OR NOT coalesce(json_extract(config,'$.stop_confirmed'),0)
			OR coalesce(json_extract(config,'$.pending_action'),'') != ''
			OR token NOT IN (SELECT value FROM json_each(?)))`, string(tokens)); err != nil {
		return err
	}
	for _, token := range connectedTokens {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO pending_stop_tokens(token) VALUES(?)", token); err != nil {
			return err
		}
	}
	return nil
}

func reconcileStopTokens(ctx context.Context, tx *sql.Tx) error {
	// A disabled snapshot may predate a later activation. Preserve the stop
	// obligation on its node row when the restored configuration owns this token.
	if _, err := tx.ExecContext(ctx, `UPDATE nodes SET config=json_set(config,
		'$.pending_action',coalesce(nullif(json_extract(config,'$.pending_action'),''),'disable'),
		'$.stop_confirmed',json('false'))
		WHERE NOT coalesce(json_extract(config,'$.enabled'),0)
		AND token IN (SELECT token FROM pending_stop_tokens)`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM pending_stop_tokens WHERE token IN (SELECT token FROM nodes)")
	return err
}

func (s *Store) IsPendingStopToken(token string) (bool, error) {
	var pending bool
	err := s.Reader().QueryRow("SELECT EXISTS(SELECT 1 FROM pending_stop_tokens WHERE token=?)", token).Scan(&pending)
	return pending, err
}

func (s *Store) ConfirmPendingStopToken(token string) error {
	return affected(s.DB.Exec("DELETE FROM pending_stop_tokens WHERE token=?", token))
}

// DeleteNodeWithPendingStop removes a node and prunes user policy references in
// one transaction. When pendingStopToken is non-empty, the node's token is
// retained in pending_stop_tokens so a later reconnect still stops its kernels.
func (s *Store) DeleteNodeWithPendingStop(id int64, pendingStopToken string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := affected(tx.Exec("DELETE FROM nodes WHERE id=?", id)); err != nil {
		return err
	}
	if pendingStopToken != "" {
		if _, err := tx.Exec("INSERT OR IGNORE INTO pending_stop_tokens(token) VALUES(?)", pendingStopToken); err != nil {
			return err
		}
	}
	if err := pruneUserPolicies(context.Background(), tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Update the observed runtime together with confirmation. Older Agents apply
// an empty config and may keep a management-only process running.
func (s *Store) ConfirmNodeStop(id int64, processesStopped bool) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = affected(tx.Exec(`UPDATE nodes SET config=json_set(json_remove(config,'$.pending_action'),'$.stop_confirmed',json('true'))
		WHERE id=? AND json_extract(config,'$.pending_action')='disable'`, id))
	if err != nil {
		return err
	}
	if processesStopped {
		if _, err = tx.Exec(`UPDATE node_kernels SET state=json_set(state,'$.running',json('false'),'$.status','stopped','$.config_hash','')
			WHERE node_id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
