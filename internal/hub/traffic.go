package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/notify"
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
	if cross.Node || len(cross.Users) > 0 || cross.QuotaRestored {
		s.goBackground(func() { s.enforce(id, cross) })
	}
	return true
}
func (s *Server) bookBatch(id int64, q *peer, env p.Envelope) bool {
	var batch p.TrafficBatchPayload
	if json.Unmarshal(env.Payload, &batch) != nil {
		return false
	}
	cross, err := s.store.BookBatch(id, batch, time.Now())
	if err != nil {
		return false
	}
	if cross.Node || len(cross.Users) > 0 || cross.QuotaRestored {
		s.goBackground(func() { s.enforce(id, cross) })
	}
	ack, _ := p.NewEnvelope(p.TrafficCommitted, env.RequestID, nil)
	q.write.Lock()
	defer q.write.Unlock()
	q.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return q.c.WriteJSON(ack) == nil
}
func (s *Server) enforce(id int64, c db.Crossing) {
	nowUnix := time.Now().Unix()
	for i, uid := range c.UserIDs {
		uname := ""
		if i < len(c.Users) {
			uname = c.Users[i]
		}
		action := "quota_exhausted"
		detail := "traffic quota reached; proxy access suspended"
		if u, err := s.store.GetUser(uid); err == nil {
			uname = u.Username
			if u.TrafficLimit > 0 && u.TrafficUsed >= u.TrafficLimit {
				detail = fmt.Sprintf("quota exhausted (%s / %s); proxy access suspended", notify.FormatBytes(u.TrafficUsed), notify.FormatBytes(u.TrafficLimit))
			} else if u.ExpireAt > 0 && u.ExpireAt <= nowUnix {
				detail = fmt.Sprintf("account expired (%s); proxy access suspended", formatExpirySummary(u.ExpireAt))
			}
		}
		s.recordUserActivity(nil, uid, uname, "system", action, detail)
	}
	ins, e := s.store.ListAllInbounds()
	if e != nil {
		return
	}
	seen := map[db.NodeKernelRef]bool{}
	for _, i := range ins {
		ref := db.NodeKernelRef{NodeID: i.NodeID, KernelType: i.KernelType}
		if !i.Enabled || seen[ref] || i.NodeID != id && len(c.Users) == 0 && !c.QuotaRestored {
			continue
		}
		seen[ref] = true
		if i.KernelType == "singbox" && (len(c.Users) > 0 || i.NodeID == id && c.Node) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			s.WS.SendCommand(ctx, i.NodeID, p.KickUser, p.KickUserPayload{UserIDs: c.UserIDs, Identifiers: c.Users, All: i.NodeID == id && c.Node})
			cancel()
		}
		s.backgroundSync(i.NodeID, i.KernelType)
	}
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
	var prevWhere string
	var prevArgs []any
	if span != "all" {
		now := time.Now().UTC().Truncate(time.Hour)
		start := now.Add(-time.Duration(hours-1) * time.Hour)
		where = ` WHERE t.bucket_hour BETWEEN ? AND ?`
		args = append(args, start.Unix(), now.Unix())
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
	defer sr.Close()
	for sr.Next() {
		var b, u, d int64
		if e = sr.Scan(&b, &u, &d); e != nil {
			return nil, e
		}
		totalUp += u
		totalDown += d
		series = append(series, record{"hour": b, "upload": u, "download": d})
	}
	if e = sr.Err(); e != nil {
		return nil, e
	}

	nr, e := tx.QueryContext(ctx, `SELECT t.node_id, COALESCE(json_extract(n.config,'$.name'),''), SUM(t.upload), SUM(t.download)
		FROM traffic_hourly t JOIN nodes n ON n.id=t.node_id`+where+`
		GROUP BY t.node_id ORDER BY SUM(t.upload)+SUM(t.download) DESC, t.node_id`, args...)
	if e != nil {
		return nil, e
	}
	defer nr.Close()
	for nr.Next() {
		var n, u, d int64
		var name string
		if e = nr.Scan(&n, &name, &u, &d); e != nil {
			return nil, e
		}
		nodes = append(nodes, record{"node_id": n, "node_name": name, "upload": u, "download": d})
	}
	if e = nr.Err(); e != nil {
		return nil, e
	}

	ur, e := tx.QueryContext(ctx, `SELECT t.user_id, COALESCE(u.username,''), SUM(t.upload), SUM(t.download)
		FROM traffic_hourly t JOIN nodes n ON n.id=t.node_id LEFT JOIN users u ON u.id=t.user_id`+where+` AND t.user_id<>0
		GROUP BY t.user_id ORDER BY SUM(t.upload)+SUM(t.download) DESC, t.user_id`, args...)
	if e != nil {
		return nil, e
	}
	defer ur.Close()
	for ur.Next() {
		var user, u, d int64
		var username string
		if e = ur.Scan(&user, &username, &u, &d); e != nil {
			return nil, e
		}
		users = append(users, record{"user_id": user, "username": username, "upload": u, "download": d})
	}
	if e = ur.Err(); e != nil {
		return nil, e
	}

	protocols := []record{}
	pr, e := tx.QueryContext(ctx, `SELECT i.protocol,i.kernel_type,SUM(t.upload),SUM(t.download)
		FROM traffic_hourly t JOIN inbounds i ON i.id=t.inbound_id`+where+` AND t.inbound_id>0
		GROUP BY i.protocol,i.kernel_type ORDER BY SUM(t.upload)+SUM(t.download) DESC,i.protocol,i.kernel_type`, args...)
	if e != nil {
		return nil, e
	}
	defer pr.Close()
	for pr.Next() {
		var proto, kind string
		var up, down int64
		if e = pr.Scan(&proto, &kind, &up, &down); e != nil {
			return nil, e
		}
		protocols = append(protocols, record{"protocol": proto, "kernel_type": kind, "upload": up, "download": down})
	}
	if e = pr.Err(); e != nil {
		return nil, e
	}
	return record{"range": span, "series": series, "by_protocol": protocols, "by_node": nodes, "by_user": users, "total_upload": totalUp, "total_download": totalDown, "prev_upload": prevUp, "prev_download": prevDown}, nil
}
