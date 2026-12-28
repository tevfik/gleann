package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/analysis"
)

func TestPassageName(t *testing.T) {
	for source, want := range map[string]string{
		"Bills/2023-05 electricity.pdf":       "Bills 2023-05 electricity (May Mayıs 2023)",
		"Araba/kasko_poliçesi.docx":           "Araba kasko poliçesi",
		`Belgeler\Ev\kira sözleşmesi.odt`:     "Belgeler Ev kira sözleşmesi",
		"scan 20231204.pdf":                   "scan 20231204 (December Aralık 2023)",
		"fatura 03.10.2024.txt":               "fatura 03.10.2024 (October Ekim 2024)",
		"notes/3.4.2021 meeting.md":           "notes 3.4.2021 meeting (April Nisan 2021)",
		"order 202399.txt":                    "order 202399",
		"part 120230512.txt":                  "part 120230512",
		"report 2023.md":                      "report 2023",
		"README.md":                           "README",
		"":                                    "",
		strings.Repeat("x", 300) + " end.txt": strings.Repeat("x", maxNameRunes-4) + " end",
	} {
		if got := PassageName(source, analysis.KindProse); got != want {
			t.Errorf("PassageName(%q) = %q, want %q", source, got, want)
		}
	}
	if got := PassageName("cmd/main.go", analysis.KindCode); got != "" {
		t.Errorf("source code has the name %q", got)
	}
}

// Names without words stay out of vectors, but can be searched for.
func TestWithName(t *testing.T) {
	for source, want := range map[string]string{
		"Bills/water.txt": "Bills water\ntext", "en/f_001.txt": "text", "2023-05.txt": "2023-05 (May Mayıs 2023)\ntext",
	} {
		if got := WithName(source, analysis.KindProse, "text"); got != want {
			t.Errorf("WithName(%q) = %q, want %q", source, got, want)
		}
	}
	if got := LexTokens(analysis.New(""), "en/f_001.txt", "text", analysis.KindProse); !strings.Contains(got, "001") {
		t.Errorf("tokens %q", got)
	}
}

func TestTextMonths(t *testing.T) {
	for text, want := range map[string]string{
		"paid 14.05.2023, due 1/6/2023":        " May Mayıs June Haziran",
		"2023-05-14 and 2023-05-20":            " May Mayıs",
		"period 05/2023":                       " May Mayıs",
		"on 05/14/2023":                        " May Mayıs", // no month 14
		"version 1.2.2023456, 1.10.1, 13/2023": "",
		"14 May 2023":                          "",
	} {
		if got := textMonths(text, analysis.KindProse); got != want {
			t.Errorf("textMonths(%q) = %q, want %q", text, got, want)
		}
	}
	if got := textMonths("14.05.2023", analysis.KindCode); got != "" {
		t.Errorf("source code: %q", got)
	}
}

// Rebuild writes the names, and only for prose.
func TestRebuildAddsNames(t *testing.T) {
	s, ctx, an := openTestStore(t), context.Background(), analysis.New("")
	for src, kind := range map[string]string{"bills/water.txt": "prose", "bills/water.go": "code"} {
		if _, err := s.ApplySource(ctx, SourceDelta{Source: src, Passages: []NewPassage{{Text: "amount due", Kind: kind, Tokens: "amount due"}}}); err != nil {
			t.Fatal(err)
		}
	}
	search := func() int {
		hits, err := s.Search(ctx, LexQuery{Text: "water", Analyzer: an}, 10)
		if err != nil {
			t.Fatal(err)
		}
		return len(hits)
	}
	if n := search(); n != 0 {
		t.Fatalf("%d hits before the names are there", n)
	}
	if err := s.Rebuild(ctx, an); err != nil {
		t.Fatal(err)
	}
	if n := search(); n != 1 {
		t.Errorf("%d hits for the name of a document, want 1", n)
	}
	// Another process that wanted the same finds it done.
	if _, err := s.writer.ExecContext(ctx, clearLex); err != nil {
		t.Fatal(err)
	}
	if err := s.Upgrade(ctx, an); err != nil || search() != 0 {
		t.Errorf("a current index was written again (%v)", err)
	}
	if err := s.SetMeta(ctx, "analyzer", "old"); err != nil {
		t.Fatal(err)
	}
	if err := s.Upgrade(ctx, an); err != nil || search() != 1 {
		t.Errorf("an old index was not written again (%v)", err)
	}
}

// A query that names a month gets the dates of a passage in its own words, and a
// date in a query the name of its month.
func TestSpellDates(t *testing.T) {
	const text = "Tarih: 14.05.2023, 2023-05-15, 05/2023, 05/16/2023, 14.06.2023, sürüm 99.88.2023"
	for query, want := range map[string]string{
		"mayıs 2023 faturası": "Tarih: 14.05.2023 (14 mayıs 2023), 2023-05-15 (15 mayıs 2023), 05/2023 (mayıs 2023), 05/16/2023 (16 mayıs 2023), 14.06.2023, sürüm 99.88.2023",
		"June bill":           "Tarih: 14.05.2023, 2023-05-15, 05/2023, 05/16/2023, 14.06.2023 (14 June 2023), sürüm 99.88.2023",
		"2023 faturası":       text,
		"":                    text,
	} {
		if got := SpellDates(query, text); got != want {
			t.Errorf("SpellDates(%q)\n got %q\nwant %q", query, got, want)
		}
	}
	for query, want := range map[[2]string]string{
		{"13.08.2023 fişi", "tr"}: "13.08.2023 (13 Ağustos 2023) fişi",
		{"bill of 08/2023", ""}:   "bill of 08/2023 (August 2023)",
		{"99.88.2023", ""}:        "99.88.2023",
		{"v1.2.3 and 2023", ""}:   "v1.2.3 and 2023",
		{"2023-05-14T10:00", ""}:  "2023-05-14 (14 May 2023) T10:00",
	} {
		if got := SpellQueryDates(query[0], query[1] == "tr"); got != want {
			t.Errorf("SpellQueryDates(%q) = %q, want %q", query, got, want)
		}
	}
}

func TestTextDays(t *testing.T) {
	for text, want := range map[string]string{
		"on 14.05.2023 and 2023-05-14":              "2023_05_14 2023_05_14",
		"14 Mayıs 2023, 1. mart 2024":               "2023_05_14 2024_03_01",
		"May 14, 2023; 3rd of June; June 3rd, 2024": "2023_05_14 2024_06_03",
		"05/14/2023 05/2023 Mayıs 2023":             "2023_05_14 2023_05 2023_05",
		"at 2023-05-14T10:00:00Z, 14th of May 2023": "2023_05_14 2023_05_14",
		"14\u00a0Mayıs\u00a02023; 14 Mayıs, 2023":   "2023_05_14 2023_05_14",
		"40.05.2023 room 14 since 2023, 14:05":      "",
		"version 1.2.3, port 2020":                  "",
	} {
		var got []string
		for _, d := range textDays(text) {
			got = append(got, d.word)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

// TestSearchDays: a day is found however the query and the text write it, in
// documents and in source code.
func TestSearchDays(t *testing.T) {
	ctx := context.Background()
	s, an := openTestStore(t), analysis.New("tr")
	add := func(source, text string, kind analysis.Kind) int64 {
		t.Helper()
		ids, err := s.ApplySource(ctx, SourceDelta{Source: source, File: FileRow{Hash: source}, Passages: []NewPassage{{Text: text, Kind: string(kind), Tokens: LexTokens(an, source, text, kind)}}})
		if err != nil {
			t.Fatal(err)
		}
		return ids[0]
	}
	digits := add("a.txt", "Randevu 2023-05-14 10:00", analysis.KindProse)
	words := add("b.txt", "Randevu, 14 Mayıs 2023", analysis.KindProse)
	code := add("c.json", `{"day": "2023-05-14"}`, analysis.KindCode)
	add("d.txt", "Randevu 2023-05-16 14:00", analysis.KindProse)
	names := []int64{digits, words, code}
	for _, name := range []string{"2023_05_14_fatura.pdf", "20230514 dekont.pdf", "fatura/2023/05/14 not.pdf", "14.05.2023.pdf"} {
		names = append(names, add(name, "Tutar 850 TL", analysis.KindProse))
	}
	names = append(names, add("e.json", `{"at": "2023-05-14T10:00:00Z"}`, analysis.KindCode))
	for _, query := range []string{"14.05.2023", "14 mayıs 2023", "May 14, 2023"} {
		hits, err := s.Search(ctx, s.NewQuery(ctx, an, query, LexQueryOptions{}), 10)
		var got []int64
		for _, h := range hits {
			got = append(got, h.ID)
		}
		slices.Sort(got)
		if err != nil || !slices.Equal(got, names) {
			t.Errorf("%q finds %v, %v", query, got, err)
		}
	}
	q := s.NewQuery(ctx, an, "14.05.2023 (14 Mayıs 2023) randevu", LexQueryOptions{})
	if len(q.Numbers) != 1 || strings.TrimSpace(strings.Trim(q.Text, " ()randevu")) != "" {
		t.Errorf("query %q %v", q.Text, q.Numbers)
	}
	for day, want := range map[int]bool{14: true, 15: false, 16: true} {
		if ok, err := s.HoldsDay(ctx, 2023, 5, day); err != nil || ok != want {
			t.Errorf("HoldsDay(%d) = %v, %v", day, ok, err)
		}
	}
	for _, c := range []struct {
		words       string
		year, month int
		want        bool
	}{{"Mayıs 2023", 2023, 5, true}, {"Nisan 2023", 2023, 4, false}, {"2023", 2023, 0, true}, {"2024", 2024, 0, false}} {
		if ok, err := s.HoldsMonth(ctx, s.NewQuery(ctx, an, c.words, LexQueryOptions{}), c.year, c.month); err != nil || ok != c.want {
			t.Errorf("HoldsMonth(%s) = %v, %v", c.words, ok, err)
		}
	}
}

// TestFrequentNumberStays: many passages can hold a date, as those of a calendar.
func TestFrequentNumberStays(t *testing.T) {
	s := openTestStore(t)
	applyTexts(t, s, "a.txt", []string{"x 2023_05", "y 2023_05", "z 2023_05", "x", "y"})
	got, err := s.filterDocFreq(context.Background(), [][]string{{"y"}, {"2023_05"}}, 1, 0.4, 0)
	if err != nil || len(got) != 2 {
		t.Errorf("kept %v, %v", got, err)
	}
}

func TestDays(t *testing.T) {
	for text, want := range map[string]string{
		"Kasım 2026, 14.05.2023 ve May 3, 2024; 2025-01-02T10:00, 07/2022": "[{2026 11 0} {2023 5 14} {2024 5 3} {2025 1 2} {2022 7 0}]",
		"14.13.2023 or 1.2.3 of maybe 2020":                                "[]", "": "[]",
	} {
		if got := fmt.Sprint(Days(text)); got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
	if m := (Day{2026, 11, 0}); !m.Holds(Day{2026, 11, 3}) || m.Holds(Day{2026, 10, 3}) || (Day{2026, 11, 4}).Holds(Day{2026, 11, 3}) || (Day{2026, 11, 4}).Holds(m) {
		t.Error("Holds")
	}
}
