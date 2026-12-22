package gleann

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/store"
)

func TestStorePassagesAddAvoidsSparseSlotCollision(t *testing.T) {
	base := filepath.Join(t.TempDir(), "sparse")
	st, err := store.Open(base+".db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ps := &storePassages{st: st, basePath: base}

	// Add 2 passages on separate sources (slots 0 and 1).
	if _, err := ps.Add([]Item{
		{Text: "first", Metadata: map[string]any{"source": "a.go"}},
		{Text: "second", Metadata: map[string]any{"source": "b.go"}},
	}); err != nil {
		t.Fatal(err)
	}
	// Remove a.go (slot 0), leaving count=1 while max vec_slot=1.
	if _, err := ps.st.ApplySource(context.Background(), store.SourceDelta{Source: "a.go"}); err != nil {
		t.Fatal(err)
	}
	// Adding a new passage must assign slot 2 (not count=1, which collides with b.go).
	ids, err := ps.Add([]Item{
		{Text: "third", Metadata: map[string]any{"source": "c.go"}},
	})
	if err != nil {
		t.Fatalf("Add on sparse store failed: %v", err)
	}
	if len(ids) != 1 || ids[0] != 2 {
		t.Fatalf("expected new slot 2, got %v", ids)
	}
}

func TestFilterLexicalResultsReSortsAfterTestDemotion(t *testing.T) {
	in := []SearchResult{
		{ID: 1, Score: 1.0, Metadata: map[string]any{"is_test": true}},
		{ID: 2, Score: 0.9, Metadata: map[string]any{"is_test": false}},
	}
	out := filterLexicalResults(in, SearchConfig{IncludeTests: false})
	if len(out) != 2 || out[0].ID != 2 || out[1].ID != 1 {
		t.Fatalf("expected non-test ID=2 ranked first after 0.7x demotion, got: %+v", out)
	}
}
