package agent

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/orbishub/orbishub/internal/model"
	p "github.com/orbishub/orbishub/internal/protocol"
)

type linkService struct {
	mu     sync.Mutex
	id     string
	cancel context.CancelFunc
	done   chan struct{}
}

func (s *linkService) prepare(parent context.Context, r p.LinkRound) func() p.LinkResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	reject := func() p.LinkResult { return p.LinkResult{Error: "invalid or busy link test"} }
	if uuid.Validate(r.ID) != nil {
		return reject
	}
	if r.Role == "stop" {
		if r.ID == s.id && s.cancel != nil {
			done := s.done
			s.cancel()
			return func() p.LinkResult { <-done; return p.LinkResult{} }
		}
		return func() p.LinkResult { return p.LinkResult{} }
	}
	ip, err := netip.ParseAddr(r.Address)
	key, keyErr := hex.DecodeString(r.Key)
	ttl := time.Until(time.Unix(r.Expires, 0))
	if err != nil || model.IsBlockedPublicAddr(ip) || !ip.IsGlobalUnicast() || ip.Zone() != "" || keyErr != nil || len(key) != 32 || s.cancel != nil || ttl <= 0 || ttl > 30*time.Second || r.Streams != 1 && r.Streams != 4 || r.Bytes < 1<<20 || r.Bytes > p.MaxLinkBudget || r.Rate < 0 || r.Rate > 100000 {
		return reject
	}
	if r.Role != "listen" && !(r.Role == "send" && r.Port >= 1024 && r.Port <= 65535) {
		return reject
	}
	ctx, cancel := context.WithTimeout(parent, min(ttl, 14*time.Second))
	s.id, s.cancel = r.ID, cancel
	s.done = make(chan struct{})
	release := func() {
		cancel()
		s.mu.Lock()
		s.id = ""
		s.cancel = nil
		close(s.done)
		s.mu.Unlock()
	}
	return func() p.LinkResult {
		if r.Role == "listen" {
			network, bind := "tcp4", "0.0.0.0:0"
			if ip.Is6() {
				network, bind = "tcp6", "[::]:0"
			}
			l, err := (&net.ListenConfig{}).Listen(ctx, network, bind)
			if err != nil {
				release()
				return p.LinkResult{Error: err.Error()}
			}
			go func() { defer release(); receiveRound(ctx, l, r, ip, key) }()
			return p.LinkResult{Port: l.Addr().(*net.TCPAddr).Port}
		}
		defer release()
		return sendRound(ctx, r, key)
	}
}

func roundProof(key []byte, r p.LinkRound, role string, nonce []byte) []byte {
	mac := hmac.New(sha256.New, key)
	fmt.Fprintf(mac, "%s/%s/%d/%d/%d/%d/", role, r.ID, r.Streams, r.Rate, r.Bytes, r.Expires)
	mac.Write(nonce)
	return mac.Sum(nil)
}

func readProof(conn net.Conn, expected []byte) error {
	var buf [sha256.Size]byte
	if _, err := io.ReadFull(conn, buf[:]); err != nil {
		return err
	}
	if !hmac.Equal(buf[:], expected) {
		return errors.New("link peer authentication failed")
	}
	return nil
}

func receiveRound(ctx context.Context, l net.Listener, r p.LinkRound, ip netip.Addr, key []byte) {
	defer l.Close()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	for i := 0; i < r.Streams; {
		c, err := l.Accept()
		if err != nil {
			return
		}
		if c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap() != ip.Unmap() {
			c.Close()
			continue
		}
		i++
		wg.Add(1)
		go func(conn net.Conn) {
			defer wg.Done()
			defer conn.Close()
			stopConn := context.AfterFunc(ctx, func() { conn.Close() })
			defer stopConn()
			conn.SetDeadline(time.Now().Add(10 * time.Second))
			nonce := make([]byte, 32)
			rand.Read(nonce)
			if _, err := conn.Write(nonce); err != nil {
				return
			}
			if readProof(conn, roundProof(key, r, "sender", nonce)) != nil {
				return
			}
			if _, err := conn.Write(roundProof(key, r, "receiver", nonce)); err != nil {
				return
			}
			var first [1]byte
			if _, err := io.ReadFull(conn, first[:]); err != nil {
				return
			}
			start := time.Now()
			n, err := io.Copy(io.Discard, io.LimitReader(conn, r.Bytes/int64(r.Streams)-1))
			if err != nil {
				return
			}
			var receipt [16]byte
			binary.BigEndian.PutUint64(receipt[:8], uint64(n+1))
			binary.BigEndian.PutUint64(receipt[8:], uint64(time.Since(start)))
			conn.Write(append(receipt[:], roundProof(key, r, "receipt", append(nonce, receipt[:]...))...))
		}(c)
	}
	l.Close()
}

func sendRound(ctx context.Context, r p.LinkRound, key []byte) p.LinkResult {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ready := make(chan struct{}, r.Streams)
	start := make(chan struct{})
	results := make(chan p.LinkResult, r.Streams)
	for range r.Streams {
		go func() {
			res, err := sendFlow(ctx, r, key, ready, start)
			if err != nil {
				res.Error = err.Error()
				cancel()
			}
			results <- res
		}()
	}
	for range r.Streams {
		select {
		case <-ready:
		case <-ctx.Done():
		}
	}
	close(start)
	var total p.LinkResult
	for range r.Streams {
		res := <-results
		if res.Error != "" && total.Error == "" {
			total.Error = res.Error
		}
		total.Bytes += res.Bytes
		total.Seconds = max(total.Seconds, res.Seconds)
		total.Retrans += res.Retrans
		total.Segments += res.Segments
		total.IdleRTT += res.IdleRTT / float64(r.Streams)
		total.LoadedRTT += res.LoadedRTT / float64(r.Streams)
		total.Limited = total.Limited || res.Limited
	}
	return total
}

func sendFlow(ctx context.Context, r p.LinkRound, key []byte, ready chan<- struct{}, start <-chan struct{}) (res p.LinkResult, err error) {
	d := net.Dialer{Timeout: 4 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(r.Address, fmt.Sprint(r.Port)))
	if err != nil {
		return res, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	tcp := conn.(*net.TCPConn)
	tcp.SetDeadline(time.Now().Add(9 * time.Second))
	nonce := make([]byte, 32)
	if _, err = io.ReadFull(conn, nonce); err != nil {
		return res, err
	}
	if _, err = conn.Write(roundProof(key, r, "sender", nonce)); err != nil {
		return res, err
	}
	if err = readProof(conn, roundProof(key, r, "receiver", nonce)); err != nil {
		return res, err
	}
	idle := flowStats(tcp)
	res.IdleRTT = idle.rtt
	buf := make([]byte, 32<<10)
	rand.Read(buf)
	ready <- struct{}{}
	select {
	case <-ctx.Done():
		return res, ctx.Err()
	case <-start:
	}
	began := time.Now()
	end := began.Add(p.LinkSeconds * time.Second)
	limit := r.Bytes / int64(r.Streams)
	var samples int
	sampleAt := began.Add(200 * time.Millisecond)
	tcp.SetWriteDeadline(end)
	for time.Now().Before(end) && res.Bytes < limit {
		if r.Rate > 0 {
			// At one megabit per second each byte takes 8000 nanoseconds.
			// All streams share the requested aggregate rate.
			due := began.Add(time.Duration(res.Bytes * int64(r.Streams) * 8000 / int64(r.Rate)))
			if due.After(end) {
				break
			}
			if wait := time.Until(due); wait > 0 {
				select {
				case <-ctx.Done():
					return res, ctx.Err()
				case <-time.After(wait):
				}
			}
		}
		n, writeErr := tcp.Write(buf[:min(int64(len(buf)), limit-res.Bytes)])
		res.Bytes += int64(n)
		if time.Now().After(sampleAt) {
			res.LoadedRTT += flowStats(tcp).rtt
			samples++
			sampleAt = time.Now().Add(200 * time.Millisecond)
		}
		if writeErr != nil {
			if t, ok := writeErr.(net.Error); ok && t.Timeout() {
				break
			}
			return res, writeErr
		}
	}
	res.Limited = res.Bytes == limit
	if err = tcp.CloseWrite(); err != nil {
		return res, err
	}
	var receipt [16]byte
	if _, err = io.ReadFull(conn, receipt[:]); err != nil {
		return res, err
	}
	if err = readProof(conn, roundProof(key, r, "receipt", append(nonce, receipt[:]...))); err != nil {
		return res, err
	}
	if binary.BigEndian.Uint64(receipt[:8]) != uint64(res.Bytes) {
		return res, errors.New("link byte count mismatch")
	}
	res.Seconds = time.Duration(binary.BigEndian.Uint64(receipt[8:])).Seconds()
	loaded := flowStats(tcp)
	res.LoadedRTT /= float64(max(samples, 1))
	res.Segments = loaded.segments - idle.segments
	res.Retrans = loaded.retrans - idle.retrans
	return res, nil
}

type flowCounters struct {
	rtt               float64
	segments, retrans int64
}
