package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
)

const (
	maxBackupBytes = 64 << 20
	// Base64 adds one third, plus GCM authentication and the JSON envelope.
	maxBackupFileBytes = 86 << 20
)

var (
	errRestoreConflict = errors.New("database restored during request")
	backupSnapshotName = regexp.MustCompile(`^(orbishub|nodahub)-backup-[0-9]{8}-[0-9]{6}(-[0-9a-f]{12})?([.]enc)?[.]json$`)
	errBackupJSONSize  = errors.New("configuration exceeds the 64 MiB JSON backup limit; use a consistent SQLite backup")
	errBackupFileSize  = errors.New("encrypted backup exceeds 86 MiB")
)

func backupPassphrase(r *http.Request) (string, error) {
	legacy := r.Header.Values("X-Backup-Passphrase")
	encoded := r.Header.Values("X-Backup-Passphrase-Base64")
	if len(legacy)+len(encoded) > 1 {
		return "", errors.New("conflicting backup passphrase headers")
	}
	if len(encoded) == 0 {
		return strings.TrimSpace(r.Header.Get("X-Backup-Passphrase")), nil
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(encoded[0])
	if err != nil || !utf8.Valid(raw) || strings.TrimSpace(string(raw)) == "" {
		return "", errors.New("invalid encoded backup passphrase")
	}
	return strings.TrimSpace(string(raw)), nil
}

func (s *Server) decodeAndValidateBackup(plain []byte) (*db.Backup, error) {
	decoder := json.NewDecoder(bytes.NewReader(plain))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	var b db.Backup
	err := decoder.Decode(&b)
	if err == nil {
		err = decoder.Decode(new(any))
		if err == io.EOF {
			err = nil
		} else if err == nil {
			err = db.ErrInvalidBackup
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: invalid backup JSON", db.ErrInvalidBackup)
	}
	if b.Data == nil {
		return nil, fmt.Errorf("%w: missing backup data", db.ErrInvalidBackup)
	}
	if err := s.validateBackupSettings(b.Data.Settings); err != nil {
		return nil, err
	}
	if err := s.validateBackupExternalSubscriptions(b.Data.ExternalSubscriptions); err != nil {
		return nil, err
	}
	if err := b.Validate(); err != nil {
		return nil, err
	}
	return &b, nil
}

type backupPayload struct {
	data      []byte
	filename  string
	encrypted bool
	capacity  model.BackupCapacity
}

func (s *Server) buildBackupPayload(ctx context.Context, passphrase string) (backupPayload, error) {
	var payload backupPayload
	var buf bytes.Buffer
	stats, err := s.store.StreamExportBackup(ctx, &buf, maxBackupBytes)
	if err != nil {
		if errors.Is(err, db.ErrBackupTooLarge) {
			payload.capacity.LimitExceeded = true
			return payload, errBackupJSONSize
		}
		return payload, err
	}
	raw := buf.Bytes()
	size := &payload.capacity
	size.JSONBytes = stats.TotalBytes
	for tbl, sz := range stats.TableBytes {
		if sz > size.LargestTableBytes {
			size.LargestTable, size.LargestTableBytes = tbl, sz
		}
	}
	if stats.TotalBytes >= maxBackupBytes*3/4 {
		log.Printf("backup size warning: %s / %s (%.1f%% of limit; largest table %s=%s)",
			notify.FormatBytes(stats.TotalBytes), notify.FormatBytes(maxBackupBytes),
			float64(stats.TotalBytes)*100/float64(maxBackupBytes), size.LargestTable, notify.FormatBytes(size.LargestTableBytes))
	}
	// The store validates rows as it streams. Apply the Hub-specific checks to
	// metadata from that same transaction before publishing or pruning anything.
	if err := s.validateBackupSettings(stats.Settings); err != nil {
		return payload, err
	}
	if err := s.validateBackupExternalSubscriptions(stats.ExternalSubscriptions); err != nil {
		return payload, err
	}
	ts := stats.ExportedAt.Format("20060102-150405")
	payload.filename = fmt.Sprintf("orbishub-backup-%s.json", ts)
	if trimmed := strings.TrimSpace(passphrase); trimmed != "" {
		enc, err := crypto.EncryptBackup(raw, trimmed)
		if err != nil {
			return payload, err
		}
		if len(enc) > maxBackupFileBytes {
			size.LimitExceeded = true
			return payload, errBackupFileSize
		}
		payload.encrypted = true
		payload.filename = fmt.Sprintf("orbishub-backup-%s.enc.json", ts)
		raw = enc
	}
	payload.data = raw
	return payload, nil
}

func (s *Server) exportBackup(w http.ResponseWriter, r *http.Request) {
	passphrase, err := backupPassphrase(r)
	if err != nil || (r.URL.Query().Get("encrypted") == "1" && passphrase == "") {
		fail(w, 400, "invalid or missing backup passphrase")
		return
	}
	payload, err := s.buildBackupPayload(r.Context(), passphrase)
	if err != nil {
		if errors.Is(err, db.ErrInvalidBackup) {
			fail(w, http.StatusConflict, err.Error()+"; correct the setting before export")
			return
		}
		if payload.capacity.LimitExceeded {
			failCode(w, http.StatusRequestEntityTooLarge, "backup_too_large", err.Error())
			return
		}
		result(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Backup-Size-Bytes", strconv.Itoa(len(payload.data)))
	w.Header().Set("X-Backup-Limit-Bytes", strconv.Itoa(maxBackupBytes))
	w.Header().Set("X-Backup-JSON-Bytes", strconv.FormatInt(payload.capacity.JSONBytes, 10))
	w.Header().Set("X-Backup-Largest-Table", payload.capacity.LargestTable)
	w.Header().Set("X-Backup-Largest-Table-Bytes", strconv.FormatInt(payload.capacity.LargestTableBytes, 10))
	if payload.encrypted {
		w.Header().Set("X-Backup-Encrypted", "1")
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, payload.filename))
	w.Write(payload.data)
}

func (s *Server) backupsDir() string {
	base := s.cfg.DataDir
	if base == "" {
		base = "."
	}
	return filepath.Join(base, "backups")
}

func (s *Server) listBackupSnapshots(w http.ResponseWriter, r *http.Request) {
	dir := s.backupsDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		reply(w, http.StatusOK, []model.BackupSnapshot{})
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	out := make([]model.BackupSnapshot, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !backupSnapshotName.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		out = append(out, model.BackupSnapshot{
			Name:      entry.Name(),
			Size:      info.Size(),
			Encrypted: strings.HasSuffix(entry.Name(), ".enc.json"),
			CreatedAt: info.ModTime().Unix(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt > out[j].CreatedAt
	})
	reply(w, http.StatusOK, out)
}

func (s *Server) downloadBackupSnapshot(w http.ResponseWriter, r *http.Request) {
	rawName := chi.URLParam(r, "name")
	name := filepath.Base(rawName)
	if rawName != name || !backupSnapshotName.MatchString(name) {
		fail(w, http.StatusBadRequest, "invalid snapshot name")
		return
	}
	baseDir := filepath.Clean(s.backupsDir())
	full := filepath.Clean(filepath.Join(baseDir, name))
	if !strings.HasPrefix(full, baseDir+string(filepath.Separator)) {
		fail(w, http.StatusBadRequest, "invalid snapshot path")
		return
	}
	file, err := os.Open(full)
	if errors.Is(err, os.ErrNotExist) {
		fail(w, http.StatusNotFound, "snapshot not found")
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		result(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	http.ServeContent(w, r, name, info.ModTime(), file)
}

func (s *Server) runBackupNow(w http.ResponseWriter, r *http.Request) {
	res, err := s.executeScheduledBackup(r.Context(), true, nil)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	reply(w, http.StatusOK, res)
}

// A new cycle includes every destination, even if one failed throughout the previous cycle.
func backupTargets(cfg model.BackupScheduleConfig, manual bool, now int64) ([]string, bool) {
	if !manual && !cfg.Enabled {
		return nil, false
	}
	interval := int64(24 * time.Hour / time.Second)
	if cfg.Interval == "weekly" {
		interval *= 7
	}
	// Old schedules only recorded the last attempt and its outcome.
	last := cfg.LastFullAttemptAt
	if last == 0 && cfg.LastStatus == "ok" {
		last = cfg.LastRunAt
	}
	retry := !manual && last > 0 && now-last < interval
	if retry && (cfg.NextRetryAt == 0 || now < cfg.NextRetryAt) {
		return nil, false
	}
	pending := strings.Split(cfg.RetryTargets, ",")
	var targets []string
	for _, target := range []struct {
		name    string
		enabled bool
	}{{"local", cfg.TargetLocal}, {"telegram", cfg.TargetTelegram}, {"webdav", cfg.TargetWebDAV}} {
		if target.enabled && (!retry || slices.Contains(pending, target.name)) {
			targets = append(targets, target.name)
		}
	}
	return targets, retry
}

func (s *Server) executeScheduledBackup(ctx context.Context, manual bool, admin *telegramAdmin) (map[string]any, error) {
	s.backupMu.Lock()
	defer s.backupMu.Unlock()
	epoch := s.restoreEpoch.Load()
	settings, err := s.store.GetAll()
	if err != nil {
		return nil, err
	}
	cfg := settings.BackupSchedule
	targets, retry := backupTargets(cfg, manual, time.Now().Unix())
	if admin != nil {
		// Recheck after waiting for another backup. Only record destination
		// names from the exact configuration used for this delivery.
		if admin.epoch != epoch || !admin.authorized(settings.Telegram) {
			return nil, errors.New("Telegram administrator authorization changed")
		}
		admin.backupTargets = slices.Clone(targets)
	}
	if !manual && len(targets) == 0 {
		return nil, nil
	}
	payload, err := s.buildBackupPayload(ctx, cfg.Passphrase)
	// Restore updates the epoch after committing the entire database. Wait for
	// an in-flight restore before using pre-restore delivery settings.
	s.restoreMu.RLock()
	current := s.restoreEpoch.Load() == epoch
	s.restoreMu.RUnlock()
	if !current {
		return nil, errors.New("database restored during backup")
	}
	if err != nil {
		s.recordBackupRunStatus(epoch, cfg, retry, targets, err.Error(), payload.capacity)
		return nil, err
	}
	data, encrypted := payload.data, payload.encrypted
	filename := strings.Replace(payload.filename, ".", "-"+crypto.RandomHex(6)+".", 1)
	var delivered []string
	var errs []string
	if slices.Contains(targets, "local") {
		dir := s.backupsDir()
		if err := os.MkdirAll(dir, 0700); err != nil {
			errs = append(errs, "local mkdir: "+err.Error())
		} else if err := writeFileAtomic(filepath.Join(dir, filename), data, 0600); err != nil {
			errs = append(errs, "local write: "+err.Error())
		} else {
			delivered = append(delivered, "local")
			s.pruneLocalBackups(dir, max(cfg.Retention, 1))
		}
	}
	if slices.Contains(targets, "telegram") {
		if !encrypted {
			errs = append(errs, "telegram: encrypted backup required")
		} else if !settings.Telegram.Enabled || settings.Telegram.BotToken == "" || settings.Telegram.ChatID == "" {
			errs = append(errs, "telegram: not configured")
		} else {
			caption := fmt.Sprintf("OrbisHub 自动备份 · %s (AES-256-GCM 加密, %s)", filename, notify.FormatBytes(int64(len(data))))
			if err := notify.SendTelegramDocument(ctx, s.notificationClient, settings.Telegram, filename, data, caption); err != nil {
				errs = append(errs, "telegram: "+err.Error())
			} else {
				delivered = append(delivered, "telegram")
			}
		}
	}
	if slices.Contains(targets, "webdav") {
		if strings.TrimSpace(cfg.WebDAVURL) == "" {
			errs = append(errs, "webdav: URL not configured")
		} else if s.notificationClient == nil && notify.ValidatePublicURL(cfg.WebDAVURL, "WebDAV") != nil {
			errs = append(errs, "webdav: URL must target a public host")
		} else if err := notify.UploadWebDAV(ctx, s.notificationClient, cfg.WebDAVURL, cfg.WebDAVUsername, cfg.WebDAVPassword, filename, data); err != nil {
			errs = append(errs, "webdav: "+err.Error())
		} else {
			delivered = append(delivered, "webdav")
		}
	}
	if len(delivered) == 0 && len(errs) == 0 {
		errs = append(errs, "select at least one backup target")
	}
	if len(errs) > 0 {
		msg := strings.Join(errs, "; ")
		if len(delivered) > 0 {
			msg = "delivered to " + strings.Join(delivered, ", ") + "; " + msg
		}
		pending := slices.DeleteFunc(targets, func(t string) bool { return slices.Contains(delivered, t) })
		s.recordBackupRunStatus(epoch, cfg, retry, pending, msg, payload.capacity)
		return nil, errors.New(msg)
	}
	s.recordBackupRunStatus(epoch, cfg, retry, nil, "", payload.capacity)
	return map[string]any{
		"status":    "ok",
		"filename":  filename,
		"size":      len(data),
		"limit":     maxBackupBytes,
		"encrypted": encrypted,
		"delivered": delivered,
	}, nil
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".orbishub-backup-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *Server) pruneLocalBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type item struct {
		name string
		mod  time.Time
	}
	var files []item
	for _, e := range entries {
		if !e.Type().IsRegular() || !backupSnapshotName.MatchString(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, item{name: e.Name(), mod: info.ModTime()})
		}
	}
	if len(files) <= keep {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	for _, f := range files[keep:] {
		_ = os.Remove(filepath.Join(dir, f.name))
	}
}

func (s *Server) recordBackupRunStatus(epoch uint64, cfg model.BackupScheduleConfig, retry bool, pending []string, errMsg string, capacity model.BackupCapacity) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if s.restoreEpoch.Load() != epoch {
		return
	}
	m, err := s.store.GetAll()
	if err != nil {
		return
	}
	if m.BackupSchedule != cfg {
		return
	}
	run := &m.BackupSchedule.BackupRunState
	run.LastCapacity = capacity
	run.LastRunAt = time.Now().Unix()
	if !retry {
		run.LastFullAttemptAt = run.LastRunAt
	}
	run.LastError = errMsg
	run.RetryTargets = strings.Join(pending, ",")
	if errMsg != "" {
		run.LastStatus = "failed"
		run.NextRetryAt = run.LastRunAt + int64(15*time.Minute/time.Second)
	} else {
		run.LastStatus = "ok"
		run.LastSuccessAt = run.LastRunAt
		run.NextRetryAt = 0
	}
	if err := s.store.SetManyWithProbeChanges(m, nil); err != nil {
		log.Printf("update backup run status: %v", err)
		return
	}
	s.setSettingsCache(m)
}

func (s *Server) validateBackupSettings(settings map[string]string) error {
	for k, v := range settings {
		var valid bool
		switch k {
		case "sub_path":
			valid = validateSubPath(v) == nil
		case "default_theme":
			valid = v == "dark" || v == "light" || v == "system"
		case "hub_public_url":
			valid = validPublicURL(v)
		case "github_proxy":
			valid = model.ValidGitHubProxy(v)
		case "traffic_retention_days":
			n, err := strconv.Atoi(v)
			valid = err == nil && n >= 0
		case "sub_auto_region_groups", "portal_allow_token_reset",
			"feature_billing", "feature_invites", "feature_shared_pools",
			"feature_self_renewal", "feature_tg_rider_bind", "feature_host_costs", "feature_portal":
			valid = v == "0" || v == "1" || v == "true" || v == "false"
		case "unlock_probe_schedule_hours":
			n, err := strconv.Atoi(v)
			valid = err == nil && n >= 0 && n <= 168
		case "portal_announcement":
			valid = utf8.RuneCountInString(v) <= 2000
		case "latency_targets":
			var targets []model.LatencyTarget
			valid = json.Unmarshal([]byte(v), &targets) == nil && targets != nil && validateLatencyTargets(targets) == nil
		case "telegram_config":
			config := model.DefaultTelegramConfig()
			target := &config
			valid = json.Unmarshal([]byte(v), &target) == nil && target != nil && target.Validate() == nil
			if valid && s.notificationClient == nil {
				valid = notify.ValidatePublicAPIBase(target.APIBase) == nil
			}
		case "webhook_config":
			var cfg model.WebhookConfig
			valid = (v == "" || json.Unmarshal([]byte(v), &cfg) == nil) && cfg.Validate() == nil
			if valid && s.notificationClient == nil {
				valid = notify.ValidatePublicURL(cfg.URL, "Webhook") == nil
			}
		case "bark_config":
			cfg := model.DefaultBarkConfig()
			valid = (v == "" || json.Unmarshal([]byte(v), &cfg) == nil) && cfg.Validate() == nil
			if valid && s.notificationClient == nil {
				valid = notify.ValidatePublicURL(cfg.URL, "Bark") == nil
			}
		case "backup_schedule":
			cfg := model.DefaultBackupScheduleConfig()
			valid = (v == "" || json.Unmarshal([]byte(v), &cfg) == nil) && cfg.Validate() == nil
			if valid && s.notificationClient == nil {
				valid = notify.ValidatePublicURL(cfg.WebDAVURL, "WebDAV") == nil
			}
		default:
			return fmt.Errorf("%w: unknown setting %s", db.ErrInvalidBackup, k)
		}
		if !valid {
			return fmt.Errorf("%w: invalid setting %s", db.ErrInvalidBackup, k)
		}
	}
	return nil
}

func (s *Server) validateBackupExternalSubscriptions(subs []model.ExternalSubscription) error {
	for _, es := range subs {
		if err := s.validateSubscriptionURL(es.URL); err != nil {
			return fmt.Errorf("%w: external_subscriptions %d: %v", db.ErrInvalidBackup, es.ID, err)
		}
	}
	return nil
}

func (s *Server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	passphrase, err := backupPassphrase(r)
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	if r.ContentLength > maxBackupFileBytes {
		fail(w, 413, "backup file exceeds 86 MiB")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBackupFileBytes))
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			fail(w, http.StatusRequestEntityTooLarge, "backup file exceeds 86 MiB")
		} else {
			fail(w, http.StatusBadRequest, "failed to read backup")
		}
		return
	}
	plain, _, decErr := crypto.DecryptBackup(raw, passphrase)
	if decErr != nil {
		fail(w, http.StatusBadRequest, decErr.Error())
		return
	}
	if len(plain) > maxBackupBytes {
		fail(w, 413, "backup JSON exceeds 64 MiB")
		return
	}
	parsed, err := s.decodeAndValidateBackup(plain)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	b := *parsed
	if r.URL.Query().Get("preview") == "1" {
		impact, err := s.store.RestoreImpact(r.Context())
		if err != nil {
			result(w, nil, err)
			return
		}
		missing := []string{}
		if b.FormatRevision == 0 {
			for name, n := range b.Data.Counts() {
				if _, ok := b.Counts[name]; !ok && n == 0 && name != "sequences" {
					missing = append(missing, name)
				}
			}
			sort.Strings(missing)
		}
		reply(w, 200, map[string]any{"counts": b.Data.Counts(), "missing": missing, "overwritten": impact, "exported_at": b.ExportedAt, "app_version": b.AppVersion, "hub_public_url": b.Data.Settings["hub_public_url"]})
		return
	}
	err = s.installBackup(r.Context(), &b)
	if errors.Is(err, errRestoreConflict) {
		fail(w, 409, err.Error())
		return
	}
	if errors.Is(err, db.ErrInvalidBackup) {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"status": "ok", "counts": b.Data.Counts(), "hub_public_url": b.Data.Settings["hub_public_url"]})
}

func (s *Server) installBackup(ctx context.Context, b *db.Backup) error {
	// Exclude certificate commits until the restored rows and their epoch match.
	s.certMu.Lock()
	defer s.certMu.Unlock()
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	s.gate.Lock()
	defer s.gate.Unlock()
	if epoch, ok := ctx.Value(restoreEpochKey{}).(uint64); ok && epoch != s.restoreEpoch.Load() {
		return errRestoreConflict
	}
	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	// Freeze command registration and session membership across commit. In-flight
	// socket writes complete before stopOnly becomes the peer's final write mode.
	m := s.WS
	m.mu.Lock()
	connected := make([]string, 0, len(m.peers))
	for _, q := range m.peers {
		connected = append(connected, q.token)
	}
	if err := s.store.RestoreBackup(ctx, b, connected...); err != nil {
		m.mu.Unlock()
		return err
	}
	s.restoreEpoch.Add(1)
	restored := make(map[string]bool, len(b.Data.Nodes))
	for _, row := range b.Data.Nodes {
		if tok, ok := row["token"].(string); ok {
			restored[tok] = true
		}
	}
	for token, q := range m.retired {
		if restored[token] {
			m.dropRetired(q)
		}
	}
	var stops []*peer
	for id, q := range m.peers {
		if restored[q.token] {
			m.drop(id, q)
			continue
		}
		q.write.Lock()
		q.stopOnly.Store(true)
		q.write.Unlock()
		delete(m.peers, id)
		m.retired[q.token] = q
		stops = append(stops, q)
	}
	clear(m.latency)
	clear(m.routes)
	clear(m.unlockProbes)
	m.rates = nil
	m.mu.Unlock()
	s.externalPreviews = nil
	if s.ipGuard != nil {
		s.ipGuard.clearAll()
	}
	s.setWebMount(b.Data.Settings["hub_public_url"])
	s.setSubPath(b.Data.Settings["sub_path"])
	if restoredSettings, serr := s.store.GetAll(); serr == nil {
		s.setSettingsCache(restoredSettings)
	} else {
		s.settingsSnap.Store(nil)
	}
	if routes, rerr := s.store.ListNodeRoutes(); rerr == nil {
		m.mu.Lock()
		m.routes = routes
		m.mu.Unlock()
	} else {
		log.Printf("reload node routes after restore: %v", rerr)
	}
	s.discardLinkTests(0)
	for _, q := range stops {
		s.beginNodeStop(model.Node{}, q)
	}
	s.resetOfflineAlerts()
	return nil
}
