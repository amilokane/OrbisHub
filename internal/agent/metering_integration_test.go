package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/orbishub/orbishub/internal/config"
	p "github.com/orbishub/orbishub/internal/protocol"
	"golang.org/x/net/proxy"
)

func TestFinalPollBeforeOutboxFlush(t *testing.T) {
	box, err := openOutbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var collector TrafficCollector
	initial, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		first := true
		collector.pollStats(ctx, func(context.Context) (map[key]count, error) {
			if first {
				first = false
				close(initial)
				return nil, nil
			}
			return map[key]count{{tag: "in-3", userID: 12}: {Upload: 101, Download: 203}}, nil
		})
	}()
	select {
	case <-initial:
	case <-time.After(2 * time.Second):
		t.Fatal("initial poll timed out")
	}
	collector.sampleBeforeStop()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("collector did not exit")
	}
	if err = box.store(&collector); err != nil {
		t.Fatal(err)
	}
	next, err := box.next()
	if err != nil || next == nil {
		t.Fatal("final poll was lost", err)
	}
	var batch p.TrafficBatchPayload
	if err = json.Unmarshal(next.Payload, &batch); err != nil || len(batch.Entries) != 1 {
		t.Fatal("unexpected batch", err)
	}
	if got := batch.Entries[0]; got.UserID != 12 || got.Upload != 101 || got.Download != 203 {
		t.Fatal(got)
	}
}

func TestClientShutdownPersistsUnsentTraffic(t *testing.T) {
	dir := t.TempDir()
	supervisor := &MultiKernelSupervisor{kernels: map[string]*managed{"singbox": {}, "xray": {}}}
	client := Client{Config: config.AgentConfig{HubURL: "http://localhost", DataDir: dir, HeartbeatInterval: time.Second}, Supervisor: supervisor}
	for _, kernel := range supervisor.kernels {
		kernel.collector.addAt(time.Now().UnixNano(), key{tag: "in-7", userID: 9}, 11, 12)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := client.Run(ctx); err != nil {
		t.Fatal(err)
	}
	box, err := openOutbox(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	for range 2 {
		next, err := box.next()
		if err != nil || next == nil {
			t.Fatal("missing durable shutdown batch", err)
		}
		if err = box.acknowledge(next.RequestID); err != nil {
			t.Fatal(err)
		}
	}
	if next, err := box.next(); err != nil || next != nil {
		t.Fatal("duplicate shutdown batch", err)
	}
}

func TestTrafficOutboxReplaysAfterRestart(t *testing.T) {
	dir := t.TempDir()
	box, err := openOutbox(dir)
	if err != nil {
		t.Fatal(err)
	}
	var c TrafficCollector
	id := key{tag: "in-4", userID: 17}
	before := time.Date(2026, 1, 31, 23, 59, 59, 0, time.UTC)
	after := before.Add(2 * time.Second)
	c.addAt(before.UnixNano(), id, 12, 33)
	c.addAt(after.UnixNano(), id, 5, 7)
	if err = box.store(&c); err != nil {
		t.Fatal(err)
	}
	first, err := box.next()
	if err != nil {
		t.Fatal(err)
	}
	if first == nil || len(c.pending) != 0 {
		t.Fatal("missing durable batch")
	}
	box.db.Close()
	box, err = openOutbox(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	next, err := box.next()
	if err != nil || next == nil || next.RequestID != first.RequestID {
		t.Fatal("outbox replay", err)
	}
	var b p.TrafficBatchPayload
	if err = json.Unmarshal(next.Payload, &b); err != nil || len(b.Entries) != 2 {
		t.Fatal("payload", err)
	}
	got := map[int64]count{}
	for _, entry := range b.Entries {
		if entry.UserID != id.userID || entry.InboundTag != id.tag {
			t.Fatalf("wrong stored identity: %+v", entry)
		}
		got[entry.CollectedAt] = count{entry.Upload, entry.Download}
	}
	if got[before.UnixNano()] != (count{12, 33}) || got[after.UnixNano()] != (count{5, 7}) {
		t.Fatalf("outbox lost sample times across month boundary: %v", got)
	}
	if err = box.acknowledge(next.RequestID); err != nil {
		t.Fatal(err)
	}
	if next, err = box.next(); err != nil || next != nil {
		t.Fatal("committed batch still present", err)
	}
}

func TestOutboxReportsRecoveryAndDuplicateAck(t *testing.T) {
	box, err := openOutbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer box.db.Close()
	sup := &MultiKernelSupervisor{kernels: map[string]*managed{"singbox": {}, "xray": {}}}
	collector := &sup.kernels["singbox"].collector
	collector.addAt(1, key{userID: 1}, 7, 9)
	if _, err = box.db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	if err = box.collect(sup); err == nil {
		t.Fatal("read-only queue accepted traffic")
	}
	st := box.stats(sup)
	if st == nil || st.LastPersistError != "readonly" || st.PendingSamples != 1 || st.QueuedBatches != 0 || st.DroppedSamples != 0 {
		t.Fatalf("write failure: %+v", st)
	}
	if _, err = box.db.Exec("PRAGMA query_only=OFF"); err != nil {
		t.Fatal(err)
	}
	if err = box.collect(sup); err != nil {
		t.Fatal(err)
	}
	st = box.stats(sup)
	if st == nil || st.LastPersistError != "" || st.PendingSamples != 0 || st.QueuedBatches != 1 || st.PersistFailures != 1 {
		t.Fatalf("recovery: %+v", st)
	}
	first, err := box.next()
	if err != nil || first == nil {
		t.Fatal("missing recovered traffic", err)
	}
	for range 2 {
		if err := box.acknowledge(first.RequestID); err != nil {
			t.Fatal(err)
		}
	}
	if st := box.stats(sup); st == nil || st.QueuedBatches != 0 {
		t.Fatalf("duplicate ACK: %+v", st)
	}
}

func TestFullOutboxKeepsPendingAckAndRecordsLoss(t *testing.T) {
	dir := t.TempDir()
	box, err := openOutbox(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if box != nil {
			box.db.Close()
		}
	}()
	if _, err := box.db.Exec(`WITH RECURSIVE nums(i) AS
		(VALUES(1) UNION ALL SELECT i+1 FROM nums WHERE i<?)
		INSERT INTO batches(entries) SELECT CAST('[{"upload":1}]' AS BLOB) FROM nums`, maxOutboxBatches); err != nil {
		t.Fatal(err)
	}
	first, err := box.next()
	if err != nil || first == nil {
		t.Fatal(first, err)
	}
	var c TrafficCollector
	c.addAt(123, key{userID: 17}, 5, 4)
	if err = box.store(&c); err != nil {
		t.Fatal(err)
	}
	var tail []byte
	if err = box.db.QueryRow("SELECT entries FROM batches ORDER BY sequence DESC LIMIT 1").Scan(&tail); err != nil {
		t.Fatal(err)
	}
	var entries []p.TrafficReportPayload
	if err = json.Unmarshal(tail, &entries); err != nil || len(entries) != 2 || entries[1].CollectedAt != 123 || entries[1].UserID != 17 {
		t.Fatal("tail did not retain original samples", entries, err)
	}
	// A tail that has reached the wire size budget cannot accept a new sample.
	full, err := json.Marshal([]p.TrafficReportPayload{{UserIdentifier: strings.Repeat("a", maxTrafficBatchBytes-50), Upload: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = box.db.Exec("UPDATE batches SET entries=? WHERE sequence=(SELECT MAX(sequence) FROM batches)", full); err != nil {
		t.Fatal(err)
	}
	c.addAt(time.Now().UnixNano(), key{userID: 1}, 7, 13)
	if err = box.store(&c); err != nil || len(c.pending) != 0 {
		t.Fatal(len(c.pending), err)
	}
	box.db.Close()
	box, err = openOutbox(dir)
	if err != nil {
		t.Fatal(err)
	}
	var batches, upload, download int64
	err = box.db.QueryRow("SELECT batches,upload,download FROM overflow WHERE id=1").Scan(&batches, &upload, &download)
	if err != nil || batches != 1 || upload != 7 || download != 13 {
		t.Fatal(batches, upload, download, err)
	}
	st := box.stats(nil)
	if st == nil || st.QueuedBatches != maxOutboxBatches || st.OverflowBatches != 1 || st.OverflowUpload != 7 || st.OverflowDownload != 13 || st.LastOverflowAt == 0 || st.DroppedSamples != 0 {
		t.Fatalf("durable overflow after restart: %+v", st)
	}
	pending, err := box.next()
	if err != nil || pending == nil || pending.RequestID != first.RequestID {
		t.Fatal("pending delivery changed", err)
	}
	if err = box.acknowledge(first.RequestID); err != nil {
		t.Fatal(err)
	}
	c.addAt(time.Now().UnixNano(), key{userID: 1}, 3, 1)
	if err = box.store(&c); err != nil {
		t.Fatal(err)
	}
	var newest, size int
	err = box.db.QueryRow("SELECT MAX(sequence),COUNT(*) FROM batches").Scan(&newest, &size)
	if err != nil || newest != maxOutboxBatches+1 || size != maxOutboxBatches {
		t.Fatal("queue did not resume", newest, size, err)
	}
	if got := box.stats(nil); got == nil || *got != *st {
		t.Fatalf("a successful enqueue changed the loss counters: %+v", got)
	}
}

func TestSingboxTrafficWithRealKernel(t *testing.T) {
	testRealKernel(t, "singbox", "ORBISHUB_TEST_SINGBOX")
}
func TestXrayTrafficWithRealKernel(t *testing.T) { testRealKernel(t, "xray", "ORBISHUB_TEST_XRAY") }
func testRealKernel(t *testing.T, kind, variable string) {
	bin := os.Getenv(variable)
	if bin == "" {
		t.Skip(variable + " is unset")
	}
	ver, err := exec.Command(bin, "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	raw := fmt.Sprintf(`{"inbounds":[{"type":"vless","tag":"in-7","listen":"127.0.0.1","listen_port":%d,"users":[{"name":"alice","uuid":"60715afd-b688-479f-aab4-96450624da03"}]}],"outbounds":[{"type":"direct","tag":"direct"}]}`, port)
	if kind == "xray" {
		raw = fmt.Sprintf(`{"inbounds":[{"protocol":"vless","tag":"in-7","listen":"127.0.0.1","port":%d,"settings":{"decryption":"none","clients":[{"id":"60715afd-b688-479f-aab4-96450624da03","email":"alice"}]}}],"outbounds":[{"protocol":"freedom","settings":{"finalRules":[{"action":"allow","ip":["127.0.0.1"]}]}}]}`, port)
	}
	cfg, err := inject(kind, []byte(raw), string(ver), map[string]map[string]int64{"in-7": {"alice": 42}})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "config.json")
	if err = os.WriteFile(file, cfg, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	child := exec.CommandContext(ctx, bin, "run", "-c", file)
	var logs strings.Builder
	child.Stderr = &logs
	child.Stdout = &logs
	if err = child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		child.Wait()
		if t.Failed() {
			t.Log(logs.String())
		}
	}()
	var collector TrafficCollector
	done := make(chan struct{})
	go func() { defer close(done); collector.run(ctx, kind, bin, cfg) }()
	defer func() { cancel(); <-done }()
	if kind == "singbox" {
		// The inbound socket can accept a request before the kernel finishes
		// initializing its API services. Wait for the first Clash snapshot.
		deadline := time.Now().Add(8 * time.Second)
		for {
			collector.mu.Lock()
			ready := collector.seeded
			collector.mu.Unlock()
			if ready {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("kernel monitoring API did not become ready")
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, strings.Repeat("X", 4000)) }))
	defer server.Close()
	local, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr = local.Addr().String()
	localPort := local.Addr().(*net.TCPAddr).Port
	local.Close()
	clientConfig := fmt.Sprintf(`{"inbounds":[{"type":"socks","listen":"127.0.0.1","listen_port":%d}],"outbounds":[{"type":"vless","server":"127.0.0.1","server_port":%d,"uuid":"60715afd-b688-479f-aab4-96450624da03"}]}`, localPort, port)
	if kind == "xray" {
		clientConfig = fmt.Sprintf(`{"inbounds":[{"protocol":"socks","listen":"127.0.0.1","port":%d}],"outbounds":[{"protocol":"vless","settings":{"vnext":[{"address":"127.0.0.1","port":%d,"users":[{"encryption":"none","id":"60715afd-b688-479f-aab4-96450624da03"}]}]}}]}`, localPort, port)
	}
	cf := filepath.Join(t.TempDir(), "client.json")
	if err = os.WriteFile(cf, []byte(clientConfig), 0600); err != nil {
		t.Fatal(err)
	}
	proc := exec.CommandContext(ctx, bin, "run", "-c", cf)
	if err = proc.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); proc.Wait() }()

	dialer, err := proxy.SOCKS5("tcp", addr, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Dial: dialer.Dial, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, Timeout: time.Second * 2}
	until := time.Now().Add(10 * time.Second)
	for time.Now().Before(until) {
		resp, err := client.Get(server.URL)
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for time.Now().Before(until) {
		collector.mu.Lock()
		total := pendingCount(&collector, key{tag: "in-7", userID: 42}).Download
		collector.mu.Unlock()
		if total >= 4000 {
			t.Logf("attributed %d bytes to alice on in-7", total)
			if kind == "singbox" && hasNativeStats(string(ver)) {
				testLiveSingboxKick(t, &collector, dialer)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	if kind == "xray" {
		var config statConfig
		json.Unmarshal(cfg, &config)
		for _, v := range config.Inbounds {
			if v.Tag == "api-in" {
				b, e := exec.Command(bin, "api", "statsquery", "--server="+net.JoinHostPort(v.Listen, fmt.Sprint(v.Port))).CombinedOutput()
				t.Log(string(b), e)
			}
		}
	}
	collector.mu.Lock()
	t.Log("pending", collector.pending)
	collector.mu.Unlock()
	t.Fatal("no authenticated transfer recorded")
}

func testLiveSingboxKick(t *testing.T, collector *TrafficCollector, dialer proxy.Dialer) {
	t.Helper()
	dst, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	client, err := dialer.Dial("tcp", dst.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(6 * time.Second)
	dst.SetDeadline(deadline)
	target, err := dst.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	target.SetReadDeadline(deadline)
	var handshake [1]byte
	if _, err := io.ReadFull(target, handshake[:]); err != nil || handshake[0] != 1 {
		t.Fatal("proxy did not establish test connection", err)
	}
	for {
		err = collector.KickUser(t.Context(), p.KickUserPayload{UserID: 42})
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("could not kick live sing-box connection: %v", err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := target.Read(handshake[:]); err != io.EOF {
		t.Fatalf("destination did not observe disconnect: %v", err)
	}
}
