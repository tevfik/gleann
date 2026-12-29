package mcp

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// The refactoring and bug prompts carry the callers of the symbols a search found.
func TestSummarizeGraphForResults(t *testing.T) {
	s := newImpactCallersServer(t)
	hit := func(fqn string) gleann.SearchResult {
		return gleann.SearchResult{Metadata: map[string]any{"fqn": fqn}}
	}
	inContext := gleann.SearchResult{GraphContext: &gleann.GraphContextInfo{Symbols: []gleann.SymbolNeighbors{{FQN: "pkg.NoTests"}, {FQN: ""}}}}

	got := s.summarizeGraphForResults(impactCallersIndex, []gleann.SearchResult{hit("hub.go:Hub"), hit("pkg.Hub"), inContext, hit("pkg.Nothing"), {}}, 5)
	for _, want := range []string{"`pkg.Hub`: direct callers=2", "pkg.CallerA", "pkg.CallerB", "`pkg.NoTests`: direct callers=1"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary lacks %q:\n%s", want, got)
		}
	}
	if one := s.summarizeGraphForResults(impactCallersIndex, []gleann.SearchResult{hit("pkg.Hub"), inContext}, 1); strings.Contains(one, "NoTests") {
		t.Errorf("more symbols than asked for:\n%s", one)
	}
	if none := s.summarizeGraphForResults("no-such-index", []gleann.SearchResult{hit("pkg.Hub")}, 5); none != "" {
		t.Errorf("summary of an index that does not exist: %q", none)
	}
}

func TestExpandRetrieveIndexes(t *testing.T) {
	s := newRetrieveServer(t)
	dir := s.currentConfig().IndexDir
	for _, name := range []string{"alpha", "beta"} {
		if err := gleann.UpdateIndexMeta(dir, name, func(m *gleann.IndexMeta) { m.Tags = []string{"food"} }); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.expandRetrieveIndexes(context.Background(), []string{"beta", "@food", "alpha"})
	if want := []string{"beta", "alpha"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("got %v, %v; want %v", got, err, want)
	}
	for _, bad := range []string{"@nothing", "../beta"} {
		if got, err := s.expandRetrieveIndexes(context.Background(), []string{bad}); err == nil {
			t.Errorf("%s was accepted: %v", bad, got)
		}
	}
}

func TestJSONNumbers(t *testing.T) {
	for _, tc := range []struct {
		in    any
		f     float64
		fOK   bool
		i     int
		iOK   bool
		label string
	}{
		{float64(3), 3, true, 3, true, "whole"},
		{2.5, 2.5, true, 0, false, "fraction"},
		{math.NaN(), 0, false, 0, false, "NaN"},
		{math.Inf(1), 0, false, 0, false, "infinity"},
		{int(7), 7, true, 7, true, "int"},
		{int64(8), 8, true, 8, true, "int64"},
		{"9", 0, false, 0, false, "text"},
	} {
		if f, ok := jsonFloat(tc.in); f != tc.f || ok != tc.fOK {
			t.Errorf("%s: jsonFloat = %v, %v", tc.label, f, ok)
		}
		if i, ok := jsonInt(tc.in); i != tc.i || ok != tc.iOK {
			t.Errorf("%s: jsonInt = %v, %v", tc.label, i, ok)
		}
	}
	if i, ok := jsonInt(json.Number("12")); i != 12 || !ok {
		t.Errorf("json.Number: %d, %v", i, ok)
	}
	if _, ok := jsonInt(json.Number("1.5")); ok {
		t.Error("json.Number 1.5 is no integer")
	}
	if f, ok := jsonFloat(float32(1.5)); f != 1.5 || !ok {
		t.Errorf("float32: %v, %v", f, ok)
	}
	if _, ok := jsonFloat(float32(math.Inf(-1))); ok {
		t.Error("float32 infinity was accepted")
	}
}
