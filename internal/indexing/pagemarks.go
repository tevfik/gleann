package indexing

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

var pageMarkRe = regexp.MustCompile(`^\s*---\s+Page\s+(\d+)\s+---\s*$`)

// parsePageMark parses a standalone "--- Page N ---" marker line and returns N (> 0).
func parsePageMark(line string) (int, bool) {
	m := pageMarkRe.FindStringSubmatch(line)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// applyPageMarks walks plugin-extracted items in document order, converts
// "--- Page N ---" marker lines into metadata.page (and metadata.end_page when
// a chunk spans multiple pages), strips the marker lines from item text, and
// drops chunks that held only markers or whitespace. Existing metadata.page /
// metadata.end_page values are preserved.
func applyPageMarks(items []gleann.Item) []gleann.Item {
	if len(items) == 0 {
		return items
	}
	hasAny := false
	for _, it := range items {
		if strings.Contains(it.Text, "--- Page ") {
			hasAny = true
			break
		}
	}
	if !hasAny {
		return items
	}

	out := make([]gleann.Item, 0, len(items))
	currentPage := 0

	for _, it := range items {
		lines := strings.Split(it.Text, "\n")
		kept := make([]string, 0, len(lines))
		firstPage := 0
		lastPage := 0

		for _, line := range lines {
			if n, ok := parsePageMark(line); ok {
				currentPage = n
				continue
			}
			if strings.TrimSpace(line) == "" && len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
				continue
			}
			if strings.TrimSpace(line) != "" && currentPage > 0 {
				if firstPage == 0 {
					firstPage = currentPage
				}
				if currentPage > lastPage {
					lastPage = currentPage
				}
			}
			kept = append(kept, line)
		}

		// Trim leading/trailing blank lines exposed by stripped markers.
		for len(kept) > 0 && strings.TrimSpace(kept[0]) == "" {
			kept = kept[1:]
		}
		for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
			kept = kept[:len(kept)-1]
		}
		cleaned := strings.Join(kept, "\n")
		if strings.TrimSpace(cleaned) == "" {
			continue
		}

		it.Text = cleaned
		if firstPage > 0 {
			if it.Metadata == nil {
				it.Metadata = make(map[string]any)
			}
			if _, exists := it.Metadata["page"]; !exists {
				it.Metadata["page"] = firstPage
			}
			if lastPage > firstPage {
				if _, exists := it.Metadata["end_page"]; !exists {
					it.Metadata["end_page"] = lastPage
				}
			}
		}
		out = append(out, it)
	}
	return out
}

// stripPageMarks takes the "--- Page N ---" lines out of text and returns how
// many bytes that removed.
func stripPageMarks(text string) (string, int64) {
	if !strings.Contains(text, "--- Page ") {
		return text, 0
	}
	lines := strings.Split(text, "\n")
	kept := lines[:0]
	for _, line := range lines {
		if _, ok := parsePageMark(line); ok {
			// one blank line between the text before and after, not two
			if n := len(kept); n > 0 && strings.TrimSpace(kept[n-1]) == "" {
				kept = kept[:n-1]
			}
			continue
		}
		kept = append(kept, line)
	}
	out := strings.TrimSpace(strings.Join(kept, "\n"))
	return out, int64(len(text) - len(out))
}
