package chunking

import (
	"strings"
	"testing"
)

func TestBuildContextHeader_DepthCap(t *testing.T) {
	if got := buildContextHeader(nil); got != "" {
		t.Errorf("empty path = %q, want empty", got)
	}
	got := buildContextHeader([]string{"A", "B"})
	if got != "# A > ## B" {
		t.Errorf("header = %q, want %q", got, "# A > ## B")
	}
	// Depth beyond 6 stays at six hashes.
	deep := buildContextHeader([]string{"1", "2", "3", "4", "5", "6", "7", "8"})
	if !strings.HasSuffix(deep, "###### 7 > ###### 8") {
		t.Errorf("deep header = %q, want levels capped at 6", deep)
	}
}

func TestParseMarkdownHeadings_RejectsInvalidHeadings(t *testing.T) {
	md := strings.Join([]string{
		"#nospace is not a heading",
		"####### seven hashes is not a heading",
		"#",
		"#   ",
		"# Real heading",
		"body text",
		"## Child",
		"more",
	}, "\n")
	sections := ParseMarkdownHeadings(md)
	var titles []string
	for _, s := range sections {
		titles = append(titles, s.Heading)
	}
	if len(titles) != 2 || titles[0] != "Real heading" || titles[1] != "Child" {
		t.Errorf("headings = %v, want only [Real heading Child]", titles)
	}
}

func TestInferTitle(t *testing.T) {
	tests := []struct {
		name     string
		sections []MarkdownSection
		want     string
	}{
		{"prefers level 1", []MarkdownSection{{Heading: "Sub", Level: 2}, {Heading: "Top", Level: 1}}, "Top"},
		{"falls back to first section", []MarkdownSection{{Heading: "Sub", Level: 2}, {Heading: "Other", Level: 3}}, "Sub"},
		{"no sections", nil, "Untitled"},
	}
	for _, tc := range tests {
		if got := inferTitle(tc.sections); got != tc.want {
			t.Errorf("%s: inferTitle = %q, want %q", tc.name, got, tc.want)
		}
	}
}
