package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/orbishub/orbishub/deploy"
	"github.com/orbishub/orbishub/internal/acme"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/version"
	"io"
	"io/fs"
	"log"
	"net/http"

	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Server struct {
	updateInFlight atomic.Bool
	realityProbes  nodeProbeLock
	http.Handler
	webMount     atomic.Pointer[url.URL]
	subPath      atomic.Pointer[string]
	settingsSnap atomic.Pointer[settingsSnapshot]
	cfg          config.HubConfig

	store                 *db.Store
	WS                    *WSManager
	restoreMu             sync.RWMutex
	gate                  sync.Mutex
	restoreEpoch          atomic.Uint64 // advanced under gate after a restore commits
	issuer                acme.Issuer
	certificateOps        nodeProbeLock
	certMu                sync.Mutex
	settingsMu            sync.Mutex
	inboundMu             sync.Mutex
	backupMu              sync.Mutex
	syncLocks             nodeSyncLocks
	initCancels           map[int64]context.CancelFunc
	pendingUpgrades       pendingUpgradeIndex
	latencyProbes         nodeProbeLock
	routeProbes           nodeProbeLock
	unlockProbes          nodeProbeLock
	ddnsSyncOps           nodeProbeLock
	subSyncOps            nodeProbeLock
	initLocks             nodeProbeLock
	externalPreviews      map[string]*externalPreview // guarded by gate
	classifier            *routeClassifier
	linkMu                sync.Mutex
	linkJobs              map[int64]*linkJob
	linkResults           map[int64]*linkJob
	notificationClient    *http.Client
	tgBotMu               sync.Mutex
	tgBotTokenCached      string
	tgBotUsernameCached   string
	externalSubClient     *http.Client
	warpClient            *http.Client
	ddnsClient            *http.Client
	ddnsEndpointOverride  *ddnsEndpoints
	assetCache            *assetCacheManager
	assetHTTPClient       *http.Client
	notificationsInFlight sync.Map
	offlineGrace          time.Duration
	offline               map[int64]*offlineAlert // protected by WS.mu
	loginLimiter          *loginGuard
	subLimiter            *ipLimiter
	wsLimiter             *ipLimiter
	ipGuard               *ipGuardTracker
	bgWG                  sync.WaitGroup
	OnRestart             func()
}

func (s *Server) goBackground(fn func()) {
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("background task panic: %v", rec)
			}
		}()
		fn()
	}()
}

// Close stops background timers and WebSocket sessions, then waits briefly for
// handler-spawned background goroutines before the database closes.
func (s *Server) Close() {
	s.discardLinkTests(0)
	s.resetOfflineAlerts()
	s.WS.Close()
	done := make(chan struct{})
	go func() {
		s.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}

func (s *Server) setSubPath(raw string) {
	v := strings.Trim(raw, "/")
	if v == "" {
		v = "sub"
	}
	s.subPath.Store(&v)
}

func (s *Server) currentSubPath() string {
	if p := s.subPath.Load(); p != nil {
		return *p
	}
	return "sub"
}

func cloneSettings(m model.SystemSettings) model.SystemSettings {
	m.Telegram.AdminUserIDs = slices.Clone(m.Telegram.AdminUserIDs)
	if m.LatencyTargets != nil {
		m.LatencyTargets = slices.Clone(m.LatencyTargets)
	}
	return m
}

type settingsSnapshot struct {
	gen      uint64
	settings model.SystemSettings
}

func (s *Server) setSettingsCache(m model.SystemSettings) {
	snap := settingsSnapshot{gen: s.store.SettingsGeneration(), settings: cloneSettings(m)}
	s.settingsSnap.Store(&snap)
}

func (s *Server) cachedSettings() (model.SystemSettings, error) {
	gen := s.store.SettingsGeneration()
	if p := s.settingsSnap.Load(); p != nil && p.gen == gen {
		return cloneSettings(p.settings), nil
	}
	m, err := s.store.GetAll()
	if err != nil {
		return m, err
	}
	// Only cache if no newer settings update or restore raced with GetAll.
	if s.store.SettingsGeneration() == gen {
		snap := settingsSnapshot{gen: gen, settings: cloneSettings(m)}
		s.settingsSnap.Store(&snap)
	}
	return m, nil
}

func BootstrapAdmin(cfg config.HubConfig, s *db.Store) (generated bool, err error) {
	n, e := s.AdminCount()
	if e != nil || n > 0 {
		return false, e
	}
	p := cfg.AdminPass
	if p == "" {
		generated = true
		p = crypto.RandomHex(16)
	} else if len(p) < 8 || len(p) > 72 {
		return false, errors.New("admin password must be 8 to 72 bytes")
	}
	h, e := crypto.HashPassword(p)
	if e != nil {
		return false, e
	}
	_, e = s.CreateAdmin(cfg.AdminUser, h)
	if e == nil && generated {
		log.Printf("Bootstrap administrator %s password: %s (change after login)", cfg.AdminUser, p)
	}
	return generated, e
}
func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, msg string) {
	reply(w, status, map[string]string{"error": msg})
}
func failCode(w http.ResponseWriter, status int, code, msg string) {
	reply(w, status, map[string]string{"error": msg, "code": code})
}
func result(w http.ResponseWriter, v any, e error) {
	if errors.Is(e, sql.ErrNoRows) {
		fail(w, 404, "not found")
	} else if e != nil {
		log.Printf("request failed: %v", e)
		fail(w, 500, "internal server error")
	} else {
		reply(w, 200, v)
	}
}

var ok = map[string]string{"status": "ok"}

func body(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeBody(w, r, v, false)
}
func optionalBody(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeBody(w, r, v, true)
}
func decodeBody(w http.ResponseWriter, r *http.Request, v any, optional bool) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	err := d.Decode(v)
	if optional && err == io.EOF {
		return true
	}
	if err != nil || d.Decode(new(any)) != io.EOF {
		fail(w, 400, "invalid JSON")
		return false
	}
	return true
}
func bearer(r *http.Request) string {
	scheme, t, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if strings.EqualFold(scheme, "Bearer") {
		return t
	}
	return ""
}

type adminKey struct{}
type restoreEpochKey struct{}

// Call while holding gate, after reading any request body.
func (s *Server) requestEpochCurrent(w http.ResponseWriter, r *http.Request) bool {
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	if s.restoreEpoch.Load() != epoch {
		fail(w, http.StatusConflict, "database restored during request")
		return false
	}
	return true
}

func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Authentication itself reads SQLite and may wait behind a restore.
		epoch := s.restoreEpoch.Load()
		c, e := crypto.ParseJWT(s.cfg.JWTSecret, bearer(r))
		if e != nil || s.cfg.JWTSecret == "" {
			fail(w, 401, "unauthorized")
			return
		}
		a, e := s.store.AdminByID(c.AdminID)
		if e != nil || !crypto.EqualConstantTime(c.Session, crypto.AdminSession(s.cfg.JWTSecret, a.PasswordHash, a.SessionVersion)) {
			fail(w, 401, "unauthorized")
			return
		}
		ctx := context.WithValue(r.Context(), restoreEpochKey{}, epoch)
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, adminKey{}, a)))
	})
}
func NewServer(cfg config.HubConfig, store *db.Store, webFS fs.FS) *Server {
	r := chi.NewRouter()
	latest, err := store.LatestLatencyByNode()
	if err != nil {
		log.Printf("restore node latency: %v", err)
		latest = make(map[int64]model.NodeLatency)
	}
	routes, err := store.ListNodeRoutes()
	if err != nil {
		log.Printf("restore node routes: %v", err)
		routes = make(map[int64]model.NodeRoute)
	}
	unlockProbes, err := store.ListNodeUnlockProbes()
	if err != nil {
		log.Printf("restore node unlock probes: %v", err)
		unlockProbes = make(map[int64]model.NodeUnlockProbe)
	}
	s := &Server{Handler: r, cfg: cfg, store: store, classifier: newRouteClassifier(nil),
		WS:           &WSManager{peers: map[int64]*peer{}, retired: map[string]*peer{}, latency: latest, routes: routes, unlockProbes: unlockProbes},
		loginLimiter: newLoginGuard(),
		subLimiter:   newIPLimiter(2, 30),
		wsLimiter:    newIPLimiter(2, 30),
		ipGuard:      newIPGuardTracker(),
		assetCache:   newAssetCacheManager()}
	s.setSubPath("sub")
	if settings, err := store.GetAll(); err != nil {
		log.Printf("load public URL: %v", err)
	} else {
		s.setSettingsCache(settings)
		s.setWebMount(settings.HubPublicURL)
		s.setSubPath(settings.SubPath)
	}
	if err := store.ReconcileTasksOnStartup(); err != nil {
		log.Printf("reconcile tasks on startup: %v", err)
	}
	if err := store.ReconcileInitializationsOnStartup(); err != nil {
		log.Printf("reconcile initializations on startup: %v", err)
	}
	s.offlineGrace = 30 * time.Second
	s.offline = make(map[int64]*offlineAlert)
	s.WS.onDisconnect = s.scheduleOfflineLocked
	if queued, err := store.QueuedTasks(); err != nil {
		log.Printf("read queued tasks: %v", err)
	} else if len(queued) > 0 {
		s.goBackground(func() { s.resumeQueuedTasks(queued, 0) })
	}
	r.Use(middleware.Recoverer)
	compressor := middleware.Compress(5,
		"text/html",
		"text/css",
		"text/plain",
		"text/javascript",
		"application/javascript",
		"application/json",
		"application/yaml",
		"text/yaml",
		"image/svg+xml",
		"text/x-shellscript",
	)
	r.Use(func(next http.Handler) http.Handler {
		compressed := compressor(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Upgrade") != "" || strings.HasPrefix(r.URL.Path, "/ws/") {
				next.ServeHTTP(w, r)
				return
			}
			compressed.ServeHTTP(w, r)
		})
	})
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
			h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'")
			if r.TLS != nil || (s.isTrustedProxyPeer(r) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")) {
				h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
			}
			next.ServeHTTP(w, r)
		})
	})
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			o := r.Header.Get("Origin")
			for _, allow := range cfg.CORSOrigins {
				if o != "" && o == strings.TrimSpace(allow) {
					w.Header().Add("Vary", "Origin")
					w.Header().Set("Access-Control-Allow-Origin", o)
					w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Rider-Session, X-Backup-Passphrase, X-Backup-Passphrase-Base64")
					w.Header().Set("Access-Control-Expose-Headers", "Content-Disposition, X-Backup-Encrypted, X-Export-Count")
					w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
					if r.Method == "OPTIONS" {
						w.WriteHeader(204)
						return
					}
					break
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]string{"status": "ok", "version": version.Version})
	})
	serveScript := func(script string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = io.WriteString(w, script)
		}
	}
	r.Get("/install/agent.sh", serveScript(deploy.AgentInstallScript))
	r.Get("/install/host.sh", serveScript(deploy.HostInstallScript))
	r.Get("/install/agent-docker.sh", serveScript(deploy.DockerInstallScript))
	r.Get("/install/assets/{component}/{version}/{os}/{arch}", s.serveCachedAsset)
	issuer := acme.NewLegoIssuer(cfg.DataDir)
	s.issuer = issuer
	r.Get("/.well-known/acme-challenge/{token}", issuer.ServeHTTP)
	r.Get("/ws/agent", s.gateway)
	r.Post("/api/agent/enroll", s.agentEnroll)
	r.Post("/api/agent/install-events", s.postAgentInstallEvent)
	r.Post("/api/auth/login", s.login)
	r.Post("/api/auth/login/2fa", s.login2FA)
	a := r.With(s.auth, s.auditMiddleware)
	s.securityRoutes(a)
	a.Get("/api/nodes/{id}/link-test", s.linkStatus)
	a.Post("/api/nodes/{id}/link-test", s.linkStart)
	a.Post("/api/nodes/{id}/link-test/cancel", s.linkCancel)
	s.kernelRoutes(a)
	s.fleetRoutes(a)
	a.Put("/api/nodes/{id}/routing", s.nodeRouting)
	a.Put("/api/nodes/{id}/ddns", s.nodeDDNS)
	a.Post("/api/nodes/{id}/ddns/sync", s.syncNodeDDNSHandler)
	a.Post("/api/tools/warp/register", s.registerWarpHandler)
	a.Post("/api/tools/warp/parse-conf", s.parseWireGuardConfHandler)
	a.Get("/api/external-nodes", s.externalNodes)
	a.Post("/api/external-nodes", s.externalNodes)
	a.Post("/api/external-nodes/import", s.importExternalNodes)
	a.Post("/api/external-nodes/batch-delete", s.batchDeleteExternalNodes)
	a.Post("/api/external-nodes/visibility", s.externalVisibility)
	a.Get("/api/external-subscriptions/{id}/access", s.externalAccess)
	a.Put("/api/external-nodes/{id}", s.externalNodes)
	a.Delete("/api/external-nodes/{id}", s.externalNodes)
	a.Get("/api/external-subscriptions", s.externalSubscriptions)
	a.Post("/api/external-subscriptions", s.externalSubscriptions)
	a.Put("/api/external-subscriptions/{id}", s.externalSubscriptions)
	a.Delete("/api/external-subscriptions/{id}", s.externalSubscriptions)
	a.Post("/api/external-subscriptions/{id}/sync", s.syncExternalSubscriptionHandler)
	a.Get("/api/external-subscriptions/{id}/versions", s.externalVersions)
	a.Post("/api/external-subscriptions/{id}/rollback", s.externalVersions)
	a.Get("/api/relays", s.relays)
	a.Post("/api/relays", s.relays)
	a.Put("/api/relays/{id}", s.relays)
	a.Delete("/api/relays/{id}", s.relays)
	a.Post("/api/relays/{id}/probe", s.probeRelayHandler)
	s.certRoutes(a)
	s.userRoutes(a)
	s.policyGroupRoutes(a)
	s.nodeQuotaRoutes(a)
	a.Get("/api/users/{id}/pull-logs", s.userPullLogs)
	s.templateRoutes(a)
	r.Get("/api/public/sub/{token}", s.publicSubscription)
	r.Post("/api/public/sub/{token}/reset-token", s.publicResetSubToken)
	r.Post("/api/public/sub/{token}/tg-bind-code", s.publicCreateTGBindCode)
	r.Put("/api/public/sub/{token}/tg-binding", s.publicUpdateTGBinding)
	r.Delete("/api/public/sub/{token}/tg-binding", s.publicDeleteTGBinding)
	a.Get("/api/traffic/summary", s.summary)
	a.Get("/api/auth/me", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, r.Context().Value(adminKey{})) })
	a.Put("/api/auth/password", s.password)
	a.Get("/api/dashboard", s.dashboard)
	a.Get("/api/nodes", s.nodes)
	a.Post("/api/nodes", s.nodes)
	a.Post("/api/nodes/preview", s.previewCreateNode)
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		a.MethodFunc(method, "/api/nodes/{id}", s.node)
	}
	a.Post("/api/nodes/{id}/impact", s.nodeImpact)
	a.Post("/api/nodes/{id}/detect-addresses", s.detectNodeAddresses)
	a.Post("/api/nodes/{id}/reset-token", s.reset)
	a.Post("/api/nodes/{id}/probe", s.probeNow)
	a.Post("/api/nodes/{id}/reality-sni/probe", s.probeRealitySNI)
	a.Post("/api/nodes/{id}/reality-sni/verify", s.verifyRealitySNI)
	a.Get("/api/nodes/{id}/route", s.getNodeRoute)
	a.Post("/api/nodes/{id}/route/probe", s.probeNodeRoute)
	a.Get("/api/nodes/{id}/unlock-probe", s.getNodeUnlockProbe)
	a.Post("/api/nodes/{id}/unlock-probe", s.probeNodeUnlock)
	a.Put("/api/nodes/{id}/latency-targets", s.nodeLatencyTargets)
	a.Get("/api/nodes/{id}/latency/history", s.latencyHistory)
	a.Get("/api/nodes/{id}/install", s.install)
	a.Get("/api/nodes/{id}/initialization", s.getNodeInitialization)
	a.Post("/api/nodes/{id}/initialization/{action}", s.actionNodeInitialization)
	s.enrollmentMaintenanceRoutes(a)
	s.taskRoutes(a)
	s.metricsPoolsRoutes(a)
	s.revisionRoutes(a)
	s.cloneAndHostTemplateRoutes(a)
	s.portalInvitesRoutes(a, r)
	s.financeForecastRoutes(a)
	a.Get("/api/settings", s.settings)
	a.Put("/api/settings", s.settings)
	a.Get("/api/system/update", s.systemUpdateStatus)
	a.Post("/api/system/update", s.triggerSystemUpdate)
	a.Get("/api/assets/cache", s.listAssetCacheHandler)
	a.Post("/api/assets/cache/prefetch", s.prefetchAssetCacheHandler)
	a.Delete("/api/assets/cache", s.clearAssetCacheHandler)
	a.Post("/api/nodes/{id}/upgrade", s.upgradeNodeAgent)
	a.Post("/api/notifications/test", s.testNotification)
	a.Post("/api/notifications/test-channel", s.testChannelNotification)
	a.Get("/api/notifications/preview", s.previewNotifications)
	a.Get("/api/notifications/logs", s.notificationLogs)
	a.Get("/api/backup/export", s.exportBackup)
	a.Post("/api/backup/restore", s.restoreBackup)
	a.Post("/api/backup/run", s.runBackupNow)
	a.Get("/api/backup/snapshots", s.listBackupSnapshots)
	a.Get("/api/backup/snapshots/{name}", s.downloadBackupSnapshot)
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) { fail(w, 405, "method not allowed") })
	if webFS != nil {
		assets := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			name := strings.TrimPrefix(r.URL.Path, "/")
			if !fs.ValidPath(name) {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeFileFS(w, r, webFS, name)
		})
		r.Get("/assets/*", assets)
		r.Head("/assets/*", assets)
	}
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if s.dynamicSubscription(w, r, webFS) {
			return
		}
		if webFS == nil || r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") || r.Method != "GET" && r.Method != "HEAD" {
			fail(w, 404, "not found")
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if st, e := fs.Stat(webFS, name); e != nil || !st.Mode().IsRegular() {
			name = "index.html"
		}
		if name == "index.html" {
			s.serveIndex(w, r, webFS)
			return
		}
		http.ServeFileFS(w, r, webFS, name)
	})
	s.Handler = s.withWebMount(r)
	return s
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := s.subscriptionClientIP(r)
	now := time.Now()
	if s.loginLimiter != nil {
		if ok, retry := s.loginLimiter.allowIP(ip, now); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TOTPCode string `json:"totp_code"`
		Code     string `json:"code"`
	}
	if !body(w, r, &in) {
		return
	}
	if s.loginLimiter != nil {
		if locked, retry := s.loginLimiter.checkLockout(ip, in.Username, now); locked {
			writeRateLimited(w, retry)
			return
		}
	}
	a, e := s.store.AdminByUsername(in.Username)
	if e != nil {
		crypto.DummyCheckPassword(in.Password)
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, in.Username, now)
		}
		s.recordAudit(r, in.Username, "auth.login_failed", "admin:"+in.Username, "failed", "invalid credentials")
		fail(w, 401, "invalid credentials")
		return
	}
	if !crypto.CheckPassword(a.PasswordHash, in.Password) {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, in.Username, now)
		}
		s.recordAudit(r, a.Username, "auth.login_failed", "admin:"+a.Username, "failed", "invalid credentials")
		fail(w, 401, "invalid credentials")
		return
	}
	if a.TOTPEnabled {
		code := strings.TrimSpace(in.TOTPCode)
		if code == "" {
			code = strings.TrimSpace(in.Code)
		}
		if code == "" {
			ch, err := crypto.IssueChallengeJWT(s.cfg.JWTSecret, a.ID, a.Username, crypto.AdminSession(s.cfg.JWTSecret, a.PasswordHash, a.SessionVersion), 5*time.Minute)
			result(w, map[string]any{"requires_2fa": true, "challenge_token": ch}, err)
			return
		}
		usedRecovery, ok, err := s.verifyAdminSecondFactor(a, code)
		if err != nil {
			result(w, nil, err)
			return
		}
		if !ok {
			if s.loginLimiter != nil {
				s.loginLimiter.recordFailure(ip, a.Username, now)
			}
			s.recordAudit(r, a.Username, "auth.2fa_failed", "admin:"+a.Username, "failed", "invalid 2FA code")
			fail(w, 401, "invalid verification code")
			return
		}
		if usedRecovery {
			if refreshed, rerr := s.store.AdminByID(a.ID); rerr == nil {
				a = refreshed
			}
		}
	}
	if s.loginLimiter != nil {
		s.loginLimiter.recordSuccess(ip, in.Username)
	}
	s.recordAudit(r, a.Username, "auth.login", "admin:"+a.Username, "ok", "logged in")
	t, e := crypto.IssueJWT(s.cfg.JWTSecret, a.ID, a.Username, crypto.AdminSession(s.cfg.JWTSecret, a.PasswordHash, a.SessionVersion), 24*time.Hour)
	result(w, map[string]any{"token": t, "admin": a}, e)
}
func (s *Server) password(w http.ResponseWriter, r *http.Request) {
	ip := s.subscriptionClientIP(r)
	now := time.Now()
	if s.loginLimiter != nil {
		if ok, retry := s.loginLimiter.allowIP(ip, now); !ok {
			writeRateLimited(w, retry)
			return
		}
	}
	var in struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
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
	if !crypto.CheckPassword(a.PasswordHash, in.Current) {
		if s.loginLimiter != nil {
			s.loginLimiter.recordFailure(ip, a.Username, now)
		}
		fail(w, 400, "current password is incorrect")
		return
	}
	if len(in.New) < 8 || len(in.New) > 72 {
		fail(w, 400, "password must be 8 to 72 bytes")
		return
	}
	if s.loginLimiter != nil {
		s.loginLimiter.recordSuccess(ip, a.Username)
	}
	h, e := crypto.HashPassword(in.New)
	if e == nil {
		e = s.store.UpdatePassword(a.ID, a.PasswordHash, h)
	}
	if e != nil {
		result(w, nil, e)
		return
	}
	s.recordAudit(r, a.Username, "auth.password_change", "admin:"+a.Username, "ok", "password updated")
	t, e := crypto.IssueJWT(s.cfg.JWTSecret, a.ID, a.Username, crypto.AdminSession(s.cfg.JWTSecret, h, a.SessionVersion), 24*time.Hour)
	result(w, map[string]string{"status": "ok", "token": t}, e)
}
