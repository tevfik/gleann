package gleann

import (
	"fmt"
	"log"
	"sync"
	"time"
)

// defaultEmbedCooldown is how long a search skips an embedder that just failed
// and answers from the lexical index alone, before it tries the embedder again.
const defaultEmbedCooldown = 20 * time.Second

// defaultEmbedTimeout bounds how long one search waits for the query
// embedding. An embedder that does not answer in that time counts as down, so
// a hung or unreachable-by-timeout server costs one wait per cool-down, not
// one per query.
const defaultEmbedTimeout = 3 * time.Second

// embedBreaker is the circuit breaker in front of the query embedder of one
// searcher (so of one loaded index). When the embedding server is down every
// query would otherwise wait for the embedder to fail before it falls back to
// BM25. After a failure the breaker opens: for the cool-down the searcher goes
// straight to BM25. When the cool-down is over exactly one query probes the
// embedder (the others keep using BM25 until it answers); a success closes the
// breaker, a failure opens it for another cool-down, and a probe that ends
// without a verdict (the caller gave up, or a request-level error) lets the
// next query probe.
type embedBreaker struct {
	mu       sync.Mutex
	tripped  bool
	probing  bool
	until    time.Time
	lastErr  error
	cooldown time.Duration        // 0 = defaultEmbedCooldown
	now      func() time.Time     // nil = time.Now
	logf     func(string, ...any) // nil = log.Printf
}

func (b *embedBreaker) clock() time.Time {
	if b.now != nil {
		return b.now()
	}
	return time.Now()
}

func (b *embedBreaker) period() time.Duration {
	if b.cooldown > 0 {
		return b.cooldown
	}
	return defaultEmbedCooldown
}

func (b *embedBreaker) log(format string, args ...any) {
	if b.logf != nil {
		b.logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// allow reports whether the embedder may be called, and whether the call is a
// probe after a cool-down. While the breaker is open, or a probe is in
// flight, it returns (false, false).
func (b *embedBreaker) allow() (ok, probe bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.tripped {
		return true, false
	}
	if b.probing || b.clock().Before(b.until) {
		return false, false
	}
	b.probing = true
	return true, true
}

// failure records that the embedder is unavailable and opens the breaker. It
// logs one line per cool-down: the opening failure and each failed probe, not
// the queries that were skipped.
func (b *embedBreaker) failure(err error, probe bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	first := !b.tripped
	b.tripped = true
	b.lastErr = err
	b.until = b.clock().Add(b.period())
	if probe {
		b.probing = false
	}
	if first || probe {
		b.log("⚠  Embedder error (%v); using pure BM25 retrieval for the next %s", err, b.period())
	}
}

// abort ends a call that gave no verdict on the embedder. A probe gives its
// slot back so the next query probes at once.
func (b *embedBreaker) abort(probe bool) {
	if !probe {
		return
	}
	b.mu.Lock()
	b.probing = false
	b.mu.Unlock()
}

// success closes the breaker.
func (b *embedBreaker) success() {
	b.mu.Lock()
	was := b.tripped
	b.tripped = false
	b.probing = false
	b.lastErr = nil
	b.mu.Unlock()
	if was {
		b.log("Embedder is back; hybrid retrieval resumed")
	}
}

// reason describes why searches are lexical while the breaker is open.
func (b *embedBreaker) reason() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return fmt.Sprintf("embedder unavailable (%v); trying it again after a short cool-down", b.lastErr)
}
