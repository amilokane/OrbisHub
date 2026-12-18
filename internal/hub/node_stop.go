package hub

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func canConnect(n model.Node) bool {
	return n.Enabled || n.PendingAction != "" || (!n.StopConfirmed && n.LastSeenAt != nil)
}

// Called under gate. The write lock makes shutdown the final command on
// this session, even when an earlier configuration sync is still in flight.
func (s *Server) beginNodeStop(n model.Node, q *peer) {
	if q == nil {
		return
	}
	q.write.Lock()
	q.stopOnly.Store(true)
	q.write.Unlock()
	s.WS.mu.Lock()
	if !q.hello || q.stopping {
		s.WS.mu.Unlock()
		return
	}
	q.stopping = true
	modern := q.supportsStop
	var installed map[string]bool
	if !modern && q.reported != nil {
		installed = make(map[string]bool)
		for kind, st := range q.reported {
			installed[kind] = st.Installed || st.ConfigHash != "" || st.Running
		}
		for kind := range q.requestedInstalls {
			installed[kind] = true
		}
		for _, k := range n.Kernels {
			if k.Installed || k.ConfigHash != "" || k.Running {
				installed[k.KernelType] = true
			}
		}
	}
	s.WS.mu.Unlock()
	s.goBackground(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := s.stopDataPlane(ctx, q, modern, installed)
		s.gate.Lock()
		defer s.gate.Unlock()
		s.WS.mu.Lock()
		if s.WS.retired[q.token] == q {
			if err == nil {
				err = s.store.ConfirmPendingStopToken(q.token)
			}
			s.WS.dropRetired(q)
			s.WS.mu.Unlock()
			if err != nil {
				log.Printf("retired Agent shutdown pending: %v", err)
			}
			return
		}
		s.WS.mu.Unlock()
		if s.WS.currentPeer(n.ID) != q {
			return
		}
		defer s.WS.Disconnect(n.ID)
		current, loadErr := s.store.GetNode(n.ID)
		if loadErr != nil || current.Enabled || current.PendingAction == "" {
			return
		}
		if err == nil {
			if current.PendingAction == "delete" {
				err = s.store.DeleteNode(n.ID)
				if err == nil {
					s.clearOfflineAlert(n.ID)
					s.WS.setLatency(n.ID, model.NodeLatency{})
					s.WS.setRoute(n.ID, model.NodeRoute{})
					s.WS.deleteUnlockProbe(n.ID)
				}
			} else {
				err = s.store.ConfirmNodeStop(n.ID, modern)
			}
		}
		if err != nil {
			log.Printf("node %d shutdown pending: %v", n.ID, err)
		}
	})
}

func (s *Server) stopDataPlane(ctx context.Context, q *peer, modern bool, installed map[string]bool) error {
	if modern {
		env, err := s.WS.request(ctx, q, p.StopNode, struct{}{}, true)
		if err != nil {
			return err
		}
		var ack p.CommandAckPayload
		if env.Type != p.CommandAck || json.Unmarshal(env.Payload, &ack) != nil || !ack.OK {
			if ack.Error != "" {
				return errors.New(ack.Error)
			}
			return errors.New("Agent did not confirm stopping kernels")
		}
		return nil
	}
	// Older Agents persist pushed configurations and have no stop command.
	// Replace all installed configurations with zero-inbound configurations,
	// including kernels that this peer first installed after its hello.
	if installed == nil {
		return errors.New("Agent did not report its kernels")
	}
	for kind, present := range installed {
		if !present {
			continue
		}
		adapter, ok := kernel.Default.Get(kind)
		if !ok {
			return errors.New("unknown installed kernel")
		}
		// An old ID may already belong to another node. Render from an empty
		// context so no restored inbounds, routing secrets or keys can leak.
		raw, err := adapter.RenderServerConfig(kernel.RenderContext{})
		if err != nil {
			return err
		}
		cfg := p.PushKernelConfigPayload{KernelType: kind, Config: raw, ConfigHash: fmt.Sprintf("%x", sha256.Sum256(raw))}
		env, err := s.WS.request(ctx, q, p.PushKernelConfig, cfg, true)
		if err != nil {
			return err
		}
		var ack p.ConfigAckPayload
		if env.Type != p.ConfigAck || json.Unmarshal(env.Payload, &ack) != nil || !ack.OK || ack.ConfigHash != cfg.ConfigHash {
			return errors.New("Agent did not confirm removing its inbounds")
		}
	}
	return nil
}
