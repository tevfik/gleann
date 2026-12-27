package gleann

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/store"
)

// A word that one passage of a large index holds must find that passage however
// far its vector is from the query's. testEmbedder places texts by their length,
// so the passage with the word is the farthest of all.
func TestSearchFindsRareWords(t *testing.T) {
	initTestHNSW()
	dir := t.TempDir()
	cfg := Config{IndexDir: dir, Backend: "hnsw", SearchConfig: DefaultConfig().SearchConfig}
	items := make([]Item, 0, 401)
	for i := range 400 {
		items = append(items, Item{Text: fmt.Sprintf("the common item %d of the store %s", i, strings.Repeat("x ", i%60)), Metadata: map[string]any{"source": fmt.Sprintf("f%d.md", i)}})
	}
	items = append(items, Item{Text: "quokka " + strings.Repeat("filler words of a very long passage ", 60), Metadata: map[string]any{"source": "rare.md"}})
	emb := &testEmbedder{dim: 8}
	b, err := NewBuilder(cfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := b.Build(ctx, "idx", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(cfg, emb)
	if err := s.Load(ctx, "idx"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, q := range []string{"quokka", "quokka item", "where is the quokka item of the store"} {
		rs, err := s.Search(ctx, q, WithTopK(10))
		if err != nil {
			t.Fatal(err)
		}
		at := slices.IndexFunc(rs, func(r SearchResult) bool { return r.Metadata["source"] == "rare.md" })
		if at < 0 || q == "quokka" && at > 0 {
			t.Errorf("%q: the passage is at %d of %d results", q, at, len(rs))
		}
	}
	if rs, err := s.Search(ctx, "quokka", WithTopK(10), WithHybridAlpha(1)); err != nil || rs[0].Metadata["source"] == "rare.md" {
		t.Errorf("a pure vector search must stay one: %v", err)
	}
	if a, _ := s.queryFusion("where is the quokka item of the store", "where is the quokka item of the store", cfg.SearchConfig); a != rareTermAlpha {
		t.Errorf("a query with a rare word has weight %v", a)
	}
	if a, _ := s.queryFusion("where is the common item of the store", "where is the common item of the store", cfg.SearchConfig); a != cfg.SearchConfig.HybridAlpha {
		t.Errorf("a query without rare words has weight %v", a)
	}
	const foreign = "mağazadaki quokka ürünü hangi rafta duruyor"
	if a, mode := s.queryFusion(foreign, foreign, cfg.SearchConfig); a != foreignAlpha || mode != FusionConvex {
		t.Errorf("a query in another language has weight %v, %q", a, mode)
	}
	if a, _ := s.queryFusion(foreign, foreign+" common item of the store", cfg.SearchConfig); a != rareTermAlpha {
		t.Errorf("an expanded query has words of the index, but weight %v", a)
	}
	for q, want := range map[string]bool{foreign: true, "where is the common item of the store": false, "quokka": false} {
		var st SearchStatus
		if _, err := s.Search(ctx, q, WithSearchStatus(&st)); err != nil || (st.LanguageNotice() != "") != want {
			t.Errorf("%q: notice %q, %v", q, st.LanguageNotice(), err)
		}
	}
}

// TestForeignQuery: a question in a language that the index does not hold is
// answered by the vector search, and the caller hears about it.
func TestForeignQuery(t *testing.T) {
	for _, c := range []struct {
		words, found int
		want         bool
	}{
		{8, 1, true}, {6, 3, true}, {3, 1, true},
		{3, 2, false}, {6, 4, false}, {9, 9, false},
		{2, 0, false}, {0, 0, false}, // too short to tell
	} {
		if got := foreignQuery(store.QueryWords{Words: c.words, Found: c.found}); got != c.want {
			t.Errorf("%d of %d words found: foreign = %v", c.found, c.words, got)
		}
	}
}

func TestSeatLexical(t *testing.T) {
	list := func(bm25 map[int]float32) []SearchResult {
		rs := make([]SearchResult, 12)
		for i := range rs {
			rs[i] = SearchResult{ID: int64(i), Score: float32(12 - i)}
			if b, ok := bm25[i]; ok {
				rs[i].BM25Score = &b
			}
		}
		return rs
	}
	ids := func(rs []SearchResult) (out []int64) {
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return out
	}
	demoted := list(map[int]float32{9: 5, 11: 2})
	demoted[9].demoted = true
	for _, tc := range []struct {
		name string
		rs   []SearchResult
		size int
		want string
	}{
		{"takes the last place", list(map[int]float32{2: 1, 9: 5}), 5, "[0 1 2 3 9 4 5 6 7 8 10 11]"},
		{"is there already", list(map[int]float32{2: 5, 9: 1}), 5, "[0 1 2 3 4 5 6 7 8 9 10 11]"},
		{"no lexical hits", list(nil), 5, "[0 1 2 3 4 5 6 7 8 9 10 11]"},
		{"short list", list(map[int]float32{9: 5}), 3, "[0 1 2 3 4 5 6 7 8 9 10 11]"},
		{"tests get no place", demoted, 5, "[0 1 2 3 11 4 5 6 7 8 9 10]"},
	} {
		if got := fmt.Sprint(ids(seatLexical(tc.rs, tc.size))); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
