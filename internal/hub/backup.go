package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
)

const maxBackupBytes = 64 << 20

func (s *Server) buildBackupPayload(ctx context.Context, passphrase string) (data []byte, filename string, encrypted bool, err error) {
	b, err := s.store.ExportBackup(ctx)
	if err != nil {
		return nil, "", false, err
	}
	if err := s.validateBackupSettings(b.Data.Settings); err != nil {
		return nil, "", false, fmt.Errorf("%w: %s", db.ErrInvalidBackup, err.Error())
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, "", false, err
	}
	if len(raw) > maxBackupBytes {
		return nil, "", false, errors.New("configuration exceeds the 64 MiB JSON backup limit; use a consistent SQLite backup")
	}
	ts := b.ExportedAt.Format("20060102-150405")
	if strings.TrimSpace(passphrase) != "" {
		enc, err := crypto.EncryptBackup(raw, passphrase)
		if err != nil {
			return nil, "", false, err
		}
		return enc, fmt.Sprintf("orbishub-backup-%s.enc.json", ts), true, nil
	}
	return raw, fmt.Sprintf("orbishub-backup-%s.json", ts), false, nil
}

func (s *Server) exportBackup(w http.ResponseWriter, r *http.Request) {
	passphrase := strings.TrimSpace(r.Header.Get("X-Backup-Passphrase"))
	raw, filename, _, err := s.buildBackupPayload(r.Context(), passphrase)
	if err != nil {
		if errors.Is(err, db.ErrInvalidBackup) {
			fail(w, http.StatusConflict, err.Error()+"; correct the setting before export")
			return
		}
		if strings.Contains(err.Error(), "64 MiB") {
			fail(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		result(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.Write(raw)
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
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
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
	if rawName == "" || rawName != name || strings.ContainsAny(rawName, `/\`) || name == "." || strings.Contains(name, "..") || !strings.HasSuffix(name, ".json") {
		fail(w, http.StatusBadRequest, "invalid snapshot name")
		return
	}
	baseDir := filepath.Clean(s.backupsDir())
	full := filepath.Clean(filepath.Join(baseDir, name))
	if !strings.HasPrefix(full, baseDir+string(filepath.Separator)) {
		fail(w, http.StatusBadRequest, "invalid snapshot path")
		return
	}
	data, err := os.ReadFile(full)
	if errors.Is(err, os.ErrNotExist) {
		fail(w, http.StatusNotFound, "snapshot not found")
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Write(data)
}

func (s *Server) runBackupNow(w http.ResponseWriter, r *http.Request) {
	res, err := s.executeScheduledBackup(r.Context(), true)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	reply(w, http.StatusOK, res)
}

func (s *Server) executeScheduledBackup(ctx context.Context, manual bool) (map[string]any, error) {
	settings, err := s.store.GetAll()
	if err != nil {
		return nil, err
	}
	cfg := settings.BackupSchedule
	if !manual {
		if !cfg.Enabled {
			return nil, nil
		}
		interval := 24 * time.Hour
		if cfg.Interval == "weekly" {
			interval = 7 * 24 * time.Hour
		}
		if cfg.LastRunAt > 0 && time.Since(time.Unix(cfg.LastRunAt, 0)) < interval {
			return nil, nil
		}
	}
	data, filename, encrypted, err := s.buildBackupPayload(ctx, cfg.Passphrase)
	if err != nil {
		s.recordBackupRunStatus(cfg, "failed", err.Error())
		return nil, err
	}
	var delivered []string
	var errs []string
	if cfg.TargetLocal || (!cfg.TargetTelegram && !cfg.TargetWebDAV) {
		dir := s.backupsDir()
		if err := os.MkdirAll(dir, 0700); err != nil {
			errs = append(errs, "local mkdir: "+err.Error())
		} else if err := os.WriteFile(filepath.Join(dir, filename), data, 0600); err != nil {
			errs = append(errs, "local write: "+err.Error())
		} else {
			delivered = append(delivered, "local")
			s.pruneLocalBackups(dir, max(cfg.Retention, 1))
		}
	}
	if cfg.TargetTelegram {
		if !settings.Telegram.Enabled || settings.Telegram.BotToken == "" || settings.Telegram.ChatID == "" {
			errs = append(errs, "telegram: not configured")
		} else {
			encLabel := "明文"
			if encrypted {
				encLabel = "AES-256-GCM 加密"
			}
			caption := fmt.Sprintf("OrbisHub 自动备份 · %s (%s, %s)", filename, encLabel, notify.FormatBytes(int64(len(data))))
			if err := notify.SendTelegramDocument(ctx, s.notificationClient, settings.Telegram, filename, data, caption); err != nil {
				errs = append(errs, "telegram: "+err.Error())
			} else {
				delivered = append(delivered, "telegram")
			}
		}
	}
	if cfg.TargetWebDAV {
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
	if len(errs) > 0 {
		msg := strings.Join(errs, "; ")
		s.recordBackupRunStatus(cfg, "failed", msg)
		return nil, errors.New(msg)
	}
	s.recordBackupRunStatus(cfg, "ok", "")
	return map[string]any{
		"status":    "ok",
		"filename":  filename,
		"size":      len(data),
		"encrypted": encrypted,
		"delivered": delivered,
	}, nil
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
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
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

func (s *Server) recordBackupRunStatus(cfg model.BackupScheduleConfig, status, errMsg string) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	m, err := s.store.GetAll()
	if err != nil {
		return
	}
	m.BackupSchedule.LastRunAt = time.Now().Unix()
	m.BackupSchedule.LastStatus = status
	m.BackupSchedule.LastError = errMsg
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
		case "sub_auto_region_groups", "portal_allow_token_reset":
			valid = v == "0" || v == "1" || v == "true" || v == "false"
		case "unlock_probe_schedule_hours":
			n, err := strconv.Atoi(v)
			valid = err == nil && n >= 0 && n <= 168
		case "portal_announcement":
			valid = len(v) <= 2000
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
	if r.ContentLength > maxBackupBytes {
		fail(w, http.StatusRequestEntityTooLarge, "backup exceeds 64 MiB")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBackupBytes))
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			fail(w, http.StatusRequestEntityTooLarge, "backup exceeds 64 MiB")
		} else {
			fail(w, http.StatusBadRequest, "failed to read backup")
		}
		return
	}
	passphrase := strings.TrimSpace(r.Header.Get("X-Backup-Passphrase"))
	plain, _, decErr := crypto.DecryptBackup(raw, passphrase)
	if decErr != nil {
		fail(w, http.StatusBadRequest, decErr.Error())
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(plain))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	var b db.Backup
	err = decoder.Decode(&b)
	if err == nil {
		err = decoder.Decode(new(any))
		if err == io.EOF {
			err = nil
		} else if err == nil {
			err = db.ErrInvalidBackup
		}
	}
	if err != nil {
		fail(w, http.StatusBadRequest, "invalid backup JSON")
		return
	}
	if b.Data == nil {
		fail(w, http.StatusBadRequest, "missing backup data")
		return
	}
	if err := s.validateBackupSettings(b.Data.Settings); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.validateBackupExternalSubscriptions(b.Data.ExternalSubscriptions); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	err = s.installBackup(r.Context(), &b)
	if errors.Is(err, db.ErrInvalidBackup) {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"status": "ok", "counts": b.Data.Counts()})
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
	if s.ipGuard != nil {
		s.ipGuard.clearAll()
	}
	if restoredSettings, serr := s.store.GetAll(); serr == nil {
		s.setSettingsCache(restoredSettings)
	} else {
		s.settingsSnap.Store(nil)
	}
	s.setWebMount(b.Data.Settings["hub_public_url"])
	s.setSubPath(b.Data.Settings["sub_path"])
	restored := make(map[string]bool, len(b.Data.Nodes))
	for _, row := range b.Data.Nodes {
		restored[row["token"].(string)] = true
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
	routes, err := s.store.ListNodeRoutes()
	if err == nil {
		m.routes = routes
	}
	m.mu.Unlock()
	for _, q := range stops {
		s.beginNodeStop(model.Node{}, q)
	}
	s.resetOfflineAlerts()
	return err
}
