package hub

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

type portalNodeQuota struct {
	NodeName          string  `json:"node_name"`
	Online            bool    `json:"online"`
	Status            string  `json:"status"`
	TrafficLimit      int64   `json:"traffic_limit"`
	TrafficUsed       int64   `json:"traffic_used"`
	UploadUsed        int64   `json:"upload_used"`
	DownloadUsed      int64   `json:"download_used"`
	TrafficMultiplier float64 `json:"traffic_multiplier"`
	ResetDay          int     `json:"reset_day"`
	ExpireAt          int64   `json:"expire_at"`
}

type portalNodeUsageItem struct {
	NodeName          string  `json:"node_name"`
	Online            bool    `json:"online"`
	TrafficMultiplier float64 `json:"traffic_multiplier"`
	UploadUsed        int64   `json:"upload_used"`
	DownloadUsed      int64   `json:"download_used"`
	TrafficUsed       int64   `json:"traffic_used"`
}

type portalNodeUsage struct {
	WindowStart     int64                 `json:"window_start"`
	IsPartialWindow bool                  `json:"is_partial_window"`
	RetentionDays   int                   `json:"retention_days"`
	Items           []portalNodeUsageItem `json:"items"`
}

func normalizeTrafficMultiplier(m float64) float64 {
	if m <= 0 {
		return 1
	}
	return m
}

func portalMonthlyBoundary(now time.Time, day int) time.Time {
	if day < 1 || day > 31 {
		return time.Time{}
	}
	nowUTC := now.UTC()
	month := time.Date(nowUTC.Year(), nowUTC.Month(), 1, 0, 0, 0, 0, time.UTC)
	boundary := func(first time.Time) time.Time {
		last := first.AddDate(0, 1, -1).Day()
		return first.AddDate(0, 0, min(day, last)-1)
	}
	if start := boundary(month); !start.After(nowUTC) {
		return start
	}
	return boundary(month.AddDate(0, -1, 0))
}

func (s *Server) portalNodeQuotas(u model.User, nowUnix int64) []portalNodeQuota {
	out := make([]portalNodeQuota, 0, len(u.NodeQuotas))
	if len(u.NodeQuotas) == 0 {
		return out
	}
	nodeIDs := make([]int64, 0, len(u.NodeQuotas))
	seen := make(map[int64]bool, len(u.NodeQuotas))
	for _, q := range u.NodeQuotas {
		if !q.Enabled || seen[q.NodeID] {
			continue
		}
		seen[q.NodeID] = true
		nodeIDs = append(nodeIDs, q.NodeID)
	}
	if len(nodeIDs) == 0 {
		return out
	}
	type nodeMeta struct {
		name string
		mult float64
	}
	metas := make(map[int64]nodeMeta, len(nodeIDs))
	if raw, err := json.Marshal(nodeIDs); err == nil {
		rows, err := s.store.Reader().Query(`SELECT id, COALESCE(json_extract(config,'$.name'),''),
			COALESCE(CAST(json_extract(config,'$.traffic_multiplier') AS REAL), 1)
			FROM nodes WHERE id IN (SELECT value FROM json_each(?))`, string(raw))
		if err == nil {
			for rows.Next() {
				var id int64
				var name string
				var mult float64
				if rows.Scan(&id, &name, &mult) == nil {
					metas[id] = nodeMeta{name: name, mult: normalizeTrafficMultiplier(mult)}
				}
			}
			rows.Close()
		}
	}
	for _, q := range u.NodeQuotas {
		if !q.Enabled {
			continue
		}
		meta := metas[q.NodeID]
		name := q.NodeName
		if name == "" {
			name = meta.name
		}
		if name == "" {
			name = fmt.Sprintf("#%d", q.NodeID)
		}
		out = append(out, portalNodeQuota{
			NodeName:          name,
			Online:            s.WS.online(q.NodeID),
			Status:            model.NodeQuotaEffectiveStatus(u, q, nowUnix),
			TrafficLimit:      q.TrafficLimit,
			TrafficUsed:       q.TrafficUsed,
			UploadUsed:        q.UploadUsed,
			DownloadUsed:      q.DownloadUsed,
			TrafficMultiplier: normalizeTrafficMultiplier(meta.mult),
			ResetDay:          model.NodeQuotaEffectiveResetDay(q),
			ExpireAt:          q.ExpireAt,
		})
	}
	return out
}

func (s *Server) portalUserNodeUsage(u model.User, settings model.SystemSettings, now time.Time) portalNodeUsage {
	nowUTC := now.UTC()
	today := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)

	var windowStart time.Time
	consider := func(resetDay int, lastReset *time.Time) {
		var candidate time.Time
		if resetDay >= 1 && resetDay <= 31 {
			candidate = portalMonthlyBoundary(nowUTC, resetDay)
		}
		if lastReset != nil && !lastReset.IsZero() && lastReset.UTC().After(candidate) {
			candidate = lastReset.UTC()
		}
		if !candidate.IsZero() && (windowStart.IsZero() || candidate.Before(windowStart)) {
			windowStart = candidate
		}
	}

	var totalRecorded int64
	if u.HasPersonalAccess() {
		consider(u.ResetDay, u.LastResetAt)
		totalRecorded += u.TrafficUsed
	}
	for _, m := range u.Memberships {
		if m.Status == model.MembershipStatusLeft {
			continue
		}
		_, _, used, _, _ := m.EffectiveQuota(u)
		totalRecorded += used
		if m.QuotaSource == model.QuotaSourceLegacyUser {
			consider(u.ResetDay, u.LastResetAt)
		} else {
			consider(m.ResetDay, m.LastResetAt)
		}
	}
	for _, q := range u.NodeQuotas {
		if !q.Enabled {
			continue
		}
		totalRecorded += q.TrafficUsed
		consider(model.NodeQuotaEffectiveResetDay(q), q.LastResetAt)
	}

	if windowStart.IsZero() {
		windowStart = today.AddDate(0, 0, -29)
	}
	isPartial := false
	if settings.TrafficRetentionDays > 0 {
		retentionCutoff := today.AddDate(0, 0, -settings.TrafficRetentionDays)
		if retentionCutoff.After(windowStart) {
			isPartial = true
			windowStart = retentionCutoff
		}
	}

	res := portalNodeUsage{
		WindowStart:     windowStart.Unix(),
		IsPartialWindow: isPartial,
		RetentionDays:   settings.TrafficRetentionDays,
		Items:           []portalNodeUsageItem{},
	}
	if totalRecorded <= 0 {
		return res
	}

	bucketStart := windowStart.UTC().Truncate(time.Hour).Unix()
	rows, err := s.store.Reader().Query(`SELECT t.node_id,
		COALESCE(json_extract(n.config,'$.name'),''),
		COALESCE(CAST(json_extract(n.config,'$.traffic_multiplier') AS REAL), 1),
		COALESCE(SUM(t.upload), 0),
		COALESCE(SUM(t.download), 0)
		FROM traffic_hourly t
		JOIN nodes n ON n.id = t.node_id
		WHERE t.user_id = ? AND t.bucket_hour >= ?
		GROUP BY t.node_id
		HAVING COALESCE(SUM(t.upload), 0) + COALESCE(SUM(t.download), 0) > 0
		ORDER BY COALESCE(SUM(t.upload), 0) + COALESCE(SUM(t.download), 0) DESC, t.node_id ASC`, u.ID, bucketStart)
	if err != nil {
		return res
	}
	type usageRow struct {
		nodeID int64
		item   portalNodeUsageItem
	}
	var usage []usageRow
	for rows.Next() {
		var row usageRow
		item := &row.item
		if rows.Scan(&row.nodeID, &item.NodeName, &item.TrafficMultiplier, &item.UploadUsed, &item.DownloadUsed) != nil {
			rows.Close()
			return res
		}
		usage = append(usage, row)
	}
	if err := rows.Close(); err != nil || rows.Err() != nil {
		return res
	}
	res.Items = make([]portalNodeUsageItem, 0, len(usage))
	for _, row := range usage {
		item := row.item
		if item.NodeName == "" {
			item.NodeName = fmt.Sprintf("#%d", row.nodeID)
		}
		item.Online = s.WS.online(row.nodeID)
		item.TrafficMultiplier = normalizeTrafficMultiplier(item.TrafficMultiplier)
		item.TrafficUsed = item.UploadUsed + item.DownloadUsed
		res.Items = append(res.Items, item)
	}
	return res
}
