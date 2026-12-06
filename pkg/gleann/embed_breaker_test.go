package gleann

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type breakerClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *breakerClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *breakerClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newTestBreaker(cool time.Duration) (*embedBreaker, *breakerClock, *[]string) {
	clk := &breakerClock{t: time.Unix(1000, 0)}
	var logs []string
	b := &embedBreaker{cooldown: cool, now: clk.now, logf: func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }}
	return b, clk, &logs
}

func TestEmbedBreaker_OpensProbesAndCloses(t *testing.T) {
	b, clk, logs := newTestBreaker(10 * time.Second)

	if ok, probe := b.allow(); !ok || probe {
		t.Fatalf("fresh breaker allow = %v,%v; want true,false", ok, probe)
	}

	b.failure(errors.New("connection refused"), false)
	if !strings.Contains(b.reason(), "connection refused") {
		t.Fatalf("reason = %q", b.reason())
	}
	if ok, _ := b.allow(); ok {
		t.Fatal("open breaker lets the embedder through")
	}

	clk.advance(9 * time.Second)
	if ok, _ := b.allow(); ok {
		t.Fatal("breaker allowed before the cool-down was over")
	}

	clk.advance(2 * time.Second)
	ok, probe := b.allow()
	if !ok || !probe {
		t.Fatalf("after the cool-down allow = %v,%v; want a probe", ok, probe)
	}
	// While the probe runs, other queries stay on BM25.
	if ok, _ := b.allow(); ok {
		t.Fatal("a second caller was let through during the probe")
	}

	// A failed probe opens it for another cool-down.
	b.failure(errors.New("still down"), true)
	if ok, _ := b.allow(); ok {
		t.Fatal("breaker closed after a failed probe")
	}
	clk.advance(11 * time.Second)
	if ok, probe := b.allow(); !ok || !probe {
		t.Fatalf("second probe allow = %v,%v", ok, probe)
	}
	b.success()
	if ok, probe := b.allow(); !ok || probe {
		t.Fatalf("closed breaker allow = %v,%v", ok, probe)
	}

	// One log line per cool-down (first failure, failed probe) plus recovery;
	// the skipped queries logged nothing.
	if len(*logs) != 3 {
		t.Fatalf("logged %d lines, want 3: %q", len(*logs), *logs)
	}
}

func TestEmbedBreaker_ConcurrentFailuresLogOnce(t *testing.T) {
	b, _, logs := newTestBreaker(time.Second)
	b.failure(errors.New("down"), false)
	b.failure(errors.New("down"), false)
	b.failure(errors.New("down"), false)
	if len(*logs) != 1 {
		t.Fatalf("logged %d lines for failures inside one cool-down, want 1", len(*logs))
	}
}

func TestEmbedBreaker_AbortedProbeReleasesTheSlot(t *testing.T) {
	b, clk, _ := newTestBreaker(10 * time.Second)
	b.failure(errors.New("down"), false)
	clk.advance(11 * time.Second)
	if ok, probe := b.allow(); !ok || !probe {
		t.Fatal("no probe after the cool-down")
	}
	// A second query during the probe is not let through, however long it runs.
	clk.advance(time.Hour)
	if ok, _ := b.allow(); ok {
		t.Fatal("a second probe started while one was in flight")
	}
	// The probe ends without a verdict (caller gave up): the next query probes.
	b.abort(true)
	if ok, probe := b.allow(); !ok || !probe {
		t.Fatalf("after an aborted probe allow = %v,%v; want a new probe at once", ok, probe)
	}
}

// scriptedEmbedder answers every query with its current result and counts calls.
type scriptedEmbedder struct {
	covEmbedder
	mu    sync.Mutex
	calls int
	err   error // returned while set
	block bool  // wait for the context instead of answering
}

func (e *scriptedEmbedder) ComputeSingle(ctx context.Context, text string) ([]float32, error) {
	e.mu.Lock()
	e.calls++
	err, block := e.err, e.block
	e.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	return e.covEmbedder.ComputeSingle(ctx, text)
}

func (e *scriptedEmbedder) set(err error, block bool) {
	e.mu.Lock()
	e.err, e.block = err, block
	e.mu.Unlock()
}

func (e *scriptedEmbedder) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

var errRefused = errors.New("dial tcp 127.0.0.1:1: connect: connection refused")

// loadBreakerSearcher builds a small hybrid index and loads it with emb and a
// breaker on a fake clock.
func loadBreakerSearcher(t *testing.T, emb EmbeddingComputer) (*LeannSearcher, *breakerClock, *[]string) {
	t.Helper()
	dir := t.TempDir()
	b, _ := newFormat2Builder(t, dir, 8)
	ctx := context.Background()
	if err := b.Build(ctx, "idx", lexicalItems()); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
	if err := s.Load(ctx, "idx"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	clk := &breakerClock{t: time.Unix(1000, 0)}
	logs := &[]string{}
	s.embBreaker = embedBreaker{cooldown: 10 * time.Second, now: clk.now, logf: func(f string, a ...any) { *logs = append(*logs, fmt.Sprintf(f, a...)) }}
	return s, clk, logs
}

func statusSearch(t *testing.T, s *LeannSearcher, want int, opts ...SearchOption) SearchStatus {
	t.Helper()
	var st SearchStatus
	rs, err := s.Search(context.Background(), "tokio", append([]SearchOption{WithTopK(3), WithHybridAlpha(0.5), WithSearchStatus(&st)}, opts...)...)
	if err != nil || len(rs) != want {
		t.Fatalf("search = %d results (%v), want %d", len(rs), err, want)
	}
	return st
}

func TestSearch_BreakerSkipsFailedEmbedderAndRecovers(t *testing.T) {
	emb := &scriptedEmbedder{covEmbedder: covEmbedder{dim: 8}, err: errRefused}
	s, clk, logs := loadBreakerSearcher(t, emb)

	// The query that trips the breaker already reports that it is lexical.
	if st := statusSearch(t, s, 1); !st.Lexical || !strings.Contains(st.Reason, "connection refused") {
		t.Fatalf("tripping search status = %+v", st)
	}
	if emb.count() != 1 {
		t.Fatalf("embedder called %d times, want 1", emb.count())
	}
	for i := 0; i < 5; i++ { // breaker open: no embedder call, still reported
		if st := statusSearch(t, s, 1); !st.Lexical || !strings.Contains(st.Reason, "embedder unavailable") {
			t.Fatalf("open-state status = %+v", st)
		}
	}
	if emb.count() != 1 {
		t.Fatalf("embedder called %d times while the breaker was open", emb.count())
	}
	if len(*logs) != 1 {
		t.Fatalf("logged %d lines for 6 degraded queries, want 1: %q", len(*logs), *logs)
	}

	// Cool-down over, server back: the probe succeeds, and this reply is not degraded.
	clk.advance(11 * time.Second)
	emb.set(nil, false)
	if st := statusSearch(t, s, 3); st.Lexical {
		t.Fatalf("the reply after recovery is still marked lexical: %+v", st)
	}
	if emb.count() != 2 {
		t.Fatalf("embedder called %d times, want a probe (2)", emb.count())
	}
	if st := statusSearch(t, s, 3); st.Lexical || emb.count() != 3 {
		t.Fatalf("after recovery: status %+v, calls %d", st, emb.count())
	}
}

// A request-level error (400, bad key, unknown model) falls back for that
// search only: it must not take every other query of the index to BM25.
func TestSearch_RequestErrorDoesNotTripBreaker(t *testing.T) {
	emb := &scriptedEmbedder{covEmbedder: covEmbedder{dim: 8}, err: errors.New("POST http://127.0.0.1:45003/v1/embeddings returned 400: input invalid")}
	s, _, _ := loadBreakerSearcher(t, emb)
	if st := statusSearch(t, s, 1); !st.Lexical {
		t.Fatalf("the failed query itself should be lexical: %+v", st)
	}
	emb.set(nil, false)
	if st := statusSearch(t, s, 3); st.Lexical {
		t.Fatalf("a 400 for one query degraded the next good query: %+v", st)
	}
	// A server error does trip it.
	emb.set(errors.New("POST http://x returned 503: loading"), false)
	statusSearch(t, s, 1)
	emb.set(nil, false)
	if st := statusSearch(t, s, 1); !st.Lexical {
		t.Fatalf("a 503 should open the breaker: %+v", st)
	}
}

// A dimension mismatch is the caller's configuration problem, not an outage.
func TestSearch_DimensionMismatchDoesNotTripBreaker(t *testing.T) {
	emb := &scriptedEmbedder{covEmbedder: covEmbedder{dim: 8}}
	s, _, _ := loadBreakerSearcher(t, emb)
	s.meta.Dimensions = 5 // the index claims another size than the embedder returns
	if _, err := s.Search(context.Background(), "tokio", WithTopK(3), WithHybridAlpha(0.5)); err == nil {
		t.Fatal("dimension mismatch did not error")
	}
	if ok, _ := s.embBreaker.allow(); !ok || s.embBreaker.tripped {
		t.Fatal("dimension mismatch opened the breaker")
	}
}

// A hung embedder counts as down once the per-query deadline passes, although
// the caller's own deadline is much longer.
func TestSearch_HungEmbedderTripsAtEmbedDeadline(t *testing.T) {
	emb := &scriptedEmbedder{covEmbedder: covEmbedder{dim: 8}, block: true}
	s, clk, _ := loadBreakerSearcher(t, emb)
	s.embedTimeout = 30 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var st SearchStatus
	start := time.Now()
	rs, err := s.Search(ctx, "tokio", WithTopK(3), WithHybridAlpha(0.5), WithSearchStatus(&st))
	if err != nil || len(rs) != 1 || !st.Lexical {
		t.Fatalf("hung embedder: %d results, err %v, status %+v", len(rs), err, st)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("search waited %v for a hung embedder", time.Since(start))
	}
	if emb.count() != 1 {
		t.Fatalf("calls = %d", emb.count())
	}
	if st := statusSearch(t, s, 1); !st.Lexical || emb.count() != 1 {
		t.Fatalf("breaker did not open after the deadline: %+v, calls %d", st, emb.count())
	}
	_ = clk
}

// A caller that gives up first says nothing about the embedder, and a probe it
// cancels does not cost a cool-down.
func TestSearch_CallerCancelDoesNotTripAndFreesProbe(t *testing.T) {
	emb := &scriptedEmbedder{covEmbedder: covEmbedder{dim: 8}, block: true}
	s, clk, _ := loadBreakerSearcher(t, emb)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, _ = s.Search(ctx, "tokio", WithTopK(3), WithHybridAlpha(0.5))
	if s.embBreaker.tripped {
		t.Fatal("a caller deadline opened the breaker")
	}

	// Trip it for real, then cancel the probe.
	emb.set(errRefused, false)
	statusSearch(t, s, 1)
	clk.advance(11 * time.Second)
	emb.set(nil, true)
	pctx, pcancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer pcancel()
	_, _ = s.Search(pctx, "tokio", WithTopK(3), WithHybridAlpha(0.5))
	// No clock advance: the aborted probe handed its slot back.
	emb.set(nil, false)
	if st := statusSearch(t, s, 3); st.Lexical {
		t.Fatalf("the query after a cancelled probe did not probe: %+v", st)
	}
}

// Degraded search keeps the one-per-file stage of the lexical path.
func TestSearch_DegradedKeepsOnePerFile(t *testing.T) {
	emb := &scriptedEmbedder{covEmbedder: covEmbedder{dim: 8}, err: errRefused}
	s, _, _ := loadBreakerSearcher(t, emb)
	rs, err := s.Search(context.Background(), "channels", WithTopK(5), WithHybridAlpha(0.5), WithOnePerFile(true))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[any]bool{}
	for _, r := range rs {
		src := r.Metadata["source"]
		if seen[src] {
			t.Fatalf("two results from %v with one_per_file: %+v", src, rs)
		}
		seen[src] = true
	}
}
