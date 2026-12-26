package db

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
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

// Carry UTC day totals across restores without putting hourly detail back into charts.
const cycleTotalsQuery = `SELECT kind,account_id,day,sum(upload),sum(download) FROM (
 SELECT * FROM traffic_cycle_totals
 UNION ALL SELECT 'node',node_id,bucket_hour/86400*86400,upload,download FROM traffic_hourly WHERE node_id IN (SELECT id FROM nodes WHERE json_extract(config,'$.reset_day')>0)
 UNION ALL SELECT 'user',user_id,bucket_hour/86400*86400,upload,download FROM traffic_hourly WHERE user_id IN (SELECT id FROM users WHERE reset_day>0)
 ) GROUP BY kind,account_id,day`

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
	kind := "user"
	if node {
		kind = "node"
	}
	var carried quotaUsage
	if err := tx.QueryRow("SELECT coalesce(sum(upload),0),coalesce(sum(download),0) FROM traffic_cycle_totals WHERE kind=? AND account_id=? AND day>=?", kind, id, cutoff.Unix()).Scan(&carried.up, &carried.down); err != nil {
		return used, err
	}
	if used.up > math.MaxInt64-carried.up || used.down > math.MaxInt64-carried.down {
		return used, errors.New("monthly traffic overflow")
	}
	used.up += carried.up
	used.down += carried.down
	if !node {
		// Hourly and restored daily totals both include group traffic. The ledger
		// survives restores, so subtract non-personal charges once, after merging.
		var other quotaUsage
		if err := tx.QueryRow(`SELECT coalesce(sum(billed_upload),0),coalesce(sum(billed_download),0)
            FROM traffic_ledger WHERE user_id=? AND collected_at_ns>=? AND bucket_kind<>'personal'
            AND EXISTS (SELECT 1 FROM users WHERE id=? AND personal_access_disabled=0)`, id, cutoff.UnixNano(), id).Scan(&other.up, &other.down); err != nil {
			return used, err
		}
		used.up = max(0, used.up-other.up)
		used.down = max(0, used.down-other.down)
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

func resetMonthlyMembership(tx *sql.Tx, membershipID int64, cutoff time.Time) (quotaUsage, error) {
	var used quotaUsage
	if err := tx.QueryRow(`SELECT coalesce(sum(billed_upload),0), coalesce(sum(billed_download),0) FROM traffic_ledger WHERE membership_id=? AND reconcile_status<>'pending_review' AND collected_at_ns>=?`,
		membershipID, cutoff.UTC().UnixNano()).Scan(&used.up, &used.down); err != nil {
		return used, err
	}
	if used.up > math.MaxInt64-used.down {
		return used, errors.New("monthly traffic overflow")
	}
	var userID int64
	var username, groupName string
	var prevUsed int64
	_ = tx.QueryRow(`SELECT gm.user_id, COALESCE(u.username,''), COALESCE(pg.name,''), gm.traffic_used
		FROM group_memberships gm
		LEFT JOIN users u ON u.id = gm.user_id
		LEFT JOIN policy_groups pg ON pg.id = gm.group_id
		WHERE gm.id=?`, membershipID).Scan(&userID, &username, &groupName, &prevUsed)
	_, err := tx.Exec(`UPDATE group_memberships SET last_reset_at=?,upload_used=?,download_used=?,traffic_used=? WHERE id=?`,
		cutoff.UTC(), used.up, used.down, used.up+used.down, membershipID)
	if err == nil && userID > 0 && username != "" {
		detail := fmt.Sprintf("monthly traffic reset for group %s (cycle %s, prev %s)", groupName, cutoff.UTC().Format("2006-01-02"), formatBytesShort(prevUsed))
		_, _ = tx.Exec(
			`INSERT INTO user_activity_logs(user_id, username, category, action, actor, client_ip, detail, created_at)
			 VALUES(?,?,?,?,?,?,?,?)`,
			userID, username, "system", "monthly_reset", "system", "", detail, time.Now().Unix(),
		)
	}
	return used, err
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
	rows, err := tx.Query(`SELECT 0,id,id,reset_day,substr(created_at,1,10),coalesce(substr(last_reset_at,1,10),''),'' FROM users
		WHERE reset_day BETWEEN 1 AND 31
		UNION ALL
		SELECT 1,id,0,json_extract(config,'$.reset_day'),substr(created_at,1,10),
			coalesce(substr(json_extract(config,'$.last_reset_at'),1,10),''),
			coalesce(json_extract(config,'$.last_reset_month'),'')
		FROM nodes WHERE json_extract(config,'$.reset_day') BETWEEN 1 AND 31
		UNION ALL
		SELECT 2,id,user_id,reset_day,substr(created_at,1,10),coalesce(substr(last_reset_at,1,10),''),'' FROM group_memberships
		WHERE status<>'left' AND quota_source='membership' AND reset_day BETWEEN 1 AND 31
		UNION ALL
		SELECT 3,unq.id,unq.user_id,
			CASE WHEN unq.reset_day BETWEEN 1 AND 31 THEN unq.reset_day
			     WHEN CAST(coalesce(json_extract(n.config,'$.reset_day'),0) AS INTEGER) BETWEEN 1 AND 31 THEN CAST(json_extract(n.config,'$.reset_day') AS INTEGER)
			     ELSE 1 END,
			substr(unq.created_at,1,10),coalesce(substr(unq.last_reset_at,1,10),''),''
		FROM user_node_quotas unq
		JOIN nodes n ON n.id = unq.node_id`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	type reset struct {
		kind   int // 0=user, 1=node, 2=membership, 3=node_quota
		id     int64
		userID int64
		cutoff time.Time
	}
	var due []reset
	for rows.Next() {
		var r reset
		var day int
		var created, last, legacyMonth string
		if err := rows.Scan(&r.kind, &r.id, &r.userID, &day, &created, &last, &legacyMonth); err != nil {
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
	userCutoffs := make(map[int64][]time.Time)
	for _, r := range due {
		if r.userID > 0 {
			userCutoffs[r.userID] = append(userCutoffs[r.userID], r.cutoff.UTC())
		}
		if r.kind == 2 {
			if _, err = resetMonthlyMembership(tx, r.id, r.cutoff); err != nil {
				return false, err
			}
			continue
		}
		if r.kind == 3 {
			if _, err = resetMonthlyNodeQuota(tx, r.id, r.cutoff); err != nil {
				return false, err
			}
			continue
		}
		if _, err = resetMonthlyAccount(tx, r.kind == 1, r.id, r.cutoff); err != nil {
			return false, err
		}
	}
	if err := new(entitlementInventory).syncUserResetIntervalsTx(tx, userCutoffs, now.UTC()); err != nil {
		return false, err
	}
	return len(due) > 0, tx.Commit()
}

func (inventory *entitlementInventory) syncUserResetIntervalsTx(tx *sql.Tx, userCutoffs map[int64][]time.Time, now time.Time) error {
	if len(userCutoffs) == 0 {
		return nil
	}
	userIDs := make([]int64, 0, len(userCutoffs))
	for uid := range userCutoffs {
		userIDs = append(userIDs, uid)
	}
	slices.Sort(userIDs)
	nowUTC := now.UTC()
	for _, uid := range userIDs {
		boundaries := userCutoffs[uid]
		slices.SortFunc(boundaries, func(a, b time.Time) int { return a.Compare(b) })
		boundaries = slices.CompactFunc(boundaries, func(a, b time.Time) bool { return a.Equal(b) })
		for _, b := range boundaries {
			if err := inventory.syncGrantIntervalsTx(tx, uid, b.UTC().UnixNano(), "monthly_reset", nil); err != nil {
				return err
			}
		}
		if len(boundaries) > 0 && nowUTC.After(boundaries[len(boundaries)-1]) {
			if err := inventory.syncGrantIntervalsTx(tx, uid, nowUTC.UnixNano(), "monthly_reset", nil); err != nil {
				return err
			}
		}
	}
	return nil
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
