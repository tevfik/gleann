package gleann

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"testing"
	"time"
)

type slowTextLogEmbedder struct {
	dim     int
	perText time.Duration
	texts   []string
}

func (e *slowTextLogEmbedder) embedOne(text string) []float32 {
	h := sha256.Sum256([]byte(text))
	vec := make([]float32, e.dim)
	var norm float64
	for j := 0; j < e.dim; j++ {
		off := (j * 2) % (len(h) - 1)
		v := float64(int16(binary.LittleEndian.Uint16(h[off:]))) / 32768.0
		vec[j] = float32(v)
		norm += v * v
	}
	if norm > 0 {
		inv := float32(1.0 / math.Sqrt(norm))
		for j := range vec {
			vec[j] *= inv
		}
	}
	return vec
}

func (e *slowTextLogEmbedder) Compute(ctx context.Context, texts []string) ([][]float32, error) {
	e.texts = append(e.texts, texts...)
	if e.perText > 0 {
		time.Sleep(e.perText * time.Duration(len(texts)))
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = e.embedOne(t)
	}
	return out, nil
}

func (e *slowTextLogEmbedder) ComputeSingle(ctx context.Context, text string) ([]float32, error) {
	return e.embedOne(text), nil
}

func (e *slowTextLogEmbedder) Dimensions() int   { return e.dim }
func (e *slowTextLogEmbedder) ModelName() string { return "test-model" }

func makeLargeDocItems(source string, n int, editedIdx int, editedText string) []Item {
	items := make([]Item, n)
	for i := 0; i < n; i++ {
		txt := fmt.Sprintf("section %03d of %s: deterministic topic payload alpha-%03d beta-%03d", i, source, i, i*7)
		if i == editedIdx {
			txt = editedText
		}
		items[i] = Item{
			Text: txt,
			Metadata: map[string]any{
				"source":      source,
				"chunk_index": i,
			},
		}
	}
	return items
}

// TestChunkLevelVectorReuseMetrics quantifies the embedding and latency savings
// when editing a single chunk inside a large 100-chunk document (both on the
// in-place delta path and on the merge path).
func TestChunkLevelVectorReuseMetrics(t *testing.T) {
	const (
		totalChunks = 100
		editedIdx   = 95
		perTextCost = 2 * time.Millisecond // realistic fast local embedder (~500 chunks/s)
	)
	ctx := context.Background()
	dir := t.TempDir()

	b, _ := newFormat2Builder(t, dir, 16)
	rec := &slowTextLogEmbedder{dim: 16, perText: perTextCost}
	b.embedder = rec

	// Initial build: 100 chunks in large.md + 2 chunks in other.md.
	initial := makeLargeDocItems("large.md", totalChunks, -1, "")
	initial = append(initial,
		Item{Text: "other file paragraph one", Metadata: map[string]any{"source": "other.md", "chunk_index": 0}},
		Item{Text: "other file paragraph two", Metadata: map[string]any{"source": "other.md", "chunk_index": 1}},
	)
	buildStart := time.Now()
	if err := b.Build(ctx, "idx", initial); err != nil {
		t.Fatalf("Build: %v", err)
	}
	buildElapsed := time.Since(buildStart)

	// Allow delta path without immediate merge on 100-item update.
	b.limits = incrementalLimits{deltaMin: 500, deltaShare: 1.0, deadShare: 1.0, deadSharePruned: 1.0}

	// ── Case 1: Edit 1 of 100 chunks on delta (UpdateInPlace) path ──
	rec.texts = nil
	editedText := "section 095 of large.md: UPDATED implementation details gamma-999"
	updated := makeLargeDocItems("large.md", totalChunks, editedIdx, editedText)
	st, err := b.UpdateIndexWithStats(ctx, "idx", updated, nil)
	if err != nil {
		t.Fatalf("UpdateIndexWithStats (in-place): %v", err)
	}
	if st.Mode != UpdateInPlace {
		t.Fatalf("Mode = %v, want UpdateInPlace", st.Mode)
	}
	if st.Embedded != 1 || len(rec.texts) != 1 || st.Reused != totalChunks-1 {
		t.Fatalf("in-place reuse mismatch: Embedded=%d Reused=%d rec=%d, want Embedded=1 Reused=%d",
			st.Embedded, st.Reused, len(rec.texts), totalChunks-1)
	}
	t.Logf("IN-PLACE 1/100 EDIT | baseline_est=%v (100 embeds) | chunk_reuse=%v (%d embed, %d reused, %.1f%% saved) | initial_build=%v",
		perTextCost*totalChunks, st.Elapsed.Round(time.Millisecond), st.Embedded, st.Reused,
		100.0*float64(st.Reused)/float64(totalChunks), buildElapsed.Round(time.Millisecond))

	// Verify both edited and untouched chunks are retrievable and index is healthy.
	assertSelfRetrieval(t, dir, rec, []string{
		editedText,
		updated[0].Text,
		updated[50].Text,
		"other file paragraph one",
	})
	f2Healthy(t, dir)

	// ── Case 2: Touch file with 0 chunk text changes -> 0 embeddings ──
	rec.texts = nil
	stTouch, err := b.UpdateIndexWithStats(ctx, "idx", updated, nil)
	if err != nil {
		t.Fatalf("UpdateIndexWithStats (zero-diff touch): %v", err)
	}
	if stTouch.Embedded != 0 || len(rec.texts) != 0 || stTouch.Reused != totalChunks {
		t.Fatalf("zero-diff touch: Embedded=%d Reused=%d rec=%d, want 0 / %d / 0",
			stTouch.Embedded, stTouch.Reused, len(rec.texts), totalChunks)
	}
	t.Logf("ZERO-DIFF TOUCH     | elapsed=%v (%d embeds, %d reused, 100.0%% saved)",
		stTouch.Elapsed.Round(time.Millisecond), stTouch.Embedded, stTouch.Reused)

	// ── Case 3: Edit 1 more chunk while forcing UpdateMerge path ──
	b.limits = incrementalLimits{deltaMin: 0, deltaShare: 0, deadShare: 1.0, deadSharePruned: 1.0}
	rec.texts = nil
	editedText2 := "section 095 of large.md: SECOND update delta-888"
	updated2 := makeLargeDocItems("large.md", totalChunks, editedIdx, editedText2)
	stMerge, err := b.UpdateIndexWithStats(ctx, "idx", updated2, nil)
	if err != nil {
		t.Fatalf("UpdateIndexWithStats (merge): %v", err)
	}
	if stMerge.Mode != UpdateMerge {
		t.Fatalf("Mode = %v, want UpdateMerge", stMerge.Mode)
	}
	if stMerge.Embedded != 1 || len(rec.texts) != 1 || stMerge.Reused != totalChunks-1 {
		t.Fatalf("merge reuse mismatch: Embedded=%d Reused=%d rec=%d, want 1 / %d / 1",
			stMerge.Embedded, stMerge.Reused, len(rec.texts), totalChunks-1)
	}
	t.Logf("MERGE 1/100 EDIT    | elapsed=%v (%d embed, %d reused, %.1f%% saved)",
		stMerge.Elapsed.Round(time.Millisecond), stMerge.Embedded, stMerge.Reused,
		100.0*float64(stMerge.Reused)/float64(totalChunks))

	assertSelfRetrieval(t, dir, rec, []string{
		editedText2,
		updated2[10].Text,
		"other file paragraph two",
	})
	f2Healthy(t, dir)
}

type altModelEmbedder struct {
	*testEmbedder
	name string
}

func (n *altModelEmbedder) ModelName() string { return n.name }

// TestChunkLevelVectorReuseSkippedOnModelChange verifies that switching to a
// different embedding model never silently reuses stale vectors.
func TestChunkLevelVectorReuseSkippedOnModelChange(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	b, _, _ := incrBuilder(t, dir)

	// Swap to a different model with a different dimension.
	b.embedder = &altModelEmbedder{testEmbedder: &testEmbedder{dim: 12}, name: "other-embed-model"}
	_, err := b.UpdateIndexWithStats(ctx, "idx", []Item{
		{Text: "apple pie recipe", Metadata: map[string]any{"source": "a.md", "chunk_index": 0}},
	}, nil)
	if err == nil {
		t.Fatal("expected ErrDimensionMismatch when switching embedding model, got nil")
	}
}

func assertSelfRetrieval(t *testing.T, dir string, emb EmbeddingComputer, queries []string) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.IndexDir = dir
	cfg.Backend = "hnsw"
	s := NewSearcher(cfg, emb)
	if err := s.Load(context.Background(), "idx"); err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer s.Close()
	for _, q := range queries {
		res, err := s.Search(context.Background(), q, WithTopK(1))
		if err != nil {
			t.Fatalf("Search(%q): %v", q, err)
		}
		if len(res) == 0 || res[0].Text != q {
			t.Fatalf("self-retrieval of %q returned %+v", q, res)
		}
	}
}
