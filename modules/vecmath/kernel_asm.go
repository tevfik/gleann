//go:build amd64 || arm64

package vecmath

import "unsafe"

// The kernels read n values from each pointer. n must be positive.

//go:noescape
func l2SIMD(a, b *float32, n int) float32

//go:noescape
func dotSIMD(a, b *float32, n int) float32

//go:noescape
func cosSIMD(a, b *float32, n int) (dot, aa, bb float32)

//go:noescape
func l2F16SIMD(a *float32, b *uint16, n int) float32

//go:noescape
func dotF16SIMD(a *float32, b *uint16, n int) float32

//go:noescape
func cosF16SIMD(a *float32, b *uint16, n int) (dot, aa, bb float32)

// prefetch asks for the cache lines of the n bytes at p. It cannot fault.
//
//go:noescape
func prefetch(p unsafe.Pointer, n int)
