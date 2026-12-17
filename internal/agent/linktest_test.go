package agent

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	p "github.com/orbishub/orbishub/internal/protocol"
)

func TestLinkBudgetAndPairing(t *testing.T) {
	for _, streams := range []int{1, 4} {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		ip := netip.MustParseAddr("127.0.0.1")
		key := make([]byte, 32)
		r := p.LinkRound{Bytes: 1 << 20, ID: "test", Address: ip.String(), Port: l.Addr().(*net.TCPAddr).Port, Streams: streams}
		go receiveRound(ctx, l, r, ip, key)
		result := sendRound(ctx, r, key)
		cancel()
		if result.Error != "" || result.Bytes != r.Bytes || !result.Limited {
			t.Fatal(result)
		}
	}
}

func TestLinkRejectsUnpairedFlow(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ip := netip.MustParseAddr("127.0.0.1")
	r := p.LinkRound{Bytes: 1 << 20, ID: "test", Address: ip.String(), Port: l.Addr().(*net.TCPAddr).Port, Streams: 1}
	go receiveRound(ctx, l, r, ip, []byte("first"))
	result := sendRound(ctx, r, []byte("second"))
	if result.Error == "" || result.Bytes != 0 {
		t.Fatal(result)
	}
}
