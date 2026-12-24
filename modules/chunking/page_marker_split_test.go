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
