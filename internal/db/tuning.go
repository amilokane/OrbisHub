package db

import (
	"database/sql"
	"encoding/json"
	"errors"

	p "github.com/orbishub/orbishub/internal/protocol"
)

// Node deletion and configuration restore invalidate a host's local operation IDs.
const tuningSchema = `
CREATE TABLE IF NOT EXISTS tuning_operations (
	id TEXT NOT NULL,
	node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
	admin TEXT NOT NULL,
	operation TEXT NOT NULL,
	PRIMARY KEY(node_id,id)
);
CREATE UNIQUE INDEX IF NOT EXISTS tuning_one_active ON tuning_operations(node_id)
	WHERE json_extract(operation,'$.state') IN ('queued','running','awaiting_confirm');`

type TuningRecord struct {
	p.TuningOperation
	Admin string `json:"admin"`
}

func scanTuning(row scanner) (TuningRecord, error) {
	var op TuningRecord
	var raw string
	if err := row.Scan(&raw, &op.Admin); err != nil {
		return op, err
	}
	err := json.Unmarshal([]byte(raw), &op.TuningOperation)
	return op, err
}

func (s *Store) TuningHistory(node int64) ([]TuningRecord, error) {
	rows, err := s.Reader().Query("SELECT operation, admin FROM tuning_operations WHERE node_id=? ORDER BY rowid DESC LIMIT 50", node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ops := []TuningRecord{}
	for rows.Next() {
		op, err := scanTuning(rows)
		if err != nil {
			return nil, err
		}
		ops = append(ops, op)
	}
	return ops, rows.Err()
}

func (s *Store) LatestTuning(node int64) (TuningRecord, error) {
	return scanTuning(s.Reader().QueryRow("SELECT operation, admin FROM tuning_operations WHERE node_id=? ORDER BY rowid DESC LIMIT 1", node))
}

func (s *Store) TuningByPlan(node int64, planID string) (TuningRecord, error) {
	return scanTuning(s.Reader().QueryRow(`SELECT operation,admin FROM tuning_operations WHERE node_id=? AND json_extract(operation,'$.plan_id')=? ORDER BY rowid DESC LIMIT 1`, node, planID))
}

func (s *Store) TuningByID(node int64, id string) (TuningRecord, error) {
	return scanTuning(s.Reader().QueryRow("SELECT operation, admin FROM tuning_operations WHERE node_id=? AND id=?", node, id))
}

// On Hub startup the original WebSocket is gone. Only a subsequent read of the
// helper's persistent result may finalize jobs left in flight.
func (s *Store) InterruptTuning() error {
	_, err := s.DB.Exec(`UPDATE tuning_operations SET operation=json_set(operation,'$.state','unconfirmed',
		'$.message','Hub restarted before completion') WHERE json_extract(operation,'$.state') IN ('queued','running','awaiting_confirm')`)
	return err
}

var ErrTuningIDConflict = errors.New("operation ID already used for another action")
var ErrTuningBusy = errors.New("another tuning action is already in progress")

func (s *Store) CreateTuning(node int64, op p.TuningOperation, admin string) (TuningRecord, bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return TuningRecord{}, false, err
	}
	defer tx.Rollback()
	existing, err := scanTuning(tx.QueryRow("SELECT operation, admin FROM tuning_operations WHERE id=? AND node_id=?", op.ID, node))
	if err == nil {
		if existing.Action != op.Action || existing.PlanID != op.PlanID {
			return TuningRecord{}, false, ErrTuningIDConflict
		}
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return TuningRecord{}, false, err
	}
	existing, err = scanTuning(tx.QueryRow(`SELECT operation,admin FROM tuning_operations WHERE node_id=? AND json_extract(operation,'$.state') IN ('queued','running','awaiting_confirm')`, node))
	if err == nil {
		if existing.Action != op.Action || existing.PlanID != op.PlanID {
			return TuningRecord{}, false, ErrTuningBusy
		}
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return TuningRecord{}, false, err
	}
	raw, err := json.Marshal(op)
	if err != nil {
		return TuningRecord{}, false, err
	}
	if _, err = tx.Exec("INSERT INTO tuning_operations(id,node_id,admin,operation) VALUES (?,?,?,?)", op.ID, node, admin, string(raw)); err != nil {
		return TuningRecord{}, false, err
	}
	return TuningRecord{op, admin}, true, tx.Commit()
}

// A late status response cannot undo a terminal result. An uncertain outcome
// is resolved only by a matching durable operation on that same host.
func (s *Store) UpdateTuning(node int64, op p.TuningOperation) error {
	raw, err := json.Marshal(op)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(`UPDATE tuning_operations SET operation=? WHERE id=? AND node_id=?
		AND json_extract(operation,'$.action')=?
		AND (json_extract(operation,'$.state') IN ('queued','running','awaiting_confirm','unconfirmed') OR
         (json_extract(operation,'$.recovery_pending')=1 AND json_extract(?,'$.state') IN ('rolled_back','cancelled','failed'))) `, string(raw), op.ID, node, op.Action, string(raw))
	return err
}
