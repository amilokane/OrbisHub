package protocol

const HostTuning = "host_tuning"
const HostTuningAck = "host_tuning_ack"

type PortHopRule struct {
	ListenPort int      `json:"listen_port"`
	PortRanges []string `json:"port_ranges"`
}

type TuningRequest struct {
	Action      string        `json:"action"`
	OperationID string        `json:"operation_id,omitempty"`
	PortHops    []PortHopRule `json:"port_hops,omitempty"`
}

type TuningSnapshot struct {
	Kernel       string   `json:"kernel"`
	Interface    string   `json:"interface"`
	Congestion   string   `json:"congestion"`
	DefaultQdisc string   `json:"default_qdisc"`
	ActiveQdisc  string   `json:"active_qdisc"`
	Available    []string `json:"available"`
	MemoryBytes  uint64   `json:"memory_bytes"`
}

type TuningChange struct {
	Key    string `json:"key"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type TuningOperation struct {
	ID         string         `json:"id"`
	Action     string         `json:"action"`
	State      string         `json:"state"`
	Message    string         `json:"message,omitempty"`
	Changes    []TuningChange `json:"changes,omitempty"`
	StartedAt  int64          `json:"started_at"`
	FinishedAt int64          `json:"finished_at,omitempty"`
}

type TuningStatus struct {
	Supported      bool             `json:"supported"`
	Writable       bool             `json:"writable"`
	HelperVersion  string           `json:"helper_version,omitempty"`
	Reason         string           `json:"reason,omitempty"`
	Snapshot       *TuningSnapshot  `json:"snapshot,omitempty"`
	Current        *TuningOperation `json:"current,omitempty"`
	CanRollback    bool             `json:"can_rollback"`
	PortHopBackend string           `json:"port_hop_backend,omitempty"`
	PortHops       []PortHopRule    `json:"port_hops,omitempty"`
}

type TuningReply struct {
	OK     bool         `json:"ok"`
	Error  string       `json:"error,omitempty"`
	Status TuningStatus `json:"status"`
}
