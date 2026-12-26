package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	wire "github.com/orbishub/orbishub/internal/agent/statswire"
	"github.com/orbishub/orbishub/internal/crypto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// A kernel's user counters span all its inbounds. Distinct local labels let us
// recover both dimensions without changing the UUID/password used by a client.
func statsLabel(tag, user string, id int64) string {
	if id > 0 {
		// A second colon cannot occur in the legacy base64 username.
		return tag + ":id:" + strconv.FormatInt(id, 10)
	}
	return tag + ":" + base64.RawURLEncoding.EncodeToString([]byte(user))
}
func statsKey(name string) key {
	tag, raw, ok := strings.Cut(name, ":")
	if ok && strings.HasPrefix(tag, "in-") {
		if number, ok := strings.CutPrefix(raw, "id:"); ok {
			if id, err := strconv.ParseInt(number, 10, 64); err == nil && id > 0 {
				return key{tag: tag, userID: id}
			}
		}
		if user, e := base64.RawURLEncoding.DecodeString(raw); e == nil {
			return key{tag: tag, user: string(user)}
		}
	}
	return key{user: name}
}
func labelUsers(cfg object, kind string, ids map[string]map[string]int64) (tags, users []string) {
	return statsUsers(cfg, kind, func(tag, name string) string {
		return statsLabel(tag, name, ids[tag][name])
	})
}

func statsUsers(cfg object, kind string, relabel func(tag, name string) string) (tags, users []string) {
	ins, _ := cfg["inbounds"].([]any)
	for _, item := range ins {
		in, _ := item.(object)
		tag, _ := in["tag"].(string)
		if !strings.HasPrefix(tag, "in-") {
			continue
		}
		tags = append(tags, tag)
		entries, _ := in["users"].([]any)
		field := "name"
		proto, _ := in["type"].(string)
		if kind == "xray" {
			proto, _ = in["protocol"].(string)
			s, _ := in["settings"].(object)
			entries, _ = s["clients"].([]any)
			field = "email"
		}
		// These inbounds authenticate UUIDs, passwords or SS2022 identity
		// keys. Only their display name / stats email is safe to relabel.
		switch proto {
		case "vless", "vmess", "trojan", "shadowsocks", "hysteria2", "tuic", "anytls":
		default:
			continue
		}
		for _, entry := range entries {
			user, _ := entry.(object)
			name, _ := user[field].(string)
			if name != "" {
				if relabel != nil {
					name = relabel(tag, name)
					user[field] = name
				}
				users = append(users, name)
			}
		}
	}
	return
}

var versionPart = regexp.MustCompile(`\b(\d+)\.(\d+)\.\d+`)

func hasNativeStats(version string) bool {
	m := versionPart.FindStringSubmatch(version)
	if m == nil {
		return false
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major > 1 || major == 1 && minor >= 14
}
func injectSingStats(cfg, exp object, version string, tags, users []string) error {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()
	if hasNativeStats(version) {
		services, _ := cfg["services"].([]any)
		cfg["services"] = append(services, object{"type": "api", "tag": "orbishub-stats", "listen": "127.0.0.1", "listen_port": l.Addr().(*net.TCPAddr).Port, "secret": crypto.RandomHex(24)})
	} else {
		exp["v2ray_api"] = object{"listen": l.Addr().String(), "stats": object{"enabled": true, "inbounds": tags, "users": users}}
	}
	return nil
}

// Stage the local API change beside config.json so relative certificate paths
// resolve during preflight. Saved user names already contain the metering IDs.
func (k *managed) stageStatsMigration(version string) (string, error) {
	if k.kind != "singbox" {
		return "", nil
	}
	raw, err := os.ReadFile(k.config())
	if err != nil {
		return "", err
	}
	var cfg object
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&cfg); err != nil {
		return "", err
	}
	exp, _ := cfg["experimental"].(object)
	clash, _ := exp["clash_api"].(object)
	addr, _ := clash["external_controller"].(string)
	secret, _ := clash["secret"].(string)
	if !loopback(addr) || secret == "" {
		return "", nil
	}
	services, _ := cfg["services"].([]any)
	isManagedAPI := func(v any) bool {
		service, _ := v.(object)
		return service["type"] == "api" && (service["tag"] == "orbishub-stats" || service["tag"] == "nodahub-stats")
	}
	native := slices.ContainsFunc(services, isManagedAPI)
	_, legacy := exp["v2ray_api"]
	wantNative := hasNativeStats(version)
	// Preserve Clash-only accounting on legacy custom builds. Switching to
	// the native API must also remove the old v2ray service definition.
	if (wantNative && native && !legacy) || (!wantNative && !native) {
		return "", nil
	}
	delete(exp, "v2ray_api")
	if native {
		services = slices.DeleteFunc(services, isManagedAPI)
		if len(services) == 0 {
			delete(cfg, "services")
		} else {
			cfg["services"] = services
		}
	}
	tags, users := statsUsers(cfg, k.kind, nil)
	if err := injectSingStats(cfg, exp, version, tags, users); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(k.dir, "candidate-*.json")
	if err != nil {
		return "", err
	}
	if err := errors.Join(json.NewEncoder(f).Encode(cfg), f.Close()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

type statConfig struct {
	Experimental struct {
		Clash struct {
			Addr   string `json:"external_controller"`
			Secret string
		} `json:"clash_api"`
		Stats struct{ Listen string } `json:"v2ray_api"`
	}
	Services []struct {
		Type, Tag, Listen, Secret string
		Port                      int `json:"listen_port"`
	}
	Inbounds []struct {
		Tag, Listen string
		Port        int
	}
}

func (cfg statConfig) endpoint() (address, secret string, native bool) {
	for _, v := range cfg.Services {
		if v.Type == "api" && (v.Tag == "orbishub-stats" || v.Tag == "nodahub-stats") {
			return net.JoinHostPort(v.Listen, strconv.Itoa(v.Port)), v.Secret, true
		}
	}
	return cfg.Experimental.Stats.Listen, "", false
}
func loopback(addr string) bool {
	host, _, e := net.SplitHostPort(addr)
	return e == nil && net.ParseIP(host).IsLoopback()
}

const statsReceiveLimit = 32 << 20

func statsClient(addr string) (*grpc.ClientConn, error) {
	return grpc.NewClient("passthrough:///"+addr, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(statsReceiveLimit)))
}

func (c *TrafficCollector) recordResult(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.collectorError, c.failures = "", 0
		return
	}
	c.failures++
	code := status.Code(err)
	switch {
	case code == codes.ResourceExhausted && strings.Contains(status.Convert(err).Message(), "larger than max"), errors.Is(err, websocket.ErrReadLimit):
		c.collectorError = "oversized"
	case c.failures >= 3:
		c.collectorError = "persistent_" + code.String()
	default:
		c.collectorError = "transient_" + code.String()
		return
	}
	if time.Since(c.lastErrorLog) >= 30*time.Second {
		log.Printf("kernel traffic collector %s: %s (%d consecutive failures)", c.addr, c.collectorError, c.failures)
		c.lastErrorLog = time.Now()
	}
}

func (c *TrafficCollector) singStats(ctx context.Context, cfg statConfig) {
	addr, secret, native := cfg.endpoint()
	if !loopback(addr) {
		return
	}
	conn, err := statsClient(addr)
	if err != nil {
		c.recordResult(err)
		return
	}
	defer conn.Close()
	if native {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+secret)
		seen := map[string]trackedConnection{}
		for ctx.Err() == nil {
			streamCtx, cancel := context.WithCancel(ctx)
			err := c.readEvents(streamCtx, conn, seen)
			cancel()
			if ctx.Err() == nil {
				c.recordResult(err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	} else {
		c.pollStats(ctx, func(job context.Context) (map[key]count, error) {
			var response wire.Stats
			if err := conn.Invoke(job, "/experimental.v2rayapi.StatsService/QueryStats", &emptypb.Empty{}, &response); err != nil {
				return nil, err
			}
			counters := make(map[key]count)
			for _, s := range response.Stat {
				recordStat(counters, s.Name, s.Value)
			}
			return counters, nil
		})
	}
}

func (c *TrafficCollector) xrayStats(ctx context.Context, addr, bin string) {
	conn, err := statsClient(addr)
	if err == nil {
		defer conn.Close()
	}
	c.pollStats(ctx, func(job context.Context) (map[key]count, error) {
		if conn != nil {
			var response wire.Stats
			err := conn.Invoke(job, "/xray.app.stats.command.StatsService/QueryStats", &emptypb.Empty{}, &response)
			if err == nil {
				counters := make(map[key]count)
				for _, s := range response.Stat {
					recordStat(counters, s.Name, s.Value)
				}
				return counters, nil
			}
			// Only fall back to the CLI subprocess if the gRPC method is unsupported;
			// transient startup/connection errors should retry gRPC on the next tick.
			if status.Code(err) != codes.Unimplemented {
				return nil, err
			}
		}
		raw, err := exec.CommandContext(job, bin, "api", "statsquery", "--server="+addr).Output()
		if err != nil {
			return nil, err
		}
		return parseXray(raw)
	})
}

type trackedConnection struct {
	key    key
	total  count
	closed bool
}

const maxRetiredConnections = 8192

type retiredConnections struct {
	ids    []string
	next   int
	values map[string]trackedConnection
}

func (cache *retiredConnections) remember(id string, item trackedConnection) {
	if cache.values == nil {
		cache.values = make(map[string]trackedConnection)
	}
	if _, exists := cache.values[id]; !exists {
		if len(cache.ids) == maxRetiredConnections {
			delete(cache.values, cache.ids[cache.next])
			cache.ids[cache.next] = id
			cache.next = (cache.next + 1) % maxRetiredConnections
		} else {
			cache.ids = append(cache.ids, id)
		}
	}
	cache.values[id] = item
}

func (c *TrafficCollector) readEvents(ctx context.Context, conn *grpc.ClientConn, seen map[string]trackedConnection) error {
	stream, err := conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true}, "/daemon.StartedService/SubscribeConnections")
	if err != nil {
		return err
	}
	if err = stream.SendMsg(&wire.Subscribe{Interval: int64(time.Second)}); err != nil {
		return err
	}
	if err = stream.CloseSend(); err != nil {
		return err
	}
	for {
		var events wire.Events
		if err = stream.RecvMsg(&events); err != nil {
			return err
		}
		c.applyEvents(&events, seen)
		c.recordResult(nil)
	}
}
func (c *TrafficCollector) applyEvents(events *wire.Events, seen map[string]trackedConnection) {
	collectedAt := time.Now().UnixNano()
	c.mu.Lock()
	defer c.mu.Unlock()
	current := seen
	if events.GetReset_() {
		current = make(map[string]trackedConnection, len(events.Events))
		clear(c.nativeUsers)
	}
	if c.nativeUsers == nil {
		c.nativeUsers = make(map[string]key)
	}
	var closed []string
	for _, event := range events.Events {
		if event == nil || event.Id == "" {
			continue
		}
		old, present := current[event.Id]
		duplicate := present && events.GetReset_()
		if !present {
			old, present = seen[event.Id]
			if !present {
				old = c.retired.values[event.Id]
			}
		}
		item := old
		if event.Connection != nil {
			v := event.Connection
			item.key = statsKey(v.User)
			if item.key.tag == "" {
				item.key.tag = v.Inbound
			}
			item.total = count{v.Upload, v.Download}
			if duplicate || old.closed {
				item.total.Upload = max(item.total.Upload, old.total.Upload)
				item.total.Download = max(item.total.Download, old.total.Download)
			}
		} else if !duplicate && !old.closed {
			item.total.Upload += event.UploadDelta
			item.total.Download += event.DownloadDelta
		}
		u, d := delta(item.total.Upload, old.total.Upload), delta(item.total.Download, old.total.Download)
		c.addAt(collectedAt, item.key, u, d)
		// Stock sing-box omits the user from its Clash snapshot. Both APIs
		// use the same connection UUID, including for UDP connections.
		const connectionEventClosed = 2 // daemon.ConnectionEventType
		if old.closed || event.Type == connectionEventClosed || event.Connection.GetClosedAt() != 0 {
			item.closed = true
			closed = append(closed, event.Id)
			delete(c.nativeUsers, event.Id)
		} else if item.key.userID > 0 || item.key.user != "" {
			c.nativeUsers[event.Id] = item.key
		}
		current[event.Id] = item
	}
	for _, id := range closed {
		if item, ok := current[id]; ok {
			c.retired.remember(id, item)
			delete(current, id)
		}
	}
	c.finishStreamSample()
	if events.GetReset_() {
		clear(seen)
		for id, v := range current {
			seen[id] = v
		}
	}
}
func recordStat(out map[key]count, name string, value int64) {
	prefix, side, ok := strings.Cut(name, ">>>traffic>>>")
	if !ok || value < 0 {
		return
	}
	kind, id, ok := strings.Cut(prefix, ">>>")
	if !ok {
		return
	}
	var k key
	switch kind {
	case "inbound":
		if id == "api-in" {
			return
		}
		k = key{tag: id}
	case "user":
		k = statsKey(id)
	default:
		return
	}
	v := out[k]
	switch side {
	case "uplink":
		v.Upload = value
	case "downlink":
		v.Download = value
	default:
		return
	}
	out[k] = v
}
func parseXray(raw []byte) (map[key]count, error) {
	var data struct {
		Stat []struct {
			Name  string
			Value json.Number
		}
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	out := map[key]count{}
	for _, s := range data.Stat {
		// Protobuf JSON omits default-valued scalar fields.
		if s.Value == "" {
			continue
		}
		n, err := s.Value.Int64()
		if err != nil || n < 0 {
			return nil, errors.New("invalid xray counter")
		}
		recordStat(out, s.Name, n)
	}
	return out, nil
}
func (c *TrafficCollector) pollStats(ctx context.Context, read func(context.Context) (map[key]count, error)) {
	previous := map[key]count{}
	finalPoll := make(chan chan struct{})
	c.mu.Lock()
	c.finalPoll = finalPoll
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.finalPoll = nil; c.mu.Unlock() }()
	var finished chan struct{}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		job, cancel := context.WithTimeout(ctx, 8*time.Second)
		next, err := read(job)
		cancel()
		if ctx.Err() == nil {
			c.recordResult(err)
		}
		if err == nil {
			collectedAt := time.Now().UnixNano()
			c.mu.Lock()
			remainder := map[string]count{}
			for k, n := range next {
				old := previous[k]
				u, d := delta(n.Upload, old.Upload), delta(n.Download, old.Download)
				v := remainder[k.tag]
				if k.userID != 0 || k.user != "" {
					c.addAt(collectedAt, k, u, d)
					v.Upload -= u
					v.Download -= d
				} else {
					v.Upload += u
					v.Download += d
				}
				remainder[k.tag] = v
			}
			for tag, v := range remainder {
				c.addAt(collectedAt, key{tag: tag}, max(0, v.Upload), max(0, v.Download))
			}
			if c.secret == "" {
				var u, d int64
				for k, n := range next {
					if k.userID == 0 && k.user == "" {
						u += delta(n.Upload, previous[k].Upload)
						d += delta(n.Download, previous[k].Download)
					}
				}
				c.rates(u, d)
			}
			previous = next
			c.mu.Unlock()
		}
		if finished != nil {
			close(finished)
			finished = nil
		}
		select {
		case <-ctx.Done():
			return
		case finished = <-finalPoll:
		case <-ticker.C:
		}
	}
}
