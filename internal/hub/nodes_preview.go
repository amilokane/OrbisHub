package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/orbishub/orbishub/internal/kernel"
	"github.com/orbishub/orbishub/internal/model"
)

type nodeCreatePreviewRequest struct {
	nodePatch
	SourceType    string   `json:"source_type"` // "" | "template" | "node"
	SourceID      int64    `json:"source_id"`
	SelectedItems []string `json:"selected_items"`
	ConflictMode  string   `json:"conflict_mode"`
}

func computeHostTemplateRevision(ht model.HostTemplate) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "tpl:%d:%d:%s:%s:%s:%s:%s",
		ht.ID, ht.SchemaVersion, ht.Name, ht.ProfileJSON, ht.RoutingJSON, ht.InboundsJSON, ht.LatencyTargetsJSON)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func (s *Server) computeSourceNodeRevision(nodeID int64) (string, error) {
	src, err := s.store.GetNode(nodeID)
	if err != nil {
		return "", err
	}
	ins, err := s.store.ListInboundsByNode(nodeID)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	prof := sanitizeNodeToTemplateProfile(src)
	pb, _ := json.Marshal(prof)
	rb, _ := json.Marshal(src.Routing)
	lb, _ := json.Marshal(src.LatencyTargets)
	_, _ = h.Write(pb)
	_, _ = h.Write(rb)
	_, _ = h.Write(lb)
	for _, inb := range ins {
		_, _ = fmt.Fprintf(h, "|%d:%s:%s:%d:%s:%s:%t:%v",
			inb.ID, inb.KernelType, inb.Protocol, inb.Port, inb.Listen, inb.ShareHost, inb.Enabled, inb.UpdatedAt.Unix())
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

func (s *Server) verifyNodeSourceRevision(spec *model.NodeInitializationSpec) error {
	if spec == nil || spec.SourceRevision == "" {
		return nil
	}
	switch spec.Mode {
	case "template":
		if spec.TemplateID <= 0 {
			return nil
		}
		ht, err := s.store.GetHostTemplate(spec.TemplateID)
		if err != nil {
			return errors.New("selected template no longer exists")
		}
		cur := ht.Revision
		if cur == "" {
			cur = computeHostTemplateRevision(ht)
		}
		if cur != spec.SourceRevision {
			return errors.New("template changed since preview; please refresh preview")
		}
	case "clone":
		if spec.SourceNodeID <= 0 {
			return nil
		}
		cur, err := s.computeSourceNodeRevision(spec.SourceNodeID)
		if err != nil {
			return errors.New("source host no longer exists")
		}
		if cur != spec.SourceRevision {
			return errors.New("source host changed since preview; please refresh preview")
		}
	}
	return nil
}

func sanitizeNodeToTemplateProfile(src model.Node) model.HostTemplateProfile {
	return model.HostTemplateProfile{
		NodeRole:          src.NodeRole,
		AccessMode:        src.AccessMode,
		MonitorOnly:       src.MonitorOnly,
		Tags:              model.NormalizeTags(src.Tags),
		TrafficLimit:      src.TrafficLimit,
		TrafficMultiplier: model.EffectiveTrafficMultiplier(src.TrafficMultiplier),
		ResetDay:          src.ResetDay,
		Provider:          src.Provider,
		Country:           src.Country,
		City:              src.City,
		Datacenter:        src.Datacenter,
		Plan:              src.Plan,
		UploadMbps:        src.UploadMbps,
		DownloadMbps:      src.DownloadMbps,
	}
}

func summarizeHostTemplate(ht model.HostTemplate) model.HostTemplateSummary {
	sum := model.HostTemplateSummary{
		RequiredKernels:  []string{},
		HasRouting:       strings.TrimSpace(ht.RoutingJSON) != "" && strings.TrimSpace(ht.RoutingJSON) != "null",
		HasLatencyTarget: strings.TrimSpace(ht.LatencyTargetsJSON) != "" && strings.TrimSpace(ht.LatencyTargetsJSON) != "null",
		HasProfile:       strings.TrimSpace(ht.ProfileJSON) != "" && strings.TrimSpace(ht.ProfileJSON) != "{}" && strings.TrimSpace(ht.ProfileJSON) != "null",
		Protocols:        []string{},
	}
	var ins []model.Inbound
	if err := json.Unmarshal([]byte(ht.InboundsJSON), &ins); err == nil {
		kSet := map[string]bool{}
		pSet := map[string]bool{}
		for _, inb := range ins {
			sum.InboundCount++
			if inb.KernelType != "" && !kSet[inb.KernelType] {
				kSet[inb.KernelType] = true
				sum.RequiredKernels = append(sum.RequiredKernels, inb.KernelType)
			}
			if inb.Protocol != "" && !pSet[inb.Protocol] {
				pSet[inb.Protocol] = true
				sum.Protocols = append(sum.Protocols, inb.Protocol)
			}
			if inb.CertID != nil || inboundNeedsTLS(inb) {
				sum.RequiresCert = true
			}
		}
		sort.Strings(sum.RequiredKernels)
		sort.Strings(sum.Protocols)
	}
	return sum
}

func inboundNeedsTLS(inb model.Inbound) bool {
	if inb.Protocol == "hysteria2" || inb.Protocol == "tuic" || inb.Protocol == "anytls" {
		return true
	}
	var cfg struct {
		Security string `json:"security"`
	}
	_ = json.Unmarshal([]byte(inb.ConfigJSON), &cfg)
	return strings.EqualFold(cfg.Security, "tls")
}

func (s *Server) previewCreateNode(w http.ResponseWriter, r *http.Request) {
	var req nodeCreatePreviewRequest
	if !body(w, r, &req) {
		return
	}
	resp := model.NodePreviewResponse{
		Valid:           true,
		NormalizedTags:  []string{},
		Duplicates:      []model.DuplicateNodeRef{},
		RequiredKernels: []string{},
		MatchedPolicies: []string{},
		RelayImpact:     []string{},
		MissingItems:    []string{},
		Conflicts:       []string{},
		Warnings:        []string{},
		Errors:          []model.InboundPreviewIssue{},
		Items:           []model.NodePreviewItem{},
	}

	name := ""
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
	}
	rawHost := ""
	if req.Host != nil {
		rawHost = strings.TrimSpace(*req.Host)
	}
	if rawHost != "" {
		norm, err := model.NormalizeConnectHost(rawHost)
		if err != nil {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
				Field:   "host",
				Code:    "invalid_host",
				Message: err.Error(),
			})
			if cand := model.ExtractHostCandidate(rawHost); cand != "" {
				resp.ExtractedHost = cand
			}
		} else {
			resp.NormalizedHost = norm
		}
	}

	if req.Tags != nil {
		resp.NormalizedTags = model.NormalizeTags(*req.Tags)
	}
	if req.Multiplier != nil {
		v := *req.Multiplier
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
				Field:   "traffic_multiplier",
				Code:    "invalid_multiplier",
				Message: "traffic multiplier must be a finite positive number",
			})
		}
	}
	if req.UploadMbps != nil && (math.IsNaN(*req.UploadMbps) || math.IsInf(*req.UploadMbps, 0) || *req.UploadMbps < 0) {
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "upload_mbps", Code: "invalid_bandwidth", Message: "invalid upload bandwidth"})
	}
	if req.DownloadMbps != nil && (math.IsNaN(*req.DownloadMbps) || math.IsInf(*req.DownloadMbps, 0) || *req.DownloadMbps < 0) {
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "download_mbps", Code: "invalid_bandwidth", Message: "invalid download bandwidth"})
	}

	role := "direct"
	if req.NodeRole != nil && *req.NodeRole != "" {
		role = *req.NodeRole
	}
	accessMode := "direct"
	if req.AccessMode != nil && *req.AccessMode != "" {
		accessMode = *req.AccessMode
	}
	monitorOnly := req.MonitorOnly != nil && *req.MonitorOnly

	// Duplicate name/host detection.
	if existingNodes, err := s.store.ListNodes(); err == nil {
		for _, ex := range existingNodes {
			nameMatch := name != "" && strings.EqualFold(strings.TrimSpace(ex.Name), name)
			exHostNorm, _ := model.NormalizeConnectHost(ex.Host)
			hostMatch := resp.NormalizedHost != "" && exHostNorm != "" && strings.EqualFold(exHostNorm, resp.NormalizedHost)
			if nameMatch && hostMatch {
				resp.Duplicates = append(resp.Duplicates, model.DuplicateNodeRef{ID: ex.ID, Name: ex.Name, Host: ex.Host, MatchBy: "both"})
			} else if nameMatch {
				resp.Duplicates = append(resp.Duplicates, model.DuplicateNodeRef{ID: ex.ID, Name: ex.Name, Host: ex.Host, MatchBy: "name"})
			} else if hostMatch {
				resp.Duplicates = append(resp.Duplicates, model.DuplicateNodeRef{ID: ex.ID, Name: ex.Name, Host: ex.Host, MatchBy: "host"})
			}
		}
	}

	// Matched tag authorization policies (policy groups + users).
	if len(resp.NormalizedTags) > 0 {
		tagSet := make(map[string]bool, len(resp.NormalizedTags))
		for _, t := range resp.NormalizedTags {
			tagSet[t] = true
		}
		if groups, err := s.store.ListPolicyGroups(); err == nil {
			for _, g := range groups {
				if g.Policy.Mode == "filtered" {
					for _, pt := range g.Policy.Tags {
						if tagSet[pt] {
							resp.MatchedPolicies = append(resp.MatchedPolicies, "group:"+g.Name)
							break
						}
					}
				}
			}
		}
		if users, err := s.store.ListUsers(); err == nil {
			for _, u := range users {
				if u.Enabled && u.Policy.Mode == "filtered" {
					for _, pt := range u.Policy.Tags {
						if tagSet[pt] {
							resp.MatchedPolicies = append(resp.MatchedPolicies, "user:"+u.Username)
							break
						}
					}
				}
			}
		}
	}

	// Role / access mode / relay impact hints.
	if monitorOnly {
		resp.Warnings = append(resp.Warnings, "monitor_only_skips_business_init")
	} else {
		if accessMode == "managed_relay_only" {
			resp.Warnings = append(resp.Warnings, "managed_relay_only_requires_relay_binding")
		}
		if role == "relay" {
			if ip := publicRelayIP(resp.NormalizedHost); ip.IsValid() {
				if filtered, err := s.store.SourceFilteredInbounds(); err == nil {
					resp.RelayImpact = append(resp.RelayImpact, fmt.Sprintf("public_relay_ip:%s:filtered_inbounds=%d", ip.String(), len(filtered)))
				}
			} else {
				resp.Warnings = append(resp.Warnings, "relay_needs_public_ip_for_source_whitelist")
			}
		}
	}

	// Source preview (Batch E): template or existing host.
	sourceType := strings.TrimSpace(req.SourceType)
	sourceID := req.SourceID
	if sourceType == "" && req.Initialization != nil {
		if req.Initialization.Mode == "template" && req.Initialization.TemplateID > 0 {
			sourceType = "template"
			sourceID = req.Initialization.TemplateID
		} else if req.Initialization.Mode == "clone" && req.Initialization.SourceNodeID > 0 {
			sourceType = "node"
			sourceID = req.Initialization.SourceNodeID
		}
	}
	if sourceType != "" && sourceID > 0 {
		s.populateNodeSourcePreview(&resp, sourceType, sourceID, req.SelectedItems, resp.NormalizedHost)
	}

	// Derive required kernels from initialization spec when explicitly chosen.
	if req.Initialization != nil && !monitorOnly {
		kSet := map[string]bool{}
		for _, k := range resp.RequiredKernels {
			kSet[k] = true
		}
		for _, k := range req.Initialization.Kernels {
			if k != "" && !kSet[k] {
				kSet[k] = true
				resp.RequiredKernels = append(resp.RequiredKernels, k)
			}
		}
		if req.Initialization.Mode == "blueprint" && req.Initialization.BlueprintID != "" {
			if bp, ok := findBlueprint(req.Initialization.BlueprintID); ok {
				for _, item := range bp.Items {
					if !kSet[item.KernelType] {
						kSet[item.KernelType] = true
						resp.RequiredKernels = append(resp.RequiredKernels, item.KernelType)
					}
					resp.Items = append(resp.Items, model.NodePreviewItem{
						Kind:       "blueprint",
						Name:       item.NameSuffix,
						KernelType: item.KernelType,
						Protocol:   item.Protocol,
						Port:       item.PreferredPort,
						Action:     "create",
					})
				}
			} else {
				resp.Valid = false
				resp.Errors = append(resp.Errors, model.InboundPreviewIssue{
					Field:   "initialization.blueprint_id",
					Code:    "unknown_blueprint",
					Message: "unknown blueprint",
				})
			}
		}
		sort.Strings(resp.RequiredKernels)
	}

	reply(w, 200, resp)
}

func (s *Server) populateNodeSourcePreview(resp *model.NodePreviewResponse, sourceType string, sourceID int64, selected []string, targetHost string) {
	selectedAll := len(selected) == 0
	want := func(key string) bool {
		return selectedAll || slices.Contains(selected, key)
	}
	var srcInbounds []model.Inbound
	var hasRouting, hasLatency bool
	var profile *model.HostTemplateProfile

	switch sourceType {
	case "template":
		ht, err := s.store.GetHostTemplate(sourceID)
		if err != nil {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "source_id", Code: "source_not_found", Message: "template not found"})
			return
		}
		rev := ht.Revision
		if rev == "" {
			rev = computeHostTemplateRevision(ht)
		}
		resp.SourceRevision = rev
		if strings.TrimSpace(ht.ProfileJSON) != "" && strings.TrimSpace(ht.ProfileJSON) != "{}" && strings.TrimSpace(ht.ProfileJSON) != "null" {
			var p model.HostTemplateProfile
			if json.Unmarshal([]byte(ht.ProfileJSON), &p) == nil {
				profile = &p
			}
		}
		if strings.TrimSpace(ht.InboundsJSON) != "" {
			if err := json.Unmarshal([]byte(ht.InboundsJSON), &srcInbounds); err != nil {
				resp.Valid = false
				resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "source_id", Code: "corrupt_snapshot", Message: "failed to parse template inbounds snapshot"})
				return
			}
		}
		hasRouting = strings.TrimSpace(ht.RoutingJSON) != "" && strings.TrimSpace(ht.RoutingJSON) != "null"
		hasLatency = strings.TrimSpace(ht.LatencyTargetsJSON) != "" && strings.TrimSpace(ht.LatencyTargetsJSON) != "null"
	case "node":
		src, err := s.store.GetNode(sourceID)
		if err != nil {
			resp.Valid = false
			resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "source_id", Code: "source_not_found", Message: "source host not found"})
			return
		}
		rev, _ := s.computeSourceNodeRevision(sourceID)
		resp.SourceRevision = rev
		p := sanitizeNodeToTemplateProfile(src)
		profile = &p
		srcInbounds, _ = s.store.ListInboundsByNode(sourceID)
		hasRouting = src.Routing != nil
		hasLatency = src.LatencyTargets != nil
	default:
		resp.Valid = false
		resp.Errors = append(resp.Errors, model.InboundPreviewIssue{Field: "source_type", Code: "invalid_source_type", Message: "invalid source_type"})
		return
	}

	resp.SuggestedProfile = profile
	if profile != nil && (want("role") || want("access_mode") || want("tags") || want("quota") || want("profile")) {
		resp.Items = append(resp.Items, model.NodePreviewItem{Kind: "profile", Name: "Host Profile & Access", Action: "apply"})
	} else if profile == nil && sourceType == "template" {
		resp.MissingItems = append(resp.MissingItems, "profile_not_included_in_legacy_template")
	}

	if want("inbounds") {
		certs, _ := s.store.ListCertificates()
		now := time.Now()
		kSet := map[string]bool{}
		// Check protocol/port coexistence (TCP vs UDP) among planned inbounds.
		type bindKey struct {
			proto string
			port  int
		}
		usedBinds := map[bindKey]string{}
		for _, inb := range srcInbounds {
			adapter, ok := kernel.Default.Get(inb.KernelType)
			if !ok {
				resp.Items = append(resp.Items, model.NodePreviewItem{
					Kind: "inbound", Name: inb.Name, KernelType: inb.KernelType, Protocol: inb.Protocol, Port: inb.Port,
					Action: "skip", Reason: "unsupported kernel type",
				})
				continue
			}
			if !kSet[inb.KernelType] {
				kSet[inb.KernelType] = true
				resp.RequiredKernels = append(resp.RequiredKernels, inb.KernelType)
			}
			action := "regenerate"
			reasons := []string{"instance credentials will be regenerated"}
			if inb.ShareHost != "" {
				reasons = append(reasons, "share_host will be cleared to inherit target host")
			}
			if inboundNeedsTLS(inb) {
				matched := false
				if targetHost != "" {
					for _, c := range certs {
						if err := ValidateCertificateMaterial(c, targetHost, now); err == nil {
							matched = true
							break
						}
					}
				}
				if !matched {
					action = "select"
					reasons = append(reasons, "requires valid TLS certificate matching target host")
					resp.MissingItems = append(resp.MissingItems, fmt.Sprintf("cert:%s", inb.Name))
				}
			}
			// Check TCP vs UDP conflict within source set.
			nets := adapter.PortNetworks(inb)
			for _, netProto := range nets {
				bk := bindKey{proto: netProto, port: inb.Port}
				if owner, dup := usedBinds[bk]; dup {
					action = "conflict"
					msg := fmt.Sprintf("port %d/%s duplicated with %s", inb.Port, strings.ToUpper(netProto), owner)
					resp.Conflicts = append(resp.Conflicts, msg)
					reasons = append(reasons, msg)
				} else {
					usedBinds[bk] = inb.Name
				}
			}
			resp.Items = append(resp.Items, model.NodePreviewItem{
				Kind:       "inbound",
				Name:       inb.Name,
				KernelType: inb.KernelType,
				Protocol:   inb.Protocol,
				Port:       inb.Port,
				Action:     action,
				Reason:     strings.Join(reasons, "; "),
			})
		}
		sort.Strings(resp.RequiredKernels)
	}
	if want("routing") && hasRouting {
		resp.Items = append(resp.Items, model.NodePreviewItem{Kind: "routing", Name: "Node Routing", Action: "apply"})
	}
	if want("latency_targets") && hasLatency {
		resp.Items = append(resp.Items, model.NodePreviewItem{Kind: "latency", Name: "Latency Targets", Action: "apply"})
	}
}
