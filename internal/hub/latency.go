package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

var errProbeAgent = errors.New("latency probe failed")

func probeEndpoint(target p.ProbeTarget) string {
	return net.JoinHostPort(target.Host, strconv.Itoa(target.Port))
}

// The caller holds gate across this read and the settings/cache update.
func (s *Server) retainedLatency(id int64, targets []p.ProbeTarget) model.NodeLatency {
	s.WS.mu.Lock()
	defer s.WS.mu.Unlock()
	old := s.WS.latency[id]
	res := model.NodeLatency{UpdatedAt: old.UpdatedAt}
	for _, target := range targets {
		endpoint := probeEndpoint(target)
		for _, point := range old.Points {
			if point.Name == target.Name && point.Endpoint == endpoint {
				res.Points = append(res.Points, point)
				break
			}
		}
	}
	return res
}

func resolveNodeTargets(pool []model.LatencyTarget, node model.Node) []p.ProbeTarget {
	targets := make([]p.ProbeTarget, 0, len(pool))
	for _, point := range pool {
		selected := point.Enabled
		if node.LatencyTargets != nil {
			selected = slices.Contains(node.LatencyTargets.Points, point.Name)
		}
		if selected {
			targets = append(targets, p.ProbeTarget{Name: point.Name, Host: point.Host, Port: point.Port})
		}
	}
	return targets
}

func (s *Server) probeTargets(id int64) ([]p.ProbeTarget, error) {
	node, err := s.store.GetNode(id)
	if err != nil {
		return nil, err
	}
	settings, err := s.cachedSettings()
	if err != nil {
		return nil, err
	}
	return resolveNodeTargets(settings.LatencyTargets, node), nil
}

type nodeProbeLock struct {
	mu     sync.Mutex
	active map[int64]chan struct{}
}

// Serialize probes for one node. Waiting callers can cancel and other nodes
// can run independently. Only active probes occupy entries in the map.
func (l *nodeProbeLock) acquire(ctx context.Context, id int64) (func(), error) {
	for ctx.Err() == nil {
		l.mu.Lock()
		done := l.active[id]
		if done == nil {
			if l.active == nil {
				l.active = make(map[int64]chan struct{})
			}
			done = make(chan struct{})
			l.active[id] = done
			l.mu.Unlock()
			return func() {
				l.mu.Lock()
				delete(l.active, id)
				close(done)
				l.mu.Unlock()
			}, nil
		}
		l.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
	return nil, ctx.Err()
}

func (s *Server) ProbeNode(ctx context.Context, id int64) (model.NodeLatency, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	release, err := s.latencyProbes.acquire(ctx, id)
	if err != nil {
		return model.NodeLatency{}, fmt.Errorf("%w: %w", errProbeAgent, err)
	}
	defer release()

	epoch := s.restoreEpoch.Load()
	session := s.WS.currentPeer(id)
	targets, err := s.probeTargets(id)
	for err == nil {
		res := model.NodeLatency{Points: []model.LatencyPointResult{}}
		if len(targets) != 0 {
			res, err = s.requestLatency(ctx, session, targets)
			if err != nil {
				break
			}
		}
		targets, err = s.saveLatencyIfCurrent(id, targets, res, epoch)
		if err == nil && targets == nil {
			s.WS.mu.Lock()
			mergeRouteLabels(res.Points, s.WS.routes[id])
			s.WS.mu.Unlock()
			return res, nil
		}
	}
	return model.NodeLatency{}, err
}

// If an administrator changes the targets during the network round trip,
// return the new selection for a retry. A nil selection means the result was saved.
func (s *Server) saveLatencyIfCurrent(id int64, targets []p.ProbeTarget, res model.NodeLatency, epoch uint64) ([]p.ProbeTarget, error) {
	s.gate.Lock()
	defer s.gate.Unlock()
	if s.restoreEpoch.Load() != epoch {
		return nil, fmt.Errorf("%w: database restored during probe", errProbeAgent)
	}
	node, err := s.store.GetNode(id)
	if err != nil {
		return nil, err
	}
	settings, err := s.cachedSettings()
	if err != nil {
		return nil, err
	}
	current := resolveNodeTargets(settings.LatencyTargets, node)
	if !slices.Equal(current, targets) {
		return current, nil
	}
	if err := s.store.InsertLatencySamples(id, res); err != nil {
		return nil, err
	}
	s.WS.setLatency(id, res)
	s.checkLatencyAlert(node, res, settings)
	return nil, nil
}

func (s *Server) requestLatency(ctx context.Context, session *peer, targets []p.ProbeTarget) (model.NodeLatency, error) {
	req := p.ProbeLatencyPayload{Targets: targets, Count: 4, TimeoutMs: 1000}
	env, err := s.WS.sendToPeer(ctx, session, p.ProbeLatency, req)
	if err != nil {
		return model.NodeLatency{}, fmt.Errorf("%w: %w", errProbeAgent, err)
	}
	var ack p.ProbeLatencyAckPayload
	if env.Type != p.ProbeLatencyAck || json.Unmarshal(env.Payload, &ack) != nil {
		return model.NodeLatency{}, fmt.Errorf("%w: invalid acknowledgment", errProbeAgent)
	}
	if !ack.OK {
		return model.NodeLatency{}, fmt.Errorf("%w: %s", errProbeAgent, ack.Error)
	}
	if ack.UpdatedAt <= 0 || len(ack.Points) != len(targets) {
		return model.NodeLatency{}, fmt.Errorf("%w: incomplete probe results", errProbeAgent)
	}
	for i, point := range ack.Points {
		if point.Name != targets[i].Name || point.LatencyMs < 0 || point.LossPct < 0 || point.LossPct > 100 {
			return model.NodeLatency{}, fmt.Errorf("%w: invalid point result", errProbeAgent)
		}
		ack.Points[i].Endpoint = probeEndpoint(targets[i])
	}
	return model.NodeLatency{UpdatedAt: ack.UpdatedAt, Points: ack.Points}, nil
}

func (s *Server) probeInBackground(id int64) {
	if _, err := s.ProbeNode(context.Background(), id); err != nil {
		log.Printf("probe node %d: %v", id, err)
	}
}
