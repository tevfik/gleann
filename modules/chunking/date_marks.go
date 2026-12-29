package chunking

import (
	"regexp"
	"strings"
	"time"
)

// A reader that knows the date of a document, or of one section of it (a message of
// a mailbox, an event of a calendar, an invoice), says so with a line of its own:
//
//	<!-- date: 2026-12-15T10:00 -->
//
// The chunks of that section and of the sections below it get the date as "date" in
// their metadata, and the line is taken out of their text. It is how a date reaches
// the index as a field instead of as words that a search has to guess from.

// DateKey is the metadata key of the date of a chunk: 2026-12-15 or 2026-12-15T10:00.
const DateKey = "date"

var dateMarkLine = regexp.MustCompile(`(?m)^[ \t]*<!-- date: (\d{4}-\d\d-\d\d(?:T\d\d:\d\d)?) -->[ \t]*\n?`)

// DateMark is the line that states the day t, with the time on the clock when clock is
// set. A zero t gives "".
func DateMark(t time.Time, clock bool) string {
	if t.IsZero() {
		return ""
	}
	layout := time.DateOnly
	if clock {
		layout = "2006-01-02T15:04"
	}
	return "<!-- date: " + t.Format(layout) + " -->"
}

// WithoutDateMarks is text without its date marks, for text that is not cut into
// chunks by its headings.
func WithoutDateMarks(text string) string {
	if !strings.Contains(text, "<!-- date: ") {
		return text
	}
	return dateMarkLine.ReplaceAllString(text, "")
}

// takeDateMarks reads the date marks of chunks, which are in the order of the
// document, and takes them out of the texts.
func takeDateMarks(chunks []MarkdownChunk) {
	dates := map[string]string{} // by the ID of the section the mark is in
	for i := range chunks {
		c := &chunks[i]
		if m := dateMarkLine.FindStringSubmatch(c.RawText); m != nil {
			dates[c.SectionID] = m[1]
			c.Text = strings.TrimRight(dateMarkLine.ReplaceAllString(c.Text, ""), "\n")
			c.RawText = strings.TrimRight(dateMarkLine.ReplaceAllString(c.RawText, ""), "\n")
		}
		// "s0.1.2" is below "s0.1" and "s0".
		for id := c.SectionID; ; {
			if date, ok := dates[id]; ok {
				c.Metadata[DateKey] = date
				break
			}
			cut := strings.LastIndexByte(id, '.')
			if cut < 0 {
				break
			}
			id = id[:cut]
		}
	}
}
