package gleann

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestCompactVectorsZeroReembedAndConcurrentSearch measures:
//  1. 0 embedder calls (offline NewBuilder(cfg, nil)) vs full re-embed Compact,
//  2. reclamation of dead slots + merging of delta entries to 0,
//  3. continuous non-blocking concurrent LeannSearcher.Search execution (p50/p99
//     latency and 0 user-visible errors, swapping the reader handle on
//     ErrIndexChanged just as the HTTP and MCP searcher pools do) while
//     compaction runs.
func TestCompactVectorsZeroReembedAndConcurrentSearch(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	b, _ := newFormat2Builder(t, dir, 32)
	// Raise auto-compaction thresholds so deletes and edits accumulate in delta
	// + dead slots until we trigger CompactVectors explicitly.
	b.limits = incrementalLimits{
		deltaMin:        10000,
		deltaShare:      10.0,
		deadMin:         10000,
		deadShare:       10.0,
		deadSharePruned: 10.0,
	}
	emb := &slowTextLogEmbedder{dim: 32}
	b.embedder = emb

	// Build a 400-passage index across 40 source files (10 passages each).
	const numSources = 40
	const chunksPerSource = 10
	initial := make([]Item, 0, numSources*chunksPerSource)
	for s := 0; s < numSources; s++ {
		src := fmt.Sprintf("module_%02d.go", s)
		initial = append(initial, makeLargeDocItems(src, chunksPerSource, -1, "")...)
	}
	if err := b.Build(ctx, "idx", initial); err != nil {
		t.Fatalf("Build: %v", err)
	}

	// Fragment the index: delete 10 sources (100 dead slots) and edit 4 sources
	// (40 more dead slots + 40 delta entries).
	removeSrcs := make([]string, 10)
	for s := 0; s < 10; s++ {
		removeSrcs[s] = fmt.Sprintf("module_%02d.go", s)
	}
	var updatedItems []Item
	for s := 10; s < 14; s++ {
		src := fmt.Sprintf("module_%02d.go", s)
		updatedItems = append(updatedItems, makeLargeDocItems(src, chunksPerSource, 0,
			fmt.Sprintf("updated header in %s with fresh vector payload", src))...)
	}
	stUpd, err := b.UpdateIndexWithStats(ctx, "idx", updatedItems, removeSrcs)
	if err != nil {
		t.Fatalf("UpdateIndexWithStats: %v", err)
	}
	if stUpd.Mode != UpdateInPlace {
		t.Fatalf("expected UpdateInPlace fragmentation setup, got %v", stUpd.Mode)
	}

	fragBefore, err := InspectVectorFragmentation(ctx, dir, "idx")
	if err != nil {
		t.Fatalf("InspectVectorFragmentation before: %v", err)
	}
	if !fragBefore.NeedsCompact || fragBefore.DeadSlots != 140 || fragBefore.DeltaEntries != 40 || fragBefore.LivePassages != 300 {
		t.Fatalf("unexpected pre-compaction fragmentation: %+v", fragBefore)
	}

	// Reference-counted searcher holder matching internal/server & internal/mcp:
	// concurrent readers share the active LeannSearcher without locking, and on
	// ErrIndexChanged (when the atomic main-file rename bumps main generation)
	// swap in a freshly loaded searcher and retry transparently.
	initialSearcher := NewSearcher(b.config, emb)
	if err := initialSearcher.Load(ctx, "idx"); err != nil {
		t.Fatalf("searcher.Load: %v", err)
	}
	var (
		activeSearcher atomic.Pointer[LeannSearcher]
		reloadMu       sync.Mutex
		retired        []*LeannSearcher
	)
	activeSearcher.Store(initialSearcher)
	defer func() {
		if cur := activeSearcher.Load(); cur != nil {
			_ = cur.Close()
		}
		for _, old := range retired {
			_ = old.Close()
		}
	}()

	reloadIfReplaced := func(stale *LeannSearcher) (*LeannSearcher, error) {
		reloadMu.Lock()
		defer reloadMu.Unlock()
		if cur := activeSearcher.Load(); cur != stale {
			return cur, nil
		}
		fresh := NewSearcher(b.config, emb)
		if lErr := fresh.Load(ctx, "idx"); lErr != nil {
			return nil, lErr
		}
		activeSearcher.Store(fresh)
		retired = append(retired, stale)
		return fresh, nil
	}

	var (
		stopReaders atomic.Bool
		searchCount atomic.Int64
		reloadCount atomic.Int64
		errCount    atomic.Int64
		latMu       sync.Mutex
		latencies   []time.Duration
		firstErr    error
		errOnce     sync.Once
		wg          sync.WaitGroup
	)

	const numReaders = 8
	for r := 0; r < numReaders; r++ {
		wg.Add(1)
		query := fmt.Sprintf("deterministic topic payload alpha-%03d", (r+15)%chunksPerSource)
		go func(q string) {
			defer wg.Done()
			for !stopReaders.Load() {
				qStart := time.Now()
				s := activeSearcher.Load()
				res, sErr := s.Search(ctx, q, WithTopK(5))
				if errors.Is(sErr, ErrIndexChanged) {
					reloadCount.Add(1)
					fresh, rErr := reloadIfReplaced(s)
					if rErr != nil {
						sErr = rErr
					} else {
						res, sErr = fresh.Search(ctx, q, WithTopK(5))
					}
				}
				elapsed := time.Since(qStart)
				if sErr != nil || len(res) == 0 {
					errCount.Add(1)
					errOnce.Do(func() {
						if sErr != nil {
							firstErr = sErr
						} else {
							firstErr = errors.New("empty search results during compaction")
						}
					})
					return
				}
				searchCount.Add(1)
				latMu.Lock()
				latencies = append(latencies, elapsed)
				latMu.Unlock()
			}
		}(query)
	}

	// Ensure readers are actively in flight before starting compaction.
	deadline := time.Now().Add(2 * time.Second)
	for searchCount.Load() < 32 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	// Run CompactVectors with a nil embedder to prove 0 embedder dependency.
	offlineBuilder, err := NewBuilder(b.config, nil)
	if err != nil {
		stopReaders.Store(true)
		wg.Wait()
		t.Fatalf("NewBuilder(nil): %v", err)
	}
	compactStart := time.Now()
	stCompact, err := offlineBuilder.CompactVectors(ctx, "idx")
	compactDur := time.Since(compactStart)

	// Ensure readers also run against the compacted generation.
	if cur := activeSearcher.Load(); cur != nil {
		if ch, cErr := cur.Change(ctx); cErr == nil && ch == IndexFullReload {
			_, _ = reloadIfReplaced(cur)
		}
	}
	postTarget := searchCount.Load() + 32
	deadline = time.Now().Add(2 * time.Second)
	for searchCount.Load() < postTarget && errCount.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	stopReaders.Store(true)
	wg.Wait()

	if err != nil {
		t.Fatalf("CompactVectors failed: %v", err)
	}
	if errCount.Load() != 0 {
		t.Fatalf("concurrent Search had %d error(s), first: %v", errCount.Load(), firstErr)
	}
	if stCompact.Mode != UpdateMerge {
		t.Fatalf("Mode = %v, want UpdateMerge", stCompact.Mode)
	}
	if stCompact.Embedded != 0 {
		t.Fatalf("Embedded = %d, want 0", stCompact.Embedded)
	}
	if stCompact.Reused != 300 || stCompact.Passages != 300 || stCompact.Removed != 140 {
		t.Fatalf("unexpected CompactVectors stats: %+v", stCompact)
	}

	fragAfter, err := InspectVectorFragmentation(ctx, dir, "idx")
	if err != nil {
		t.Fatalf("InspectVectorFragmentation after: %v", err)
	}
	if fragAfter.NeedsCompact || fragAfter.DeadSlots != 0 || fragAfter.DeltaEntries != 0 || fragAfter.VectorSlots != 300 {
		t.Fatalf("unexpected post-compaction fragmentation: %+v", fragAfter)
	}

	// Second call on an already-compact index is a fast noop.
	stNoop, err := offlineBuilder.CompactVectors(ctx, "idx")
	if err != nil {
		t.Fatalf("second CompactVectors: %v", err)
	}
	if stNoop.Mode != UpdateNoop || stNoop.Embedded != 0 {
		t.Fatalf("expected UpdateNoop on compact index, got %+v", stNoop)
	}

	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	var p50, p99 time.Duration
	if n := len(latencies); n > 0 {
		p50 = latencies[n/2]
		p99 = latencies[(n*99)/100]
	}
	t.Logf("CompactVectors metrics: passages=%d reused=%d reclaimed_dead_slots=%d embedded=%d compact_time=%s concurrent_searches=%d transparent_reloads=%d search_p50=%s search_p99=%s errors=%d",
		stCompact.Passages, stCompact.Reused, stCompact.Removed, stCompact.Embedded,
		compactDur.Round(100*time.Microsecond), searchCount.Load(), reloadCount.Load(),
		p50.Round(10*time.Microsecond), p99.Round(10*time.Microsecond), errCount.Load())
}

type noExtractFactory struct{ inner BackendFactory }
type noExtractSearcher struct{ inner BackendSearcher }

func (f *noExtractFactory) Name() string                       { return "noextract-test" }
func (f *noExtractFactory) NewBuilder(c Config) BackendBuilder { return f.inner.NewBuilder(c) }
func (f *noExtractFactory) NewSearcher(c Config) BackendSearcher {
	return &noExtractSearcher{inner: f.inner.NewSearcher(c)}
}

func (s *noExtractSearcher) Load(ctx context.Context, d []byte, m IndexMeta) error {
	return s.inner.Load(ctx, d, m)
}
func (s *noExtractSearcher) Search(ctx context.Context, q []float32, k int) ([]int64, []float32, error) {
	return s.inner.Search(ctx, q, k)
}
func (s *noExtractSearcher) SearchWithRecompute(ctx context.Context, q []float32, k int, r EmbeddingRecomputer) ([]int64, []float32, error) {
	return s.inner.SearchWithRecompute(ctx, q, k, r)
}
func (s *noExtractSearcher) Close() error { return s.inner.Close() }

var registerNoExtractOnce sync.Once

func TestCompactVectorsNotExtractableReturnsErrVectorsNotStored(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	initTestHNSW()
	registerNoExtractOnce.Do(func() {
		h, _ := GetBackend("hnsw")
		RegisterBackend(&noExtractFactory{inner: h})
	})

	b, err := NewBuilder(Config{IndexDir: dir, Backend: "noextract-test"}, &slowTextLogEmbedder{dim: 16})
	if err != nil {
		t.Fatal(err)
	}
	b.limits = incrementalLimits{deltaMin: 1000, deltaShare: 10, deadMin: 1000, deadShare: 10, deadSharePruned: 10}

	items := append(makeLargeDocItems("a.go", 4, -1, ""), makeLargeDocItems("b.go", 4, -1, "")...)
	if err := b.Build(ctx, "pruned", items); err != nil {
		t.Fatal(err)
	}
	if _, err := b.UpdateIndexWithStats(ctx, "pruned", nil, []string{"a.go"}); err != nil {
		t.Fatal(err)
	}

	offline, err := NewBuilder(b.config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := offline.CompactVectors(ctx, "pruned"); !errors.Is(err, ErrVectorsNotStored) {
		t.Fatalf("CompactVectors on non-extractable backend: got %v, want ErrVectorsNotStored", err)
	}

	// Missing main vector file also reports ErrVectorsNotStored.
	_ = os.Remove(filepath.Join(dir, "pruned", "pruned.index"))
	if _, err := offline.CompactVectors(ctx, "pruned"); !errors.Is(err, ErrVectorsNotStored) {
		t.Fatalf("CompactVectors on missing main file: got %v, want ErrVectorsNotStored", err)
	}
}
