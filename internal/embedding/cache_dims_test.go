package embedding

import (
	"context"
	"errors"
	"testing"
)

// lateDimEmbedder reports its vector size only after a request, as the HTTP
// providers do.
type lateDimEmbedder struct {
	dim, seen int
	down      bool
	texts     int
	probes    int
}

func (e *lateDimEmbedder) Compute(_ context.Context, texts []string) ([][]float32, error) {
	if e.down {
		return nil, errors.New("connection refused")
	}
	out := make([][]float32, len(texts))
	for i := range out {
		out[i] = make([]float32, e.dim)
		out[i][0] = 1
	}
	e.seen = e.dim
	e.texts += len(texts)
	return out, nil
}

func (e *lateDimEmbedder) ComputeSingle(ctx context.Context, text string) ([]float32, error) {
	e.probes++
	v, err := e.Compute(ctx, []string{text})
	if err != nil {
		return nil, err
	}
	return v[0], nil
}
func (e *lateDimEmbedder) Dimensions() int   { return e.seen }
func (e *lateDimEmbedder) ModelName() string { return "same-name" }

func TestCacheDropsVectorsOfAnotherSize(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	texts := []string{"a", "b", "c"}
	if _, err := NewCachedComputer(&lateDimEmbedder{dim: 32}, CacheOptions{Dir: dir}).Compute(ctx, texts); err != nil {
		t.Fatal(err)
	}
	check := func(what string, vecs [][]float32, err error, dim int) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		for i, v := range vecs {
			if len(v) != dim {
				t.Errorf("%s: vector %d has size %d, want %d", what, i, len(v), dim)
			}
		}
	}

	// Same size: served from the cache after one probe, not one per text.
	same := &lateDimEmbedder{dim: 32}
	c := NewCachedComputer(same, CacheOptions{Dir: dir})
	vecs, err := c.Compute(ctx, texts)
	check("same size", vecs, err, 32)
	if hits, _ := c.Stats(); hits != 3 || same.probes != 1 || same.texts != 1 {
		t.Errorf("same size: %d hits, %d probes, %d texts embedded", hits, same.probes, same.texts)
	}

	// The embedder is down: the cache still serves the build.
	vecs, err = NewCachedComputer(&lateDimEmbedder{dim: 48, down: true}, CacheOptions{Dir: dir}).Compute(ctx, texts)
	check("embedder down", vecs, err, 32)

	// Another size, with one new text among the cached ones.
	c = NewCachedComputer(&lateDimEmbedder{dim: 48}, CacheOptions{Dir: dir})
	vecs, err = c.Compute(ctx, append([]string{"new"}, texts...))
	check("another size", vecs, err, 48)
	if hits, _ := c.Stats(); hits != 0 {
		t.Errorf("another size: %d hits", hits)
	}

	// The new vectors replaced the old ones.
	again := &lateDimEmbedder{dim: 48}
	vecs, err = NewCachedComputer(again, CacheOptions{Dir: dir}).Compute(ctx, texts)
	check("replaced", vecs, err, 48)
	if again.texts != 1 {
		t.Errorf("replaced: %d texts embedded, want only the probe", again.texts)
	}
}
