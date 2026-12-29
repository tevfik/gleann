package gleann

import (
	"strings"
	"testing"
)

func TestParseHeadingsSkipsFencesAndNonHeadings(t *testing.T) {
	md := "# Top\n" +
		"```\n# not a heading inside a fence\n```\n" +
		"~~~\n## also fenced\n~~~\n" +
		"####### seven hashes is text\n" +
		"#\n" +
		"## Child\n" +
		"#hashtag-without-space is accepted as a heading\n"
	got := parseHeadings(md)
	var titles []string
	for _, s := range got {
		titles = append(titles, s.heading)
	}
	if strings.Join(titles, "|") != "Top|Child|hashtag-without-space is accepted as a heading" {
		t.Fatalf("headings = %q", titles)
	}
	if parseHeadings("no headings here\n```\n# fenced\n```") != nil {
		t.Fatal("fenced-only headings were parsed")
	}
}
