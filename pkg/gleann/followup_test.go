package gleann

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSearchFollowUp(t *testing.T) {
	var asked []string
	search := func(q string) ([]SearchResult, error) {
		asked = append(asked, q)
		if strings.Contains(q, "Turna") {
			return []SearchResult{{ID: 1, Text: "turna"}, {ID: 2, Text: "both"}, {ID: 3, Text: "c"}}, nil
		}
		return []SearchResult{{ID: 9, Text: "own"}, {ID: 2, Text: "both"}, {ID: 8, Text: "d"}}, nil
	}
	ids := func(rs []SearchResult) (out []int64) {
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return
	}
	long := "Turna " + strings.Repeat("x", 1000)
	for name, tc := range map[string]struct {
		earlier  []string
		searches []string
		want     []int64
	}{
		"first question": {nil, []string{"Who leads it?"}, []int64{9, 2, 8}},
		"same question":  {[]string{"Who leads it?", " "}, []string{"Who leads it?"}, []int64{9, 2, 8}},
		"follow-up":      {[]string{"What is Turna?"}, []string{"Who leads it?", "What is Turna? Who leads it?"}, []int64{9, 1, 2}},
		"last three":     {[]string{"0", "a Turna", "b", "c"}, []string{"Who leads it?", "a Turna b c Who leads it?"}, []int64{9, 1, 2}},
		"long text":      {[]string{long}, []string{"Who leads it?", long[:followUpChars] + "... Who leads it?"}, []int64{9, 1, 2}},
	} {
		t.Run(name, func(t *testing.T) {
			asked = nil
			rs, err := SearchFollowUp(tc.earlier, "Who leads it?", search)
			if err != nil || !slices.Equal(ids(rs), tc.want) || !slices.Equal(asked, tc.searches) {
				t.Errorf("results %v, %v, searches %q", ids(rs), err, asked)
			}
		})
	}
	for _, failing := range []string{"Who", "Turna"} {
		_, err := SearchFollowUp([]string{"Turna"}, "Who?", func(q string) ([]SearchResult, error) {
			if strings.HasPrefix(q, failing) {
				return nil, errors.New("down")
			}
			return nil, nil
		})
		if err == nil {
			t.Errorf("no error although the search of %q fails", failing)
		}
	}
}
