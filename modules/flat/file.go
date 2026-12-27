package flat

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/tevfik/gleann/modules/hnsw"
)

// The file, little-endian, every part at a multiple of 64 bytes:
//
//	header (64 bytes): magic, version, metric, vector type (uint32 each),
//	                   number of vectors, dimensions (uint64 each), zeros
//	lo, step           a float32 per dimension each
//	norms              a float32 per vector; missing for inner product
//	codes              4 bits per dimension, padded to 64 dimensions
//	vectors            as given, float32 or float16; missing when pruned
const (
	Magic      uint32 = 0x54414C46 // "FLAT"
	version    uint32 = 1
	headerSize        = 64
)

// The vector types of a file.
const (
	noVectors uint32 = iota
	float32Vectors
	float16Vectors
)

// Options of a new index.
type Options struct {
	Metric string // "l2" (default), "cosine" or "ip"
	// Float16 stores the vectors in half precision.
	Float16 bool
	// Prune leaves the vectors out; a search then has to compute some.
	Prune bool
}

type layout struct {
	lo, step, norms, codes, vectors, end int64
}

func layoutOf(n, dims int64, metric string, vectors uint32) layout {
	align := func(at int64) int64 { return (at + 63) &^ 63 }
	var l layout
	l.lo = headerSize
	l.step = align(l.lo + 4*dims)
	l.norms = align(l.step + 4*dims)
	l.codes = l.norms
	if metric != InnerProduct {
		l.codes = align(l.norms + 4*n)
	}
	l.vectors = l.codes + n*int64(paddedDims(int(dims)))/2
	l.end = l.vectors
	switch vectors {
	case float32Vectors:
		l.end += 4 * n * dims
	case float16Vectors:
		l.end += 2 * n * dims
	}
	return l
}

var metrics = [...]string{string(hnsw.DistanceL2), Cosine, InnerProduct}

// Build returns the file of an index of vectors.
func Build(ctx context.Context, vectors [][]float32, o Options) ([]byte, error) {
	if len(vectors) == 0 {
		return nil, fmt.Errorf("no embeddings provided")
	}
	dims := len(vectors[0])
	if dims == 0 {
		return nil, fmt.Errorf("the vectors have no dimensions")
	}
	for i, v := range vectors {
		if len(v) != dims {
			return nil, fmt.Errorf("vector %d has %d dimensions, the first one %d", i, len(v), dims)
		}
	}
	metric := uint32(0)
	for i, m := range metrics {
		if m == o.Metric {
			metric = uint32(i)
		}
	}
	kind := float32Vectors
	if o.Float16 {
		kind = float16Vectors
	}
	if o.Prune {
		kind = noVectors
	}

	l := layoutOf(int64(len(vectors)), int64(dims), metrics[metric], kind)
	file := make([]byte, l.end)
	le := binary.LittleEndian
	for i, v := range []uint32{Magic, version, metric, kind} {
		le.PutUint32(file[4*i:], v)
	}
	le.PutUint64(file[16:], uint64(len(vectors)))
	le.PutUint64(file[24:], uint64(dims))

	lo, step, err := ranges(ctx, vectors, metrics[metric])
	if err != nil {
		return nil, err
	}
	putFloats(file[l.lo:], lo)
	putFloats(file[l.step:], step)
	stride := int64(paddedDims(dims) / 2)
	err = inParts(ctx, len(vectors), func(from, to int) {
		for i := from; i < to; i++ {
			at := int64(i)
			norm := encode(file[l.codes+at*stride:][:stride], vectors[i], factor(vectors[i], metrics[metric]), lo, step)
			if l.codes > l.norms {
				le.PutUint32(file[l.norms+4*at:], math.Float32bits(norm))
			}
			switch kind {
			case float32Vectors:
				putFloats(file[l.vectors+4*at*int64(dims):], vectors[i])
			case float16Vectors:
				out := file[l.vectors+2*at*int64(dims):]
				for j, v := range vectors[i] {
					le.PutUint16(out[2*j:], hnsw.Float32ToFloat16(v))
				}
			}
		}
	})
	return file, err
}

func putFloats(dst []byte, src []float32) {
	for i, v := range src {
		binary.LittleEndian.PutUint32(dst[4*i:], math.Float32bits(v))
	}
}

// factor is what the values of v are multiplied by before they are encoded:
// for cosine the codes are of vectors of length 1.
func factor(v []float32, metric string) float32 {
	if metric == Cosine {
		if n := length(v); n > 0 {
			return 1 / n
		}
	}
	return 1
}

// encode writes the packed codes of f*v and returns the squared length of what
// they decode to.
func encode(dst []byte, v []float32, f float32, lo, step []float32) (norm float32) {
	for j, x := range v {
		c := uint8(0)
		if step[j] > 0 {
			// Written so that NaN gives 0.
			if t := (f*x-lo[j])/step[j] + 0.5; t >= 15 {
				c = 15
			} else if t > 0 {
				c = uint8(t)
			}
		}
		y := lo[j] + step[j]*float32(c)
		norm += y * y
		if j&32 != 0 {
			c <<= 4
		}
		dst[j/64*32+j%32] |= c
	}
	return norm
}

// buildPart is how many vectors a goroutine takes at a time. The sums of ranges
// depend on it in their last bits, so it is not derived from the machine.
const buildPart = 4096

// inParts calls f for parts of 0..n on all processors.
func inParts(ctx context.Context, n int, f func(from, to int)) error {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), (n+buildPart-1)/buildPart) {
		wg.Go(func() {
			for ctx.Err() == nil {
				from := int(next.Add(buildPart)) - buildPart
				if from >= n {
					return
				}
				f(from, min(from+buildPart, n))
			}
		})
	}
	wg.Wait()
	return ctx.Err()
}

// ranges returns the lowest value and the step of the codes of each dimension.
func ranges(ctx context.Context, vectors [][]float32, metric string) (lo, step []float32, err error) {
	type sums struct {
		n        float64
		sum, sq  []float64
		min, max []float32
	}
	dims := len(vectors[0])
	parts := make([]sums, (len(vectors)+buildPart-1)/buildPart)
	err = inParts(ctx, len(vectors), func(from, to int) {
		s := sums{sum: make([]float64, dims), sq: make([]float64, dims), min: make([]float32, dims), max: make([]float32, dims)}
		for _, v := range vectors[from:to] {
			if l := length(v); math.IsNaN(float64(l)) || math.IsInf(float64(l), 0) {
				continue // it must not spoil the codes of the others
			}
			f := factor(v, metric)
			for j, x := range v {
				x *= f
				s.sum[j] += float64(x)
				s.sq[j] += float64(x) * float64(x)
				if s.n == 0 || x < s.min[j] {
					s.min[j] = x
				}
				if s.n == 0 || x > s.max[j] {
					s.max[j] = x
				}
			}
			s.n++
		}
		parts[from/buildPart] = s
	})
	if err != nil {
		return nil, nil, err
	}
	lo, step = make([]float32, dims), make([]float32, dims)
	for j := range lo {
		var n, sum, sq float64
		least, most := math.Inf(1), math.Inf(-1)
		for _, s := range parts {
			if s.n > 0 {
				n, sum, sq = n+s.n, sum+s.sum[j], sq+s.sq[j]
				least, most = min(least, float64(s.min[j])), max(most, float64(s.max[j]))
			}
		}
		if n == 0 {
			continue
		}
		mean := sum / n
		dev := 2.5 * math.Sqrt(max(0, sq/n-mean*mean))
		from, to := max(least, mean-dev), min(most, mean+dev)
		lo[j], step[j] = float32(from), float32(max(0, to-from)/15)
	}
	return lo, step, nil
}

// OpenFile opens an index file, memory-mapped where possible.
func OpenFile(path string) (*Index, error) {
	data, release, err := hnsw.MapFile(path)
	if err != nil {
		return nil, err
	}
	x, err := Open(data)
	if err != nil {
		return nil, fmt.Errorf("%w (closing: %v)", err, release())
	}
	x.release = release
	return x, nil
}

// Open opens an index from the contents of its file, which must stay
// unchanged while the index is in use.
func Open(file []byte) (*Index, error) {
	if len(file) < headerSize {
		return nil, fmt.Errorf("not a flat vector index: %d bytes", len(file))
	}
	le := binary.LittleEndian
	if m := le.Uint32(file); m != Magic {
		return nil, fmt.Errorf("not a flat vector index (magic 0x%X)", m)
	}
	if v := le.Uint32(file[4:]); v != version {
		return nil, fmt.Errorf("flat vector index of version %d, this gleann reads version %d", v, version)
	}
	metric, kind := le.Uint32(file[8:]), le.Uint32(file[12:])
	n, dims := le.Uint64(file[16:]), le.Uint64(file[24:])
	// The bounds keep the sizes below from overflowing.
	if metric >= uint32(len(metrics)) || kind > float16Vectors || n > 1<<40 || dims == 0 || dims > 1<<20 {
		return nil, fmt.Errorf("damaged flat vector index: metric %d, type %d, %d vectors of %d dimensions", metric, kind, n, dims)
	}
	l := layoutOf(int64(n), int64(dims), metrics[metric], kind)
	if int64(len(file)) != l.end {
		return nil, fmt.Errorf("damaged flat vector index: %d bytes, want %d", len(file), l.end)
	}
	x := &Index{
		n: int(n), dims: int(dims), metric: metrics[metric],
		lo:    view[float32](file[l.lo:][:4*dims]),
		step:  view[float32](file[l.step:][:4*dims]),
		codes: file[l.codes:l.vectors],
	}
	if l.codes > l.norms {
		x.norms = view[float32](file[l.norms:][:4*n])
	}
	switch kind {
	case float32Vectors:
		x.raw = view[float32](file[l.vectors:])
	case float16Vectors:
		x.raw16 = view[uint16](file[l.vectors:])
	}
	return x, nil
}

// view returns the little-endian values in b, in place when the machine can
// read them there.
func view[T uint16 | float32](b []byte) []T {
	var t T
	size := int(unsafe.Sizeof(t))
	if len(b) == 0 {
		return []T{}
	}
	one := uint16(1)
	if p := unsafe.Pointer(&b[0]); *(*byte)(unsafe.Pointer(&one)) == 1 && uintptr(p)%uintptr(size) == 0 {
		return unsafe.Slice((*T)(p), len(b)/size)
	}
	out := make([]T, len(b)/size)
	for i := range out {
		switch o := any(&out[i]).(type) {
		case *uint16:
			*o = binary.LittleEndian.Uint16(b[2*i:])
		case *float32:
			*o = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
		}
	}
	return out
}
