package gleann

import (
	"context"
	"testing"
)

func TestVectorNormState_InnerProduct(t *testing.T) {
	// Typical normalized IP distances (-dot): all negative.
	dists := []float32{-0.95, -0.70, -0.30}
	var ns vectorNormState
	ns.init(dists, DistanceIP)

	s0 := ns.score(-0.95)
	s1 := ns.score(-0.70)
	s2 := ns.score(-0.30)

	if !(s0 > s1 && s1 > s2) {
		t.Fatalf("expected strictly descending scores for IP distances, got s0=%v s1=%v s2=%v", s0, s1, s2)
	}
	if s0 != 1.0 || s2 != 0.0 {
		t.Fatalf("expected range [0, 1] endpoints, got s0=%v s2=%v", s0, s2)
	}

	// Single / equal IP distance must not divide by zero.
	var nsEq vectorNormState
	nsEq.init([]float32{-0.8, -0.8}, DistanceIP)
	if got := nsEq.score(-0.8); got != 1.0 {
		t.Fatalf("equal IP score = %v, want 1.0", got)
	}

	// Negative distances detected even if metric is unset.
	var nsAuto vectorNormState
	nsAuto.init([]float32{-0.9, 0.01}, "")
	if got := nsAuto.score(-0.9); got != 1.0 {
		t.Fatalf("mixed negative/positive distance best score = %v, want 1.0", got)
	}
	if got := nsAuto.score(0.01); got != 0.0 {
		t.Fatalf("mixed negative/positive distance worst score = %v, want 0.0", got)
	}

	// L2 positive distances keep exact 1 - d/maxDist parity.
	var nsL2 vectorNormState
	nsL2.init([]float32{0.5, 2.0}, DistanceL2)
	if got := nsL2.score(0.5); got != 0.75 {
		t.Fatalf("L2 score(0.5) = %v, want 0.75", got)
	}
	_ = context.Background()
}
