package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	wire "github.com/orbishub/orbishub/internal/agent/statswire"
	p "github.com/orbishub/orbishub/internal/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func testOutbox(t *testing.T) *trafficOutbox {
	t.Helper()
	box, err := openOutbox(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { box.db.Close() })
	return box
}

func TestEarlyTrafficFlushAndSameHourReset(t *testing.T) {
	box := testOutbox(t)
	supervisor := &MultiKernelSupervisor{kernels: map[string]*managed{"xray": {}}}
	collector := &supervisor.kernels["xray"].collector
	collector.maxPending = 8
	user := key{tag: "in-8", userID: 2}
	reset := time.Date(2026, 3, 4, 12, 17, 0, 0, time.UTC)
	for index := range 4 {
		collector.addAt(reset.Add(time.Duration(index-2)).UnixNano(), user, 1, 2)
	}
	ctx, cancel := context.WithCancel(t.Context())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		box.run(ctx, supervisor, time.Hour)
	}()
	defer func() { cancel(); <-finished }()
	select {
	case <-box.wake:
	case <-time.After(3 * time.Second):
		t.Fatal("collector waited for periodic flush")
	}
	next, err := box.next()
	var batch p.TrafficBatchPayload
	if err != nil || next == nil || json.Unmarshal(next.Payload, &batch) != nil || len(batch.Entries) != 4 {
		t.Fatal("lost individual sample times", next, err)
	}
	for index, entry := range batch.Entries {
		if entry.CollectedAt != reset.Add(time.Duration(index-2)).UnixNano() {
			t.Fatal("sample moved across reset", entry)
		}
	}
	if err := box.acknowledge(next.RequestID); err != nil {
		t.Fatal(err)
	}
	burst := &wire.Events{Reset_: true}
	for index := range 24 {
		id := strconv.Itoa(index + 1)
		burst.Events = append(burst.Events, &wire.Event{Id: id, Connection: &wire.Connection{User: "in-8:id:" + id, Upload: 3}})
	}
	collector.applyEvents(burst, map[string]trackedConnection{})
	if err := box.collect(supervisor); err != nil {
		t.Fatal(err)
	}
	var delivered int
	for {
		next, err := box.next()
		if err != nil {
			t.Fatal(err)
		}
		if next == nil {
			break
		}
		if err := json.Unmarshal(next.Payload, &batch); err != nil {
			t.Fatal(err)
		}
		delivered += len(batch.Entries)
		if err := box.acknowledge(next.RequestID); err != nil {
			t.Fatal(err)
		}
	}
	if delivered != len(burst.Events) {
		t.Fatalf("delivered %d of %d in a single burst", delivered, len(burst.Events))
	}
	backlog := TrafficCollector{maxPending: 8}
	for index := range 60 {
		backlog.addAt(reset.Add(time.Duration(index-30)*time.Second).UnixNano(), user, 1, 1)
	}
	var before, after int64
	for sample, value := range backlog.pending {
		if sample.collectedAt < reset.UnixNano() {
			before += value.Upload
		} else {
			after += value.Upload
		}
	}
	if before != 30 || after != 30 || len(backlog.pending) > 8 {
		t.Fatal(before, after, backlog.pending)
	}
}

func TestOutboxQuarantinesUnmatchedStreams(t *testing.T) {
	for _, change := range []string{"hub", "node", "legacy token", "unowned"} {
		t.Run(change, func(t *testing.T) {
			dir := t.TempDir()
			box, err := openOutbox(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { box.db.Close() }()
			hub, token, node := "https://hub.example/prefix", "original-token", int64(42)
			if change == "legacy token" {
				node = 0
			}
			if change != "unowned" {
				if err := box.bind(hub, token, node); err != nil {
					t.Fatal(err)
				}
			}
			var collector TrafficCollector
			collector.addAt(13, key{userID: 2}, 7, 11)
			if err := box.store(&collector); err != nil {
				t.Fatal(err)
			}
			old := box.stream
			box.db.Close()
			box, err = openOutbox(dir)
			if err != nil {
				t.Fatal(err)
			}
			if change != "unowned" {
				if err := box.bind("wss://HUB.example/prefix/", token, 0); err != nil || old != box.stream {
					t.Fatal("same identity rotated", err)
				}
			}
			switch change {
			case "hub":
				hub = "https://other.example"
			case "node":
				node++
			case "legacy token":
				token = "replacement-token"
			}
			if err := box.bind(hub, token, node); err != nil {
				t.Fatal(err)
			}
			if next, err := box.next(); err != nil || next != nil || old == box.stream {
				t.Fatal("mismatched batch exposed", next, err)
			}
			var raw []byte
			if err := box.db.QueryRow("SELECT entries FROM quarantined_batches WHERE stream=?", old).Scan(&raw); err != nil || !strings.Contains(string(raw), `"upload":7`) {
				t.Fatal("lost quarantined batch", err, string(raw))
			}
			var stored string
			if err := box.db.QueryRow("SELECT token_hash FROM stream_owner WHERE uuid=?", box.stream).Scan(&stored); err != nil || stored != hashCode(token) {
				t.Fatal("missing token fingerprint", err)
			}
		})
	}
}

func TestDualKernelCommitAndWake(t *testing.T) {
	box := testOutbox(t)
	supervisor := &MultiKernelSupervisor{kernels: map[string]*managed{"xray": {}, "singbox": {}}}
	for _, kernel := range supervisor.kernels {
		kernel.collector.addAt(1, key{userID: 2}, 5, 9)
	}
	if _, err := box.db.Exec(`CREATE TRIGGER fail_second BEFORE INSERT ON batches WHEN (SELECT count(*) FROM batches)>0 BEGIN SELECT RAISE(ABORT,'second batch'); END`); err != nil {
		t.Fatal(err)
	}
	if err := box.collect(supervisor); err == nil {
		t.Fatal("expected second insertion to fail")
	}
	if next, err := box.next(); err != nil || next != nil || len(box.wake) != 0 || box.stats(supervisor).PendingSamples != 2 {
		t.Fatal("partial commit", err)
	}
	if _, err := box.db.Exec("DROP TRIGGER fail_second"); err != nil {
		t.Fatal(err)
	}
	if err := box.collect(supervisor); err != nil || len(box.wake) != 1 || box.stats(supervisor).QueuedBatches != 2 {
		t.Fatal("missing commit or coalesced notification", err)
	}
}

func TestNativeResetDedupAndRetirement(t *testing.T) {
	var collector TrafficCollector
	seen := map[string]trackedConnection{}
	item := &wire.Event{Id: "same", Connection: &wire.Connection{User: "in-1:id:3", Upload: 5}}
	snapshot := &wire.Events{Reset_: true, Events: []*wire.Event{item, item}}
	collector.applyEvents(snapshot, seen)
	item.Connection.ClosedAt = 1
	item.Connection.Upload = 8
	collector.applyEvents(snapshot, seen)
	collector.applyEvents(snapshot, seen)
	if got := pendingCount(&collector, key{tag: "in-1", userID: 3}); got.Upload != 8 || len(seen) != 0 || len(collector.nativeUsers) != 0 {
		t.Fatal(got, seen)
	}
	for index := range maxRetiredConnections + 1 {
		collector.applyEvents(&wire.Events{Events: []*wire.Event{{Id: strconv.Itoa(index), Type: 2}}}, seen)
	}
	if len(seen) != 0 || len(collector.retired.values) != maxRetiredConnections {
		t.Fatal("unbounded closed connections")
	}
}

func TestLargeStatsResponsesKeepNativeStream(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
		if err := stream.RecvMsg(&wire.Subscribe{}); err != nil {
			return err
		}
		method, _ := grpc.MethodFromServerStream(stream)
		if strings.HasSuffix(method, "QueryStats") {
			return stream.SendMsg(&wire.Stats{Stat: []*wire.Stat{{Name: strings.Repeat("x", 5<<20)}}})
		}
		if err := stream.SendMsg(&wire.Events{Reset_: true}); err != nil {
			return err
		}
		bulk := &wire.Events{}
		name := strings.Repeat("x", 1024)
		for index := range 4500 {
			bulk.Events = append(bulk.Events, &wire.Event{Id: strconv.Itoa(index), Connection: &wire.Connection{Inbound: name}})
		}
		if err := stream.SendMsg(bulk); err != nil {
			return err
		}
		return stream.SendMsg(&wire.Events{Events: []*wire.Event{{Id: "0", UploadDelta: 91}}})
	}))
	go server.Serve(listener)
	defer server.Stop()
	conn, err := statsClient(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var collector TrafficCollector
	seen := map[string]trackedConnection{}
	if err := collector.readEvents(ctx, conn, seen); !errors.Is(err, io.EOF) || seen["0"].total.Upload != 91 {
		t.Fatal("stream interrupted", err, len(seen))
	}
	if err := conn.Invoke(ctx, "/xray.app.stats.command.StatsService/QueryStats", &emptypb.Empty{}, &wire.Stats{}); err != nil {
		t.Fatal(err)
	}
}

func TestCollectorHealthRecovery(t *testing.T) {
	supervisor := &MultiKernelSupervisor{kernels: map[string]*managed{"xray": {}}}
	collector := &supervisor.kernels["xray"].collector
	collector.recordResult(status.Error(codes.ResourceExhausted, "received message larger than max"))
	if supervisor.Status()["xray"].CollectorError != "oversized" {
		t.Fatal("missing oversized error")
	}
	collector.recordResult(nil)
	for range 3 {
		collector.recordResult(status.Error(codes.Unavailable, "private detail"))
	}
	if info := supervisor.Status()["xray"]; info.CollectorError != "persistent_Unavailable" || info.CollectorFailures != 3 {
		t.Fatal(info)
	}
	collector.recordResult(nil)
	if info := supervisor.Status()["xray"]; info.CollectorError != "" || info.CollectorFailures != 0 {
		t.Fatal(info)
	}
}
