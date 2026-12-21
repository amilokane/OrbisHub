package protocol

const (
	PortHopping    = "port_hopping"
	PortHoppingAck = "port_hopping_ack"
	// Remove the wire aliases once pre-1.6.9 Agents are no longer supported.
	LegacyHostRequest = "host_tuning"
	LegacyHostAck     = "host_tuning_ack"
)

type PortHopRule struct {
	ListenPort int      `json:"listen_port"`
	PortRanges []string `json:"port_ranges"`
}

// The Hub can read or replace the node's entire rule set. Upgrade requests
// use the separate UpgradeAgent message and never pass through this channel.
type PortHopRequest struct {
	Action   string        `json:"action"`
	PortHops []PortHopRule `json:"port_hops,omitempty"`
}

type PortHopStatus struct {
	Unmanaged      bool          `json:"unmanaged,omitempty"`
	Updating       bool          `json:"updating,omitempty"`
	Writable       bool          `json:"writable"`
	HelperVersion  string        `json:"helper_version,omitempty"`
	PortHopBackend string        `json:"port_hop_backend,omitempty"`
	PortHops       []PortHopRule `json:"port_hops,omitempty"`
}

type PortHopReply struct {
	OK     bool          `json:"ok"`
	Error  string        `json:"error,omitempty"`
	Status PortHopStatus `json:"status"`
}
