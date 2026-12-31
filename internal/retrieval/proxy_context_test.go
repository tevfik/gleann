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

// TestContextFillsATime: the results of several indexes for a question about a time
// are cut to the size of K passages, not to K short ones (gleann.WithFilledTime).
func TestContextFillsATime(t *testing.T) {
	per := map[string][]gleann.SearchResult{}
	for _, name := range []string{"bills", "mails"} {
		for i := range 6 {
			per[name] = append(per[name], gleann.SearchResult{ID: int64(i), Text: name, Score: 1})
		}
	}
	in := BuildInput{PerIndex: per, Names: []string{"bills", "mails"}, K: 5}
	if got := len(Build(in).Passages); got != 5 {
		t.Errorf("%d passages, want 5", got)
	}
	in.Search = []gleann.SearchOption{gleann.WithFilledTime(), gleann.WithDates("2026", "")}
	if got := len(Build(in).Passages); got != 12 {
		t.Errorf("a question about a time: %d passages, want all 12", got)
	}
}
