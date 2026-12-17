package hub

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type tokenBucket struct {
	tokens   float64
	lastSeen time.Time
}

// ipLimiter enforces a per-key token bucket rate limit with bounded memory.
type ipLimiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	maxKeys int
	buckets map[string]*tokenBucket
	lastGC  time.Time
}

func newIPLimiter(ratePerSec, burst float64) *ipLimiter {
	return &ipLimiter{
		rate:    ratePerSec,
		burst:   burst,
		maxKeys: 10000,
		buckets: make(map[string]*tokenBucket),
		lastGC:  time.Now(),
	}
}

func (l *ipLimiter) allow(key string, now time.Time) (ok bool, retryAfter int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.lastGC) >= 2*time.Minute {
		l.gcLocked(now)
	}
	b, exists := l.buckets[key]
	if !exists {
		if len(l.buckets) >= l.maxKeys && now.Sub(l.lastGC) >= 10*time.Second {
			l.gcLocked(now)
		}
		if len(l.buckets) >= l.maxKeys {
			// Still at capacity after GC: evict an arbitrary stale entry.
			for k := range l.buckets {
				delete(l.buckets, k)
				break
			}
		}
		l.buckets[key] = &tokenBucket{tokens: l.burst - 1, lastSeen: now}
		return true, 0
	}
	elapsed := now.Sub(b.lastSeen).Seconds()
	if elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
		b.lastSeen = now
	}
	if b.tokens >= 1 {
		b.tokens -= 1
		return true, 0
	}
	wait := int(math.Ceil((1 - b.tokens) / l.rate))
	if wait < 1 {
		wait = 1
	}
	return false, wait
}

func (l *ipLimiter) gcLocked(now time.Time) {
	l.lastGC = now
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) > 10*time.Minute {
			delete(l.buckets, k)
		}
	}
}

type loginFailure struct {
	count    int
	until    time.Time
	lastSeen time.Time
}

// loginGuard combines IP rate limiting with per-(IP, username) failure backoff.
type loginGuard struct {
	ip       *ipLimiter
	mu       sync.Mutex
	failures map[string]*loginFailure
	lastGC   time.Time
}

func newLoginGuard() *loginGuard {
	return &loginGuard{
		ip:       newIPLimiter(0.5, 20),
		failures: make(map[string]*loginFailure),
		lastGC:   time.Now(),
	}
}

func (g *loginGuard) allowIP(ip string, now time.Time) (bool, int) {
	return g.ip.allow(ip, now)
}

func (g *loginGuard) checkLockout(ip, username string, now time.Time) (locked bool, retryAfter int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Sub(g.lastGC) >= 5*time.Minute {
		g.gcLocked(now)
	}
	f := g.failures[ip+"\x00"+username]
	if f == nil || !now.Before(f.until) {
		return false, 0
	}
	wait := int(math.Ceil(f.until.Sub(now).Seconds()))
	if wait < 1 {
		wait = 1
	}
	return true, wait
}

func (g *loginGuard) recordFailure(ip, username string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	const maxFailureKeys = 10000
	key := ip + "\x00" + username
	f := g.failures[key]
	if f == nil {
		if len(g.failures) >= maxFailureKeys && now.Sub(g.lastGC) >= 10*time.Second {
			g.gcLocked(now)
		}
		if len(g.failures) >= maxFailureKeys {
			for k := range g.failures {
				delete(g.failures, k)
				break
			}
		}
		f = &loginFailure{}
		g.failures[key] = f
	}
	if now.Sub(f.lastSeen) > 15*time.Minute {
		f.count = 0
	}
	f.count++
	f.lastSeen = now
	if f.count >= 5 {
		shift := min(f.count-5, 8)
		delay := min(time.Duration(2<<shift)*time.Second, 5*time.Minute)
		f.until = now.Add(delay)
	}
}

func (g *loginGuard) recordSuccess(ip, username string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.failures, ip+"\x00"+username)
}

func (g *loginGuard) gcLocked(now time.Time) {
	g.lastGC = now
	for k, f := range g.failures {
		if now.Sub(f.lastSeen) > 15*time.Minute && !now.Before(f.until) {
			delete(g.failures, k)
		}
	}
}

func writeRateLimited(w http.ResponseWriter, retryAfter int) {
	if retryAfter < 1 {
		retryAfter = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	fail(w, http.StatusTooManyRequests, "too many requests")
}
