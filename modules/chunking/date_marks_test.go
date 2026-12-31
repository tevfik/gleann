package chunking

import (
	"strings"
	"testing"
	"time"
)

func TestDateMarks(t *testing.T) {
	long := strings.Repeat("Bu toplantının notları uzun bir metindir ve birkaç parçaya bölünür. ", 60)
	md := "# Posta\n\n## Birinci\n\n" + DateMark(time.Date(2026, 3, 4, 9, 30, 0, 0, time.UTC), true) + "\n- From: Ali\n\n" + long +
		"\n\n### Ek\n\nEkteki metin.\n\n## İkinci\n\n" + DateMark(time.Date(2026, 5, 6, 0, 0, 0, 0, time.UTC), false) + "\n- From: Veli\n\nKısa.\n\n## Tarihsiz\n\nBir not.\n"
	chunks := NewMarkdownChunker(400, 0).ChunkMarkdown(md, "posta.mbox")
	want := map[string]string{"Birinci": "2026-03-04T09:30", "Ek": "2026-03-04T09:30", "İkinci": "2026-05-06", "Tarihsiz": "", "Posta": ""}
	seen := map[string]int{}
	for _, c := range chunks {
		title, _ := c.Metadata["section_title"].(string)
		date, _ := c.Metadata[DateKey].(string)
		seen[title]++
		if date != want[title] {
			t.Errorf("%s: date %q, want %q", title, date, want[title])
		}
		if strings.Contains(c.Text, "<!--") || strings.Contains(c.RawText, "<!--") {
			t.Errorf("%s: the mark is in the text: %q", title, c.Text)
		}
	}
	if seen["Birinci"] < 2 || seen["Ek"] == 0 || seen["İkinci"] == 0 || seen["Tarihsiz"] == 0 {
		t.Fatalf("chunks per section: %v", seen)
	}

	// Without headings the mark is that of the whole text.
	plain := NewMarkdownChunker(400, 0).ChunkMarkdown(DateMark(time.Date(2026, 7, 8, 0, 0, 0, 0, time.UTC), false)+"\n"+long, "not.md")
	if len(plain) < 2 {
		t.Fatalf("%d chunks", len(plain))
	}
	for _, c := range plain {
		if c.Metadata[DateKey] != "2026-07-08" || strings.Contains(c.Text, "<!--") {
			t.Errorf("date %v in %q", c.Metadata[DateKey], c.Text)
		}
	}
	if DateMark(time.Time{}, true) != "" {
		t.Error("a mark without a date")
	}
}

// The days on which an event does not take place can be more text than a chunk holds.
func TestLongDateMarks(t *testing.T) {
	rule := "weekly except 2020-01-06"
	for day := time.Date(2020, 1, 13, 0, 0, 0, 0, time.UTC); len(rule) < 2000; day = day.AddDate(0, 0, 7) {
		rule += ", " + day.Format(time.DateOnly)
	}
	event := EventMark(time.Date(2019, 12, 2, 10, 0, 0, 0, time.UTC), true, time.Time{}, rule) + "\n- Repeats: weekly\n\nBring the numbers.\n"
	note := "\n" + EventMark(time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC), false, time.Time{}, "daily until 2026-03-09") + "\nA short one.\n"
	for name, md := range map[string]string{"sections": "# Calendar\n\n## Meeting\n\n" + event + "\n## Trip\n" + note, "no headings": event} {
		mc := NewMarkdownChunker(400, 0)
		mc.SetMaxTokens(120)
		seen := map[any]int{}
		for _, c := range mc.ChunkMarkdown(md, "a.ics") {
			seen[c.Metadata[DateRepeatsKey]]++
			if strings.Contains(c.Text+c.RawText, "2020-") || strings.Contains(c.Text+c.RawText, "<!--") {
				t.Errorf("%s: a part of the mark is in the text: %q", name, c.Text)
			}
		}
		if seen[rule] != 1 || name == "sections" && seen["daily until 2026-03-09"] != 1 {
			t.Errorf("%s: %d chunks with the rule", name, seen[rule])
		}
	}
	// A document that has such a number of its own gets no rule by it, also in the middle
	// of a line, where a chunk can begin.
	for _, mark := range []string{"#7", "\uE0007", "\uE00099999999999999999999"} {
		for words := range 60 {
			text := strings.Repeat("word ", words) + "<!-- date: 2026-01-05 repeats: " + mark + " --> Text.\n\n<!-- date: 2026-01-05 repeats: " + mark + " -->\nText.\n"
			for _, c := range NewMarkdownChunker(20, 0).ChunkMarkdown("# A\n\n"+text, "a.md") {
				if rule, _ := c.Metadata[DateRepeatsKey].(string); rule != "" && rule != mark {
					t.Fatalf("%v", c.Metadata)
				}
			}
		}
	}
}
