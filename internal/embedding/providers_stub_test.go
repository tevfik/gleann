//go:build !eif

package embedding

import (
	"context"
	"strings"
	"testing"
)

// Without the eif build tag the provider fails with a message that names the
// tag to build with, and the failure is permanent (not retried).
func TestStubProviderNamesTheBuildTag(t *testing.T) {
	c := NewComputer(Options{Provider: ProviderEIF, Model: "m", BatchSize: 4})
	// Batch of one fails directly; batch of two takes the one-by-one fallback too.
	for _, texts := range [][]string{{"a"}, {"a", "b"}} {
		_, err := c.Compute(context.Background(), texts)
		if err == nil || !strings.Contains(err.Error(), "-tags eif") {
			t.Fatalf("%d texts: err = %v, want containing -tags eif", len(texts), err)
		}
	}
	if d := c.Dimensions(); d != 0 {
		t.Errorf("Dimensions = %d, want 0 for an unusable provider", d)
	}
}
