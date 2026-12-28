package gleann

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// A search for few results returns the first of a search for ten: what a passage good in
// both rankings scores must not depend on how many results are asked for.
func TestFewResultsAreTheFirstOfTen(t *testing.T) {
	dir := t.TempDir()
	b, e := newFormat2Builder(t, dir, 8)
	var items []Item
	for i := range 40 { // the longer, the farther from the query; the word is in every third, more often in the longer ones
		text := strings.Repeat("x", i+1) + fmt.Sprintf(" note %d", i)
		if i%3 == 0 {
			text += strings.Repeat(" bill", 1+i/6)
		}
		items = append(items, Item{Text: text, Metadata: map[string]any{"source": fmt.Sprintf("%d.md", i)}})
	}
	if err := b.Build(context.Background(), "idx", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, e)
	if err := s.Load(context.Background(), "idx"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	texts := func(k int) []string {
		t.Helper()
		rs, err := s.Search(context.Background(), "bill", WithTopK(k), WithHybridAlpha(0.5))
		if err != nil || len(rs) != k {
			t.Fatalf("top %d: %d results, %v", k, len(rs), err)
		}
		var out []string
		for _, r := range rs {
			out = append(out, r.Text)
		}
		return out
	}
	ten := texts(10)
	for _, k := range []int{1, 3, 5} {
		if got := texts(k); strings.Join(got, "|") != strings.Join(ten[:k], "|") {
			t.Errorf("top %d = %q\nwant the first of ten: %q", k, got, ten[:k])
		}
	}
}
