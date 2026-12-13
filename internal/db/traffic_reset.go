package db

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

// monthlyBoundary returns the latest scheduled midnight, including a missed
// reset in the previous month. Day 31 clamps independently in each month.
func monthlyBoundary(now time.Time, day int) time.Time {
	if day < 1 || day > 31 {
		return time.Time{}
	}
	now = now.UTC()
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	boundary := func(first time.Time) time.Time {
		last := first.AddDate(0, 1, -1).Day()
		return first.AddDate(0, 0, min(day, last)-1)
	}
	if start := boundary(month); !start.After(now) {
		return start
	}
	return boundary(month.AddDate(0, -1, 0))
}

type quotaUsage struct{ up, down int64 }

// Recover bytes already booked in the new period before a delayed reset.
// Midnight always coincides with an hourly bucket.
func resetMonthlyAccount(tx *sql.Tx, node bool, id int64, cutoff time.Time) (quotaUsage, error) {
	var used quotaUsage
	query := "SELECT coalesce(sum(upload),0),coalesce(sum(download),0) FROM traffic_hourly WHERE user_id=? AND bucket_hour>=?"
	if node {
		query = "SELECT coalesce(sum(upload),0),coalesce(sum(download),0) FROM traffic_hourly WHERE node_id=? AND bucket_hour>=?"
	}
	if err := tx.QueryRow(query, id, cutoff.Unix()).Scan(&used.up, &used.down); err != nil {
		return used, err
	}
	if used.up > math.MaxInt64-used.down {
		return used, errors.New("monthly traffic overflow")
	}
	var err error
	if node {
		_, err = tx.Exec(`UPDATE nodes SET config=json_set(config,'$.last_reset_month',?,'$.last_reset_at',?,
			'$.upload_used',?,'$.download_used',?,'$.traffic_used',?) WHERE id=?`,
			cutoff.Format("2006-01"), cutoff.Format(time.RFC3339), used.up, used.down, used.up+used.down, id)
	} else {
		var username string
		var prevUsed int64
		_ = tx.QueryRow(`SELECT username, traffic_used FROM users WHERE id=?`, id).Scan(&username, &prevUsed)
		_, err = tx.Exec(`UPDATE users SET last_reset_at=?,upload_used=?,download_used=?,traffic_used=? WHERE id=?`,
			cutoff, used.up, used.down, used.up+used.down, id)
		if err == nil && username != "" {
			detail := fmt.Sprintf("monthly traffic reset (cycle %s, prev %s)", cutoff.UTC().Format("2006-01-02"), formatBytesShort(prevUsed))
			_, _ = tx.Exec(
				`INSERT INTO user_activity_logs(user_id, username, category, action, actor, client_ip, detail, created_at)
				 VALUES(?,?,?,?,?,?,?,?)`,
				id, username, "system", "monthly_reset", "system", "", detail, time.Now().Unix(),
			)
		}
	}
	return used, err
}

func formatBytesShort(n int64) string {
	if n < 0 {
		n = 0
	}
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	val := float64(n) / unit
	idx := 0
	for val >= unit && idx < len(units)-1 {
		val /= unit
		idx++
	}
	return fmt.Sprintf("%.2f %s", val, units[idx])
}

// ResetMonthlyTraffic also rolls over accounts that have no deliveries.
// bookTraffic performs the same rollover before counting a new period's
// first batch, so backup/export and history retention can never erase it.
func (s *Store) ResetMonthlyTraffic(now time.Time) (bool, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT 0,id,reset_day,substr(created_at,1,10),coalesce(substr(last_reset_at,1,10),''),'' FROM users
		WHERE reset_day BETWEEN 1 AND 31
		UNION ALL
		SELECT 1,id,json_extract(config,'$.reset_day'),substr(created_at,1,10),
			coalesce(substr(json_extract(config,'$.last_reset_at'),1,10),''),
			coalesce(json_extract(config,'$.last_reset_month'),'')
		FROM nodes WHERE json_extract(config,'$.reset_day') BETWEEN 1 AND 31`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	type reset struct {
		node   bool
		id     int64
		cutoff time.Time
	}
	var due []reset
	for rows.Next() {
		var r reset
		var day int
		var created, last, legacyMonth string
		if err := rows.Scan(&r.node, &r.id, &day, &created, &last, &legacyMonth); err != nil {
			return false, err
		}
		r.cutoff = monthlyBoundary(now, day)
		date := r.cutoff.Format(time.DateOnly)
		if last == "" && legacyMonth >= r.cutoff.Format("2006-01") {
			continue
		}
		if created < date && last < date {
			due = append(due, r)
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, r := range due {
		if _, err = resetMonthlyAccount(tx, r.node, r.id, r.cutoff); err != nil {
			return false, err
		}
	}
	return len(due) > 0, tx.Commit()
}

func nodeTrafficReset(n model.Node) time.Time {
	if n.LastResetAt != nil {
		return *n.LastResetAt
	}
	// Older snapshots have only the month. The scheduled UTC day is the
	// finest boundary recoverable, including a short month's final day.
	month, err := time.Parse("2006-01", n.LastResetMonth)
	if err != nil {
		return time.Time{}
	}
	day := max(1, min(n.ResetDay, month.AddDate(0, 1, -1).Day()))
	return month.AddDate(0, 0, day-1)
}
