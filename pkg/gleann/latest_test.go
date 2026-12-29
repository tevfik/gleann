package gleann

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func TestAsksForLatest(t *testing.T) {
	for q, want := range map[string]seriesOrder{
		"en son elektrik faturası":             {},
		"En yeni teklif hangisi?":              {},
		"son araba servisi kaç para tuttu":     {},
		"the most recent sales report":         {},
		"last 3 invoices":                      {},
		"2023 yılının en son su faturası":      {year: 2023},
		"daire 3 en son aidat":                 {numbers: []int{3}},
		"mayıs ayındaki en son tutanak":        {month: 5},
		"when may I see the latest report":     {},
		"oldest lease":                         {oldest: true},
		"en eski kira sözleşmesi":              {oldest: true},
		"son ödeme tarihi en yakın son fatura": {},
	} {
		if got, ok := asksForLatest(q); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("asksForLatest(%q) = %+v, %v, want %+v", q, got, ok, want)
		}
	}
	for _, q := range []string{"elektrik faturası", "last year's electricity bill", "faturanın son ödeme tarihi", "son 3 ay", "last name", "personel", "sonra", "recent", ""} {
		if _, ok := asksForLatest(q); ok {
			t.Errorf("asksForLatest(%q) = true", q)
		}
	}
}

// seriesResults are results of the given files, best first.
func seriesResults(files ...string) (rs []SearchResult) {
	for i, f := range files {
		rs = append(rs, SearchResult{ID: int64(i), Score: 1 - float32(i)/10, Metadata: map[string]any{"source": f}})
	}
	return rs
}

func resultFiles(rs []SearchResult) (files []string) {
	for _, r := range rs {
		files = append(files, resultFile(r))
	}
	return files
}

func TestLatestFirst(t *testing.T) {
	in := seriesResults("bill 2023-01.txt", "guide.txt", "bill 2024-02.txt", "bill 2023-12.txt")
	got := LatestFirst("latest bill", in)
	if want := []string{"bill 2024-02.txt", "guide.txt", "bill 2023-12.txt", "bill 2023-01.txt"}; !reflect.DeepEqual(resultFiles(got), want) {
		t.Errorf("latest = %v", resultFiles(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i].Score > got[i-1].Score {
			t.Errorf("scores do not fall: %v", got)
		}
	}
	if got := resultFiles(LatestFirst("latest bill of 2023", in)); got[0] != "bill 2023-12.txt" {
		t.Errorf("latest of 2023 = %v", got)
	}
	if got := resultFiles(LatestFirst("oldest bill", in)); got[0] != "bill 2023-01.txt" {
		t.Errorf("oldest = %v", got)
	}
	// No question for the latest, and results that are of no series.
	if got := LatestFirst("bill", in); !reflect.DeepEqual(got, in) {
		t.Errorf("order changed: %v", resultFiles(got))
	}
	other := seriesResults("guide.txt", "notes.txt", "story.txt", "bill 2023-01.txt", "bill 2024-02.txt")
	if got := LatestFirst("latest bill", other); !reflect.DeepEqual(got, other) {
		t.Errorf("order changed: %v", resultFiles(got))
	}
	// A long document leaves places to the others, and no passage is lost.
	long := seriesResults("minutes 2024-02.txt", "minutes 2024-02.txt", "minutes 2024-02.txt", "minutes 2024-02.txt", "minutes 2024-01.txt")
	got = LatestFirst("latest minutes", long)
	if f := resultFiles(got); f[3] != "minutes 2024-01.txt" || f[4] != "minutes 2024-02.txt" {
		t.Errorf("long document: %v", f)
	}
}

// The newest document is found although it is not among the results at first.
func TestSearchLatestOfWholeIndex(t *testing.T) {
	var items []Item
	for i := range 40 {
		name := fmt.Sprintf("Home/%d/water bill %d-%02d.txt", 2021+i/12, 2021+i/12, i%12+1)
		items = append(items, Item{Text: fmt.Sprintf("Consumption %d m3. To pay %d.", i%7, 100+i), Metadata: map[string]any{"source": name}})
	}
	items = append(items, Item{Text: "How to save water at home.", Metadata: map[string]any{"source": "Home/saving water.txt"}})
	s := latestSearcher(t, items)
	for q, want := range map[string]string{
		"latest water bill":         "Home/2024/water bill 2024-04.txt",
		"latest water bill of 2022": "Home/2022/water bill 2022-12.txt",
		"oldest water bill":         "Home/2021/water bill 2021-01.txt",
	} {
		rs, err := s.Search(context.Background(), q, WithTopK(5))
		if err != nil {
			t.Fatal(err)
		}
		if len(rs) != 5 || resultFile(rs[0]) != want {
			t.Errorf("%q: %v", q, resultFiles(rs))
		}
	}
	rs, err := s.Search(context.Background(), "latest water bill", WithTopK(5), WithMetadataFilter(MetadataFilter{Field: "source", Operator: OpContains, Value: "2023-"}))
	if err != nil || len(rs) == 0 || resultFile(rs[0]) != "Home/2023/water bill 2023-12.txt" {
		t.Errorf("with a filter: %v, %v", resultFiles(rs), err)
	}
}

func latestSearcher(t *testing.T, items []Item) *LeannSearcher {
	t.Helper()
	initTestHNSW()
	ctx, cfg := context.Background(), Config{IndexDir: t.TempDir(), Backend: "hnsw", SearchConfig: DefaultConfig().SearchConfig}
	emb := &testEmbedder{dim: 8}
	b, err := NewBuilder(cfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Build(ctx, "idx", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(cfg, emb)
	if err := s.Load(ctx, "idx"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// "En son" is not in a folder of invoices, but that does not make a question for the latest one foreign.
func TestOrderWordsAreNotForeign(t *testing.T) {
	var items []Item
	for i := range 12 {
		items = append(items, plainItem(fmt.Sprintf("a%d.txt", i), fmt.Sprintf("Fatura %d. Satıcı: Yıldırım Telekom, Ankara.", i)))
	}
	f := latestSearcher(t, items).scorer.(*FTSScorer)
	for query, want := range map[string]bool{
		"en son Yıldırım Telekom faturası":           false,
		"en eski Yıldırım faturası":                  false,
		"the latest electricity bill of the house":   true,
		"en son elektrik kesintisi hakkında tutanak": true,
	} {
		w, err := f.queryWords(query)
		if err != nil {
			t.Fatal(err)
		}
		if got := f.foreign(query, w); got != want {
			t.Errorf("%q with %+v: %v, want %v", query, w, got, want)
		}
	}
}

func TestWithoutOrder(t *testing.T) {
	bills := seriesResults("water bill 2023-01.txt", "water bill 2023-02.txt")
	for q, want := range map[string]string{
		"en son su faturası":              "su faturası",
		"What does the latest bill say?":  "What does the bill say?",
		"Latest bill":                     "bill",
		"the most recent of the bills":    "the of the bills",
		"latest":                          "latest",
		"last year's water bill":          "last year's water bill",
		"water bill":                      "water bill",
		"personel listesinin son sürümü?": "personel listesinin sürümü?",
	} {
		if got := withoutOrder(q, bills); got != want {
			t.Errorf("withoutOrder(%q) = %q, want %q", q, got, want)
		}
	}
	if got := withoutOrder("latest news", seriesResults("a.txt", "b.txt")); got != "latest news" {
		t.Errorf("no series: %q", got)
	}
}

func TestLatestOfVersions(t *testing.T) {
	in := seriesResults("releases/notes v1.2.md", "releases/notes v1.10.md", "releases/notes v1.9.md")
	if got := resultFiles(LatestFirst("latest release notes", in)); !slices.Equal(got, []string{"releases/notes v1.10.md", "releases/notes v1.9.md", "releases/notes v1.2.md"}) {
		t.Errorf("latest of versions: %v", got)
	}
	// The versions of an API are all in use.
	in = seriesResults("api/v1/login.go", "api/v3/login.go", "api/v2/login.go")
	if got := resultFiles(LatestFirst("where is the last login time saved", in)); !slices.Equal(got, []string{"api/v1/login.go", "api/v3/login.go", "api/v2/login.go"}) {
		t.Errorf("source code: %v", got)
	}
}
