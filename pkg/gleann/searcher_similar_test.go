package gleann

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

const rentalTemplate = "Rental contract between the owner and %s. The tenant uses the flat with care, does not disturb the neighbours and " +
	"takes part in the shared costs of the building. The rent is %s a month and is paid to the bank account by the fifth day of every month. " +
	"The contract starts on %s and runs for one year. Either side may end it in writing thirty days before."

func doc(file, text string) SearchResult {
	return SearchResult{Text: text, Metadata: map[string]any{"source": file}}
}

func TestMergeSimilar(t *testing.T) {
	kaya := fmt.Sprintf(rentalTemplate, "Deniz Kaya", "20000", "01.09.2026")
	edited := strings.Replace(kaya, "with care", "carefully", 1)
	raised := strings.Replace(kaya, "20000", "25000", 1)
	demir := fmt.Sprintf(rentalTemplate, "Selin Demir", "20000", "01.09.2026")

	for _, c := range []struct {
		name, query string
		in          []SearchResult
		want        []string
		similar     []string // of the first result
	}{
		{"an edited version", "when does the contract end", []SearchResult{doc("a_v2.docx", edited), doc("x.md", "short"), doc("a.docx", kaya), doc("a.pdf", kaya+" Signed.")},
			[]string{"a_v2.docx", "x.md"}, []string{"a.docx", "a.pdf"}},
		{"the query names one of them", "Kaya'nın kirası", []SearchResult{doc("kaya.docx", kaya), doc("demir.docx", demir)}, []string{"kaya.docx", "demir.docx"}, nil},
		{"another amount", "how much is the rent", []SearchResult{doc("a.docx", kaya), doc("a_v2.docx", raised)}, []string{"a.docx", "a_v2.docx"}, nil},
		{"another day with the same numbers", "how much is the rent", []SearchResult{doc("a.docx", strings.Replace(kaya, "01.09.2026", "09.09.2026", 1)), doc("b.docx", kaya+" See 09.2020, article 01.")},
			[]string{"a.docx", "b.docx"}, nil},
		{"passages of one file", "contract", []SearchResult{doc("a.docx", kaya), doc("a.docx", edited)}, []string{"a.docx", "a.docx"}, nil},
		{"code", "contract", []SearchResult{doc("a.go", kaya), doc("b.go", edited)}, []string{"a.go", "b.go"}, nil},
		{"short entries", "leave", []SearchResult{doc("a.md", "annual leave is fourteen days"), doc("b.md", "annual leave is fourteen days long")}, []string{"a.md", "b.md"}, nil},
		{"no file", "contract", []SearchResult{{Text: kaya}, {Text: edited}}, []string{"", ""}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := mergeSimilar(c.query, c.in)
			var files []string
			for _, r := range got {
				files = append(files, resultFile(r))
			}
			if !slices.Equal(files, c.want) || !slices.Equal(got[0].SimilarIn, c.similar) {
				t.Errorf("results %q with %q, want %q with %q", files, got[0].SimilarIn, c.want, c.similar)
			}
			if c.in[0].SimilarIn != nil {
				t.Error("the input was changed")
			}
		})
	}

	both := SearchResult{AlsoIn: []string{"b.md"}, Copies: 1, SimilarIn: []string{"c.md"}}
	if n := both.CopiesNote(); n != "Also in: b.md; Other versions (not the same text) in: c.md" {
		t.Error(n)
	}
	if got := mergeCopies("contract", []SearchResult{doc("a.md", kaya), doc("b.md", edited)}, SearchConfig{SeparateCopies: true}); len(got) != 2 {
		t.Error("WithSeparateCopies must keep versions apart")
	}
}

// Versions of a document take one place, and the search looks for more.
func TestSearchMergesVersions(t *testing.T) {
	dir := t.TempDir()
	b, emb := newFormat2Builder(t, dir, 8)
	base := fmt.Sprintf(rentalTemplate, "Deniz Kaya", "20000", "01.09.2026")
	var items []Item
	for i := range 40 {
		items = append(items, Item{Text: base + strings.Repeat(" revised", i+1), Metadata: map[string]any{"source": fmt.Sprintf("v%02d/contract.md", i)}})
	}
	for i := range 4 {
		items = append(items, Item{Text: fmt.Sprintf("note %d about the rental contract", i), Metadata: map[string]any{"source": fmt.Sprintf("n%d.md", i)}})
	}
	if err := b.Build(context.Background(), "versions", items); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(Config{IndexDir: dir, Backend: "hnsw"}, emb)
	if err := s.Load(context.Background(), "versions"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, alpha := range []float32{0, 0.7} {
		rs, err := s.Search(context.Background(), "rental contract", WithHybridAlpha(alpha), WithTopK(5))
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range rs {
			if strings.HasSuffix(resultFile(r), "/contract.md") {
				if n++; len(r.SimilarIn) == 0 {
					t.Errorf("alpha %v: %s names no other version", alpha, resultFile(r))
				}
			}
		}
		if n != 1 || len(rs) != 5 {
			t.Errorf("alpha %v: %q, want one version and the four notes", alpha, sourcesOf(rs))
		}
	}
}

func BenchmarkMergeSimilar(b *testing.B) {
	words := strings.Fields(strings.Repeat(rentalTemplate+" ", 5))
	var rs []SearchResult
	for i := range 50 {
		w := slices.Clone(words)
		for j := i % 7; j < len(w); j += 4 {
			w[j] = fmt.Sprint("w", i*j)
		}
		rs = append(rs, doc(fmt.Sprint(i, ".md"), strings.Join(w, " ")))
	}
	for b.Loop() {
		mergeSimilar("rental contract", rs)
	}
}
