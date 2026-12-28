package chunking

import (
	"strings"
	"testing"
)

func TestOpeningIsNoHeading(t *testing.T) {
	long := "The 1973 oil crisis began in October 1973 when the members of the Organization of Arab Petroleum Exporting Countries proclaimed an embargo.\n\nThe price rose."
	mc := NewMarkdownChunker(200, 20)
	mc.SetPageMarks(true)
	for _, c := range []struct {
		heading, content string
		level            int
		kept             bool
	}{
		{long[:100], long, 0, false},
		{"Öde\uFFFD", "Ödeme belgesi, on dört gün içinde.\nTutar 5.", 0, false},
		{"The policy ends in May.", "The policy ends in May.\n\nIt covers fire.", 0, false},
		{"Oxygen was found in Uppsala", "Oxygen was found in Uppsala\nin 1773 or before.", 0, false}, // a line of a PDF
		{"Rental agreement", "Rental agreement\nBetween A and B.", 0, true},
		{"Rental agreement", "Rental agreement\n\nThe parties agree.", 0, true},
		{"Rental agreement", "The parties agree.", 0, true},      // a title from elsewhere
		{"Payment", "Payment is due in fourteen days.", 1, true}, // a real heading
	} {
		c.content = "--- Page 1 ---\n\n" + c.content
		doc := &StructuredDocument{Sections: []MarkdownSection{{ID: "s0", Heading: c.heading, Level: c.level, Content: c.content}}}
		chunks := mc.ChunkDocument(doc)
		if len(chunks) != 1 {
			t.Fatalf("%q: %d chunks", c.heading, len(chunks))
		}
		if got := strings.HasPrefix(chunks[0].Text, "# "); got != c.kept {
			t.Errorf("%q: text %q, want the heading kept: %v", c.heading, chunks[0].Text, c.kept)
		}
	}
}
