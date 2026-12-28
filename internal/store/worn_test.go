package store

import (
	"context"
	"fmt"
	"testing"

	"github.com/tevfik/gleann/internal/analysis"
)

// FTS5 keeps deleted rows in its counters. Worn sees them, and Rebuild and
// ReplaceAll start them again, so that a word in every passage weighs nothing.
func TestWorn(t *testing.T) {
	s, ctx, an := openTestStore(t), context.Background(), analysis.New("")
	save := func(from, to int) {
		t.Helper()
		for i := from; i < to; i++ {
			text := fmt.Sprintf("invoice number%d", i%40)
			if _, err := s.ApplySource(ctx, SourceDelta{Source: fmt.Sprint("f", i%40), Passages: []NewPassage{{Text: text, Kind: "code", Tokens: text}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(when string, want bool) {
		t.Helper()
		if worn, err := s.Worn(ctx); err != nil || worn != want {
			t.Errorf("%s: worn %v, %v", when, worn, err)
		}
		hits, err := s.Search(ctx, LexQuery{Text: "invoice", Analyzer: an}, 1)
		if err != nil || len(hits) != 1 || (hits[0].Score > 0.01) != want {
			t.Errorf("%s: a word of every passage scores %v, %v", when, hits, err)
		}
	}
	save(0, 40)
	check("new", false)
	save(0, 400)
	check("saved often", true)
	if err := s.Rebuild(ctx, an); err != nil {
		t.Fatal(err)
	}
	check("rebuilt", false)
	save(0, 400)
	if err := s.ReplaceAll(ctx, func(add func(SourcedPassage) error) error {
		for i := range 40 {
			if err := add(SourcedPassage{Source: fmt.Sprint("f", i), NewPassage: NewPassage{Text: "invoice", Kind: "code", Tokens: "invoice"}}); err != nil {
				return err
			}
		}
		return nil
	}, nil); err != nil {
		t.Fatal(err)
	}
	check("replaced", false)
}
