package guard

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

type ipBucket struct {
	tokens   float64
	lastSeen time.Time
}

// IPRateLimiter is a bounded-memory per-IP token-bucket HTTP rate limiter protecting public web & analyze endpoints
// from CPU/DoS floods while capping its own map size (`maxTrackedIPs`) so spoofed-IP floods can never OOM memory.
type IPRateLimiter struct {
	mu            sync.Mutex
	ratePerSec    float64
	burst         float64
	maxTrackedIPs int
	buckets       map[string]*ipBucket
}

// NewIPRateLimiter constructs a bounded per-IP token bucket (e.g. 5 req/sec with burst 15, max 10,000 tracked IPs).
func NewIPRateLimiter(ratePerSec float64, burst int, maxTrackedIPs int) *IPRateLimiter {
	if ratePerSec <= 0 {
		ratePerSec = 5.0
	}
	if burst <= 0 {
		burst = 15
	}
	if maxTrackedIPs <= 0 {
		maxTrackedIPs = 10_000
	}
	return &IPRateLimiter{
		ratePerSec:    ratePerSec,
		burst:         float64(burst),
		maxTrackedIPs: maxTrackedIPs,
		buckets:       make(map[string]*ipBucket),
	}
}

// Allow consumes 1 token for `clientIP` at time `now`, returning false when rate-limited.
func (l *IPRateLimiter) Allow(clientIP string, now time.Time) bool {
	ip := normalizeClientIP(clientIP)
	l.mu.Lock()
	defer l.mu.Unlock()

	b, ok := l.buckets[ip]
	if !ok {
		if len(l.buckets) >= l.maxTrackedIPs {
			l.evictStaleLocked(now)
		}
		l.buckets[ip] = &ipBucket{
			tokens:   l.burst - 1.0,
			lastSeen: now,
		}
		return true
	}

	elapsed := now.Sub(b.lastSeen).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * l.ratePerSec
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
	}
	b.lastSeen = now
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

func (l *IPRateLimiter) evictStaleLocked(now time.Time) {
	cutoff := now.Add(-5 * time.Minute)
	for k, v := range l.buckets {
		if v.lastSeen.Before(cutoff) {
			delete(l.buckets, k)
		}
	}
	// If still full (active spoofed IP attack), evict oldest entry deterministically.
	if len(l.buckets) >= l.maxTrackedIPs {
		var oldestKey string
		var oldestTime time.Time
		for k, v := range l.buckets {
			if oldestKey == "" || v.lastSeen.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.lastSeen
			}
		}
		if oldestKey != "" {
			delete(l.buckets, oldestKey)
		}
	}
}

// ExtractClientIP extracts the immediate remote IP (ignoring spoofable X-Forwarded-For unless trusted proxy strips it).
func ExtractClientIP(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	return normalizeClientIP(r.RemoteAddr)
}

func normalizeClientIP(addr string) string {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return "unknown"
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil && host != "" {
		return host
	}
	return trimmed
}

// VerifySameOriginBrowserPOST defends browser form POSTs against Cross-Site Request Forgery (CSRF)
// using modern Fetch Metadata (`Sec-Fetch-Site`) and `Origin`/`Host` matching.
func VerifySameOriginBrowserPOST(r *http.Request) bool {
	if r == nil {
		return false
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" {
		if sfs != "same-origin" && sfs != "none" {
			return false
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && r.Host != "" {
		// Origin format is "http(s)://<host>"
		afterScheme := origin
		if idx := strings.Index(origin, "://"); idx >= 0 {
			afterScheme = origin[idx+3:]
		}
		if !strings.EqualFold(afterScheme, r.Host) {
			return false
		}
	}
	return true
}
