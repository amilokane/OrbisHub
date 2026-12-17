package db

import (
	"database/sql"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"math"
	"strconv"
	"strings"
	"time"
)

type Crossing struct {
	Node          bool
	Users         []string
	UserIDs       []int64
	QuotaRestored bool
}

func (s *Store) BookTraffic(node int64, entries []p.TrafficReportPayload, now time.Time) (cross Crossing, err error) {
	return s.bookTraffic(node, "", 0, entries, now)
}
func (s *Store) BookBatch(node int64, batch p.TrafficBatchPayload, now time.Time) (Crossing, error) {
	if _, err := uuid.Parse(batch.Stream); err != nil || batch.Sequence <= 0 || len(batch.Entries) == 0 {
		return Crossing{}, errors.New("invalid traffic batch")
	}
	return s.bookTraffic(node, batch.Stream, batch.Sequence, batch.Entries, now)
}
func (s *Store) bookTraffic(node int64, stream string, sequence int64, entries []p.TrafficReportPayload, now time.Time) (cross Crossing, err error) {
	tx, e := s.DB.Begin()
	if e != nil {
		return cross, e
	}
	defer tx.Rollback()
	if stream != "" {
		res, err := tx.Exec(`INSERT INTO traffic_streams(node_id,stream,sequence) VALUES(?,?,?) ON CONFLICT(node_id,stream) DO UPDATE SET sequence=excluded.sequence WHERE sequence < excluded.sequence`, node, stream, sequence)
		if err != nil {
			return cross, err
		}
		changed, err := res.RowsAffected()
		if err != nil || changed == 0 {
			return cross, err
		}
	}
	n, e := scanNode(tx.QueryRow(`SELECT `+columns+` FROM nodes WHERE id=?`, node))
	if e != nil {
		return cross, e
	}
	m := n.TrafficMultiplier
	if m <= 0 {
		m = 1
	}
	nodeReset := nodeTrafficReset(n)
	if boundary := monthlyBoundary(now, n.ResetDay); boundary.After(nodeReset) && n.CreatedAt.Before(boundary) {
		used, err := resetMonthlyAccount(tx, true, n.ID, boundary)
		if err != nil {
			return cross, err
		}
		cross.QuotaRestored = n.TrafficLimit > 0 && n.TrafficUsed >= n.TrafficLimit && used.up+used.down < n.TrafficLimit
		n.UploadUsed, n.DownloadUsed, n.TrafficUsed = used.up, used.down, used.up+used.down
		nodeReset = boundary
	}
	// Preload valid inbound IDs for this node once per batch.
	inboundExists := make(map[int64]bool)
	if rows, err := tx.Query(`SELECT id FROM inbounds WHERE node_id=?`, node); err != nil {
		return cross, err
	} else {
		for rows.Next() {
			var inID int64
			if err := rows.Scan(&inID); err != nil {
				rows.Close()
				return cross, err
			}
			inboundExists[inID] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return cross, err
		}
		rows.Close()
	}

	type userTrafficState struct {
		id        int64
		username  string
		used      int64
		limit     int64
		userReset *time.Time
		created   time.Time
		day       int
		deltaUp   int64
		deltaDown int64
	}
	type hourlyKey struct {
		bucket    int64
		userID    int64
		inboundID int64
	}
	type hourlyDelta struct {
		up, down int64
	}

	const userQuery = `SELECT id,username,traffic_used,traffic_limit,last_reset_at,created_at,reset_day FROM users WHERE `
	usersByID := make(map[int64]*userTrafficState)
	usersByName := make(map[string]*userTrafficState)
	var touchedUsers []*userTrafficState
	touchedSet := make(map[int64]bool)
	hourly := make(map[hourlyKey]hourlyDelta)

	loadUser := func(uid int64, ident string) (*userTrafficState, error) {
		if uid != 0 {
			if st, cached := usersByID[uid]; cached {
				return st, nil
			}
			var st userTrafficState
			err := tx.QueryRow(userQuery+"id=?", uid).Scan(&st.id, &st.username, &st.used, &st.limit, &st.userReset, &st.created, &st.day)
			if errors.Is(err, sql.ErrNoRows) {
				usersByID[uid] = nil
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			if boundary := monthlyBoundary(now, st.day); st.created.Before(boundary) && (st.userReset == nil || boundary.After(*st.userReset)) {
				usage, err := resetMonthlyAccount(tx, false, st.id, boundary)
				if err != nil {
					return nil, err
				}
				cross.QuotaRestored = cross.QuotaRestored || st.limit > 0 && st.used >= st.limit && usage.up+usage.down < st.limit
				st.used = usage.up + usage.down
				st.userReset = &boundary
			}
			usersByID[st.id] = &st
			usersByName[st.username] = &st
			return &st, nil
		}
		if ident != "" && ident != "default" && !strings.HasPrefix(ident, "@orbishub-relay:") {
			// A name-only "default" from an old config is ambiguous. Stable
			// IDs above still book personal accounts with that username.
			if st, cached := usersByName[ident]; cached {
				return st, nil
			}
			var st userTrafficState
			err := tx.QueryRow(userQuery+"username=?", ident).Scan(&st.id, &st.username, &st.used, &st.limit, &st.userReset, &st.created, &st.day)
			if errors.Is(err, sql.ErrNoRows) {
				usersByName[ident] = nil
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			if existing, cached := usersByID[st.id]; cached {
				usersByName[ident] = existing
				return existing, nil
			}
			if boundary := monthlyBoundary(now, st.day); st.created.Before(boundary) && (st.userReset == nil || boundary.After(*st.userReset)) {
				usage, err := resetMonthlyAccount(tx, false, st.id, boundary)
				if err != nil {
					return nil, err
				}
				cross.QuotaRestored = cross.QuotaRestored || st.limit > 0 && st.used >= st.limit && usage.up+usage.down < st.limit
				st.used = usage.up + usage.down
				st.userReset = &boundary
			}
			usersByID[st.id] = &st
			usersByName[ident] = &st
			return &st, nil
		}
		return nil, nil
	}

	var up, down int64
	for _, v := range entries {
		collected := now
		if v.CollectedAt != 0 {
			collected = time.Unix(0, v.CollectedAt)
		}
		bucket := collected.UTC().Truncate(time.Hour).Unix()
		if v.Upload < 0 || v.Download < 0 {
			return cross, errors.New("negative traffic")
		}
		u, d := int64(float64(v.Upload)*m), int64(float64(v.Download)*m)
		if u < 0 || d < 0 || u > math.MaxInt64-d {
			return cross, errors.New("traffic overflow")
		}
		if !collected.Before(nodeReset) {
			if up > math.MaxInt64-u || down > math.MaxInt64-d {
				return cross, errors.New("node traffic overflow")
			}
			up += u
			down += d
		}
		if v.UserID == 0 {
			if raw, ok := strings.CutPrefix(v.UserIdentifier, model.DefaultAccountStatsPrefix); ok {
				if id, err := strconv.ParseInt(raw, 10, 64); err == nil && id > 0 {
					v.UserID = id
				}
			}
		}
		st, err := loadUser(v.UserID, v.UserIdentifier)
		if err != nil {
			return cross, err
		}
		var uid int64
		if st != nil {
			uid = st.id
			if st.userReset == nil || !collected.Before(*st.userReset) {
				if st.used > math.MaxInt64-(u+d) || st.deltaUp > math.MaxInt64-u || st.deltaDown > math.MaxInt64-d {
					return cross, errors.New("user traffic overflow")
				}
				if st.used < st.limit && st.used+u+d >= st.limit {
					cross.Users = append(cross.Users, st.username)
					cross.UserIDs = append(cross.UserIDs, st.id)
				}
				st.used += u + d
				st.deltaUp += u
				st.deltaDown += d
				if !touchedSet[st.id] {
					touchedSet[st.id] = true
					touchedUsers = append(touchedUsers, st)
				}
			}
		}
		var in int64
		if tag, ok := strings.CutPrefix(v.InboundTag, "in-"); ok {
			id, _ := strconv.ParseInt(tag, 10, 64)
			if inboundExists[id] {
				in = id
			}
		}
		// History can outlive a user row. A delayed report for a deleted
		// account retains its identity just like bytes booked before deletion.
		historyUser := uid
		if v.UserID > 0 {
			historyUser = v.UserID
		}
		hk := hourlyKey{bucket: bucket, userID: historyUser, inboundID: in}
		cur := hourly[hk]
		if cur.up > math.MaxInt64-u || cur.down > math.MaxInt64-d {
			return cross, errors.New("traffic overflow")
		}
		hourly[hk] = hourlyDelta{up: cur.up + u, down: cur.down + d}
	}
	if len(touchedUsers) > 0 {
		userStmt, err := tx.Prepare(`UPDATE users SET upload_used=upload_used+?,download_used=download_used+?,traffic_used=traffic_used+? WHERE id=?`)
		if err != nil {
			return cross, err
		}
		defer userStmt.Close()
		for _, st := range touchedUsers {
			if st.deltaUp == 0 && st.deltaDown == 0 {
				continue
			}
			if _, e = userStmt.Exec(st.deltaUp, st.deltaDown, st.deltaUp+st.deltaDown, st.id); e != nil {
				return cross, e
			}
		}
	}
	// The stream watermark, counters and one exhaustion event commit together.
	for _, uid := range cross.UserIDs {
		st := usersByID[uid]
		detail := fmt.Sprintf("quota exhausted (%s / %s); proxy access suspended", formatBytesShort(st.used), formatBytesShort(st.limit))
		if _, err := tx.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at) VALUES(?,?,'system','quota_exhausted','system','',?,?)`, uid, st.username, detail, now.Unix()); err != nil {
			return cross, err
		}
	}
	if len(hourly) > 0 {
		hourlyStmt, err := tx.Prepare(`INSERT INTO traffic_hourly VALUES(?,?,?,?,?,?) ON CONFLICT(bucket_hour,node_id,user_id,inbound_id) DO UPDATE SET upload=upload+excluded.upload, download=download+excluded.download`)
		if err != nil {
			return cross, err
		}
		defer hourlyStmt.Close()
		for hk, hd := range hourly {
			if _, e = hourlyStmt.Exec(hk.bucket, node, hk.userID, hk.inboundID, hd.up, hd.down); e != nil {
				return cross, e
			}
		}
	}
	if up > math.MaxInt64-down || n.TrafficUsed > math.MaxInt64-(up+down) {
		return cross, errors.New("node traffic overflow")
	}
	used := n.TrafficUsed + up + down
	cross.Node = n.TrafficUsed < n.TrafficLimit && used >= n.TrafficLimit
	_, e = tx.Exec(`UPDATE nodes SET config=json_set(config,'$.upload_used',?,'$.download_used',?,'$.traffic_used',?) WHERE id=?`, n.UploadUsed+up, n.DownloadUsed+down, used, node)
	if e != nil {
		return cross, e
	}
	return cross, tx.Commit()
}
