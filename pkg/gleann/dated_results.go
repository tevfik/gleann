package gleann

import (
	"cmp"
	"context"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/tevfik/gleann/internal/store"
)

// datedWeight is how much a date that the query names counts against the score of a
// result (0 to 1).
const datedWeight = 0.3

// preferDated moves the results up that hold a day or a month that the query names,
// in their text or in the name of their file: "elektrik faturası Kasım 2026 ne kadar
// geldi" is about one bill of many with the same words. The scores of the places stay.
func preferDated(query string, results []SearchResult) {
	wanted := store.Days(query)
	if len(wanted) == 0 || len(results) < 2 {
		return
	}
	scores := make([]float32, len(results))
	for i, r := range results {
		scores[i] = r.Score
	}
	slices.SortFunc(scores, func(a, b float32) int { return cmp.Compare(b, a) })
	step := datedWeight * (scores[0] - scores[len(scores)-1])
	for i, r := range results {
		if passageKind(resultFile(r)) == "prose" && slices.ContainsFunc(resultDays(r), func(d store.Day) bool {
			return slices.ContainsFunc(wanted, func(w store.Day) bool { return w.Holds(d) })
		}) {
			results[i].Score += step
		}
	}
	slices.SortStableFunc(results, func(a, b SearchResult) int { return cmp.Compare(b.Score, a.Score) })
	for i := range results {
		results[i].Score = scores[i]
	}
}

func resultDays(r SearchResult) []store.Day {
	return store.Days(resultFile(r) + "\n" + r.Text)
}

// Documents of one form, such as the bills of a company, are a series too when the
// names of their files do not say so ("fatura (3).pdf"): their texts have the same
// words, and the same dates with the same words before them.

const (
	sameForm     = 0.6 // how much of their words two passages of one form share
	minFormWords = 5   // how many words a form has at least
	maxForms     = 200 // how many passages are looked through for documents of a form
)

// formWords are the words of a passage that can be the text of a form, sorted, or
// nil for other passages.
func formWords(r SearchResult) []string {
	if isRow(r) || passageKind(resultFile(r)) != "prose" {
		return nil
	}
	words := strings.FieldsFunc(foldWord(r.Text), func(c rune) bool { return !unicode.IsLetter(c) })
	slices.Sort(words)
	words = slices.DeleteFunc(slices.Compact(words), func(w string) bool { return len(w) < 3 })
	if len(words) < minFormWords {
		return nil
	}
	return words
}

// alike reports whether two sorted lists of words are of one form.
func alike(a, b []string) bool {
	both := 0
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch c := strings.Compare(a[i], b[j]); {
		case c < 0:
			i++
		case c > 0:
			j++
		default:
			both, i, j = both+1, i+1, j+1
		}
	}
	return both > 0 && float64(both) >= sameForm*float64(len(a)+len(b)-both)
}

// mainForm is the words of the form that most of the results have, the first ones
// counting more. It is nil when only one has it, or they are no large part of the
// results.
func mainForm(results []SearchResult) (form []string) {
	words := make([][]string, len(results))
	all, best := 0.0, 0.0
	for i, r := range results {
		if words[i] = formWords(r); len(store.FindDays(r.Text)) == 0 {
			words[i] = nil
		}
		all += 1 / float64(i+1)
	}
	for _, w := range words {
		weight, of := 0.0, 0
		for j, other := range words {
			if w != nil && alike(w, other) {
				weight, of = weight+1/float64(j+1), of+1
			}
		}
		if weight > best && of > 1 {
			form, best = w, weight
		}
	}
	if 3*best < all {
		return nil
	}
	return form
}

// latestForm answers a question for the latest document when the results are
// documents of one form without a date in their names (latestFirst).
func (s *LeannSearcher) latestForm(ctx context.Context, query string, order seriesOrder, results []SearchResult, opts SearchConfig) []SearchResult {
	form := mainForm(results)
	if form == nil {
		return results
	}
	more := opts
	more.TopK = maxForms
	more.UseReranker, more.UseGraphContext, more.OnePerFile, more.SeparateCopies = false, false, false, true
	more.Expand, more.Expander, more.Translator, more.Status = false, nil, nil, nil
	found, err := s.searchOne(ctx, orderWords.ReplaceAllString(query, "$1$2"), more)
	if err != nil {
		log.Printf("latest documents not searched: %v", err)
		return results
	}
	return placeForms(query, order, form, results, found, opts)
}

// placeForms fills the places that passages of a form have in results with those
// from found and from results: first the ones that hold what the query says about
// them, in the wanted order. Results stay as they are when it is not clear which
// date counts, or when a document of another kind holds more of the query.
func placeForms(query string, order seriesOrder, form []string, results, found []SearchResult, opts SearchConfig) []SearchResult {
	words := askedWords(query)
	var places []int
	var passages []SearchResult
	var shares []float64
	have := map[string]bool{}
	key := func(r SearchResult) string {
		return resultIndex(r) + "\n" + resultFile(r) + "\n" + strconv.FormatInt(r.ID, 10)
	}
	most, beside := 0.0, 0.0
	add := func(r SearchResult) {
		if !have[key(r)] {
			have[key(r)] = true
			share := words.heldBy(r)
			passages, shares, most = append(passages, r), append(shares, share), max(most, share)
		}
	}
	for i, r := range results {
		if alike(form, formWords(r)) {
			places = append(places, i)
			add(r)
		} else {
			beside = max(beside, words.heldBy(r))
		}
	}
	same := make([]bool, len(found))
	eachOf(len(found), func(i int) { same[i] = alike(form, formWords(found[i])) })
	for i, r := range found {
		if same[i] {
			add(r)
		}
	}
	var asked, others []SearchResult
	for i, r := range passages {
		if shares[i] > most-nearShare {
			asked = append(asked, r)
		} else if i < len(places) {
			others = append(others, r)
		}
	}
	days := formDays(asked, order)
	if days == nil || beside > most+nearShare {
		return results
	}
	var docs []seriesDocument
	for i, d := range days {
		if d.Year > 0 {
			docs = append(docs, seriesDocument{strconv.Itoa(i), store.NamedDate{Year: d.Year, Month: d.Month, Day: d.Day}})
		}
	}
	order.sort(docs)
	sorted := make([]SearchResult, 0, len(docs)+len(others))
	for _, d := range docs {
		sorted = append(sorted, asked[atoi(d.file)])
	}
	sorted = mergeCopies(query, append(sorted, others...), opts)
	perDocument := maxPerDocument
	if opts.OnePerFile {
		perDocument = 1
	}
	files := map[string]int{}
	var first, more []SearchResult
	for _, r := range sorted {
		file := resultIndex(r) + "\n" + resultFile(r)
		if files[file]++; files[file] <= perDocument {
			first = append(first, r)
		} else if !opts.OnePerFile {
			more = append(more, r)
		}
	}
	first = append(first, more...)
	first[0].asked = true
	out := make([]SearchResult, 0, len(results))
	next := 0
	for i, r := range results {
		if len(places) > 0 && i == places[0] {
			places = places[1:]
			if next == len(first) {
				continue // a copy of another one
			}
			r, next = first[next], next+1
		}
		out = append(out, r)
	}
	return withScoresOf(out, results)
}

var (
	// issueDates are the words before the date of a document itself; ownDates those
	// before a date that says nothing about the document.
	issueDates = regexp.MustCompile(`(?:fatura|belge|fis|makbuz|ekstre|rapor|bordro|toplanti|duzenleme|duzenlenme|tanzim|imza|kesim|hesap kesim) tarih|^tarihi?$|^date$|(?:bill|invoice|issue|statement|receipt|report|letter) date|^(?:issued|signed)|(?:issued|signed|dated)(?: on)?$`)
	otherDates = regexp.MustCompile(`dogum|birth|\bvade|son odeme|\bdue\b|abonelik|gecerli|valid|expir`)
)

// formDays are the days that the passages of a form are ordered by: those with the
// same words before them, such as "Fatura tarihi". With several to choose from the
// one of the document itself is taken, or any when all make the same passage the
// first. It is nil when that is not clear. A date that all have, such as "law of
// 10.05.2004", does not count.
func formDays(passages []SearchResult, order seriesOrder) []store.Day {
	if len(passages) < 2 {
		return nil
	}
	found := make([]map[string]store.Day, len(passages))
	var labels []string
	count := map[string]int{}
	american := monthsFirst(passages)
	in := make([][]string, len(passages))
	eachOf(len(passages), func(i int) { found[i], in[i] = labelledDays(passages[i].Text, american) })
	for i := range passages {
		for _, label := range in[i] {
			if count[label]++; count[label] == 1 {
				labels = append(labels, label)
			}
		}
	}
	labels = slices.DeleteFunc(labels, func(label string) bool {
		var seen store.Day
		same := true
		for _, days := range found {
			if d, ok := days[label]; ok {
				same = same && (seen == store.Day{} || seen == d)
				seen = d
			}
		}
		const mostOf = 0.8 // a page without the date is no reason to give up
		return same || float64(count[label]) < mostOf*float64(len(passages)) || otherDates.MatchString(label)
	})
	if len(labels) == 0 {
		return nil
	}
	of := func(label string) []store.Day {
		days := make([]store.Day, len(found))
		for i := range found {
			days[i] = found[i][label] // the year 0 without one
		}
		return days
	}
	if i := slices.IndexFunc(labels, issueDates.MatchString); i >= 0 {
		return of(labels[i])
	}
	first := func(days []store.Day) int {
		best := 0
		for i, d := range days {
			if c := compareDays(d, days[best]); d.Year > 0 && (days[best].Year == 0 || c > 0 && !order.oldest || c < 0 && order.oldest) {
				best = i
			}
		}
		return best
	}
	days := of(labels[0])
	for _, label := range labels[1:] {
		if other := of(label); compareDays(other[first(days)], other[first(other)]) != 0 {
			return nil
		}
	}
	return days
}

// eachOf calls do for 0 to n-1 on all processors.
func eachOf(n int, do func(i int)) {
	var wg sync.WaitGroup
	const part = 16
	for from := 0; from < n; from += part {
		wg.Go(func() {
			for i := from; i < min(from+part, n); i++ {
				do(i)
			}
		})
	}
	wg.Wait()
}

func compareDays(a, b store.Day) int {
	return cmp.Or(cmp.Compare(a.Year, b.Year), cmp.Compare(a.Month, b.Month), cmp.Compare(a.Day, b.Day))
}

// labelledDays are the days in a text by the two words before them in their line, and
// these words in their order. A second day with the same words has a number, and so
// has a day without any.
func labelledDays(text string, american bool) (days map[string]store.Day, labels []string) {
	days = map[string]store.Day{}
	for _, d := range store.FindDays(text) {
		line := text[strings.LastIndexByte(text[:d.Start], '\n')+1 : d.Start]
		words := strings.FieldsFunc(foldWord(line[max(0, len(line)-80):]), func(c rune) bool { return !unicode.IsLetter(c) })
		name := strings.Join(words[max(0, len(words)-2):], " ")
		label := name
		for n := 2; ; n++ {
			if _, taken := days[label]; !taken && label != "" {
				break
			}
			label = name + "#" + strconv.Itoa(n)
		}
		if raw := text[d.Start:d.End]; american && slashDate.MatchString(raw) && d.Day.Day <= 12 {
			d.Month, d.Day.Day = d.Day.Day, d.Month
		}
		days[label], labels = d.Day, append(labels, label)
	}
	return days, labels
}

var slashDate = regexp.MustCompile(`(\d{1,2})/(\d{1,2})/\d{4}`)

// monthsFirst reports whether the dates of a form are 12/25/2026, and none is
// 25/12/2026.
func monthsFirst(passages []SearchResult) bool {
	month, day := false, false
	for _, r := range passages {
		if strings.Count(r.Text, "/") < 2 {
			continue
		}
		for _, m := range slashDate.FindAllStringSubmatch(r.Text, -1) {
			month, day = month || atoi(m[2]) > 12, day || atoi(m[1]) > 12
		}
	}
	return month && !day
}

// askedAbout are the words of a query that say which document is meant.
type askedAbout []string

var suffixAfterName = regexp.MustCompile(`['’]\pL+`)

func askedWords(query string) (words askedAbout) {
	query = suffixAfterName.ReplaceAllString(withoutWords(withoutCount(query), aboutEntries), "")
	for _, w := range queryParts.FindAllString(orderWords.ReplaceAllString(query, "$1 $2"), -1) {
		if w = foldWord(w); len(w) > 1 && store.MonthOf(w) == 0 && !(len(w) == 4 && atoi(w) > 1900) {
			words = append(words, w)
		}
	}
	return words
}

// heldBy is the part of the words that a result holds, in its text or the name of its
// file. It is for comparing results: "sozlesmemiz" is missing in all of them.
func (words askedAbout) heldBy(r SearchResult) float64 {
	if len(words) == 0 {
		return 0
	}
	have := strings.FieldsFunc(foldWord(resultFile(r)+"\n"+r.Text), func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
	n := 0
	for _, w := range words {
		if slices.ContainsFunc(have, func(h string) bool {
			return h == w || len(w) > 2 && len(h) > 2 && (strings.HasPrefix(h, w) || strings.HasPrefix(w, h))
		}) {
			n++
		}
	}
	return float64(n) / float64(len(words))
}
