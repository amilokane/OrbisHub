package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"golang.org/x/sync/errgroup"
)

const maxSubSyncIntervalMinutes = 43200 // 30 days

var errStaleSubscriptionSync = errors.New("subscription changed during sync")

type externalSubscriptionSyncResult struct {
	Subscription model.ExternalSubscription `json:"subscription"`
	Synced       int                        `json:"synced"`
	FilteredInfo int                        `json:"filtered_info"`
	Errors       []string                   `json:"errors"`
	SyncError    string                     `json:"sync_error,omitempty"`
}

func editExternalSubscription(raw json.RawMessage, sub model.ExternalSubscription, isCreate bool) (model.ExternalSubscription, bool, error) {
	if string(raw) == "null" {
		return sub, false, errors.New("expected a subscription object")
	}
	var patch struct {
		Name                *string   `json:"name"`
		URL                 *string   `json:"url"`
		UserAgent           *string   `json:"user_agent"`
		Tags                *[]string `json:"tags"`
		FilterInfo          *bool     `json:"filter_info"`
		ForceInsecure       *bool     `json:"force_insecure"`
		Enabled             *bool     `json:"enabled"`
		SyncIntervalMinutes *int      `json:"sync_interval_minutes"`
		SyncNow             *bool     `json:"sync_now"`
	}
	if err := json.Unmarshal(raw, &patch); err != nil {
		return sub, false, errors.New("invalid subscription fields")
	}
	if patch.Name != nil {
		sub.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.URL != nil {
		sub.URL = strings.TrimSpace(*patch.URL)
	}
	if patch.UserAgent != nil {
		sub.UserAgent = strings.TrimSpace(*patch.UserAgent)
	}
	if patch.Tags != nil {
		sub.Tags = *patch.Tags
	}
	if patch.FilterInfo != nil {
		sub.FilterInfo = *patch.FilterInfo
	}
	if patch.ForceInsecure != nil {
		sub.ForceInsecure = *patch.ForceInsecure
	}
	if patch.Enabled != nil {
		sub.Enabled = *patch.Enabled
	}
	if patch.SyncIntervalMinutes != nil {
		sub.SyncIntervalMinutes = *patch.SyncIntervalMinutes
	}
	if sub.Name == "" {
		return sub, false, errors.New("subscription name is required")
	}
	if sub.URL == "" {
		return sub, false, errors.New("subscription url is required")
	}
	if sub.SyncIntervalMinutes < 0 || sub.SyncIntervalMinutes > maxSubSyncIntervalMinutes {
		return sub, false, errors.New("sync_interval_minutes must be between 0 and 43200")
	}
	syncNow := isCreate
	if patch.SyncNow != nil {
		syncNow = *patch.SyncNow
	}
	return sub, syncNow, nil
}

func (s *Server) externalSubscriptions(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		subs, err := s.store.ListExternalSubscriptions()
		result(w, subs, err)
		return
	}
	var raw json.RawMessage
	if r.Method != http.MethodDelete && !body(w, r, &raw) {
		return
	}
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	if r.Method == http.MethodDelete {
		if !s.lockExternalMutation(w, r) {
			return
		}
		entries, err := s.store.DetourEntriesForSubscription(id)
		if err == nil {
			err = s.store.DeleteExternalSubscription(id)
		}
		if err == nil {
			s.syncEntries(entries)
		}
		s.gate.Unlock()
		result(w, ok, err)
		return
	}
	if r.Method == http.MethodPost {
		sub := model.ExternalSubscription{
			FilterInfo:          true,
			Enabled:             true,
			SyncIntervalMinutes: 360,
		}
		sub, syncNow, err := editExternalSubscription(raw, sub, true)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.validateSubscriptionURL(sub.URL); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		if !s.lockExternalMutation(w, r) {
			return
		}
		created, err := s.store.CreateExternalSubscription(sub)
		s.gate.Unlock()
		if err != nil {
			result(w, nil, err)
			return
		}
		resp := externalSubscriptionSyncResult{Subscription: created, Errors: []string{}}
		if syncNow {
			synced, syncErr := s.syncExternalSubscription(r.Context(), created, epoch)
			if syncErr != nil {
				if errors.Is(syncErr, errStaleSubscriptionSync) {
					fail(w, http.StatusConflict, syncErr.Error())
					return
				}
				resp.Subscription.LastError = syncErr.Error()
				resp.SyncError = syncErr.Error()
			} else {
				resp = synced
			}
		}
		reply(w, http.StatusCreated, resp)
		return
	}
	// PUT /api/external-subscriptions/{id}
	if !s.lockExternalMutation(w, r) {
		return
	}
	existing, err := s.store.GetExternalSubscription(id)
	if err != nil {
		s.gate.Unlock()
		result(w, nil, err)
		return
	}
	updated, syncNow, err := editExternalSubscription(raw, existing, false)
	if err != nil {
		s.gate.Unlock()
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.validateSubscriptionURL(updated.URL); err != nil {
		s.gate.Unlock()
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	updated.ID = id
	if err = s.store.UpdateExternalSubscription(updated); err == nil {
		updated, err = s.store.GetExternalSubscription(id)
	}
	s.gate.Unlock()
	if err == nil && syncNow {
		synced, syncErr := s.syncExternalSubscription(r.Context(), updated, epoch)
		if syncErr == nil {
			updated = synced.Subscription
		} else if errors.Is(syncErr, errStaleSubscriptionSync) {
			fail(w, http.StatusConflict, syncErr.Error())
			return
		} else {
			updated.LastError = syncErr.Error()
		}
	}
	result(w, updated, err)
}

func (s *Server) syncExternalSubscriptionHandler(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	epoch := r.Context().Value(restoreEpochKey{}).(uint64)
	subCfg, err := s.store.GetExternalSubscription(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	res, err := s.syncExternalSubscription(r.Context(), subCfg, epoch)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	if errors.Is(err, errStaleSubscriptionSync) {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	reply(w, http.StatusOK, res)
}

func (s *Server) syncExternalSubscription(ctx context.Context, subCfg model.ExternalSubscription, epoch uint64) (externalSubscriptionSyncResult, error) {
	id := subCfg.ID
	release, err := s.subSyncOps.acquire(ctx, id)
	if err != nil {
		return externalSubscriptionSyncResult{}, err
	}
	defer release()
	if s.restoreEpoch.Load() != epoch {
		return externalSubscriptionSyncResult{}, errStaleSubscriptionSync
	}
	fetchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	nodes, parseErrs, meta, fetchErr := s.fetchAndParseSubscription(fetchCtx, subCfg.URL, subCfg.UserAgent)
	if fetchErr == nil && len(nodes) == 0 {
		msg := "no supported proxy nodes found in subscription"
		if len(parseErrs) > 0 {
			msg = parseErrs[0]
		}
		fetchErr = errors.New(msg)
	}
	nodes, filteredCount := prepareImportedNodes(nodes, subCfg.FilterInfo, subCfg.ForceInsecure, subCfg.Tags)
	if fetchErr == nil && len(nodes) == 0 {
		fetchErr = errors.New("all parsed entries were filtered out as airport info nodes")
	}
	meta.SyncedAt = time.Now().UTC().Unix()
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		return externalSubscriptionSyncResult{}, errStaleSubscriptionSync
	}
	current, err := s.store.GetExternalSubscription(id)
	if err != nil {
		return externalSubscriptionSyncResult{}, err
	}
	// Discard stale failures as well as stale nodes and sync timestamps.
	if current.URL != subCfg.URL || current.UserAgent != subCfg.UserAgent || current.Enabled != subCfg.Enabled ||
		current.FilterInfo != subCfg.FilterInfo || current.ForceInsecure != subCfg.ForceInsecure || !slices.Equal(current.Tags, subCfg.Tags) {
		return externalSubscriptionSyncResult{}, errStaleSubscriptionSync
	}
	if fetchErr != nil {
		if err := s.store.RecordSubscriptionSyncError(id, fetchErr.Error()); err != nil {
			return externalSubscriptionSyncResult{}, err
		}
		return externalSubscriptionSyncResult{}, fetchErr
	}
	entries, err := s.store.DetourEntriesForSubscription(id)
	if err != nil {
		return externalSubscriptionSyncResult{}, err
	}
	if len(parseErrs) > 0 {
		meta.ParseWarning = fmt.Sprintf("%d subscription entries could not be parsed: %s", len(parseErrs), parseErrs[0])
	}
	updatedSub, inserted, err := s.store.ReplaceSubscriptionNodes(id, nodes, meta)
	if errors.Is(err, db.ErrPartialSubscription) {
		err = fmt.Errorf("%w. Previous snapshot retained. %s", err, meta.ParseWarning)
		if saveErr := s.store.RecordSubscriptionSyncError(id, err.Error()); saveErr != nil {
			return externalSubscriptionSyncResult{}, errors.Join(err, saveErr)
		}
	}
	if err != nil {
		return externalSubscriptionSyncResult{}, err
	}
	s.syncEntries(entries)
	if parseErrs == nil {
		parseErrs = []string{}
	}
	return externalSubscriptionSyncResult{
		Subscription: updatedSub,
		Synced:       len(inserted),
		FilteredInfo: filteredCount,
		Errors:       parseErrs,
	}, nil
}

func (s *Server) syncDueExternalSubscriptions(ctx context.Context, now time.Time) error {
	epoch := s.restoreEpoch.Load()
	subs, err := s.store.ListExternalSubscriptions()
	if err != nil {
		return err
	}
	nowUnix := now.Unix()
	var group errgroup.Group
	group.SetLimit(4)
	for _, sub := range subs {
		if ctx.Err() != nil {
			break
		}
		if !sub.Enabled || sub.SyncIntervalMinutes <= 0 {
			continue
		}
		if sub.LastSyncedAt > 0 && nowUnix-sub.LastSyncedAt < int64(sub.SyncIntervalMinutes)*60 {
			continue
		}
		group.Go(func() error {
			if _, err := s.syncExternalSubscription(ctx, sub, epoch); err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, errStaleSubscriptionSync) {
				log.Printf("external subscription %d (%s) auto-sync failed: %v", sub.ID, sub.Name, err)
			}
			return nil
		})
	}
	return group.Wait()
}
