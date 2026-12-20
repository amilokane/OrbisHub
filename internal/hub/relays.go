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
	"reflect"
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
			if _, err := checkedPortHops(ins, map[int]bool{r.ListenPort: true}); err != nil {
				return entry, fmt.Errorf("%w: %v", errInvalidRelay, err)
			}
			for _, other := range ins {
				if other.Enabled && other.Port == r.ListenPort {
					return entry, fmt.Errorf("%w: listen_port %d conflicts with inbound %q", errInvalidRelay, r.ListenPort, other.Name)
				}
			}
			for _, kt := range []string{spec.TypeSingbox, spec.TypeXray} {
				existingRelays, err := s.store.ListNodePortForwards(entry.NodeID, kt)
				if err != nil {
					return entry, err
				}
				for _, other := range existingRelays {
					if other.ID != r.ID && other.Enabled && other.ListenPort == r.ListenPort {
						return entry, fmt.Errorf("%w: listen_port %d conflicts with relay %q", errInvalidRelay, r.ListenPort, other.Name)
					}
				}
			}
		}
	}
	if r.ID != 0 && !r.Enabled && r.Mode == "server_detour" && r.ExitInboundID == nil && r.ExitExternalID == nil && (r.ExitType == "inbound" || r.ExitType == "external") {
		// An administrator can explicitly disable a detour after its exit was deleted.
		return entry, nil
	}
	var scoped *model.ExternalNode
	var ordinary bool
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
			if in.RestrictedRelayID != 0 && r.Enabled && r.Mode != "client_chain" {
				return "", "", fmt.Errorf("%w: dedicated airport entries cannot be relay exits", errInvalidRelay)
			}
			ordinary = true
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
			if n.Scope == "" {
				ordinary = true
			} else if r.Enabled && r.Mode != "client_chain" {
				if r.Mode != "server_detour" || n.Scope != "shared" || n.OwnerID == 0 {
					return "", "", fmt.Errorf("%w: select a shared airport exit and server detour", errInvalidRelay)
				}
				if entry.Protocol != "vless" && entry.Protocol != "vmess" && entry.Protocol != "trojan" {
					return "", "", fmt.Errorf("%w: use a dedicated VLESS, VMess or Trojan entry", errInvalidRelay)
				}
				if scoped != nil && (scoped.OwnerID != n.OwnerID || (scoped.SubscriptionID == nil) != (n.SubscriptionID == nil) || scoped.SubscriptionID != nil && *scoped.SubscriptionID != *n.SubscriptionID) {
					return "", "", fmt.Errorf("%w: all airport exits must have the same owner and source", errInvalidRelay)
				}
				scoped = &n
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
	lookup := s.relayLookup()
	var primary sub.Endpoint
	if r.Mode == "port_forward" && r.Enabled && len(r.BackupExits) > 0 {
		var ok bool
		primary, ok, err = lookup.forwardEndpoint(r)
		if err != nil {
			return entry, err
		}
		if !ok {
			return entry, fmt.Errorf("%w: invalid primary port forward endpoint", errInvalidRelay)
		}
	}
	for _, b := range r.BackupExits {
		bp, bt, err := validateExit(b.ExitType, b.ExitInboundID, b.ExitExternalID)
		if err != nil {
			return entry, err
		}
		if r.Mode == "port_forward" && r.Enabled {
			backup, ok, err := lookup.forwardEndpoint(withExit(r, b))
			if err != nil {
				return entry, err
			}
			if !ok || r.ExitType != b.ExitType || !compatibleForward(primary, backup) {
				return entry, fmt.Errorf("%w: port forward backups must accept the same client configuration as the primary", errInvalidRelay)
			}
		}
		if r.Mode == "server_detour" && r.Enabled && !spec.SupportsRelay(entry.KernelType, bp, bt) {
			return entry, incompatibleExit(entry.KernelType, bp, bt)
		}
	}
	if scoped != nil {
		if ordinary {
			return entry, fmt.Errorf("%w: dedicated airport entries require shared exits only", errInvalidRelay)
		}
		dependencies, err := s.store.DetourEntriesForInbound(entry.ID)
		if err != nil {
			return entry, err
		}
		if len(dependencies) > 0 {
			return entry, fmt.Errorf("%w: entry is already a relay exit", errInvalidRelay)
		}
	}
	return entry, nil
}

func (s *Server) syncEntries(entries []model.Inbound) {
	if len(entries) == 0 {
		return
	}
	epoch := s.restoreEpoch.Load()
	targets := make(map[db.NodeKernelRef]p.KickUserPayload)
	for _, in := range entries {
		targets[db.NodeKernelRef{NodeID: in.NodeID, KernelType: in.KernelType}] = p.KickUserPayload{}
	}
	s.goBackground(func() { s.syncTargets(targets, epoch) })
}

func (s *Server) syncDependentRelaysAsync(nodeID int64, epoch uint64) {
	s.goBackground(func() {
		if s.restoreEpoch.Load() != epoch {
			return
		}
		entries, err := s.store.DetourEntriesForNode(nodeID)
		if err != nil || len(entries) == 0 || s.restoreEpoch.Load() != epoch {
			return
		}
		s.syncEntries(entries)
	})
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
	seenExit := map[int64]bool{}
	addExit := func(exitID int64) error {
		if exitID <= 0 || seenExit[exitID] {
			return nil
		}
		seenExit[exitID] = true
		exit, err := s.store.GetInbound(exitID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if r.Mode == "server_detour" {
			entries = append(entries, exit)
		}
		// A trusted entry grants source access to this destination node, including
		// a second managed kernel even if the relay references only one inbound.
		node, err := s.store.GetNodeConfig(exit.NodeID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if node.Routing != nil && (node.Routing.BlockCNInbound || node.Routing.RelayWhitelistOnly) {
			filtered, err := s.store.ListInboundsByNode(exit.NodeID)
			if err != nil {
				return err
			}
			entries = append(entries, filtered...)
		}
		return nil
	}
	if r.ExitInboundID != nil {
		if err := addExit(*r.ExitInboundID); err != nil {
			return nil, err
		}
	}
	for _, b := range r.BackupExits {
		if b.ExitType == "inbound" && b.ExitInboundID != nil {
			if err := addExit(*b.ExitInboundID); err != nil {
				return nil, err
			}
		}
	}
	return entries, nil
}

func (s *Server) relays(w http.ResponseWriter, req *http.Request) {
	if req.Method == http.MethodGet {
		rows, err := s.store.ListRelays()
		lookup := s.relayLookup()
		for i, r := range rows {
			if r.Mode != "port_forward" || !r.Enabled {
				continue
			}
			choice, selectErr := lookup.selectForward(r)
			if selectErr != nil {
				result(w, nil, selectErr)
				return
			}
			rows[i].ForwardStatus = choice.status
			rows[i].SkippedIncompatible = choice.incompatible
		}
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
	if r.Mode == "port_forward" && r.FailoverStrategy == "url_test" {
		r.FailoverStrategy = "failover"
	}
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

// Reuse raw configuration only within this render or request. Client profiles,
// per-relay credentials and online status are evaluated for each candidate.
type relayLookup struct {
	*Server
	inbounds map[int64]model.Inbound
	nodes    map[int64]model.Node
	external map[int64]model.ExternalNode
}

func (s *Server) relayLookup() *relayLookup {
	return &relayLookup{Server: s, inbounds: make(map[int64]model.Inbound), nodes: make(map[int64]model.Node), external: make(map[int64]model.ExternalNode)}
}

func lookupRelayRow[T any](cache map[int64]T, id int64, get func(int64) (T, error)) (T, error) {
	if row, ok := cache[id]; ok {
		return row, nil
	}
	row, err := get(id)
	if err == nil {
		cache[id] = row
	}
	return row, err
}

// Read the client parameters even when the primary is disabled. Transparent
// backups must accept profiles that clients already downloaded.
func (s *relayLookup) forwardEndpoint(r model.Relay) (sub.Endpoint, bool, error) {
	return s.loadRelayTarget(r, true)
}

func (s *relayLookup) relayTarget(r model.Relay) (sub.Endpoint, bool, error) {
	return s.loadRelayTarget(r, false)
}

func (s *relayLookup) loadRelayTarget(r model.Relay, profile bool) (sub.Endpoint, bool, error) {
	switch r.ExitType {
	case "inbound":
		if r.ExitInboundID != nil {
			in, err := lookupRelayRow(s.inbounds, *r.ExitInboundID, s.store.GetInbound)
			if err != nil || in.RestrictedRelayID != 0 || (!profile && !in.Enabled) {
				return sub.Endpoint{}, false, err
			}
			n, err := lookupRelayRow(s.nodes, in.NodeID, s.store.GetNodeConfig)
			if err != nil || (!profile && !nodeAvailable(n, time.Now())) {
				return sub.Endpoint{}, false, err
			}
			a, ok := kernel.Default.Get(in.KernelType)
			if !ok {
				return sub.Endpoint{}, false, nil
			}
			// Project both managed exits with the same identity. Actual subscriptions
			// still use the requesting user's credentials and access policy.
			identity := in.ID
			if profile {
				n.Enabled = n.Enabled && in.Enabled
				in.Enabled = true
				identity = 0
			}
			user := s.relayUserForExit(r, identity)
			eps, err := a.ExportEndpoints(kernel.ExportContext{Node: n, Inbounds: []model.Inbound{in}, Users: map[int64][]model.User{in.ID: {user}}})
			if err != nil || len(eps) == 0 {
				return sub.Endpoint{}, false, nil
			}
			return sub.Endpoint{ProxyEndpoint: eps[0], Node: n, KernelType: in.KernelType, Source: "managed"}, true, nil
		}
	case "external":
		if r.ExitExternalID != nil {
			n, err := lookupRelayRow(s.external, *r.ExitExternalID, s.store.GetExternalNode)
			if err != nil || n.Scope != "" && (r.Mode != "server_detour" || n.Scope != "shared" || n.OwnerID == 0) || (!profile && !n.Enabled) {
				return sub.Endpoint{}, false, err
			}
			ep, err := sub.ExternalNodeToEndpoint(n)
			if profile {
				ep.Node.Enabled = n.Enabled
			}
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
func (s *Server) relayUserForExit(r model.Relay, exitInboundID int64) model.User {
	mac := hmac.New(sha256.New, []byte(s.cfg.JWTSecret))
	fmt.Fprintf(mac, "orbishub/relay/v1/%d/%d/%d", r.ID, exitInboundID, r.CreatedAt.UnixNano())
	sum := mac.Sum(nil)
	var id uuid.UUID
	copy(id[:], sum)
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return model.User{Username: "@orbishub-relay:" + id.String(), UUID: id.String(), Password: base64.RawURLEncoding.EncodeToString(sum[16:])}
}

func (s *Server) relayOutbounds(id int64, kind string, rendered map[int64][]model.User) ([]spec.RelayOutbound, error) {
	rows, err := s.store.ListNodeDetours(id, kind)
	if err != nil {
		return nil, err
	}
	lookup := s.relayLookup()
	var out []spec.RelayOutbound
	for _, r := range rows {
		if _, ok := rendered[r.EntryInboundID]; !ok {
			continue
		}
		candidates := make([]model.Relay, 0, 1+len(r.BackupExits))
		candidates = append(candidates, r)
		for _, backup := range r.BackupExits {
			alt := r
			alt.ExitType = backup.ExitType
			alt.ExitInboundID = backup.ExitInboundID
			alt.ExitExternalID = backup.ExitExternalID
			candidates = append(candidates, alt)
		}
		if r.FailoverStrategy == "url_test" && len(r.BackupExits) > 0 {
			var healthy []spec.RelayTarget
			var fallback []spec.RelayTarget
			for idx, cand := range candidates {
				ep, ok, err := lookup.relayTarget(cand)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					if idx == 0 {
						return nil, err
					}
					continue
				}
				if !ok || !spec.SupportsRelay(kind, ep.Protocol, ep.Config.Transport) {
					continue
				}
				rt := spec.RelayTarget{Target: ep.ProxyEndpoint, Insecure: ep.Insecure}
				if ep.Node.ID == 0 || s.WS == nil || s.WS.online(ep.Node.ID) {
					healthy = append(healthy, rt)
				} else {
					fallback = append(fallback, rt)
				}
			}
			chosen := healthy
			if len(chosen) == 0 {
				chosen = fallback
			}
			if len(chosen) == 0 {
				out = append(out, spec.RelayOutbound{RelayID: r.ID, EntryInboundID: r.EntryInboundID, Reject: true})
				continue
			}
			ro := spec.RelayOutbound{
				RelayID:        r.ID,
				EntryInboundID: r.EntryInboundID,
				Target:         chosen[0].Target,
				Insecure:       chosen[0].Insecure,
				Strategy:       "url_test",
			}
			if len(chosen) > 1 {
				ro.Backups = chosen[1:]
			}
			out = append(out, ro)
			continue
		}

		ep, available, err := lookup.relayTarget(r)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if available && !spec.SupportsRelay(kind, ep.Protocol, ep.Config.Transport) {
			available = false
		}
		// Automatic HA failover: if primary exit is unavailable, incompatible, or offline, walk backup exits.
		primaryHealthy := available && (ep.Node.ID == 0 || s.WS == nil || s.WS.online(ep.Node.ID))
		if !primaryHealthy && len(r.BackupExits) > 0 {
			for _, backup := range r.BackupExits {
				alt := r
				alt.ExitType = backup.ExitType
				alt.ExitInboundID = backup.ExitInboundID
				alt.ExitExternalID = backup.ExitExternalID
				bep, bok, berr := lookup.relayTarget(alt)
				if berr != nil && !errors.Is(berr, sql.ErrNoRows) {
					continue
				}
				if !bok || !spec.SupportsRelay(kind, bep.Protocol, bep.Config.Transport) {
					continue
				}
				if bep.Node.ID == 0 || s.WS == nil || s.WS.online(bep.Node.ID) {
					ep, available = bep, true
					break
				}
				if !available {
					ep, available = bep, true
				}
			}
		}
		out = append(out, spec.RelayOutbound{RelayID: r.ID, EntryInboundID: r.EntryInboundID, Reject: !available, Target: ep.ProxyEndpoint, Insecure: ep.Insecure})
	}
	return out, nil
}

func withExit(r model.Relay, ref model.RelayExitRef) model.Relay {
	r.ExitType, r.ExitInboundID, r.ExitExternalID = ref.ExitType, ref.ExitInboundID, ref.ExitExternalID
	return r
}

func compatibleForward(a, b sub.Endpoint) bool {
	// The entry substitutes the address and removes hopping for both exits.
	for _, ep := range []*sub.Endpoint{&a, &b} {
		ep.Name, ep.Host, ep.Port = "", "", 0
		ep.Config.Hy2HopPorts, ep.Config.Hy2HopInterval = "", 0
		ep.Config.Sniff = false
	}
	return a.Insecure == b.Insecure && a.CertFingerprint == b.CertFingerprint && reflect.DeepEqual(a.ProxyEndpoint, b.ProxyEndpoint) && reflect.DeepEqual(a.ClashExtra, b.ClashExtra)
}

type forwardChoice struct {
	relay        model.Relay
	endpoint     sub.Endpoint
	status       string
	incompatible bool
}

func (s *relayLookup) selectForward(r model.Relay) (forwardChoice, error) {
	choice := forwardChoice{status: "unavailable"}
	entry, err := lookupRelayRow(s.inbounds, r.EntryInboundID, s.store.GetInbound)
	if err != nil {
		return choice, err
	}
	if !entry.Enabled || !r.Enabled {
		return choice, nil
	}
	primary, ok, err := s.forwardEndpoint(r)
	if errors.Is(err, sql.ErrNoRows) {
		return choice, nil
	}
	if err != nil || !ok {
		return choice, err
	}
	usable := func(ep sub.Endpoint) bool {
		if !ep.Node.Enabled || ep.Host == "" || ep.Port <= 0 {
			return false
		}
		if ep.Node.ID == 0 {
			return true
		}
		if !nodeAvailable(ep.Node, time.Now()) {
			return false
		}
		// A single exit can still serve traffic without a management connection.
		if len(r.BackupExits) == 0 || s.WS == nil {
			return true
		}
		s.WS.mu.Lock()
		defer s.WS.mu.Unlock()
		q := s.WS.peers[ep.Node.ID]
		return q != nil && q.hello && !q.stopping && !q.stopOnly.Load()
	}
	if usable(primary) {
		choice.relay, choice.endpoint, choice.status = r, primary, "primary"
	}
	for _, ref := range r.BackupExits {
		alt := withExit(r, ref)
		ep, valid, err := s.forwardEndpoint(alt)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return choice, err
		}
		if !valid || r.ExitType != ref.ExitType || !compatibleForward(primary, ep) {
			choice.incompatible = true
			continue
		}
		if choice.status == "unavailable" && usable(ep) {
			choice.relay, choice.endpoint, choice.status = alt, ep, "backup"
		}
	}
	return choice, nil
}

func (s *Server) relayPortForwards(nodeID int64, kind string) ([]spec.PortForward, error) {
	rows, err := s.store.ListNodePortForwards(nodeID, kind)
	if err != nil {
		return nil, err
	}
	lookup := s.relayLookup()
	var out []spec.PortForward
	for _, r := range rows {
		if r.ListenPort < 1 || r.ListenPort > 65535 {
			continue
		}
		choice, err := lookup.selectForward(r)
		if err != nil {
			return nil, err
		}
		if choice.status == "unavailable" {
			continue
		}
		ep := choice.endpoint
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
	var ep sub.Endpoint
	var available bool
	lookup := s.relayLookup()
	if r.Mode == "port_forward" {
		choice, selectErr := lookup.selectForward(r)
		ep, available, err = choice.endpoint, choice.status != "unavailable", selectErr
	} else {
		ep, available, err = lookup.relayTarget(r)
	}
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
