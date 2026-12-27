package flat

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tevfik/gleann/modules/hnsw"
	"github.com/tevfik/gleann/modules/vecmath"
)

// clustered returns n vectors around n/50 centres, away from the origin, as
// embeddings are.
func clustered(n, dims int, seed int64) [][]float32 {
	r := rand.New(rand.NewSource(seed))
	centre := make([]float32, dims)
	out := make([][]float32, n)
	for i := range out {
		if i%50 == 0 {
			for j := range centre {
				centre[j] = 1 + float32(r.NormFloat64())
			}
		}
		out[i] = make([]float32, dims)
		for j := range out[i] {
			out[i][j] = centre[j] + 0.6*float32(r.NormFloat64())
		}
	}
	return out
}

func build(t *testing.T, vecs [][]float32, o Options) *Index {
	t.Helper()
	file, err := Build(context.Background(), vecs, o)
	if err != nil {
		t.Fatal(err)
	}
	x, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// Every metric, type and awkward number of dimensions, and more vectors than
// one goroutine scans: nearly all of the true neighbours, with their exact
// distances, sorted.
func TestSearchFindsTheNearest(t *testing.T) {
	for _, dims := range []int{24, 64, 100, 384} {
		n := 3000
		if dims == 24 {
			n = 2*scanPart + 777
		}
		vecs := clustered(n, dims, int64(dims))
		queries := clustered(40, dims, int64(dims)) // the first centre again
		for _, metric := range []string{"l2", Cosine, InnerProduct} {
			for _, half := range []bool{false, true} {
				x := build(t, vecs, Options{Metric: metric, Float16: half})
				dist, hits := hnsw.GetDistanceFunc(metric), 0
				for _, q := range queries {
					exact := make([]Candidate, n)
					for i, v := range vecs {
						exact[i] = Candidate{int64(i), dist(q, v)}
					}
					slices.SortFunc(exact, byDistance)
					got, err := x.Search(q, 10)
					if err != nil || len(got) != 10 || !slices.IsSortedFunc(got, byDistance) {
						t.Fatalf("%v %v", got, err)
					}
					for _, c := range got {
						want := float64(dist(q, vecs[c.ID]))
						if math.Abs(float64(c.Distance)-want) > 1e-3*(math.Abs(want)+1) {
							t.Fatalf("%s: distance of %d is %v, want %v", metric, c.ID, c.Distance, want)
						}
						if float64(c.Distance) <= float64(exact[9].Distance)+1e-3*(math.Abs(want)+1) {
							hits++
						}
					}
				}
				if recall := float64(hits) / 400; recall < 0.99 {
					t.Errorf("dims %d %s half=%v: recall@10 %.3f", dims, metric, half, recall)
				}
			}
		}
	}
}

// The loop for processors without SIMD must give the same sums.
func TestDot4LoopMatchesKernel(t *testing.T) {
	if !vecmath.Enabled() {
		t.Skip("no SIMD on this processor")
	}
	r := rand.New(rand.NewSource(1))
	q, codes := make([]int8, 192), make([]byte, 5*96)
	for i := range q {
		q[i] = int8(r.Intn(255) - 127)
	}
	r.Read(codes)
	a, b := make([]int32, 5), make([]int32, 5)
	dot4(a, codes, q)
	vecmath.Dot4(b, codes, q)
	if !slices.Equal(a, b) {
		t.Fatalf("%v and %v", a, b)
	}
}

func TestBuildDoesNotDependOnProcessors(t *testing.T) {
	vecs := clustered(3*buildPart, 40, 2)
	var want []byte
	for _, procs := range []int{1, 7} {
		prev := runtime.GOMAXPROCS(procs)
		file, err := Build(context.Background(), vecs, Options{})
		runtime.GOMAXPROCS(prev)
		if err != nil {
			t.Fatal(err)
		}
		if want != nil && !bytes.Equal(file, want) {
			t.Fatal("another file on more processors")
		}
		want = file
	}
}

func TestSearchComputing(t *testing.T) {
	vecs := clustered(2000, 48, 3)
	full, pruned := build(t, vecs, Options{}), build(t, vecs, Options{Prune: true})
	if pruned.HasVectors() {
		t.Fatal("pruned index has vectors")
	}
	if _, err := pruned.Search(vecs[0], 5); err == nil {
		t.Fatal("a search without vectors must fail")
	}
	if _, err := pruned.Vector(0); err == nil {
		t.Fatal("there is no vector to return")
	}
	asked := 0
	want, _ := full.Search(vecs[70], 6)
	got, err := pruned.SearchComputing(context.Background(), vecs[70], 5, func(_ context.Context, ids []int64) ([][]float32, error) {
		asked += len(ids)
		out := make([][]float32, len(ids))
		for i, id := range ids {
			if id != want[1].ID { // a passage that is gone
				out[i] = vecs[id]
			}
		}
		return out, nil
	})
	if err != nil || asked != rerankWidth(5) {
		t.Fatalf("asked for %d vectors, error %v", asked, err)
	}
	if want = slices.Delete(want, 1, 2); !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestOpenFile(t *testing.T) {
	vecs := clustered(300, 30, 4)
	file, err := Build(context.Background(), vecs, Options{Metric: Cosine})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "x.index")
	if err := os.WriteFile(path, file, 0o600); err != nil {
		t.Fatal(err)
	}
	x, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	odd, err := Open(append(make([]byte, 1), file...)[1:]) // cannot be read in place
	if err != nil {
		t.Fatal(err)
	}
	a, _ := x.Search(vecs[7], 5)
	b, _ := odd.Search(vecs[7], 5)
	if a[0].ID != 7 || !slices.Equal(a, b) {
		t.Fatalf("%v and %v", a, b)
	}
	if v, err := x.Vector(299); err != nil || !slices.Equal(v, vecs[299]) {
		t.Fatalf("%v %v", v, err)
	}
	if _, err := x.Vector(300); err == nil {
		t.Fatal("there is no vector 300")
	}
	if _, err := x.Search(vecs[0][:29], 5); err == nil {
		t.Fatal("a query of another size must fail")
	}
	for range 2 { // closing twice must be harmless
		if err := x.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// A damaged file must give an error, not a crash.
func TestOpenDamaged(t *testing.T) {
	file, err := Build(context.Background(), clustered(20, 10, 5), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 3, headerSize - 1, headerSize, len(file) - 1} {
		if _, err := Open(file[:n]); err == nil {
			t.Errorf("%d bytes opened", n)
		}
	}
	for _, at := range []int{0, 4, 8, 12, 16, 22, 23, 24, 30, 31} {
		bad := slices.Clone(file)
		bad[at] ^= 0xFF
		if _, err := Open(bad); err == nil {
			t.Errorf("opened with byte %d changed", at)
		}
	}
	huge := slices.Clone(file)
	binary.LittleEndian.PutUint64(huge[16:], 1<<40)
	binary.LittleEndian.PutUint64(huge[24:], 1<<20)
	if _, err := Open(huge); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Errorf("error %v", err)
	}
}

func TestOddVectors(t *testing.T) {
	vecs := clustered(200, 16, 6)
	nan := float32(math.NaN())
	vecs[3] = make([]float32, 16) // no length
	vecs[4] = slices.Repeat([]float32{nan}, 16)
	vecs[5][2] = float32(math.Inf(1))
	for i := range vecs {
		if i != 4 {
			vecs[i][9] = 0.25 // a dimension that says nothing
		}
	}
	for _, metric := range []string{"l2", Cosine, InnerProduct} {
		x := build(t, vecs, Options{Metric: metric})
		got, err := x.Search(vecs[100], 200)
		if err != nil || len(got) != 200 {
			t.Fatalf("%s: %d results, error %v", metric, len(got), err)
		}
		if metric != InnerProduct && got[0].ID != 100 {
			t.Errorf("%s: nearest to vector 100 is %v", metric, got[0])
		}
		if _, err := x.Search(make([]float32, 16), 5); err != nil {
			t.Error(err)
		}
	}
	if _, err := Build(context.Background(), [][]float32{{1, 2}, {1}}, Options{}); err == nil {
		t.Error("vectors of two sizes must fail")
	}
	if _, err := Build(context.Background(), nil, Options{}); err == nil {
		t.Error("no vectors must fail")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Build(ctx, vecs, Options{}); err != context.Canceled {
		t.Errorf("error %v", err)
	}
}
