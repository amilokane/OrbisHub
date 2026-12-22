package hub

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	p "github.com/orbishub/orbishub/internal/protocol"
)

const maxAccessBatchFromAgent = 500

func (s *Server) recordAccessLogs(nodeID int64, q *peer, env p.Envelope) bool {
	var batch p.AccessLogBatchPayload
	if err := json.Unmarshal(env.Payload, &batch); err != nil {
		log.Printf("decode access log batch (node %d): %v", nodeID, err)
		return true
	}
	if len(batch.Entries) == 0 {
		return true
	}
	entries := batch.Entries
	if len(entries) > maxAccessBatchFromAgent {
		if env.RequestID != "" {
			return false
		}
		entries = entries[:maxAccessBatchFromAgent]
	}
	inserts := make([]db.AccessLogInsert, 0, len(entries))
	for _, e := range entries {
		inserts = append(inserts, db.AccessLogInsert{
			KernelType:     e.KernelType,
			InboundTag:     e.InboundTag,
			UserID:         e.UserID,
			UserIdentifier: e.UserIdentifier,
			Protocol:       e.Protocol,
			Network:        e.Network,
			SourceIP:       e.SourceIP,
			TargetHost:     e.TargetHost,
			TargetPort:     e.TargetPort,
			Outbound:       e.Outbound,
			HitCount:       e.HitCount,
			OccurredAt:     e.OccurredAt,
		})
	}
	// Release the restore barrier before waiting for a socket write.
	s.restoreMu.RLock()
	if s.restoreEpoch.Load() != q.epoch || s.WS.currentPeer(nodeID) != q {
		s.restoreMu.RUnlock()
		return false
	}
	err := s.store.RecordAccessBatch(nodeID, env.RequestID, inserts)
	s.restoreMu.RUnlock()
	if err == nil {
		s.goBackground(func() { s.processIPGuardBatch(nodeID, q.epoch, inserts) })
	} else if !errors.Is(err, db.ErrAccessBatchReplay) {
		log.Printf("record access log batch (node %d): %v", nodeID, err)
	}
	if env.RequestID == "" {
		return true
	}
	ack, _ := p.NewEnvelope(p.AccessLogCommitted, env.RequestID, p.CommandAckPayload{OK: err == nil || errors.Is(err, db.ErrAccessBatchReplay)})
	q.write.Lock()
	defer q.write.Unlock()
	q.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return q.c.WriteJSON(ack) == nil
}

func (s *Server) userActivity(r *http.Request, category, action, detail string) model.UserActivityLog {
	actor := "system"
	clientIP := ""
	if r != nil {
		if a, ok := r.Context().Value(adminKey{}).(model.Admin); ok && a.Username != "" {
			actor = a.Username
		}
		clientIP = s.subscriptionClientIP(r)
	}
	if category == "" {
		category = "admin"
	}
	if len(detail) > 512 {
		detail = detail[:512]
	}
	detail = strings.ToValidUTF8(detail, "")
	return model.UserActivityLog{
		Category:  category,
		Action:    action,
		Actor:     actor,
		ClientIP:  clientIP,
		Detail:    detail,
		CreatedAt: time.Now().Unix(),
	}
}

func (s *Server) recordUserActivity(r *http.Request, userID int64, username, category, action, detail string) {
	entry := s.userActivity(r, category, action, detail)
	entry.UserID, entry.Username = userID, username
	if err := s.store.AddUserActivityLog(entry); err != nil {
		log.Printf("record user activity (%s/%s): %v", username, action, err)
	}
}

func formatQuotaSummary(limit int64) string {
	if limit <= 0 {
		return "unlimited"
	}
	return notify.FormatBytes(limit)
}

func formatExpirySummary(expireAt int64) string {
	if expireAt <= 0 {
		return "never"
	}
	return time.Unix(expireAt, 0).UTC().Format("2006-01-02")
}

func formatPolicySummary(pol model.AccessPolicy) string {
	mode := "all nodes"
	if pol.Mode == "filtered" {
		mode = "filtered"
	}
	switch pol.ExternalMode {
	case "all":
		return mode + " + all external"
	case "subscriptions":
		return fmt.Sprintf("%s + %d external sub(s)", mode, len(pol.ExternalSubIDs))
	default:
		return mode
	}
}

func describeUserCreate(u model.User) string {
	parts := []string{
		"quota " + formatQuotaSummary(u.TrafficLimit),
		"expires " + formatExpirySummary(u.ExpireAt),
		"policy " + formatPolicySummary(u.Policy),
	}
	if !u.Enabled {
		parts = append(parts, "initially disabled")
	}
	if strings.TrimSpace(u.Remark) != "" {
		parts = append(parts, "remark "+strings.TrimSpace(u.Remark))
	}
	return strings.Join(parts, " · ")
}

func classifyUserUpdate(old, next model.User) (action, detail string) {
	var changes []string
	onlyToggle := true
	if old.Username != next.Username {
		onlyToggle = false
		changes = append(changes, fmt.Sprintf("username %s → %s", old.Username, next.Username))
	}
	if old.TrafficLimit != next.TrafficLimit {
		onlyToggle = false
		changes = append(changes, fmt.Sprintf("quota %s → %s", formatQuotaSummary(old.TrafficLimit), formatQuotaSummary(next.TrafficLimit)))
	}
	if old.ExpireAt != next.ExpireAt {
		onlyToggle = false
		changes = append(changes, fmt.Sprintf("expiry %s → %s", formatExpirySummary(old.ExpireAt), formatExpirySummary(next.ExpireAt)))
	}
	if old.ResetDay != next.ResetDay {
		onlyToggle = false
		changes = append(changes, fmt.Sprintf("reset day %d → %d", old.ResetDay, next.ResetDay))
	}
	if !reflect.DeepEqual(old.Policy, next.Policy) {
		onlyToggle = false
		changes = append(changes, "policy "+formatPolicySummary(next.Policy))
	}
	if old.Remark != next.Remark {
		onlyToggle = false
		changes = append(changes, "remark updated")
	}
	if old.Enabled != next.Enabled {
		if onlyToggle {
			if next.Enabled {
				return "enable", "account enabled"
			}
			return "disable", "account disabled"
		}
		if next.Enabled {
			changes = append(changes, "status → enabled")
		} else {
			changes = append(changes, "status → disabled")
		}
	}
	if len(changes) == 0 {
		return "update", "user settings saved"
	}
	return "update", strings.Join(changes, "; ")
}

func describeUserBatchAction(req batchUsersRequest, old, next model.User) (action, detail string) {
	switch req.Action {
	case "enable":
		return "enable", "batch enabled account"
	case "disable":
		return "disable", "batch disabled account"
	case "renew":
		termLabel := req.Term
		switch req.Term {
		case "plus30":
			termLabel = "+30d"
		case "plus90":
			termLabel = "+90d"
		case "plusYear":
			termLabel = "+1y"
		}
		return "renew", fmt.Sprintf("renew %s → %s", termLabel, formatExpirySummary(next.ExpireAt))
	case "add_traffic":
		return "add_traffic", fmt.Sprintf("add quota +%s (limit %s)", notify.FormatBytes(req.DeltaBytes), formatQuotaSummary(next.TrafficLimit))
	case "reset_traffic":
		return "reset_traffic", fmt.Sprintf("reset traffic (prev %s)", notify.FormatBytes(old.TrafficUsed))
	case "policy":
		return "policy", "policy: " + formatPolicySummary(next.Policy)
	case "delete":
		return "delete", fmt.Sprintf("deleted account (total used %s)", notify.FormatBytes(old.TrafficUsed))
	default:
		return req.Action, ""
	}
}

func parseUserLogRange(raw, defaultRange string, allowAll bool) (int64, error) {
	r := strings.TrimSpace(raw)
	if r == "" {
		r = defaultRange
	}
	now := time.Now()
	switch r {
	case "1h":
		return now.Add(-time.Hour).Unix(), nil
	case "24h":
		return now.Add(-24 * time.Hour).Unix(), nil
	case "7d":
		return now.Add(-7 * 24 * time.Hour).Unix(), nil
	case "30d":
		return now.Add(-30 * 24 * time.Hour).Unix(), nil
	case "all":
		if allowAll {
			return 0, nil
		}
	}
	return 0, fmt.Errorf("invalid range")
}

func parseUserActivityFilter(r *http.Request, defaultLimit, maxLimit int) (db.UserActivityLogFilter, error) {
	q := r.URL.Query()
	filter := db.UserActivityLogFilter{
		Category: strings.TrimSpace(q.Get("category")),
		Action:   strings.TrimSpace(q.Get("action")),
		Query:    strings.TrimSpace(q.Get("q")),
		Limit:    defaultLimit,
	}
	if filter.Category != "" && filter.Category != "admin" && filter.Category != "sub" && filter.Category != "system" && filter.Category != "risk" {
		return filter, fmt.Errorf("invalid category")
	}
	if raw := strings.TrimSpace(q.Get("user_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 1 {
			return filter, fmt.Errorf("invalid user_id")
		}
		filter.UserID = v
	}
	since, err := parseUserLogRange(q.Get("range"), "7d", true)
	if err != nil {
		return filter, err
	}
	filter.Since = since
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 {
			return filter, fmt.Errorf("invalid limit")
		}
		filter.Limit = min(v, maxLimit)
	}
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			return filter, fmt.Errorf("invalid offset")
		}
		filter.Offset = v
	}
	if raw := q.Get("before_uid"); raw != "" {
		source, idText, _ := strings.Cut(raw, ":")
		id, idErr := strconv.ParseInt(idText, 10, 64)
		ts, tsErr := strconv.ParseInt(q.Get("before_time"), 10, 64)
		if idErr != nil || tsErr != nil || id < 1 || (source != "act" && source != "sub") || filter.Offset != 0 {
			return filter, fmt.Errorf("invalid activity cursor")
		}
		filter.Before = &db.ActivityCursor{CreatedAt: ts, ID: id, UID: raw}
	}
	return filter, nil
}

func (s *Server) listUserActivityLogs(w http.ResponseWriter, r *http.Request) {
	filter, err := parseUserActivityFilter(r, 50, 200)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.store.QueryUserActivityLogs(filter, 200)
	result(w, res, err)
}

func (s *Server) exportUserActivityLogs(w http.ResponseWriter, r *http.Request) {
	filter, err := parseUserActivityFilter(r, 500, 2000)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	filter.All = r.URL.Query().Get("all") == "1"
	exportLogs(w, r, "user-activity", []string{"time_utc", "user_id", "username", "category", "action", "actor", "client_ip", "format", "endpoint_count", "detail", "user_agent"}, func(visit func(model.UserActivityLog) error) error {
		filter.Visit = visit
		_, err := s.store.QueryUserActivityLogs(filter, 2000)
		return err
	}, func(item model.UserActivityLog) []string {
		return []string{
			time.Unix(item.CreatedAt, 0).UTC().Format(time.RFC3339),
			strconv.FormatInt(item.UserID, 10),
			safeCSVCell(item.Username),
			safeCSVCell(item.Category),
			safeCSVCell(item.Action),
			safeCSVCell(item.Actor),
			safeCSVCell(item.ClientIP),
			safeCSVCell(item.Format),
			strconv.Itoa(item.EndpointCount),
			safeCSVCell(item.Detail),
			safeCSVCell(item.UserAgent),
		}
	})
}

func parseUserAccessFilter(r *http.Request, defaultLimit, maxLimit int) (db.UserAccessLogFilter, error) {
	q := r.URL.Query()
	filter := db.UserAccessLogFilter{
		SkipTotals:    q.Get("skip_totals") == "1",
		Network:       strings.ToLower(strings.TrimSpace(q.Get("network"))),
		Outbound:      strings.TrimSpace(q.Get("outbound")),
		OutboundGroup: strings.ToLower(strings.TrimSpace(q.Get("outbound_group"))),
		Query:         strings.TrimSpace(q.Get("q")),
		Limit:         defaultLimit,
	}
	if filter.Network != "" && filter.Network != "tcp" && filter.Network != "udp" {
		return filter, fmt.Errorf("invalid network")
	}
	if filter.OutboundGroup != "" && filter.OutboundGroup != "direct" && filter.OutboundGroup != "unlock" && filter.OutboundGroup != "relay" && filter.OutboundGroup != "block" {
		return filter, fmt.Errorf("invalid outbound_group")
	}
	if raw := strings.TrimSpace(q.Get("user_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 1 {
			return filter, fmt.Errorf("invalid user_id")
		}
		filter.UserID = v
	}
	if raw := strings.TrimSpace(q.Get("node_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 1 {
			return filter, fmt.Errorf("invalid node_id")
		}
		filter.NodeID = v
	}
	since, err := parseUserLogRange(q.Get("range"), "24h", false)
	if err != nil {
		return filter, err
	}
	filter.Since = since
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 {
			return filter, fmt.Errorf("invalid limit")
		}
		filter.Limit = min(v, maxLimit)
	}
	if raw := strings.TrimSpace(q.Get("before_id")); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 1 {
			return filter, fmt.Errorf("invalid before_id")
		}
		filter.BeforeID = v
	}
	return filter, nil
}

func (s *Server) listUserAccessLogs(w http.ResponseWriter, r *http.Request) {
	filter, err := parseUserAccessFilter(r, 50, 200)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := s.store.QueryUserAccessLogs(filter, 200)
	result(w, res, err)
}

func (s *Server) exportUserAccessLogs(w http.ResponseWriter, r *http.Request) {
	filter, err := parseUserAccessFilter(r, 500, 2000)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	filter.All = r.URL.Query().Get("all") == "1"
	exportLogs(w, r, "user-access", []string{"id", "time_utc", "user_id", "username", "node_name", "inbound_name", "kernel_type", "protocol", "network", "source_ip", "target_host", "target_port", "outbound", "hit_count"}, func(visit func(model.UserAccessLog) error) error {
		filter.Visit = visit
		_, err := s.store.QueryUserAccessLogs(filter, 2000)
		return err
	}, func(item model.UserAccessLog) []string {
		return []string{
			strconv.FormatInt(item.ID, 10),
			time.Unix(item.OccurredAt, 0).UTC().Format(time.RFC3339),
			strconv.FormatInt(item.UserID, 10),
			safeCSVCell(item.Username),
			safeCSVCell(item.NodeName),
			safeCSVCell(item.InboundName),
			safeCSVCell(item.KernelType),
			safeCSVCell(item.Protocol),
			safeCSVCell(item.Network),
			safeCSVCell(item.SourceIP),
			safeCSVCell(item.TargetHost),
			strconv.Itoa(item.TargetPort),
			safeCSVCell(item.Outbound),
			strconv.Itoa(item.HitCount),
		}
	})
}

// Finish the file before sending headers so a query or encoding failure never
// produces a successful partial download. Memory stays bounded for large logs.
func exportLogs[T any](w http.ResponseWriter, r *http.Request, name string, header []string, query func(func(T) error) error, fields func(T) []string) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		fail(w, 400, "format must be csv or json")
		return
	}
	f, err := os.CreateTemp("", "orbishub-export-*")
	if err != nil {
		result(w, nil, err)
		return
	}
	defer os.Remove(f.Name())
	defer f.Close()
	cw := csv.NewWriter(f)
	enc := json.NewEncoder(f)
	count := 0
	mime := "text/csv"
	if format == "json" {
		mime = "application/json"
		_, err = f.WriteString("[")
	} else {
		err = cw.Write(header)
	}
	if err == nil {
		err = query(func(item T) error {
			if err := r.Context().Err(); err != nil {
				return err
			}
			count++
			if format == "csv" {
				return cw.Write(fields(item))
			}
			if count > 1 {
				if _, err := f.WriteString(","); err != nil {
					return err
				}
			}
			return enc.Encode(item)
		})
	}
	if err == nil {
		if format == "json" {
			_, err = f.WriteString("]")
		} else {
			cw.Flush()
			err = cw.Error()
		}
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		result(w, nil, err)
		return
	}
	w.Header().Set("X-Export-Count", strconv.Itoa(count))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", mime+"; charset=utf-8")
	filename := "orbishub-" + name + "-" + time.Now().UTC().Format("20060102-150405") + "." + format
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	http.ServeContent(w, r, filename, time.Time{}, f)
}
