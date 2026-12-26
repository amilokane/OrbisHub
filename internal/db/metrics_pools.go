package db

import (
	"database/sql"
	"errors"
	"sort"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

func migrateSchemaV13(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS node_metrics_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
			ts INTEGER NOT NULL,
			online INTEGER NOT NULL DEFAULT 0,
			cpu_percent REAL NOT NULL DEFAULT 0,
			mem_pct REAL NOT NULL DEFAULT 0,
			disk_pct REAL NOT NULL DEFAULT 0,
			up_rate INTEGER NOT NULL DEFAULT 0,
			down_rate INTEGER NOT NULL DEFAULT 0,
			active_connections INTEGER NOT NULL DEFAULT 0,
			kernel_restarts INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_node_metrics_node_ts ON node_metrics_history(node_id, ts)`,
		`CREATE TABLE IF NOT EXISTS node_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
			type TEXT NOT NULL,
			severity TEXT NOT NULL DEFAULT 'info',
			summary TEXT NOT NULL DEFAULT '',
			detail TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_node_events_node_ts ON node_events(node_id, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS traffic_pools (
			group_id INTEGER PRIMARY KEY REFERENCES policy_groups(id) ON DELETE CASCADE,
			mode TEXT NOT NULL DEFAULT 'fixed',
			total_limit INTEGER NOT NULL DEFAULT 0,
			owner_reserve INTEGER NOT NULL DEFAULT 0,
			base_per_member INTEGER NOT NULL DEFAULT 0,
			personal_extra_cap INTEGER NOT NULL DEFAULT 0,
			daily_cap INTEGER NOT NULL DEFAULT 0,
			reset_day INTEGER NOT NULL DEFAULT 1,
			pool_used INTEGER NOT NULL DEFAULT 0,
			cycle_key TEXT NOT NULL DEFAULT '',
			burst_multiplier REAL NOT NULL DEFAULT 3.0,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS traffic_packs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			membership_id INTEGER NOT NULL REFERENCES group_memberships(id) ON DELETE CASCADE,
			user_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			total_bytes INTEGER NOT NULL DEFAULT 0,
			used_bytes INTEGER NOT NULL DEFAULT 0,
			source TEXT NOT NULL DEFAULT 'grant',
			capacity_origin TEXT NOT NULL DEFAULT 'outside_pool',
			expire_at INTEGER NOT NULL DEFAULT 0,
			note TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE INDEX IF NOT EXISTS idx_traffic_packs_member ON traffic_packs(membership_id, expire_at, id)`,
		`CREATE TABLE IF NOT EXISTS traffic_unattributed (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			node_id INTEGER NOT NULL,
			inbound_id INTEGER NOT NULL DEFAULT 0,
			user_id INTEGER NOT NULL DEFAULT 0,
			bill_bytes INTEGER NOT NULL DEFAULT 0,
			raw_upload INTEGER NOT NULL DEFAULT 0,
			raw_download INTEGER NOT NULL DEFAULT 0,
			reason TEXT NOT NULL DEFAULT '',
			resolved_membership_id INTEGER NOT NULL DEFAULT 0,
			created_at INTEGER NOT NULL
		)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) RecordNodeMetricSample(id int64, sample model.NodeMetricSample) error {
	return s.RecordNodeMetrics(map[int64]model.NodeMetricSample{id: sample})
}
func (s *Store) RecordNodeMetrics(samples map[int64]model.NodeMetricSample) error {
	if len(samples) == 0 {
		return nil
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO node_metrics_history(node_id,ts,online,cpu_percent,mem_pct,disk_pct,up_rate,down_rate,active_connections,kernel_restarts) VALUES(?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for id, v := range samples {
		if v.TS == 0 {
			v.TS = time.Now().Unix()
		}
		if _, err = stmt.Exec(id, v.TS, v.Online, v.CPUPercent, v.MemPct, v.DiskPct, v.UpRate, v.DownRate, v.ActiveConns, v.KernelRestarts); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *Store) PruneOldNodeMetrics(cutoff int64) error {
	for {
		res, err := s.DB.Exec("DELETE FROM node_metrics_history WHERE rowid IN (SELECT rowid FROM node_metrics_history WHERE ts<? ORDER BY ts LIMIT 2000)", cutoff)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n < 2000 {
			return err
		}
	}
}

func (s *Store) RecordNodeEvent(ev model.NodeEvent) error {
	if ev.CreatedAt == 0 {
		ev.CreatedAt = time.Now().UTC().Unix()
	}
	if ev.Severity == "" {
		ev.Severity = "info"
	}
	_, err := s.DB.Exec(`INSERT INTO node_events(node_id,type,severity,summary,detail,created_at) VALUES(?,?,?,?,?,?)`,
		ev.NodeID, ev.Type, ev.Severity, ev.Summary, ev.Detail, ev.CreatedAt)
	return err
}

func (s *Store) ListNodeEvents(nodeID int64, limit int) ([]model.NodeEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.Reader().Query(`SELECT id,node_id,type,severity,summary,detail,created_at
		FROM node_events WHERE node_id = ? ORDER BY created_at DESC, id DESC LIMIT ?`, nodeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.NodeEvent{}
	for rows.Next() {
		var ev model.NodeEvent
		if err := rows.Scan(&ev.ID, &ev.NodeID, &ev.Type, &ev.Severity, &ev.Summary, &ev.Detail, &ev.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

type timeInterval struct{ start, end int64 }

func mergeIntervals(ivs []timeInterval) []timeInterval {
	if len(ivs) == 0 {
		return nil
	}
	sort.Slice(ivs, func(i, j int) bool {
		if ivs[i].start != ivs[j].start {
			return ivs[i].start < ivs[j].start
		}
		return ivs[i].end < ivs[j].end
	})
	merged := []timeInterval{ivs[0]}
	for _, iv := range ivs[1:] {
		last := &merged[len(merged)-1]
		if iv.start <= last.end {
			if iv.end > last.end {
				last.end = iv.end
			}
		} else {
			merged = append(merged, iv)
		}
	}
	return merged
}

func overlapSeconds(aStart, aEnd int64, merged []timeInterval) int64 {
	var total int64
	for _, iv := range merged {
		s := max(aStart, iv.start)
		e := min(aEnd, iv.end)
		if e > s {
			total += e - s
		}
	}
	return total
}

func (s *Store) GetNodeMetricsReport(nodeID int64, rangeKey string, nowUnix int64) (model.NodeMetricsReport, error) {
	if nowUnix <= 0 {
		nowUnix = time.Now().UTC().Unix()
	}
	var windowSec int64
	var bucketSec int64
	granularity := "1m"
	switch rangeKey {
	case "1h":
		windowSec = 3600
		bucketSec = 60
		granularity = "1m"
	case "7d":
		windowSec = 7 * 86400
		bucketSec = 3600
		granularity = "1h"
	case "30d":
		windowSec = 30 * 86400
		bucketSec = 6 * 3600
		granularity = "6h"
	default:
		rangeKey = "24h"
		windowSec = 86400
		bucketSec = 300
		granularity = "5m"
	}
	fromUnix := nowUnix - windowSec

	rows, err := s.Reader().Query(`SELECT ts,online,cpu_percent,mem_pct,disk_pct,up_rate,down_rate,active_connections,kernel_restarts
		FROM node_metrics_history WHERE node_id = ? AND ts >= ? AND ts <= ? ORDER BY ts ASC`,
		nodeID, fromUnix, nowUnix)
	if err != nil {
		return model.NodeMetricsReport{}, err
	}
	defer rows.Close()

	var raw []model.NodeMetricSample
	for rows.Next() {
		var sample model.NodeMetricSample
		var onlineInt int
		if err := rows.Scan(&sample.TS, &onlineInt, &sample.CPUPercent, &sample.MemPct, &sample.DiskPct,
			&sample.UpRate, &sample.DownRate, &sample.ActiveConns, &sample.KernelRestarts); err != nil {
			return model.NodeMetricsReport{}, err
		}
		sample.Online = onlineInt != 0
		raw = append(raw, sample)
	}
	if err := rows.Err(); err != nil {
		return model.NodeMetricsReport{}, err
	}

	// Fetch overlapping maintenance windows to compute maintenance-adjusted SLA.
	mRows, err := s.Reader().Query(`SELECT starts_at, ends_at, ended_at
		FROM maintenance_windows WHERE node_id = ? AND starts_at <= ? AND (ends_at = 0 OR ends_at >= ?)`,
		nodeID, nowUnix, fromUnix)
	if err != nil {
		return model.NodeMetricsReport{}, err
	}
	var maintRaw []timeInterval
	for mRows.Next() {
		var sAt, endsAt, endedAt int64
		if err := mRows.Scan(&sAt, &endsAt, &endedAt); err != nil {
			mRows.Close()
			return model.NodeMetricsReport{}, err
		}
		effEnd := nowUnix
		if endsAt > 0 && endsAt < effEnd {
			effEnd = endsAt
		}
		if endedAt > 0 && endedAt < effEnd {
			effEnd = endedAt
		}
		if effEnd > sAt && effEnd >= fromUnix {
			maintRaw = append(maintRaw, timeInterval{start: max(fromUnix, sAt), end: min(nowUnix, effEnd)})
		}
	}
	if err := mRows.Err(); err != nil {
		mRows.Close()
		return model.NodeMetricsReport{}, err
	}
	mRows.Close()
	mergedMaint := mergeIntervals(maintRaw)

	rep := model.NodeMetricsReport{
		NodeID:      nodeID,
		Range:       rangeKey,
		Granularity: granularity,
		Samples:     []model.NodeMetricSample{},
	}

	if len(raw) == 0 {
		return rep, nil
	}

	// Integrate SLA over observed intervals (max gap 300s per sample to mark Hub gaps as unobserved).
	const maxSampleSpan = int64(300)
	var observedSec, onlineSec, maintAdjustedOnlineSec, maintTotalSec int64
	for _, iv := range mergedMaint {
		maintTotalSec += iv.end - iv.start
	}
	var cpuSum, memSum float64
	var cpuCount int
	for i, sample := range raw {
		if sample.Online {
			cpuSum += sample.CPUPercent
			memSum += sample.MemPct
			cpuCount++
			if sample.CPUPercent > rep.PeakCPU {
				rep.PeakCPU = sample.CPUPercent
			}
			if sample.MemPct > rep.PeakMem {
				rep.PeakMem = sample.MemPct
			}
			if sample.UpRate > rep.PeakUpRate {
				rep.PeakUpRate = sample.UpRate
			}
			if sample.DownRate > rep.PeakDownRate {
				rep.PeakDownRate = sample.DownRate
			}
		}
		rep.KernelRestarts += sample.KernelRestarts

		var spanStart, spanEnd int64
		if i+1 < len(raw) {
			spanStart = sample.TS
			spanEnd = min(raw[i+1].TS, sample.TS+maxSampleSpan)
		} else {
			spanStart = sample.TS
			spanEnd = min(nowUnix, sample.TS+60)
		}
		if spanEnd <= spanStart {
			spanEnd = spanStart + 60
		}
		dur := spanEnd - spanStart
		observedSec += dur
		if sample.Online {
			onlineSec += dur
			maintAdjustedOnlineSec += dur
		} else {
			maintOverlap := overlapSeconds(spanStart, spanEnd, mergedMaint)
			maintAdjustedOnlineSec += maintOverlap
		}
	}
	if cpuCount > 0 {
		rep.AvgCPU = cpuSum / float64(cpuCount)
		rep.AvgMem = memSum / float64(cpuCount)
	}
	if observedSec > 0 {
		rep.SLA = model.NodeSLASummary{
			HasData:           true,
			RawUptimePct:      float64(onlineSec) * 100 / float64(observedSec),
			AdjustedUptimePct: float64(maintAdjustedOnlineSec) * 100 / float64(observedSec),
			CoveragePct:       min(100.0, float64(observedSec)*100/float64(windowSec)),
			ObservedSec:       observedSec,
			OnlineSec:         onlineSec,
			MaintenanceSec:    maintTotalSec,
		}
	}

	// Aggregate samples into chart buckets.
	type agg struct {
		ts        int64
		count     int
		onlineCnt int
		cpu, mem  float64
		disk      float64
		up, down  uint64
		conns     int
		restarts  int
	}
	var buckets []*agg
	bucketIdx := map[int64]*agg{}
	for _, sample := range raw {
		bts := (sample.TS / bucketSec) * bucketSec
		b, ok := bucketIdx[bts]
		if !ok {
			b = &agg{ts: bts}
			bucketIdx[bts] = b
			buckets = append(buckets, b)
		}
		b.count++
		if sample.Online {
			b.onlineCnt++
		}
		b.cpu += sample.CPUPercent
		b.mem += sample.MemPct
		b.disk += sample.DiskPct
		if sample.UpRate > b.up {
			b.up = sample.UpRate
		}
		if sample.DownRate > b.down {
			b.down = sample.DownRate
		}
		if sample.ActiveConns > b.conns {
			b.conns = sample.ActiveConns
		}
		b.restarts += sample.KernelRestarts
	}
	for _, b := range buckets {
		rep.Samples = append(rep.Samples, model.NodeMetricSample{
			TS:             b.ts,
			Online:         b.onlineCnt > 0,
			CPUPercent:     b.cpu / float64(b.count),
			MemPct:         b.mem / float64(b.count),
			DiskPct:        b.disk / float64(b.count),
			UpRate:         b.up,
			DownRate:       b.down,
			ActiveConns:    b.conns,
			KernelRestarts: b.restarts,
		})
	}
	return rep, nil
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func (s *Store) CreateTrafficPack(pack model.TrafficPack) (model.TrafficPack, error) {
	if pack.TotalBytes <= 0 {
		return pack, errors.New("pack size must be positive")
	}
	if pack.ExpireAt < 0 {
		return pack, errors.New("expire_at must be non-negative")
	}
	if pack.Source == "" {
		pack.Source = "grant"
	}
	if pack.CapacityOrigin == "" {
		pack.CapacityOrigin = "outside_pool"
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return pack, err
	}
	defer tx.Rollback()
	var userID, groupID int64
	if err := tx.QueryRow(`SELECT user_id, group_id FROM group_memberships WHERE id = ? AND status<>'left' AND quota_source='membership'`, pack.MembershipID).Scan(&userID, &groupID); err != nil {
		return pack, err
	}
	res, err := tx.Exec(`INSERT INTO traffic_packs(membership_id,user_id,group_id,total_bytes,used_bytes,source,capacity_origin,expire_at,note)
		VALUES(?,?,?,?,0,?,?,?,?)`,
		pack.MembershipID, userID, groupID, pack.TotalBytes, pack.Source, pack.CapacityOrigin, pack.ExpireAt, pack.Note)
	if err != nil {
		return pack, err
	}
	id, _ := res.LastInsertId()
	if err := syncUserEntitlementIntervalsTx(tx, userID, time.Now().UnixNano(), "pack_granted"); err != nil {
		return pack, err
	}
	if err := tx.Commit(); err != nil {
		return pack, err
	}
	pack.ID = id
	pack.UserID = userID
	pack.GroupID = groupID
	pack.RemainingBytes = pack.TotalBytes
	pack.CreatedAt = time.Now().UTC()
	return pack, nil
}

func (s *Store) ListMembershipTrafficPacks(membershipID int64) ([]model.TrafficPack, error) {
	rows, err := s.Reader().Query(`SELECT id,membership_id,user_id,group_id,total_bytes,used_bytes,source,capacity_origin,expire_at,note,created_at
		FROM traffic_packs WHERE membership_id = ?
		ORDER BY CASE WHEN expire_at > 0 THEN 0 ELSE 1 END, expire_at ASC, id ASC`, membershipID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.TrafficPack{}
	for rows.Next() {
		var p model.TrafficPack
		if err := rows.Scan(&p.ID, &p.MembershipID, &p.UserID, &p.GroupID, &p.TotalBytes, &p.UsedBytes, &p.Source, &p.CapacityOrigin, &p.ExpireAt, &p.Note, &p.CreatedAt); err != nil {
			return nil, err
		}
		if p.ExpireAt == 0 || p.ExpireAt > time.Now().Unix() {
			p.RemainingBytes = max(int64(0), p.TotalBytes-p.UsedBytes)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetGroupUsageReport(groupID int64) (model.GroupUsageReport, error) {
	g, err := s.GetPolicyGroup(groupID)
	if err != nil {
		return model.GroupUsageReport{}, err
	}
	rep := model.GroupUsageReport{GroupID: groupID, GroupName: g.Name, Rankings: []model.MemberUsageRank{}}
	members, err := s.ListPolicyGroupMembers(groupID, false)
	if err != nil {
		return rep, err
	}
	for _, m := range members {
		if m.OccupiesSeat {
			rep.OccupiedSeats++
		}
		rep.CommittedBaseBytes += m.TrafficLimit
		rep.TotalCycleUsed += m.TrafficUsed
		rep.Rankings = append(rep.Rankings, model.MemberUsageRank{MembershipID: m.ID, UserID: m.UserID, Username: m.Username, BaseLimit: m.TrafficLimit, BaseUsed: m.TrafficUsed, PackRemaining: m.PackRemaining, TotalCycleUsed: m.TrafficUsed})
	}
	sort.SliceStable(rep.Rankings, func(i, j int) bool { return rep.Rankings[i].TotalCycleUsed > rep.Rankings[j].TotalCycleUsed })
	err = s.Reader().QueryRow(`SELECT coalesce(sum(billed_upload+billed_download),0) FROM traffic_ledger WHERE reconcile_status='pending_review' AND (group_id=? OR (group_id IS NULL AND user_id IN (SELECT user_id FROM group_memberships WHERE group_id=?)))`, groupID, groupID).Scan(&rep.UnattributedBytes)
	return rep, err
}

func (s *Store) ExpiredPackBalances(from, until int64) ([]model.TrafficPack, error) {
	rows, err := s.Reader().Query(`SELECT user_id,membership_id,sum(total_bytes-used_bytes) FROM traffic_packs
        WHERE expire_at>? AND expire_at<=? AND used_bytes<total_bytes GROUP BY user_id,membership_id`, from, until)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var packs []model.TrafficPack
	for rows.Next() {
		var pack model.TrafficPack
		if err := rows.Scan(&pack.UserID, &pack.MembershipID, &pack.RemainingBytes); err != nil {
			return nil, err
		}
		packs = append(packs, pack)
	}
	return packs, rows.Err()
}
