package gleann

import (
	"context"
	"testing"
)

func TestSearchGivesTurkishLettersBack(t *testing.T) {
	ctx := context.Background()
	s := twoLanguageIndex(t, turkishDocs)
	for query, want := range map[string]string{
		"yillik izin suresi":            "yıllık izin süresi",
		"Toplanti, 'klasorde' sozlesme": "Toplantı, 'klasorde' sözleşme",
		"Ev'e yillik.":                  "Ev'e yıllık.",
		"yillik":                        "yıllık",
		"yıllik sure":                   "yıllik sure",                  // typed with a Turkish letter
		"what is the sure":              "what is the sure",             // English
		"which sozlesme":                "which sozlesme",               // one English word is enough
		"yillik toplanti.md sureHakki":  "yıllık toplanti.md sureHakki", // names
		"":                              "",
	} {
		if got := s.withTurkishLetters(ctx, query); got != want {
			t.Errorf("%q became %q, want %q", query, got, want)
		}
	}
	rr := &queryRecorder{}
	if _, err := s.Search(ctx, "yillik izin", WithReranker(true), WithCustomReranker(rr)); err != nil || rr.query != "yıllık izin" {
		t.Errorf("reranked for %q, %v", rr.query, err)
	}
	if got := twoLanguageIndex(t, englishDocs).withTurkishLetters(ctx, "yillik izin"); got != "yillik izin" {
		t.Errorf("an index of English text: %q", got)
	}
	s.scorer.(*FTSScorer).Close()
	if got := s.withTurkishLetters(ctx, "yillik izin"); got != "yillik izin" {
		t.Errorf("closed: %q", got)
	}
}

// queryRecorder is a reranker that keeps the query it was asked with.
type queryRecorder struct{ query string }

func (r *queryRecorder) Rerank(_ context.Context, query string, results []SearchResult, _ int) ([]SearchResult, error) {
	r.query = query
	return results, nil
}
