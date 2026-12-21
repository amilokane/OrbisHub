package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/hostservice"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

func (s *Server) nodePortHopRules(nodeID int64) ([]p.PortHopRule, error) {
	ins, err := s.store.ListInboundsByNode(nodeID)
	if err != nil {
		return nil, err
	}
	ports, err := s.portForwardPortsByNode(nodeID)
	if err != nil {
		return nil, err
	}
	return checkedPortHops(ins, ports)
}

func inboundHopRanges(in model.Inbound) ([]spec.PortHopRange, string, error) {
	if !in.Enabled || in.KernelType != spec.TypeSingbox || in.Protocol != "hysteria2" {
		return nil, "", nil
	}
	var cfg spec.InboundConfig
	if err := json.Unmarshal([]byte(in.ConfigJSON), &cfg); err != nil {
		return nil, "", errors.New("invalid port hopping configuration")
	}
	return spec.ParsePortHopRanges(cfg.Hy2HopPorts)
}

// Use the helper's validation on the proposed snapshot, including any saved
// forward listeners and ordinary UDP sockets the helper cannot see.
func checkedPortHops(ins []model.Inbound, forwardPorts map[int]bool) ([]p.PortHopRule, error) {
	rules := []p.PortHopRule{}
	udp := map[int]string{}
	for port := range forwardPorts {
		udp[port] = "port_forward"
	}
	for _, in := range ins {
		if !in.Enabled {
			continue
		}
		if adapter, ok := kernel.Default.Get(in.KernelType); ok && slices.Contains(adapter.PortNetworks(in), "udp") {
			udp[in.Port] = in.Name
		}
	}
	for _, in := range ins {
		ranges, norm, err := inboundHopRanges(in)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", in.Name, err)
		}
		if len(ranges) == 0 {
			continue
		}
		for port, name := range udp {
			if port == in.Port {
				continue
			}
			for _, r := range ranges {
				if port >= r.Start && port <= r.End {
					return nil, fmt.Errorf("%s: hopping range %s overlaps UDP port %d (%s)", in.Name, r.String(), port, name)
				}
			}
		}
		rules = append(rules, p.PortHopRule{
			ListenPort: in.Port,
			PortRanges: strings.Split(norm, ","),
		})
	}
	return hostservice.ValidatePortHopRules(rules)
}

func (s *Server) applyPortHops(ctx context.Context, nodeID int64, q *peer, attempt uint64, retryDelay time.Duration) (err error) {
	q.hopMu.Lock()
	defer q.hopMu.Unlock()
	m := s.WS
	m.mu.Lock()
	if m.peers[nodeID] != q || q.hopAttempt != attempt || q.stopping {
		m.mu.Unlock()
		return errors.New("superseded port hopping request")
	}
	q.hopRecheck = time.Time{}
	checkingUpgrade := q.upgradeAccepted
	q.hopResult = model.SyncResult{AttemptedAt: time.Now().Unix(), Pending: true}
	m.mu.Unlock()
	failure := "render"
	var response p.PortHopReply
	defer func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.peers[nodeID] != q || q.hopAttempt != attempt {
			return
		}
		if response.OK && response.Status.Updating {
			q.hopRecheck = time.Now().Add(configRetryInterval)
			q.hopResult.RetryAt = q.hopRecheck.Unix()
			return
		}
		if checkingUpgrade && response.OK && response.Status.HelperVersion != "" {
			q.upgradeAccepted = false
			q.upgradeUntil = time.Time{}
		}
		q.hopResult.Pending = false
		if err != nil {
			q.hopResult.Error = failure
			if errors.Is(err, context.DeadlineExceeded) {
				q.hopResult.Error = "timeout"
			}
			if retryDelay == 0 {
				q.hopRecheck = time.Now().Add(5 * time.Minute)
				q.hopResult.RetryAt = q.hopRecheck.Unix()
			} else {
				q.hopResult.RetryAt = time.Now().Add(retryDelay).Unix()
			}
		} else if response.Status.Unmanaged {
			q.hopResult = model.SyncResult{}
		} else if response.Status.HelperVersion == "" && !response.Status.Writable {
			// Legacy agents cannot distinguish plain Docker from a missing socket.
			q.hopRecheck = time.Now().Add(5 * time.Minute)
			q.hopResult = model.SyncResult{AttemptedAt: time.Now().Unix(), Pending: true, RetryAt: q.hopRecheck.Unix()}
		}
	}()
	rules, err := s.nodePortHopRules(nodeID)
	if err != nil {
		return err
	}
	failure = "delivery"
	if checkingUpgrade || len(rules) == 0 {
		// Older agents also expose the helper's persistent rules through status.
		response, err = s.sendPortHops(ctx, q, p.PortHopRequest{Action: "status"})
		if err != nil {
			return err
		}
		if !response.OK {
			failure = "rejected"
			return errors.New("port hopping status rejected")
		}
		if response.Status.Updating || len(rules) == 0 && len(response.Status.PortHops) == 0 {
			return nil
		}
	}
	response, err = s.sendPortHops(ctx, q, p.PortHopRequest{
		Action:   "sync_port_hopping",
		PortHops: rules,
	})
	if err != nil {
		return err
	}
	if !response.OK || response.Status.Unmanaged || !hostservice.EqualPortHopRules(response.Status.PortHops, rules) {
		failure = "rejected"
		return errors.New("agent did not confirm the requested port hopping rules")
	}
	return nil
}

func (s *Server) beginPortHops(nodeID int64) (*peer, uint64) {
	s.WS.mu.Lock()
	defer s.WS.mu.Unlock()
	q := s.WS.peers[nodeID]
	if q == nil || !q.supportsPortHopping || q.stopping {
		return nil, 0
	}
	q.hopRecheck = time.Time{}
	q.hopAttempt++
	return q, q.hopAttempt
}

func (s *Server) syncNodePortHoppingAsync(nodeID int64) {
	q, attempt := s.beginPortHops(nodeID)
	if q == nil {
		return
	}
	s.schedulePortHops(nodeID, q, attempt)
}

func (s *Server) schedulePortHops(nodeID int64, q *peer, attempt uint64) {
	s.goBackground(func() {
		for _, delay := range []time.Duration{5 * time.Second, 20 * time.Second, 0} {
			err := s.applyPortHops(context.Background(), nodeID, q, attempt, delay)
			if err == nil {
				return
			}
			s.WS.mu.Lock()
			current := s.WS.peers[nodeID] == q && q.hopAttempt == attempt
			s.WS.mu.Unlock()
			if !current {
				return
			}
			log.Printf("sync port hopping for node %d: %v", nodeID, err)
			if delay == 0 {
				return
			}
			select {
			case <-q.done:
				return
			case <-time.After(delay):
			}
		}
	})
}

func (s *Server) sendPortHops(ctx context.Context, q *peer, req p.PortHopRequest) (p.PortHopReply, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	kind, ack := p.PortHopping, p.PortHoppingAck
	s.WS.mu.Lock()
	if q.legacyHops {
		kind, ack = p.LegacyHostRequest, p.LegacyHostAck
	}
	s.WS.mu.Unlock()
	env, err := s.WS.sendToPeer(ctx, q, kind, req)
	var response p.PortHopReply
	if err != nil {
		return response, err
	}
	if env.Type != ack || json.Unmarshal(env.Payload, &response) != nil {
		return response, errors.New("invalid port hopping acknowledgment")
	}
	if kind == p.LegacyHostRequest && response.Status.HelperVersion != "" {
		s.WS.mu.Lock()
		q.legacyHostService = true
		s.WS.mu.Unlock()
	}
	return response, nil
}
