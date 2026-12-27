//go:build !amd64 && !arm64

package vecmath

import "unsafe"

const haveSIMD = false

func l2SIMD(a, b *float32, n int) float32                           { panic("vecmath: no SIMD") }
func dotSIMD(a, b *float32, n int) float32                          { panic("vecmath: no SIMD") }
func cosSIMD(a, b *float32, n int) (dot, aa, bb float32)            { panic("vecmath: no SIMD") }
func l2F16SIMD(a *float32, b *uint16, n int) float32                { panic("vecmath: no SIMD") }
func dotF16SIMD(a *float32, b *uint16, n int) float32               { panic("vecmath: no SIMD") }
func cosF16SIMD(a *float32, b *uint16, n int) (dot, aa, bb float32) { panic("vecmath: no SIMD") }
func dot4SIMD(dst *int32, codes *byte, n int, q *int8, blocks int)  { panic("vecmath: no SIMD") }
func prefetch(p unsafe.Pointer, n int)                              {}
