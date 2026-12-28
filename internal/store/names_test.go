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
