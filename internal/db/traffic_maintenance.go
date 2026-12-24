package db

import (
	"database/sql"
	"time"
)

const (
	// Keep raw per-sample ledger rows for at least 48h to absorb delayed agent
	// batches and exact intraday/manual-reset boundaries before rolling up by UTC day.
	ledgerRollupGraceWindow = 48 * time.Hour

	// Never prune settled ledger rows or closed entitlement intervals newer than
	// 62 days so two full monthly billing cycles remain safe across any reset_day.
	minLedgerSafeRetentionDays = 62

	nanosPerDay = int64(24 * time.Hour)
)

// TrafficRetentionCutoff returns zero when pruning is disabled or every
// stored sample falls inside the requested window. Check the day count before
// date arithmetic: a cutoff before 1678 can wrap to a future UnixNano value.
func TrafficRetentionCutoff(now time.Time, days, minDays int) time.Time {
	if days <= 0 {
		return time.Time{}
	}
	days = max(days, minDays)
	if int64(days) > now.Unix()/86400 {
		return time.Time{}
	}
	return now.UTC().AddDate(0, 0, -days)
}

type LedgerMaintenanceStats struct {
	RolledUpGroups   int64
	RolledUpRows     int64
	PrunedLedgerRows int64
	PrunedIntervals  int64
}

// CompactAndPruneTrafficLedger prunes settled rows and closed entitlement
// intervals after max(retentionDays, 62) days when retention is enabled.
// Remaining settled samples older than the grace window are aggregated by
// UTC day and source. Pending reviews and open intervals are retained.
func (s *Store) CompactAndPruneTrafficLedger(now time.Time, retentionDays int) (LedgerMaintenanceStats, error) {
	var stats LedgerMaintenanceStats
	tx, err := s.DB.Begin()
	if err != nil {
		return stats, err
	}
	defer tx.Rollback()

	nowUTC := now.UTC()
	// Remove expired rows first to avoid aggregating and rewriting them.
	cutoff := TrafficRetentionCutoff(nowUTC, retentionDays, minLedgerSafeRetentionDays)
	if !cutoff.IsZero() {
		pruneCutoffNs := cutoff.Truncate(24 * time.Hour).UnixNano()
		res, err := tx.Exec(`DELETE FROM traffic_ledger
			WHERE reconcile_status = 'attributed'
			  AND collected_at_ns < ?`, pruneCutoffNs)
		if err != nil {
			return stats, err
		}
		stats.PrunedLedgerRows, _ = res.RowsAffected()

		ires, err := tx.Exec(`DELETE FROM entitlement_intervals
			WHERE effective_to > 0
			  AND effective_to < ?`, pruneCutoffNs)
		if err != nil {
			return stats, err
		}
		stats.PrunedIntervals, _ = ires.RowsAffected()
	}

	rollupCutoff := nowUTC.Add(-ledgerRollupGraceWindow).Truncate(24 * time.Hour)
	rollupCutoffNs := rollupCutoff.UnixNano()

	type rollupGroup struct {
		nodeID       int64
		bucketKind   string
		userID       int64
		membershipID sql.NullInt64
		groupID      sql.NullInt64
		inboundID    int64
		dayStartNs   int64
		rawUp        int64
		rawDown      int64
		billedUp     int64
		billedDown   int64
		rowCount     int64
		maxID        int64
	}
	rows, err := tx.Query(`SELECT
			node_id, bucket_kind, user_id, membership_id, group_id, inbound_id,
			(collected_at_ns / ?) * ? AS day_start_ns,
			SUM(raw_upload), SUM(raw_download), SUM(billed_upload), SUM(billed_download),
			COUNT(*), MAX(id)
		FROM traffic_ledger
		WHERE reconcile_status = 'attributed'
		  AND collected_at_ns < ?
		GROUP BY node_id, bucket_kind, user_id, membership_id, group_id, inbound_id, day_start_ns
		HAVING COUNT(*) > 1`, nanosPerDay, nanosPerDay, rollupCutoffNs)
	if err != nil {
		return stats, err
	}
	var groups []rollupGroup
	for rows.Next() {
		var g rollupGroup
		if err := rows.Scan(
			&g.nodeID, &g.bucketKind, &g.userID, &g.membershipID, &g.groupID, &g.inboundID,
			&g.dayStartNs, &g.rawUp, &g.rawDown, &g.billedUp, &g.billedDown,
			&g.rowCount, &g.maxID,
		); err != nil {
			rows.Close()
			return stats, err
		}
		groups = append(groups, g)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return stats, err
	}
	rows.Close()

	for _, g := range groups {
		dayEndNs := g.dayStartNs + nanosPerDay
		var mid, gid any
		if g.membershipID.Valid {
			mid = g.membershipID.Int64
		}
		if g.groupID.Valid {
			gid = g.groupID.Int64
		}
		if _, err := tx.Exec(`DELETE FROM traffic_ledger
			WHERE reconcile_status = 'attributed'
			  AND node_id = ?
			  AND bucket_kind = ?
			  AND user_id = ?
			  AND membership_id IS ?
			  AND group_id IS ?
			  AND inbound_id = ?
			  AND collected_at_ns >= ?
			  AND collected_at_ns < ?
			  AND id <= ?`,
			g.nodeID, g.bucketKind, g.userID, mid, gid, g.inboundID,
			g.dayStartNs, dayEndNs, g.maxID); err != nil {
			return stats, err
		}
		if _, err := tx.Exec(`INSERT INTO traffic_ledger(
				node_id, stream, sequence, entry_index, bucket_kind, user_id,
				membership_id, group_id, inbound_id, collected_at_ns, multiplier,
				raw_upload, raw_download, billed_upload, billed_download,
				switch_reason, reconcile_status, created_at
			) VALUES(?, '', 0, 0, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, 'daily_rollup', 'attributed', ?)`,
			g.nodeID, g.bucketKind, g.userID, mid, gid, g.inboundID,
			g.dayStartNs, g.rawUp, g.rawDown, g.billedUp, g.billedDown, nowUTC); err != nil {
			return stats, err
		}
		stats.RolledUpGroups++
		stats.RolledUpRows += g.rowCount
	}

	return stats, tx.Commit()
}
