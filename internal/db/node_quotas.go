package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

var ErrNodeQuotaNotFound = errors.New("node quota not found")

const nodeQuotaSchema = `
CREATE TABLE IF NOT EXISTS user_node_quotas (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
	enabled INTEGER NOT NULL DEFAULT 1,
	traffic_limit INTEGER NOT NULL DEFAULT 0,
	traffic_used INTEGER NOT NULL DEFAULT 0,
	upload_used INTEGER NOT NULL DEFAULT 0,
	download_used INTEGER NOT NULL DEFAULT 0,
	reset_day INTEGER NOT NULL DEFAULT 0,
	last_reset_at DATETIME,
	expire_at INTEGER NOT NULL DEFAULT 0,
	remark TEXT NOT NULL DEFAULT '',
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	UNIQUE(user_id, node_id)
);
CREATE INDEX IF NOT EXISTS idx_user_node_quotas_user ON user_node_quotas(user_id);
CREATE INDEX IF NOT EXISTS idx_user_node_quotas_node ON user_node_quotas(node_id);
`

func migrateSchemaV24(tx *sql.Tx) error {
	_, err := tx.Exec(nodeQuotaSchema)
	return err
}

type NodeQuotaInput struct {
	NodeID       int64   `json:"node_id"`
	Enabled      *bool   `json:"enabled,omitempty"`
	TrafficLimit int64   `json:"traffic_limit"`
	ResetDay     int     `json:"reset_day"`
	ExpireAt     int64   `json:"expire_at"`
	Remark       *string `json:"remark,omitempty"`
	ResetTraffic bool    `json:"reset_traffic,omitempty"`
}

// NodeQuotaTargets loads just the node metadata used to validate and preview
// a quota edit, without fetching kernel inventory for each selected node.
func (s *Store) NodeQuotaTargets(items []NodeQuotaInput) (map[int64]model.UserNodeQuota, error) {
	if len(items) == 0 {
		return nil, nil
	}
	ids := make([]int64, len(items))
	for i, item := range items {
		ids[i] = item.NodeID
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.Reader().Query(`SELECT id, COALESCE(json_extract(config,'$.name'),''),
		COALESCE(json_extract(config,'$.reset_day'),0) FROM nodes WHERE id IN (SELECT value FROM json_each(?))`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := make(map[int64]model.UserNodeQuota, len(items))
	for rows.Next() {
		var q model.UserNodeQuota
		if err := rows.Scan(&q.NodeID, &q.NodeName, &q.NodeResetDay); err != nil {
			return nil, err
		}
		targets[q.NodeID] = q
	}
	return targets, rows.Err()
}

const nodeQuotaSelect = `SELECT unq.id, unq.user_id, COALESCE(u.username,''), unq.node_id,
	COALESCE(json_extract(n.config,'$.name'),''),
	COALESCE(CAST(json_extract(n.config,'$.reset_day') AS INTEGER), 0),
	unq.enabled, unq.traffic_limit, unq.traffic_used, unq.upload_used, unq.download_used,
	unq.reset_day, unq.last_reset_at, unq.expire_at, unq.remark, unq.created_at, unq.updated_at
	FROM user_node_quotas unq
	LEFT JOIN users u ON u.id = unq.user_id
	LEFT JOIN nodes n ON n.id = unq.node_id`

func scanNodeQuota(r scanner) (q model.UserNodeQuota, err error) {
	err = r.Scan(
		&q.ID, &q.UserID, &q.Username, &q.NodeID, &q.NodeName, &q.NodeResetDay,
		&q.Enabled, &q.TrafficLimit, &q.TrafficUsed, &q.UploadUsed, &q.DownloadUsed,
		&q.ResetDay, &q.LastResetAt, &q.ExpireAt, &q.Remark, &q.CreatedAt, &q.UpdatedAt,
	)
	if err == nil {
		q.EffectiveResetDay = model.NodeQuotaEffectiveResetDay(q)
	}
	return q, err
}

func loadNodeQuotasByUserIDs(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, userIDs []int64) (map[int64][]model.UserNodeQuota, error) {
	result := make(map[int64][]model.UserNodeQuota)
	if len(userIDs) == 0 {
		return result, nil
	}
	unique := make([]int64, 0, len(userIDs))
	seen := make(map[int64]bool, len(userIDs))
	for _, id := range userIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	if len(unique) == 0 {
		return result, nil
	}
	raw, err := json.Marshal(unique)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(nodeQuotaSelect+` WHERE unq.user_id IN (SELECT value FROM json_each(?)) ORDER BY unq.user_id, unq.node_id`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanNodeQuota(rows)
		if err != nil {
			return nil, err
		}
		result[item.UserID] = append(result[item.UserID], item)
	}
	return result, rows.Err()
}

func (s *Store) NodeAllocations(nodeID int64) (model.NodeAllocationsSummary, error) {
	n, err := s.GetNode(nodeID)
	if err != nil {
		return model.NodeAllocationsSummary{}, err
	}
	rows, err := s.Reader().Query(nodeQuotaSelect+` WHERE unq.node_id=? ORDER BY unq.id`, nodeID)
	if err != nil {
		return model.NodeAllocationsSummary{}, err
	}
	defer rows.Close()
	items := []model.UserNodeQuota{}
	userIDs := make([]int64, 0)
	for rows.Next() {
		q, err := scanNodeQuota(rows)
		if err != nil {
			return model.NodeAllocationsSummary{}, err
		}
		items = append(items, q)
		userIDs = append(userIDs, q.UserID)
	}
	if err := rows.Err(); err != nil {
		return model.NodeAllocationsSummary{}, err
	}
	usersByID, err := s.loadBareUsersByIDs(userIDs)
	if err != nil {
		return model.NodeAllocationsSummary{}, err
	}
	now := time.Now().Unix()
	summary := model.NodeAllocationsSummary{
		NodeID:           n.ID,
		NodeName:         n.Name,
		NodeTrafficLimit: n.TrafficLimit,
		NodeTrafficUsed:  n.TrafficUsed,
		NodeResetDay:     n.ResetDay,
		AllocatedUsers:   len(items),
		Items:            items,
	}
	for i := range items {
		u := usersByID[items[i].UserID]
		items[i].EffectiveStatus = model.NodeQuotaEffectiveStatus(u, items[i], now)
		if items[i].EffectiveStatus == model.MembershipStatusActive {
			summary.ActiveUsers++
		}
		if items[i].Enabled && (items[i].ExpireAt == 0 || items[i].ExpireAt > now) && u.Enabled {
			if items[i].TrafficLimit == 0 {
				summary.UnlimitedUsers++
			} else if summary.CommittedBytes <= math.MaxInt64-items[i].TrafficLimit {
				summary.CommittedBytes += items[i].TrafficLimit
			}
		}
	}
	if n.TrafficLimit > 0 {
		summary.RemainingBytes = n.TrafficLimit - summary.CommittedBytes
	}
	summary.Items = items
	return summary, nil
}

func replaceUserNodeQuotasTx(tx *sql.Tx, userID int64, inputs []NodeQuotaInput, nowTime time.Time) error {
	existingRows, err := tx.Query(`SELECT id, node_id, remark FROM user_node_quotas WHERE user_id=?`, userID)
	if err != nil {
		return err
	}
	type existingQuota struct {
		id     int64
		remark string
	}
	existing := make(map[int64]existingQuota)
	for existingRows.Next() {
		var id, nodeID int64
		var remark string
		if err := existingRows.Scan(&id, &nodeID, &remark); err != nil {
			existingRows.Close()
			return err
		}
		existing[nodeID] = existingQuota{id: id, remark: remark}
	}
	if err := existingRows.Err(); err != nil {
		existingRows.Close()
		return err
	}
	existingRows.Close()

	keep := make(map[int64]bool, len(inputs))
	for _, in := range inputs {
		keep[in.NodeID] = true
		enabled := true
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		if cur, ok := existing[in.NodeID]; ok {
			remark := cur.remark
			if in.Remark != nil {
				remark = strings.TrimSpace(*in.Remark)
			}
			if in.ResetTraffic {
				if _, err := tx.Exec(`UPDATE user_node_quotas SET enabled=?, traffic_limit=?, reset_day=?, expire_at=?, remark=?, traffic_used=0, upload_used=0, download_used=0, last_reset_at=?, updated_at=? WHERE id=?`,
					enabled, in.TrafficLimit, in.ResetDay, in.ExpireAt, remark, nowTime, nowTime, cur.id); err != nil {
					return err
				}
			} else {
				if _, err := tx.Exec(`UPDATE user_node_quotas SET enabled=?, traffic_limit=?, reset_day=?, expire_at=?, remark=?, updated_at=? WHERE id=?`,
					enabled, in.TrafficLimit, in.ResetDay, in.ExpireAt, remark, nowTime, cur.id); err != nil {
					return err
				}
			}
		} else {
			remark := ""
			if in.Remark != nil {
				remark = strings.TrimSpace(*in.Remark)
			}
			if _, err := tx.Exec(`INSERT INTO user_node_quotas(user_id,node_id,enabled,traffic_limit,traffic_used,upload_used,download_used,reset_day,last_reset_at,expire_at,remark,created_at,updated_at) VALUES(?,?,?,?,0,0,0,?,NULL,?,?,?,?)`,
				userID, in.NodeID, enabled, in.TrafficLimit, in.ResetDay, in.ExpireAt, remark, nowTime, nowTime); err != nil {
				return err
			}
		}
	}
	for nodeID, cur := range existing {
		if !keep[nodeID] {
			if _, err := tx.Exec(`DELETE FROM user_node_quotas WHERE id=?`, cur.id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) UpsertUserNodeQuota(userID, nodeID int64, in NodeQuotaInput, activity model.UserActivityLog) (model.UserNodeQuota, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return model.UserNodeQuota{}, err
	}
	defer tx.Rollback()

	nowTime := time.Now().UTC()
	now := nowTime.Unix()
	u, err := scanUser(tx.QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE id=?`, userID), false)
	if err != nil {
		return model.UserNodeQuota{}, err
	}
	n, err := scanNode(tx.QueryRow(`SELECT `+columns+` FROM nodes WHERE id=?`, nodeID))
	if err != nil {
		return model.UserNodeQuota{}, err
	}

	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	var existingID int64
	var existingRemark string
	err = tx.QueryRow(`SELECT id, remark FROM user_node_quotas WHERE user_id=? AND node_id=?`, userID, nodeID).Scan(&existingID, &existingRemark)
	if errors.Is(err, sql.ErrNoRows) {
		remark := ""
		if in.Remark != nil {
			remark = strings.TrimSpace(*in.Remark)
		}
		res, ierr := tx.Exec(`INSERT INTO user_node_quotas(user_id,node_id,enabled,traffic_limit,traffic_used,upload_used,download_used,reset_day,last_reset_at,expire_at,remark,created_at,updated_at) VALUES(?,?,?,?,0,0,0,?,NULL,?,?,?,?)`,
			userID, nodeID, enabled, in.TrafficLimit, in.ResetDay, in.ExpireAt, remark, nowTime, nowTime)
		if ierr != nil {
			return model.UserNodeQuota{}, ierr
		}
		existingID, err = res.LastInsertId()
		if err != nil {
			return model.UserNodeQuota{}, err
		}
		// If this user previously had default open personal access and no memberships,
		// switch them to per-node quota mode so they only access assigned nodes.
		if !u.PersonalAccessDisabled {
			var memCount int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM group_memberships WHERE user_id=? AND status<>'left'`, userID).Scan(&memCount); err != nil {
				return model.UserNodeQuota{}, err
			}
			if memCount == 0 && (u.Policy.Mode == "" || u.Policy.Mode == "all") && u.TrafficLimit == 0 {
				u.PersonalAccessDisabled = true
			}
		}
	} else if err != nil {
		return model.UserNodeQuota{}, err
	} else {
		remark := existingRemark
		if in.Remark != nil {
			remark = strings.TrimSpace(*in.Remark)
		}
		if in.ResetTraffic {
			if _, err := tx.Exec(`UPDATE user_node_quotas SET enabled=?, traffic_limit=?, reset_day=?, expire_at=?, remark=?, traffic_used=0, upload_used=0, download_used=0, last_reset_at=?, updated_at=? WHERE id=?`,
				enabled, in.TrafficLimit, in.ResetDay, in.ExpireAt, remark, nowTime, nowTime, existingID); err != nil {
				return model.UserNodeQuota{}, err
			}
		} else {
			if _, err := tx.Exec(`UPDATE user_node_quotas SET enabled=?, traffic_limit=?, reset_day=?, expire_at=?, remark=?, updated_at=? WHERE id=?`,
				enabled, in.TrafficLimit, in.ResetDay, in.ExpireAt, remark, nowTime, existingID); err != nil {
				return model.UserNodeQuota{}, err
			}
		}
	}

	if activity.Action != "" {
		detail := activity.Detail
		if detail == "" {
			detail = fmt.Sprintf("updated quota on node %s (%s)", n.Name, formatBytesShort(in.TrafficLimit))
		}
		if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at) VALUES(?,?,?,?,?,?,?,?)`,
			u.ID, u.Username, activity.Category, activity.Action, activity.Actor, activity.ClientIP, detail, now); err != nil {
			return model.UserNodeQuota{}, err
		}
	}
	if _, err := tx.Exec(`UPDATE users SET personal_access_disabled=?, updated_at=? WHERE id=?`, u.PersonalAccessDisabled, nextUpdatedAt(u.UpdatedAt), userID); err != nil {
		return model.UserNodeQuota{}, err
	}
	if err := syncUserEntitlementIntervalsTx(tx, userID, time.Now().UTC().UnixNano(), "node_quota_updated"); err != nil {
		return model.UserNodeQuota{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.UserNodeQuota{}, err
	}
	q, err := scanNodeQuota(s.Reader().QueryRow(nodeQuotaSelect+` WHERE unq.id=?`, existingID))
	if err == nil {
		q.EffectiveStatus = model.NodeQuotaEffectiveStatus(u, q, now)
	}
	return q, err
}

func (s *Store) DeleteUserNodeQuota(userID, nodeID int64, activity model.UserActivityLog) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	var username, nodeName string
	var updatedAt time.Time
	if err := tx.QueryRow(`SELECT u.username, u.updated_at, COALESCE(json_extract(n.config,'$.name'),'')
		FROM users u JOIN nodes n ON n.id=? WHERE u.id=?`, nodeID, userID).Scan(&username, &updatedAt, &nodeName); err != nil {
		return err
	}
	if err := affected(tx.Exec(`DELETE FROM user_node_quotas WHERE user_id=? AND node_id=?`, userID, nodeID)); err != nil {
		return err
	}
	if activity.Action != "" && username != "" {
		detail := activity.Detail
		if detail == "" {
			detail = fmt.Sprintf("removed quota on node %s", nodeName)
		}
		if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at) VALUES(?,?,?,?,?,?,?,?)`,
			userID, username, activity.Category, activity.Action, activity.Actor, activity.ClientIP, detail, now); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE users SET updated_at=? WHERE id=?`, nextUpdatedAt(updatedAt), userID); err != nil {
		return err
	}
	if err := syncUserEntitlementIntervalsTx(tx, userID, time.Now().UTC().UnixNano(), "node_quota_removed"); err != nil {
		return err
	}
	return tx.Commit()
}

func computeNodeQuotaRenewedExpiry(now, currentExpire int64, term string) (int64, error) {
	baseSec := now
	if currentExpire > baseSec {
		baseSec = currentExpire
	}
	base := time.Unix(baseSec, 0).UTC()
	var expiry time.Time
	switch term {
	case "plus30":
		expiry = base.AddDate(0, 0, 30)
	case "plus90":
		expiry = base.AddDate(0, 0, 90)
	case "plusYear":
		expiry = base.AddDate(1, 0, 0)
		if expiry.Month() != base.Month() {
			expiry = expiry.AddDate(0, 0, -1)
		}
	default:
		return 0, errors.New("invalid renewal term")
	}
	expireAt := expiry.Unix()
	if expireAt <= base.Unix() {
		return 0, errors.New("renewed expiry exceeds the supported range")
	}
	return expireAt, nil
}

func (s *Store) RenewUserNodeQuotas(
	userID int64,
	nodeIDs []int64,
	term string,
	explicitExpireAt *int64,
	now int64,
	activity model.UserActivityLog,
) (int, error) {
	tx, err := s.DB.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	nowTime := time.Now().UTC()
	u, err := scanUser(tx.QueryRow(`SELECT `+userCols+`,0,0,NULL FROM users WHERE id=?`, userID), false)
	if err != nil {
		return 0, err
	}
	rows, err := tx.Query(nodeQuotaSelect+` WHERE unq.user_id=? ORDER BY unq.node_id`, userID)
	if err != nil {
		return 0, err
	}
	var current []model.UserNodeQuota
	byNode := make(map[int64]model.UserNodeQuota)
	for rows.Next() {
		q, err := scanNodeQuota(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		current = append(current, q)
		byNode[q.NodeID] = q
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()

	var targets []model.UserNodeQuota
	if len(nodeIDs) > 0 {
		seen := make(map[int64]bool, len(nodeIDs))
		for _, nid := range nodeIDs {
			if seen[nid] {
				continue
			}
			seen[nid] = true
			q, ok := byNode[nid]
			if !ok {
				return 0, ErrNodeQuotaNotFound
			}
			targets = append(targets, q)
		}
	} else {
		for _, q := range current {
			if explicitExpireAt == nil && q.ExpireAt == 0 {
				continue
			}
			targets = append(targets, q)
		}
	}
	if len(targets) == 0 {
		return 0, nil
	}

	updatedCount := 0
	for _, cur := range targets {
		nextExp := int64(0)
		if explicitExpireAt != nil {
			nextExp = *explicitExpireAt
		} else {
			nextExp, err = computeNodeQuotaRenewedExpiry(now, cur.ExpireAt, term)
			if err != nil {
				return 0, err
			}
		}
		if _, err := tx.Exec(`UPDATE user_node_quotas SET expire_at=?, updated_at=? WHERE id=?`, nextExp, nowTime, cur.ID); err != nil {
			return 0, err
		}
		updatedCount++
	}
	if activity.Action != "" {
		if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at) VALUES(?,?,?,?,?,?,?,?)`,
			u.ID, u.Username, activity.Category, activity.Action, activity.Actor, activity.ClientIP, activity.Detail, now); err != nil {
			return 0, err
		}
	}
	if updatedCount > 0 {
		if _, err := tx.Exec(`UPDATE users SET updated_at=? WHERE id=?`, nextUpdatedAt(u.UpdatedAt), userID); err != nil {
			return 0, err
		}
	}
	if err := syncUserEntitlementIntervalsTx(tx, userID, time.Now().UTC().UnixNano(), "node_quota_renewed"); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return updatedCount, nil
}

type ExpiredNodeQuotaRecord struct {
	QuotaID  int64
	UserID   int64
	Username string
	NodeID   int64
	NodeName string
	ExpireAt int64
}

func (s *Store) ExpiredNodeQuotas(now int64) ([]ExpiredNodeQuotaRecord, error) {
	rows, err := s.Reader().Query(`
		SELECT unq.id, unq.user_id, u.username, unq.node_id, COALESCE(json_extract(n.config,'$.name'),''), unq.expire_at
		FROM user_node_quotas unq
		JOIN users u ON u.id = unq.user_id
		JOIN nodes n ON n.id = unq.node_id
		WHERE u.enabled = 1 AND unq.enabled = 1 AND unq.expire_at > 0 AND unq.expire_at <= ?
		ORDER BY unq.id`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExpiredNodeQuotaRecord
	for rows.Next() {
		var r ExpiredNodeQuotaRecord
		if err := rows.Scan(&r.QuotaID, &r.UserID, &r.Username, &r.NodeID, &r.NodeName, &r.ExpireAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func resetMonthlyNodeQuota(tx *sql.Tx, quotaID int64, cutoff time.Time) (quotaUsage, error) {
	var userID, nodeID, prevUsed int64
	var username, nodeName string
	if err := tx.QueryRow(`SELECT unq.user_id, unq.node_id, unq.traffic_used, COALESCE(u.username,''), COALESCE(json_extract(n.config,'$.name'),'')
		FROM user_node_quotas unq
		LEFT JOIN users u ON u.id = unq.user_id
		LEFT JOIN nodes n ON n.id = unq.node_id
		WHERE unq.id=?`, quotaID).Scan(&userID, &nodeID, &prevUsed, &username, &nodeName); err != nil {
		return quotaUsage{}, err
	}
	var used quotaUsage
	if err := tx.QueryRow(`SELECT coalesce(sum(billed_upload),0), coalesce(sum(billed_download),0)
		FROM traffic_ledger
		WHERE node_id=? AND user_id=? AND bucket_kind='node_quota'
		AND reconcile_status<>'pending_review' AND collected_at_ns>=?`,
		nodeID, userID, cutoff.UTC().UnixNano()).Scan(&used.up, &used.down); err != nil {
		return used, err
	}
	if used.up > math.MaxInt64-used.down {
		return used, errors.New("monthly traffic overflow")
	}
	_, err := tx.Exec(`UPDATE user_node_quotas SET last_reset_at=?, upload_used=?, download_used=?, traffic_used=? WHERE id=?`,
		cutoff.UTC(), used.up, used.down, used.up+used.down, quotaID)
	if err == nil && userID > 0 && username != "" {
		detail := fmt.Sprintf("monthly traffic reset for node %s (cycle %s, prev %s)", nodeName, cutoff.UTC().Format("2006-01-02"), formatBytesShort(prevUsed))
		_, _ = tx.Exec(
			`INSERT INTO user_activity_logs(user_id, username, category, action, actor, client_ip, detail, created_at)
			 VALUES(?,?,?,?,?,?,?,?)`,
			userID, username, "system", "monthly_reset", "system", "", detail, time.Now().Unix(),
		)
	}
	return used, err
}
