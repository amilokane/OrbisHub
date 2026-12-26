package agent

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
	p "github.com/orbishub/orbishub/internal/protocol"
)

// Keep a single bounded drain across reconnects. The session loop owns this
// state. Receipt-aware Hubs commit each batch ID once before acknowledging it.
type accessDelivery struct {
	pending  []p.AccessLogEntry
	id       string
	count    int
	sent     time.Time
	failures map[string]uint64
}

func (d *accessDelivery) failed() {
	if d.failures == nil {
		d.failures = map[string]uint64{}
	}
	for _, entry := range d.pending[:d.count] {
		d.failures[entry.KernelType]++
	}
	d.sent = time.Time{}
}

func (d *accessDelivery) report(stats map[string]p.AccessLogStats) {
	for kind, count := range d.failures {
		v := stats[kind]
		v.DeliveryErrors = count
		stats[kind] = v
	}
	for _, e := range d.pending {
		v := stats[e.KernelType]
		v.Queued++
		stats[e.KernelType] = v
	}
}

func (d *accessDelivery) advance() {
	d.pending = d.pending[d.count:]
	d.id = ""
	d.count = 0
	d.sent = time.Time{}
}

func (d *accessDelivery) accept(reply p.Envelope) bool {
	if d.id == "" || reply.RequestID != d.id {
		return false
	}
	var ack p.CommandAckPayload
	if json.Unmarshal(reply.Payload, &ack) != nil || !ack.OK {
		d.failed()
		return false
	}
	d.advance()
	return true
}

func (d *accessDelivery) send(s *MultiKernelSupervisor, receipts bool, send func(p.Envelope) error) error {
	if !d.sent.IsZero() {
		if time.Since(d.sent) < 30*time.Second {
			return nil
		}
		d.failed()
	}
	if len(d.pending) == 0 {
		d.pending = s.DrainAccessLogs(maxAccessBatchItems)
	}
	if len(d.pending) == 0 {
		return nil
	}
	if d.id == "" {
		d.id = uuid.NewString()
		d.count = len(d.pending)
	}
	for {
		env, err := p.NewEnvelope(p.AccessLogBatch, d.id, p.AccessLogBatchPayload{Entries: d.pending[:d.count]})
		if err != nil {
			return err
		}
		if len(env.Payload)+256 > p.MaxAgentMessageBytes && d.count > 1 {
			d.count /= 2
			continue
		}
		if !receipts {
			env.RequestID = ""
		}
		if err := send(env); err != nil {
			d.failed()
			return err
		}
		if receipts {
			d.sent = time.Now()
		} else {
			d.advance()
		}
		return nil
	}
}
