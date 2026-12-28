package store

import (
	"context"
	"math"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/analysis"
)

func TestRowScorer(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "x.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	an := analysis.New("tr")
	table := "# staff.csv\n\n| Ad | Bölüm | Telefon |\n| --- | --- | --- |\n| Ayşe Kaya | Satış | 0531 737 54 45 |\n| Can Demir | Depo | 0532 111 22 33 |\n"
	if _, err := s.ApplySource(ctx, SourceDelta{Source: "staff.csv", Passages: []NewPassage{
		{Text: table, Kind: "prose", Tokens: LexTokens(an, "staff.csv", table, analysis.KindProse)}}}); err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]float64{
		"Ayşe Kaya telefon":    1,   // the header counts for every row
		"Ayşe Demir":           0.5, // two rows
		"staff Can Demir depo": 1,   // so does the name of the file
		"05317375445 satış":    1,   // numbers in their one form
		"kayanın telefonu":     1,   // another ending
		"Ayşe Kaya bilgisayar": 1,   // a word that the index does not know
		"satış depo Ayşe Can":  0.5, //
		"bilgisayar":           0,   //
		"":                     0,   //
	} {
		r, err := s.NewRowScorer(ctx, s.NewQuery(ctx, an, q, LexQueryOptions{}))
		if err != nil {
			t.Fatal(err)
		}
		if got := r.Share("staff.csv", table); math.Abs(got-want) > 1e-6 {
			t.Errorf("%q: share %.3f, want %.3f", q, got, want)
		}
	}
	s.Close()
	if _, err := s.NewRowScorer(ctx, LexQuery{Text: "Ayşe", Analyzer: an}); err == nil {
		t.Error("no error from a closed store")
	}
}
