package model

import "time"

type HostCloneRequest struct {
	TargetNodeID          int64  `json:"target_node_id"`
	IncludeInbounds       bool   `json:"include_inbounds"`
	IncludeRouting        bool   `json:"include_routing"`
	IncludeLatencyTargets bool   `json:"include_latency_targets"`
	IncludeQuotaAndGroups bool   `json:"include_quota_and_groups"`
	ConflictMode          string `json:"conflict_mode"` // fail | skip
	IdempotencyKey        string `json:"idempotency_key,omitempty"`
}

type HostClonePreviewItem struct {
	Kind   string `json:"kind"` // inbound | routing | latency
	Name   string `json:"name"`
	Port   int    `json:"port,omitempty"`
	Action string `json:"action"` // create | overwrite | skip | conflict
	Reason string `json:"reason,omitempty"`
}

type HostClonePreview struct {
	SourceNodeID int64                  `json:"source_node_id"`
	TargetNodeID int64                  `json:"target_node_id"`
	Valid        bool                   `json:"valid"`
	Conflicts    []string               `json:"conflicts,omitempty"`
	Items        []HostClonePreviewItem `json:"items"`
}

type HostTemplate struct {
	ID                 int64                `json:"id"`
	Name               string               `json:"name"`
	Description        string               `json:"description"`
	SourceNodeID       int64                `json:"source_node_id,omitempty"`
	SchemaVersion      int                  `json:"schema_version,omitempty"`
	Revision           string               `json:"revision,omitempty"`
	ProfileJSON        string               `json:"profile_json,omitempty"`
	RoutingJSON        string               `json:"routing_json,omitempty"`
	InboundsJSON       string               `json:"inbounds_json,omitempty"`
	LatencyTargetsJSON string               `json:"latency_targets_json,omitempty"`
	Summary            *HostTemplateSummary `json:"summary,omitempty"`
	CreatedAt          time.Time            `json:"created_at"`
	UpdatedAt          time.Time            `json:"updated_at"`
}

type VisualProxyGroupRule struct {
	Name           string   `json:"name"`
	Type           string   `json:"type"` // select | url-test | fallback | load-balance
	Regions        []string `json:"regions,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Protocols      []string `json:"protocols,omitempty"`
	Sources        []string `json:"sources,omitempty"` // managed | external | relay
	IncludeAutoNew bool     `json:"include_auto_new"`
	ManualInclude  []string `json:"manual_include,omitempty"`
	ManualExclude  []string `json:"manual_exclude,omitempty"`
	ChildGroups    []string `json:"child_groups,omitempty"`
	URL            string   `json:"url,omitempty"`
	Interval       int      `json:"interval,omitempty"`
}

type SubVisualRules struct {
	OrderMode   string                 `json:"order_mode"` // default | name | region | self_hosted_first | manual
	ManualOrder []string               `json:"manual_order,omitempty"`
	Groups      []VisualProxyGroupRule `json:"groups,omitempty"`
}

type SubFormatCapabilityDiff struct {
	Format              string   `json:"format"`
	SupportedFeatures   []string `json:"supported_features"`
	UnsupportedFeatures []string `json:"unsupported_features,omitempty"`
}
