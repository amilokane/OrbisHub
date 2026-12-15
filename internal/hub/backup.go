package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
)

const maxBackupBytes = 64 << 20

func (s *Server) exportBackup(w http.ResponseWriter, r *http.Request) {
	b, err := s.store.ExportBackup(r.Context())
	if err != nil {
		result(w, nil, err)
		return
	}
	if err := s.validateBackupSettings(b.Data.Settings); err != nil {
		fail(w, http.StatusConflict, err.Error()+"; correct the setting before export")
		return
	}
	raw, err := json.Marshal(b)
	if err != nil {
		result(w, nil, err)
		return
	}
	if len(raw) > maxBackupBytes {
		fail(w, http.StatusRequestEntityTooLarge, "configuration exceeds the 64 MiB JSON backup limit; use a consistent SQLite backup")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="orbishub-backup-%s.json"`, b.ExportedAt.Format("20060102-150405")))
	w.Write(raw)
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
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBackupBytes))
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
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			fail(w, http.StatusRequestEntityTooLarge, "backup exceeds 64 MiB")
		} else {
			fail(w, http.StatusBadRequest, "invalid backup JSON")
		}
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
