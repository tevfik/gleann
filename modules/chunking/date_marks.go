package chunking

import (
	"regexp"
	"strconv"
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
//
// An event of a calendar can last for days and repeat:
//
//	<!-- date: 2026-08-01 ends: 2026-08-15 -->
//	<!-- date: 2026-01-05T10:00 repeats: weekly on Monday until 2026-06-30 except 2026-04-06 -->

const (
	// DateKey is the metadata key of the date of a chunk: 2026-12-15 or 2026-12-15T10:00.
	DateKey = "date"
	// DateEndKey is that of the last day of an event of several days.
	DateEndKey = "date_end"
	// DateRepeatsKey is that of how an event repeats.
	DateRepeatsKey = "date_repeats"
)

var dateMarkLine = regexp.MustCompile(`(?m)^[ \t]*<!-- date: (\d{4}-\d\d-\d\d(?:T\d\d:\d\d)?)(?: ends: (\d{4}-\d\d-\d\d))?(?: repeats: ([\pL\d ,-]+?|\x{E000}\d+))? -->[ \t]*\n?`)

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

// EventMark is the DateMark of an event that lasts until the day end and repeats as
// repeats says; a zero end and "" leave them out.
func EventMark(start time.Time, clock bool, end time.Time, repeats string) string {
	mark := DateMark(start, clock)
	if mark == "" {
		return ""
	}
	mark = strings.TrimSuffix(mark, " -->")
	if !end.IsZero() {
		mark += " ends: " + end.Format(time.DateOnly)
	}
	if repeats != "" {
		mark += " repeats: " + repeats
	}
	return mark + " -->"
}

// WithoutDateMarks is text without its date marks, for text that is not cut into
// chunks by its headings.
func WithoutDateMarks(text string) string {
	if !strings.Contains(text, "<!-- date: ") {
		return text
	}
	return dateMarkLine.ReplaceAllString(text, "")
}

// repeatRules are the long rules of the date marks of a document, which its text has
// by their numbers while it is cut into chunks, after a character that no text has. The days on which an event does not
// take place can be more text than a chunk holds, and a mark that was cut is none.
type repeatRules []string

// maxInlineRule is the length in bytes of a rule that stays in its mark.
const maxInlineRule = 100

const ruleNumber = "\uE000"

// shorten is text with the number 0 for the first long rule, 1 for the next.
func (r *repeatRules) shorten(text string) string {
	if !strings.Contains(text, " repeats: ") {
		return text
	}
	return dateMarkLine.ReplaceAllStringFunc(text, func(mark string) string {
		rule := dateMarkLine.FindStringSubmatch(mark)[3]
		if len(rule) <= maxInlineRule && !strings.HasPrefix(rule, ruleNumber) {
			return mark
		}
		*r = append(*r, rule)
		return strings.Replace(mark, "repeats: "+rule, "repeats: "+ruleNumber+strconv.Itoa(len(*r)-1), 1)
	})
}

// takeDateMarks reads the date marks of chunks, which are in the order of the
// document, and takes them out of the texts.
func takeDateMarks(chunks []MarkdownChunk, rules repeatRules) {
	dates := map[string][]string{} // by the ID of the section the mark is in
	for i := range chunks {
		c := &chunks[i]
		if m := dateMarkLine.FindStringSubmatch(c.RawText); m != nil {
			if n, ok := strings.CutPrefix(m[3], ruleNumber); ok {
				m[3] = ""
				if at, err := strconv.Atoi(n); err == nil && at < len(rules) {
					m[3] = rules[at]
				}
			}
			dates[c.SectionID] = m[1:]
			c.Text = strings.TrimRight(dateMarkLine.ReplaceAllString(c.Text, ""), "\n")
			c.RawText = strings.TrimRight(dateMarkLine.ReplaceAllString(c.RawText, ""), "\n")
		}
		// "s0.1.2" is below "s0.1" and "s0".
		for id := c.SectionID; ; {
			if date, ok := dates[id]; ok {
				for at, key := range []string{DateKey, DateEndKey, DateRepeatsKey} {
					if date[at] != "" {
						c.Metadata[key] = date[at]
					}
				}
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
