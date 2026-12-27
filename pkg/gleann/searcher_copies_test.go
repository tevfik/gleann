package gleann

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

// Copies of a file give one result that names the others, and the next
// different passages take the places.
func TestSearchMergesCopies(t *testing.T) {
	dir := t.TempDir()
	b, emb := newFormat2Builder(t, dir, 8)
	var items []Item
	for i := range 60 {
		items = append(items, Item{Text: "annual leave is fourteen days", Metadata: map[string]any{"source": fmt.Sprintf("backup%02d/leave.md", i)}})
	}
	for i := range 3 {
		items = append(items,
			Item{Text: fmt.Sprintf("// file: v%d/a.go — a.go:Leave\n%d|func Leave() {\n%d|}", i, i+4, i+5), Metadata: map[string]any{"source": fmt.Sprintf("v%d/a.go", i)}},
			Item{Text: fmt.Sprintf("shift %d: leave days of the night shift are counted apart", i), Metadata: map[string]any{"source": fmt.Sprintf("shift%d.md", i)}})
	}
	if err := b.Build(context.Background(), "copies", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
	if err := s.Load(context.Background(), "copies"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	for name, opts := range map[string][]SearchOption{
		"hybrid":           {WithHybridAlpha(0.7)},
		"lexical":          {WithHybridAlpha(0)},
		"filtered":         {WithHybridAlpha(0.7), WithMetadataFilter(MetadataFilter{Field: "source", Operator: OpContains, Value: "."})},
		"filtered lexical": {WithHybridAlpha(0), WithMetadataFilter(MetadataFilter{Field: "source", Operator: OpContains, Value: "."})},
		"one per file":     {WithHybridAlpha(0.7), WithOnePerFile(true)},
	} {
		t.Run(name, func(t *testing.T) {
			rs, err := s.Search(context.Background(), "annual leave days", append(opts, WithTopK(5))...)
			if err != nil {
				t.Fatal(err)
			}
			if len(rs) < 4 {
				t.Fatalf("results %v, want the leave rule and other passages", sourcesOf(rs))
			}
			seen := map[string]bool{}
			for _, r := range rs {
				if seen[r.Text] {
					t.Errorf("%q is there twice", r.Text)
				}
				seen[r.Text] = true
			}
			first := rs[0]
			if first.Text != items[0].Text || first.Copies < 9 || len(first.AlsoIn) != maxAlsoIn && len(first.AlsoIn) != first.Copies ||
				slices.Contains(first.AlsoIn, resultFile(first)) {
				t.Errorf("first result: %+v", first)
			}
		})
	}

	// The same code in several files differs in the first line and the line numbers.
	merged := mergeCopies("", []SearchResult{
		{Text: items[60].Text, Metadata: items[60].Metadata}, {Text: items[62].Text, Metadata: items[62].Metadata},
		{Text: items[61].Text}, {Text: ""}, {Text: ""},
	}, SearchConfig{})
	if len(merged) != 4 || merged[0].CopiesNote() != "Also in: v1/a.go" {
		t.Errorf("code copies: %+v", merged)
	}
}

func TestMergeMultiSearchCopies(t *testing.T) {
	row := func(index, file, text string) MultiSearchResult {
		return MultiSearchResult{Index: index, SearchResult: SearchResult{Text: text, Metadata: map[string]any{"source": file}}}
	}
	got := MergeMultiSearchCopies([]MultiSearchResult{row("a", "x.md", "same"), row("b", "y.md", "other"), row("b", "x.md", "same")})
	if len(got) != 2 || got[0].Index != "a" || !slices.Equal(got[0].AlsoIn, []string{"b: x.md"}) || got[1].Text != "other" {
		t.Errorf("merged: %+v", got)
	}
}
