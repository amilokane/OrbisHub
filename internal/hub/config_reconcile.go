package hub

import (
	"context"
	"time"

	"github.com/orbishub/orbishub/internal/kernel"
)

const configRetryInterval = 5 * time.Second

type kernelSyncState struct {
	hash       string
	sizeError  string
	syncing    bool
	retryAfter time.Time
}

// Hello discovers managed kernels. Most heartbeats only compare the two
// session-local hashes. A periodic refresh also catches changes whose initial
// fan-out failed before it could identify the affected nodes.
func (s *Server) scheduleConfigCheck(id int64, q *peer) {
	m := s.WS
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.peers[id] != q || !q.hello || q.stopping || q.checkingConfigs {
		return
	}
	now := time.Now()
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
		for kind := range kinds {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			s.syncKernel(ctx, id, kind, q, true)
			cancel()
		}
	})
}
