package gleann

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

type fixedTranslator struct {
	answers map[string]string // language -> translation
	asked   []string          // languages
}

func (f *fixedTranslator) Translate(_ context.Context, _, language string) (string, error) {
	f.asked = append(f.asked, language)
	if a, ok := f.answers[language]; ok {
		return a, nil
	}
	return "", errors.New("no model")
}

// wantReranker scores a passage 1 when it holds want, and records what it was asked.
type wantReranker struct {
	want    string
	fail    bool
	queries []string
	docs    int
}

func (r *wantReranker) Rerank(_ context.Context, query string, results []SearchResult, topN int) ([]SearchResult, error) {
	r.queries = append(r.queries, query)
	r.docs += len(results)
	if r.fail {
		return nil, errors.New("reranker down")
	}
	out := slices.Clone(results)
	for i := range out {
		out[i].Score = 0
		if strings.Contains(out[i].Text, r.want) {
			out[i].Score = 1
		}
	}
	slices.SortStableFunc(out, func(a, b SearchResult) int { return int(b.Score - a.Score) })
	return out[:min(topN, len(out))], nil
}

func twoLanguageIndex(t *testing.T, docs map[string]string) *LeannSearcher {
	t.Helper()
	dir := t.TempDir()
	b, _ := newFormat2Builder(t, dir, 8)
	names := make([]string, 0, len(docs))
	for n := range docs {
		names = append(names, n)
	}
	slices.Sort(names)
	var items []Item
	for _, n := range names {
		items = append(items, Item{Text: docs[n], Metadata: map[string]any{"source": n, "chunk_index": 0}})
	}
	ctx := context.Background()
	if err := b.Build(ctx, "x", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, &testEmbedder{dim: 8})
	if err := s.Load(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var (
	turkishDocs = map[string]string{
		"izin.md":   "Yıllık izin hakkı on dört gündür ve bu süre her yıl yenilenir.",
		"kira.md":   "Kira sözleşmesi bir yıl için geçerlidir ve ev sahibi ile imzalanır.",
		"toplan.md": "Toplantı notları bu klasörde ayrı bir dosya olarak saklanır.",
	}
	englishDocs = map[string]string{
		"backup.md": "The nightly backup only starts when the disk has more than ten gigabytes left.",
		"travel.md": "Travel costs are paid back when the receipts arrive, other costs are not.",
		"office.md": "The office opens at nine; there is coffee for all when the kitchen is clean.",
	}
)

func bothDocs() map[string]string {
	m := map[string]string{}
	for _, d := range []map[string]string{turkishDocs, englishDocs} {
		for k, v := range d {
			m[k] = v
		}
	}
	return m
}

// An index that holds two languages is searched for the question and for its
// translation; an index of one language only for the question it knows.
func TestSearchTwoLanguages(t *testing.T) {
	const question = "Gece yedeği ne zaman başlar ve bu nasıl olur?"
	const translated = "When does the nightly backup start?"
	ctx := context.Background()
	both := twoLanguageIndex(t, bothDocs())

	for _, alpha := range []float32{0, 0.3} {
		tr := &fixedTranslator{answers: map[string]string{"English": translated}}
		var st SearchStatus
		rs, err := both.Search(ctx, question, WithTopK(3), WithHybridAlpha(alpha), WithQueryTranslator(tr), WithSearchStatus(&st))
		if err != nil {
			t.Fatal(err)
		}
		files := make([]string, len(rs))
		seen := map[int64]bool{}
		for i, r := range rs {
			files[i] = resultFile(r)
			if seen[r.ID] {
				t.Errorf("alpha %v: passage %d is there twice", alpha, r.ID)
			}
			seen[r.ID] = true
			if i > 0 && r.Score > rs[i-1].Score {
				t.Errorf("alpha %v: scores rise along the list", alpha)
			}
		}
		if !slices.Contains(files, "backup.md") || len(rs) > 3 {
			t.Errorf("alpha %v: results %v, want up to 3 with backup.md", alpha, files)
		}
		if !slices.Equal(tr.asked, []string{"English"}) {
			t.Errorf("alpha %v: translated into %v, want English once", alpha, tr.asked)
		}
		if n := st.LanguageNotice(); !strings.Contains(n, "two languages") || !strings.Contains(n, translated) {
			t.Errorf("alpha %v: notice %q", alpha, n)
		}
	}

	// The other way round, and nothing at all when the model does not answer.
	tr := &fixedTranslator{answers: map[string]string{"Turkish": "Yıllık izin kaç gün?"}}
	rs, err := both.Search(ctx, "How many days of leave do you have and when?", WithTopK(3), WithHybridAlpha(0), WithQueryTranslator(tr))
	if err != nil || !slices.ContainsFunc(rs, func(r SearchResult) bool { return resultFile(r) == "izin.md" }) {
		t.Errorf("English question: %v, %v; want izin.md among them", rs, err)
	}
	plain, err := both.Search(ctx, question, WithTopK(3))
	if err != nil {
		t.Fatal(err)
	}
	failed, err := both.Search(ctx, question, WithTopK(3), WithQueryTranslator(&fixedTranslator{}))
	if err != nil || len(failed) != len(plain) || failed[0].ID != plain[0].ID {
		t.Errorf("without a translation: %v, %v; want the plain results %v", failed, err, plain)
	}

	// With expansion the English question keeps its code sketch.
	for query, sketches := range map[string]int{question: 0, "How many days of leave do you have and when?": 1} {
		e := &translator{fakeExpander: fakeExpander{out: "travel costs"}}
		if _, err := both.Search(ctx, query, WithTopK(3), WithQueryExpander(e)); err != nil {
			t.Fatal(err)
		}
		if e.calls != sketches || len(e.langs) != 1 {
			t.Errorf("%q: %d sketches and translations into %v, want %d and one", query, e.calls, e.langs, sketches)
		}
	}

	// Without a translator the caller is told when most of the index is in the
	// other language.
	mostlyEnglish := bothDocs()
	delete(mostlyEnglish, "kira.md")
	delete(mostlyEnglish, "izin.md")
	for query, want := range map[string]string{"toplantı notları nedir": "in English than", "where are the travel costs": "", "travelCosts": ""} {
		var st SearchStatus
		if _, err := twoLanguageIndex(t, mostlyEnglish).Search(ctx, query, WithSearchStatus(&st)); err != nil {
			t.Fatal(err)
		}
		if n := st.LanguageNotice(); (want == "") != (n == "") || !strings.Contains(n, want) {
			t.Errorf("%q: notice %q, want %q", query, n, want)
		}
	}

	// An index that lacks the words is not in another language when it holds
	// text in that of the query.
	for query, want := range map[string]string{
		"where are the giraffes and what do zebras eat": "though it holds text in the same language",
		"zürafalar nerede ve zebralar ne yer":           "its text is in another language, or",
		"giraffe zebra elephant food":                   "its text is in another language, or",
	} {
		var st SearchStatus
		if _, err := twoLanguageIndex(t, englishDocs).Search(ctx, query, WithSearchStatus(&st), WithHybridAlpha(0.5)); err != nil {
			t.Fatal(err)
		}
		if n := st.LanguageNotice(); !strings.Contains(n, want) {
			t.Errorf("%q: notice %q, want %q", query, n, want)
		}
	}

	for name, c := range map[string]struct {
		docs  map[string]string
		query string
	}{
		"Turkish only":           {turkishDocs, "Yıllık izin hakkı ve kira sözleşmesi nedir?"},
		"English only":           {englishDocs, "When does the nightly backup start and what are travel costs?"},
		"language not clear":     {bothDocs(), "backup disk"},
		"an identifier":          {bothDocs(), "nightlyBackup"},
		"a pasted text":          {bothDocs(), strings.Repeat("ve bu yedek nasıl başlar ", 60)},
		"no words of a language": {map[string]string{"a.md": "nightly backup", "b.md": "Kira ve ışık"}, "Kira ve ışık nedir?"},
	} {
		tr := &fixedTranslator{}
		if _, err := twoLanguageIndex(t, c.docs).Search(ctx, c.query, WithTopK(3), WithQueryTranslator(tr)); err != nil {
			t.Fatal(err)
		}
		if len(tr.asked) > 0 {
			t.Errorf("%s: asked for %v, want no translation", name, tr.asked)
		}
	}
}

// Both languages share one pool of the reranker, and each passage is scored
// with the query that found it.
func TestSearchTwoLanguagesReranked(t *testing.T) {
	const question, translated = "Gece yedeği ne zaman başlar ve bu nasıl olur?", "When does the nightly backup start?"
	s := twoLanguageIndex(t, bothDocs())
	search := func(rr *wantReranker) []SearchResult {
		t.Helper()
		rs, err := s.Search(context.Background(), question, WithTopK(2), WithRerankPool(4), WithReranker(true),
			WithQueryTranslator(&fixedTranslator{answers: map[string]string{"English": translated}}),
			func(c *SearchConfig) { c.CustomReranker = rr })
		if err != nil {
			t.Fatal(err)
		}
		if len(rs) != 2 {
			t.Fatalf("%d results, want 2", len(rs))
		}
		return rs
	}
	rr := &wantReranker{want: "nightly backup"}
	rs := search(rr)
	if rr.docs != 4 {
		t.Errorf("%d passages reranked, want the pool of 4", rr.docs)
	}
	for _, q := range rr.queries {
		if q != question && q != translated {
			t.Errorf("reranked with %q", q)
		}
	}
	if !rs[0].Reranked || rs[0].Score < rs[1].Score {
		t.Errorf("results %+v, want reranked ones with falling scores", rs)
	}
	for _, r := range search(&wantReranker{fail: true}) {
		if r.Reranked {
			t.Error("a failed reranker leaves reranked results")
		}
	}
}

func TestQueryLanguage(t *testing.T) {
	for query, want := range map[string]int{
		"Harvard Stadyumu nerededir?":                 0,
		"kira sozlesmesi nedir":                       0,
		"Who won the cup?":                            1,
		"combine keyword scoring with a dense search": 1,
		"What is the leave of a new employee?":        1,
		"fatura toplam":                               -1,
		"is sozlesmesi":                               -1,
	} {
		if got := queryLanguage(query); got != want {
			t.Errorf("queryLanguage(%q) = %d, want %d", query, got, want)
		}
	}
}

func TestMergeTwoQueries(t *testing.T) {
	f := func(v float32) *float32 { return &v }
	own := []SearchResult{{ID: 1, Score: 1, VectorDistance: f(0.5), BM25Score: f(2)}, {ID: 2, Score: 0.9, VectorDistance: f(0.6)}}
	others := []SearchResult{{ID: 3, Score: 1, VectorDistance: f(0.1), BM25Score: f(9)}, {ID: 2, Score: 0.8, VectorDistance: f(0.2)}, {ID: 1, Score: 0.7, VectorDistance: f(0.7), BM25Score: f(3)}}
	got, fromOther := mergeTwoQueries(own, others, 0.7)
	var ids []int64
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	if !slices.Equal(ids, []int64{3, 1, 2}) && !slices.Equal(ids, []int64{3, 2, 1}) {
		t.Errorf("order %v, want 3 first and each passage once", ids)
	}
	if fromOther[1] || !fromOther[2] || !fromOther[3] {
		t.Errorf("found better by the translation: %v, want 2 and 3", fromOther)
	}
	words, _ := mergeTwoQueries([]SearchResult{{ID: 1, Score: 1, BM25Score: f(2)}}, []SearchResult{{ID: 2, Score: 0.5, BM25Score: f(9)}}, 0.7)
	if words[0].ID != 2 {
		t.Error("without vectors the BM25 scores do not decide")
	}
	if *own[1].VectorDistance != 0.6 {
		t.Error("the list of the question was changed")
	}
}
