package db

import (
	"database/sql"
	"errors"
	"fmt"
	"github.com/orbishub/orbishub/internal/model"
	"math"
	"sort"
	"time"
)

func migrateSchemaV17(tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS group_price_versions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			group_id INTEGER NOT NULL REFERENCES policy_groups(id) ON DELETE CASCADE,
			currency TEXT NOT NULL DEFAULT 'CNY',
			monthly_cents INTEGER NOT NULL DEFAULT 0,
			quarterly_cents INTEGER NOT NULL DEFAULT 0,
			semiannual_cents INTEGER NOT NULL DEFAULT 0,
			annual_cents INTEGER NOT NULL DEFAULT 0,
			buffer_pct REAL NOT NULL DEFAULT 10.0,
			effective_from INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS payments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			business_no TEXT NOT NULL UNIQUE,
			user_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL DEFAULT 0,
			membership_id INTEGER NOT NULL DEFAULT 0,
			request_id INTEGER NOT NULL DEFAULT 0,
			kind TEXT NOT NULL DEFAULT 'payment',
			parent_payment_id INTEGER NOT NULL DEFAULT 0,
			currency TEXT NOT NULL DEFAULT 'CNY',
			amount_cents INTEGER NOT NULL DEFAULT 0,
			settlement_currency TEXT NOT NULL DEFAULT 'CNY',
			settlement_cents INTEGER NOT NULL DEFAULT 0,
			fx_rate REAL NOT NULL DEFAULT 1.0,
			channel TEXT NOT NULL DEFAULT '',
			months INTEGER NOT NULL DEFAULT 1,
			anchor_day INTEGER NOT NULL DEFAULT 1,
			prev_expire_at INTEGER NOT NULL DEFAULT 0,
			new_expire_at INTEGER NOT NULL DEFAULT 0,
			idempotency_key TEXT NOT NULL DEFAULT '',
			request_hash TEXT NOT NULL DEFAULT '',
			note TEXT NOT NULL DEFAULT '',
			operator TEXT NOT NULL DEFAULT '',
			paid_at INTEGER NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_payments_idem ON payments(idempotency_key) WHERE idempotency_key <> ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_payments_request_settled ON payments(request_id) WHERE request_id > 0 AND kind = 'payment'`,
		`CREATE INDEX IF NOT EXISTS idx_payments_user ON payments(user_id, paid_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_payments_group ON payments(group_id, paid_at DESC)`,
		`CREATE TABLE IF NOT EXISTS host_expenses (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			node_id INTEGER NOT NULL,
			currency TEXT NOT NULL DEFAULT 'CNY',
			amount_cents INTEGER NOT NULL DEFAULT 0,
			settlement_currency TEXT NOT NULL DEFAULT 'CNY',
			settlement_cents INTEGER NOT NULL DEFAULT 0,
			fx_rate REAL NOT NULL DEFAULT 1.0,
			cycle_months INTEGER NOT NULL DEFAULT 1,
			paid_at INTEGER NOT NULL,
			next_renew_at INTEGER NOT NULL DEFAULT 0,
			note TEXT NOT NULL DEFAULT '',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS host_cost_allocations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			expense_id INTEGER NOT NULL REFERENCES host_expenses(id) ON DELETE CASCADE,
			group_id INTEGER NOT NULL,
			share_pct REAL NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_host_cost_alloc_exp ON host_cost_allocations(expense_id)`,
		`CREATE TABLE IF NOT EXISTS quota_threshold_alerts (
			scope TEXT NOT NULL,
			entity_id INTEGER NOT NULL,
			cycle_key TEXT NOT NULL,
			threshold INTEGER NOT NULL,
			fired_at INTEGER NOT NULL,
			PRIMARY KEY(scope, entity_id, cycle_key, threshold)
		)`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) GetRenewalCalendar(days int) ([]model.CalendarEvent, error) {
	if days <= 0 || days > 365 {
		days = 30
	}
	now := time.Now().UTC()
	nowUnix := now.Unix()
	endUnix := now.Add(time.Duration(days) * 24 * time.Hour).Unix()

	var events []model.CalendarEvent
	rows, err := s.Reader().Query(`SELECT gm.id, u.username, pg.name, gm.expire_at, gm.grace_until
		FROM group_memberships gm JOIN users u ON u.id = gm.user_id JOIN policy_groups pg ON pg.id = gm.group_id
		WHERE gm.left_at = 0 AND ((gm.expire_at >= ? AND gm.expire_at <= ?) OR (gm.grace_until >= ? AND gm.grace_until <= ?))`,
		nowUnix, endUnix, nowUnix, endUnix)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var mid, expAt, graceAt int64
			var uname, gname string
			if rows.Scan(&mid, &uname, &gname, &expAt, &graceAt) == nil {
				if expAt >= nowUnix && expAt <= endUnix {
					events = append(events, model.CalendarEvent{
						Date:      time.Unix(expAt, 0).UTC().Format("2006-01-02"),
						Timestamp: expAt,
						Kind:      "member_expire",
						Title:     fmt.Sprintf("%s (%s)", uname, gname),
						EntityID:  mid,
					})
				}
				if graceAt > expAt && graceAt >= nowUnix && graceAt <= endUnix {
					events = append(events, model.CalendarEvent{
						Date:      time.Unix(graceAt, 0).UTC().Format("2006-01-02"),
						Timestamp: graceAt,
						Kind:      "grace_end",
						Title:     fmt.Sprintf("Grace end: %s (%s)", uname, gname),
						EntityID:  mid,
					})
				}
			}
		}
	}
	sort.Slice(events, func(i, j int) bool { return events[i].Timestamp < events[j].Timestamp })
	if events == nil {
		events = []model.CalendarEvent{}
	}
	return events, nil
}

// ComputeTrafficForecast implements Section 5.2 7-day complete-day forecasting & threshold alerting.
func (s *Store) ComputeTrafficForecast(scope string, entityID int64, now time.Time) (model.TrafficForecast, error) {
	utcNow := now.UTC()
	fc := model.TrafficForecast{
		Scope:         scope,
		EntityID:      entityID,
		DepletionRisk: "insufficient_samples",
	}
	var resetDay int
	var createdAt time.Time

	switch scope {
	case "node":
		n, err := s.GetNode(entityID)
		if err != nil {
			return fc, err
		}
		fc.CycleLimit = n.TrafficLimit
		fc.CycleUsed = n.TrafficUsed
		resetDay = n.ResetDay
		createdAt = n.CreatedAt
	case "user":
		u, err := s.GetUser(entityID)
		if err != nil {
			return fc, err
		}
		fc.CycleLimit = u.TrafficLimit
		fc.CycleUsed = u.TrafficUsed
		resetDay = u.ResetDay
		createdAt = u.CreatedAt
	default:
		return fc, errors.New("scope must be node or user")
	}

	if resetDay <= 0 || resetDay > 31 {
		resetDay = 1
	}
	// Compute next reset timestamp.
	nextReset := time.Date(utcNow.Year(), utcNow.Month(), min(resetDay, daysInMonth(utcNow.Year(), utcNow.Month())), 0, 0, 0, 0, time.UTC)
	if !nextReset.After(utcNow) {
		nm := time.Date(utcNow.Year(), utcNow.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
		nextReset = time.Date(nm.Year(), nm.Month(), min(resetDay, daysInMonth(nm.Year(), nm.Month())), 0, 0, 0, 0, time.UTC)
	}
	fc.ResetAt = nextReset.Unix()
	fc.RemainingDays = max(0.0, nextReset.Sub(utcNow).Hours()/24.0)
	fc.RemainingBytes = max(int64(0), fc.CycleLimit-fc.CycleUsed)

	// Look back up to 7 complete UTC days before today 00:00 UTC (bounded by entity creation).
	todayStart := time.Date(utcNow.Year(), utcNow.Month(), utcNow.Day(), 0, 0, 0, 0, time.UTC)
	windowStart := todayStart.AddDate(0, 0, -7)
	createdDay := time.Date(createdAt.UTC().Year(), createdAt.UTC().Month(), createdAt.UTC().Day(), 0, 0, 0, 0, time.UTC)
	if createdDay.After(windowStart) {
		windowStart = createdDay
	}
	completeDays := int(todayStart.Sub(windowStart).Hours() / 24)
	if completeDays < 0 {
		completeDays = 0
	}
	if completeDays > 7 {
		completeDays = 7
	}
	fc.CompleteDays = completeDays

	// Sum traffic in [windowStart, todayStart) from traffic_hourly.
	var windowBytes int64
	switch scope {
	case "node":
		_ = s.Reader().QueryRow(`SELECT COALESCE(SUM(upload + download),0) FROM traffic_hourly WHERE node_id = ? AND bucket_hour >= ? AND bucket_hour < ?`,
			entityID, windowStart.Unix(), todayStart.Unix()).Scan(&windowBytes)
	case "user":
		_ = s.Reader().QueryRow(`SELECT COALESCE(SUM(upload + download),0) FROM traffic_hourly WHERE user_id = ? AND bucket_hour >= ? AND bucket_hour < ?`,
			entityID, windowStart.Unix(), todayStart.Unix()).Scan(&windowBytes)

	}

	if fc.CycleLimit > 0 && fc.CycleUsed >= fc.CycleLimit {
		fc.DepletionRisk = "exhausted"
		fc.SufficientSamples = completeDays >= 3
		return fc, nil
	}
	if completeDays < 3 {
		fc.SufficientSamples = false
		fc.DepletionRisk = "insufficient_samples"
		return fc, nil
	}
	fc.SufficientSamples = true
	fc.DailyAvgBytes = float64(windowBytes) / float64(completeDays)
	fc.ProjectedCycleEndBytes = fc.CycleUsed + int64(math.Round(fc.DailyAvgBytes*fc.RemainingDays))
	if fc.CycleLimit == 0 {
		fc.DepletionRisk = "sufficient"
		fc.CrossesResetDay = true
		return fc, nil
	}
	if fc.DailyAvgBytes > 0 {
		daysUntilDeplete := float64(fc.RemainingBytes) / fc.DailyAvgBytes
		depleteAt := utcNow.Add(time.Duration(daysUntilDeplete * float64(24*time.Hour)))
		fc.EstimatedDepleteAt = depleteAt.Unix()
		if depleteAt.After(nextReset) {
			fc.CrossesResetDay = true
			fc.DepletionRisk = "sufficient"
		} else {
			fc.CrossesResetDay = false
			fc.DepletionRisk = "at_risk"
		}
	} else {
		fc.CrossesResetDay = true
		fc.DepletionRisk = "sufficient"
	}
	return fc, nil
}
