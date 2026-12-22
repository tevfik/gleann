package diskann

import (
	"context"
	"math"
	"testing"
)

func TestDiskANN_Wave4Safety(t *testing.T) {
	// 1. Defaults always yields a PQDim dividing dims.
	for _, dims := range []int{1, 5, 9, 10, 11, 50, 513, 770} {
		var cfg DiskANNConfig
		cfg.Defaults(dims)
		if cfg.PQDim < 1 || dims%cfg.PQDim != 0 {
			t.Errorf("Defaults(%d): PQDim=%d does not divide %d", dims, cfg.PQDim, dims)
		}
	}

	// 2. Failed Load clears stale idx pointer.
	s := &Searcher{idx: &DiskIndex{Dims: 4, NumNodes: 1}}
	if err := s.Load(context.Background(), []byte("corrupt"), IndexMeta{}); err == nil {
		t.Fatal("expected error loading corrupt data")
	}
	if s.idx != nil {
		t.Fatal("expected s.idx == nil after failed Load")
	}

	// 3. findMedoid handles NaN without returning -1 or panicking in Build.
	g := NewVamanaGraph(2, 4, 8, 1.2, L2DistanceSquared)
	g.Build([][]float32{{float32(math.NaN()), 0}, {1, 2}})
	if m := g.findMedoid(); m < 0 || m >= 2 {
		t.Fatalf("findMedoid returned invalid ID %d", m)
	}

	// 4. Negative topK returns nil cleanly.
	if got := g.Search([]float32{0, 0}, -1, 4); got != nil {
		t.Fatalf("Search(topK=-1) = %v, want nil", got)
	}

	// 5. Build rejects mismatched dimensions.
	b := &Builder{}
	if _, err := b.Build(context.Background(), [][]float32{{1, 2, 3, 4}, {1, 2}}); err == nil {
		t.Fatal("expected error for mismatched embedding dimensions")
	}
}
