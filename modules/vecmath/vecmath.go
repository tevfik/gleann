// Package vecmath holds the distance kernels of the vector indexes: squared L2
// distance, inner product and the three sums of a cosine, between two float32
// vectors or a float32 and a half precision one. They run on AVX2+FMA (amd64)
// or NEON (arm64) in Go assembly, so the build stays free of cgo, and report
// through Enabled when the processor has neither; the callers then use their
// own scalar loops.
//
// A kernel adds in another order than a scalar loop, so its result may differ
// from the loop's in the last bits. Swapping the two float32 arguments never
// changes a bit.
package vecmath

import "unsafe"

// Enabled reports whether this processor runs the kernels. The functions of
// this package must not be called when it is false.
func Enabled() bool { return haveSIMD }

// L2 returns the squared Euclidean distance of a and b, which must have the
// same length.
func L2(a, b []float32) float32 {
	if len(a) == 0 {
		return 0
	}
	b = b[:len(a)]
	return l2SIMD(&a[0], &b[0], len(a))
}

// Dot returns the inner product of a and b, which must have the same length.
func Dot(a, b []float32) float32 {
	if len(a) == 0 {
		return 0
	}
	b = b[:len(a)]
	return dotSIMD(&a[0], &b[0], len(a))
}

// Cosine returns a*b, a*a and b*b, the sums of a cosine similarity. a and b
// must have the same length.
func Cosine(a, b []float32) (dot, aa, bb float32) {
	if len(a) == 0 {
		return 0, 0, 0
	}
	b = b[:len(a)]
	return cosSIMD(&a[0], &b[0], len(a))
}

// L2F16 is L2 with b in IEEE 754 half precision.
func L2F16(a []float32, b []uint16) float32 {
	if len(a) == 0 {
		return 0
	}
	b = b[:len(a)]
	return l2F16SIMD(&a[0], &b[0], len(a))
}

// DotF16 is Dot with b in IEEE 754 half precision.
func DotF16(a []float32, b []uint16) float32 {
	if len(a) == 0 {
		return 0
	}
	b = b[:len(a)]
	return dotF16SIMD(&a[0], &b[0], len(a))
}

// CosineF16 is Cosine with b in IEEE 754 half precision.
func CosineF16(a []float32, b []uint16) (dot, aa, bb float32) {
	if len(a) == 0 {
		return 0, 0, 0
	}
	b = b[:len(a)]
	return cosF16SIMD(&a[0], &b[0], len(a))
}

// Prefetch asks the processor to load v into its cache, for a vector that is
// measured a little later. It may be called whatever Enabled says.
func Prefetch(v []float32) {
	if len(v) > 0 {
		prefetch(unsafe.Pointer(&v[0]), 4*len(v))
	}
}

// PrefetchBytes is Prefetch for raw data.
func PrefetchBytes(b []byte) {
	if len(b) > 0 {
		prefetch(unsafe.Pointer(&b[0]), len(b))
	}
}
