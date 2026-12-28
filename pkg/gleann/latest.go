package gleann

import (
	"cmp"
	"context"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tevfik/gleann/internal/store"
)

// seriesOrder is what a question asks of the documents of a series.
type seriesOrder struct {
	oldest      bool
	year, month int
	numbers     []int
}

var queryParts = regexp.MustCompile(`\pL+|\d+`)

// notInSeries follows "last" or "son" when these mean a time or the end of
// something: "last year", "son ödeme tarihi" (due date).
var notInSeries = regexp.MustCompile(`^(?:year|month|week|quarter|day|night|date|name|page|chapter|section|yıl|sene|ay|hafta|çeyrek|gün|(?:for|until|till|longer|than|long)$|ödeme|kullan|başvuru|tarih|sayfa|bölüm|madde)`)

var (
	verbBeforeLast = regexp.MustCompile(`^(?:does|do|did|will|would|can|could|should|long|to)$`)
	ownerOfSon     = regexp.MustCompile(`^(?:my|your|his|her|our|their|the|a|s)$`)
)

// asksForLatest reads the order that a question wants ("the latest invoice", "en son
// fatura", "the oldest contract"), and what it says about the documents: a year, a
// month, other numbers ("flat 3").
func asksForLatest(query string) (o seriesOrder, ok bool) {
	words := queryParts.FindAllString(strings.ToLower(query), -1)
	word := func(i int) string {
		if i < len(words) {
			return words[i]
		}
		return ""
	}
	for i := 0; i < len(words); i++ {
		w := words[i]
		if n, err := strconv.Atoi(w); err == nil {
			if n >= 1900 && n < 2100 {
				o.year = n
			} else {
				o.numbers = append(o.numbers, n)
			}
			continue
		}
		two := w + " " + word(i+1)
		switch {
		case w == "latest", w == "newest", w == "sonuncu":
			ok = true
		case two == "most recent", two == "en son", two == "en sonuncu", two == "en yeni", two == "en güncel":
			ok = true
			i++
		case w == "oldest", w == "earliest":
			ok, o.oldest = true, true
		case two == "en eski":
			ok, o.oldest = true, true
			i++
		case w == "last" && word(i+1) == "" && slices.ContainsFunc(words, verbBeforeLast.MatchString):
			continue // how long does it last?
		case w == "son" && (word(i+1) == "s" || i > 0 && ownerOfSon.MatchString(words[i-1])):
			continue // my son's appointment
		case w == "last", w == "son":
			next := i + 1
			if _, err := strconv.Atoi(word(next)); err == nil {
				next++
			}
			ok = ok || !notInSeries.MatchString(word(next))
		default:
			if m := store.MonthOf(w); m > 0 && len(w) > 3 { // "may" is a verb too
				o.month = m
			}
			continue
		}
		if _, err := strconv.Atoi(word(i + 1)); err == nil && len(word(i+1)) < 4 {
			i++ // the last 3 invoices
		}
	}
	return o, ok
}

var orderWords = regexp.MustCompile(`(?i)(^|[^\pL])(?:en\s+(?:son(?:uncu)?|yeni|güncel|eski)|most\s+recent|latest|newest|oldest|earliest|sonuncu|last|son)($|[^\pL])`)

// withoutOrder is the query for the reranker. It takes "latest" out when the
// results are documents of a series: a reranker finds a passage with a date in it
// more like "the latest water bill" than a water bill without one. latestFirst sees
// to the order.
func withoutOrder(query string, results []SearchResult) string {
	if _, ok := asksForLatest(query); !ok || mainSeries(results) == "" {
		return query
	}
	if q := strings.TrimSpace(orderWords.ReplaceAllString(query, "$1$2")); queryParts.MatchString(q) {
		return strings.Join(strings.Fields(q), " ")
	}
	return query
}

// seriesDocument is a document of a series.
type seriesDocument struct {
	file string
	name store.NamedDate
}

// sort puts the documents in the order that the question wants, those that fit
// what it says about them first.
func (o seriesOrder) sort(docs []seriesDocument) {
	fits := func(d store.NamedDate) (n int) {
		if o.year != 0 && d.Year == o.year {
			n++
		}
		if o.month != 0 && d.Month == o.month {
			n++
		}
		for _, number := range o.numbers {
			if d.HasNumber(number) {
				n++
			}
		}
		return n
	}
	slices.SortStableFunc(docs, func(a, b seriesDocument) int {
		if c := cmp.Compare(fits(b.name), fits(a.name)); c != 0 {
			return c
		}
		if o.oldest {
			return a.name.Compare(b.name)
		}
		return b.name.Compare(a.name)
	})
}

// nameInSeries reads the date or version in the name of a document. Source code has
// versions of another kind: api/v1/login.go and api/v3/login.go are both in use, and
// "where is the last login saved" does not ask for the latest of them.
func nameInSeries(path string) (store.NamedDate, bool) {
	d, ok := store.ReadName(path)
	return d, ok && (d.Year > 0 || passageKind(path) == "prose")
}

// mainSeries is the series that most of the results belong to, the first ones
// counting more, or "" when these are no large part of them.
func mainSeries(results []SearchResult) string {
	weight, all, best := map[string]float64{}, 0.0, ""
	for i, r := range results {
		w := 1 / float64(i+1)
		all += w
		if d, ok := nameInSeries(resultFile(r)); ok {
			weight[d.Series] += w
			if weight[d.Series] > weight[best] {
				best = d.Series
			}
		}
	}
	if 3*weight[best] < all {
		return ""
	}
	return best
}

// maxPerDocument is how many passages of one document of a series take part, so
// that a long one does not take the places of all others.
const maxPerDocument = 3

// latestFirst answers a question for the latest document. The search finds the
// series ("electricity bill"), but no passage says that it is the newest: the names
// of the documents do. The places of the series in the results go to its newest
// documents, taken from the whole index. Results without a series stay as they are.
func (s *LeannSearcher) latestFirst(ctx context.Context, query string, results []SearchResult, opts SearchConfig) []SearchResult {
	if entries, ok := s.entriesFirst(ctx, query, results, opts); ok {
		return entries
	}
	order, ok := asksForLatest(query)
	f, stored := s.scorer.(*FTSScorer)
	if !ok || !stored || len(opts.MetadataFilters) > 0 && opts.FilterLogic == "or" {
		return results
	}
	series := mainSeries(results)
	if series == "" {
		return s.latestForm(ctx, query, order, results, opts)
	}
	var docs []seriesDocument
	if _, err := f.store.FilesWithPassages(ctx, func(path string) bool {
		if d, ok := nameInSeries(path); ok && d.Series == series {
			docs = append(docs, seriesDocument{path, d})
		}
		return false
	}); err != nil {
		log.Printf("latest documents not looked up: %v", err)
		return results
	}
	if len(docs) < 2 {
		return results
	}
	order.sort(docs)
	var files []string
	for _, d := range docs[:min(len(docs), max(opts.TopK, 10))] {
		files = append(files, d.file)
	}
	onePer := opts.OnePerFile
	opts.MetadataFilters = append(slices.Clone(opts.MetadataFilters), MetadataFilter{Field: "source", Operator: OpIn, Value: files})
	opts.TopK = maxPerDocument * len(files)
	opts.UseReranker, opts.UseGraphContext, opts.OnePerFile, opts.SeparateCopies = false, false, false, true
	opts.Expand, opts.Expander, opts.Translator, opts.Status = false, nil, nil, nil
	found, err := s.searchOne(ctx, query, opts)
	if err != nil {
		log.Printf("latest documents not searched: %v", err)
		return results
	}
	perDocument := maxPerDocument
	if onePer {
		perDocument = 1
	}
	return placeSeries(order, series, results, found, perDocument)
}

// LatestFirst puts the newest first among the results that are documents of one
// series, when query asks for the latest. It is for results of several indexes that
// were ranked together: each index has done so with its own.
func LatestFirst(query string, results []SearchResult) []SearchResult {
	results = slices.Clone(results)
	for i := range results {
		results[i].asked = false // in its own index
	}
	if entries, ok := entriesFirstOf(query, results); ok {
		return entries
	}
	order, ok := asksForLatest(query)
	if !ok {
		return results
	}
	if series := mainSeries(results); series != "" {
		return placeSeries(order, series, results, nil, maxPerDocument)
	}
	if form := mainForm(results); form != nil {
		return placeForms(query, order, form, results, nil, SearchConfig{})
	}
	return results
}

// placeSeries fills the places that documents of the series have in results with
// the passages of its documents, from found and from results, in the wanted order.
func placeSeries(order seriesOrder, series string, results, found []SearchResult, perDocument int) []SearchResult {
	var places []int
	var docs []seriesDocument
	passages := map[string][]SearchResult{}
	add := func(r SearchResult) bool {
		d, ok := nameInSeries(resultFile(r))
		if !ok || d.Series != series {
			return false
		}
		key := resultIndex(r) + "\n" + resultFile(r)
		have := passages[key]
		if have == nil {
			docs = append(docs, seriesDocument{key, d})
		}
		if !slices.ContainsFunc(have, func(h SearchResult) bool { return h.ID == r.ID }) {
			passages[key] = append(have, r)
		}
		return true
	}
	for i, r := range results {
		if add(r) {
			places = append(places, i)
		}
	}
	for _, r := range found {
		add(r)
	}
	order.sort(docs)
	var first, more []SearchResult
	for _, d := range docs {
		p := passages[d.file]
		n := min(len(p), perDocument)
		first, more = append(first, p[:n]...), append(more, p[n:]...)
	}
	out := slices.Clone(results)
	first = append(first, more...)
	for i, at := range places[:min(len(places), len(first))] {
		r := first[i]
		r.Score, r.Reranked = results[at].Score, results[at].Reranked
		out[at] = r
	}
	return out
}
