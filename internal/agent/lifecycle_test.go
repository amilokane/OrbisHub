package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestSameConfigCrashRecoveryAndDurableStop(t *testing.T) {
	t.Setenv("ORBISHUB_CHILD", "1")
	s := NewMultiKernelSupervisor(t.TempDir(), map[string]KernelDriver{"fake": fakeDriver{}})
	defer s.Close()
	s.Observe = 50 * time.Millisecond
	k := s.kernels["fake"]
	k.bin, _ = os.Executable()
	cfg := p.PushKernelConfigPayload{KernelType: "fake", ConfigHash: "known", Config: json.RawMessage(`"valid"`)}
	if err := s.ApplyConfig(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	before := k.proc
	if err := s.ApplyConfig(t.Context(), cfg); err != nil || k.proc != before {
		t.Fatal("identical configuration replaced process", err)
	}
	if err := before.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for {
		k.mu.Lock()
		restarted := k.proc != before
		k.mu.Unlock()
		if restarted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("kernel was not restarted")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The fake kernel has no stats service. Observe the poll normally served by pollStats.
	polls := make(chan chan struct{}, 1)
	k.collector.mu.Lock()
	k.collector.finalPoll = polls
	k.collector.mu.Unlock()
	sampled := make(chan struct{})
	go func() {
		select {
		case done := <-polls:
			close(sampled)
			close(done)
		case <-t.Context().Done():
		}
	}()
	cleared := false
	s.clearPortHops = func(context.Context) error { cleared = true; return nil }
	ack, err := s.Handle(t.Context(), p.Envelope{Type: p.StopNode, RequestID: "stop"})
	if err != nil || ack.Type != p.CommandAck || k.proc != nil || !cleared {
		t.Fatal("stop not confirmed", err, ack)
	}
	select {
	case <-sampled:
	default:
		t.Fatal("stop skipped final traffic sample")
	}
	k.collector.mu.Lock()
	k.collector.finalPoll = nil
	k.collector.mu.Unlock()
	if _, err := os.Stat(k.config()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("kernel would resume on Agent restart", err)
	}
	if err := s.ApplyConfig(t.Context(), cfg); err != nil || !s.Status()["fake"].Running {
		t.Fatal("re-enable failed", err)
	}
}
