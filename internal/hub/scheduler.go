package hub

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/model"
	"github.com/orbishub/orbishub/internal/notify"
	"golang.org/x/sync/errgroup"
)

// StartScheduler runs each maintenance loop independently. Stop waits for in-flight work.
func (s *Server) StartScheduler(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	start := func(initialDelay, interval time.Duration, job func(time.Time) error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if initialDelay > 0 {
				timer := time.NewTimer(initialDelay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			t := time.NewTicker(interval)
			defer t.Stop()
			for ctx.Err() == nil {
				if e := job(time.Now().UTC()); e != nil {
					log.Printf("maintenance (%s): %v", interval, e)
				}
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
	users := map[int64]int64{}
	nodes := map[int64]bool{}
	lastEpoch := s.restoreEpoch.Load()
	start(0, 5*time.Second, func(now time.Time) error {
		s.WS.RecordRates(now.Unix())
		return nil
	})
	start(50*time.Millisecond, time.Minute, func(now time.Time) error {
		if curEpoch := s.restoreEpoch.Load(); curEpoch != lastEpoch {
			// A snapshot can predate today's UTC boundary. Retry on the next
			// maintenance tick until the restored accounts have been checked.
			if err := s.resetMonthly(now); err != nil {
				return err
			}
			users = map[int64]int64{}
			nodes = map[int64]bool{}
			lastEpoch = curEpoch
		}
		// Quota transitions are handled by the booking transaction and admin edits.
		// Heartbeat reconciliation retries missed configuration pushes.
		next := map[int64]int64{}
		var crossed db.Crossing
		r, e := s.store.Reader().Query(`SELECT id,username,expire_at FROM users WHERE enabled AND expire_at>0 AND expire_at<=?`, now.Unix())
		if e != nil {
			return e
		}
		for r.Next() {
			var name string
			var id, expiry int64
			if e = r.Scan(&id, &name, &expiry); e != nil {
				r.Close()
				return e
			}
			next[id] = expiry
			if users[id] != expiry {
				crossed.Users = append(crossed.Users, name)
				crossed.UserIDs = append(crossed.UserIDs, id)
			}
		}
		e = r.Err()
		r.Close()
		if e != nil {
			return e
		}
		// Keep expiry writes in the same database generation as the scan.
		s.restoreMu.RLock()
		if s.restoreEpoch.Load() != lastEpoch {
			s.restoreMu.RUnlock()
			return nil
		}
		var expired db.Crossing
		for i, uid := range crossed.UserIDs {
			expiry := next[uid]
			result, err := s.store.DB.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at)
    SELECT id,username,'system','expired','system','',?,? FROM users WHERE id=? AND expire_at=? AND enabled
    AND NOT EXISTS(SELECT 1 FROM user_activity_logs WHERE user_id=? AND action='expired' AND created_at>=?)`, "account expired ("+formatExpirySummary(expiry)+"); proxy access suspended", now.Unix(), uid, expiry, uid, expiry)
			if err != nil {
				delete(next, uid)
				log.Printf("record expiry for user %d: %v", uid, err)
				continue
			}
			if n, _ := result.RowsAffected(); n > 0 {
				expired.UserIDs = append(expired.UserIDs, uid)
				expired.Users = append(expired.Users, crossed.Users[i])
			}
		}
		users = next
		unsuspended, clearErr := s.store.ClearExpiredSuspensions(now.Unix())
		if clearErr != nil {
			log.Printf("clear expired suspensions: %v", clearErr)
		} else if s.ipGuard != nil {
			for _, uid := range unsuspended {
				s.ipGuard.clearUser(uid)
			}
		}
		s.restoreMu.RUnlock()
		// No restore barrier is held during network delivery.
		if len(expired.Users) > 0 || len(unsuspended) > 0 {
			expired.QuotaRestored = len(unsuspended) > 0
			s.enforce(0, expired, lastEpoch)
		}
		ns, e := s.store.ListNodes()
		if e != nil {
			return e
		}
		nextNodes := map[int64]bool{}
		for _, n := range ns {
			if n.ExpireAt != nil && !n.ExpireAt.After(now) {
				nextNodes[n.ID] = true
				if !nodes[n.ID] {
					s.enforce(n.ID, db.Crossing{Node: true}, lastEpoch)
				}
			}
		}
		nodes = nextNodes
		return s.checkScheduledAlerts(now, ns)
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			now := time.Now().UTC()
			next := now.Truncate(24 * time.Hour).Add(24 * time.Hour)
			if err := s.resetMonthly(now); err != nil {
				log.Printf("monthly reset: %v", err)
				next = time.Now().Add(time.Minute)
			}
			timer := time.NewTimer(time.Until(next))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	start(150*time.Millisecond, 5*time.Minute, func(time.Time) error {
		return s.forOnlineNodes(ctx, func(id int64) error {
			_, err := s.ProbeNode(ctx, id)
			return err
		})
	})
	start(200*time.Millisecond, 5*time.Minute, func(time.Time) error {
		return s.forOnlineNodes(ctx, func(id int64) error {
			_, err := s.traceNode(ctx, id, false)
			return err
		})
	})
	start(250*time.Millisecond, 24*time.Hour, s.pruneHistory)
	start(300*time.Millisecond, 6*time.Hour, func(now time.Time) error {
		return s.renewDueCertificates(ctx, now)
	})
	start(350*time.Millisecond, 5*time.Minute, func(now time.Time) error {
		return s.syncDueExternalSubscriptions(ctx, now)
	})
	start(400*time.Millisecond, time.Minute, func(now time.Time) error {
		return s.syncDueDDNS(ctx, now)
	})
	start(450*time.Millisecond, 15*time.Minute, func(now time.Time) error {
		_, err := s.executeScheduledBackup(ctx, false, nil)
		return err
	})
	start(500*time.Millisecond, 30*time.Minute, func(now time.Time) error {
		return s.runScheduledUnlockProbes(ctx, now)
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.runTelegramBotLoop(ctx)
	}()
	return func() { cancel(); wg.Wait() }
}
func (s *Server) renewDueCertificates(ctx context.Context, now time.Time) error {
	epoch := s.restoreEpoch.Load()
	cs, err := s.store.ListCertificates()
	if err != nil {
		return err
	}
	due := func(c model.Certificate) bool {
		return c.AutoRenew && c.Provider != "manual" && c.NotAfter < now.AddDate(0, 0, 30).Unix()
	}
	var group errgroup.Group
	group.SetLimit(4)
	for _, c := range cs {
		if ctx.Err() != nil {
			break
		}
		if !due(c) {
			continue
		}
		group.Go(func() error {
			release, err := s.certificateOps.acquire(ctx, c.ID)
			if err != nil {
				return err
			}
			defer release()
			if err = s.lockCertificateCommit(ctx, epoch); err != nil {
				return err
			}
			current, err := s.store.GetCertificate(c.ID)
			s.certMu.Unlock()
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil || !due(current) {
				return err
			}
			if err := s.renewCertificate(ctx, epoch, &current); err != nil {
				if errors.Is(err, errCertificateRestore) || ctx.Err() != nil {
					return nil
				}
				log.Printf("certificate %d renewal failed", current.ID)
				errMsg := err.Error()
				certCopy := current
				provider := certCopy.Provider
				if certCopy.ACMEChallenge != "" {
					provider += " / " + certCopy.ACMEChallenge
				}
				s.notifyRendered(
					"cert_renew_failed",
					fmt.Sprintf("cert:%d", certCopy.ID),
					func(settings model.SystemSettings, ts time.Time) notify.Message {
						return notify.BuildCertRenewFailed(certCopy.ID, certCopy.Name, certCopy.Domain, provider, errMsg, settings.HubPublicURL, ts)
					},
					12*time.Hour,
				)
			}
			return nil
		})
	}
	return group.Wait()
}

func (s *Server) resetMonthly(now time.Time) error {
	s.restoreMu.RLock()
	defer s.restoreMu.RUnlock()
	changed, e := s.store.ResetMonthlyTraffic(now)
	if e != nil {
		return e
	}
	if changed {
		ins, e := s.store.ListAllInbounds()
		if e != nil {
			return e
		}
		s.syncEntries(ins)
	}
	return nil
}
func (s *Server) pruneHistory(now time.Time) error {
	if _, err := s.store.DB.Exec(`DELETE FROM notification_logs WHERE created_at<?`, now.AddDate(0, 0, -30).Unix()); err != nil {
		return err
	}
	if err := s.store.PruneSubPullLogs(now.AddDate(0, 0, -30).Unix()); err != nil {
		return err
	}
	if err := s.store.PruneLatencyHistory(now.Add(-7 * 24 * time.Hour).Unix()); err != nil {
		return err
	}
	if err := s.store.PruneAuditLogs(now.AddDate(0, 0, -90).Unix()); err != nil {
		return err
	}
	if err := s.store.PruneUserActivityLogs(now.AddDate(0, 0, -90).Unix()); err != nil {
		return err
	}
	if err := s.store.PruneUserAccessLogs(now.AddDate(0, 0, -7).Unix(), 200000); err != nil {
		return err
	}
	settings, e := s.store.GetAll()
	if e != nil {
		return e
	}
	if settings.TrafficRetentionDays > 0 {
		if _, e = s.store.DB.Exec(`DELETE FROM traffic_hourly WHERE bucket_hour<?`, now.AddDate(0, 0, -settings.TrafficRetentionDays).Truncate(time.Hour).Unix()); e != nil {
			return e
		}
	}
	_, _ = s.store.DB.Exec(`PRAGMA optimize`)
	return nil
}

func (s *Server) forOnlineNodes(ctx context.Context, probe func(int64) error) error {
	s.WS.mu.Lock()
	ids := make([]int64, 0, len(s.WS.peers))
	for id, q := range s.WS.peers {
		if q.hello && !q.stopping {
			ids = append(ids, id)
		}
	}
	s.WS.mu.Unlock()

	var group errgroup.Group
	group.SetLimit(16)
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		group.Go(func() error {
			if err := probe(id); err != nil {
				return fmt.Errorf("probe node %d: %w", id, err)
			}
			return nil
		})
	}
	return group.Wait()
}
