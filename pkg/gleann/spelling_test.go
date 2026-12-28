package gleann

import (
	"context"
	"strings"
	"testing"
)

func TestSearchCorrectsTypingErrors(t *testing.T) {
	initTestHNSW()
	ctx, dir := context.Background(), t.TempDir()
	cfg := Config{IndexDir: dir, Backend: "hnsw", SearchConfig: DefaultConfig().SearchConfig}
	emb := &testEmbedder{dim: 8}
	b, err := NewBuilder(cfg, emb)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Build(ctx, "idx", []Item{
		{Text: "electricity invoice for march, amount due", Metadata: map[string]any{"source": "power.md"}},
		{Text: "water statement of april, please keep", Metadata: map[string]any{"source": "water.md"}},
		{Text: "minutes of the garden committee, nadir whose kimdin", Metadata: map[string]any{"source": "garden.md"}},
	}); err != nil {
		t.Fatal(err)
	}
	s := NewSearcher(cfg, emb)
	if err := s.Load(ctx, "idx"); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for query, want := range map[string]string{
		"electricty march":                 "electricity march",
		"the Invocie, (march)?":            "the invoice, (march)?",
		"gardne comittee":                  "garden committee", // all unknown words are near one
		"electricity march":                "electricity march",
		"march water nedir":                "march water nedir", // question words are no errors
		"march water kimden":               "march water kimden",
		"where march water":                "where march water",
		"stat march":                       "stat march",                       // too short
		"statement2 march":                 "statement2 march",                 // a digit
		"invoceTotal":                      "invoceTotal",                      // an identifier
		"elektrik faturasi minutez nerede": "elektrik faturasi minutez nerede", // another language
		"":                                 "",
	} {
		var st SearchStatus
		if got := s.correctSpelling(ctx, query, SearchConfig{Status: &st}); got != want {
			t.Errorf("correctSpelling(%q) = %q, want %q", query, got, want)
		}
		if (len(st.Notices()) > 0) != (query != want) {
			t.Errorf("%q: notices %q", query, st.Notices())
		}
	}
	var st SearchStatus
	rs, err := s.Search(ctx, "gardne", WithTopK(1), WithSearchStatus(&st))
	if err != nil || len(rs) != 1 || rs[0].Metadata["source"] != "garden.md" {
		t.Errorf("results %+v, %v", rs, err)
	}
	if n := st.SpellingNotice(); !strings.Contains(n, `"garden" for "gardne"`) {
		t.Errorf("notice %q", n)
	}
	st.Reset()
	if len(st.Notices()) != 0 || (*SearchStatus)(nil).SpellingNotice() != "" {
		t.Error("a cleared status has notices")
	}
	// Without a word index, or with a closed one, the query stays as it is.
	s.scorer.(*FTSScorer).Close()
	if got := s.correctSpelling(ctx, "gardne", SearchConfig{}); got != "gardne" {
		t.Errorf("closed: %q", got)
	}
	s.scorer = nil
	if got := s.correctSpelling(ctx, "gardne", SearchConfig{}); got != "gardne" {
		t.Errorf("no word index: %q", got)
	}
}
