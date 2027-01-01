package gleann

import (
	"context"
	"log"
	"maps"
	"slices"
	"strings"
)

// A long table is indexed in parts, each with the names of the columns. "Which of them
// are paid until June?" needs all rows, and a search for the best passages leaves some
// parts out, so the model gives an incomplete list and cannot know it. When parts of a
// table are among the passages for a model and the whole table has room there, it takes
// their place.

const (
	// maxWholeParts is the most parts of a table that are put together again.
	maxWholeParts = 64
	// maxWholeForOne is how long a table can be that one part of it brings in: as long
	// as a section that one passage of it brings in (SectionExpandConfig). A longer
	// table has to have two parts among the passages.
	maxWholeForOne = defaultMaxSectionChars
	// metaTableWhole marks a passage that is a whole table put together from its parts.
	metaTableWhole = "table_whole"
)

// wholeTable is a table that was cut into several passages, put together again.
type wholeTable struct {
	index, source string
	chunk         int // the place of its first part in the file
	first         Passage
	text          string
	rows          int
	// room is how long the passages may be together: as long as TopK of a usual size.
	room int
}

func (t *wholeTable) same(o *wholeTable) bool {
	return t != nil && o != nil && t.index == o.index && t.source == o.source && t.chunk == o.chunk
}

// WithWholeTables is for a search whose results a model reads to answer a question: it
// notes on the parts of a long table the whole of it, for WholeTables.
func WithWholeTables() SearchOption {
	return func(c *SearchConfig) { c.WholeTables = true }
}

// noteWholeTables notes the whole table on the parts of tables in results, when it can
// have room in a context for TopK passages and the filters of the search leave no part of
// it out.
func (s *LeannSearcher) noteWholeTables(ctx context.Context, results []SearchResult, opts SearchConfig) {
	sp, ok := s.passages.(*storePassages)
	if !ok || sp.st == nil {
		return
	}
	type place struct {
		source string
		chunk  int
	}
	parts := map[place][]int{}
	for i, r := range results {
		if n := metaInt(r.Metadata["total_table_subchunks"]); isTable(r) && n > 1 && n <= maxWholeParts {
			source, _ := r.Metadata["source"].(string)
			at := place{source, metaInt(r.Metadata["chunk_index"]) - metaInt(r.Metadata["table_subchunk"])}
			parts[at] = append(parts[at], i)
		}
	}
	topK := opts.TopK
	if topK <= 0 {
		topK = 10
	}
	filter := searchFilters(opts)
	total := 0
	for _, r := range results {
		total += len(r.Text)
	}
	room := max(total, topK*fillPassage)
	for at, found := range parts {
		if at.source == "" || at.chunk < 0 {
			continue
		}
		part := results[found[0]]
		// All parts but the last are about equally long: a table that is far too long is
		// not read.
		if (metaInt(part.Metadata["total_table_subchunks"])-1)*len(part.Text) > 2*room {
			continue
		}
		t, err := sp.wholeTable(ctx, at.source, at.chunk, part, filter)
		if err != nil {
			log.Printf("the whole table in %s was not read: %v", at.source, err)
		}
		if t == nil {
			continue
		}
		t.index, t.room = s.meta.Name, topK*fillPassage // not total: the caller may leave some out
		for _, i := range found {
			results[i].table = t
		}
	}
}

// wholeTable reads the table whose first part is passage chunk of source, and that part
// belongs to. It is nil when the passages there are not all of one table, or when filter,
// which may be nil, leaves one out.
func (sp *storePassages) wholeTable(ctx context.Context, source string, chunk int, part SearchResult, filter *MetadataFilterEngine) (*wholeTable, error) {
	n := metaInt(part.Metadata["total_table_subchunks"])
	stored, err := sp.st.SourcePassagesFrom(ctx, source, chunk, n)
	if err != nil || len(stored) != n {
		return nil, err
	}
	t := &wholeTable{source: source, chunk: chunk, first: storePassageToGleann(stored[0])}
	head, _, ok := cutTableHead(stored[0].Text)
	if !ok {
		return nil, nil
	}
	lines := []string{head}
	for i, s := range stored {
		p := storePassageToGleann(s)
		h, rows, ok := cutTableHead(p.Text)
		if !ok || h != head || metaInt(p.Metadata["table_subchunk"]) != i || metaInt(p.Metadata["total_table_subchunks"]) != n {
			return nil, nil
		}
		if filter != nil && len(filter.FilterResults([]SearchResult{{ID: p.ID, Text: p.Text, Metadata: p.Metadata}})) == 0 {
			return nil, nil
		}
		t.rows += metaInt(p.Metadata["table_rows"])
		lines = append(lines, rows)
	}
	t.text = strings.Join(lines, "\n")
	return t, nil
}

// cutTableHead cuts the text of a part of a table after the line below the names of the
// columns: every part begins with the same.
func cutTableHead(text string) (head, rows string, ok bool) {
	at := 0
	for line := range strings.Lines(text) {
		at += len(line)
		if l := strings.TrimSpace(line); strings.Contains(l, "|") && strings.Contains(l, "-") && strings.Trim(l, "|:- \t") == "" {
			return strings.TrimRight(text[:at], "\r\n"), strings.TrimRight(text[at:], "\r\n"), at < len(text)
		}
	}
	return "", "", false
}

// WholeTables puts the whole table in the place of the first part of it in items, the
// passages chosen for a model, when all texts together then are no longer than TopK
// passages of a usual size, or than they were, and not longer than maxChars (0 is no
// limit). No other item is left out for it. items is not changed.
func WholeTables[T any](items []T, result func(*T) *SearchResult, maxChars int) []T {
	total := 0
	for i := range items {
		total += len(result(&items[i]).Text)
	}
	for i := 0; i < len(items); i++ {
		t := result(&items[i]).table
		if t == nil {
			continue
		}
		isPart := func(item T) bool { return t.same(result(&item).table) }
		used, parts := 0, 0
		for _, item := range items {
			if isPart(item) {
				used += len(result(&item).Text)
				parts++
			}
		}
		room := max(t.room, total)
		if maxChars > 0 {
			room = min(room, maxChars)
		}
		if parts < 2 && len(t.text) > maxWholeForOne || total-used+len(t.text) > room {
			continue
		}
		total += len(t.text) - used
		whole := items[i]
		r := result(&whole)
		r.ID, r.pid, r.Text, r.table = t.first.ID, t.first.PID, t.text, nil
		r.Metadata = maps.Clone(r.Metadata)
		maps.Copy(r.Metadata, t.first.Metadata)
		if date := result(&items[i]).Metadata[MetaDate]; date != nil { // that it was found with (onDates)
			r.Metadata[MetaDate] = date
		}
		delete(r.Metadata, "table_subchunk")
		delete(r.Metadata, "total_table_subchunks")
		r.Metadata["table_rows"], r.Metadata[metaTableWhole] = t.rows, true
		items = append(append(slices.Clone(items[:i]), whole), slices.DeleteFunc(slices.Clone(items[i+1:]), isPart)...)
	}
	return items
}
