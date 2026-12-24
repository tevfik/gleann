// Package server — per-IP token-bucket rate limiter middleware.
//
// Algorithm: token bucket.
//   - Each IP gets a bucket of capacity `burst` tokens.
//   - Tokens refill at `rate` tokens/second.
//   - A request consumes 1 token; if the bucket is empty → 429.
//
// Configuration (env vars, read once at startup):
//
//	GLEANN_RATE_LIMIT   — tokens/second sustained (default 60)
//	GLEANN_RATE_BURST   — burst capacity         (default 120)
//	GLEANN_TRUSTED_PROXIES — addresses or networks whose X-Forwarded-For and
//	                      X-Real-IP name the client (default: see clientIP)
//
// Skipped: /health, /metrics (monitoring always allowed) and loopback clients
// (the machine's own agents and scripts; see middleware).
package server

import (
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rateLimiter is a process-global per-IP rate limiter.
var globalRateLimiter = newRateLimiter()

// bucket is a single IP's token bucket state.
type bucket struct {
	tokens   float64
	lastSeen time.Time
}

// rateLimiter holds per-IP buckets and global configuration.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64 // refill rate (tokens/second)
	burst   float64 // maximum bucket capacity

	// cleanup: drop buckets inactive for this long.
	ttl     time.Duration
	cleaned time.Time

	// trusted are the reverse proxies named by GLEANN_TRUSTED_PROXIES; nil
	// when it is not set.
	trusted []*net.IPNet
	// peers limits an address that names clients without being in trusted.
	// The limiter makes it on first use.
	peers     *rateLimiter
	peersOnce sync.Once
}

// unlistedPeerFactor is how many clients' worth of requests an address on the
// private network may send in the name of others when GLEANN_TRUSTED_PROXIES is
// not set: a real proxy keeps working, and a client that makes up a new
// X-Forwarded-For for every request is still limited.
const unlistedPeerFactor = 10

// allowPeer is allow for the address that sent the request, whatever client
// it names.
func (rl *rateLimiter) allowPeer(host string) bool {
	rl.peersOnce.Do(func() {
		rl.peers = &rateLimiter{buckets: map[string]*bucket{}, ttl: rl.ttl, cleaned: time.Now()}
	})
	rl.mu.Lock()
	rate, burst := rl.rate, rl.burst
	rl.mu.Unlock()
	rl.peers.mu.Lock()
	rl.peers.rate, rl.peers.burst = rate*unlistedPeerFactor, burst*unlistedPeerFactor
	rl.peers.mu.Unlock()
	return rl.peers.allow(host)
}

// parseTrustedProxies reads a comma-separated list of addresses and CIDR
// networks. An invalid entry is logged and trusts nobody; the result is not
// nil when the list is set, so a mistake does not fall back to the default.
func parseTrustedProxies(list string) []*net.IPNet {
	if strings.TrimSpace(list) == "" {
		return nil
	}
	nets := []*net.IPNet{}
	for _, e := range splitList(list) {
		if _, n, err := net.ParseCIDR(e); err == nil {
			nets = append(nets, n)
		} else if ip := net.ParseIP(e); ip != nil {
			if v4 := ip.To4(); v4 != nil {
				ip = v4
			}
			nets = append(nets, &net.IPNet{IP: ip, Mask: net.CIDRMask(8*len(ip), 8*len(ip))})
		} else {
			log.Printf("GLEANN_TRUSTED_PROXIES: %q is not an address or a network, skipped", e)
		}
	}
	return nets
}

func newRateLimiter() *rateLimiter {
	rate := 60.0
	burst := 120.0

	if v := os.Getenv("GLEANN_RATE_LIMIT"); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil && n > 0 {
			rate = n
		}
	}
	if v := os.Getenv("GLEANN_RATE_BURST"); v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil && n > 0 {
			burst = n
		}
	}

	return &rateLimiter{
		buckets: make(map[string]*bucket),
		rate:    rate,
		burst:   burst,
		ttl:     10 * time.Minute,
		cleaned: time.Now(),
		trusted: parseTrustedProxies(os.Getenv("GLEANN_TRUSTED_PROXIES")),
	}
}

// applyConfigRates sets the rates from config.json (rate_limit, rate_burst)
// unless GLEANN_RATE_LIMIT / GLEANN_RATE_BURST are set: the environment wins,
// then the config, then the defaults. Zero means "keep".
func (rl *rateLimiter) applyConfigRates(rate, burst int) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rate > 0 && os.Getenv("GLEANN_RATE_LIMIT") == "" {
		rl.rate = float64(rate)
	}
	if burst > 0 && os.Getenv("GLEANN_RATE_BURST") == "" {
		rl.burst = float64(burst)
	}
}

// maxRateBuckets caps the in-memory bucket map so spoofed forwarded IPs cannot
// exhaust server memory.
const maxRateBuckets = 50000

// allow returns true if the request from ip is within the rate limit.
func (rl *rateLimiter) allow(ip string) bool {
	now := time.Now()

	rl.mu.Lock()
	defer rl.mu.Unlock()

	// Periodic GC: remove stale entries every 5 minutes (or when near cap).
	if now.Sub(rl.cleaned) > 5*time.Minute || len(rl.buckets) >= maxRateBuckets {
		for k, b := range rl.buckets {
			if now.Sub(b.lastSeen) > rl.ttl {
				delete(rl.buckets, k)
			}
		}
		rl.cleaned = now
	}

	b, ok := rl.buckets[ip]
	if !ok {
		if len(rl.buckets) >= maxRateBuckets {
			// Evict oldest seen entry to keep memory strictly bounded.
			var oldestKey string
			var oldestTime time.Time
			for k, v := range rl.buckets {
				if oldestKey == "" || v.lastSeen.Before(oldestTime) {
					oldestKey, oldestTime = k, v.lastSeen
				}
			}
			if oldestKey != "" {
				delete(rl.buckets, oldestKey)
			}
		}
		// New IP — start with a full bucket.
		rl.buckets[ip] = &bucket{tokens: rl.burst - 1, lastSeen: now}
		return true
	}

	// Refill tokens based on elapsed time.
	elapsed := now.Sub(b.lastSeen).Seconds()
	b.tokens += elapsed * rl.rate
	if b.tokens > rl.burst {
		b.tokens = rl.burst
	}
	b.lastSeen = now

	if b.tokens < 1 {
		return false // bucket empty
	}
	b.tokens--
	return true
}

// rateLimitMiddleware wraps next with per-IP rate limiting.
// Monitoring paths (/health, /metrics) bypass the limiter.
func rateLimitMiddleware(next http.Handler) http.Handler {
	return globalRateLimiter.middleware(next)
}

// middleware returns an http.Handler that rate-limits requests using this limiter.
// Useful for testing with custom limiter instances.
func (rl *rateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip rate limiting for health/metrics endpoints.
		p := r.URL.Path
		if p == "/health" || p == "/metrics" {
			next.ServeHTTP(w, r)
			return
		}

		ip := clientIP(r, rl.trusted)
		remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			remoteHost = r.RemoteAddr
		}
		// Local clients (MCP agents, the web UI, CLI scripts) are not limited:
		// the limiter protects a server exposed to a network, and throttling
		// the machine's own batch jobs only breaks them. Require the direct
		// peer to also be loopback so non-loopback LAN/Docker clients cannot
		// bypass limiting with a spoofed X-Forwarded-For: 127.0.0.1 header.
		if isLoopbackIP(remoteHost) && isLoopbackIP(ip) {
			next.ServeHTTP(w, r)
			return
		}
		if (rl.trusted == nil && ip != remoteHost && !isLoopbackIP(remoteHost) && !rl.allowPeer(remoteHost)) || !rl.allow(ip) {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, "rate limit exceeded — slow down")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clientIP returns the address a request is counted for. X-Forwarded-For and
// X-Real-IP are read only when the direct peer is a proxy: one of trusted, or,
// when that is nil (GLEANN_TRUSTED_PROXIES not set), a loopback or private
// address. X-Forwarded-For is read from the RIGHT, skipping such hops, because
// a client can put anything on its left.
func clientIP(r *http.Request, trusted []*net.IPNet) string {
	isProxy := isPrivate
	if trusted != nil {
		isProxy = func(addr string) bool {
			host, _, err := net.SplitHostPort(addr)
			if err != nil {
				host = addr
			}
			ip := net.ParseIP(host)
			return ip != nil && slices.ContainsFunc(trusted, func(n *net.IPNet) bool { return n.Contains(ip) })
		}
	}
	if isProxy(r.RemoteAddr) {
		// A proxy may add a header line of its own instead of extending the
		// one the client sent.
		if xff := strings.Join(r.Header.Values("X-Forwarded-For"), ","); xff != "" {
			parts := strings.Split(xff, ",")
			var fallback string
			for i := len(parts) - 1; i >= 0; i-- {
				ip := sanitizeIP(strings.TrimSpace(parts[i]))
				if ip == "" {
					continue
				}
				if fallback == "" {
					fallback = ip
				}
				// Stop at the rightmost hop that is not a proxy.
				if !isProxy(ip) {
					return ip
				}
			}
			if fallback != "" {
				return fallback
			}
		}
		if xri := r.Header.Get("X-Real-IP"); xri != "" {
			if ip := sanitizeIP(xri); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// isLoopbackIP reports whether ip (no port) is a loopback address.
func isLoopbackIP(ip string) bool {
	parsed := net.ParseIP(ip)
	return parsed != nil && parsed.IsLoopback()
}

// sanitizeIP parses and returns a trimmed IP string, or "" on failure.
func sanitizeIP(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' {
			s = s[i+1:]
			i = -1
		}
	}
	if net.ParseIP(s) == nil {
		return ""
	}
	return s
}

// isPrivate returns true if addr (host:port or host) belongs to a
// loopback or RFC-1918/RFC-4193 private address range.
func isPrivate(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}
