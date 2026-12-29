package gleann

import (
	"errors"
	"maps"
	"testing"
)

func TestMatchTreeDoc(t *testing.T) {
	docs := []TreeSearchDoc{
		{Path: "docs/guide.md", label: "web:guide.md"},
		{Path: "docs/guide.md", label: "api:guide.md"},
		{Path: "README.md"},
	}
	for path, want := range map[string]int{
		"api:guide.md":   1,
		" WEB:guide.md ": 0,
		"docs/guide.md":  0,
		"readme.md":      2,
		"guide.md":       0, // the end of a path
		"./README.md":    2, // a path that ends in the document
	} {
		if got := matchTreeDoc(docs, path); got != &docs[want] {
			t.Errorf("%q matched %+v, want document %d", path, got, want)
		}
	}
	for _, path := range []string{"", "other.txt"} {
		if got := matchTreeDoc(docs, path); got != nil {
			t.Errorf("%q matched %+v", path, got)
		}
		if got := matchTreeDoc(docs[2:], path); got != &docs[2] {
			t.Errorf("%q among one document: %+v", path, got)
		}
	}
}

func TestTopScores(t *testing.T) {
	scores := map[int64]float32{1: 0.5, 2: 0.9, 3: 0.5, 4: 0.1}
	if got := topScores(scores, 2); !maps.Equal(got, map[int64]float32{2: 0.9, 1: 0.5}) {
		t.Errorf("two best = %v; the lower ID wins a tie", got)
	}
	if got := topScores(scores, 4); len(got) != 4 {
		t.Errorf("all = %v", got)
	}
}

func TestCommonTitle(t *testing.T) {
	entry := func(file, title string) SearchResult {
		return SearchResult{Text: file + " > # " + title + "\n- Date: 2026-03-01 10:00\n\nbody", Metadata: map[string]any{"source": file}}
	}
	a, b := entry("a.ics", "Standup"), entry("b.ics", "Review")
	for _, tc := range []struct {
		name    string
		results []SearchResult
		want    string
	}{
		{"most of them", []SearchResult{a, a, b}, "Standup"},
		{"no majority", []SearchResult{a, b, entry("c.ics", "Lunch"), entry("d.ics", "Demo")}, ""},
		{"other files do not count", []SearchResult{{Text: "x", Metadata: map[string]any{"source": "x.md"}}, b}, "Review"},
		{"none", nil, ""},
	} {
		if got := commonTitle(tc.results, eventEntries); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCodePage(t *testing.T) {
	for n, want := range map[uint64]string{
		65001: "utf-8", 1254: "windows-1254", 28599: "iso-8859-9", 932: "shift_jis", 936: "gbk", 949: "euc-kr", 950: "big5",
		0: "", 1200: "", 1<<32 | 1254: "windows-1254",
	} {
		if got := codePage(n); got != want {
			t.Errorf("code page %d = %q, want %q", n, got, want)
		}
	}
}

type searchOnlyGraph struct {
	GraphDB
	found []Callee
	err   error
}

func (g searchOnlyGraph) SymbolSearch(string) ([]Callee, error) { return g.found, g.err }

// A graph that only searches by substring still finds the symbols of a name.
func TestSymbolsNamedWithoutALookup(t *testing.T) {
	g := searchOnlyGraph{found: []Callee{{FQN: "pkg.LoadAll"}, {FQN: "pkg.Load"}, {FQN: "pkg.Store.Load"}, {FQN: "pkg.ReLoad"}}}
	got, err := SymbolsNamed(g, "Load")
	if err != nil || len(got) != 2 || got[0].FQN != "pkg.Load" || got[1].FQN != "pkg.Store.Load" {
		t.Errorf("Load = %v, %v", got, err)
	}
	if got, _ := SymbolsNamed(g, "pkg.Load"); len(got) != 1 || got[0].FQN != "pkg.Load" {
		t.Errorf("the full name = %v", got)
	}
	if _, err := SymbolsNamed(searchOnlyGraph{err: errors.New("closed")}, "Load"); err == nil {
		t.Error("the error of the graph was lost")
	}
}

func TestSearchTrace(t *testing.T) {
	c := &LeannChat{}
	c.annotateSearchTrace(5, nil) // tracing is off
	if c.LastTrace() != nil {
		t.Error("a trace appeared")
	}
	c.lastTrace = &RAGTrace{}
	c.annotateSearchTrace(12, []SearchResult{{}, {Reranked: true}})
	if tr := c.LastTrace(); tr.RetrievalMs != 12 || !tr.RerankerApplied {
		t.Errorf("trace = %+v", tr)
	}
}
