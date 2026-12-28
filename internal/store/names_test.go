package store

import (
	"context"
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
	} {
		if got := SpellQueryDates(query[0], query[1] == "tr"); got != want {
			t.Errorf("SpellQueryDates(%q) = %q, want %q", query, got, want)
		}
	}
}
