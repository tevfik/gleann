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
