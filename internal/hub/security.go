package hub

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
)

type auditHandledKey struct{}

type auditFlag struct {
	recorded bool
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func markAuditRecorded(r *http.Request) {
	if flag, ok := r.Context().Value(auditHandledKey{}).(*auditFlag); ok && flag != nil {
		flag.recorded = true
	}
}

func (s *Server) recordAudit(r *http.Request, actor, action, target, status, detail string) {
	markAuditRecorded(r)
	if actor == "" {
		if a, ok := r.Context().Value(adminKey{}).(model.Admin); ok {
			actor = a.Username
		}
	}
	ua := r.UserAgent()
	if len(ua) > 256 {
		ua = ua[:256]
	}
	ua = strings.ToValidUTF8(ua, "")
	if len(detail) > 512 {
		detail = detail[:512]
	}
	detail = strings.ToValidUTF8(detail, "")
	entry := model.AuditLog{
		Actor:     actor,
		Action:    action,
		Target:    target,
		ClientIP:  s.subscriptionClientIP(r),
		UserAgent: ua,
		Status:    status,
		Detail:    detail,
		CreatedAt: time.Now().Unix(),
	}
	if err := s.store.AddAuditLog(entry); err != nil {
		log.Printf("record audit log (%s): %v", action, err)
	}
}

func classifyAuditAction(method, rawPath string) (action, target string) {
	p := strings.TrimPrefix(rawPath, "/api/")
	p = strings.Trim(p, "/")
	parts := strings.Split(p, "/")
	if len(parts) == 0 || parts[0] == "" {
		return strings.ToLower(method), rawPath
	}
	verb := func(m string) string {
		switch m {
		case http.MethodPost:
			return "create"
		case http.MethodPut, http.MethodPatch:
			return "update"
		case http.MethodDelete:
			return "delete"
		default:
			return strings.ToLower(m)
		}
	}
	switch parts[0] {
	case "auth":
		return "auth." + strings.ReplaceAll(strings.Join(parts[1:], "_"), "-", "_"), "admin"
	case "backup":
		if len(parts) >= 2 {
			return "backup." + parts[1], "hub"
		}
	case "system":
		if len(parts) >= 2 {
			return "system." + parts[1], "hub"
		}
	case "settings":
		return "settings.update", "settings"
	case "fleet":
		return "fleet." + strings.Join(parts[1:], "_"), "fleet"
	case "notifications":
		if len(parts) >= 2 {
			return "notifications." + parts[1], "telegram"
		}
	case "nodes":
		if len(parts) == 1 {
			return "node." + verb(method), "nodes"
		}
		target = "node:" + parts[1]
		if len(parts) == 2 {
			return "node." + verb(method), target
		}
		switch parts[2] {
		case "inbounds":
			return "inbound." + verb(method), target
		case "kernels":
			if len(parts) >= 5 {
				return "kernel." + parts[4], target + "/" + parts[3]
			}
			return "kernel." + verb(method), target
		case "routing", "ddns", "latency-targets", "tuning", "upgrade", "reset-token", "probe", "route", "unlock-probe", "blueprints":
			act := strings.ReplaceAll(parts[2], "-", "_")
			if len(parts) >= 4 {
				act += "." + strings.ReplaceAll(parts[3], "-", "_")
			}
			return "node." + act, target
		}
	case "inbounds", "users", "certificates", "relays", "templates", "external-nodes", "external-subscriptions", "policy-groups":
		res := strings.TrimSuffix(strings.ReplaceAll(parts[0], "-", "_"), "s")
		if len(parts) == 1 {
			return res + "." + verb(method), parts[0]
		}
		if parts[1] == "batch" || parts[1] == "import" || parts[1] == "batch-delete" {
			return res + "." + strings.ReplaceAll(parts[1], "-", "_"), parts[0]
		}
		target = res + ":" + parts[1]
		if len(parts) == 2 {
			return res + "." + verb(method), target
		}
		return res + "." + strings.ReplaceAll(parts[2], "-", "_"), target
	}
	return strings.ReplaceAll(parts[0], "-", "_") + "." + verb(method), p
}

func (s *Server) auditMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flag := &auditFlag{}
		req := r.WithContext(context.WithValue(r.Context(), auditHandledKey{}, flag))
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, req)
		if flag.recorded {
			return
		}
		shouldLog := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
		if !shouldLog && r.Method == http.MethodGet && (r.URL.Path == "/api/backup/export" || strings.HasPrefix(r.URL.Path, "/api/backup/snapshots/")) {
			shouldLog = true
		}
		if !shouldLog {
			return
		}
		// Skip noisy read-only helpers like crypto key generators and probe reads.
		if strings.HasPrefix(r.URL.Path, "/api/crypto/") {
			return
		}
		status := "ok"
		if rec.status >= 400 {
			status = "failed"
		}
		action, target := classifyAuditAction(r.Method, r.URL.Path)
		detail := fmt.Sprintf("%s %s (%d)", r.Method, r.URL.Path, rec.status)
		s.recordAudit(req, "", action, target, status, detail)
	})
}

func (s *Server) securityRoutes(a chi.Router) {
	a.Post("/api/auth/revoke-sessions", s.revokeSessions)
	a.Post("/api/auth/2fa/setup", s.setup2FA)
	a.Post("/api/auth/2fa/enable", s.enable2FA)
	a.Post("/api/auth/2fa/disable", s.disable2FA)
	a.Post("/api/auth/2fa/recovery-codes", s.regenerateRecoveryCodes)
	a.Get("/api/audit-logs", s.listAuditLogs)
	a.Get("/api/audit-logs/export", s.exportAuditLogs)
}

func (s *Server) revokeSessions(w http.ResponseWriter, r *http.Request) {
	a := r.Context().Value(adminKey{}).(model.Admin)
	nextVer, err := s.store.BumpAdminSessionVersion(a.ID)
	if err != nil {
		result(w, nil, err)
		return
	}
	s.recordAudit(r, a.Username, "auth.revoke_sessions", "admin:"+a.Username, "ok", fmt.Sprintf("revoked previous sessions (v%d)", nextVer))
	token, err := crypto.IssueJWT(s.cfg.JWTSecret, a.ID, a.Username, crypto.AdminSession(s.cfg.JWTSecret, a.PasswordHash, nextVer), 24*time.Hour)
	result(w, map[string]any{"status": "ok", "token": token, "session_version": nextVer}, err)
}

func (s *Server) verifyAdminSecondFactor(a model.Admin, code string) (usedRecovery bool, ok bool, err error) {
	if step, matched := crypto.VerifyTOTPAtStep(a.TOTPSecret, code, time.Now()); matched {
		consumed, err := s.store.ConsumeAdminTOTPStep(a.ID, step)
		if err != nil {
			return false, false, err
		}
		if !consumed {
			return false, false, nil
		}
		return false, true, nil
	}
	rem, matched := crypto.ConsumeRecoveryCode(a.TOTPRecoveryHashes, code)
	if !matched {
		return false, false, nil
	}
	consumed, err := s.store.ConsumeAdminRecoveryHashes(a.ID, a.TOTPRecoveryHashesRaw, rem)
	if err != nil {
		return false, false, err
	}
	if !consumed {
		return false, false, nil
	}
	return true, true, nil
}

func (s *Server) login2FA(w http.ResponseWriter, r *http.Request) {
	ip := s.subscriptionClientIP(r)
	now := time.Now()
	if s.loginLimiter != nil {
		if ok, retry := s.loginLimiter.allowIP(ip, now); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	var in struct {
		ChallengeToken string `json:"challenge_token"`
		Code           string `json:"code"`
	}
	if !body(w, r, &in) {
		return
	}
	claims, err := crypto.ParseChallengeJWT(s.cfg.JWTSecret, strings.TrimSpace(in.ChallengeToken))
	if err != nil || s.cfg.JWTSecret == "" {
		fail(w, http.StatusUnauthorized, "invalid or expired 2FA challenge")
		return
	}
	if s.loginLimiter != nil {
		if locked, retry := s.loginLimiter.checkLockout(ip, claims.Username, now); locked {
			writeRateLimited(w, retry)
			return
		}
	}
	a, err := s.store.AdminByID(claims.AdminID)
	if err != nil || !a.TOTPEnabled || !crypto.EqualConstantTime(claims.Session, crypto.AdminSession(s.cfg.JWTSecret, a.PasswordHash, a.SessionVersion)) {
		fail(w, http.StatusUnauthorized, "invalid or expired 2FA challenge")
		return
	}
	usedRecovery, ok, err := s.verifyAdminSecondFactor(a, in.Code)
	if err != nil {
		result(w, nil, err)
		return
	}
	if !ok {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, a.Username, now)
		}
		s.recordAudit(r, a.Username, "auth.2fa_failed", "admin:"+a.Username, "failed", "invalid 2FA code")
		fail(w, http.StatusUnauthorized, "invalid verification code")
		return
	}
	if s.loginLimiter != nil {
		s.loginLimiter.recordSuccess(ip, a.Username)
	}
	if usedRecovery {
		if refreshed, rerr := s.store.AdminByID(a.ID); rerr == nil {
			a = refreshed
		}
	}
	detail := "2FA verified"
	if usedRecovery {
		detail = fmt.Sprintf("2FA verified via recovery code (%d remaining)", a.RecoveryCodesRemaining)
	}
	s.recordAudit(r, a.Username, "auth.login", "admin:"+a.Username, "ok", detail)
	t, e := crypto.IssueJWT(s.cfg.JWTSecret, a.ID, a.Username, crypto.AdminSession(s.cfg.JWTSecret, a.PasswordHash, a.SessionVersion), 24*time.Hour)
	result(w, map[string]any{"token": t, "admin": a, "used_recovery_code": usedRecovery}, e)
}

func (s *Server) setup2FA(w http.ResponseWriter, r *http.Request) {
	markAuditRecorded(r)
	a := r.Context().Value(adminKey{}).(model.Admin)
	secret, err := crypto.GenerateTOTPSecret()
	if err != nil {
		result(w, nil, err)
		return
	}
	const issuer = "OrbisHub"
	reply(w, http.StatusOK, map[string]any{
		"secret":      secret,
		"issuer":      issuer,
		"account":     a.Username,
		"otpauth_uri": crypto.TOTPURI(issuer, a.Username, secret),
	})
}

func (s *Server) enable2FA(w http.ResponseWriter, r *http.Request) {
	ip := s.subscriptionClientIP(r)
	now := time.Now()
	if s.loginLimiter != nil {
		if ok, retry := s.loginLimiter.allowIP(ip, now); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	var in struct {
		CurrentPassword string `json:"current_password"`
		Secret          string `json:"secret"`
		Code            string `json:"code"`
	}
	if !body(w, r, &in) {
		return
	}
	a := r.Context().Value(adminKey{}).(model.Admin)
	if s.loginLimiter != nil {
		if locked, retry := s.loginLimiter.checkLockout(ip, a.Username, now); locked {
			writeRateLimited(w, retry)
			return
		}
	}
	if !crypto.CheckPassword(a.PasswordHash, in.CurrentPassword) {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, a.Username, now)
		}
		s.recordAudit(r, a.Username, "auth.2fa_enable", "admin:"+a.Username, "failed", "incorrect current password")
		fail(w, http.StatusBadRequest, "current password is incorrect")
		return
	}
	secret, err := crypto.NormalizeTOTPSecret(in.Secret)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	step, ok := crypto.VerifyTOTPAtStep(secret, in.Code, now)
	if !ok {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, a.Username, now)
		}
		s.recordAudit(r, a.Username, "auth.2fa_enable", "admin:"+a.Username, "failed", "invalid verification code")
		fail(w, http.StatusBadRequest, "invalid verification code")
		return
	}
	if s.loginLimiter != nil {
		s.loginLimiter.recordSuccess(ip, a.Username)
	}
	plain, hashes, err := crypto.GenerateRecoveryCodes(8)
	if err != nil {
		result(w, nil, err)
		return
	}
	if err := s.store.EnableAdminTOTP(a.ID, secret, hashes, step); err != nil {
		result(w, nil, err)
		return
	}
	updated, err := s.store.AdminByID(a.ID)
	if err != nil {
		result(w, nil, err)
		return
	}
	s.recordAudit(r, a.Username, "auth.2fa_enable", "admin:"+a.Username, "ok", "TOTP 2FA enabled")
	reply(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"recovery_codes": plain,
		"admin":          updated,
	})
}

func (s *Server) disable2FA(w http.ResponseWriter, r *http.Request) {
	ip := s.subscriptionClientIP(r)
	now := time.Now()
	if s.loginLimiter != nil {
		if ok, retry := s.loginLimiter.allowIP(ip, now); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	var in struct {
		CurrentPassword string `json:"current_password"`
		Code            string `json:"code"`
	}
	if !body(w, r, &in) {
		return
	}
	a := r.Context().Value(adminKey{}).(model.Admin)
	if !a.TOTPEnabled {
		fail(w, http.StatusBadRequest, "2FA is not enabled")
		return
	}
	if s.loginLimiter != nil {
		if locked, retry := s.loginLimiter.checkLockout(ip, a.Username, now); locked {
			writeRateLimited(w, retry)
			return
		}
	}
	if !crypto.CheckPassword(a.PasswordHash, in.CurrentPassword) {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, a.Username, now)
		}
		s.recordAudit(r, a.Username, "auth.2fa_disable", "admin:"+a.Username, "failed", "incorrect current password")
		fail(w, http.StatusBadRequest, "current password is incorrect")
		return
	}
	_, ok, err := s.verifyAdminSecondFactor(a, in.Code)
	if err != nil {
		result(w, nil, err)
		return
	}
	if !ok {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, a.Username, now)
		}
		s.recordAudit(r, a.Username, "auth.2fa_disable", "admin:"+a.Username, "failed", "invalid verification code")
		fail(w, http.StatusBadRequest, "invalid verification code")
		return
	}
	if s.loginLimiter != nil {
		s.loginLimiter.recordSuccess(ip, a.Username)
	}
	if err := s.store.DisableAdminTOTP(a.ID); err != nil {
		result(w, nil, err)
		return
	}
	updated, err := s.store.AdminByID(a.ID)
	if err != nil {
		result(w, nil, err)
		return
	}
	s.recordAudit(r, a.Username, "auth.2fa_disable", "admin:"+a.Username, "ok", "TOTP 2FA disabled")
	reply(w, http.StatusOK, map[string]any{"status": "ok", "admin": updated})
}

func (s *Server) regenerateRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	ip := s.subscriptionClientIP(r)
	now := time.Now()
	if s.loginLimiter != nil {
		if ok, retry := s.loginLimiter.allowIP(ip, now); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	var in struct {
		CurrentPassword string `json:"current_password"`
		Code            string `json:"code"`
	}
	if !body(w, r, &in) {
		return
	}
	a := r.Context().Value(adminKey{}).(model.Admin)
	if !a.TOTPEnabled {
		fail(w, http.StatusBadRequest, "2FA is not enabled")
		return
	}
	if s.loginLimiter != nil {
		if locked, retry := s.loginLimiter.checkLockout(ip, a.Username, now); locked {
			writeRateLimited(w, retry)
			return
		}
	}
	if !crypto.CheckPassword(a.PasswordHash, in.CurrentPassword) {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, a.Username, now)
		}
		s.recordAudit(r, a.Username, "auth.2fa_recovery_rotate", "admin:"+a.Username, "failed", "incorrect current password")
		fail(w, http.StatusBadRequest, "current password is incorrect")
		return
	}
	step, ok := crypto.VerifyTOTPAtStep(a.TOTPSecret, in.Code, now)
	if !ok {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, a.Username, now)
		}
		s.recordAudit(r, a.Username, "auth.2fa_recovery_rotate", "admin:"+a.Username, "failed", "invalid verification code")
		fail(w, http.StatusBadRequest, "invalid verification code")
		return
	}
	consumed, err := s.store.ConsumeAdminTOTPStep(a.ID, step)
	if err != nil {
		result(w, nil, err)
		return
	}
	if !consumed {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, a.Username, now)
		}
		s.recordAudit(r, a.Username, "auth.2fa_recovery_rotate", "admin:"+a.Username, "failed", "verification code already used")
		fail(w, http.StatusBadRequest, "verification code already used; wait for the next code")
		return
	}
	if s.loginLimiter != nil {
		s.loginLimiter.recordSuccess(ip, a.Username)
	}
	plain, hashes, err := crypto.GenerateRecoveryCodes(8)
	if err != nil {
		result(w, nil, err)
		return
	}
	if err := s.store.UpdateAdminRecoveryHashes(a.ID, hashes); err != nil {
		result(w, nil, err)
		return
	}
	updated, err := s.store.AdminByID(a.ID)
	if err != nil {
		result(w, nil, err)
		return
	}
	s.recordAudit(r, a.Username, "auth.2fa_recovery_rotate", "admin:"+a.Username, "ok", "regenerated 8 recovery codes")
	reply(w, http.StatusOK, map[string]any{
		"status":         "ok",
		"recovery_codes": plain,
		"admin":          updated,
	})
}

func parseAuditFilter(r *http.Request, defaultLimit, maxLimit int) (db.AuditLogFilter, error) {
	q := r.URL.Query()
	filter := db.AuditLogFilter{
		Limit:  defaultLimit,
		Action: strings.TrimSpace(q.Get("action")),
		Status: strings.TrimSpace(q.Get("status")),
		Query:  strings.TrimSpace(q.Get("q")),
	}
	if filter.Status != "" && filter.Status != "ok" && filter.Status != "failed" {
		return filter, fmt.Errorf("invalid status")
	}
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

func (s *Server) listAuditLogs(w http.ResponseWriter, r *http.Request) {
	filter, err := parseAuditFilter(r, 50, 200)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	rows, err := s.store.QueryAuditLogs(filter, 200)
	result(w, rows, err)
}

func safeCSVCell(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}

func (s *Server) exportAuditLogs(w http.ResponseWriter, r *http.Request) {
	filter, err := parseAuditFilter(r, 500, 2000)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		format = "csv"
	}
	if format != "csv" && format != "json" {
		fail(w, http.StatusBadRequest, "format must be csv or json")
		return
	}
	rows, err := s.store.QueryAuditLogs(filter, 2000)
	if err != nil {
		result(w, nil, err)
		return
	}
	stamp := time.Now().UTC().Format("20060102-150405")
	w.Header().Set("Cache-Control", "no-store")
	if format == "json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="orbishub-audit-logs-%s.json"`, stamp))
		_ = json.NewEncoder(w).Encode(rows)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="orbishub-audit-logs-%s.csv"`, stamp))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "time_utc", "actor", "action", "target", "client_ip", "status", "detail", "user_agent"})
	for _, entry := range rows {
		_ = cw.Write([]string{
			strconv.FormatInt(entry.ID, 10),
			time.Unix(entry.CreatedAt, 0).UTC().Format(time.RFC3339),
			safeCSVCell(entry.Actor),
			safeCSVCell(entry.Action),
			safeCSVCell(entry.Target),
			safeCSVCell(entry.ClientIP),
			safeCSVCell(entry.Status),
			safeCSVCell(entry.Detail),
			safeCSVCell(entry.UserAgent),
		})
	}
	cw.Flush()
}
