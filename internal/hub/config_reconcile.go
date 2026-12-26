package hub

import (
	"context"
	"sync"
	"time"

	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/model"
)

const (
	configRetryInterval = 5 * time.Second
	maxCrashRetryDelay  = 5 * time.Minute
)

type kernelSyncState struct {
	result       model.SyncResult
	hash         string
	crashHash    string
	crashBackoff int
	sizeError    string
	syncing      bool
	retryAfter   time.Time
}

// Hello discovers managed kernels. Most heartbeats only compare the two
// session-local hashes. A periodic refresh also catches changes whose initial
// fan-out failed before it could identify the affected nodes.
func (s *Server) scheduleConfigCheck(id int64, q *peer) {
	m := s.WS
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.peers[id] != q || !q.hello || q.stopping {
		return
	}
	now := time.Now()
	if q.supportsPortHopping && !q.hopRecheck.IsZero() && !now.Before(q.hopRecheck) {
		q.hopRecheck = time.Time{}
		q.hopAttempt++
		s.schedulePortHops(id, q, q.hopAttempt)
	}
	if q.checkingConfigs {
		return
	}
	discover := !now.Before(q.nextDiscovery)
	kinds := map[string]bool{}
	for kind, runtime := range q.reported {
		// A running kernel with no Hub hash or configured inbounds can
		// belong to a legacy installation. Leave it out of discovery.
		if _, managed := kernel.Default.Get(kind); managed && runtime.ConfigHash != "" {
			if _, known := q.configs[kind]; !known {
				kinds[kind] = true
			}
		}
	}
	for kind, state := range q.configs {
		if state.syncing {
			return // the next heartbeat will see the result of this node's push
		}
		runtime, reported := q.reported[kind]
		drift := reported && (!runtime.Running || runtime.ConfigHash != state.hash)
		if !now.Before(state.retryAfter) && (discover || state.hash == "" || drift) {
			kinds[kind] = true
		}
	}
	if !discover && len(kinds) == 0 {
		return
	}
	q.checkingConfigs = true
	s.goBackground(func() {
		defer func() {
			m.mu.Lock()
			q.checkingConfigs = false
			m.mu.Unlock()
		}()
		if discover {
			ins, err := s.store.ListInboundsByNode(id)
			m.mu.Lock()
			if err == nil {
				q.nextDiscovery = time.Now().Add(5 * time.Minute)
			} else {
				q.nextDiscovery = time.Now().Add(configRetryInterval)
			}
			m.mu.Unlock()
			for _, in := range ins {
				kinds[in.KernelType] = true
			}
		}
		s.syncNodeKinds(id, q, kinds, true)
	})
}

type nodeSyncLock struct {
	held chan struct{}
	refs int
}

type nodeSyncLocks struct {
	mu    sync.Mutex
	nodes map[int64]*nodeSyncLock
}

func (locks *nodeSyncLocks) lock(id int64) func() {
	release, _ := locks.acquire(context.Background(), id)
	return release
}

func (locks *nodeSyncLocks) acquire(ctx context.Context, id int64) (func(), error) {
	locks.mu.Lock()
	if locks.nodes == nil {
		locks.nodes = make(map[int64]*nodeSyncLock)
	}
	entry := locks.nodes[id]
	if entry == nil {
		entry = &nodeSyncLock{held: make(chan struct{}, 1)}
		locks.nodes[id] = entry
	}
	entry.refs++
	locks.mu.Unlock()
	drop := func() {
		locks.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(locks.nodes, id)
		}
		locks.mu.Unlock()
	}
	select {
	case entry.held <- struct{}{}:
		return func() { <-entry.held; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}

func (s *Server) syncNodeKinds(id int64, q *peer, kinds map[string]bool, compare bool) {
	unlock := s.syncLocks.lock(id)
	defer unlock()
	inputs := &nodeRenderInputs{}
	for kind := range kinds {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		s.syncKernelLocked(ctx, id, kind, q, compare, inputs)
		cancel()
	}
}
