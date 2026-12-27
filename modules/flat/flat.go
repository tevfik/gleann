// Package flat is a vector index without a graph. A search measures every
// vector, but on 4-bit codes, an eighth of the size of float32 values and a few
// nanoseconds each with the kernels of vecmath, and then measures the best
// candidates again with the vectors themselves.
//
// Up to a few hundred thousand vectors that is as fast as walking a graph, it
// misses next to nothing, and the index is built in one pass over the vectors:
// there are no links to search for or to prune.
//
// The codes are scalar: each dimension has its own range, 2.5 standard
// deviations to both sides of its mean, cut into 16 steps.
package flat

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sync"

	"github.com/tevfik/gleann/modules/hnsw"
	"github.com/tevfik/gleann/modules/vecmath"
)

// The distance metrics, named as in the other backends. Any other name is l2.
const (
	Cosine       = string(hnsw.DistanceCosine)
	InnerProduct = string(hnsw.DistanceIP)
)

// Candidate is a vector and its distance from the query.
type Candidate struct {
	ID       int64
	Distance float32
}

func byDistance(a, b Candidate) int {
	if c := cmp.Compare(a.Distance, b.Distance); c != 0 {
		return c
	}
	return cmp.Compare(a.ID, b.ID)
}

// Index is an index opened for searching. Its slices point into the file.
type Index struct {
	release func() error

	n, dims int
	metric  string

	lo, step []float32 // of each dimension: value = lo + step*code
	norms    []float32 // squared length of each decoded vector; none for inner product
	codes    []byte    // packed as vecmath.Dot4 reads them

	// The vectors as they were given. At most one is set; both are empty in an
	// index without vectors.
	raw   []float32
	raw16 []uint16
}

// Len is the number of vectors; their IDs are 0 to Len-1.
func (x *Index) Len() int { return x.n }

// Dims is the number of dimensions.
func (x *Index) Dims() int { return x.dims }

// HasVectors reports whether the index stores the vectors besides the codes.
func (x *Index) HasVectors() bool { return x.raw != nil || x.raw16 != nil }

// Close releases the file. The index must not be used afterwards.
func (x *Index) Close() error {
	release := x.release
	*x = Index{}
	if release == nil {
		return nil
	}
	return release()
}

// rerankWidth is how many candidates are measured exactly for the best k. On
// 180,000 text embeddings of 384 dimensions the best 30 by code held all of the
// true 10 best.
func rerankWidth(k int) int { return 2*k + 30 }

// Search returns the k vectors closest to query, closest first.
func (x *Index) Search(query []float32, k int) ([]Candidate, error) {
	if !x.HasVectors() {
		return nil, fmt.Errorf("the index has no vectors: a search must compute them")
	}
	if err := x.check(query); err != nil || k <= 0 {
		return nil, err
	}
	cands := x.closestCodes(query, rerankWidth(k))
	for i := range cands {
		if j := i + 2; j < len(cands) {
			x.prefetch(cands[j].ID)
		}
		cands[i].Distance = x.distance(query, cands[i].ID)
	}
	return best(cands, k), nil
}

// SearchComputing is Search for an index without vectors. compute returns the
// vectors of the given IDs, nil for an ID to leave out.
func (x *Index) SearchComputing(ctx context.Context, query []float32, k int, compute func(ctx context.Context, ids []int64) ([][]float32, error)) ([]Candidate, error) {
	if err := x.check(query); err != nil || k <= 0 || x.n == 0 {
		return nil, err
	}
	cands := x.closestCodes(query, rerankWidth(k))
	ids := make([]int64, len(cands))
	for i, c := range cands {
		ids[i] = c.ID
	}
	vecs, err := compute(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(ids) {
		return nil, fmt.Errorf("got %d vectors for %d IDs", len(vecs), len(ids))
	}
	dist, kept := hnsw.GetDistanceFunc(x.metric), cands[:0]
	for i, v := range vecs {
		if len(v) == x.dims {
			kept = append(kept, Candidate{ids[i], finite(dist(query, v))})
		}
	}
	return best(kept, k), nil
}

// Distance returns the exact distance of query from a stored vector.
func (x *Index) Distance(query []float32, id int64) (float32, error) {
	if err := x.check(query); err != nil {
		return 0, err
	}
	if err := x.checkID(id); err != nil {
		return 0, err
	}
	return x.distance(query, id), nil
}

// Vector returns a copy of a stored vector.
func (x *Index) Vector(id int64) ([]float32, error) {
	if err := x.checkID(id); err != nil {
		return nil, err
	}
	if x.raw16 != nil {
		return hnsw.Float16SliceToFloat32(x.raw16[int(id)*x.dims:][:x.dims]), nil
	}
	return slices.Clone(x.raw[int(id)*x.dims:][:x.dims]), nil
}

func (x *Index) check(query []float32) error {
	if len(query) != x.dims && x.n > 0 {
		return fmt.Errorf("the query has %d dimensions, the index %d", len(query), x.dims)
	}
	return nil
}

func (x *Index) checkID(id int64) error {
	if !x.HasVectors() {
		return fmt.Errorf("the index has no vectors")
	}
	if id < 0 || id >= int64(x.n) {
		return fmt.Errorf("vector %d is not in the index (%d vectors)", id, x.n)
	}
	return nil
}

func (x *Index) distance(query []float32, id int64) float32 {
	at := int(id) * x.dims
	if x.raw16 != nil {
		return finite(hnsw.GetDistanceFuncF16(x.metric)(query, x.raw16[at:at+x.dims]))
	}
	return finite(hnsw.GetDistanceFunc(x.metric)(query, x.raw[at:at+x.dims]))
}

func (x *Index) prefetch(id int64) {
	if x.raw != nil {
		vecmath.Prefetch(x.raw[int(id)*x.dims:][:x.dims])
	}
}

// finite puts a vector with NaN values last instead of anywhere.
func finite(d float32) float32 {
	if d != d {
		return math.MaxFloat32
	}
	return d
}

func best(c []Candidate, k int) []Candidate {
	slices.SortFunc(c, byDistance)
	return c[:min(k, len(c))]
}

const (
	scanBlock = 256   // vectors measured per call of the kernel
	scanPart  = 16384 // vectors that are worth a goroutine
	maxParts  = 8     // memory bandwidth ends the gain
)

// closestCodes returns the limit vectors whose codes are closest to query, in
// no particular order. Their distances are only good for comparing them.
func (x *Index) closestCodes(query []float32, limit int) []Candidate {
	if x.n == 0 {
		return nil
	}
	q, scale := x.encodeQuery(query)
	parts := min(maxParts, runtime.GOMAXPROCS(0), (x.n+scanPart-1)/scanPart)
	size := (x.n/parts + scanBlock) / scanBlock * scanBlock
	found := make([]nearest, parts)
	scan := func(p int) {
		found[p] = nearest{limit: limit, bound: math.MaxFloat32}
		x.scan(q, scale, min(p*size, x.n), min((p+1)*size, x.n), &found[p])
	}
	var wg sync.WaitGroup
	for p := 1; p < parts; p++ {
		wg.Go(func() { scan(p) })
	}
	scan(0)
	wg.Wait()
	all := found[0].items
	for _, f := range found[1:] {
		all = append(all, f.items...)
	}
	return best(all, limit)
}

// encodeQuery turns the query into the weights of the codes, as 8-bit values
// times scale: with them the squared distance of a decoded vector is its norm
// minus scale times the product, but for a constant.
func (x *Index) encodeQuery(query []float32) (q []int8, scale float32) {
	f := float32(2)
	switch x.metric {
	case InnerProduct:
		f = 1
	case Cosine:
		f /= length(query)
	}
	var most float32
	for j, v := range query {
		most = max(most, float32(math.Abs(float64(v*x.step[j]))))
	}
	q = make([]int8, paddedDims(x.dims))
	if !(most > 0) || math.IsInf(float64(most), 0) {
		return q, 0
	}
	for j, v := range query {
		q[j] = int8(math.Round(float64(v * x.step[j] / most * 127)))
	}
	return q, f * most / 127
}

func (x *Index) scan(q []int8, scale float32, from, to int, found *nearest) {
	var dots [scanBlock]int32
	stride := len(q) / 2
	for ; from < to; from += scanBlock {
		d := dots[:min(scanBlock, to-from)]
		codes := x.codes[from*stride : (from+len(d))*stride]
		if vecmath.Enabled() {
			vecmath.Dot4(d, codes, q)
		} else {
			dot4(d, codes, q)
		}
		if x.norms == nil {
			for i, v := range d {
				if e := -scale * float32(v); e < found.bound {
					found.add(Candidate{int64(from + i), e})
				}
			}
			continue
		}
		norms := x.norms[from : from+len(d)]
		for i, v := range d {
			if e := norms[i] - scale*float32(v); e < found.bound {
				found.add(Candidate{int64(from + i), e})
			}
		}
	}
}

// dot4 is vecmath.Dot4 for a processor without its kernels.
func dot4(dst []int32, codes []byte, q []int8) {
	stride := len(q) / 2
	for i := range dst {
		var sum int32
		for b := 0; b < stride; b += 32 {
			c, w := codes[i*stride+b:][:32], q[2*b:][:64]
			for j, v := range c {
				sum += int32(v&15)*int32(w[j]) + int32(v>>4)*int32(w[j+32])
			}
		}
		dst[i] = sum
	}
}

// nearest collects the limit closest candidates.
type nearest struct {
	limit int
	bound float32 // candidates from here on are not among them
	items []Candidate
}

func (s *nearest) add(c Candidate) {
	s.items = append(s.items, c)
	if len(s.items) >= 2*s.limit {
		s.items = best(s.items, s.limit)
		s.bound = s.items[s.limit-1].Distance
	}
}

func length(v []float32) float32 {
	var sum float64
	for _, f := range v {
		sum += float64(f) * float64(f)
	}
	return float32(math.Sqrt(sum))
}

// paddedDims is how many dimensions the codes of a vector take up.
func paddedDims(dims int) int {
	return (dims + vecmath.Dot4Block - 1) / vecmath.Dot4Block * vecmath.Dot4Block
}
