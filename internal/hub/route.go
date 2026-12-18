package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"golang.org/x/sync/errgroup"
)

const (
	routeMaxHops        = 30
	routeCommandTimeout = 20 * time.Second
	routeUpgradeMessage = "Agent does not support traceroute; upgrade the Agent to probe return routes"
)

var errRouteAgent = errors.New("route probe failed")

// getRoute reads the immutable route snapshot while the caller holds m.mu.
func (m *WSManager) getRoute(id int64) (model.NodeRoute, bool) {
	route, ok := m.routes[id]
	return route, ok
}

// A published route and its nested slices are immutable.
func (m *WSManager) setRoute(id int64, route model.NodeRoute) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(route.Points) == 0 {
		delete(m.routes, id)
		return
	}
	m.routes[id] = route
}

func mergeRouteLabels(points []model.LatencyPointResult, route model.NodeRoute) {
	byName := make(map[string]model.RoutePoint, len(route.Points))
	for _, point := range route.Points {
		byName[point.Name] = point
	}
	for i := range points {
		point := byName[points[i].Name]
		points[i].Route, points[i].RouteV6 = "", ""
		if point.Error == "" {
			if point.Family == "IPv6" {
				points[i].RouteV6 = point.Route
			} else {
				points[i].Route = point.Route
			}
		}
		if point.IPv6 != nil && point.IPv6.Error == "" {
			points[i].RouteV6 = point.IPv6.Route
		}
	}
}

func routeFailed(point model.RoutePoint) bool {
	if point.Error != "" || len(point.Hops) == 0 {
		return true
	}
	// Older Agents and saved routes can report success with no responders.
	return !point.Reached && !slices.ContainsFunc(point.Hops, func(hop model.RouteHop) bool {
		ip, err := netip.ParseAddr(hop.IP)
		return err == nil && !ip.IsUnspecified()
	})
}

func routeDue(route model.NodeRoute, now time.Time, supportsTrace bool) bool {
	interval := 24 * time.Hour
	for _, point := range route.Points {
		if supportsTrace && point.Error == routeUpgradeMessage {
			return true
		}
		if routeFailed(point) || point.IPv6 != nil && routeFailed(*point.IPv6) {
			interval = 6 * time.Hour
		}
	}
	return route.CheckedAt == 0 || !now.Before(time.Unix(route.CheckedAt, 0).Add(interval))
}

func (s *Server) getNodeRoute(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if _, err := s.store.GetNode(id); err != nil {
		result(w, nil, err)
		return
	}
	route, err := s.store.GetNodeRoute(id)
	if errors.Is(err, sql.ErrNoRows) {
		reply(w, 200, model.NodeRoute{Points: []model.RoutePoint{}})
		return
	}
	result(w, route, err)
}

func (s *Server) probeNodeRoute(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	route, err := s.traceNode(r.Context(), id, true)
	if errors.Is(err, errRouteAgent) {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	result(w, route, err)
}

func (s *Server) routeInBackground(id int64) {
	if _, err := s.traceNode(context.Background(), id, false); err != nil {
		log.Printf("trace node %d: %v", id, err)
	}
}

func (s *Server) traceNode(ctx context.Context, id int64, force bool) (model.NodeRoute, error) {
	release, err := s.routeProbes.acquire(ctx, id)
	if err != nil {
		return model.NodeRoute{}, err
	}
	defer release()
	s.WS.mu.Lock()
	q := s.WS.peers[id]
	previous, _ := s.WS.getRoute(id)
	supportsTrace := q != nil && q.supportsTrace
	s.WS.mu.Unlock()
	targets, err := s.probeTargets(id)
	if err != nil {
		return model.NodeRoute{}, err
	}
	if q == nil {
		return model.NodeRoute{}, fmt.Errorf("%w: node is offline", errRouteAgent)
	}
	if len(targets) == 0 {
		return model.NodeRoute{CheckedAt: time.Now().Unix(), Points: []model.RoutePoint{}}, nil
	}
	if !force && !routeDue(previous, time.Now(), supportsTrace) {
		return previous, nil
	}

	route := model.NodeRoute{Points: make([]model.RoutePoint, len(targets))}
	var group errgroup.Group
	group.SetLimit(4)
	for i, target := range targets {
		if !supportsTrace {
			route.Points[i] = model.RoutePoint{Name: target.Name, Error: routeUpgradeMessage}
			continue
		}
		group.Go(func() error {
			if ctx.Err() == nil {
				route.Points[i] = s.traceTarget(ctx, q, target)
			}
			return nil
		})
	}
	group.Wait()
	route.CheckedAt = time.Now().Unix()

	// The node may reconnect, its targets may change, or a backup may replace
	// its ID while replies are in flight. Publish only for the original session.
	s.gate.Lock()
	defer s.gate.Unlock()
	if err := ctx.Err(); err != nil {
		return model.NodeRoute{}, err
	}
	if s.WS.currentPeer(id) != q {
		return model.NodeRoute{}, fmt.Errorf("%w: node disconnected during trace", errRouteAgent)
	}
	current, err := s.probeTargets(id)
	if err != nil {
		return model.NodeRoute{}, err
	}
	if !slices.Equal(current, targets) {
		if len(current) == 0 {
			return model.NodeRoute{CheckedAt: route.CheckedAt, Points: []model.RoutePoint{}}, nil
		}
		return model.NodeRoute{}, fmt.Errorf("%w: targets changed during trace", errRouteAgent)
	}
	if err := s.store.SaveNodeRoute(id, route); err != nil {
		return model.NodeRoute{}, err
	}
	s.WS.setRoute(id, route)
	return route, nil
}

func (s *Server) traceTarget(ctx context.Context, q *peer, target p.ProbeTarget) model.RoutePoint {
	point := s.traceFamily(ctx, q, target, 0)
	if point.Error == "" && point.Family == "IPv4" {
		// Let the Agent resolve AAAA and check its local route. Hub DNS and
		// reachability may differ, especially with split-horizon DNS.
		if _, err := netip.ParseAddr(target.Host); err != nil {
			leg := s.traceFamily(ctx, q, target, 6)
			if leg.Error != p.TraceNoIPv6Address && leg.Error != p.TraceNoIPv6Route {
				point.IPv6 = &leg
			}
		}
	}
	return point
}

func (s *Server) traceFamily(ctx context.Context, q *peer, target p.ProbeTarget, family int) model.RoutePoint {
	point := model.RoutePoint{Name: target.Name}
	if family == 6 {
		point.Family = "IPv6"
	}
	commandCtx, cancel := context.WithTimeout(ctx, routeCommandTimeout)
	env, err := s.WS.sendToPeer(commandCtx, q, p.TraceRoute, p.TraceRoutePayload{Host: target.Host, MaxHops: routeMaxHops, Family: family})
	cancel()
	if err != nil {
		point.Error = err.Error()
		return point
	}
	var ack p.TraceRouteAckPayload
	if env.Type != p.TraceRouteAck || json.Unmarshal(env.Payload, &ack) != nil {
		point.Error = "invalid traceroute acknowledgment"
		return point
	}
	if !ack.OK {
		point.Error = ack.Error
		if point.Error == "" {
			point.Error = "Agent traceroute failed"
		}
		return point
	}
	ip, err := netip.ParseAddr(ack.IP)
	if err != nil || ack.Host != target.Host || len(ack.Hops) > routeMaxHops ||
		(ack.Family != "IPv4" && ack.Family != "IPv6") ||
		(ip.Unmap().Is4() != (ack.Family == "IPv4")) || (family == 6 && ack.Family != "IPv6") {
		point.Error = "invalid traceroute result"
		return point
	}
	hops := make([]model.RouteHop, 0, len(ack.Hops))
	lastTTL := 0
	for _, hop := range ack.Hops {
		addr, err := netip.ParseAddr(hop.IP)
		if hop.TTL <= lastTTL || hop.TTL > routeMaxHops || hop.RttMs < 0 ||
			(hop.IP != "" && (err != nil || addr.IsUnspecified() || addr.Unmap().Is4() != ip.Unmap().Is4())) {
			point.Error = "invalid traceroute hop"
			return point
		}
		hops = append(hops, model.RouteHop{TTL: hop.TTL, IP: hop.IP, RttMs: hop.RttMs})
		lastTTL = hop.TTL
	}
	point.Reached, point.Family, point.Hops = ack.Reached, ack.Family, hops
	if routeFailed(point) {
		point.Error = p.TraceNoRouterReplies
		return point
	}
	s.classifier.annotate(ctx, hops)
	point.Route = classifyRoute(hops)
	return point
}
