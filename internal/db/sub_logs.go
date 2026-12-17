package db

import (
	"context"
	"database/sql"

	"github.com/orbishub/orbishub/internal/model"
)

// Check the token again when inserting so an in-flight request cannot attach a
// log to a different account after a restore that reuses this user's ID.
func (s *Store) RecordSubPull(p model.SubPullLog, token string) error {
	return affected(s.DB.Exec(`INSERT INTO sub_pull_logs(user_id, client_ip, user_agent, format, endpoint_count, pulled_at)
		SELECT id, ?, ?, ?, ?, ? FROM users WHERE id=? AND sub_token=?`,
		p.ClientIP, p.UserAgent, p.Format, p.EndpointCount, p.PulledAt, p.UserID, token))
}

type SubPullHistory struct {
	UserID     int64              `json:"user_id"`
	Range      string             `json:"range"`
	TotalPulls int                `json:"total_pulls"`
	UniqueIPs  int                `json:"unique_ips"`
	Logs       []model.SubPullLog `json:"logs"`
}

func (s *Store) SubPullHistory(userID, since int64, limit int) (SubPullHistory, error) {
	h := SubPullHistory{UserID: userID, Logs: []model.SubPullLog{}}
	tx, err := s.Reader().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return h, err
	}
	defer tx.Rollback()
	err = tx.QueryRow(`SELECT count(p.user_id), count(DISTINCT p.client_ip)
		FROM users LEFT JOIN sub_pull_logs p ON users.id=p.user_id AND p.pulled_at>=? AND p.format<>'portal'
		WHERE users.id=? GROUP BY users.id`, since, userID).Scan(&h.TotalPulls, &h.UniqueIPs)
	if err != nil {
		return h, err
	}
	rows, err := tx.Query(`SELECT id,user_id,client_ip,user_agent,format,endpoint_count,pulled_at FROM sub_pull_logs
		WHERE user_id=? AND pulled_at>=? ORDER BY pulled_at DESC, id DESC LIMIT ?`, userID, since, limit)
	if err != nil {
		return h, err
	}
	defer rows.Close()
	for rows.Next() {
		var p model.SubPullLog
		if err := rows.Scan(&p.ID, &p.UserID, &p.ClientIP, &p.UserAgent, &p.Format, &p.EndpointCount, &p.PulledAt); err != nil {
			return h, err
		}
		h.Logs = append(h.Logs, p)
	}
	if err := rows.Err(); err != nil {
		return h, err
	}
	return h, tx.Commit()
}

func (s *Store) PruneSubPullLogs(beforeUnix int64) error {
	_, err := s.DB.Exec(`DELETE FROM sub_pull_logs WHERE pulled_at < ?`, beforeUnix)
	return err
}
