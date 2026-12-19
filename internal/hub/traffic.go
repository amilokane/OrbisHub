package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/orbishub/orbishub/internal/db"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func (s *Server) traffic(id int64, raw json.RawMessage) bool {
	var v struct {
		Entries []p.TrafficReportPayload `json:"entries"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	if v.Entries == nil {
		var entry p.TrafficReportPayload
		if json.Unmarshal(raw, &entry) != nil {
			return false
		}
		v.Entries = []p.TrafficReportPayload{entry}
	}
	cross, e := s.store.BookTraffic(id, v.Entries, time.Now())
	if e != nil {
		return false
	}
	s.queueEnforcement(id, cross, s.restoreEpoch.Load())
	return true
}
func (s *Server) bookBatch(id int64, q *peer, env p.Envelope) bool {
	var batch p.TrafficBatchPayload
	if json.Unmarshal(env.Payload, &batch) != nil {
		return false
	}
	s.restoreMu.RLock()
	s.WS.mu.Lock()
	active := s.WS.peers[id] == q && s.WS.retired[q.token] != q
	s.WS.mu.Unlock()
	if !active {
		s.restoreMu.RUnlock()
		return false
	}
	cross, err := s.store.BookBatch(id, batch, time.Now())
	s.restoreMu.RUnlock()
	if err != nil {
		return false
	}
	s.queueEnforcement(id, cross, q.epoch)
	ack, _ := p.NewEnvelope(p.TrafficCommitted, env.RequestID, nil)
	q.write.Lock()
	defer q.write.Unlock()
	q.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return q.c.WriteJSON(ack) == nil
}
func (s *Server) queueEnforcement(id int64, c db.Crossing, epoch uint64) {
	if c.Node || len(c.Users) > 0 || c.QuotaRestored {
		s.goBackground(func() {
			if s.restoreEpoch.Load() == epoch {
				s.enforce(id, c, epoch)
			}
		})
	}
}

func (s *Server) enforce(id int64, c db.Crossing, epoch uint64) {
	if c.Node {
		s.syncDependentRelaysAsync(id, epoch)
	}
	if len(c.UserIDs) > 0 {
		users, err := s.store.UsersForBatch(c.UserIDs)
		if err != nil {
			return
		}
		var changes []userSyncChange
		for _, uid := range c.UserIDs {
			next, ok := users[uid]
			if !ok {
				continue
			}
			old, ok := c.Before[uid]
			if !ok {
				old = next
				old.SuspendedUntil = 0
			}
			changes = append(changes, userSyncChange{old: old, next: next})
		}
		s.syncUsersBatch(changes, epoch)
	}
	if !c.Node && !c.QuotaRestored {
		return
	}
	ins, err := s.store.ListAllInbounds()
	if err != nil {
		return
	}
	targets := map[db.NodeKernelRef]p.KickUserPayload{}
	for _, in := range ins {
		if in.Enabled && (in.NodeID == id || c.QuotaRestored) {
			targets[db.NodeKernelRef{NodeID: in.NodeID, KernelType: in.KernelType}] = p.KickUserPayload{All: c.Node && in.NodeID == id}
		}
	}
	s.syncTargets(targets, epoch)
}
func (s *Server) summary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	span := q.Get("range")
	if span == "" {
		span = "24h"
	}
	hours := map[string]int{"24h": 24, "7d": 168, "30d": 720}[span]
	if hours == 0 && span != "all" {
		fail(w, 400, "invalid range")
		return
	}
	where := ` WHERE 1=1`
	var args []any
	var windowStart, windowEnd int64
	var prevWhere string
	var prevArgs []any
	if span != "all" {
		now := time.Now().UTC().Truncate(time.Hour)
		start := now.Add(-time.Duration(hours-1) * time.Hour)
		where = ` WHERE t.bucket_hour BETWEEN ? AND ?`
		windowStart, windowEnd = start.Unix(), now.Unix()
		args = append(args, windowStart, windowEnd)
		prevEnd := start.Add(-time.Hour)
		prevStart := prevEnd.Add(-time.Duration(hours-1) * time.Hour)
		prevWhere = ` WHERE t.bucket_hour BETWEEN ? AND ?`
		prevArgs = append(prevArgs, prevStart.Unix(), prevEnd.Unix())
	}
	for _, k := range []string{"node_id", "user_id"} {
		if raw := q.Get(k); raw != "" {
			id, e := strconv.ParseInt(raw, 10, 64)
			if e != nil || id < 0 {
				fail(w, 400, "invalid filter")
				return
			}
			where += " AND t." + k + "=?"
			args = append(args, id)
			if prevWhere != "" {
				prevWhere += " AND t." + k + "=?"
				prevArgs = append(prevArgs, id)
			}
		}
	}
	summary, e := s.trafficSummary(r.Context(), span, where, args, prevWhere, prevArgs)
	if e == nil && span != "all" {
		summary["window_start"], summary["window_end"] = windowStart, windowEnd
	}
	result(w, summary, e)
}

func (s *Server) trafficSummary(ctx context.Context, span, where string, args []any, prevWhere string, prevArgs []any) (map[string]any, error) {
	tx, e := s.store.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()

	var prevUp, prevDown int64
	if prevWhere != "" {
		if e = tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(t.upload),0), COALESCE(SUM(t.download),0)
			FROM traffic_hourly t JOIN nodes n ON n.id=t.node_id`+prevWhere, prevArgs...).Scan(&prevUp, &prevDown); e != nil {
			return nil, e
		}
	}

	bucket := "t.bucket_hour"
	if span == "all" {
		var daily bool
		e = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(t.bucket_hour)-MIN(t.bucket_hour), 0) > 72*3600
			FROM traffic_hourly t`+where, args...).Scan(&daily)
		if e != nil {
			return nil, e
		}
		if daily {
			bucket = "t.bucket_hour - (t.bucket_hour % 86400)"
		}
	}
	type record = map[string]any
	series, nodes, users := []record{}, []record{}, []record{}
	var totalUp, totalDown int64

	// Aggregate each dimension directly in SQLite so large ranges transfer
	// O(H + N + U) rows instead of the O(H * N * U) cartesian product.
	sr, e := tx.QueryContext(ctx, `SELECT `+bucket+` AS bucket, SUM(t.upload), SUM(t.download)
		FROM traffic_hourly t JOIN nodes n ON n.id=t.node_id`+where+`
		GROUP BY bucket ORDER BY bucket`, args...)
	if e != nil {
		return nil, e
	}
	for sr.Next() {
		var b, u, d int64
		if e = sr.Scan(&b, &u, &d); e != nil {
			sr.Close()
			return nil, e
		}
		totalUp += u
		totalDown += d
		series = append(series, record{"hour": b, "upload": u, "download": d})
	}
	if e = sr.Err(); e != nil {
		sr.Close()
		return nil, e
	}
	sr.Close()

	nr, e := tx.QueryContext(ctx, `SELECT t.node_id, COALESCE(json_extract(n.config,'$.name'),''), SUM(t.upload), SUM(t.download)
		FROM traffic_hourly t JOIN nodes n ON n.id=t.node_id`+where+`
		GROUP BY t.node_id ORDER BY SUM(t.upload)+SUM(t.download) DESC, t.node_id`, args...)
	if e != nil {
		return nil, e
	}
	for nr.Next() {
		var n, u, d int64
		var name string
		if e = nr.Scan(&n, &name, &u, &d); e != nil {
			nr.Close()
			return nil, e
		}
		nodes = append(nodes, record{"node_id": n, "node_name": name, "upload": u, "download": d})
	}
	if e = nr.Err(); e != nil {
		nr.Close()
		return nil, e
	}
	nr.Close()

	ur, e := tx.QueryContext(ctx, `SELECT t.user_id, COALESCE(u.username,''), SUM(t.upload), SUM(t.download)
		FROM traffic_hourly t JOIN nodes n ON n.id=t.node_id LEFT JOIN users u ON u.id=t.user_id`+where+` AND t.user_id<>0
		GROUP BY t.user_id ORDER BY SUM(t.upload)+SUM(t.download) DESC, t.user_id`, args...)
	if e != nil {
		return nil, e
	}
	for ur.Next() {
		var user, u, d int64
		var username string
		if e = ur.Scan(&user, &username, &u, &d); e != nil {
			ur.Close()
			return nil, e
		}
		users = append(users, record{"user_id": user, "username": username, "upload": u, "download": d})
	}
	if e = ur.Err(); e != nil {
		ur.Close()
		return nil, e
	}
	ur.Close()

	protocols := []record{}
	pr, e := tx.QueryContext(ctx, `SELECT i.protocol,i.kernel_type,SUM(t.upload),SUM(t.download)
		FROM traffic_hourly t JOIN inbounds i ON i.id=t.inbound_id`+where+` AND t.inbound_id>0
		GROUP BY i.protocol,i.kernel_type ORDER BY SUM(t.upload)+SUM(t.download) DESC,i.protocol,i.kernel_type`, args...)
	if e != nil {
		return nil, e
	}
	for pr.Next() {
		var proto, kind string
		var up, down int64
		if e = pr.Scan(&proto, &kind, &up, &down); e != nil {
			pr.Close()
			return nil, e
		}
		protocols = append(protocols, record{"protocol": proto, "kernel_type": kind, "upload": up, "download": down})
	}
	if e = pr.Err(); e != nil {
		pr.Close()
		return nil, e
	}
	pr.Close()
	return record{"range": span, "series": series, "by_protocol": protocols, "by_node": nodes, "by_user": users, "total_upload": totalUp, "total_download": totalDown, "prev_upload": prevUp, "prev_download": prevDown}, nil
}
