package gleann

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func resultFiles(rs []SearchResult) (files []string) {
	for _, r := range rs {
		files = append(files, resultFile(r))
	}
	return files
}

func plainItem(file, text string) Item {
	return Item{Text: text, Metadata: map[string]any{"source": file}}
}

func datedItem(file, date, text string) Item {
	return Item{Text: text, Metadata: map[string]any{"source": file, MetaDate: date}}
}

// builtIndex builds the index "idx" of items.
func builtIndex(t *testing.T, items []Item) (Config, *testEmbedder) {
	t.Helper()
	initTestHNSW()
	cfg := Config{IndexDir: t.TempDir(), Backend: "hnsw", SearchConfig: DefaultConfig().SearchConfig}
	emb := &testEmbedder{dim: 8}
	b, err := NewBuilder(cfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Build(context.Background(), "idx", items); err != nil {
		t.Fatal(err)
	}
	return cfg, emb
}

func builtSearcher(t *testing.T, items []Item) *LeannSearcher {
	t.Helper()
	cfg, emb := builtIndex(t, items)
	s := NewSearcher(cfg, emb)
	if err := s.Load(context.Background(), "idx"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestDateBounds(t *testing.T) {
	for _, ok := range []string{"", "2026", "2026-12", "2026-12-15", "2026-12-15T10:00", " 2026-01 "} {
		if got, err := ParseDateBound(ok); err != nil || got != strings.TrimSpace(ok) {
			t.Errorf("%q: %q, %v", ok, got, err)
		}
	}
	for _, bad := range []string{"26", "2026-13", "2026-1", "15.12.2026", "2026-12-32", "2026-12-15 10:00", "2026-12-15T25:00", "last month"} {
		if _, err := ParseDateBound(bad); err == nil {
			t.Errorf("%q is taken for a date", bad)
		}
	}
	for order, want := range map[string]string{"": "", "Newest": OrderNewest, " oldest ": OrderOldest} {
		if got, err := ParseOrder(order); err != nil || got != want {
			t.Errorf("order %q: %q, %v", order, got, err)
		}
	}
	if _, err := ParseOrder("latest"); err == nil {
		t.Error("an unknown order is taken")
	}
	if opts, err := DateOptions("", "", ""); err != nil || opts != nil {
		t.Errorf("no dates: %v, %v", opts, err)
	}
	if _, err := DateOptions("2026-12", "2026-11", ""); err == nil {
		t.Error("a time that ends before it starts is taken")
	}
	if opts, err := DateOptions("2026-11-03", "2026-11", "newest"); err != nil || OrderOf(opts) != OrderNewest {
		t.Errorf("a day in the month that ends the time: %v, %v", opts, err)
	}

	// A year or a month stands for all of it, at both ends.
	in := NewMetadataFilterEngine(dateFilters(SearchConfig{DateFrom: "2026-11", DateTo: "2026-11"}))
	for date, want := range map[string]bool{
		"2026-10-31T23:59": false, "2026-11-01": true, "2026-11-30T23:59": true, "2026-12-01": false, "2026-11": true,
	} {
		if got := in.Match(map[string]any{MetaDate: date}); got != want {
			t.Errorf("%s in November: %v", date, got)
		}
	}
	if in.Match(map[string]any{"source": "a.txt"}) {
		t.Error("a passage without a date is in November")
	}
}

func TestCompareOrdered(t *testing.T) {
	for _, tc := range []struct {
		a, b any
		want int
	}{
		{1, 2, -1}, {5, 5, 0}, {10, 5, 1}, {1.5, 2.5, -1}, {int64(7), float32(7), 0},
		{"10", 9, 1}, {"10", "9", 1}, {" 3.5 ", 3.5, 0}, // numbers, also as text
		{"2026-12-15", "2026-01-31", 1}, {"2026-12-15", "2026-12-15T10:00", -1}, {"2026-11-30", "2026-11~", -1}, // dates
		{"abc", "abd", -1}, {"b", 10, 1}, {"10px", "9", -1}, // text, when one side is no number
	} {
		if got := compareOrdered(tc.a, tc.b); got != tc.want {
			t.Errorf("compareOrdered(%v, %v) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestWithDate(t *testing.T) {
	written := time.Date(2024, 3, 9, 14, 5, 0, 0, time.Local).UnixNano()
	for _, tc := range []struct {
		name     string
		md       map[string]any
		source   string
		written  int64
		date, by string
	}{
		{"stated for it", map[string]any{MetaDate: "2026-12-15T10:00"}, "2023-05 bill.eml", written, "2026-12-15T10:00", DateFromDocument},
		{"in the name", map[string]any{}, "Bills/2023-05 electricity.pdf", written, "2023-05-01", DateFromName},
		{"in the folders", map[string]any{}, "Bills/2023/05/electricity.pdf", written, "2023-05-01", DateFromName},
		{"a month in words", map[string]any{}, "Kira Mayıs 2023.pdf", written, "2023-05-01", DateFromName},
		{"a day in the name", map[string]any{}, "scan 14.05.2023.pdf", written, "2023-05-14", DateFromName},
		{"the file", map[string]any{}, "notes.md", written, "2024-03-09T14:05", DateFromFile},
		{"a year is no date", map[string]any{}, "report 2023.pdf", written, "2024-03-09T14:05", DateFromFile},
		{"its own source is kept", map[string]any{MetaDate: "2026-01-02", MetaDateSource: "plugin"}, "a.pdf", written, "2026-01-02", "plugin"},
	} {
		got := withDate(tc.md, tc.source, tc.written, nil)
		if got[MetaDate] != tc.date || got[MetaDateSource] != tc.by {
			t.Errorf("%s: %v (%v), want %s (%s)", tc.name, got[MetaDate], got[MetaDateSource], tc.date, tc.by)
		}
	}
	md := map[string]any{"k": 1}
	if got := withDate(md, "", 0, nil); got[MetaDateSource] != DateFromAdding || passageDate(got) == "" || len(md) != 1 {
		t.Errorf("a passage that is not from a file: %v, its metadata %v", got, md)
	}
	// Text under the key that is no date of this form is left to its writer.
	other := map[string]any{MetaDate: "15.12.2026"}
	if got := withDate(other, "a.md", written, nil); !reflect.DeepEqual(got, other) || passageDate(got) != "" {
		t.Errorf("a date in another form: %v", got)
	}
}

func TestWithoutFileTimes(t *testing.T) {
	written := time.Date(2024, 3, 9, 14, 5, 0, 0, time.Local).UnixNano()
	made := func() time.Time { return time.Date(2023, 2, 1, 8, 0, 0, 0, time.Local) }
	shared := map[string]any{"k": 1}
	for _, c := range []struct {
		md     map[string]any
		source string
		made   func() time.Time
		want   map[string]any
	}{
		{shared, "contract.md", nil, map[string]any{"k": 1}},
		{nil, "contract.md", nil, map[string]any{}},
		{nil, "2026-01-31 contract.md", nil, map[string]any{MetaDate: "2026-01-31", MetaDateSource: DateFromName}},
		{nil, "contract.pdf", made, map[string]any{MetaDate: "2023-02-01T08:00", MetaDateSource: DateFromProps}},
		{map[string]any{MetaDate: "2026-12-15T10:00"}, "a.eml", nil, map[string]any{MetaDate: "2026-12-15T10:00", MetaDateSource: DateFromDocument}},
		{map[string]any{MetaDate: "15.12.2026"}, "a.md", nil, map[string]any{MetaDate: "15.12.2026"}},
	} {
		items := []Item{{Metadata: c.md}}
		WithoutFileTimes(items)
		if got := withDate(items[0].Metadata, c.source, written, c.made); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", c.source, got, c.want)
		}
	}
	if len(shared) != 1 {
		t.Errorf("the metadata of the caller was changed: %v", shared)
	}
}

func invoiceItems() []Item {
	items := []Item{
		plainItem("bills/2026-01 internet.txt", "Fatura. Fiber internet abonelik bedeli 399 TL."),
		plainItem("bills/2026-08 internet.txt", "Fatura. Fiber internet abonelik bedeli 499 TL."),
		plainItem("bills/2026-10 internet.txt", "Fatura. Fiber internet abonelik bedeli 499 TL. Modem kirası 40 TL."),
		plainItem("bills/2026-12 dogalgaz.txt", "Fatura. Doğalgaz tüketim bedeli 900 TL."),
		// Only the lines of this invoice have the word, only its head says what it is.
		datedItem("e/a1.xml", "2026-11-05", "Fatura FTR1. Satıcı: Yıldırım Telekom."),
		datedItem("e/a1.xml", "2026-11-05", "Fiber internet abonelik bedeli 529 TL."),
		datedItem("notes.txt", "2025-03-01T08:00", "İnternet faturası gecikti, hat kapandı."),
	}
	for i := range 30 {
		items = append(items, datedItem("other/"+string(rune('a'+i))+".txt", "2026-06-15", "Toplantı notu: bakım ve temizlik konuşuldu."))
	}
	return items
}

func TestSearchInOrder(t *testing.T) {
	ctx := context.Background()
	s := builtSearcher(t, invoiceItems())
	files := func(query string, opts ...SearchOption) []string {
		t.Helper()
		rs, err := s.Search(ctx, query, opts...)
		if err != nil {
			t.Fatalf("%q: %v", query, err)
		}
		for i := 1; i < len(rs); i++ {
			if rs[i].Score > rs[i-1].Score {
				t.Errorf("%q: the scores do not fall: %v", query, rs)
			}
		}
		return resultFiles(rs)
	}
	for _, tc := range []struct {
		name, query string
		opts        []SearchOption
		want        []string
	}{
		{"newest", "internet faturası", []SearchOption{WithOrder(OrderNewest), WithTopK(4)},
			[]string{"e/a1.xml", "e/a1.xml", "bills/2026-10 internet.txt", "bills/2026-08 internet.txt"}},
		{"one per file", "internet faturası", []SearchOption{WithOrder(OrderNewest), WithTopK(3), WithOnePerFile(true)},
			[]string{"e/a1.xml", "bills/2026-10 internet.txt", "bills/2026-08 internet.txt"}},
		{"oldest", "internet faturası", []SearchOption{WithOrder(OrderOldest), WithTopK(2)},
			[]string{"notes.txt", "bills/2026-01 internet.txt"}},
		{"in a time", "internet faturası", []SearchOption{WithOrder(OrderNewest), WithDates("2026-08", "2026-10"), WithTopK(5)},
			[]string{"bills/2026-10 internet.txt", "bills/2026-08 internet.txt"}},
		{"with a filter", "internet faturası", []SearchOption{WithOrder(OrderOldest), WithTopK(1),
			WithMetadataFilter(MetadataFilter{Field: "source", Operator: OpStartsWith, Value: "bills/"})},
			[]string{"bills/2026-01 internet.txt"}},
		{"another word", "doğalgaz faturası", []SearchOption{WithOrder(OrderNewest), WithTopK(1)}, []string{"bills/2026-12 dogalgaz.txt"}},
		{"no query", "", []SearchOption{WithOrder(OrderNewest), WithTopK(1)}, []string{"bills/2026-12 dogalgaz.txt"}},
		{"no query, a filter", " ", []SearchOption{WithOrder(OrderOldest), WithTopK(1),
			WithMetadataFilter(MetadataFilter{Field: "source", Operator: OpStartsWith, Value: "bills/"})},
			[]string{"bills/2026-01 internet.txt"}},
	} {
		if got := files(tc.query, tc.opts...); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}

	// Dates alone keep the order of the search.
	rs, err := s.Search(ctx, "internet faturası", WithDates("2026-08", "2026-11"), WithTopK(10))
	if err != nil || len(rs) != 4 {
		t.Fatalf("from August to November: %v, %v", resultFiles(rs), err)
	}
	for _, r := range rs {
		if d := passageDate(r.Metadata); d < "2026-08" || d > "2026-11~" {
			t.Errorf("%s is dated %s", resultFile(r), d)
		}
	}
	// With "or" between the filters of the caller the dates still hold.
	or := []SearchOption{WithTopK(10), WithDates("2026-12", ""), WithMetadataFilters([]MetadataFilter{
		{Field: "source", Operator: OpContains, Value: "dogalgaz"}, {Field: "source", Operator: OpContains, Value: "2026-01"}}, "or")}
	if got := files("fatura", or...); !reflect.DeepEqual(got, []string{"bills/2026-12 dogalgaz.txt"}) {
		t.Errorf("or between filters, and a date: %v", got)
	}
	// Words that the index does not know: what the search finds, by date.
	rs, err = s.Search(ctx, "zzzz qqqq", WithOrder(OrderNewest), WithTopK(8))
	if err != nil || len(rs) < 2 {
		t.Fatalf("unknown words: %v, %v", rs, err)
	}
	if !slices.IsSortedFunc(rs, func(a, b SearchResult) int {
		return compareDates(OrderNewest, passageDate(a.Metadata), passageDate(b.Metadata))
	}) {
		t.Errorf("unknown words are not by date: %v", resultFiles(rs))
	}
	if compareDates(OrderNewest, "", "2020-01-01") <= 0 || compareDates(OrderOldest, "", "2020-01-01") <= 0 || compareDates(OrderOldest, "2020-01-01", "2021") >= 0 {
		t.Error("a passage without a date is not last, or the oldest not first")
	}
}

// An index of an earlier release has no dates: a search by date says so instead of
// finding nothing.
func TestSearchByDateWithoutDates(t *testing.T) {
	ctx := context.Background()
	cfg, emb := builtIndex(t, invoiceItems())
	if meta, err := GetIndexMeta(cfg.IndexDir, "idx"); err != nil || !meta.Dated {
		t.Fatalf("a new index is not marked as dated: %+v, %v", meta, err)
	}
	db, err := sql.Open("sqlite", filepath.Join(cfg.IndexDir, "idx", "idx.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE passages SET meta = json_remove(meta, '$.date', '$.date_source')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := UpdateIndexMeta(cfg.IndexDir, "idx", func(m *IndexMeta) { m.Dated = false }); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(cfg, emb)
	if err := s.Load(ctx, "idx"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if rs, err := s.Search(ctx, "internet faturası"); err != nil || len(rs) == 0 {
		t.Errorf("a search without dates: %v, %v", rs, err)
	}
	for _, opt := range []SearchOption{WithOrder(OrderNewest), WithDates("2026", "")} {
		if _, err := s.Search(ctx, "internet faturası", opt); !errors.Is(err, ErrNoDates) || !strings.Contains(err.Error(), "gleann index rebuild idx") {
			t.Errorf("a search by date in an index without dates: %v", err)
		}
	}
}

func TestOrderAcrossIndexes(t *testing.T) {
	all, half := 1.0, 0.6
	r := func(index, file, date string, dated *float64, score float32) SearchResult {
		return SearchResult{Score: score, Metadata: map[string]any{"source": file, indexMetaKey: index, MetaDate: date}, dated: dated}
	}
	in := []SearchResult{
		r("a", "a-old", "2026-01-01", &all, 0.9), r("b", "b-half", "2026-12-01", &half, 0.8), r("b", "b-new", "2026-11-01", &all, 0.7),
		r("a", "guide", "2026-12-20", nil, 0.6), r("a", "a-mid", "2026-06-01T09:00", &all, 0.5),
	}
	if got := resultFiles(OrderAcrossIndexes("", in)); !reflect.DeepEqual(got, resultFiles(in)) {
		t.Errorf("without an order: %v", got)
	}
	got := OrderAcrossIndexes(OrderNewest, in)
	if want := []string{"b-new", "a-mid", "a-old", "b-half", "guide"}; !reflect.DeepEqual(resultFiles(got), want) {
		t.Errorf("newest = %v, want %v", resultFiles(got), want)
	}
	for i, g := range got {
		if g.Score != in[i].Score {
			t.Errorf("the scores are not those of the places: %v", got)
		}
	}
	if got := resultFiles(OrderAcrossIndexes(OrderOldest, in)); got[0] != "a-old" || got[2] != "b-new" {
		t.Errorf("oldest = %v", got)
	}
	// No index knew the words: all results by date.
	none := []SearchResult{r("a", "x", "2026-01-01", nil, 0.9), r("b", "y", "2026-03-01", nil, 0.8), r("a", "z", "", nil, 0.7)}
	zero := 0.0
	for i := range none {
		none[i].dated = &zero
	}
	if got := resultFiles(OrderAcrossIndexes(OrderNewest, none)); !reflect.DeepEqual(got, []string{"y", "x", "z"}) {
		t.Errorf("without known words: %v", got)
	}
}

func TestResultDateNote(t *testing.T) {
	doc := SearchResult{Metadata: map[string]any{"source": "a.eml", MetaDate: "2026-12-15T10:00", MetaDateSource: DateFromDocument}}
	if got := doc.DateNote(); got != "Date: 2026-12-15 10:00 (stated in the document)" {
		t.Errorf("note %q", got)
	}
	code := SearchResult{Metadata: map[string]any{"source": "main.go", MetaDate: "2026-12-15T10:00", MetaDateSource: DateFromFile}}
	if got := code.DateNote(); got != "" {
		t.Errorf("source code has the note %q", got)
	}
	if got := formatResultWithOptions(doc, 1, false); !strings.HasPrefix(got, "[1] (source: a.eml, dated 2026-12-15 10:00)\n") {
		t.Errorf("the context of an answer starts %q", got)
	}
}

// TestPlannedSearchOfAForeignQuestion: the query of a plan is the question without its
// small words, too few to tell a language by. The language is read from the question as
// it was asked, and the documents are ordered by the words of the translation.
func TestPlannedSearchOfAForeignQuestion(t *testing.T) {
	ctx := context.Background()
	s := builtSearcher(t, invoiceItems())
	tr := &translator{fakeExpander: fakeExpander{out: "abonelik bedeli"}}
	plan := SearchPlan{Query: "subscription fee", Order: OrderNewest, asked: "which was my most recent subscription fee?"}
	rs, err := s.Search(ctx, plan.Query, append([]SearchOption{WithTopK(2), WithQueryTranslator(tr)}, plan.Options()...)...)
	if got := resultFiles(rs); err != nil || len(got) != 2 || got[0] != "e/a1.xml" || got[1] != "bills/2026-10 internet.txt" {
		t.Errorf("the newest documents with the translated words: %v, %v", got, err)
	}
	if len(tr.langs) == 0 {
		t.Error("the query of the plan was not translated")
	}
	alone := &translator{fakeExpander: fakeExpander{out: "abonelik bedeli"}}
	if _, err := s.Search(ctx, "subscription fee", WithTopK(2), WithQueryTranslator(alone), WithOrder(OrderNewest)); err != nil || len(alone.langs) != 0 {
		t.Errorf("two words without their question were translated: %v, %v", alone.langs, err)
	}
}
