package hnsw

import (
	"bytes"
	"context"
	"math/rand"
	"slices"
	"testing"
)

func csrBytes(t *testing.T, g *Graph) []byte {
	t.Helper()
	csr := ConvertToCSR(g)
	PruneEmbeddings(g, csr, 1)
	var buf bytes.Buffer
	if _, err := csr.WriteTo(&buf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The number of goroutines must not show in the index file, for every metric
// and also when the vectors are added to a graph that exists.
func TestInsertAllDoesNotDependOnWorkers(t *testing.T) {
	vecs := clustered(1500, 24, 5)
	for name, f := range map[string]DistanceFunc{
		"l2": L2DistanceSquared, "cosine": CosineDistance, "ip": InnerProductDistance,
		"custom": func(a, b []float32) float32 { return 2 * L2DistanceSquared(a, b) },
	} {
		var want []byte
		for _, workers := range []int{1, 2, 7, 16} {
			g := NewGraphWithOptions(8, 40, 24, f, true)
			for _, part := range [][2]int{{0, 1000}, {1000, 1500}} {
				if err := g.insertAll(context.Background(), int64(part[0]), vecs[part[0]:part[1]], workers); err != nil {
					t.Fatal(err)
				}
			}
			got := csrBytes(t, g)
			if want == nil {
				want = got
			} else if !bytes.Equal(got, want) {
				t.Fatalf("%s: %d workers give another index than 1", name, workers)
			}
		}
	}
}

// The structure a batch leaves: every node there, lists within their limits,
// no link to itself or twice to the same node, kept distances in step.
func TestInsertAllLinks(t *testing.T) {
	vecs := clustered(2000, 16, 6)
	g := NewGraphWithOptions(8, 40, 16, nil, true)
	if err := g.InsertAll(context.Background(), 100, vecs); err != nil {
		t.Fatal(err)
	}
	if g.Size() != 2000 {
		t.Fatalf("size %d", g.Size())
	}
	for id, n := range g.nodes.all() {
		for level, list := range n.Neighbors {
			if len(list) == 0 && level == 0 || len(list) > g.levelMax(level) {
				t.Fatalf("node %d level %d has %d links", id, level, len(list))
			}
			for i, other := range list {
				o := g.nodes.get(other)
				if other == id || o == nil || o.Level < level || slices.Contains(list[:i], other) {
					t.Fatalf("node %d level %d: bad link to %d", id, level, other)
				}
				if d := g.nodeNodeDist(n, o); d != n.nbrDist[level][i] {
					t.Fatalf("node %d level %d: kept distance %v, want %v", id, level, n.nbrDist[level][i], d)
				}
			}
		}
	}
}

func graphRecall(g *Graph, vecs, queries [][]float32, ef int) float64 {
	hits := 0
	for _, q := range queries {
		exact := make([]Candidate, len(vecs))
		for i, v := range vecs {
			exact[i] = Candidate{ID: int64(i), Distance: g.distFunc(q, v)}
		}
		slices.SortFunc(exact, byDistance)
		for _, c := range g.Search(q, 10, ef) {
			for _, e := range exact[:10] {
				if e.ID == c.ID {
					hits++
				}
			}
		}
	}
	return float64(hits) / float64(10*len(queries))
}

// Placing nodes in batches must not cost recall against one at a time.
func TestInsertAllKeepsRecall(t *testing.T) {
	const dims = 32
	vecs := clustered(5000, dims, 7)
	r := rand.New(rand.NewSource(8))
	queries := make([][]float32, 200)
	for i := range queries {
		queries[i] = randVec(r, dims)
		for j, x := range vecs[r.Intn(len(vecs))] {
			queries[i][j] = x + 0.5*queries[i][j]
		}
	}
	one, all := NewGraph(8, 60, dims), NewGraph(8, 60, dims)
	for i, v := range vecs {
		one.Insert(int64(i), v)
	}
	if err := all.InsertAll(context.Background(), 0, vecs); err != nil {
		t.Fatal(err)
	}
	a, b := graphRecall(one, vecs, queries, 30), graphRecall(all, vecs, queries, 30)
	t.Logf("recall@10: one at a time %.4f, batches %.4f", a, b)
	if b < a-0.01 {
		t.Fatalf("recall@10 %.4f in batches, %.4f one at a time", b, a)
	}
}

// An ID that is there already is replaced, as by Insert.
func TestInsertAllReplaces(t *testing.T) {
	vecs := clustered(600, 16, 9)
	g := NewGraph(8, 40, 16)
	for range 2 {
		if err := g.InsertAll(context.Background(), 0, vecs[:300]); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.InsertAll(context.Background(), 200, vecs[300:]); err != nil {
		t.Fatal(err)
	}
	if g.Size() != 500 {
		t.Fatalf("size %d, want 500", g.Size())
	}
	if got := g.Search(vecs[350], 1, 100); got[0].ID != 250 || got[0].Distance != 0 {
		t.Fatalf("nearest to the new vector of 250: %+v", got[0])
	}
}

func TestInsertAllStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g := NewGraph(8, 40, 16)
	if err := g.InsertAll(ctx, 0, clustered(600, 16, 10)); err != context.Canceled {
		t.Fatalf("error %v, want %v", err, context.Canceled)
	}
}
