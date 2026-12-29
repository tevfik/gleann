package gleann

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"slices"
	"strings"
	"testing"
)

// wordEmbedder places a text by its words, so that texts with common words are near each other.
type wordEmbedder struct{}

func (wordEmbedder) ComputeSingle(_ context.Context, text string) ([]float32, error) {
	v := make([]float32, 64)
	for _, w := range strings.Fields(strings.ToLower(text)) {
		h := fnv.New32a()
		h.Write([]byte(strings.Trim(w, ".?,")))
		v[h.Sum32()%64]++
	}
	var n float64
	for _, x := range v {
		n += float64(x) * float64(x)
	}
	for i := range v {
		v[i] /= float32(math.Sqrt(max(n, 1)))
	}
	return v, nil
}

func (e wordEmbedder) Compute(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i], _ = e.ComputeSingle(ctx, t)
	}
	return out, nil
}
func (wordEmbedder) Dimensions() int   { return 64 }
func (wordEmbedder) ModelName() string { return "words" }

// searchEleven builds ten indexes of 60 passages and one of the passages small, and
// returns the first 8 results of query over all of them.
func searchEleven(t *testing.T, query string, small ...string) []SearchResult {
	t.Helper()
	initTestHNSW()
	cfg := Config{IndexDir: t.TempDir(), Backend: "hnsw", SearchConfig: DefaultConfig().SearchConfig}
	ctx := context.Background()
	names := []string{"small"}
	build := func(name string, texts []string) {
		items := make([]Item, len(texts))
		for i, s := range texts {
			items[i] = Item{Text: s, Metadata: map[string]any{"source": fmt.Sprintf("%s-%d.md", name, i)}}
		}
		b, err := NewBuilder(cfg, wordEmbedder{})
		if err != nil {
			t.Fatal(err)
		}
		if err := b.Build(ctx, name, items); err != nil {
			t.Fatal(err)
		}
	}
	build("small", small)
	subjects := []string{"pump", "valve", "motor", "filter", "bearing", "sensor"}
	for n := range 10 {
		var texts []string
		for i := range 60 {
			texts = append(texts, fmt.Sprintf("What the %s of plant %d did in week %d: the team wrote a report about the %s.", subjects[i%6], n, i, subjects[(i+n)%6]))
		}
		name := fmt.Sprintf("large%d", n)
		names = append(names, name)
		build(name, texts)
	}
	ms, err := LoadMultiSearcher(ctx, cfg, wordEmbedder{}, names)
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()
	rs, err := ms.Search(ctx, query, WithTopK(8), WithHybridAlpha(0.3))
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range rs {
		b, d := float32(-1), float32(-1)
		if r.BM25Score != nil {
			b = *r.BM25Score
		}
		if r.VectorDistance != nil {
			d = *r.VectorDistance
		}
		t.Logf("%d %v score %.3f keywords %.7f distance %.3f", i+1, r.Metadata["source"], r.Score, b, d)
	}
	return rs
}

// A rare name that stands only in an index of two passages is found among ten large indexes.
func TestRareNameInASmallIndex(t *testing.T) {
	for _, q := range []string{"What did Quillfeather do in the week?", "Quillfeather", "the report about Quillfeather"} {
		t.Run(q, func(t *testing.T) {
			rs := searchEleven(t, q, "Order and safety: Quillfeather moved the old shelves to the cellar before noon.", "Lunch is served between twelve and one.")
			at := slices.IndexFunc(rs, func(r SearchResult) bool { return r.Metadata["source"] == "small-0.md" })
			if at < 0 || at > 2 {
				t.Errorf("the passage is at %d of %d", at+1, len(rs))
			}
		})
	}
}

// The other side: a small index with nothing about the question does not come first.
func TestUnrelatedSmallIndexStaysBehind(t *testing.T) {
	for _, q := range []string{"What did the pump of plant 4 do?", "bearing report", "the week of the valve"} {
		t.Run(q, func(t *testing.T) {
			rs := searchEleven(t, q, "The garden of the old house is open in spring, the team said in a week.", "Lunch is served between twelve and one.")
			if at := slices.IndexFunc(rs, func(r SearchResult) bool { return r.Metadata[indexMetaKey] == "small" }); at >= 0 && at < 3 {
				t.Errorf("an unrelated passage is at %d", at+1)
			}
		})
	}
}

// Without the counts of every index, or with results of one index only, each result keeps its own BM25 score.
func TestScoresTogetherNeedsSeveralIndexes(t *testing.T) {
	words := func(index string) *resultWords {
		return &resultWords{in: &indexWords{index: index, rows: 500, passages: map[string]int64{"quokka": 1}}, share: map[string]float64{"quokka": 1}}
	}
	for name, c := range map[string]struct {
		results []SearchResult
		ok      bool
	}{
		"two indexes":         {[]SearchResult{{words: words("a")}, {words: words("b")}}, true},
		"one index":           {[]SearchResult{{words: words("a")}, {words: words("a")}}, false},
		"one without a count": {[]SearchResult{{words: words("a")}, {}}, false},
	} {
		if _, rare, ok := scoresTogether(c.results); ok != c.ok || (rare >= 0) != c.ok {
			t.Errorf("%s: rare %d, ok %v", name, rare, ok)
		}
	}
}

// An index searched in two languages brings the counts of two queries. The words of the first are not rare because the
// second does not have them.
func TestScoresTogetherCountsBothLanguages(t *testing.T) {
	result := func(index, word string, passages int64) SearchResult {
		return SearchResult{words: &resultWords{
			in:    &indexWords{index: index, rows: 500, passages: map[string]int64{word: passages}},
			share: map[string]float64{word: 1},
		}}
	}
	for _, results := range [][]SearchResult{
		{result("a", "pump", 400), result("a", "pompa", 1), result("b", "week", 300)},
		{result("a", "pompa", 1), result("a", "pump", 400), result("b", "week", 300)},
	} {
		scores, rare, ok := scoresTogether(results)
		pump, pompa := 0, 1
		if results[0].words.share["pompa"] > 0 {
			pump, pompa = 1, 0
		}
		if !ok || rare != pompa || scores[pump] >= scores[pompa] {
			t.Errorf("scores %v, rare %d, ok %v: the common word counts as rare", scores, rare, ok)
		}
	}
}
