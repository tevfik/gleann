package vecmath

import (
	"math"
	"math/rand"
	"testing"
)

// half converts a value that is exact in half precision (see vecs).
func half(f float32) uint16 {
	if f == 0 {
		return 0
	}
	b := math.Float32bits(f)
	return uint16(b>>16&0x8000 | (b>>23&0xFF-112)<<10 | b>>13&0x3FF)
}

// vecs makes vectors of multiples of 1/64 below 4: exact in half precision, and
// all sums below are exact in float32 whatever the order, so the kernels must
// agree with the loops to the bit.
func vecs(rng *rand.Rand, n int) (a, b []float32, h []uint16) {
	a, b, h = make([]float32, n), make([]float32, n), make([]uint16, n)
	for i := range a {
		a[i] = float32(rng.Intn(511)-255) / 64
		b[i] = float32(rng.Intn(511)-255) / 64
		h[i] = half(b[i])
	}
	return a, b, h
}

// Every length up to 200 passes each loop and tail of the kernels; the offsets
// move the vectors off their alignment, and the guard values around them show
// a read past the end.
func TestKernelsMatchLoops(t *testing.T) {
	if !Enabled() {
		t.Skip("no SIMD on this processor")
	}
	rng := rand.New(rand.NewSource(1))
	for n := 0; n <= 200; n++ {
		for off := 0; off < 4; off++ {
			a, b, h := vecs(rng, n+off+1)
			nan := float32(math.NaN())
			a[off+n], b[off+n], h[off+n] = nan, nan, 0x7E00
			a, b, h = a[off:off+n], b[off:off+n], h[off:off+n]
			var l2, dot, aa, bb float32
			for i := range a {
				d := a[i] - b[i]
				l2 += d * d
				dot += a[i] * b[i]
				aa += a[i] * a[i]
				bb += b[i] * b[i]
			}
			if got := L2(a, b); got != l2 {
				t.Fatalf("n=%d off=%d L2 %v want %v", n, off, got, l2)
			}
			if got := L2F16(a, h); got != l2 {
				t.Fatalf("n=%d off=%d L2F16 %v want %v", n, off, got, l2)
			}
			if got := Dot(a, b); got != dot {
				t.Fatalf("n=%d off=%d Dot %v want %v", n, off, got, dot)
			}
			if got := DotF16(a, h); got != dot {
				t.Fatalf("n=%d off=%d DotF16 %v want %v", n, off, got, dot)
			}
			if x, y, z := Cosine(a, b); x != dot || y != aa || z != bb {
				t.Fatalf("n=%d off=%d Cosine %v %v %v want %v %v %v", n, off, x, y, z, dot, aa, bb)
			}
			if x, y, z := CosineF16(a, h); x != dot || y != aa || z != bb {
				t.Fatalf("n=%d off=%d CosineF16 %v %v %v want %v %v %v", n, off, x, y, z, dot, aa, bb)
			}
		}
	}
}

// The graph build stores f(a, b) and uses it as f(b, a).
func TestKernelsAreSymmetricToTheBit(t *testing.T) {
	if !Enabled() {
		t.Skip("no SIMD on this processor")
	}
	rng := rand.New(rand.NewSource(2))
	for n := 1; n <= 100; n++ {
		a, b := make([]float32, n), make([]float32, n)
		for i := range a {
			a[i], b[i] = float32(rng.NormFloat64()), float32(rng.NormFloat64())
		}
		if L2(a, b) != L2(b, a) || Dot(a, b) != Dot(b, a) {
			t.Fatalf("n=%d not symmetric", n)
		}
		d1, x1, y1 := Cosine(a, b)
		d2, y2, x2 := Cosine(b, a)
		if d1 != d2 || x1 != x2 || y1 != y2 {
			t.Fatalf("n=%d cosine not symmetric", n)
		}
	}
}

func TestDot4MatchesLoop(t *testing.T) {
	if !Enabled() {
		t.Skip("no SIMD on this processor")
	}
	rng := rand.New(rand.NewSource(4))
	for blocks := 1; blocks <= 17; blocks++ {
		for n := 0; n <= 9; n++ {
			for _, extreme := range []bool{false, true} {
				q := make([]int8, blocks*Dot4Block)
				codes := make([]byte, n*len(q)/2)
				for i := range q {
					q[i] = int8(rng.Intn(255) - 127)
				}
				rng.Read(codes)
				if extreme { // the largest sums there are
					for i := range q {
						q[i] = int8(-127 + 254*(blocks%2))
					}
					for i := range codes {
						codes[i] = 0xFF
					}
				}
				got := make([]int32, n+1)
				got[n] = 77
				Dot4(got[:n], codes, q)
				if got[n] != 77 {
					t.Fatal("wrote past the end")
				}
				for i := range n {
					var want int32
					for j, w := range q {
						b := codes[i*len(q)/2+j/64*32+j%32]
						if j%64 >= 32 {
							b >>= 4
						}
						want += int32(b&15) * int32(w)
					}
					if got[i] != want {
						t.Fatalf("blocks=%d n=%d vector %d: %d want %d", blocks, n, i, got[i], want)
					}
				}
			}
		}
	}
}

func TestShorterSecondVectorPanics(t *testing.T) {
	if !Enabled() {
		t.Skip("no SIMD on this processor")
	}
	defer func() {
		if recover() == nil {
			t.Fatal("reading past the end of b must panic")
		}
	}()
	L2(make([]float32, 8), make([]float32, 7))
}

func BenchmarkL2(b *testing.B) {
	x, y, h := vecs(rand.New(rand.NewSource(3)), 384)
	b.Run("f32", func(b *testing.B) {
		for b.Loop() {
			L2(x, y)
		}
	})
	b.Run("f16", func(b *testing.B) {
		for b.Loop() {
			L2F16(x, h)
		}
	})
}

func BenchmarkDot4(b *testing.B) {
	q, dst := make([]int8, 384), make([]int32, 256)
	codes := make([]byte, len(dst)*len(q)/2)
	for b.Loop() {
		Dot4(dst, codes, q)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(dst)), "ns/vector")
}
