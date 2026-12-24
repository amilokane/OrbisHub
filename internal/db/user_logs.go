package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/model"
)

const userLogsSchema = `
CREATE TABLE IF NOT EXISTS user_activity_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL DEFAULT 0,
	username TEXT NOT NULL DEFAULT '',
	category TEXT NOT NULL DEFAULT 'admin',
	action TEXT NOT NULL,
	actor TEXT NOT NULL DEFAULT '',
	client_ip TEXT NOT NULL DEFAULT '',
	detail TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_user_activity_created ON user_activity_logs(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_user_activity_user ON user_activity_logs(user_id, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_user_activity_cat ON user_activity_logs(category, created_at DESC);

CREATE TABLE IF NOT EXISTS user_access_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL DEFAULT 0,
	username TEXT NOT NULL DEFAULT '',
	node_id INTEGER NOT NULL DEFAULT 0,
	node_name TEXT NOT NULL DEFAULT '',
	inbound_id INTEGER NOT NULL DEFAULT 0,
	inbound_name TEXT NOT NULL DEFAULT '',
	kernel_type TEXT NOT NULL DEFAULT '',
	protocol TEXT NOT NULL DEFAULT '',
	network TEXT NOT NULL DEFAULT 'tcp',
	source_ip TEXT NOT NULL DEFAULT '',
	target_host TEXT NOT NULL,
	target_port INTEGER NOT NULL DEFAULT 0,
	outbound TEXT NOT NULL DEFAULT '',
	hit_count INTEGER NOT NULL DEFAULT 1,
	occurred_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_user_access_time ON user_access_logs(occurred_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_user_access_user ON user_access_logs(user_id, occurred_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_user_access_node ON user_access_logs(node_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_user_access_target ON user_access_logs(target_host);
`

func (s *Store) AddUserActivityLog(entry model.UserActivityLog) error {
	if entry.CreatedAt == 0 {
		entry.CreatedAt = time.Now().Unix()
	}
	if entry.Category == "" {
		entry.Category = "admin"
	}
	_, err := s.DB.Exec(
		`INSERT INTO user_activity_logs(user_id, username, category, action, actor, client_ip, detail, created_at)
		 VALUES(?,?,?,?,?,?,?,?)`,
		entry.UserID, entry.Username, entry.Category, entry.Action, entry.Actor, entry.ClientIP, entry.Detail, entry.CreatedAt,
	)
	return err
}

// Lists fetch one extra row for pagination. Exports stream one SQLite
// snapshot directly to the encoder, optionally honoring a caller's limit.
func logRowLimit(limit int, export, all bool) int {
	if !export {
		return limit + 1
	}
	if all {
		return -1
	}
	return limit
}

type ActivityCursor struct {
	CreatedAt int64
	ID        int64
	UID       string
}

type UserActivityLogFilter struct {
	All      bool
	Visit    func(model.UserActivityLog) error
	Before   *ActivityCursor
	UserID   int64
	Category string // "", "admin", "sub", "system"
	Action   string
	Query    string
	Since    int64
	Limit    int
	Offset   int
}

type UserActivitySummary struct {
	All          int   `json:"all"`
	Admin        int   `json:"admin"`
	Sub          int   `json:"sub"`
	System       int   `json:"system"`
	Risk         int   `json:"risk"`
	UniqueActors int   `json:"unique_actors"`
	UniqueSubIPs int   `json:"unique_sub_ips"`
	Buckets      []int `json:"buckets,omitempty"`
}

type UserActivityLogResult struct {
	Total   int                     `json:"total"`
	HasMore bool                    `json:"has_more"`
	Summary *UserActivitySummary    `json:"summary,omitempty"`
	Items   []model.UserActivityLog `json:"items"`
}

const riskActivityActionsSQL = `('ip_burst','quota_exhausted','delete','reset_credentials','disable','quota_warn')`

func queryUserActivitySummary(tx *sql.Tx, filter UserActivityLogFilter) (*UserActivitySummary, error) {
	sum := &UserActivitySummary{Buckets: make([]int, 7)}
	hasQuery := strings.TrimSpace(filter.Query) != ""
	actFilter := strings.TrimSpace(filter.Action)

	var actWhere []string
	var actArgs []any
	if filter.UserID > 0 {
		actWhere = append(actWhere, `a.user_id = ?`)
		actArgs = append(actArgs, filter.UserID)
	}
	if actFilter != "" {
		actWhere = append(actWhere, `a.action = ?`)
		actArgs = append(actArgs, actFilter)
	}
	if filter.Since > 0 {
		actWhere = append(actWhere, `a.created_at >= ?`)
		actArgs = append(actArgs, filter.Since)
	}
	if hasQuery {
		like := "%" + escapeLike(strings.TrimSpace(filter.Query)) + "%"
		actWhere = append(actWhere, `(COALESCE(NULLIF(u.username,''), a.username) LIKE ? ESCAPE '\' OR a.actor LIKE ? ESCAPE '\' OR a.action LIKE ? ESCAPE '\' OR a.client_ip LIKE ? ESCAPE '\' OR a.detail LIKE ? ESCAPE '\')`)
		actArgs = append(actArgs, like, like, like, like, like)
	}
	actJoin := ""
	if hasQuery {
		actJoin = ` LEFT JOIN users u ON u.id = a.user_id`
	}
	actWhereSQL := ""
	if len(actWhere) > 0 {
		actWhereSQL = ` WHERE ` + strings.Join(actWhere, " AND ")
	}
	var actSub int
	if err := tx.QueryRow(
		`SELECT
			COALESCE(SUM(CASE WHEN a.category = 'admin' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.category = 'sub' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.category = 'system' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN a.action IN `+riskActivityActionsSQL+` THEN 1 ELSE 0 END), 0),
			COUNT(DISTINCT CASE WHEN a.category = 'admin' AND a.actor <> '' THEN a.actor END)
		 FROM user_activity_logs a`+actJoin+actWhereSQL,
		actArgs...,
	).Scan(&sum.Admin, &actSub, &sum.System, &sum.Risk, &sum.UniqueActors); err != nil {
		return nil, err
	}
	sum.Sub = actSub

	var subWhere []string
	var subArgs []any
	includeSub := actFilter == "" || actFilter == "pull"
	if includeSub {
		if filter.UserID > 0 {
			subWhere = append(subWhere, `p.user_id = ?`)
			subArgs = append(subArgs, filter.UserID)
		}
		if filter.Since > 0 {
			subWhere = append(subWhere, `p.pulled_at >= ?`)
			subArgs = append(subArgs, filter.Since)
		}
		if hasQuery {
			like := "%" + escapeLike(strings.TrimSpace(filter.Query)) + "%"
			subWhere = append(subWhere, `(COALESCE(u.username,'') LIKE ? ESCAPE '\' OR p.client_ip LIKE ? ESCAPE '\' OR p.user_agent LIKE ? ESCAPE '\' OR p.format LIKE ? ESCAPE '\')`)
			subArgs = append(subArgs, like, like, like, like)
		}
		subJoin := ""
		if hasQuery {
			subJoin = ` LEFT JOIN users u ON u.id = p.user_id`
		}
		subWhereSQL := ""
		if len(subWhere) > 0 {
			subWhereSQL = ` WHERE ` + strings.Join(subWhere, " AND ")
		}
		var pullCount int
		if err := tx.QueryRow(
			`SELECT COUNT(*), COUNT(DISTINCT CASE WHEN p.client_ip <> '' THEN p.client_ip END)
			 FROM sub_pull_logs p`+subJoin+subWhereSQL,
			subArgs...,
		).Scan(&pullCount, &sum.UniqueSubIPs); err != nil {
			return nil, err
		}
		sum.Sub += pullCount
	}
	sum.All = sum.Admin + sum.Sub + sum.System

	// 7 equal time buckets for the subtle header sparkline.
	now := time.Now().Unix()
	start := filter.Since
	if start <= 0 || start >= now {
		start = now - 7*86400
	}
	span := max(now-start, 7)
	bucketWidth := max((span+6)/7, 1)

	addBuckets := func(query string, args []any) error {
		rows, err := tx.Query(query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var idx, cnt int
			if err := rows.Scan(&idx, &cnt); err != nil {
				return err
			}
			if idx < 0 {
				idx = 0
			} else if idx > 6 {
				idx = 6
			}
			sum.Buckets[idx] += cnt
		}
		return rows.Err()
	}

	actBucketWhere := append([]string{}, actWhere...)
	actBucketArgs := append([]any{start, bucketWidth}, actArgs...)
	if filter.Since <= 0 {
		actBucketWhere = append(actBucketWhere, `a.created_at >= ?`)
		actBucketArgs = append(actBucketArgs, start)
	}
	if err := addBuckets(
		`SELECT CAST((a.created_at - ?) / ? AS INTEGER) AS b, COUNT(*)
		 FROM user_activity_logs a`+actJoin+` WHERE `+strings.Join(actBucketWhere, " AND ")+` GROUP BY b`,
		actBucketArgs,
	); err != nil {
		return nil, err
	}
	if includeSub {
		subJoin := ""
		if hasQuery {
			subJoin = ` LEFT JOIN users u ON u.id = p.user_id`
		}
		subBucketWhere := append([]string{}, subWhere...)
		subBucketArgs := append([]any{start, bucketWidth}, subArgs...)
		if filter.Since <= 0 {
			subBucketWhere = append(subBucketWhere, `p.pulled_at >= ?`)
			subBucketArgs = append(subBucketArgs, start)
		}
		if err := addBuckets(
			`SELECT CAST((p.pulled_at - ?) / ? AS INTEGER) AS b, COUNT(*)
			 FROM sub_pull_logs p`+subJoin+` WHERE `+strings.Join(subBucketWhere, " AND ")+` GROUP BY b`,
			subBucketArgs,
		); err != nil {
			return nil, err
		}
	}

	return sum, nil
}

func (s *Store) QueryUserActivityLogs(filter UserActivityLogFilter, maxLimit int) (UserActivityLogResult, error) {
	if maxLimit <= 0 {
		maxLimit = 200
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	offset := max(filter.Offset, 0)

	cat := strings.TrimSpace(filter.Category)
	includeAct := cat == "" || cat == "admin" || cat == "system" || cat == "sub" || cat == "risk"
	includeSub := cat == "" || cat == "sub"

	var parts []string
	var countParts []string
	var args []any
	hasQuery := strings.TrimSpace(filter.Query) != ""

	if includeAct {
		var w []string
		if filter.UserID > 0 {
			w = append(w, `a.user_id = ?`)
			args = append(args, filter.UserID)
		}
		if cat == "risk" {
			w = append(w, `a.action IN `+riskActivityActionsSQL)
		} else if cat != "" {
			w = append(w, `a.category = ?`)
			args = append(args, cat)
		}
		if act := strings.TrimSpace(filter.Action); act != "" {
			w = append(w, `a.action = ?`)
			args = append(args, act)
		}
		if filter.Since > 0 {
			w = append(w, `a.created_at >= ?`)
			args = append(args, filter.Since)
		}
		if q := strings.TrimSpace(filter.Query); q != "" {
			like := "%" + escapeLike(q) + "%"
			w = append(w, `(COALESCE(NULLIF(u.username,''), a.username) LIKE ? ESCAPE '\' OR a.actor LIKE ? ESCAPE '\' OR a.action LIKE ? ESCAPE '\' OR a.client_ip LIKE ? ESCAPE '\' OR a.detail LIKE ? ESCAPE '\')`)
			args = append(args, like, like, like, like, like)
		}
		whereSQL := ""
		if len(w) > 0 {
			whereSQL = ` WHERE ` + strings.Join(w, " AND ")
		}
		stmt := `SELECT ('act:' || a.id) AS uid, a.id, a.user_id,
			COALESCE(NULLIF(u.username,''), a.username) AS username,
			a.category, a.action, a.actor, a.client_ip, a.detail,
			'' AS user_agent, '' AS format, 0 AS endpoint_count, a.created_at
			FROM user_activity_logs a
			LEFT JOIN users u ON u.id = a.user_id` + whereSQL
		parts = append(parts, stmt)
		cJoin := ""
		if hasQuery {
			cJoin = ` LEFT JOIN users u ON u.id = a.user_id`
		}
		countParts = append(countParts, `SELECT COUNT(*) AS n FROM user_activity_logs a`+cJoin+whereSQL)
	}

	if includeSub {
		act := strings.TrimSpace(filter.Action)
		if act == "" || act == "pull" {
			var w []string
			if filter.UserID > 0 {
				w = append(w, `p.user_id = ?`)
				args = append(args, filter.UserID)
			}
			if filter.Since > 0 {
				w = append(w, `p.pulled_at >= ?`)
				args = append(args, filter.Since)
			}
			if q := strings.TrimSpace(filter.Query); q != "" {
				like := "%" + escapeLike(q) + "%"
				w = append(w, `(COALESCE(u.username,'') LIKE ? ESCAPE '\' OR p.client_ip LIKE ? ESCAPE '\' OR p.user_agent LIKE ? ESCAPE '\' OR p.format LIKE ? ESCAPE '\')`)
				args = append(args, like, like, like, like)
			}
			whereSQL := ""
			if len(w) > 0 {
				whereSQL = ` WHERE ` + strings.Join(w, " AND ")
			}
			stmt := `SELECT ('sub:' || p.id) AS uid, p.id, p.user_id,
				COALESCE(u.username, '') AS username,
				'sub' AS category, 'pull' AS action, '' AS actor, p.client_ip,
				'' AS detail, p.user_agent, p.format, p.endpoint_count, p.pulled_at AS created_at
				FROM sub_pull_logs p
				LEFT JOIN users u ON u.id = p.user_id` + whereSQL
			parts = append(parts, stmt)
			cJoin := ""
			if hasQuery {
				cJoin = ` LEFT JOIN users u ON u.id = p.user_id`
			}
			countParts = append(countParts, `SELECT COUNT(*) AS n FROM sub_pull_logs p`+cJoin+whereSQL)
		}
	}

	out := UserActivityLogResult{Items: []model.UserActivityLog{}}
	if len(parts) == 0 {
		return out, nil
	}

	// Counts, summary buckets and the page must see the same committed logs.
	tx, err := s.Reader().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if filter.Before == nil && filter.Visit == nil {
		countSQL := `SELECT COALESCE(SUM(n), 0) FROM (` + strings.Join(countParts, " UNION ALL ") + `)`
		if err := tx.QueryRow(countSQL, args...).Scan(&out.Total); err != nil {
			return out, err
		}
		summary, err := queryUserActivitySummary(tx, filter)
		if err != nil {
			return out, err
		}
		out.Summary = summary
	}
	unionSQL := strings.Join(parts, " UNION ALL ")

	cursor := ""
	if before := filter.Before; before != nil {
		cursor = " WHERE (created_at,id,uid)<(?,?,?)"
		args = append(args, before.CreatedAt, before.ID, before.UID)
	}
	queryArgs := append(args, logRowLimit(limit, filter.Visit != nil, filter.All), offset)
	rows, err := tx.Query(
		`SELECT uid, id, user_id, username, category, action, actor, client_ip, detail, user_agent, format, endpoint_count, created_at
		 FROM (`+unionSQL+`)`+cursor+`
		 ORDER BY created_at DESC, id DESC, uid DESC
		 LIMIT ? OFFSET ?`,
		queryArgs...,
	)
	if err != nil {
		return out, err
	}
	defer rows.Close()

	for rows.Next() {
		var item model.UserActivityLog
		if err := rows.Scan(
			&item.UID, &item.ID, &item.UserID, &item.Username,
			&item.Category, &item.Action, &item.Actor, &item.ClientIP,
			&item.Detail, &item.UserAgent, &item.Format, &item.EndpointCount, &item.CreatedAt,
		); err != nil {
			return out, err
		}
		if filter.Visit != nil {
			if err := filter.Visit(item); err != nil {
				return out, err
			}
		} else if len(out.Items) < limit {
			out.Items = append(out.Items, item)
		} else {
			out.HasMore = true
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

type AccessLogInsert struct {
	KernelType     string
	InboundTag     string
	UserID         int64
	UserIdentifier string
	Protocol       string
	Network        string
	SourceIP       string
	TargetHost     string
	TargetPort     int
	Outbound       string
	HitCount       int
	OccurredAt     int64
}

var ErrAccessBatchReplay = errors.New("access batch already recorded")

func (s *Store) RecordUserAccessLogs(nodeID int64, entries []AccessLogInsert) error {
	return s.RecordAccessBatch(nodeID, "", entries)
}

func (s *Store) RecordAccessBatch(nodeID int64, batchID string, entries []AccessLogInsert) error {
	if len(entries) == 0 {
		return nil
	}
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// One in-flight batch per node. Commit its receipt atomically with the rows.
	if batchID != "" {
		res, err := tx.Exec(`INSERT INTO access_log_receipts(node_id,batch_id) VALUES(?,?)
 ON CONFLICT(node_id) DO UPDATE SET batch_id=excluded.batch_id WHERE batch_id<>excluded.batch_id`, nodeID, batchID)
		if err != nil {
			return err
		}
		changed, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if changed == 0 {
			return ErrAccessBatchReplay
		}
	}
	var nodeName string
	_ = tx.QueryRow(`SELECT COALESCE(json_extract(config,'$.name'),'') FROM nodes WHERE id=?`, nodeID).Scan(&nodeName)

	type inboundInfo struct {
		id       int64
		name     string
		protocol string
	}
	inbounds := map[int64]inboundInfo{}
	inRows, err := tx.Query(`SELECT id, name, protocol FROM inbounds WHERE node_id=?`, nodeID)
	if err != nil {
		return err
	}
	for inRows.Next() {
		var info inboundInfo
		if err := inRows.Scan(&info.id, &info.name, &info.protocol); err != nil {
			inRows.Close()
			return err
		}
		inbounds[info.id] = info
	}
	if err := inRows.Err(); err != nil {
		inRows.Close()
		return err
	}
	inRows.Close()

	wantIDs := map[int64]bool{}
	wantNames := map[string]bool{}
	for _, e := range entries {
		if e.UserID > 0 {
			wantIDs[e.UserID] = true
		}
		if e.UserIdentifier != "" {
			if rawID, ok := strings.CutPrefix(e.UserIdentifier, model.DefaultAccountStatsPrefix); ok {
				if parsed, err := strconv.ParseInt(rawID, 10, 64); err == nil && parsed > 0 {
					wantIDs[parsed] = true
				}
			}
			wantNames[e.UserIdentifier] = true
		}
	}
	userByID := make(map[int64]string, len(wantIDs))
	userByName := make(map[string]int64, len(wantNames))
	if len(wantIDs) > 0 || len(wantNames) > 0 {
		var conds []string
		var uArgs []any
		if len(wantIDs) > 0 {
			marks := strings.TrimSuffix(strings.Repeat("?,", len(wantIDs)), ",")
			conds = append(conds, `id IN (`+marks+`)`)
			for id := range wantIDs {
				uArgs = append(uArgs, id)
			}
		}
		if len(wantNames) > 0 {
			marks := strings.TrimSuffix(strings.Repeat("?,", len(wantNames)), ",")
			conds = append(conds, `username IN (`+marks+`)`)
			for name := range wantNames {
				uArgs = append(uArgs, name)
			}
		}
		uRows, err := tx.Query(`SELECT id, username FROM users WHERE `+strings.Join(conds, " OR "), uArgs...)
		if err != nil {
			return err
		}
		for uRows.Next() {
			var uid int64
			var uname string
			if err := uRows.Scan(&uid, &uname); err != nil {
				uRows.Close()
				return err
			}
			userByID[uid] = uname
			userByName[uname] = uid
		}
		if err := uRows.Err(); err != nil {
			uRows.Close()
			return err
		}
		uRows.Close()
	}

	stmt, err := tx.Prepare(`INSERT INTO user_access_logs(
		user_id, username, node_id, node_name, inbound_id, inbound_name,
		kernel_type, protocol, network, source_ip, target_host, target_port,
		outbound, hit_count, occurred_at
	) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().Unix()
	for i := range entries {
		e := entries[i]
		targetHost := strings.TrimSpace(e.TargetHost)
		if targetHost == "" {
			continue
		}
		if len(targetHost) > 255 {
			targetHost = targetHost[:255]
		}
		targetHost = strings.ToValidUTF8(targetHost, "")
		e.SourceIP = strings.ToValidUTF8(strings.TrimSpace(e.SourceIP), "")
		e.Outbound = strings.ToValidUTF8(strings.TrimSpace(e.Outbound), "")
		uid := e.UserID
		uname := ""
		if uid > 0 {
			uname = userByID[uid]
		}
		if uname == "" && e.UserIdentifier != "" {
			ident := e.UserIdentifier
			if rawID, ok := strings.CutPrefix(ident, model.DefaultAccountStatsPrefix); ok {
				if parsed, err := strconv.ParseInt(rawID, 10, 64); err == nil && parsed > 0 {
					uid = parsed
					uname = userByID[uid]
				}
			}
			if uname == "" {
				if mappedID, ok := userByName[ident]; ok {
					uid = mappedID
					uname = ident
				} else {
					uname = ident
				}
			}
		}
		if uid > 0 {
			entries[i].UserID = uid
		}
		if uid == 0 && uname == "" {
			continue
		}
		if uname == "" && uid > 0 {
			uname = fmt.Sprintf("#%d", uid)
		}

		var inboundID int64
		if rawIn, ok := strings.CutPrefix(e.InboundTag, "in-"); ok {
			inboundID, _ = strconv.ParseInt(rawIn, 10, 64)
		}
		inboundName := e.InboundTag
		proto := strings.TrimSpace(e.Protocol)
		if info, ok := inbounds[inboundID]; ok {
			if info.name != "" {
				inboundName = info.name
			}
			if proto == "" {
				proto = info.protocol
			}
		}

		netType := strings.ToLower(strings.TrimSpace(e.Network))
		if netType != "udp" {
			netType = "tcp"
		}
		hits := max(e.HitCount, 1)
		occ := e.OccurredAt
		if occ <= 0 {
			occ = now
		}
		srcIP := strings.TrimSpace(e.SourceIP)
		if len(srcIP) > 64 {
			srcIP = srcIP[:64]
		}
		outbound := strings.TrimSpace(e.Outbound)
		if len(outbound) > 64 {
			outbound = outbound[:64]
		}
		port := max(0, min(e.TargetPort, 65535))

		if _, err := stmt.Exec(
			uid, uname, nodeID, nodeName, inboundID, inboundName,
			strings.TrimSpace(e.KernelType), proto, netType, srcIP, targetHost, port,
			outbound, hits, occ,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type UserAccessLogFilter struct {
	All           bool
	Visit         func(model.UserAccessLog) error
	UserID        int64
	NodeID        int64
	Network       string // "", "tcp", "udp"
	Outbound      string
	OutboundGroup string // "", "direct", "unlock", "relay", "block"
	Query         string
	Since         int64
	BeforeID      int64
	SkipTotals    bool
	Limit         int
}

type AccessOutboundSummary struct {
	AllRows    int `json:"all_rows"`
	DirectRows int `json:"direct_rows"`
	UnlockRows int `json:"unlock_rows"`
	RelayRows  int `json:"relay_rows"`
	BlockRows  int `json:"block_rows"`
	DirectHits int `json:"direct_hits"`
	UnlockHits int `json:"unlock_hits"`
	RelayHits  int `json:"relay_hits"`
	BlockHits  int `json:"block_hits"`
}

type UserAccessLogResult struct {
	TotalConnections int                    `json:"total_connections"`
	TCPConnections   int                    `json:"tcp_connections"`
	UniqueTargets    int                    `json:"unique_targets"`
	UniqueSourceIPs  int                    `json:"unique_source_ips"`
	TopTarget        string                 `json:"top_target,omitempty"`
	OutboundSummary  *AccessOutboundSummary `json:"outbound_summary,omitempty"`
	HasMore          bool                   `json:"has_more"`
	Items            []model.UserAccessLog  `json:"items"`
}

func outboundGroupClause(group string) string {
	switch group {
	case "direct":
		return `(a.outbound = '' OR LOWER(a.outbound) = 'direct')`
	case "block":
		return `LOWER(a.outbound) IN ('block', 'reject')`
	case "unlock":
		return `LOWER(a.outbound) LIKE 'unlock%'`
	case "relay":
		return `LOWER(a.outbound) LIKE 'relay%'`
	default:
		return ""
	}
}

func (s *Store) QueryUserAccessLogs(filter UserAccessLogFilter, maxLimit int) (UserAccessLogResult, error) {
	if maxLimit <= 0 {
		maxLimit = 200
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > maxLimit {
		limit = maxLimit
	}

	var preOutboundWhere []string
	var preOutboundArgs []any
	if filter.UserID > 0 {
		preOutboundWhere = append(preOutboundWhere, `a.user_id = ?`)
		preOutboundArgs = append(preOutboundArgs, filter.UserID)
	}
	if filter.NodeID > 0 {
		preOutboundWhere = append(preOutboundWhere, `a.node_id = ?`)
		preOutboundArgs = append(preOutboundArgs, filter.NodeID)
	}
	if netType := strings.ToLower(strings.TrimSpace(filter.Network)); netType == "tcp" || netType == "udp" {
		preOutboundWhere = append(preOutboundWhere, `a.network = ?`)
		preOutboundArgs = append(preOutboundArgs, netType)
	}
	if outb := strings.TrimSpace(filter.Outbound); outb != "" {
		preOutboundWhere = append(preOutboundWhere, `a.outbound = ?`)
		preOutboundArgs = append(preOutboundArgs, outb)
	}
	if filter.Since > 0 {
		preOutboundWhere = append(preOutboundWhere, `a.occurred_at >= ?`)
		preOutboundArgs = append(preOutboundArgs, filter.Since)
	}
	hasQuery := strings.TrimSpace(filter.Query) != ""
	if hasQuery {
		like := "%" + escapeLike(strings.TrimSpace(filter.Query)) + "%"
		preOutboundWhere = append(preOutboundWhere, `(COALESCE(NULLIF(u.username,''), a.username) LIKE ? ESCAPE '\' OR a.target_host LIKE ? ESCAPE '\' OR a.source_ip LIKE ? ESCAPE '\' OR a.node_name LIKE ? ESCAPE '\' OR a.inbound_name LIKE ? ESCAPE '\' OR a.outbound LIKE ? ESCAPE '\' OR a.protocol LIKE ? ESCAPE '\')`)
		preOutboundArgs = append(preOutboundArgs, like, like, like, like, like, like, like)
	}

	baseWhere := append([]string{}, preOutboundWhere...)
	baseArgs := append([]any{}, preOutboundArgs...)
	if grpClause := outboundGroupClause(strings.ToLower(strings.TrimSpace(filter.OutboundGroup))); grpClause != "" {
		baseWhere = append(baseWhere, grpClause)
	}

	out := UserAccessLogResult{Items: []model.UserAccessLog{}}
	baseClause := ""
	if len(baseWhere) > 0 {
		baseClause = ` WHERE ` + strings.Join(baseWhere, " AND ")
	}
	preClause := ""
	if len(preOutboundWhere) > 0 {
		preClause = ` WHERE ` + strings.Join(preOutboundWhere, " AND ")
	}
	// An Agent may commit a batch between any two reads of this page.
	tx, err := s.Reader().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	// Skip full-range aggregate scans when cursor-paginating subsequent pages.
	if filter.BeforeID == 0 && !filter.SkipTotals && filter.Visit == nil {
		aggJoin := ""
		if hasQuery {
			aggJoin = ` LEFT JOIN users u ON u.id = a.user_id`
		}
		if err := tx.QueryRow(
			`SELECT COALESCE(SUM(a.hit_count), 0),
			        COALESCE(SUM(CASE WHEN a.network = 'tcp' THEN a.hit_count ELSE 0 END), 0),
			        COUNT(DISTINCT a.target_host),
			        COUNT(DISTINCT CASE WHEN a.source_ip <> '' THEN a.source_ip END)
			 FROM user_access_logs a`+aggJoin+baseClause,
			baseArgs...,
		).Scan(&out.TotalConnections, &out.TCPConnections, &out.UniqueTargets, &out.UniqueSourceIPs); err != nil {
			return out, err
		}
		if err := tx.QueryRow(
			`SELECT a.target_host
			 FROM user_access_logs a`+aggJoin+baseClause+`
			 GROUP BY a.target_host
			 ORDER BY SUM(a.hit_count) DESC
			 LIMIT 1`,
			baseArgs...,
		).Scan(&out.TopTarget); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}

		ob := &AccessOutboundSummary{}
		if err := tx.QueryRow(
			`SELECT COUNT(*),
			        COALESCE(SUM(CASE WHEN a.outbound = '' OR LOWER(a.outbound) = 'direct' THEN 1 ELSE 0 END), 0),
			        COALESCE(SUM(CASE WHEN LOWER(a.outbound) LIKE 'unlock%' THEN 1 ELSE 0 END), 0),
			        COALESCE(SUM(CASE WHEN LOWER(a.outbound) LIKE 'relay%' THEN 1 ELSE 0 END), 0),
			        COALESCE(SUM(CASE WHEN LOWER(a.outbound) IN ('block','reject') THEN 1 ELSE 0 END), 0),
			        COALESCE(SUM(CASE WHEN a.outbound = '' OR LOWER(a.outbound) = 'direct' THEN a.hit_count ELSE 0 END), 0),
			        COALESCE(SUM(CASE WHEN LOWER(a.outbound) LIKE 'unlock%' THEN a.hit_count ELSE 0 END), 0),
			        COALESCE(SUM(CASE WHEN LOWER(a.outbound) LIKE 'relay%' THEN a.hit_count ELSE 0 END), 0),
			        COALESCE(SUM(CASE WHEN LOWER(a.outbound) IN ('block','reject') THEN a.hit_count ELSE 0 END), 0)
			 FROM user_access_logs a`+aggJoin+preClause,
			preOutboundArgs...,
		).Scan(
			&ob.AllRows,
			&ob.DirectRows, &ob.UnlockRows, &ob.RelayRows, &ob.BlockRows,
			&ob.DirectHits, &ob.UnlockHits, &ob.RelayHits, &ob.BlockHits,
		); err != nil {
			return out, err
		}
		out.OutboundSummary = ob
	}

	pageWhere := append([]string{}, baseWhere...)
	pageArgs := append([]any{}, baseArgs...)
	if filter.BeforeID > 0 {
		pageWhere = append(pageWhere, `a.id < ?`)
		pageArgs = append(pageArgs, filter.BeforeID)
	}
	pageClause := ""
	if len(pageWhere) > 0 {
		pageClause = ` WHERE ` + strings.Join(pageWhere, " AND ")
	}
	pageArgs = append(pageArgs, logRowLimit(limit, filter.Visit != nil, filter.All))

	rows, err := tx.Query(
		`SELECT a.id, a.user_id, COALESCE(NULLIF(u.username,''), a.username),
		        a.node_id, a.node_name, a.inbound_id, a.inbound_name,
		        a.kernel_type, a.protocol, a.network, a.source_ip,
		        a.target_host, a.target_port, a.outbound, a.hit_count, a.occurred_at
		 FROM user_access_logs a
		 LEFT JOIN users u ON u.id = a.user_id`+pageClause+`
		 ORDER BY a.id DESC LIMIT ?`,
		pageArgs...,
	)
	if err != nil {
		return out, err
	}
	defer rows.Close()

	for rows.Next() {
		var item model.UserAccessLog
		if err := rows.Scan(
			&item.ID, &item.UserID, &item.Username,
			&item.NodeID, &item.NodeName, &item.InboundID, &item.InboundName,
			&item.KernelType, &item.Protocol, &item.Network, &item.SourceIP,
			&item.TargetHost, &item.TargetPort, &item.Outbound, &item.HitCount, &item.OccurredAt,
		); err != nil {
			return out, err
		}
		if filter.Visit != nil {
			if err := filter.Visit(item); err != nil {
				return out, err
			}
		} else if len(out.Items) < limit {
			out.Items = append(out.Items, item)
		} else {
			out.HasMore = true
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func (s *Store) PruneUserActivityLogs(beforeUnix int64) error {
	_, err := s.DB.Exec(`DELETE FROM user_activity_logs WHERE created_at < ?`, beforeUnix)
	return err
}

func (s *Store) PruneUserAccessLogs(beforeUnix int64, maxRows int) error {
	if _, err := s.DB.Exec(`DELETE FROM user_access_logs WHERE occurred_at < ?`, beforeUnix); err != nil {
		return err
	}
	if maxRows > 0 {
		_, err := s.DB.Exec(
			`DELETE FROM user_access_logs WHERE id <= (
				SELECT id FROM user_access_logs ORDER BY id DESC LIMIT 1 OFFSET ?
			)`,
			maxRows,
		)
		return err
	}
	return nil
}
