package hnsw

import (
	"context"
	"math/rand"
	"slices"
	"testing"
)

// clustered returns n vectors around n/50 centres, closer to real embeddings
// than uniform noise, in runs of similar vectors as the chunks of a file are.
func clustered(n, dims int, seed int64) [][]float32 {
	r := rand.New(rand.NewSource(seed))
	out := make([][]float32, 0, n)
	for len(out) < n {
		c := randVec(r, dims)
		for j := 0; j < 50 && len(out) < n; j++ {
			v := randVec(r, dims)
			for i := range v {
				v[i] = c[i] + 0.5*v[i]
			}
			out = append(out, v)
		}
	}
	return out
}

// The mapped index must return what the graph in memory returns, for every
// metric and vector type, with dense and sparse IDs, and from data that starts
// at an odd address, where the vectors cannot be read in place.
func TestMmapSearchEqualsGraphSearch(t *testing.T) {
	const dims = 21
	vecs := clustered(1200, dims, 13)
	r := rand.New(rand.NewSource(14))
	for _, metric := range []DistanceMetric{DistanceL2, DistanceCosine, DistanceIP} {
		for _, dtype := range []string{VectorDTypeF32, VectorDTypeF16} {
			for _, step := range []int64{1, 7} {
				g := NewGraphWithOptions(8, 40, dims, GetDistanceFunc(string(metric)), true)
				for i, v := range vecs {
					g.Insert(step*int64(i), v)
				}
				data := serialize(t, g, dtype, 1)
				odd := append(make([]byte, 1, len(data)+1), data...)[1:]
				cfg := DefaultConfig()
				cfg.HNSWConfig.DistanceMetric, cfg.HNSWConfig.EfSearch = metric, 50
				ram := &Searcher{config: cfg}
				if err := ram.Load(context.Background(), data, IndexMeta{}); err != nil {
					t.Fatal(err)
				}
				for name, d := range map[string][]byte{"aligned": data, "odd": odd} {
					mm := &MmapSearcher{config: cfg}
					if err := mm.Load(context.Background(), d, IndexMeta{}); err != nil {
						t.Fatal(err)
					}
					for range 20 {
						q := randVec(r, dims)
						wantIDs, wantDist, _ := ram.Search(context.Background(), q, 10)
						ids, dist, err := mm.Search(context.Background(), q, 10)
						if err != nil || !slices.Equal(ids, wantIDs) || !slices.Equal(dist, wantDist) {
							t.Fatalf("%s %s step %d %s:\n%v %v (%v)\nwant\n%v %v", metric, dtype, step, name, ids, dist, err, wantIDs, wantDist)
						}
					}
				}
			}
		}
	}
}

func TestMmapSearchAllocatesOnlyTheResult(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector changes allocation counts")
	}
	g, r := allocGraph(3000, 32)
	s := &MmapSearcher{config: DefaultConfig()}
	if err := s.Load(context.Background(), serialize(t, g, VectorDTypeF32, 1), IndexMeta{}); err != nil {
		t.Fatal(err)
	}
	q := randVec(r, 32)
	allocs := testing.AllocsPerRun(200, func() { s.Search(context.Background(), q, 10) })
	t.Logf("%.0f allocations per search", allocs)
	if allocs > 10 {
		t.Fatalf("%.0f allocations per search, want at most 10", allocs)
	}
}
