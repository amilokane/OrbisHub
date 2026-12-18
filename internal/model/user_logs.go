package model

// UserActivityLog represents an entry in a user's unified activity timeline:
// admin mutations ("admin"), subscription activity ("sub"), or system events ("system").
type UserActivityLog struct {
	UID           string `json:"uid"`
	ID            int64  `json:"id"`
	UserID        int64  `json:"user_id"`
	Username      string `json:"username"`
	Category      string `json:"category"` // "admin" | "sub" | "system"
	Action        string `json:"action"`
	Actor         string `json:"actor"`
	ClientIP      string `json:"client_ip"`
	Detail        string `json:"detail"`
	UserAgent     string `json:"user_agent,omitempty"`
	Format        string `json:"format,omitempty"`
	EndpointCount int    `json:"endpoint_count,omitempty"`
	CreatedAt     int64  `json:"created_at"`
}

// UserAccessLog records a proxy connection observed by an Agent for a specific user.
type UserAccessLog struct {
	ID          int64  `json:"id"`
	UserID      int64  `json:"user_id"`
	Username    string `json:"username"`
	NodeID      int64  `json:"node_id"`
	NodeName    string `json:"node_name"`
	InboundID   int64  `json:"inbound_id"`
	InboundName string `json:"inbound_name"`
	KernelType  string `json:"kernel_type"`
	Protocol    string `json:"protocol"`
	Network     string `json:"network"`
	SourceIP    string `json:"source_ip"`
	TargetHost  string `json:"target_host"`
	TargetPort  int    `json:"target_port"`
	Outbound    string `json:"outbound"`
	HitCount    int    `json:"hit_count"`
	OccurredAt  int64  `json:"occurred_at"`
}
