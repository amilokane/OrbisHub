package protocol

const HostTuning = "host_tuning"
const HostTuningAck = "host_tuning_ack"

type PortHopRule struct {
	ListenPort int      `json:"listen_port"`
	PortRanges []string `json:"port_ranges"`
}

type TuningOptions struct {
	Queue     string `json:"queue,omitempty"`
	Rate      int    `json:"rate_mbps,omitempty"`
	ArchiveID string `json:"archive_id,omitempty"`
	Mode      string `json:"mode"`
	Algorithm string `json:"algorithm,omitempty"`
}

func (o TuningOptions) Valid() bool {
	if o.Mode != "queue" && (o.Queue != "" || o.Rate != 0) || o.Mode != "restore" && o.ArchiveID != "" || o.Mode != "congestion" && o.Algorithm != "" {
		return false
	}
	switch o.Mode {
	case "queue":
		if o.Queue == "cake" || o.Queue == "htb" {
			return o.Rate >= 1 && o.Rate <= 100000
		}
		return (o.Queue == "fq" || o.Queue == "fq_codel" || o.Queue == "original") && o.Rate == 0
	case "restore":
		return len(o.ArchiveID) > 0 && len(o.ArchiveID) <= 64
	case "smart", "proxy", "bulk", "latency", "relay", "udp":
		return o.Algorithm == ""
	case "congestion":
		return o.Algorithm == "bbr" || o.Algorithm == "cubic" || o.Algorithm == "reno"
	}
	return false
}

type TuningFinding struct {
	Item   string `json:"item"`
	Result string `json:"result"`
}

type TuningPlan struct {
	Findings  []TuningFinding `json:"findings,omitempty"`
	ID        string          `json:"plan_id"`
	ExpiresAt int64           `json:"expires_at"`
	Mode      string          `json:"mode"`
	Changes   []TuningChange  `json:"changes"`
	Message   string          `json:"message,omitempty"`
}

type TuningArchive struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"created_at"`
}

type ArchiveEdit struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

type TuningRequest struct {
	Archive     *ArchiveEdit   `json:"archive,omitempty"`
	Options     *TuningOptions `json:"options,omitempty"`
	PlanID      string         `json:"plan_id,omitempty"`
	Release     string         `json:"release,omitempty"`
	Action      string         `json:"action"`
	OperationID string         `json:"operation_id,omitempty"`
	PortHops    []PortHopRule  `json:"port_hops,omitempty"`
}

type TuningSnapshot struct {
	UDPPorts     *int              `json:"udp_ports,omitempty"`
	Counters     map[string]uint64 `json:"counters,omitempty"`
	Delta        map[string]uint64 `json:"delta,omitempty"`
	Interval     int64             `json:"interval,omitempty"`
	Policy       string            `json:"queue_policy,omitempty"`
	Queues       []string          `json:"queue_choices,omitempty"`
	BBRVersion   string            `json:"bbr_version,omitempty"`
	BBRModule    bool              `json:"bbr_module,omitempty"`
	ActiveTCP    map[string]int    `json:"active_tcp"`
	SampleTime   int64             `json:"sample_time,omitempty"`
	Children     map[string]int    `json:"children,omitempty"`
	Parameters   map[string]string `json:"parameters,omitempty"`
	Kernel       string            `json:"kernel"`
	Interface    string            `json:"interface"`
	Congestion   string            `json:"congestion"`
	DefaultQdisc string            `json:"default_qdisc"`
	ActiveQdisc  string            `json:"active_qdisc"`
	Available    []string          `json:"available"`
	MemoryBytes  uint64            `json:"memory_bytes"`
}

type TuningChange struct {
	Key    string `json:"key"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type TuningOperation struct {
	Mode            string         `json:"mode,omitempty"`
	PlanID          string         `json:"plan_id,omitempty"`
	RecoveryPending bool           `json:"recovery_pending,omitempty"`
	ID              string         `json:"id"`
	Action          string         `json:"action"`
	State           string         `json:"state"`
	Message         string         `json:"message,omitempty"`
	Changes         []TuningChange `json:"changes,omitempty"`
	StartedAt       int64          `json:"started_at"`
	FinishedAt      int64          `json:"finished_at,omitempty"`
}

type TuningStatus struct {
	Archives       []TuningArchive  `json:"archives,omitempty"`
	Plans          bool             `json:"plans,omitempty"`
	ManagedCC      string           `json:"managed_cc,omitempty"`
	Diagnostic     string           `json:"diagnostic,omitempty"`
	Updating       bool             `json:"updating,omitempty"`
	LastUpgrade    string           `json:"last_upgrade,omitempty"`
	Docker         bool             `json:"docker,omitempty"`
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
	Plan   *TuningPlan  `json:"plan,omitempty"`
	OK     bool         `json:"ok"`
	Error  string       `json:"error,omitempty"`
	Status TuningStatus `json:"status"`
}
