package chunking

import (
	"fmt"
	"strings"
	"testing"
)

// A "--- Page N ---" line that ends up inside a line is no longer recognised as
// a page mark: it stays in the passage's text. Splitting must keep the marks on
// lines of their own, whole, and each of them once.
func TestSplittingKeepsPageMarkersOnTheirOwnLine(t *testing.T) {
	sentence := "Alpha beta gamma delta epsilon zeta eta theta."
	unpunctuated := strings.Repeat("alpha beta gamma ", 12)
	build := func(body, sep string) string {
		var b strings.Builder
		for p := 1; p <= 30; p++ {
			fmt.Fprintf(&b, "--- Page %d ---%s%s%s", p, sep, body, sep)
		}
		return b.String()
	}
	for name, text := range map[string]string{
		"paragraphs":               build(sentence, "\n\n"),
		"one paragraph":            build(sentence, "\n"),
		"long paragraphs":          build(strings.Repeat(sentence+" ", 9), "\n\n"),
		"no sentences":             build(unpunctuated, "\n"),
		"long, one paragraph":      build(strings.Repeat(sentence+" ", 9), "\n"),
		"CJK, separate and joined": build("日本語の文章です。", "\n\n") + build("日本語の文章です。", "\n"),
	} {
		for _, s := range []*SentenceSplitter{
			NewSentenceSplitter(40, 12), NewSentenceSplitter(25, 3),
			{ChunkSize: 40, ChunkOverlap: 12, MaxTokens: 60}, {ChunkSize: 40, ChunkOverlap: 4, MaxTokens: 35},
		} {
			seen := 0
			for _, c := range s.Chunk(text) {
				for _, line := range strings.Split(c, "\n") {
					if _, ok := parsePageMarkerLine(strings.TrimSpace(line)); ok {
						seen++
					} else if strings.Contains(line, "---") || strings.Contains(line, "Page") {
						t.Errorf("%s, %+v: mark inside a line: %q", name, *s, line)
					}
				}
			}
			if want := strings.Count(text, "--- Page "); seen != want {
				t.Errorf("%s, %+v: %d marks, want %d", name, *s, seen, want)
			}
		}
	}
}

// Text without page marks is split as before.
func TestOverlapWithoutPageMarkersIsUnchanged(t *testing.T) {
	got := NewSentenceSplitter(8, 3).Chunk("One two three four five.\n\nSix seven eight nine ten.\n\n--- not a page ---")
	want := []string{"One two three four five.", "three four five.\n\n\n\nSix seven eight nine ten.", "eight nine ten.\n\n\n\n--- not a page ---"}
	if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", want) {
		t.Errorf("got %q", got)
	}
}

// A page that ends where a table or a section ends leaves a piece holding only
// the mark of the next page. That piece is no passage; the text before the mark
// stays on its own page and the text after it gets the new one.
func TestPageMarkAfterTableMakesNoEmptyPassage(t *testing.T) {
	table := "| Metric | Target |\n| --- | --- |\n| Latency | 5s |\n| Recall | 90% |"
	doc := &StructuredDocument{
		Document: DocumentMeta{Title: "Report", Format: "pdf"},
		Sections: []MarkdownSection{
			{ID: "s0", Heading: "Method", Level: 2, Content: "--- Page 1 ---\n\nWe measure two things.\n\n" + table + "\n\n--- Page 2 ---"},
			{ID: "s1", Heading: "Results", Level: 2, Content: "All backends passed."},
			{ID: "s2", Heading: "End", Level: 2, Content: "Closing words.\n\n--- Page 3 ---\n\n--- Page 4 ---"},
			{ID: "s3", Heading: "After", Level: 2, Content: "Last words."},
		},
	}
	chunks := NewMarkdownChunker(512, 50).ChunkDocument(doc)
	type row struct {
		section      string
		page, end    any
		index, total any
	}
	var got []row
	for _, c := range chunks {
		if !hasSubstantiveSectionContent(c.RawText) {
			t.Errorf("passage without text in %s: %q", c.SectionID, c.RawText)
		}
		got = append(got, row{c.SectionID, c.Metadata["page"], c.Metadata["end_page"], c.Metadata["chunk_index"], c.Metadata["total_chunks"]})
	}
	want := []row{{"s0", 1, nil, 0, 2}, {"s0", 1, nil, 1, 2}, {"s1", 2, nil, 0, 1}, {"s2", 2, nil, 0, 1}, {"s3", 4, nil, 0, 1}}
	if fmt.Sprintf("%v", got) != fmt.Sprintf("%v", want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}
