package main

import "testing"

func TestFirstPositionalSkipsFlagsAndTheirValues(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{nil, ""},
		{[]string{"docs"}, "docs"},
		{[]string{"--classic", "docs"}, "docs"},
		{[]string{"--llm-model", "m", "docs", "other"}, "docs"},
		{[]string{"--llm-model=m", "docs"}, "docs"},
		{[]string{"--classic", "--llm-model", "m"}, ""},
		{[]string{"--classic", "--", "docs"}, "docs"},
		{[]string{"--"}, ""},
	}
	for _, tc := range tests {
		if got := firstPositional(tc.args, chatFlags); got != tc.want {
			t.Errorf("%q: %q, want %q", tc.args, got, tc.want)
		}
	}
}
