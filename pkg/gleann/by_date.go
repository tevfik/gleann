package gleann

import (
	"cmp"
	"context"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// The orders of SearchConfig.Order.
const (
	OrderNewest = "newest"
	OrderOldest = "oldest"
)

// ParseOrder reads the order of a search: "" for the best first, or newest or oldest,
// in any case.
func ParseOrder(order string) (string, error) {
	switch o := strings.ToLower(strings.TrimSpace(order)); o {
	case "", OrderNewest, OrderOldest:
		return o, nil
	}
	return "", fmt.Errorf("order must be %s or %s, got %q", OrderNewest, OrderOldest, order)
}

// dateBound is a year, a month, a day or a minute: 2026, 2026-12, 2026-12-15,
// 2026-12-15T10:00.
var dateBound = regexp.MustCompile(`^\d{4}(?:-(?:0[1-9]|1[0-2])(?:-(?:0[1-9]|[12]\d|3[01])(?:T(?:[01]\d|2[0-3]):[0-5]\d)?)?)?$`)

// ParseDateBound reads one end of the time of a search. A year or a month stands for
// all of it: from 2026-11 to 2026-11 is November.
func ParseDateBound(bound string) (string, error) {
	b := strings.TrimSpace(bound)
	if b != "" && !dateBound.MatchString(b) {
		return "", fmt.Errorf("a date is written 2026, 2026-12, 2026-12-15 or 2026-12-15T10:00, got %q", bound)
	}
	return b, nil
}

// dateFilters are the conditions that keep the passages dated from DateFrom to DateTo
// (dateIn).
func dateFilters(opts SearchConfig) []MetadataFilter {
	if opts.DateFrom == "" && opts.DateTo == "" {
		return nil
	}
	return []MetadataFilter{{Field: MetaDate, Operator: opInTime, Value: timeRange{opts.DateFrom, opts.DateTo}}}
}

// WithDates keeps the passages of documents dated from the first to the last of the
// two, each a year, a month, a day or a minute (ParseDateBound); "" leaves that end
// open.
func WithDates(from, to string) SearchOption {
	return func(c *SearchConfig) { c.DateFrom, c.DateTo = from, to }
}

// WithOrder returns the documents that hold the words of the query by their dates,
// OrderNewest or OrderOldest first, instead of the best first.
func WithOrder(order string) SearchOption {
	return func(c *SearchConfig) { c.Order = order }
}

// OrderOf is the order that options ask for: OrderNewest, OrderOldest or "".
func OrderOf(opts []SearchOption) string {
	var c SearchConfig
	for _, o := range opts {
		o(&c)
	}
	return c.Order
}

// DateOptions are the options for the dates and the order of a search as a caller
// wrote them, none when all are empty.
func DateOptions(from, to, order string) ([]SearchOption, error) {
	from, err := ParseDateBound(from)
	if err != nil {
		return nil, fmt.Errorf("date_from: %w", err)
	}
	if to, err = ParseDateBound(to); err != nil {
		return nil, fmt.Errorf("date_to: %w", err)
	}
	if order, err = ParseOrder(order); err != nil {
		return nil, err
	}
	if from != "" && to != "" && from > to+"~" {
		return nil, fmt.Errorf("date_from %s is after date_to %s", from, to)
	}
	var opts []SearchOption
	if from != "" || to != "" {
		opts = append(opts, WithDates(from, to))
	}
	if order != "" {
		opts = append(opts, WithOrder(order))
	}
	return opts, nil
}

// byDate is a search with an order or dates.
func (c SearchConfig) byDate() bool { return c.Order != "" || c.DateFrom != "" || c.DateTo != "" }

// ErrNoDates: a search by date in an index whose passages have no dates.
var ErrNoDates = fmt.Errorf("the index was built before documents had dates")

const (
	// maxDated is how many passages with words of the query are read for their dates,
	// and how many a page of a listing by date has.
	maxDated = 2000
	// maxDatedPages is how many pages of a listing are read until enough pass the
	// filters.
	maxDatedPages = 50
	// maxPerDocument is how many passages of one document are among the first, so that
	// a long one does not take the places of all others.
	maxPerDocument = 3
	// nearShare is how far apart two equal parts of a query can be.
	nearShare = 1e-6
)

// datedDocument is what is ordered by date: the passages of one file with one date. A
// mailbox is one file with a date for every message.
type datedDocument struct {
	date     string
	held     float64 // the part of the words of the query that it holds
	passages []SearchResult
}

// inOrder orders the results of a search by date (SearchConfig.Order). What is to be
// ordered are the documents that hold the words of the query, not the passages that
// say it best: of the invoices of ten years every one answers "internet invoice" as
// well as the others. So the passages with words of the query are read from the whole
// index, the documents that hold all of them (most of them, when none holds all) come
// first by date, and the other results follow as they were. A query without words
// lists the documents by date; one whose words the index does not know, as in
// another language, gets the results of the search by date.
func (s *LeannSearcher) inOrder(ctx context.Context, query string, results []SearchResult, opts SearchConfig) ([]SearchResult, error) {
	engine := searchFilters(opts)
	keep := func(found []SearchResult) []SearchResult {
		if engine != nil {
			found = engine.FilterResults(found)
		}
		o := opts
		o.MinScore = 0 // they are not ordered by their scores
		return filterLexicalResults(found, o)
	}
	// The words are those the search looked for: of a question in another language,
	// its translation (asked for a second time, it comes from the translator's cache).
	if t, ok := s.translateForeign(ctx, query, opts); ok {
		query = t
	}
	found, listed := results, false
	holds := func(string) float64 { return 0 }
	if f, ok := s.scorer.(*FTSScorer); ok {
		share, err := f.store.NewRowScorer(ctx, f.lexQuery(query))
		if err != nil {
			return nil, fmt.Errorf("ordering by date: %w", err)
		}
		switch {
		case share.Any():
			holds = share.Holds
			more, err := s.SearchBM25(ctx, query, maxDated)
			if err != nil {
				return nil, fmt.Errorf("ordering by date: %w", err)
			}
			found = append(slices.Clone(results), onDates(keep(more), opts)...)
		case strings.TrimSpace(query) == "":
			if found, err = s.listByDate(ctx, opts, keep); err != nil {
				return nil, err
			}
			found, listed = onDates(found, opts), true
		}
	}

	var docs []*datedDocument
	byKey := map[string]*datedDocument{}
	seen := map[int64]bool{}
	for _, r := range found {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		date := passageDate(r.Metadata)
		key := resultFile(r) + "\n" + date
		d := byKey[key]
		if d == nil {
			d = &datedDocument{date: date}
			byKey[key], docs = d, append(docs, d)
		}
		d.passages = append(d.passages, r)
	}
	var wg sync.WaitGroup
	const part = 64
	for from := 0; from < len(docs); from += part {
		wg.Go(func() {
			for _, d := range docs[from:min(from+part, len(docs))] {
				var text strings.Builder
				text.WriteString(resultFile(d.passages[0]))
				for _, p := range d.passages {
					text.WriteString("\n" + p.Text)
				}
				d.held = holds(text.String())
			}
		})
	}
	wg.Wait()
	best := 0.0
	for _, d := range docs {
		best = max(best, d.held)
	}
	switch {
	case listed:
	case best > 0.5: // most of the query
		docs = slices.DeleteFunc(docs, func(d *datedDocument) bool { return d.held < best-nearShare })
	default:
		// No document is told from the others by the words: the results of the search
		// are what there is to order.
		in := map[int64]bool{}
		for _, r := range results {
			in[r.ID] = true
		}
		docs = slices.DeleteFunc(docs, func(d *datedDocument) bool {
			d.held = 0
			d.passages = slices.DeleteFunc(d.passages, func(p SearchResult) bool { return !in[p.ID] })
			return len(d.passages) == 0
		})
	}
	slices.SortStableFunc(docs, func(a, b *datedDocument) int { return compareDates(opts.Order, a.date, b.date) })

	perDocument := maxPerDocument
	if opts.OnePerFile {
		perDocument = 1
	}
	var out, more []SearchResult
	placed := map[int64]bool{}
	for _, d := range docs {
		for i, p := range d.passages {
			p.dated = &d.held
			placed[p.ID] = true
			if i < perDocument {
				out = append(out, p)
			} else if !opts.OnePerFile {
				more = append(more, p)
			}
		}
	}
	out = append(out, more...)
	for _, r := range results {
		if !placed[r.ID] {
			out = append(out, r)
		}
	}
	topK := opts.TopK
	if topK <= 0 {
		topK = 10
	}
	out = out[:min(len(out), topK)]
	// The scores stay those of the places, the best first, as callers expect.
	for i := range out {
		at := min(i, len(results)-1)
		if at < 0 {
			out[i].Score, out[i].Reranked = 0, false
			continue
		}
		out[i].Score, out[i].Reranked = results[at].Score, results[at].Reranked
	}
	return out, nil
}

// compareDates orders two dates of passages as order says, one without a date last.
func compareDates(order, a, b string) int {
	if a == "" || b == "" {
		return cmp.Compare(b, a) // "" is the smaller one
	}
	if order == OrderOldest {
		return cmp.Compare(a, b)
	}
	return cmp.Compare(b, a)
}

// listByDate reads the passages of the index in the order of their dates until those
// that keep leaves fill the results of a search with whole documents.
func (s *LeannSearcher) listByDate(ctx context.Context, opts SearchConfig, keep func([]SearchResult) []SearchResult) (found []SearchResult, err error) {
	f := s.scorer.(*FTSScorer)
	read := func(rows []int64, repeating bool) ([]SearchResult, error) {
		ids, err := f.searcherIDs(ctx, rows)
		if err != nil {
			return nil, fmt.Errorf("listing passages by date: %w", err)
		}
		var some []SearchResult
		for _, id := range ids {
			if p, err := s.passages.Get(id); err == nil && (p.Metadata[MetaDateRepeats] != nil) == repeating {
				some = append(some, SearchResult{ID: id, Text: p.Text, Metadata: p.Metadata, pid: p.PID})
			}
		}
		return keep(some), nil
	}
	// The place of an event that repeats is not that of its first time: all of them are
	// read before the others.
	rows, err := f.store.PassagesWithMetaKey(ctx, MetaDateRepeats, maxDated*maxDatedPages)
	if err != nil {
		return nil, err
	}
	if found, err = read(rows, true); err != nil {
		return nil, err
	}
	enough := len(found) + max(opts.TopK, 10)*maxPerDocument
	for page := range maxDatedPages {
		rows, err := f.store.PassagesByDate(ctx, MetaDate, opts.Order == OrderOldest, maxDated, page*maxDated)
		if err != nil {
			return nil, err
		}
		more, err := read(rows, false)
		if err != nil {
			return nil, err
		}
		found = append(found, more...)
		if len(rows) < maxDated || len(found) >= enough {
			break
		}
	}
	return found, nil
}

// OrderAcrossIndexes orders the results of several indexes that were ranked together
// by date. Each index has put the documents that hold the words of the query first;
// those that hold as much of it as the best one are first here, by date, and the
// others follow as they were.
func OrderAcrossIndexes(order string, results []SearchResult) []SearchResult {
	if order == "" {
		return results
	}
	best := 0.0
	for _, r := range results {
		if r.dated != nil {
			best = max(best, *r.dated)
		}
	}
	var first, rest []SearchResult
	for _, r := range results {
		if r.dated != nil && *r.dated >= best-nearShare {
			first = append(first, r)
		} else {
			rest = append(rest, r)
		}
	}
	slices.SortStableFunc(first, func(a, b SearchResult) int {
		return compareDates(order, passageDate(a.Metadata), passageDate(b.Metadata))
	})
	out := append(first, rest...)
	for i := range out {
		out[i].Score, out[i].Reranked = results[i].Score, results[i].Reranked
	}
	return out
}

// checkDated refuses a search by date in an index without dates, and tells about one
// that has them for a part of its files only.
func (s *LeannSearcher) checkDated(ctx context.Context, opts SearchConfig) error {
	if !opts.byDate() || s.meta.Dated {
		return nil
	}
	f, ok := s.scorer.(*FTSScorer)
	if !ok {
		return nil
	}
	some, err := f.store.HasMetaKey(ctx, MetaDate)
	if err != nil {
		return fmt.Errorf("looking for dates: %w", err)
	}
	if !some {
		return fmt.Errorf("index %q: %w; run: gleann index rebuild %s", s.meta.Name, ErrNoDates, s.meta.Name)
	}
	s.undated.Do(func() {
		log.Printf("⚠  Index %q was built before documents had dates: only the files indexed since are found by date. Run: gleann index rebuild %s", s.meta.Name, s.meta.Name)
	})
	return nil
}
