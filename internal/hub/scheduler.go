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

// Restore only grants that crossed a boundary on this tick for the comparison.
type expiredGrants struct {
	personal   bool
	members    map[int64]bool
	nodeQuotas map[int64]bool
	packs      map[int64]int64
}

func (e expiredGrants) before(u model.User) model.User {
	if e.personal {
		u.ExpireAt = 0
	}
	u.Memberships = append([]model.GroupMembership(nil), u.Memberships...)
	for i := range u.Memberships {
		m := &u.Memberships[i]
		if e.members[m.ID] {
			m.ExpireAt = 0
		}
		m.PackRemaining += e.packs[m.ID]
	}
	u.NodeQuotas = append([]model.UserNodeQuota(nil), u.NodeQuotas...)
	for i := range u.NodeQuotas {
		q := &u.NodeQuotas[i]
		if e.nodeQuotas[q.ID] {
			q.ExpireAt = 0
		}
	}
	return u
}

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
	expiredMembers := map[int64]int64{}
	expiredNodeQuotas := map[int64]int64{}
	nodes := map[int64]bool{}
	lastEpoch := s.restoreEpoch.Load()
	lastPackCheck := time.Now().Unix() - 1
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
			expiredMembers = map[int64]int64{}
			expiredNodeQuotas = map[int64]int64{}
			nodes = map[int64]bool{}
			lastEpoch = curEpoch
			lastPackCheck = now.Unix() - 1
		}
		// Quota transitions are handled by the booking transaction and admin edits.
		// Heartbeat reconciliation retries missed configuration pushes.
		next := map[int64]int64{}
		var crossed []int64
		r, e := s.store.Reader().Query(`SELECT id,expire_at FROM users WHERE enabled AND personal_access_disabled=0 AND expire_at>0 AND expire_at<=?`, now.Unix())
		if e != nil {
			return e
		}
		for r.Next() {
			var id, expiry int64
			if e = r.Scan(&id, &expiry); e != nil {
				r.Close()
				return e
			}
			next[id] = expiry
			if users[id] != expiry {
				crossed = append(crossed, id)
			}
		}
		e = r.Err()
		r.Close()
		if e != nil {
			return e
		}
		// Check expired group memberships (including after grace period ends).
		dueMembers, memErr := s.store.ExpiredMemberships(now.Unix())
		if memErr != nil {
			return memErr
		}
		nextMembers := map[int64]int64{}
		var newlyExpiredMembers []db.ExpiredMembershipRecord
		for _, m := range dueMembers {
			cutoff := m.ExpireAt
			if m.GraceUntil > cutoff {
				cutoff = m.GraceUntil
			}
			nextMembers[m.MembershipID] = cutoff
			if expiredMembers[m.MembershipID] != cutoff {
				newlyExpiredMembers = append(newlyExpiredMembers, m)
			}
		}

		dueNodeQuotas, nqErr := s.store.ExpiredNodeQuotas(now.Unix())
		if nqErr != nil {
			return nqErr
		}
		nextNodeQuotas := map[int64]int64{}
		var newlyExpiredNodeQuotas []db.ExpiredNodeQuotaRecord
		for _, q := range dueNodeQuotas {
			nextNodeQuotas[q.QuotaID] = q.ExpireAt
			if expiredNodeQuotas[q.QuotaID] != q.ExpireAt {
				newlyExpiredNodeQuotas = append(newlyExpiredNodeQuotas, q)
			}
		}

		expiredPacks, err := s.store.ExpiredPackBalances(lastPackCheck, now.Unix())
		if err != nil {
			return err
		}
		// Keep expiry writes in the same database generation as the scan.
		s.restoreMu.RLock()
		if s.restoreEpoch.Load() != lastEpoch {
			s.restoreMu.RUnlock()
			return nil
		}
		expiredByUser := make(map[int64]*expiredGrants)
		grants := func(id int64) *expiredGrants {
			if expiredByUser[id] == nil {
				expiredByUser[id] = &expiredGrants{members: map[int64]bool{}, nodeQuotas: map[int64]bool{}, packs: map[int64]int64{}}
			}
			return expiredByUser[id]
		}
		for _, uid := range crossed {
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
				grants(uid).personal = true
			}
		}

		for _, m := range newlyExpiredMembers {
			cutoff := nextMembers[m.MembershipID]
			detail := fmt.Sprintf("membership #%d in group %s expired (%s)", m.MembershipID, m.GroupName, formatExpirySummary(cutoff))
			result, err := s.store.DB.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at)
    SELECT u.id,u.username,'system','membership_expired','system','',?,? FROM users u
    WHERE u.id=? AND u.enabled=1
    AND NOT EXISTS(SELECT 1 FROM user_activity_logs WHERE user_id=? AND action='membership_expired' AND detail=? AND created_at>=?)`,
				detail, now.Unix(), m.UserID, m.UserID, detail, cutoff)
			if err != nil {
				delete(nextMembers, m.MembershipID)
				log.Printf("record membership expiry %d: %v", m.MembershipID, err)
				continue
			}
			if n, _ := result.RowsAffected(); n > 0 {
				grants(m.UserID).members[m.MembershipID] = true
			}
		}
		if len(dueMembers) > 0 {
			_ = s.store.ReconcileMembershipSeatRelease(now.Unix())
		}
		for _, q := range newlyExpiredNodeQuotas {
			detail := fmt.Sprintf("node %s quota expired (%s)", q.NodeName, formatExpirySummary(q.ExpireAt))
			result, err := s.store.DB.Exec(`INSERT INTO user_activity_logs(user_id,username,category,action,actor,client_ip,detail,created_at)
    SELECT u.id,u.username,'system','node_quota_expired','system','',?,? FROM users u
    WHERE u.id=? AND u.enabled=1
    AND NOT EXISTS(SELECT 1 FROM user_activity_logs WHERE user_id=? AND action='node_quota_expired' AND detail=? AND created_at>=?)`,
				detail, now.Unix(), q.UserID, q.UserID, detail, q.ExpireAt)
			if err != nil {
				delete(nextNodeQuotas, q.QuotaID)
				log.Printf("record node quota expiry %d: %v", q.QuotaID, err)
				continue
			}
			if n, _ := result.RowsAffected(); n > 0 {
				grants(q.UserID).nodeQuotas[q.QuotaID] = true
			}
		}
		for _, pack := range expiredPacks {
			grants(pack.UserID).packs[pack.MembershipID] = pack.RemainingBytes
		}
		var ids []int64
		for uid := range expiredByUser {
			if err := s.store.SyncUserEntitlementIntervals(uid, "grant_expired"); err != nil {
				log.Printf("sync expired grants for user %d: %v", uid, err)
			}
			ids = append(ids, uid)
		}
		lastPackCheck = now.Unix()
		users = next
		expiredMembers = nextMembers
		expiredNodeQuotas = nextNodeQuotas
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
		if len(ids) > 0 {
			current, err := s.store.UsersForBatch(ids)
			if err != nil {
				return err
			}
			changes := make([]userSyncChange, 0, len(current))
			for id, user := range current {
				changes = append(changes, userSyncChange{old: expiredByUser[id].before(user), next: user})
			}
			s.syncUsersBatch(changes, lastEpoch)
		}
		if len(unsuspended) > 0 {
			s.enforce(0, db.Crossing{QuotaRestored: true}, lastEpoch)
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
		s.restoreMu.RLock()
		if lastEpoch != s.restoreEpoch.Load() {
			s.restoreMu.RUnlock()
			return nil
		}
		_, _, _ = s.store.ReconcileMaintenanceWindows(now.Unix())
		_ = s.reconcilePendingTasks(now)
		s.sampleHostMetrics(now, ns)
		s.restoreMu.RUnlock()
		s.evaluateAutoUpdatePolicy(now)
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
	start(300*time.Millisecond, 15*time.Minute, func(now time.Time) error {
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
		return c.AutoRenew && c.Provider != "manual" && c.NotAfter < now.AddDate(0, 0, 30).Unix() && (c.NextRenewalAt == 0 || c.NextRenewalAt <= now.Unix())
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
				errMsg := renewalReason(current, err)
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
	if cutoff := db.TrafficRetentionCutoff(now, settings.TrafficRetentionDays, 0); !cutoff.IsZero() {
		if _, e = s.store.DB.Exec(`DELETE FROM traffic_hourly WHERE bucket_hour<?`, cutoff.Truncate(time.Hour).Unix()); e != nil {
			return e
		}
	}
	if _, e = s.store.CompactAndPruneTrafficLedger(now, settings.TrafficRetentionDays); e != nil {
		return e
	}
	_, _ = s.store.DB.Exec(`PRAGMA optimize`)
	return nil
}

func (s *Server) forOnlineNodes(ctx context.Context, probe func(int64) error) error {
	maint, _ := s.store.ActiveMaintenanceMap(time.Now().Unix())
	s.WS.mu.Lock()
	ids := make([]int64, 0, len(s.WS.peers))
	for id, q := range s.WS.peers {
		if q.hello && !q.stopping {
			if mw, ok := maint[id]; ok && mw.PauseProbes {
				continue
			}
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
