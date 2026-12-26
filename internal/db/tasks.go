package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/model"
)

var (
	ErrTaskIdempotencyConflict = errors.New("idempotency key reused with different request")
)

func migrateSchemaV12(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS tasks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			type TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'queued',
			initiator TEXT NOT NULL DEFAULT '',
			idempotency_key TEXT NOT NULL DEFAULT '',
			request_hash TEXT NOT NULL DEFAULT '',
			target_version TEXT NOT NULL DEFAULT '',
			kernel_type TEXT NOT NULL DEFAULT '',
			payload_json TEXT NOT NULL DEFAULT '{}',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			finished_at DATETIME
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_tasks_idempotency ON tasks(idempotency_key) WHERE idempotency_key <> ''`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_created ON tasks(created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS task_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id INTEGER NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
			node_id INTEGER NOT NULL,
			node_name TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'queued',
			attempt INTEGER NOT NULL DEFAULT 1,
			execution_id TEXT NOT NULL DEFAULT '',
			session_id_before TEXT NOT NULL DEFAULT '',
			session_id_after TEXT NOT NULL DEFAULT '',
			from_version TEXT NOT NULL DEFAULT '',
			target_version TEXT NOT NULL DEFAULT '',
			actual_version TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT '',
			started_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0,
			finished_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_task_items_task ON task_items(task_id, id)`,
		`CREATE INDEX IF NOT EXISTS idx_task_items_node_status ON task_items(node_id, status)`,
		`CREATE TABLE IF NOT EXISTS task_attempts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_item_id INTEGER NOT NULL REFERENCES task_items(id) ON DELETE CASCADE,
			attempt INTEGER NOT NULL,
			execution_id TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			actual_version TEXT NOT NULL DEFAULT '',
			error TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_task_attempts_item ON task_attempts(task_item_id, attempt)`,
		`CREATE TABLE IF NOT EXISTS auto_update_policy (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			enabled INTEGER NOT NULL DEFAULT 0,
			channel TEXT NOT NULL DEFAULT 'stable',
			target_version TEXT NOT NULL DEFAULT '',
			window_start TEXT NOT NULL DEFAULT '03:00',
			window_end TEXT NOT NULL DEFAULT '05:00',
			timezone TEXT NOT NULL DEFAULT 'UTC',
			target_tags TEXT NOT NULL DEFAULT '[]',
			canary_count INTEGER NOT NULL DEFAULT 1,
			concurrency INTEGER NOT NULL DEFAULT 2,
			pause_on_failure INTEGER NOT NULL DEFAULT 1,
			paused_reason TEXT NOT NULL DEFAULT '',
			last_run_at INTEGER NOT NULL DEFAULT 0,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CreateTask(task model.BackgroundTask, items []model.TaskItem) (model.BackgroundTask, bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.BackgroundTask{}, false, err
	}
	defer tx.Rollback()

	if task.IdempotencyKey != "" {
		var existingID int64
		var existingHash string
		err := tx.QueryRow(`SELECT id, request_hash FROM tasks WHERE idempotency_key = ?`, task.IdempotencyKey).Scan(&existingID, &existingHash)
		if err == nil {
			if task.RequestHash != "" && existingHash != "" && existingHash != task.RequestHash {
				return model.BackgroundTask{}, false, ErrTaskIdempotencyConflict
			}
			_ = tx.Rollback()
			existing, getErr := s.GetTask(existingID, 0, 500)
			return existing, true, getErr
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return model.BackgroundTask{}, false, err
		}
	}

	if task.Status == "" {
		task.Status = "queued"
	}
	if task.PayloadJSON == "" {
		task.PayloadJSON = "{}"
	}
	nowUnix := time.Now().Unix()
	res, err := tx.Exec(`INSERT INTO tasks(type,status,initiator,idempotency_key,request_hash,target_version,kernel_type,payload_json)
		VALUES(?,?,?,?,?,?,?,?)`,
		task.Type, task.Status, task.Initiator, task.IdempotencyKey, task.RequestHash, task.TargetVersion, task.KernelType, task.PayloadJSON)
	if err != nil {
		return model.BackgroundTask{}, false, err
	}
	taskID, err := res.LastInsertId()
	if err != nil {
		return model.BackgroundTask{}, false, err
	}

	for _, item := range items {
		execID := item.ExecutionID
		if execID == "" {
			execID = crypto.RandomHex(8)
		}
		status := item.Status
		if status == "" {
			status = model.TaskItemQueued
		}
		attempt := item.Attempt
		if attempt <= 0 {
			attempt = 1
		}
		if _, err := tx.Exec(`INSERT INTO task_items(task_id,node_id,node_name,status,attempt,execution_id,session_id_before,from_version,target_version,actual_version,error,detail,started_at,updated_at,finished_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			taskID, item.NodeID, item.NodeName, status, attempt, execID, item.SessionIDBefore,
			item.FromVersion, item.TargetVersion, item.ActualVersion, item.Error, item.Detail,
			item.StartedAt, nowUnix, item.FinishedAt); err != nil {
			return model.BackgroundTask{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return model.BackgroundTask{}, false, err
	}
	created, err := s.GetTask(taskID, 0, 500)
	return created, false, err
}

func (s *Store) QueuedTasks() ([]int64, error) {
	rows, err := s.Reader().Query("SELECT DISTINCT task_id FROM task_items WHERE status='queued' ORDER BY task_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
func (s *Store) QueuedTaskItems(taskID, afterID int64) ([]model.TaskItem, error) {
	rows, err := s.Reader().Query("SELECT id,node_id,execution_id,from_version,target_version FROM task_items WHERE task_id=? AND status='queued' AND id>? ORDER BY id LIMIT 128", taskID, afterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []model.TaskItem
	for rows.Next() {
		it := model.TaskItem{TaskID: taskID}
		if err := rows.Scan(&it.ID, &it.NodeID, &it.ExecutionID, &it.FromVersion, &it.TargetVersion); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func (s *Store) recomputeTaskStatusTx(tx *sql.Tx, taskID int64) error {
	// The task cannot finish while any active item exists. Use the covering
	// index for that test and aggregate terminal counts only once at completion.
	var active bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM task_items WHERE task_id=? AND status IN ('queued','running','waiting_reconnect','pending_verify'))", taskID).Scan(&active); err != nil {
		return err
	}
	if active {
		_, err := tx.Exec("UPDATE tasks SET status='running',updated_at=CURRENT_TIMESTAMP,finished_at=NULL WHERE id=? AND status<>'running'", taskID)
		return err
	}
	var total, failed, skipped, verified, rolledBack, cancelled int
	err := tx.QueryRow("SELECT COUNT(*),total(status='failed'),total(status='skipped'),total(status='verified'),total(status='rolled_back'),total(status='cancelled') FROM task_items WHERE task_id=?", taskID).Scan(&total, &failed, &skipped, &verified, &rolledBack, &cancelled)
	if err != nil {
		return err
	}
	status := "completed"
	if total > 0 && cancelled == total {
		status = "cancelled"
	} else if failed+rolledBack > 0 {
		status = "failed"
		if verified+skipped > 0 {
			status = "partial_failed"
		}
	}
	_, err = tx.Exec("UPDATE tasks SET status=?,updated_at=CURRENT_TIMESTAMP,finished_at=COALESCE(finished_at,CURRENT_TIMESTAMP) WHERE id=?", status, taskID)
	return err
}

func (s *Store) UpdateTaskItem(item model.TaskItem, expectedExecID string) (bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var taskID int64
	nowUnix := time.Now().Unix()
	item.UpdatedAt = nowUnix
	allowed := "status='running'"
	switch item.Status {
	case model.TaskItemRunning:
		allowed = "status='queued'"
	case model.TaskItemWaitingReconnect:
		allowed = "status IN ('running','waiting_reconnect')"
	case model.TaskItemPendingVerify:
		allowed = "status IN ('waiting_reconnect','pending_verify')"
	case model.TaskItemVerified, model.TaskItemRolledBack:
		allowed = "status IN ('running','waiting_reconnect','pending_verify')"
	case model.TaskItemFailed, model.TaskItemSkipped, model.TaskItemCancelled:
	default:
		return false, nil
	}
	if model.TaskItemIsTerminal(item.Status) && item.FinishedAt == 0 {
		item.FinishedAt = nowUnix
	}
	err = tx.QueryRow(`UPDATE task_items SET
		status = ?, session_id_before = COALESCE(NULLIF(?,''), session_id_before),
		session_id_after = COALESCE(NULLIF(?,''), session_id_after),
		from_version = COALESCE(NULLIF(?,''), from_version),
		target_version = COALESCE(NULLIF(?,''), target_version),
		actual_version = COALESCE(NULLIF(?,''), actual_version),
		error = ?, detail = ?,
		started_at = CASE WHEN ? > 0 THEN ? ELSE started_at END,
		updated_at = ?, finished_at = ?
		WHERE id=? AND execution_id=? AND `+allowed+` RETURNING task_id`,
		item.Status, item.SessionIDBefore, item.SessionIDAfter, item.FromVersion,
		item.TargetVersion, item.ActualVersion, item.Error, item.Detail,
		item.StartedAt, item.StartedAt, item.UpdatedAt, item.FinishedAt, item.ID, expectedExecID).Scan(&taskID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if model.TaskItemIsTerminal(item.Status) || item.Status == model.TaskItemPendingVerify {
		_, err = tx.Exec(`INSERT INTO task_attempts(task_item_id,attempt,execution_id,status,actual_version,error,detail,created_at)
			SELECT id, attempt, execution_id, status, actual_version, error, detail, ? FROM task_items WHERE id = ?`,
			nowUnix, item.ID)
		if err != nil {
			return false, err
		}
	}
	if err := s.recomputeTaskStatusTx(tx, taskID); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) populateTaskCounts(t *model.BackgroundTask) error {
	rows, err := s.Reader().Query(`SELECT status, COUNT(*) FROM task_items WHERE task_id = ? GROUP BY status`, t.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	t.TotalItems = 0
	t.CompletedItems = 0
	t.FailedItems = 0
	t.PendingVerifyItems = 0
	t.SkippedItems = 0
	t.CancelledItems = 0
	for rows.Next() {
		var st string
		var cnt int
		if err := rows.Scan(&st, &cnt); err != nil {
			return err
		}
		t.TotalItems += cnt
		switch st {
		case model.TaskItemVerified:
			t.CompletedItems += cnt
		case model.TaskItemFailed, model.TaskItemRolledBack:
			t.FailedItems += cnt
		case model.TaskItemPendingVerify:
			t.PendingVerifyItems += cnt
		case model.TaskItemSkipped:
			t.SkippedItems += cnt
		case model.TaskItemCancelled:
			t.CancelledItems += cnt
		}
	}
	return rows.Err()
}

func (s *Store) ListTasks(limit int) ([]model.BackgroundTask, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.Reader().Query(`SELECT id,type,status,initiator,idempotency_key,target_version,kernel_type,payload_json,created_at,updated_at,finished_at
		FROM tasks ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.BackgroundTask{}
	for rows.Next() {
		var t model.BackgroundTask
		var finished sql.NullTime
		if err := rows.Scan(&t.ID, &t.Type, &t.Status, &t.Initiator, &t.IdempotencyKey, &t.TargetVersion, &t.KernelType, &t.PayloadJSON, &t.CreatedAt, &t.UpdatedAt, &finished); err != nil {
			return nil, err
		}
		if finished.Valid {
			ft := finished.Time
			t.FinishedAt = &ft
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := s.populateTaskCounts(&out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Store) GetTask(id int64, offset, limit int) (model.BackgroundTask, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	var t model.BackgroundTask
	var finished sql.NullTime
	err := s.Reader().QueryRow(`SELECT id,type,status,initiator,idempotency_key,target_version,kernel_type,payload_json,created_at,updated_at,finished_at
		FROM tasks WHERE id = ?`, id).Scan(&t.ID, &t.Type, &t.Status, &t.Initiator, &t.IdempotencyKey, &t.TargetVersion, &t.KernelType, &t.PayloadJSON, &t.CreatedAt, &t.UpdatedAt, &finished)
	if err != nil {
		return t, err
	}
	if finished.Valid {
		ft := finished.Time
		t.FinishedAt = &ft
	}
	if err := s.populateTaskCounts(&t); err != nil {
		return t, err
	}
	rows, err := s.Reader().Query(`SELECT id,task_id,node_id,node_name,status,attempt,execution_id,session_id_before,session_id_after,from_version,target_version,actual_version,error,detail,started_at,updated_at,finished_at
		FROM task_items WHERE task_id = ? ORDER BY id ASC LIMIT ? OFFSET ?`, id, limit, offset)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	t.Items = []model.TaskItem{}
	for rows.Next() {
		var it model.TaskItem
		if err := rows.Scan(&it.ID, &it.TaskID, &it.NodeID, &it.NodeName, &it.Status, &it.Attempt, &it.ExecutionID, &it.SessionIDBefore, &it.SessionIDAfter, &it.FromVersion, &it.TargetVersion, &it.ActualVersion, &it.Error, &it.Detail, &it.StartedAt, &it.UpdatedAt, &it.FinishedAt); err != nil {
			return t, err
		}
		t.Items = append(t.Items, it)
	}
	return t, rows.Err()
}

func (s *Store) RetryFailedTaskItems(taskID int64) ([]model.TaskItem, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT id,task_id,node_id,node_name,status,attempt,execution_id,session_id_before,session_id_after,from_version,target_version,actual_version,error,detail,started_at,updated_at,finished_at
		FROM task_items WHERE task_id = ? AND status IN ('failed','rolled_back') ORDER BY id ASC`, taskID)
	if err != nil {
		return nil, err
	}
	var retried []model.TaskItem
	for rows.Next() {
		var it model.TaskItem
		if err := rows.Scan(&it.ID, &it.TaskID, &it.NodeID, &it.NodeName, &it.Status, &it.Attempt, &it.ExecutionID, &it.SessionIDBefore, &it.SessionIDAfter, &it.FromVersion, &it.TargetVersion, &it.ActualVersion, &it.Error, &it.Detail, &it.StartedAt, &it.UpdatedAt, &it.FinishedAt); err != nil {
			rows.Close()
			return nil, err
		}
		retried = append(retried, it)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	nowUnix := time.Now().Unix()
	for i := range retried {
		retried[i].Attempt++
		retried[i].ExecutionID = crypto.RandomHex(8)
		retried[i].Status = model.TaskItemQueued
		retried[i].Error = ""
		retried[i].Detail = "retried"
		retried[i].UpdatedAt = nowUnix
		retried[i].FinishedAt = 0
		if _, err := tx.Exec(`UPDATE task_items SET status = 'queued', attempt = ?, execution_id = ?, error = '', detail = 'retried', started_at=0,session_id_before='',session_id_after='',actual_version='', updated_at = ?, finished_at = 0 WHERE id = ?`,
			retried[i].Attempt, retried[i].ExecutionID, nowUnix, retried[i].ID); err != nil {
			return nil, err
		}
	}
	if len(retried) > 0 {
		if err := s.recomputeTaskStatusTx(tx, taskID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return retried, nil
}

func (s *Store) CancelQueuedTaskItems(taskID int64) (int, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	nowUnix := time.Now().Unix()
	res, err := tx.Exec(`UPDATE task_items SET status = 'cancelled', detail = 'cancelled by admin', updated_at = ?, finished_at = ?
		WHERE task_id = ? AND status = 'queued'`, nowUnix, nowUnix, taskID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if err := s.recomputeTaskStatusTx(tx, taskID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

func (s *Store) ListWaitingUpgradeItems(nodeID int64) ([]model.TaskItem, error) {
	q := `SELECT ti.id,ti.task_id,ti.node_id,ti.node_name,ti.status,ti.attempt,ti.execution_id,ti.session_id_before,ti.session_id_after,ti.from_version,ti.target_version,ti.actual_version,ti.error,ti.detail,ti.started_at,ti.updated_at,ti.finished_at
		FROM task_items ti JOIN tasks t ON t.id = ti.task_id
		WHERE t.type = 'agent_upgrade' AND ti.status IN ('waiting_reconnect','pending_verify')`
	args := []any{}
	if nodeID > 0 {
		q += ` AND ti.node_id = ?`
		args = append(args, nodeID)
	}
	q += ` ORDER BY ti.id DESC`
	rows, err := s.Reader().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.TaskItem
	for rows.Next() {
		var it model.TaskItem
		if err := rows.Scan(&it.ID, &it.TaskID, &it.NodeID, &it.NodeName, &it.Status, &it.Attempt, &it.ExecutionID, &it.SessionIDBefore, &it.SessionIDAfter, &it.FromVersion, &it.TargetVersion, &it.ActualVersion, &it.Error, &it.Detail, &it.StartedAt, &it.UpdatedAt, &it.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) MarkStaleWaitingItemsPendingVerify(cutoffUnix int64) (int, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT id, task_id FROM task_items WHERE status = 'waiting_reconnect' AND updated_at > 0 AND updated_at <= ?`, cutoffUnix)
	if err != nil {
		return 0, err
	}
	type pair struct{ id, taskID int64 }
	var hits []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.taskID); err != nil {
			rows.Close()
			return 0, err
		}
		hits = append(hits, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	nowUnix := time.Now().Unix()
	tasksSeen := map[int64]bool{}
	for _, h := range hits {
		if _, err := tx.Exec(`UPDATE task_items SET status = 'pending_verify', detail = 'verification timeout (3m), awaiting next heartbeat', updated_at = ? WHERE id = ?`, nowUnix, h.id); err != nil {
			return 0, err
		}
		tasksSeen[h.taskID] = true
	}
	for taskID := range tasksSeen {
		if err := s.recomputeTaskStatusTx(tx, taskID); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(hits), nil
}

func (s *Store) ReconcileTasksOnStartup() error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	nowUnix := time.Now().Unix()
	rows, err := tx.Query(`SELECT DISTINCT task_id FROM task_items WHERE status IN ('running','queued','pending_verify')`)
	if err != nil {
		return err
	}
	var taskIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		taskIDs = append(taskIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if _, err := tx.Exec(`UPDATE task_items SET status = 'pending_verify', detail = 'hub restarted while in flight; verifying host state', updated_at = ?
		WHERE status = 'running' AND task_id IN (SELECT id FROM tasks WHERE type='agent_upgrade')`, nowUnix); err != nil {
		return err
	}
	if _, err := tx.Exec("UPDATE task_items SET status='failed',error='Hub restarted during execution; result unknown',updated_at=?,finished_at=? WHERE status='running' OR (status='pending_verify' AND task_id IN (SELECT id FROM tasks WHERE type<>'agent_upgrade'))", nowUnix, nowUnix); err != nil {
		return err
	}
	for _, tid := range taskIDs {
		if err := s.recomputeTaskStatusTx(tx, tid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) NodeTaskBadge(nodeID, cutoff int64) (*model.NodeTaskSummary, error) {
	var badge model.NodeTaskSummary
	err := s.Reader().QueryRow(`SELECT ti.task_id,t.type,ti.status,ti.target_version,ti.error,ti.updated_at FROM task_items ti JOIN tasks t ON ti.task_id=t.id WHERE ti.node_id=? AND (ti.status IN ('queued','running','waiting_reconnect','pending_verify') OR (ti.status IN ('failed','rolled_back') AND ti.updated_at>=?)) ORDER BY ti.id DESC LIMIT 1`, nodeID, cutoff).Scan(&badge.TaskID, &badge.TaskType, &badge.Status, &badge.TargetVersion, &badge.Error, &badge.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &badge, nil
}

func (s *Store) ListNodeTaskBadges(recentCutoffUnix int64) (map[int64]model.NodeTaskSummary, error) {
	rows, err := s.Reader().Query(`SELECT ti.node_id, ti.task_id, t.type, ti.status, ti.target_version, ti.error, ti.updated_at
		FROM task_items ti JOIN tasks t ON t.id = ti.task_id
		WHERE ti.status IN ('queued','running','waiting_reconnect','pending_verify')
		   OR (ti.status IN ('failed','rolled_back') AND ti.updated_at >= ?)
		ORDER BY ti.id DESC`, recentCutoffUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]model.NodeTaskSummary)
	for rows.Next() {
		var nodeID int64
		var b model.NodeTaskSummary
		if err := rows.Scan(&nodeID, &b.TaskID, &b.TaskType, &b.Status, &b.TargetVersion, &b.Error, &b.UpdatedAt); err != nil {
			return nil, err
		}
		if _, exists := out[nodeID]; !exists {
			out[nodeID] = b
		}
	}
	return out, rows.Err()
}

type AutoUpgradeHistory struct {
	Active, Passed bool
	FailedTaskID   int64
	Failures       int
}

func (s *Store) AutoUpgradeHistory(target string) (AutoUpgradeHistory, error) {
	var history AutoUpgradeHistory
	rows, err := s.Reader().Query(`SELECT t.id,t.status,count(CASE WHEN ti.status='verified' THEN 1 END),count(CASE WHEN ti.status IN ('failed','rolled_back') THEN 1 END)
 FROM tasks t LEFT JOIN task_items ti ON ti.task_id=t.id WHERE t.type='agent_upgrade' AND t.initiator='auto_update' AND t.target_version=? AND t.status IN ('running','queued','completed','failed','partial_failed') GROUP BY t.id ORDER BY t.id DESC`, target)
	if err != nil {
		return history, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var status string
		var verified, failed int
		if err := rows.Scan(&id, &status, &verified, &failed); err != nil {
			return history, err
		}
		if status == "running" || status == "queued" {
			history.Active = true
			continue
		}
		if failed > 0 && history.FailedTaskID == 0 {
			history.FailedTaskID = id
			history.Failures = failed
		}
		history.Passed = history.Passed || verified > 0
	}
	return history, rows.Err()
}

func (s *Store) GetAutoUpdatePolicy() (model.AutoUpdatePolicy, error) {
	p := model.AutoUpdatePolicy{
		Enabled:        false,
		Channel:        "stable",
		WindowStart:    "03:00",
		WindowEnd:      "05:00",
		Timezone:       "UTC",
		TargetTags:     []string{},
		CanaryCount:    1,
		Concurrency:    2,
		PauseOnFailure: true,
	}
	var enabled, pause int
	var tagsJSON string
	err := s.Reader().QueryRow(`SELECT enabled,channel,target_version,window_start,window_end,timezone,target_tags,canary_count,concurrency,pause_on_failure,paused_reason,last_run_at,updated_at
		FROM auto_update_policy WHERE id = 1`).Scan(&enabled, &p.Channel, &p.TargetVersion, &p.WindowStart, &p.WindowEnd, &p.Timezone, &tagsJSON, &p.CanaryCount, &p.Concurrency, &pause, &p.PausedReason, &p.LastRunAt, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	p.Enabled = enabled != 0
	p.PauseOnFailure = pause != 0
	if strings.TrimSpace(tagsJSON) != "" {
		_ = json.Unmarshal([]byte(tagsJSON), &p.TargetTags)
	}
	if p.TargetTags == nil {
		p.TargetTags = []string{}
	}
	if p.CanaryCount <= 0 {
		p.CanaryCount = 1
	}
	if p.Concurrency <= 0 {
		p.Concurrency = 2
	}
	return p, nil
}

func (s *Store) SaveAutoUpdatePolicy(p model.AutoUpdatePolicy) (model.AutoUpdatePolicy, error) {
	if p.Channel != "pinned" {
		p.Channel = "stable"
	}
	if p.CanaryCount <= 0 {
		p.CanaryCount = 1
	}
	if p.Concurrency <= 0 {
		p.Concurrency = 2
	}
	if p.Concurrency > 8 {
		p.Concurrency = 8
	}
	if p.Timezone == "" {
		p.Timezone = "UTC"
	}
	if p.TargetTags == nil {
		p.TargetTags = []string{}
	}
	tagsBytes, _ := json.Marshal(p.TargetTags)
	_, err := s.DB.Exec(`INSERT INTO auto_update_policy(id,enabled,channel,target_version,window_start,window_end,timezone,target_tags,canary_count,concurrency,pause_on_failure,paused_reason,last_run_at,updated_at)
		VALUES(1,?,?,?,?,?,?,?,?,?,?,?,?,CURRENT_TIMESTAMP)
		ON CONFLICT(id) DO UPDATE SET
			enabled=excluded.enabled, channel=excluded.channel, target_version=excluded.target_version,
			window_start=excluded.window_start, window_end=excluded.window_end, timezone=excluded.timezone,
			target_tags=excluded.target_tags, canary_count=excluded.canary_count, concurrency=excluded.concurrency,
			pause_on_failure=excluded.pause_on_failure, paused_reason=excluded.paused_reason,
			last_run_at=excluded.last_run_at, updated_at=CURRENT_TIMESTAMP`,
		p.Enabled, p.Channel, strings.TrimSpace(p.TargetVersion), strings.TrimSpace(p.WindowStart),
		strings.TrimSpace(p.WindowEnd), strings.TrimSpace(p.Timezone), string(tagsBytes),
		p.CanaryCount, p.Concurrency, p.PauseOnFailure, strings.TrimSpace(p.PausedReason), p.LastRunAt)
	if err != nil {
		return p, err
	}
	return s.GetAutoUpdatePolicy()
}
