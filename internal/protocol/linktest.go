package protocol

const LinkTest = "link_test"
const LinkTestAck = "link_test_ack"
const LinkSeconds = 2
const MaxLinkBudget = 8192 << 20

// A fresh nonce and key authorize one short round, for a single peer only.
type LinkRound struct {
	ID      string `json:"id"`
	Role    string `json:"role"`
	Key     string `json:"key,omitempty"`
	Address string `json:"address,omitempty"`
	Port    int    `json:"port,omitempty"`
	Streams int    `json:"streams,omitempty"`
	Rate    int    `json:"rate,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`
	Expires int64  `json:"expires,omitempty"`
}

type LinkResult struct {
	Error     string  `json:"error,omitempty"`
	Port      int     `json:"port,omitempty"`
	Bytes     int64   `json:"bytes"`
	Seconds   float64 `json:"seconds"`
	IdleRTT   float64 `json:"idle_ms"`
	LoadedRTT float64 `json:"loaded_ms"`
	Retrans   int64   `json:"retrans"`
	Segments  int64   `json:"segments"`
	Limited   bool    `json:"limited,omitempty"`
}
