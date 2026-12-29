package retrieval

import (
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// TestContextNamesTheDatesOfDocuments: the header of a passage of a document says when
// the document is from, so that the model can tell the newer one; source code has no
// such date.
func TestContextNamesTheDatesOfDocuments(t *testing.T) {
	hit := func(source, kind, date string) gleann.SearchResult {
		return gleann.SearchResult{Text: "text of " + source, Score: 1, Metadata: map[string]any{"source": source, "kind": kind, "date": date}}
	}
	one := Build(BuildInput{
		PerIndex: map[string][]gleann.SearchResult{"bills": {hit("gas.xml", "docs", "2026-12-27"), hit("mail.eml", "docs", "2026-12-28T09:30"), hit("main.go", "code", "2026-12-29")}},
		Names:    []string{"bills"}, K: 3, Single: true,
	})
	for _, want := range []string{"(source: gas.xml, dated 2026-12-27)", "(source: mail.eml, dated 2026-12-28 09:30)", "(source: main.go)"} {
		if !strings.Contains(one.Context, want) {
			t.Errorf("the context lacks %q:\n%s", want, one.Context)
		}
	}
	several := Build(BuildInput{
		PerIndex: map[string][]gleann.SearchResult{"bills": {hit("gas.xml", "docs", "2026-12-27")}, "notes": {hit("old.md", "docs", "")}},
		Names:    []string{"bills", "notes"}, K: 2,
	})
	for _, want := range []string{"(index: bills, source: gas.xml, dated 2026-12-27)", "(index: notes, source: old.md)"} {
		if !strings.Contains(several.Context, want) {
			t.Errorf("the context lacks %q:\n%s", want, several.Context)
		}
	}
}
