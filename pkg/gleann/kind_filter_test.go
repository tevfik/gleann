package gleann

import (
	"context"
	"strings"
	"testing"
)

func TestIsDocumentPassage(t *testing.T) {
	tests := []struct {
		name string
		meta map[string]any
		want bool
	}{
		{"nil metadata", nil, false},
		{"empty metadata", map[string]any{}, false},
		{"kind docs", map[string]any{"kind": "docs"}, true},
		{"kind doc", map[string]any{"kind": "doc"}, true},
		{"kind documentation", map[string]any{"kind": "documentation"}, true},
		{"kind DOCS uppercase", map[string]any{"kind": " DOCS "}, true},
		{"kind code overrides pdf ext", map[string]any{"kind": "code", "ext": ".pdf"}, false},
		{"kind code overrides source", map[string]any{"kind": "code", "source": "a.md"}, false},
		{"doc_format non-empty", map[string]any{"doc_format": "pdf"}, true},
		{"doc_format blank", map[string]any{"doc_format": "   "}, false},
		{"ext pdf", map[string]any{"ext": ".pdf"}, true},
		{"ext PDF upper", map[string]any{"ext": ".PDF"}, true},
		{"ext docx", map[string]any{"ext": ".docx"}, true},
		{"ext xlsx", map[string]any{"ext": ".xlsx"}, true},
		{"ext pptx", map[string]any{"ext": ".pptx"}, true},
		{"ext epub", map[string]any{"ext": ".epub"}, true},
		{"ext html", map[string]any{"ext": ".html"}, true},
		{"ext odt", map[string]any{"ext": ".odt"}, true},
		{"ext rtf", map[string]any{"ext": ".rtf"}, true},
		{"ext csv", map[string]any{"ext": ".csv"}, true},
		{"ext md", map[string]any{"ext": ".md"}, true},
		{"ext go", map[string]any{"ext": ".go"}, false},
		{"source pdf", map[string]any{"source": "filings/10k_2023.PDF"}, true},
		{"source docx", map[string]any{"source": "reports/summary.docx"}, true},
		{"file pptx", map[string]any{"file": "slides/deck.pptx"}, true},
		{"source go", map[string]any{"source": "pkg/server/handler.go"}, false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isDocumentPassage(tc.meta); got != tc.want {
				t.Errorf("isDocumentPassage(%v) = %v, want %v", tc.meta, got, tc.want)
			}
		})
	}
}

func TestSearchKindDocsIncludesChunkerAndOfficeFormats(t *testing.T) {
	dir := t.TempDir()
	b, emb := newFormat2Builder(t, dir, 8)
	const text = "consolidated revenue growth fiscal year guidance"
	items := []Item{
		{Text: text, Metadata: map[string]any{"source": "src/calc.go", "kind": "code"}},
		{Text: text, Metadata: map[string]any{"source": "src/util.py"}},
		{Text: text, Metadata: map[string]any{"source": "docs/guide.md", "kind": "docs"}},
		{Text: text, Metadata: map[string]any{"source": "filings/acme_10k.pdf"}},
		{Text: text, Metadata: map[string]any{"source": "reports/q4.docx"}},
		{Text: text, Metadata: map[string]any{"source": "notes/noext", "doc_format": "pdf"}},
	}
	for i := range items { // the same words, but no copies of each other
		items[i].Text += strings.Repeat(".", i+1)
	}
	if err := b.Build(context.Background(), "kindmix", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
	if err := s.Load(context.Background(), "kindmix"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ctx := context.Background()
	docs, err := s.Search(ctx, text, WithTopK(20), WithHybridAlpha(0.7), WithKind("docs"))
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 4 {
		t.Fatalf("kind=docs returned %d results (%v), want 4", len(docs), sourcesOf(docs))
	}
	for _, want := range []string{"docs/guide.md", "filings/acme_10k.pdf", "reports/q4.docx", "notes/noext"} {
		if rankOf(docs, want) < 0 {
			t.Errorf("kind=docs missing %s in %v", want, sourcesOf(docs))
		}
	}

	code, err := s.Search(ctx, text, WithTopK(20), WithHybridAlpha(0.7), WithKind("code"))
	if err != nil {
		t.Fatal(err)
	}
	if len(code) != 2 {
		t.Fatalf("kind=code returned %d results (%v), want 2", len(code), sourcesOf(code))
	}
	for _, leak := range []string{"docs/guide.md", "filings/acme_10k.pdf", "reports/q4.docx", "notes/noext"} {
		if rankOf(code, leak) >= 0 {
			t.Errorf("kind=code leaked doc %s in %v", leak, sourcesOf(code))
		}
	}
}
