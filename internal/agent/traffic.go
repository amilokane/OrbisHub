package agent

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gorilla/websocket"
	"github.com/orbishub/orbishub/internal/crypto"
	p "github.com/orbishub/orbishub/internal/protocol"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"time"
)

type object = map[string]any

func inject(kind string, raw []byte, version string, ids map[string]map[string]int64) ([]byte, error) {
	if kind != "singbox" && kind != "xray" {
		return raw, nil
	}
	var cfg object
	if e := json.Unmarshal(raw, &cfg); e != nil || cfg == nil {
		return nil, errors.New("invalid kernel config")
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	defer l.Close()
	addr := l.Addr().String()
	tags, users := labelUsers(cfg, kind, ids)
	if kind == "singbox" {
		exp, _ := cfg["experimental"].(object)
		if exp == nil {
			exp = object{}
			cfg["experimental"] = exp
		}
		if err := injectSingStats(cfg, exp, version, tags, users); err != nil {
			return nil, err
		}
		exp["clash_api"] = object{"external_controller": addr, "secret": crypto.RandomHex(16)}
	} else {
		ins, _ := cfg["inbounds"].([]any)
		cfg["inbounds"] = append(ins, object{"tag": "api-in", "protocol": "dokodemo-door", "listen": "127.0.0.1", "port": l.Addr().(*net.TCPAddr).Port, "settings": object{"address": "127.0.0.1"}})
		cfg["stats"] = object{}
		cfg["policy"] = object{"levels": object{"0": object{"statsUserUplink": true, "statsUserDownlink": true}}, "system": object{"statsInboundUplink": true, "statsInboundDownlink": true}}
		cfg["api"] = object{"tag": "api", "services": []string{"StatsService"}}
		route, _ := cfg["routing"].(object)
		if route == nil {
			route = object{}
			cfg["routing"] = route
		}
		rules, _ := route["rules"].([]any)
		route["rules"] = append([]any{object{"type": "field", "inboundTag": []string{"api-in"}, "outboundTag": "api"}}, rules...)
	}
	return json.Marshal(cfg)
}

type count struct{ Upload, Download int64 }

// Separate samples even within an hour. A manual reset can split that hour.
type sampleKey struct {
	key
	collectedAt int64
}
type key struct {
	tag, user string
	userID    int64
}
type connStat struct {
	ID string
	count
	Metadata struct{ Inbound, InboundUser, InboundName, InboundTag, User string }
}
type snapshot struct {
	Connections                []connStat
	UploadTotal, DownloadTotal int64
}

const defaultMaxPendingSamples = 4096

type TrafficCollector struct {
	finalPoll       chan chan struct{}
	statsEnabled    bool
	seeded          bool
	mu              sync.Mutex
	pending         map[sampleKey]count
	pendingHours    map[sampleKey]int64
	maxPending      int
	droppedSamples  int64
	droppedUpload   int64
	droppedDownload int64
	lastDroppedAt   int64
	prev            map[string]connStat
	nativeUsers     map[string]key
	total, rate     count
	last            time.Time
	addr, secret    string
}

func (c *TrafficCollector) pendingLimit() int {
	if c.maxPending > 0 {
		return c.maxPending
	}
	return defaultMaxPendingSamples
}

// Once the memory cap is reached, index one sample per identity per UTC
// hour until the outbox drains. Never move bytes across a monthly reset.
func (c *TrafficCollector) addHourly(k sampleKey, v count) {
	hour := sampleKey{key: k.key, collectedAt: k.collectedAt / int64(time.Hour)}
	if timestamp, ok := c.pendingHours[hour]; ok {
		previous := sampleKey{key: k.key, collectedAt: timestamp}
		old := c.pending[previous]
		delete(c.pending, previous)
		k.collectedAt = max(timestamp, k.collectedAt)
		v.Upload += old.Upload
		v.Download += old.Download
	} else if len(c.pending) >= c.pendingLimit() {
		c.droppedSamples++
		c.droppedUpload += v.Upload
		c.droppedDownload += v.Download
		c.lastDroppedAt = time.Now().Unix()
		return
	}
	c.pendingHours[hour] = k.collectedAt
	c.pending[k] = v
}

func (c *TrafficCollector) addOutboxMetrics(st *p.TrafficOutboxStats) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st.PendingSamples += len(c.pending)
	st.DroppedSamples += c.droppedSamples
	st.DroppedUpload += c.droppedUpload
	st.DroppedDownload += c.droppedDownload
	st.LastDroppedAt = max(st.LastDroppedAt, c.lastDroppedAt)
}

func delta(n, o int64) int64 {
	if n < o {
		return max(0, n)
	}
	return n - o
}
func (c *TrafficCollector) addAt(collectedAt int64, identity key, u, d int64) {
	if u+d == 0 {
		return
	}
	if c.pending == nil {
		c.pending = map[sampleKey]count{}
	}
	k := sampleKey{identity, collectedAt}
	if v, ok := c.pending[k]; ok {
		c.pending[k] = count{v.Upload + u, v.Download + d}
		return
	}
	if c.pendingHours == nil && len(c.pending) < c.pendingLimit() {
		c.pending[k] = count{u, d}
		return
	}
	if c.pendingHours == nil {
		previous := c.pending
		c.pending = make(map[sampleKey]count, len(previous))
		c.pendingHours = make(map[sampleKey]int64, len(previous))
		for sample, value := range previous {
			c.addHourly(sample, value)
		}
	}
	c.addHourly(k, count{u, d})
}
func (c *TrafficCollector) rates(u, d int64) {
	now := time.Now()
	sec := now.Sub(c.last).Seconds()
	if !c.last.IsZero() && sec > 0 {
		c.rate = count{int64(float64(u) / sec), int64(float64(d) / sec)}
	}
	c.last = now
}
func identity(v connStat) key {
	meta := v.Metadata
	label := meta.InboundUser
	if label == "" {
		label = meta.User
	}
	k := statsKey(label)
	if k.tag == "" {
		k.tag = meta.InboundTag
	}
	if k.tag == "" {
		k.tag = meta.InboundName
	}
	if k.tag == "" {
		k.tag = meta.Inbound
	}
	return k
}
func (c *TrafficCollector) sample(s snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.statsEnabled {
		c.prev = make(map[string]connStat, len(s.Connections))
		for _, v := range s.Connections {
			c.prev[v.ID] = v
		}
		// Clash provides node rates for both API generations.
		if c.seeded {
			c.rates(delta(s.UploadTotal, c.total.Upload), delta(s.DownloadTotal, c.total.Download))
		}
		c.total = count{s.UploadTotal, s.DownloadTotal}
		c.seeded = true
		return
	}
	if !c.seeded {
		c.prev = map[string]connStat{}
		for _, v := range s.Connections {
			c.prev[v.ID] = v
		}
		c.total = count{s.UploadTotal, s.DownloadTotal}
		c.seeded = true
		c.last = time.Now()
		return
	}
	next := map[string]connStat{}
	collectedAt := time.Now().UnixNano()
	var up, down int64
	for _, v := range s.Connections {
		old := c.prev[v.ID]
		u, d := delta(v.Upload, old.Upload), delta(v.Download, old.Download)
		c.addAt(collectedAt, identity(v), u, d)
		up += u
		down += d
		next[v.ID] = v
	}
	u, d := delta(s.UploadTotal, c.total.Upload), delta(s.DownloadTotal, c.total.Download)
	c.addAt(collectedAt, key{}, max(0, u-up), max(0, d-down))
	c.rates(max(up, u), max(down, d))
	c.total = count{s.UploadTotal, s.DownloadTotal}
	c.prev = next
}
func (c *TrafficCollector) clash(ctx context.Context, addr, secret string) {
	for ctx.Err() == nil {
		ws, _, e := websocket.DefaultDialer.DialContext(ctx, "ws://"+addr+"/connections?interval=1000&token="+url.QueryEscape(secret), http.Header{"Authorization": []string{"Bearer " + secret}})
		if e == nil {
			stop := context.AfterFunc(ctx, func() { ws.Close() })
			ws.SetReadLimit(16 << 20)
			for {
				var s snapshot
				ws.SetReadDeadline(time.Now().Add(5 * time.Second))
				if ws.ReadJSON(&s) != nil {
					break
				}
				c.sample(s)
			}
			stop()
			ws.Close()
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
func (c *TrafficCollector) KickUser(ctx context.Context, v p.KickUserPayload) error {
	c.mu.Lock()
	var ids []string
	for id, st := range c.prev {
		k := identity(st)
		if k.userID == 0 && k.user == "" {
			k = c.nativeUsers[id]
		}
		var match bool
		if k.userID > 0 {
			match = v.UserID == k.userID || slices.Contains(v.UserIDs, k.userID)
		} else if k.user != "" {
			match = k.user == v.Username || slices.Contains(v.Identifiers, k.user)
		}
		if v.All || match {
			ids = append(ids, id)
		}
	}
	addr, sec := c.addr, c.secret
	c.mu.Unlock()
	if addr == "" {
		return errors.New("sing-box control API unavailable")
	}
	if len(ids) == 0 && !v.All {
		return errors.New("no matching sing-box connection")
	}
	client := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	if v.All {
		req, e := http.NewRequestWithContext(ctx, "DELETE", "http://"+addr+"/connections", nil)
		if e != nil {
			return e
		}
		req.Header.Set("Authorization", "Bearer "+sec)
		r, e := client.Do(req)
		if e == nil {
			r.Body.Close()
			if r.StatusCode/100 == 2 {
				return nil
			}
			if r.StatusCode != http.StatusNotFound && r.StatusCode != http.StatusMethodNotAllowed {
				return errors.New("kick rejected")
			}
		} else if len(ids) == 0 {
			return e
		}
	}
	for _, id := range ids {
		req, e := http.NewRequestWithContext(ctx, "DELETE", "http://"+addr+"/connections/"+url.PathEscape(id), nil)
		if e != nil {
			return e
		}
		req.Header.Set("Authorization", "Bearer "+sec)
		r, e := client.Do(req)
		if e != nil {
			return e
		}
		r.Body.Close()
		if r.StatusCode/100 != 2 {
			return errors.New("kick rejected")
		}
	}
	return nil
}
func (c *TrafficCollector) run(ctx context.Context, kind, bin string, raw []byte) {
	var cfg statConfig
	if json.Unmarshal(raw, &cfg) != nil {
		return
	}
	addr, secret := cfg.Experimental.Clash.Addr, cfg.Experimental.Clash.Secret
	if kind == "xray" {
		for _, in := range cfg.Inbounds {
			if in.Tag == "api-in" {
				addr = net.JoinHostPort(in.Listen, strconv.Itoa(in.Port))
			}
		}
	}
	if !loopback(addr) {
		return
	}
	statsAddr, _, _ := cfg.endpoint()
	c.mu.Lock()
	c.seeded = false
	c.prev = nil
	c.nativeUsers = nil
	c.total = count{}
	c.last = time.Now()
	c.addr, c.secret = addr, secret
	c.statsEnabled = statsAddr != "" && loopback(statsAddr)
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.prev = nil
		c.nativeUsers = nil
		c.rate = count{}
		c.addr = ""
		c.secret = ""
		c.statsEnabled = false
		c.mu.Unlock()
	}()
	if kind == "singbox" && secret != "" {
		done := make(chan struct{})
		go func() { defer close(done); c.singStats(ctx, cfg) }()
		c.clash(ctx, addr, secret)
		<-done
	} else if kind == "xray" {
		c.xrayStats(ctx, addr, bin)
	}
}
func (s *MultiKernelSupervisor) trafficMetrics() (h p.HeartbeatPayload) {
	h.AccessLogs = make(map[string]p.AccessLogStats, len(s.kernels))
	for kind, k := range s.kernels {
		k.access.mu.Lock()
		h.AccessLogs[kind] = p.AccessLogStats{Queued: len(k.access.batch), Dropped: k.access.dropped}
		k.access.mu.Unlock()
		c := &k.collector
		c.mu.Lock()
		h.ActiveConnections += len(c.prev)
		h.UpRate += c.rate.Upload
		h.DownRate += c.rate.Download
		c.mu.Unlock()
	}
	return
}
