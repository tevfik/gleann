package mcp

import (
	"slices"
	"testing"
)

func TestUnknownProfileTools(t *testing.T) {
	for profile, want := range map[string][]string{
		"": nil, "core": nil, "FULL": nil, "search,memory_search": nil, "symbol, recall": nil,
		"gleann_serach": {"gleann_serach"}, "search,,nope": {"nope"},
	} {
		if got := unknownProfileTools(profile); !slices.Equal(got, want) {
			t.Errorf("unknownProfileTools(%q) = %q, want %q", profile, got, want)
		}
	}
}
