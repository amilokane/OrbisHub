package hub

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/sub"
)

var errInvalidRelay = errors.New("invalid relay")

func incompatibleExit(kind, protocol, transport string) error {
	return fmt.Errorf("%w: %s cannot dial %s with transport %s", errInvalidRelay, kind, protocol, transport)
}

func relayReferenceError(err error, name string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s does not exist", errInvalidRelay, name)
	}
	return err
}

func (s *Server) validateRelay(r model.Relay) (model.Inbound, error) {
	var entry model.Inbound
	if r.Name == "" || (r.Mode != "client_chain" && r.Mode != "server_detour" && r.Mode != "port_forward") {
		return entry, fmt.Errorf("%w: provide a name and valid mode", errInvalidRelay)
	}
	if r.FailoverStrategy != "" && r.FailoverStrategy != "failover" && r.FailoverStrategy != "url_test" {
		return entry, fmt.Errorf("%w: invalid failover_strategy", errInvalidRelay)
	}
	entry, err := s.store.GetInbound(r.EntryInboundID)
	if err != nil {
		return entry, relayReferenceError(err, "entry inbound")
	}
	if r.Mode == "port_forward" {
		if r.ListenPort < 1 || r.ListenPort > 65535 {
			return entry, fmt.Errorf("%w: port_forward requires listen_port in 1..65535", errInvalidRelay)
		}
		if r.Enabled {
			ins, err := s.store.ListInboundsByNode(entry.NodeID)
			if err != nil {
				return entry, err
			}
			for _, other := range ins {
				if other.Enabled && other.Port == r.ListenPort {
					return entry, fmt.Errorf("%w: listen_port %d conflicts with inbound %q", errInvalidRelay, r.ListenPort, other.Name)
				}
			}
			existingRelays, err := s.store.ListRelays()
			if err == nil {
				for _, other := range existingRelays {
					if other.ID != r.ID && other.Enabled && other.Mode == "port_forward" && other.ListenPort == r.ListenPort {
						if otherEntry, oerr := s.store.GetInbound(other.EntryInboundID); oerr == nil && otherEntry.NodeID == entry.NodeID {
							return entry, fmt.Errorf("%w: listen_port %d conflicts with relay %q", errInvalidRelay, r.ListenPort, other.Name)
						}
					}
				}
			}
		}
	}
	if r.ID != 0 && !r.Enabled && r.Mode == "server_detour" && r.ExitInboundID == nil && r.ExitExternalID == nil && (r.ExitType == "inbound" || r.ExitType == "external") {
		// An administrator can explicitly disable a detour after its exit was deleted.
		return entry, nil
	}
	validateExit := func(exitType string, inID, extID *int64) (string, string, error) {
		switch exitType {
		case "inbound":
			if inID == nil || extID != nil || *inID == entry.ID {
				return "", "", fmt.Errorf("%w: select a different inbound as the only exit", errInvalidRelay)
			}
			in, err := s.store.GetInbound(*inID)
			if err != nil {
				return "", "", relayReferenceError(err, "exit inbound")
			}
			var cfg kernel.InboundConfig
			if in.ConfigJSON != "" {
				if err := json.Unmarshal([]byte(in.ConfigJSON), &cfg); err != nil {
					return "", "", err
				}
			}
			return in.Protocol, cfg.Transport, nil
		case "external":
			if extID == nil || inID != nil {
				return "", "", fmt.Errorf("%w: select an external node as the only exit", errInvalidRelay)
			}
			n, err := s.store.GetExternalNode(*extID)
			if err != nil {
				return "", "", relayReferenceError(err, "external exit")
			}
			target, err := sub.ExternalNodeToEndpoint(n)
			if err != nil {
				return "", "", fmt.Errorf("%w: unusable external exit: %v", errInvalidRelay, err)
			}
			return target.Protocol, target.Config.Transport, nil
		default:
			return "", "", fmt.Errorf("%w: unknown exit type", errInvalidRelay)
		}
	}
	protocol, transport, err := validateExit(r.ExitType, r.ExitInboundID, r.ExitExternalID)
	if err != nil {
		return entry, err
	}
	if r.Mode == "server_detour" && r.Enabled {
		if !spec.SupportsRelay(entry.KernelType, protocol, transport) {
			return entry, incompatibleExit(entry.KernelType, protocol, transport)
		}
	}
	for _, b := range r.BackupExits {
		bp, bt, err := validateExit(b.ExitType, b.ExitInboundID, b.ExitExternalID)
		if err != nil {
			return entry, err
		}
		if r.Mode == "server_detour" && r.Enabled && !spec.SupportsRelay(entry.KernelType, bp, bt) {
			return entry, incompatibleExit(entry.KernelType, bp, bt)
		}
	}
	return entry, nil
}

func (s *Server) syncEntries(entries []model.Inbound) {
	seen := make(map[db.NodeKernelRef]bool)
	for _, in := range entries {
		ref := db.NodeKernelRef{NodeID: in.NodeID, KernelType: in.KernelType}
		if !seen[ref] {
			seen[ref] = true
			go s.backgroundSync(in.NodeID, in.KernelType)
		}
	}
}

func (s *Server) relaySyncEntries(r model.Relay) ([]model.Inbound, error) {
	if !r.Enabled {
		return nil, nil
	}
	var entries []model.Inbound
	if r.Mode == "server_detour" || r.Mode == "port_forward" {
		entry, err := s.store.GetInbound(r.EntryInboundID)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	if r.ExitInboundID == nil {
		return entries, nil
	}
	exit, err := s.store.GetInbound(*r.ExitInboundID)
	if err != nil {
		return nil, err
	}
	if r.Mode == "server_detour" {
		entries = append(entries, exit)
	}
	// A trusted entry grants source access to this destination node, including
	// a second managed kernel even if the relay references only one inbound.
	node, err := s.store.GetNode(exit.NodeID)
	if err != nil {
		return nil, err
	}
	if node.Routing != nil && (node.Routing.BlockCNInbound || node.Routing.RelayWhitelistOnly) {
		filtered, err := s.store.ListInboundsByNode(exit.NodeID)
		if err != nil {
			return nil, err
		}
		entries = append(entries, filtered...)
	}
	return entries, nil
}

func (s *Server) relays(w http.ResponseWriter, req *http.Request) {
	if req.Method == http.MethodGet {
		rows, err := s.store.ListRelays()
		result(w, rows, err)
		return
	}
	var patch json.RawMessage
	if req.Method != http.MethodDelete && !body(w, req, &patch) {
		return
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if !s.requestEpochCurrent(w, req) {
		return
	}
	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	id, _ := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	r := model.Relay{Enabled: true, Mode: "client_chain"}
	var entries []model.Inbound
	if req.Method != http.MethodPost {
		var err error
		r, err = s.store.GetRelay(id)
		if err != nil {
			result(w, nil, err)
			return
		}
		entries, err = s.relaySyncEntries(r)
		if err != nil {
			result(w, nil, err)
			return
		}
	}
	if req.Method == http.MethodDelete {
		err := s.store.DeleteRelay(id)
		if err == nil {
			s.syncEntries(entries)
		}
		result(w, ok, err)
		return
	}
	if err := json.Unmarshal(patch, &r); err != nil {
		fail(w, http.StatusBadRequest, "invalid relay fields")
		return
	}
	r.ID = id
	r.Name = strings.TrimSpace(r.Name)
	_, err := s.validateRelay(r)
	if errors.Is(err, errInvalidRelay) {
		fail(w, 400, err.Error())
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	updated, err := s.relaySyncEntries(r)
	if err != nil {
		result(w, nil, err)
		return
	}
	entries = append(entries, updated...)
	status := http.StatusOK
	if req.Method == http.MethodPost {
		status = http.StatusCreated
		r, err = s.store.CreateRelay(r)
	} else if err = s.store.UpdateRelay(r); err == nil {
		r, err = s.store.GetRelay(id)
	}
	if errors.Is(err, db.ErrDetourGraph) {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	s.syncEntries(entries)
	reply(w, status, r)
}

// Invalid legacy configurations and unavailable exits have no dialable target.
func (s *Server) relayTarget(r model.Relay) (sub.Endpoint, bool, error) {
	switch r.ExitType {
	case "inbound":
		if r.ExitInboundID != nil {
			in, err := s.store.GetInbound(*r.ExitInboundID)
			if err != nil || !in.Enabled {
				return sub.Endpoint{}, false, err
			}
			n, err := s.store.GetNode(in.NodeID)
			if err != nil || !nodeAvailable(n, time.Now()) {
				return sub.Endpoint{}, false, err
			}
			a, ok := kernel.Default.Get(in.KernelType)
			if !ok {
				return sub.Endpoint{}, false, nil
			}
			ctx := kernel.ExportContext{Node: n, Inbounds: []model.Inbound{in}, Users: map[int64][]model.User{in.ID: {s.relayUser(r)}}}
			eps, err := a.ExportEndpoints(ctx)
			if err != nil || len(eps) == 0 {
				return sub.Endpoint{}, false, nil
			}
			return sub.Endpoint{ProxyEndpoint: eps[0], Node: n, KernelType: in.KernelType, Source: "managed"}, true, nil
		}
	case "external":
		if r.ExitExternalID != nil {
			n, err := s.store.GetExternalNode(*r.ExitExternalID)
			if err != nil || !n.Enabled {
				return sub.Endpoint{}, false, err
			}
			ep, err := sub.ExternalNodeToEndpoint(n)
			return ep, err == nil, nil
		}
	}
	return sub.Endpoint{}, false, nil
}

func nodeAvailable(n model.Node, now time.Time) bool {
	return n.Enabled && (n.ExpireAt == nil || n.ExpireAt.After(now)) && (n.TrafficLimit == 0 || n.TrafficUsed < n.TrafficLimit)
}

// Both ends derive the same private credential. Moving a relay to a different
// exit gives it a different identity, even when IDs are reused after restore.
func (s *Server) relayUser(r model.Relay) model.User {
	mac := hmac.New(sha256.New, []byte(s.cfg.JWTSecret))
	fmt.Fprintf(mac, "orbishub/relay/v1/%d/%d/%d", r.ID, *r.ExitInboundID, r.CreatedAt.UnixNano())
	sum := mac.Sum(nil)
	var id uuid.UUID
	copy(id[:], sum)
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return model.User{Username: "@orbishub-relay:" + id.String(), UUID: id.String(), Password: base64.RawURLEncoding.EncodeToString(sum[16:])}
}

func (s *Server) relayOutbounds(id int64, kind string) ([]spec.RelayOutbound, error) {
	rows, err := s.store.ListNodeDetours(id, kind)
	if err != nil {
		return nil, err
	}
	var out []spec.RelayOutbound
	for _, r := range rows {
		ep, available, err := s.relayTarget(r)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		// Automatic HA failover: if primary exit is unavailable or offline, walk backup exits.
		primaryHealthy := available && (ep.Node.ID == 0 || s.WS == nil || s.WS.online(ep.Node.ID))
		if !primaryHealthy && len(r.BackupExits) > 0 {
			for _, backup := range r.BackupExits {
				alt := r
				alt.ExitType = backup.ExitType
				alt.ExitInboundID = backup.ExitInboundID
				alt.ExitExternalID = backup.ExitExternalID
				bep, bok, berr := s.relayTarget(alt)
				if berr != nil && !errors.Is(berr, sql.ErrNoRows) {
					continue
				}
				if bok && (bep.Node.ID == 0 || s.WS == nil || s.WS.online(bep.Node.ID)) {
					ep, available = bep, true
					break
				}
			}
		}
		out = append(out, spec.RelayOutbound{RelayID: r.ID, EntryInboundID: r.EntryInboundID, Reject: !available, Target: ep.ProxyEndpoint, Insecure: ep.Insecure})
	}
	return out, nil
}

func (s *Server) relayPortForwards(nodeID int64, kind string) ([]spec.PortForward, error) {
	rows, err := s.store.ListNodePortForwards(nodeID, kind)
	if err != nil {
		return nil, err
	}
	var out []spec.PortForward
	for _, r := range rows {
		if r.ListenPort < 1 || r.ListenPort > 65535 {
			continue
		}
		ep, available, err := s.relayTarget(r)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if (!available || (ep.Node.ID != 0 && s.WS != nil && !s.WS.online(ep.Node.ID))) && len(r.BackupExits) > 0 {
			for _, backup := range r.BackupExits {
				alt := r
				alt.ExitType = backup.ExitType
				alt.ExitInboundID = backup.ExitInboundID
				alt.ExitExternalID = backup.ExitExternalID
				bep, bok, _ := s.relayTarget(alt)
				if bok && (bep.Node.ID == 0 || s.WS == nil || s.WS.online(bep.Node.ID)) {
					ep, available = bep, true
					break
				}
			}
		}
		if !available || ep.Host == "" || ep.Port <= 0 {
			continue
		}
		out = append(out, spec.PortForward{
			RelayID:    r.ID,
			ListenPort: r.ListenPort,
			TargetHost: ep.Host,
			TargetPort: ep.Port,
		})
	}
	return out, nil
}

func (s *Server) probeRelayHandler(w http.ResponseWriter, req *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, http.StatusBadRequest, "invalid relay id")
		return
	}
	r, err := s.store.GetRelay(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	entry, err := s.store.GetInbound(r.EntryInboundID)
	if err != nil {
		result(w, nil, err)
		return
	}
	if !s.WS.online(entry.NodeID) {
		fail(w, http.StatusBadGateway, "entry host is offline")
		return
	}
	ep, available, err := s.relayTarget(r)
	if err != nil {
		result(w, nil, err)
		return
	}
	if !available || ep.Host == "" || ep.Port <= 0 {
		fail(w, http.StatusBadRequest, "relay exit is unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), 15*time.Second)
	defer cancel()
	env, err := s.WS.SendCommand(ctx, entry.NodeID, p.ProbeLatency, p.ProbeLatencyPayload{
		Targets:   []p.ProbeTarget{{Name: r.Name, Host: ep.Host, Port: ep.Port}},
		Count:     3,
		TimeoutMs: 3000,
	})
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	var ack p.ProbeLatencyAckPayload
	if env.Type != p.ProbeLatencyAck || json.Unmarshal(env.Payload, &ack) != nil || !ack.OK || len(ack.Points) == 0 {
		msg := ack.Error
		if msg == "" {
			msg = "relay probe failed"
		}
		fail(w, http.StatusBadGateway, msg)
		return
	}
	pt := ack.Points[0]
	reply(w, http.StatusOK, map[string]any{
		"relay_id":    r.ID,
		"ok":          pt.OK,
		"latency_ms":  pt.LatencyMs,
		"loss_pct":    pt.LossPct,
		"error":       pt.Error,
		"target_host": ep.Host,
		"target_port": ep.Port,
		"checked_at":  ack.UpdatedAt,
	})
}
