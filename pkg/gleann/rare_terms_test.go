package gleann

import (
	"context"
	"errors"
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
	if a, _, _ := s.queryFusion("where is the quokka item of the store", "where is the quokka item of the store", cfg.SearchConfig); a != rareTermAlpha {
		t.Errorf("a query with a rare word has weight %v", a)
	}
	if a, _, _ := s.queryFusion("where is the common item of the store", "where is the common item of the store", cfg.SearchConfig); a != cfg.SearchConfig.HybridAlpha {
		t.Errorf("a query without rare words has weight %v", a)
	}
	// All words in a few passages: these are looked for. In most passages: they say nothing.
	if a, mode, kw := s.queryFusion("filler passage", "filler passage", cfg.SearchConfig); a != togetherAlpha || mode != FusionConvex || !kw {
		t.Errorf("a query with all words in one passage has weight %v, %q", a, mode)
	}
	if rs, err := s.Search(ctx, "filler passage", WithTopK(3)); err != nil || rs[0].Metadata["source"] != "rare.md" {
		t.Errorf("the passage with all words is not first: %v", err)
	}
	low := cfg.SearchConfig
	low.HybridAlpha = 0.2
	if a, _, _ := s.queryFusion("filler passage", "filler passage", low); a != 0.2 {
		t.Errorf("a lower configured weight became %v", a)
	}
	if a, _, _ := s.queryFusion("common store", "common store", cfg.SearchConfig); a != cfg.SearchConfig.HybridAlpha {
		t.Errorf("a query with its words in most passages has weight %v", a)
	}
	const foreign = "mağazadaki quokka ürünü hangi rafta duruyor"
	if a, mode, _ := s.queryFusion(foreign, foreign, cfg.SearchConfig); a != foreignAlpha || mode != FusionConvex {
		t.Errorf("a query in another language has weight %v, %q", a, mode)
	}
	if a, _, _ := s.queryFusion(foreign, foreign+" common item of the store", cfg.SearchConfig); a != rareTermAlpha {
		t.Errorf("an expanded query has words of the index, but weight %v", a)
	}
	for q, want := range map[string]bool{foreign: true, "where is the common item of the store": false, "quokka": false} {
		var st SearchStatus
		if _, err := s.Search(ctx, q, WithSearchStatus(&st)); err != nil || (st.LanguageNotice() != "") != want {
			t.Errorf("%q: notice %q, %v", q, st.LanguageNotice(), err)
		}
	}
}

// translator answers every query with out.
type translator struct {
	fakeExpander
	langs []string
}

func (f *translator) Translate(_ context.Context, _, language string) (string, error) {
	f.langs = append(f.langs, language)
	return f.out, f.err
}

// TestTranslateForeign: with expansion a query in another language is translated,
// and the translation is searched only when the index knows it better.
func TestTranslateForeign(t *testing.T) {
	initTestHNSW()
	cfg := Config{IndexDir: t.TempDir(), Backend: "hnsw", SearchConfig: DefaultConfig().SearchConfig}
	emb := &testEmbedder{dim: 8}
	b, err := NewBuilder(cfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for name, text := range map[string]string{"en": "limit the requests of one client address", "tr": "bir istemcinin istek sayısını sınırla, ağ adresi başına"} {
		if err := b.Build(ctx, name, []Item{{Text: text, Metadata: map[string]any{"source": "a.md"}}, {Text: text + " 2", Metadata: map[string]any{"source": "b.md"}}}); err != nil {
			t.Fatal(err)
		}
	}
	const en, tr = "limit the requests of a client", "bir istemcinin istek sayısını sınırla"
	for _, c := range []struct {
		name, index, query, out string
		err                     error
		want, asked             string // the query that is searched, the language asked for
	}{
		{"to English", "en", tr, en, nil, en, "English"},
		{"quoted, over lines", "en", tr, "\"limit the requests\nof a client\"", nil, en, "English"},
		{"to Turkish", "tr", en, tr, nil, tr, "Turkish"},
		{"language seen by its words", "en", "where are the zebra stripes", "the requests of a client", nil, "where are the zebra stripes", ""},
		{"pasted text", "en", strings.Repeat(tr+" ", 40), en, nil, strings.Repeat(tr+" ", 40), ""},
		{"known language", "en", en, "x", nil, en, ""},
		{"not translated", "en", tr, tr, nil, tr, "English"},
		{"explained", "en", tr, strings.Repeat("limit the requests of a client ", 20), nil, tr, "English"},
		{"empty", "en", tr, " ", nil, tr, "English"},
		{"model down", "en", tr, "", errors.New("down"), tr, "English"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := NewSearcher(cfg, emb)
			if err := s.Load(ctx, c.index); err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			e := &translator{fakeExpander: fakeExpander{out: c.out, err: c.err}}
			got, ok := s.translateForeign(ctx, c.query, SearchConfig{Expand: true, Expander: e})
			if got != c.want || ok != (c.want != c.query) || strings.Join(e.langs, ",") != c.asked {
				t.Errorf("translated to %q, %v, asked for %v", got, ok, e.langs)
			}
			if _, ok := s.translateForeign(ctx, c.query, SearchConfig{Expander: e}); ok {
				t.Error("translated although expansion is off")
			}
			if got, _ := s.translateForeign(ctx, c.query, SearchConfig{Translator: e}); got != c.want {
				t.Errorf("without expansion the translator gives %q", got)
			}
			e.langs = nil
			var st SearchStatus
			if _, err := s.Search(ctx, c.query, WithQueryExpander(e), WithSearchStatus(&st)); err != nil || strings.Contains(st.LanguageNotice(), "its translation") != ok {
				t.Errorf("notice %q, %v", st.LanguageNotice(), err)
			}
			if ok && e.calls != 0 {
				t.Error("a code sketch was made besides the translation")
			}
		})
	}
}

// TestChatTranslator: a chat translates with its own model, and stops when told to.
func TestChatTranslator(t *testing.T) {
	cc := DefaultChatConfig()
	cc.Model = "a"
	yes := true
	cc.Think = &yes
	c := NewChat(&LeannSearcher{}, cc)
	first, _ := c.translator().(*LLMQueryExpander)
	if first == nil || first != c.translator() || first.translate.config.MaxTokens != translateMaxTokens || *first.translate.config.Think {
		t.Fatalf("translator %+v", first)
	}
	c.config.Model = "b"
	if e, _ := c.translator().(*LLMQueryExpander); e == nil || e.translate.config.Model != "b" {
		t.Error("the translator does not follow the model of the chat")
	}
	c.config.NoTranslate = true
	if c.translator() != nil {
		t.Error("translator although switched off")
	}
	cc.NoTranslate = false
	if NewChat(NullSearcher{}, cc).translator() != nil {
		t.Error("translator without an index")
	}
	no := false
	for want, cfg := range map[bool]Config{false: {}, true: {TranslateQuestions: &no}} {
		cfg.ApplyChatEndpoint(&cc)
		if cc.NoTranslate != want {
			t.Errorf("NoTranslate = %v, want %v", cc.NoTranslate, want)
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

// A reranker does not take the first place from the passage that holds all the
// keywords, and neither does merging it with another index.
func TestKeywordsAfterTheSearch(t *testing.T) {
	f := func(v float32) *float32 { return &v }
	list := func(keywords bool) []SearchResult {
		rs := make([]SearchResult, 8)
		for i := range rs {
			rs[i] = SearchResult{ID: int64(i), keywords: keywords, Metadata: map[string]any{"source": fmt.Sprintf("f%d.md", i)},
				VectorDistance: f(0.9 - 0.1*float32(i)), BM25Score: f(9 / float32(i*i+1))}
		}
		return rs
	}
	for _, keywords := range []bool{false, true} {
		rs, err := rerankStage(context.Background(), &reverseReranker{}, "two words", list(keywords), 8, SearchConfig{})
		if err != nil || len(rs) != 8 {
			t.Fatal(rs, err)
		}
		if (rs[0].ID == 0) != keywords || !rs[0].Reranked {
			t.Errorf("keywords %v: reranked list starts with %d", keywords, rs[0].ID)
		}
		if !slices.IsSortedFunc(rs, func(a, b SearchResult) int { return int(b.Score - a.Score) }) {
			t.Errorf("keywords %v: scores rise along the list", keywords)
		}
		if got := FuseAcrossIndexes(list(keywords), 2, 0.7); (got[0].ID == 0) != keywords {
			t.Errorf("keywords %v: merged list starts with %d", keywords, got[0].ID)
		}
	}
}
