package hub

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/crypto"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/kernel/spec"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
	"github.com/orbishub/orbishub/internal/sub"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (s *Server) kernelRoutes(a chi.Router) {
	a.Get("/api/kernels", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, kernel.Default.Capabilities()) })
	a.Get("/api/kernels/{kernel}/releases", s.listKernelReleases)
	a.Post("/api/crypto/uuid", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]string{"uuid": uuid.NewString()})
	})
	a.Post("/api/crypto/reality-keypair", func(w http.ResponseWriter, r *http.Request) {
		priv, pub, e := crypto.RealityKeyPair()
		result(w, map[string]string{"private_key": priv, "public_key": pub, "short_id": crypto.RandomHex(8)}, e)
	})
	a.Post("/api/crypto/ss2022-key", func(w http.ResponseWriter, r *http.Request) {
		var v struct{ Method string }
		if r.ContentLength != 0 && !body(w, r, &v) {
			return
		}
		size := 32
		switch v.Method {
		case "2022-blake3-aes-128-gcm":
			size = 16
		case "aes-256-gcm", "chacha20-ietf-poly1305", "", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305":
		default:
			fail(w, 400, "unknown method")
			return
		}
		k, e := crypto.SS2022PSK(size)
		result(w, map[string]string{"key": k}, e)
	})
	a.Get("/api/inbounds", s.listInbounds)
	a.Get("/api/inbounds/{id}/uri", s.inboundURI)
	a.Get("/api/nodes/{id}/inbounds", s.inbounds)
	a.Post("/api/nodes/{id}/inbounds", s.inbounds)
	a.Post("/api/nodes/{id}/inbounds/preview", s.previewSingleInbound)
	a.Get("/api/nodes/{id}/inbound-deployments/{deployment_id}", s.getInboundDeployment)
	a.Post("/api/nodes/{id}/inbound-deployments/{deployment_id}/retry", s.retryInboundDeployment)
	a.Put("/api/inbounds/{id}", s.inbounds)
	a.Patch("/api/inbounds/{id}", s.inbounds)
	a.Delete("/api/inbounds/{id}", s.inbounds)
	for _, action := range []string{"preview", "sync", "install", "restart", "logs"} {
		method := "POST"
		if action == "preview" || action == "logs" {
			method = "GET"
		}
		a.MethodFunc(method, "/api/nodes/{id}/kernels/{kernel}/"+action, s.kernelAction)
	}
}

func (s *Server) inboundURI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, "invalid inbound id")
		return
	}
	in, err := s.store.GetInbound(id)
	if err != nil {
		result(w, nil, err)
		return
	}
	node, err := s.store.GetNode(in.NodeID)
	if err != nil {
		result(w, nil, err)
		return
	}
	// Batch J / R7 publish gate: never expose sharing URI for pending, syncing,
	// failed, isolated, or unverified inbounds.
	if st, serr := s.store.GetInboundPublishState(id); serr == nil && st != nil {
		if st.PublishStatus != model.PublishStatusPublished || st.Isolated {
			failCode(w, http.StatusConflict, "inbound_not_published",
				fmt.Sprintf("inbound is not yet confirmed running (status: %s)", st.PublishStatus))
			return
		}
	}
	// Validate final client-connectable host before generating a single share URI (R1/R11).
	finalHost := in.ShareHost
	if finalHost == "" {
		finalHost = node.Host
	}
	if _, ok := model.IsConnectableHost(finalHost); !ok {
		failCode(w, http.StatusBadRequest, "invalid_connect_host",
			"missing or invalid client connect host; configure host address or inbound share_host first")
		return
	}
	// An administrator can prepare a URI before enabling a legacy unpublished-state inbound.
	in.Enabled = true
	ep, available, notConfirmed, err := s.shareEndpointChecked(node, in)
	if err != nil {
		result(w, nil, err)
		return
	}
	if notConfirmed {
		failCode(w, http.StatusConflict, "credentials_not_confirmed",
			"authorized credentials have not been confirmed in the running kernel yet")
		return
	}
	if !available {
		fail(w, 400, "no sharing credentials: configure inbound credentials or grant access to an active user")
		return
	}
	reply(w, 200, map[string]any{"id": id, "name": in.Name, "protocol": in.Protocol, "kernel_type": in.KernelType, "uri": ep.URI()})
}

func (s *Server) shareEndpointChecked(node model.Node, in model.Inbound) (sub.Endpoint, bool, bool, error) {
	adapter, found := kernel.Default.Get(in.KernelType)
	if !found {
		return sub.Endpoint{}, false, false, errors.New("unknown kernel")
	}
	// Match spec.Credentials runtime priority: when active authorized users
	// exist for this inbound, the kernel serves those users; otherwise it falls
	// back to the inbound's own default credentials.
	ctx := kernel.ExportContext{Node: node, Inbounds: []model.Inbound{in}}
	users, err := s.store.AuthorizedUsers(node, ctx.Inbounds)
	if err != nil {
		return sub.Endpoint{}, false, false, err
	}
	if (in.Protocol == "shadowsocks" || in.RestrictedRelayID != 0) && len(users[in.ID]) == 0 {
		return sub.Endpoint{}, false, false, nil
	}
	snap, err := s.store.GetRuntimeAuthSnapshot(node.ID, in.KernelType)
	if err != nil {
		return sub.Endpoint{}, false, true, err
	}
	if snap == nil {
		if in.PublishStatus != "" {
			return sub.Endpoint{}, false, true, nil
		}
		if len(users[in.ID]) > 0 {
			users[in.ID] = users[in.ID][:1]
			ctx.Users = users
		}
	} else {
		if !slices.Contains(snap.InboundIDs, in.ID) {
			return sub.Endpoint{}, false, true, nil
		}
		if len(users[in.ID]) > 0 {
			var confirmed []model.User
			grants := snap.Grants[in.ID]
			for _, u := range users[in.ID] {
				if grants[u.ID] == credentialFingerprint(in, u) {
					confirmed = append(confirmed, u)
					break
				}
			}
			if len(confirmed) == 0 {
				return sub.Endpoint{}, false, true, nil
			}
			ctx.Users = map[int64][]model.User{in.ID: confirmed}
		}
	}
	endpoints, err := adapter.ExportEndpoints(ctx)
	if err != nil {
		return sub.Endpoint{}, false, false, err
	}
	if len(endpoints) == 0 || !hasShareCredentials(endpoints[0]) {
		return sub.Endpoint{}, false, false, nil
	}
	return sub.Endpoint{ProxyEndpoint: endpoints[0], Node: node, KernelType: in.KernelType, Source: "managed"}, true, false, nil
}

func hasShareCredentials(ep kernel.ProxyEndpoint) bool {
	switch ep.Protocol {
	case "vless", "vmess":
		return ep.UUID != ""
	case "tuic":
		return ep.UUID != "" && ep.Password != ""
	default:
		return ep.Password != ""
	}
}

func (s *Server) listInbounds(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	kind, proto := q.Get("kernel_type"), q.Get("protocol")
	if kind != "" && kind != "singbox" && kind != "xray" {
		fail(w, 400, "invalid kernel_type")
		return
	}
	var rows []model.Inbound
	var err error
	if q.Has("node_id") {
		id, e := strconv.ParseInt(q.Get("node_id"), 10, 64)
		if e != nil {
			fail(w, 400, "invalid node_id")
			return
		}
		rows, err = s.store.ListInboundsByNode(id)
	} else {
		rows, err = s.store.ListAllInbounds()
	}
	if err != nil {
		result(w, nil, err)
		return
	}
	rows = slices.DeleteFunc(rows, func(in model.Inbound) bool {
		return (kind != "" && in.KernelType != kind) || (proto != "" && in.Protocol != proto)
	})
	reply(w, 200, rows)
}

func overlap(a, b string) bool {
	x, y := net.ParseIP(a), net.ParseIP(b)
	return x.Equal(y) || x.IsUnspecified() && (x.To4() == nil || y.To4() != nil) || y.IsUnspecified() && (y.To4() == nil || x.To4() != nil)
}
func (s *Server) portForwardPortsByNode(nodeID int64) (map[int]bool, error) {
	ports := make(map[int]bool)
	for _, kind := range []string{spec.TypeSingbox, spec.TypeXray} {
		relays, err := s.store.ListNodePortForwards(nodeID, kind)
		if err != nil {
			return nil, err
		}
		for _, r := range relays {
			if r.Enabled && r.ListenPort >= 1 && r.ListenPort <= 65535 {
				ports[r.ListenPort] = true
			}
		}
	}
	return ports, nil
}

func (s *Server) inbounds(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var patchEnabled *bool
	var rawInbound inboundSaveRequest
	if r.Method == http.MethodPatch {
		var patch struct {
			Enabled *bool `json:"enabled"`
		}
		if !body(w, r, &patch) {
			return
		}
		if patch.Enabled == nil {
			fail(w, 400, "enabled is required")
			return
		}
		patchEnabled = patch.Enabled
	} else if r.Method == http.MethodPost || r.Method == http.MethodPut {
		rawInbound = inboundSaveRequest{Inbound: model.Inbound{Enabled: true, Listen: "0.0.0.0", ConfigJSON: "{}"}}
		if !body(w, r, &rawInbound) {
			return
		}
	}
	idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(idemKey) > 128 {
		fail(w, 400, "invalid Idempotency-Key")
		return
	}
	actor, _ := r.Context().Value(adminKey{}).(model.Admin)
	s.inboundMu.Lock()
	defer s.inboundMu.Unlock()
	if r.Method != http.MethodGet && !s.requestEpochCurrent(w, r) {
		return
	}
	n := id
	var old model.Inbound
	var targetNode model.Node
	var e error
	if r.Method == "PUT" || r.Method == "PATCH" || r.Method == "DELETE" {
		old, e = s.store.GetInbound(id)
		n = old.NodeID
		if e == nil {
			targetNode, e = s.store.GetNode(n)
		}
	} else {
		targetNode, e = s.store.GetNode(n)
	}
	if e != nil {
		result(w, nil, e)
		return
	}
	var reqHash string
	if r.Method == http.MethodPost && idemKey != "" {
		hb, _ := json.Marshal(rawInbound)
		sum := sha256.Sum256(hb)
		reqHash = fmt.Sprintf("%x", sum)
		cached, _, hit, ierr := s.store.LookupInboundIdempotency(actor.ID, "single_inbound", n, idemKey, reqHash)
		if errors.Is(ierr, db.ErrInboundIdempotencyConflict) {
			failCode(w, http.StatusConflict, "idempotency_conflict", ierr.Error())
			return
		}
		if ierr != nil {
			result(w, nil, ierr)
			return
		}
		if hit {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write(cached)
			return
		}
	}
	var entries []model.Inbound
	if old.ID != 0 {
		entries, e = s.store.DetourEntriesForInbound(old.ID)
		if e != nil {
			result(w, nil, e)
			return
		}
		exits, err := s.store.DetourExitsForEntry(old.ID)
		if err != nil {
			result(w, nil, err)
			return
		}
		entries = append(entries, exits...)
		filtered, err := s.store.SourceDependents(0, old.ID)
		if err != nil {
			result(w, nil, err)
			return
		}
		entries = append(entries, filtered...)
		entries = append(entries, old)
	}
	if r.Method == "DELETE" {
		e = s.store.DeleteInbound(id)
		if e == nil {
			s.syncEntries(entries)
			if old.Protocol == "hysteria2" {
				s.syncNodePortHoppingAsync(old.NodeID)
			}
		}
		result(w, ok, e)
		return
	}
	rows, e := s.store.ListInboundsByNode(n)
	if e != nil || r.Method == "GET" {
		result(w, rows, e)
		return
	}
	v := rawInbound.Inbound
	deployMode := strings.TrimSpace(rawInbound.DeployMode)
	if r.Method == http.MethodPost && deployMode == "save_only" {
		v.Enabled = false
	}
	if r.Method == http.MethodPatch {
		v = old
		v.Enabled = *patchEnabled
	}
	if r.Method == http.MethodPut && !v.UpdatedAt.IsZero() && !v.UpdatedAt.Equal(old.UpdatedAt) {
		fail(w, http.StatusConflict, "inbound changed since it was opened; reload before saving")
		return
	}
	if old.RestrictedRelayID != 0 && v.Protocol != "vless" && v.Protocol != "vmess" && v.Protocol != "trojan" {
		fail(w, 400, "dedicated airport entry requires VLESS, VMess or Trojan")
		return
	}
	v.ID = old.ID
	v.NodeID = n
	if v.Listen == "" {
		v.Listen = "0.0.0.0"
	}
	a, found := kernel.Default.Get(v.KernelType)
	if !found {
		fail(w, 400, "unknown kernel")
		return
	}
	if v.Protocol == "shadowsocks" {
		var cfg kernel.InboundConfig
		if json.Unmarshal([]byte(v.ConfigJSON), &cfg) != nil || !spec.IndividualSS(cfg.SSMethod) {
			fail(w, 400, "managed Shadowsocks requires a multi-user SS2022 AES method")
			return
		}
	}
	if e = a.NormalizeInbound(&v); e != nil {
		fail(w, 400, e.Error())
		return
	}
	if v.Enabled && v.KernelType == spec.TypeXray {
		if err := validateRoutingForKernels(targetNode.Routing, true); err != nil {
			fail(w, 400, err.Error())
			return
		}
	}
	// Check installed kernel version capability matrix (R9).
	parsedCfg, perr := (spec.Base{Kind: v.KernelType}).Parse(v)
	if perr == nil {
		kVer := installedKernelVersion(targetNode, v.KernelType)
		if cerr := spec.SupportedCombination(v.KernelType, v.Protocol, parsedCfg.Transport, parsedCfg.Security, kVer); cerr != nil {
			fail(w, 400, cerr.Error())
			return
		}
	}
	var certFP string
	if v.CertID != nil {
		certObj, cerr := s.store.GetCertificate(*v.CertID)
		if cerr != nil {
			result(w, nil, cerr)
			return
		}
		if v.Enabled && perr == nil {
			targetSNI := effectiveTLSServerName(parsedCfg, v, targetNode)
			if verr := ValidateCertificateMaterial(certObj, targetSNI, time.Now()); verr != nil {
				failCode(w, http.StatusBadRequest, "invalid_certificate", verr.Error())
				return
			}
		}
		certFP = CertificateFingerprint(certObj)
	}
	var pendingPorts []int
	if v.Enabled && old.ID != 0 && !old.Enabled {
		pending, err := s.store.EntryPortForwards(v.ID)
		if err != nil {
			result(w, nil, err)
			return
		}
		reserved := map[int]bool{v.Port: true}
		for _, relay := range pending {
			if reserved[relay.ListenPort] {
				fail(w, 409, "forward conflicts with another port on this entry")
				return
			}
			reserved[relay.ListenPort] = true
			pendingPorts = append(pendingPorts, relay.ListenPort)
			if _, err := s.validateRelay(relay); err != nil {
				fail(w, 409, err.Error())
				return
			}
		}
	}
	if v.Enabled {
		ports, err := s.portForwardPortsByNode(n)
		if err != nil {
			result(w, nil, err)
			return
		}
		if ports[v.Port] {
			fail(w, 409, "listen port conflicts with an enabled port_forward relay")
			return
		}
		for _, port := range pendingPorts {
			ports[port] = true
		}
		proposed := slices.DeleteFunc(slices.Clone(rows), func(in model.Inbound) bool { return in.ID == v.ID })
		if _, err := checkedPortHops(append(proposed, v), ports); err != nil {
			fail(w, http.StatusConflict, err.Error())
			return
		}
	}
	for _, other := range rows {
		if !other.Enabled || !v.Enabled || other.ID == v.ID || other.Port != v.Port || !overlap(other.Listen, v.Listen) {
			continue
		}
		b, ok := kernel.Default.Get(other.KernelType)
		if !ok {
			fail(w, 409, "unknown port owner")
			return
		}
		for _, network := range b.PortNetworks(other) {
			if slices.Contains(a.PortNetworks(v), network) {
				fail(w, 409, "listen port conflict: "+network)
				return
			}
		}
	}
	status := 201
	if r.Method == "POST" {
		v, e = s.store.CreateInboundWithPendingPublishState(v)
	} else {
		status = 200
		v.UpdatedAt = old.UpdatedAt
		if v.Enabled {
			e = s.store.UpdateInboundWithPendingPublishState(v, certFP)
		} else {
			e = s.store.UpdateInbound(v)
		}
		if e == nil {
			v, e = s.store.GetInbound(id)
		}
	}
	if e != nil {
		result(w, nil, e)
		return
	}
	// Batch H / J publish gate & deployment tracking:
	// Every newly created or modified enabled inbound must pass ConfigAck + running Heartbeat
	// before becoming published in subscriptions or share URIs.
	var depID int64
	if v.Enabled {
		depStatus := "syncing"
		itemStatus := "syncing"
		nodeOnline := s.WS.online(v.NodeID)
		kernelInstalled := isKernelInstalled(targetNode, v.KernelType)
		if !nodeOnline {
			depStatus = "waiting_host"
			itemStatus = "waiting"
		} else if !kernelInstalled {
			if deployMode == "install_and_deploy" {
				depStatus = "installing_kernel"
				itemStatus = "waiting"
			} else {
				depStatus = "waiting_host"
				itemStatus = "waiting"
			}
		}
		if r.Method == http.MethodPost {
			dep, derr := s.store.CreateInboundDeployment(model.InboundDeployment{
				NodeID: v.NodeID,
				Kind:   "single",
				Status: depStatus,
				Items: []model.InboundDeploymentItem{
					{
						NodeID:          v.NodeID,
						InboundID:       v.ID,
						Name:            v.Name,
						KernelType:      v.KernelType,
						Protocol:        v.Protocol,
						Port:            v.Port,
						Status:          itemStatus,
						PublishStatus:   model.PublishStatusPending,
						CertFingerprint: certFP,
					},
				},
			})
			if derr == nil {
				depID = dep.ID
				v.DeploymentID = dep.ID
				v.PublishStatus = model.PublishStatusPending
			}
		} else {
			v.PublishStatus = model.PublishStatusPending
			v.Isolated = false
		}
		if r.Method == http.MethodPost && deployMode == "install_and_deploy" && nodeOnline && !kernelInstalled {
			nodeID := v.NodeID
			kType := v.KernelType
			dID := depID
			s.goBackground(func() { s.installKernelAndDeploy(nodeID, kType, dID) })
		} else {
			s.syncEntries(append(entries, v))
		}
	} else {
		if r.Method == http.MethodPost {
			v.PublishStatus = model.PublishStatusPending
		} else {
			s.syncEntries(append(entries, v))
		}
	}
	if v.Protocol == "hysteria2" || old.Protocol == "hysteria2" {
		s.syncNodePortHoppingAsync(v.NodeID)
	}
	if r.Method == http.MethodPost && idemKey != "" {
		_ = s.store.SaveInboundIdempotency(actor.ID, "single_inbound", n, idemKey, reqHash, depID, v)
	}
	reply(w, status, v)
}

type nodeRenderInputs struct {
	node     model.Node
	inbounds []model.Inbound
	users    map[int64][]model.User
}

func (s *Server) desired(id int64, t string) (p.PushKernelConfigPayload, error) {
	v, _, err := s.renderDesiredWithPlan(id, t, &nodeRenderInputs{})
	return v, err
}

func (s *Server) renderDesiredWithPlan(id int64, t string, inputs *nodeRenderInputs) (v p.PushKernelConfigPayload, plan renderedRuntimePlan, e error) {
	return s.renderDesiredWithPlanFiltered(id, t, inputs, nil)
}

func (s *Server) renderDesiredWithPlanFiltered(id int64, t string, inputs *nodeRenderInputs, allowOnly map[int64]bool) (v p.PushKernelConfigPayload, plan renderedRuntimePlan, e error) {
	a, ok := kernel.Default.Get(t)
	if !ok {
		return v, plan, errors.New("unknown kernel")
	}
	if inputs.node.ID == 0 {
		n, err := s.store.GetNode(id)
		if err != nil {
			return v, plan, err
		}
		ins, err := s.store.ListInboundsByNode(id)
		if err != nil {
			return v, plan, err
		}
		if !nodeAvailable(n, time.Now()) {
			ins = nil
		}
		authorized, err := s.store.AuthorizedUsers(n, ins)
		if err != nil {
			return v, plan, err
		}
		*inputs = nodeRenderInputs{node: n, inbounds: ins, users: authorized}
	}
	n, ins := inputs.node, slices.Clone(inputs.inbounds)
	// Exclude failed/isolated inbounds so they cannot poison healthy lines or user grants (R7).
	ins = slices.DeleteFunc(ins, func(in model.Inbound) bool {
		if in.Isolated {
			return true
		}
		if allowOnly != nil && in.KernelType == t && !allowOnly[in.ID] {
			return true
		}
		return in.RestrictedRelayID != 0 && len(inputs.users[in.ID]) == 0
	})
	// A relay identity belongs only to this kernel's rendering, never the shared snapshot.
	us := make(map[int64][]model.User)
	plan.grants = make(map[int64]map[int64]string)
	plan.inboundRevisions = make(map[int64]int64)
	plan.pendingRevisions = make(map[int64]int64)
	plan.certFingerprints = make(map[int64]string)
	for _, in := range ins {
		if in.KernelType == t {
			us[in.ID] = slices.Clip(inputs.users[in.ID])
			if in.Enabled {
				plan.inboundIDs = append(plan.inboundIDs, in.ID)
				rev := max(1, in.DesiredRevision)
				if in.PublishStatus == model.PublishStatusPending || in.PublishStatus == model.PublishStatusSyncing || in.PublishStatus == model.PublishStatusUnverified {
					plan.pendingRevisions[in.ID] = rev
				}
				plan.inboundRevisions[in.ID] = rev
				if len(us[in.ID]) > 0 {
					gm := make(map[int64]string, len(us[in.ID]))
					for _, u := range us[in.ID] {
						if u.ID > 0 {
							gm[u.ID] = credentialFingerprint(in, u)
						}
					}
					plan.grants[in.ID] = gm
				}
			}
		}
	}
	render := kernel.RenderContext{Node: n, Inbounds: ins, Users: us}
	if n.Routing != nil && (n.Routing.BlockCNInbound || n.Routing.RelayWhitelistOnly) {
		render.AllowedSourceCIDRs, e = s.allowedSourceCIDRs(n)
		if e != nil {
			return v, plan, e
		}
	}
	if len(ins) > 0 {
		incoming, err := s.store.DetoursUsingNodeExits(id, t)
		if err != nil {
			return v, plan, err
		}
		inboundByID := make(map[int64]model.Inbound, len(ins))
		for _, in := range ins {
			if in.Enabled && in.KernelType == t && in.RestrictedRelayID == 0 {
				inboundByID[in.ID] = in
			}
		}
		for _, relay := range incoming {
			var exitIDs []int64
			if relay.ExitType == "inbound" && relay.ExitInboundID != nil {
				if _, ok := inboundByID[*relay.ExitInboundID]; ok {
					exitIDs = append(exitIDs, *relay.ExitInboundID)
				}
			}
			for _, b := range relay.BackupExits {
				if b.ExitType == "inbound" && b.ExitInboundID != nil {
					if _, ok := inboundByID[*b.ExitInboundID]; ok && !slices.Contains(exitIDs, *b.ExitInboundID) {
						exitIDs = append(exitIDs, *b.ExitInboundID)
					}
				}
			}
			for _, exit := range exitIDs {
				if len(us[exit]) == 0 {
					// Adding a service identity must preserve the inbound's standalone
					// default credential when no personal accounts have been granted.
					in := inboundByID[exit]
					if in.Protocol != "shadowsocks" {
						var cfg spec.InboundConfig
						if err := json.Unmarshal([]byte(in.ConfigJSON), &cfg); err != nil {
							return v, plan, err
						}
						us[exit] = spec.Credentials(render, in, cfg)
					}
				}
				us[exit] = append(us[exit], s.relayUserForExit(relay, exit))
			}
		}
		render.Relays, e = s.relayOutbounds(id, t, us)
		if e != nil {
			return v, plan, e
		}
		render.PortForwards, e = s.relayPortForwards(id, t)
		if e != nil {
			return v, plan, e
		}
	}
	cfg, e := a.RenderServerConfig(render)
	if e != nil {
		return v, plan, e
	}
	var ids []int64
	for _, i := range ins {
		if !i.Enabled || i.KernelType != t {
			continue
		}
		if i.CertID != nil {
			ids = append(ids, *i.CertID)
		}
		tag := fmt.Sprintf("in-%d", i.ID)
		for _, u := range us[i.ID] {
			if u.ID > 0 {
				if v.StatsUserIDs == nil {
					v.StatsUserIDs = make(map[string]map[string]int64)
				}
				if v.StatsUserIDs[tag] == nil {
					v.StatsUserIDs[tag] = make(map[string]int64)
				}
				v.StatsUserIDs[tag][model.KernelStatsName(u.ID, u.Username)] = u.ID
			}
		}
	}
	cs, e := s.store.ListCertificatesByIDs(ids)
	if e != nil {
		return v, plan, e
	}
	certFPByID := make(map[int64]string, len(cs))
	for _, c := range cs {
		certFPByID[c.ID] = CertificateFingerprint(c)
	}
	for _, i := range ins {
		if i.Enabled && i.KernelType == t && i.CertID != nil {
			if fp := certFPByID[*i.CertID]; fp != "" {
				plan.certFingerprints[i.ID] = fp
			}
		}
	}
	h := sha256.New()
	h.Write(cfg)
	if len(v.StatsUserIDs) > 0 {
		if e = json.NewEncoder(h).Encode(v.StatsUserIDs); e != nil {
			return v, plan, e
		}
	}
	for _, c := range cs {
		f := p.CertificateFiles{ID: c.ID, CertPEM: c.CertPEM, KeyPEM: c.KeyPEM}
		v.Certificates = append(v.Certificates, f)
		if e = json.NewEncoder(h).Encode(f); e != nil {
			return v, plan, e
		}
	}
	v.ConfigHash = fmt.Sprintf("%x", h.Sum(nil))
	v.Config = cfg
	v.KernelType = t
	return v, plan, nil
}
func (s *Server) SyncNodeKernelConfig(ctx context.Context, id int64, t string) (string, error) {
	return s.syncPeerKernel(ctx, id, t, s.WS.currentPeer(id))
}

func (s *Server) syncPeerKernel(ctx context.Context, id int64, t string, session *peer) (string, error) {
	lock := &s.syncLocks[uint64(id)%32]
	lock.Lock()
	defer lock.Unlock()
	return s.syncKernelLocked(ctx, id, t, session, false, &nodeRenderInputs{})
}

// Callers hold the node's sync lock across all renders sharing inputs.
func (s *Server) syncKernelLocked(ctx context.Context, id int64, t string, session *peer, compare bool, inputs *nodeRenderInputs) (hash string, err error) {
	return s.syncKernelWithOptions(ctx, id, t, session, compare, inputs, true)
}

func (s *Server) syncKernelWithOptions(ctx context.Context, id int64, t string, session *peer, compare bool, inputs *nodeRenderInputs, allowIsolate bool) (hash string, err error) {
	epoch := s.restoreEpoch.Load()
	m := s.WS
	m.mu.Lock()
	if session == nil || m.peers[id] != session || session.stopping {
		m.mu.Unlock()
		return "", errors.New("node is offline or stopping")
	}
	if session.configs == nil {
		session.configs = make(map[string]kernelSyncState)
	}
	state := session.configs[t]
	if compare && time.Now().Before(state.retryAfter) {
		m.mu.Unlock()
		return "", nil
	}
	state.syncing = true
	state.result = model.SyncResult{AttemptedAt: time.Now().Unix(), Pending: true}
	failure := "render"
	session.configs[t] = state
	m.mu.Unlock()
	var desiredHash string
	var pushed bool
	defer func() {
		m.mu.Lock()
		state.syncing = false
		state.result.Pending = false
		retryDelay := configRetryInterval
		if desiredHash != "" && desiredHash != state.crashHash {
			// A genuinely new config hash resets crash backoff immediately.
			state.crashHash = ""
			state.crashBackoff = 0
		}
		if err != nil {
			if desiredHash != "" && (failure == "rejected" || failure == "ack") {
				if state.crashHash == desiredHash {
					state.crashBackoff = min(state.crashBackoff+1, 6)
				} else {
					state.crashHash = desiredHash
					state.crashBackoff = 1
				}
				retryDelay = min(configRetryInterval<<state.crashBackoff, maxCrashRetryDelay)
			}
			// An empty expected hash also marks render/send failures for retry,
			// even if the Agent omitted kernel telemetry on its heartbeat.
			state.hash = ""
			state.result.Error = failure
			if errors.Is(err, context.DeadlineExceeded) {
				state.result.Error = "timeout"
			}
			if errors.Is(err, errConfigMessageSize) {
				state.result.Error = "size"
			}
		} else {
			if compare && pushed && hash != "" && state.hash == hash {
				// Periodic reconcile re-pushed an unchanged hash (e.g. crashed process):
				// apply backoff so Hub does not defeat the agent's local crash budget.
				if state.crashHash == hash {
					state.crashBackoff = min(state.crashBackoff+1, 6)
				} else {
					state.crashHash = hash
					state.crashBackoff = 1
				}
				retryDelay = min(configRetryInterval<<state.crashBackoff, maxCrashRetryDelay)
			} else if !compare {
				state.crashHash = ""
				state.crashBackoff = 0
			}
			state.hash = hash
		}
		state.retryAfter = time.Now().Add(retryDelay)
		state.sizeError = ""
		if errors.Is(err, errConfigMessageSize) {
			state.sizeError = err.Error()
			// Edits and new sessions retry immediately. An unchanged oversized
			// configuration only needs the periodic discovery pass.
			state.retryAfter = time.Now().Add(5 * time.Minute)
		}
		if err != nil {
			state.result.RetryAt = state.retryAfter.Unix()
		}
		session.configs[t] = state
		m.mu.Unlock()
	}()
	v, plan, e := s.renderDesiredWithPlan(id, t, inputs)
	if e != nil {
		return "", e
	}
	desiredHash = v.ConfigHash
	// The rendered plan is immutable after this point. Keep its exact grants,
	// revisions and certificates together until the runtime confirms the hash.
	snapshot := model.RuntimeAuthSnapshot{
		NodeID: id, KernelType: t, ConfirmedHash: v.ConfigHash, SessionID: session.sessionID,
		InboundIDs: plan.inboundIDs, Grants: plan.grants,
		InboundRevisions: plan.inboundRevisions, CertFingerprints: plan.certFingerprints,
	}
	if compare {
		m.mu.Lock()
		runtime, reported := session.reported[t]
		m.mu.Unlock()
		if runtime.Running && runtime.ConfigHash == v.ConfigHash {
			state.crashHash = ""
			state.crashBackoff = 0
			s.gate.Lock()
			defer s.gate.Unlock()
			if s.restoreEpoch.Load() != epoch || m.currentPeer(id) != session {
				return "", errors.New("node session changed during kernel sync")
			}
			failure = "persist"
			return v.ConfigHash, s.confirmRuntime(session, snapshot)
		}
		if !reported && state.hash == v.ConfigHash {
			return v.ConfigHash, nil
		}
	}
	failure = "persist"
	fresh, e := s.store.MarkPlanInboundsSyncing(id, t, plan.inboundRevisions, v.ConfigHash)
	if e != nil {
		return "", e
	}
	if !fresh {
		return "", errors.New("inbound changed during config rendering")
	}
	m.mu.Lock()
	hbBefore := session.heartbeatCount
	m.mu.Unlock()
	failure = "delivery"
	pushed = true
	env, e := s.WS.sendToPeer(ctx, session, p.PushKernelConfig, v)
	if e != nil {
		return "", e
	}
	failure = "ack"
	var ack p.ConfigAckPayload
	if env.Type != p.ConfigAck || json.Unmarshal(env.Payload, &ack) != nil {
		return "", errors.New("invalid config ACK")
	}
	s.gate.Lock()
	if s.restoreEpoch.Load() != epoch || m.currentPeer(id) != session {
		s.gate.Unlock()
		return "", errors.New("node session changed during kernel sync")
	}
	ks, e := s.store.ListKernels(id)
	if e != nil {
		s.gate.Unlock()
		return "", e
	}
	k := model.NodeKernel{KernelType: t}
	for _, current := range ks {
		if current.KernelType == t {
			k = current
			break
		}
	}
	if !ack.OK {
		failure = "rejected"
		e = fmt.Errorf("apply failed: %s", ack.Error)
	} else if ack.ConfigHash != v.ConfigHash {
		e = errors.New("config hash mismatch")
	} else {
		k.ConfigHash = ack.ConfigHash
	}
	k.LastError = ""
	if e == nil {
		failure = "persist"
	}
	if e != nil {
		k.LastError = e.Error()
	}
	if err := s.store.UpsertKernel(id, k); err != nil {
		s.gate.Unlock()
		return "", errors.Join(e, err)
	}
	var isolatedIDs []int64
	var probeMultiple bool
	if e == nil {
		m.mu.Lock()
		rt := session.reported[t]
		alreadyConfirmed := session.heartbeatCount > hbBefore && rt.Running && rt.ConfigHash == v.ConfigHash
		delete(session.pendingRuntimes, t)
		m.mu.Unlock()
		if !alreadyConfirmed {
			fresh, e = s.store.MarkPlanInboundsVerifying(id, t, plan.inboundRevisions, v.ConfigHash)
			if e == nil && fresh {
				// Recheck under the same lock as registration, since a heartbeat
				// may have arrived while we were writing the deployment status.
				m.mu.Lock()
				rt = session.reported[t]
				alreadyConfirmed = session.heartbeatCount > hbBefore && rt.Running && rt.ConfigHash == v.ConfigHash
				if !alreadyConfirmed {
					if session.pendingRuntimes == nil {
						session.pendingRuntimes = make(map[string]*model.RuntimeAuthSnapshot)
					}
					session.pendingRuntimes[t] = &snapshot
				}
				m.mu.Unlock()
			} else if e == nil {
				s.resyncKernel(session, id, t)
			}
		}
		if alreadyConfirmed {
			e = s.confirmRuntime(session, snapshot)
		}
	} else if failure == "rejected" && allowIsolate {
		if len(plan.pendingRevisions) == 1 {
			// Only one pending inbound participated in this rejected plan: isolate
			// strictly that (inbound_id, desired_revision, expected_hash) record.
			isolatedIDs, _ = s.store.IsolatePlanInbounds(id, t, plan.pendingRevisions, v.ConfigHash, ack.Error)
		} else if len(plan.pendingRevisions) > 1 {
			// Multiple pending inbounds were bundled in the rejected push: probe
			// each candidate against the healthy baseline so valid inbounds survive.
			probeMultiple = true
		}
	}
	s.gate.Unlock()
	if probeMultiple {
		errCopy := ack.Error
		hashCopy := v.ConfigHash
		s.goBackground(func() {
			s.isolateRejectedPlanInbounds(id, t, session, plan, hashCopy, errCopy)
		})
	} else if len(isolatedIDs) > 0 {
		s.goBackground(func() {
			rctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			lock := &s.syncLocks[uint64(id)%32]
			lock.Lock()
			defer lock.Unlock()
			_, _ = s.syncKernelWithOptions(rctx, id, t, session, false, &nodeRenderInputs{}, false)
		})
	}
	if e != nil {
		return "", e
	}
	return ack.ConfigHash, nil
}

func (s *Server) isolateRejectedPlanInbounds(id int64, t string, session *peer, failedPlan renderedRuntimePlan, failedHash, fallbackErr string) {
	lock := &s.syncLocks[uint64(id)%32]
	lock.Lock()
	defer lock.Unlock()

	epoch := s.restoreEpoch.Load()
	if s.WS.currentPeer(id) != session {
		return
	}
	candidates := make([]int64, 0, len(failedPlan.pendingRevisions))
	for inID := range failedPlan.pendingRevisions {
		candidates = append(candidates, inID)
	}
	slices.Sort(candidates)
	if len(candidates) == 0 {
		return
	}
	baseline := make(map[int64]bool, len(failedPlan.inboundIDs))
	for _, inID := range failedPlan.inboundIDs {
		if _, isPending := failedPlan.pendingRevisions[inID]; !isPending {
			baseline[inID] = true
		}
	}

	accepted := make(map[int64]bool, len(candidates))
	isolatedAny := false
	for _, candID := range candidates {
		if s.restoreEpoch.Load() != epoch || s.WS.currentPeer(id) != session {
			return
		}
		allow := make(map[int64]bool, len(baseline)+len(accepted)+1)
		for bid := range baseline {
			allow[bid] = true
		}
		for aid := range accepted {
			allow[aid] = true
		}
		allow[candID] = true

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		v, _, rerr := s.renderDesiredWithPlanFiltered(id, t, &nodeRenderInputs{}, allow)
		if rerr != nil {
			cancel()
			rev := failedPlan.pendingRevisions[candID]
			if ids, _ := s.store.IsolatePlanInbounds(id, t, map[int64]int64{candID: rev}, failedHash, rerr.Error()); len(ids) > 0 {
				isolatedAny = true
			}
			continue
		}
		env, serr := s.WS.sendToPeer(ctx, session, p.PushKernelConfig, v)
		cancel()
		if serr != nil {
			return
		}
		var ack p.ConfigAckPayload
		if env.Type != p.ConfigAck || json.Unmarshal(env.Payload, &ack) != nil {
			return
		}
		if ack.OK && ack.ConfigHash == v.ConfigHash {
			accepted[candID] = true
			continue
		}
		errMsg := ack.Error
		if errMsg == "" {
			errMsg = fallbackErr
		}
		rev := failedPlan.pendingRevisions[candID]
		if ids, _ := s.store.IsolatePlanInbounds(id, t, map[int64]int64{candID: rev}, failedHash, errMsg); len(ids) > 0 {
			isolatedAny = true
		}
	}
	if isolatedAny || len(accepted) > 0 {
		rctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _ = s.syncKernelWithOptions(rctx, id, t, session, false, &nodeRenderInputs{}, false)
	}
}
func (s *Server) backgroundSync(id int64, t string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s.SyncNodeKernelConfig(ctx, id, t)
}
func (s *Server) kernelAction(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	epoch := s.restoreEpoch.Load()
	session := s.WS.currentPeer(id)
	t := chi.URLParam(r, "kernel")
	a, found := kernel.Default.Get(t)
	if !found {
		fail(w, 400, "unknown kernel")
		return
	}
	if _, e := s.store.GetNode(id); e != nil {
		result(w, nil, e)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	var cmd string
	var payload any
	switch r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:] {
	case "preview":
		v, e := s.desired(id, t)
		if e != nil {
			result(w, nil, e)
			return
		}
		redact := r.URL.Query().Get("redact") == "1" || strings.EqualFold(r.URL.Query().Get("redact"), "true")
		cfgText := string(v.Config)
		if redact {
			cfgText = redactKernelConfigJSON(v.Config)
		}
		syncedHash := ""
		if ks, kerr := s.store.ListKernels(id); kerr == nil {
			for _, k := range ks {
				if k.KernelType == t {
					syncedHash = k.ConfigHash
					break
				}
			}
		}
		if session != nil {
			s.WS.mu.Lock()
			if rt, ok := session.reported[t]; ok && rt.ConfigHash != "" {
				syncedHash = rt.ConfigHash
			}
			s.WS.mu.Unlock()
		}
		syncStatus := "not_synced"
		if syncedHash != "" {
			if syncedHash == v.ConfigHash {
				syncStatus = "synced"
			} else {
				syncStatus = "drifted"
			}
		}
		redactedStr := "0"
		if redact {
			redactedStr = "1"
		}
		reply(w, 200, map[string]string{
			"kernel_type": t,
			"config":      cfgText,
			"config_hash": v.ConfigHash,
			"synced_hash": syncedHash,
			"sync_status": syncStatus,
			"redacted":    redactedStr,
		})
		return
	case "sync":
		hash, e := s.syncPeerKernel(ctx, id, t, session)
		if e != nil {
			fail(w, 502, e.Error())
			return
		}
		reply(w, 200, map[string]string{"status": "ok", "config_hash": hash})
		return
	case "restart":
		if session != nil {
			s.WS.mu.Lock()
			if st, ok := session.configs[t]; ok {
				st.crashHash = ""
				st.crashBackoff = 0
				st.retryAfter = time.Time{}
				session.configs[t] = st
			}
			s.WS.mu.Unlock()
		}
		cmd = p.RestartKernel
		payload = p.RestartKernelPayload{KernelType: t}
	case "install":
		var v struct {
			Version string
			SHA256  string `json:"sha256"`
		}
		if !body(w, r, &v) {
			return
		}
		cfg, e := s.store.GetAll()
		if e != nil {
			result(w, nil, e)
			return
		}
		if v.SHA256 != "" && !model.ValidSHA256(v.SHA256) {
			fail(w, http.StatusBadRequest, "SHA256 must contain 64 hexadecimal digits")
			return
		}
		cmd = p.InstallKernel
		payload = p.InstallKernelPayload{KernelType: t, Version: v.Version, SHA256: v.SHA256, ReleaseRepo: a.Capabilities().ReleaseRepo, GitHubProxy: cfg.GitHubProxy}
	case "logs":
		n := 100
		if raw := r.URL.Query().Get("lines"); raw != "" {
			var e error
			n, e = strconv.Atoi(raw)
			if e != nil || n < 1 || n > 500 {
				fail(w, 400, "lines must be 1..500")
				return
			}
		}
		cmd = p.FetchLogs
		payload = p.FetchLogsPayload{KernelType: t, Lines: n}
	}
	env, e := s.WS.sendToPeer(ctx, session, cmd, payload)
	if e != nil {
		fail(w, 502, e.Error())
		return
	}
	if cmd == p.InstallKernel && env.Type == p.CommandAck {
		s.gate.Lock()
		defer s.gate.Unlock()
		if s.restoreEpoch.Load() != epoch || s.WS.currentPeer(id) != session {
			fail(w, http.StatusConflict, "node session changed during kernel install")
			return
		}
		var ack p.InstallAckPayload
		if json.Unmarshal(env.Payload, &ack) == nil {
			k := ack.Runtime
			e = s.store.UpsertKernel(id, model.NodeKernel{KernelType: t, Installed: k.Installed, Version: k.Version, Running: k.Running, ConfigHash: k.ConfigHash, Status: k.Status, LastError: ack.Error})
			if e != nil {
				result(w, nil, e)
				return
			}
			if ack.OK {
				s.goBackground(func() { s.syncNodeKinds(id, session, map[string]bool{t: true}, false) })
			}
		}
	}
	var ack p.LogsAckPayload
	want := p.CommandAck
	if cmd == p.FetchLogs {
		want = p.LogsAck
	}
	if env.Type != want || json.Unmarshal(env.Payload, &ack) != nil || !ack.OK {
		fail(w, 502, "agent command failed: "+ack.Error)
		return
	}
	if cmd == p.FetchLogs {
		reply(w, 200, map[string]any{"lines": ack.Lines, "truncated": ack.Truncated})
		return
	}
	reply(w, 200, ok)
}

func redactKernelConfigJSON(raw []byte) string {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return string(raw)
	}
	redacted := redactConfigValue("", parsed)
	out, err := json.MarshalIndent(redacted, "", "  ")
	if err != nil {
		return string(raw)
	}
	return string(out)
}

func isSensitiveConfigKey(k string) bool {
	switch strings.ToLower(k) {
	case "private_key", "privatekey", "password", "server_password", "uuid", "secret", "pass", "auth", "obfs_password", "key_pem", "certificate_key":
		return true
	}
	return false
}

func redactConfigValue(key string, v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = redactConfigValue(k, val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactConfigValue("", val)
		}
		return out
	case string:
		if x == "" {
			return x
		}
		if isSensitiveConfigKey(key) {
			return "***redacted***"
		}
		if strings.EqualFold(key, "id") {
			if _, err := uuid.Parse(x); err == nil {
				return "***redacted***"
			}
		}
		return x
	default:
		return v
	}
}
