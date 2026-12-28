package gleann

import (
	"cmp"
	"context"
	"iter"
	"log"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// "Ali'nin son maili" and "when is my next dentist appointment" ask for one of many
// messages or events that hold the same words. Which one is a matter of the dates that
// the readers of mail and calendars write in them, and of today.

// entryKind is a kind of document with a date in each of its entries.
type entryKind struct {
	exts  []string
	named *regexp.Regexp // the words of a query that name it
}

const mailWord = `e?mail(?:s|[iu]\p{L}{0,4}|l[ae]r\p{L}*|d[ae]\p{L}*)?|eposta(?:s[iu]\p{L}*|l[ae]r\p{L}*|y[iu]|d[ae]\p{L}*)?`

var (
	mailEntries  = entryKind{[]string{".mbox", ".eml", ".msg"}, regexp.MustCompile(`^(?:` + mailWord + `)$`)}
	eventEntries = entryKind{[]string{".ics"}, regexp.MustCompile(`^(?:randevu|toplanti|etkinlik|takvim|appointments?$|meetings?$|events?$|calendar$)`)}
	wroteWords   = regexp.MustCompile(`^(?:yazdi|yazmis|gonderdi|gondermis|wrote)$`)
	eDash        = regexp.MustCompile(`(?i)\be-(mail|posta)`)
)

func (k entryKind) holds(r SearchResult) bool {
	return slices.Contains(k.exts, strings.ToLower(filepath.Ext(resultFile(r)))) && entryDate.MatchString(r.Text)
}

func hasWord(query string, word *regexp.Regexp) bool {
	return slices.ContainsFunc(queryParts.FindAllString(eDash.ReplaceAllString(query, "e$1"), -1), func(w string) bool { return word.MatchString(foldWord(w)) })
}

func (k entryKind) namedIn(query string) bool { return hasWord(query, k.named) }

func foldWord(w string) string { return foldLetters.Replace(strings.ToLower(w)) }

// nextWords ask for the first event from now on.
var nextWords = regexp.MustCompile(`(?i)(^|[^\pL])(?:bir\s+sonraki|sonraki|s[ıi]radaki|yaklaşan|önümüzdeki|gelecek|next|upcoming)($|[^\pL])`)

// aboutEntries are the words of such a question that do not say which message or event
// is meant, and its verbs. A meeting is not among them: "the last meeting" is no
// other event. Nor are names: Martin and LinkedIn end like a Turkish verb.
var aboutEntries = regexp.MustCompile(`^(?:` + mailWord +
	`|ne|zaman|nerede|kac|kacta|saat|hangi|hangisi|kim|kimden|kimin|var|mi|bana|bize|ben|benim|hakkinda\p{L}*|ilgili|konulu|konusunda\p{L}*|ile|gelen|giden|gun(?:u|un|de|du|ler\p{L}*)?` +
	`|mesaj(?:[iu]\p{L}*|l[ae]r\p{L}*|d[ae]\p{L}*)?|yazis(?:ma|tik)\p{L}*|randevu\p{L}*|etkinli[gk]\p{L}*` +
	`|(?:(?:at|git|yap|konus|gorus|tut|bit|gec|iletis|haberles|paylas|bulus|bak|anlat|ilet)t|(?:yaz|de|soyle|gonder|ol|gel|sor|iste|bul|ara|al|ver|oku|kal|basla|bildir|ekle|var)d)[iu](?:m|n|k|niz|nuz|lar|ler|r|g[iu]\p{L}*)?` +
	`|(?:yaz|de|soyle|gonder|ol|gel|sor|iste|at|git|yap|konus|gorus|al|ver)m[iu]s\p{L}*|(?:d|yaz|soyl|gonder|gel|sor|ist|ol|yap)[iu]?yor\p{L}*` +
	`|ozetle|goster|listele|anlat|bul|oku|lutfen` +
	`|messages?|appointments?|events?|when|where|who|what|which|did|does|do|was|is|my|me|i|write|wrote|written|send|sent|say|said|about|regarding|with|from|to|at|the|time` +
	`|show|find|read|open|list|tell|summari[sz]e|give|get|please)$`)

// sentTo tells the mail to someone from the mail of someone.
var sentTo = regexp.MustCompile(`(?i)yazdığım|gönderdiğim|attığım|yazdigim|gonderdigim|attigim|\bi (?:sent|wrote)|\b(?:sent|mail|message|written) to\b`)

// entryDate finds the date of an entry, entryRepeats how often an event repeats and
// until when.
var (
	entryDate    = regexp.MustCompile(`(?m)^- Date: (\d{4}-\d\d-\d\d)(?: (\d\d:\d\d)(?: (UTC|[+-]\d{4}))?)?`)
	entryRepeats = regexp.MustCompile(`(?m)^- Repeats: (?:every (\d+) )?(da|week|month|year)\pL*(?: on (the \w+ \pL+|[\pL, ]+?))?(?: until (\d{4}-\d\d-\d\d))?$`)
	entryPeople  = regexp.MustCompile(`(?m)^- (?:To|Cc): .*$`)
	entrySender  = regexp.MustCompile(`(?m)^- From: .*$`)
)

// maxEntries is how many entries with words of the query are compared.
const maxEntries = 2000

// asksForEntry reports whether a query asks for the last (or oldest) or the next
// entry, and what is left of it to say which.
func asksForEntry(query string, now time.Time) (order seriesOrder, next bool, rest string, ok bool) {
	query = withoutCount(query)
	if order, ok = asksForLatest(query); !ok {
		if next = nextWords.MatchString(query) && len(findRelativeDates(query, now)) == 0; !next {
			return order, false, "", false
		}
		query = nextWords.ReplaceAllString(query, "$1 $2")
	}
	return order, next, withoutWords(orderWords.ReplaceAllString(eDash.ReplaceAllString(query, "e$1"), "$1 $2"), aboutEntries), true
}

// countAfterOrder finds the number in "the last 3 mails".
var countAfterOrder = regexp.MustCompile(`(?i)(^|[^\pL])(son|last|latest|newest|oldest|recent|yeni|eski)\s+\d{1,3}($|[^\pL\d./:-])`)

func withoutCount(query string) string {
	return countAfterOrder.ReplaceAllString(query, "$1$2$3")
}

// withoutWords takes the words out of a query that match in small English letters.
func withoutWords(query string, these *regexp.Regexp) string {
	return queryParts.ReplaceAllStringFunc(query, func(w string) string {
		if these.MatchString(foldWord(w)) {
			return " "
		}
		return w
	})
}

// entryOrder is what an entry is compared by.
type entryOrder struct {
	result     SearchResult
	head, text float64 // how much of the query its title and fields hold, and all of it
	sender     float64 // as head, without those it was sent to
	at         time.Time
	inTime     bool
}

// entriesFirst puts the last or next message or event that fits the query first. ok
// is false when the query asks for none or the results are of another kind.
func (s *LeannSearcher) entriesFirst(ctx context.Context, query string, results []SearchResult, opts SearchConfig) (out []SearchResult, ok bool) {
	order, next, rest, asked := asksForEntry(query, s.today())
	if _, stored := s.scorer.(*FTSScorer); !stored || !asked {
		return results, false
	}
	w, most, ok := kindOfEntries(query, results, next)
	if !ok {
		return results, false
	}
	w.next, w.oldest, w.sent = next, order.oldest, sentTo.MatchString(query)
	if w.named && mainSeries(results) != "" && s.heldBeside(ctx, orderWords.ReplaceAllString(query, "$1 $2"), w.kind, results) > 1-nearShare {
		return results, false // the latest version of the mail policy
	}
	entries, held, err := s.findEntries(ctx, rest, w, opts)
	if err == nil && !w.named {
		// "minutes of the last meeting", "what was decided in the last meeting": the
		// minutes and not the meeting.
		if beside := s.heldBeside(ctx, rest, w.kind, results); beside > held+nearShare || beside > held-nearShare && beside > 0 && hasWord(query, toldInEntry) {
			return results, false
		}
	}
	if err == nil && len(entries) == 0 && held <= 0.5+nearShare && most {
		// "next dentist appointment" in a Turkish calendar: the search has found the
		// events by their meaning, and their title finds the others.
		if title := commonTitle(results, w.kind); title != "" {
			entries, _, err = s.findEntries(ctx, title, w, opts)
			for i := range entries {
				entries[i].entry.head = 0 // another index may hold the words
			}
		}
	}
	if err != nil {
		log.Printf("dates of messages and events not compared: %v", err)
	}
	if err != nil || len(entries) == 0 {
		return results, false
	}
	entries = mergeCopies(query, entries[:min(len(entries), max(100, 10*opts.TopK))], opts)
	return placeEntries(results, entries, w.kind, opts.OnePerFile), true
}

// wantedEntries is what a query asks for, besides its words.
type wantedEntries struct {
	kind         entryKind
	next, oldest bool // the first from now on, the oldest; else the last until now
	sent         bool // mail to the people named
	people       bool // only mail whose sender the words name
	named        bool // the query says that it wants mail
}

// toldInEntry are words for what was said at a meeting, which a calendar does not know.
var toldInEntry = regexp.MustCompile(`^(?:konustu|konusul|gorustu|gorusul|karar|tutanak|tutanag|dedi|discuss|decid|decision|agreed|talked|said|minutes)`)

// nearShare is how far apart two equal parts of a query can be.
const nearShare = 1e-6

// heldBeside is the largest part of words that a result of another kind holds.
func (s *LeannSearcher) heldBeside(ctx context.Context, words string, kind entryKind, results []SearchResult) (most float64) {
	f := s.scorer.(*FTSScorer)
	share, err := f.store.NewRowScorer(ctx, f.lexQuery(words))
	if err != nil {
		return 0 // findEntries has told
	}
	for _, r := range results {
		if !kind.holds(r) {
			most = max(most, share.Holds(resultFile(r)+"\n"+r.Text))
		}
	}
	return most
}

// findEntries returns the entries that fit words best, in the wanted order, and the
// largest part of the words that one holds. There are none when that is not enough.
func (s *LeannSearcher) findEntries(ctx context.Context, words string, w wantedEntries, opts SearchConfig) (entries []SearchResult, held float64, err error) {
	f := s.scorer.(*FTSScorer)
	share, err := f.store.NewRowScorer(ctx, f.lexQuery(words))
	if err != nil {
		return nil, 0, err
	}
	opts.MinScore = 0 // the entries are not ordered by their scores
	keep := func(found []SearchResult) []SearchResult {
		found = slices.DeleteFunc(found, func(r SearchResult) bool { return !w.kind.holds(r) })
		if len(opts.MetadataFilters) > 0 {
			engine := MetadataFilterEngine{Filters: opts.MetadataFilters, Logic: opts.FilterLogic}
			found = engine.FilterResults(found)
		}
		return filterLexicalResults(found, opts)
	}
	all := !queryParts.MatchString(words) // "my last mail"
	var found []SearchResult
	switch {
	case all && w.people:
	case all:
		found, err = s.newestEntries(ctx, w.kind, w.oldest, keep)
	case share.Any():
		found, err = s.SearchBM25(ctx, words, maxEntries)
		found = keep(found)
	}
	if err != nil {
		return nil, 0, err
	}

	now := s.today()
	fits := make([]entryOrder, len(found))
	read := func(e *entryOrder, r SearchResult) {
		title, fields := entryHead(r.Text)
		e.result = r
		e.at, e.inTime = entryTime(fields, now, w.next)
		if all {
			return
		}
		top := title + "\n" + fields
		if w.people {
			names := entrySender
			if w.sent {
				names = entryPeople
			}
			top = strings.Join(names.FindAllString(fields, -1), "\n")
		}
		e.head = share.Holds(top)
		e.sender, e.text = e.head, e.head
		if !w.sent && entryPeople.MatchString(top) {
			e.sender = share.Holds(entryPeople.ReplaceAllString(top, ""))
		}
		if e.text < 1 && !w.people { // the text is long
			e.text = share.Holds(r.Text)
		}
	}
	var wg sync.WaitGroup
	const part = 64
	for from := 0; from < len(found); from += part {
		wg.Go(func() {
			for i := from; i < min(from+part, len(found)); i++ {
				read(&fits[i], found[i])
			}
		})
	}
	wg.Wait()
	var best entryOrder
	for _, e := range fits {
		held = max(held, e.text)
		if best.compare(e) < 0 {
			best = e
		}
	}
	if all && len(fits) > 0 {
		held = 1
	}
	if !all && best.text <= 0.5+nearShare || w.people && best.text < 1-nearShare {
		return nil, held, nil
	}
	fits = slices.DeleteFunc(fits, func(e entryOrder) bool { return !e.inTime || best.compare(e) != 0 })
	slices.SortStableFunc(fits, func(a, b entryOrder) int {
		if w.next || w.oldest {
			return a.at.Compare(b.at)
		}
		return b.at.Compare(a.at)
	})
	for _, e := range fits {
		r := e.result
		r.entry = &entryOrder{head: e.head, at: e.at}
		entries = append(entries, r)
	}
	return entries, held, nil
}

// commonTitle is the title that most of the results of a kind have, the first ones
// counting more, or "".
func commonTitle(results []SearchResult, kind entryKind) string {
	weight, all, best := map[string]float64{}, 0.0, ""
	for i, r := range results {
		if kind.holds(r) {
			title, _ := entryHead(r.Text)
			all += 1 / float64(i+1)
			if weight[title] += 1 / float64(i+1); weight[title] > weight[best] {
				best = title
			}
		}
	}
	if 2*weight[best] < all {
		return ""
	}
	return best
}

// compare compares how well two entries fit the query.
func (e entryOrder) compare(o entryOrder) int {
	near := func(a, b float64) int {
		if a-b < nearShare && b-a < nearShare {
			return 0
		}
		return cmp.Compare(a, b)
	}
	return cmp.Or(near(e.head, o.head), near(e.sender, o.sender), near(e.text, o.text))
}

// entryHead is the title of an entry and its fields.
func entryHead(text string) (title, fields string) {
	at := entryDate.FindStringIndex(text)
	if at == nil {
		return "", ""
	}
	if end := strings.Index(text[at[1]:], "\n\n"); end >= 0 {
		text = text[:at[1]+end]
	}
	title, fields, _ = strings.Cut(text, "\n")
	_, title, _ = strings.Cut(title, "> ") // without the name of the file
	return strings.TrimSpace(strings.TrimLeft(title, "#")), fields
}

// kindOfEntries is the kind of entries that a query asks for: mail when it says so,
// else what a large part of the results is of. most reports whether that is at least
// half of them. Questions about source code, and those that find the documents of a
// series, ask for none.
func kindOfEntries(query string, results []SearchResult, next bool) (w wantedEntries, most, ok bool) {
	var mail, events, code, all float64
	for i, r := range results {
		part := 1 / float64(i+1)
		all += part
		switch {
		case mailEntries.holds(r):
			mail += part
		case eventEntries.holds(r):
			events += part
		case passageKind(resultFile(r)) != "prose":
			code += part
		}
	}
	if next {
		mail = 0
	}
	wrote := !next && hasWord(query, wroteWords) // "what did Ali write last?"
	switch series := mainSeries(results) != ""; {
	case all == 0 || 2*code >= all:
		return w, false, false
	case !next && mailEntries.namedIn(query):
		return wantedEntries{kind: mailEntries, named: true}, 2*mail >= all, true
	case !series && 5*events >= all && events >= mail && eventEntries.namedIn(query):
		return wantedEntries{kind: eventEntries}, 2*events >= all, true
	case !series && 3*mail >= all && (mail >= events || wrote):
		return wantedEntries{kind: mailEntries}, 2*mail >= all, true
	case wrote:
		return wantedEntries{kind: mailEntries, people: true}, false, true
	case !series && 3*events >= all:
		return wantedEntries{kind: eventEntries}, 2*events >= all, true
	}
	return w, false, false
}

// newestEntries are the entries for a query that says nothing about them: "last
// mail". keep is what the options of the search leave of them.
func (s *LeannSearcher) newestEntries(ctx context.Context, kind entryKind, oldest bool, keep func([]SearchResult) []SearchResult) (found []SearchResult, err error) {
	f := s.scorer.(*FTSScorer)
	const maxPages = 50
	for page := range maxPages {
		rows, err := f.store.DatedPassages(ctx, kind.exts, "- Date: ", "- Repeats: ", oldest, maxEntries, page*maxEntries)
		if err != nil {
			return nil, err
		}
		ids, err := f.searcherIDs(ctx, rows)
		if err != nil {
			return nil, err
		}
		var more []SearchResult
		for _, id := range ids {
			if p, err := s.passages.Get(id); err == nil {
				more = append(more, SearchResult{ID: id, Text: p.Text, Metadata: p.Metadata, pid: p.PID})
			}
		}
		found = append(found, keep(more)...)
		if len(rows) < maxEntries || len(found) >= maxEntries {
			break
		}
	}
	return found, nil
}

// entryTime is when a message was sent or an event is, on the clock of now; one that
// repeats is at its last time before now, or its next. ok is false for one on the
// other side of now.
func entryTime(head string, now time.Time, next bool) (at time.Time, ok bool) {
	m := entryDate.FindStringSubmatch(head)
	if m == nil {
		return at, false
	}
	at, err := time.Parse(time.DateOnly+" 15:04 -0700", m[1]+" "+cmp.Or(m[2], "00:00")+" "+strings.Replace(cmp.Or(m[3], "UTC"), "UTC", "+0000", 1))
	if err != nil || strings.Contains(head, "\n- Status: cancelled") {
		return at, false
	}
	if m[3] != "" {
		at = onClock(at.In(now.Location()))
	}
	at, now = onClock(at), onClock(now)
	if m[2] == "" && next {
		now = now.Truncate(24 * time.Hour) // today is not over
	}
	if r := entryRepeats.FindStringSubmatch(head); r != nil {
		first := at
		for t := range repeats(first, r) {
			if next || !t.After(now) {
				at = t
			}
			if !t.Before(now) {
				break
			}
		}
	}
	if next {
		return at, !at.Before(now)
	}
	return at, !at.After(now)
}

// onClock is the time that a clock shows at t, without its time zone.
func onClock(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.UTC)
}

// repeats yields the times of an event that starts at start. rule is a match of
// entryRepeats.
func repeats(start time.Time, rule []string) iter.Seq[time.Time] {
	step := max(1, atoi(rule[1]))
	end := time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)
	if until, err := time.Parse(time.DateOnly, rule[4]); err == nil {
		end = until.AddDate(0, 0, 1)
	}
	var days []int // after the Monday of the week
	monday := (int(start.Weekday()) + 6) % 7
	if rule[2] == "week" {
		for d := range 7 {
			if strings.Contains(rule[3], time.Weekday((d+1)%7).String()) {
				days = append(days, d-monday)
			}
		}
	}
	if days == nil {
		days = []int{0}
	}
	ordinal, weekday, inMonth := strings.Cut(strings.TrimPrefix(rule[3], "the "), " ")
	inMonth = inMonth && strings.HasPrefix(rule[3], "the ")
	return func(yield func(time.Time) bool) {
		for n := 0; ; n += step {
			for _, d := range days {
				var t time.Time
				switch rule[2] {
				case "da":
					t = start.AddDate(0, 0, n)
				case "week":
					t = start.AddDate(0, 0, 7*n+d)
				case "month":
					t = start.AddDate(0, n, 0)
				default:
					t = start.AddDate(n, 0, 0)
				}
				if !t.Before(end) {
					return
				}
				fits := t.Day() == start.Day() // not in a month without a 31st
				if inMonth {
					months := n
					if rule[2] == "year" {
						months = 12 * n
					}
					t, fits = weekdayInMonth(start, months, ordinal, weekday)
				}
				if t.Before(start) || (rule[2] == "month" || rule[2] == "year") && !fits {
					continue
				}
				if !yield(t) {
					return
				}
			}
		}
	}
}

// weekdayOrdinals are the places of a weekday in a month.
var weekdayOrdinals = []string{"1st", "2nd", "3rd", "4th", "5th", "last"}

// weekdayInMonth is the 2nd Tuesday, or the last, of the month that is months after
// that of start. ok is false in a month without a fifth one.
func weekdayInMonth(start time.Time, months int, ordinal, weekday string) (t time.Time, ok bool) {
	first := start.AddDate(0, 0, 1-start.Day()).AddDate(0, months, 0)
	t = first
	for t.Weekday().String() != weekday {
		if t = t.AddDate(0, 0, 1); t.Month() != first.Month() {
			return t, false // no weekday
		}
	}
	if ordinal != "last" {
		t = t.AddDate(0, 0, 7*slices.Index(weekdayOrdinals, ordinal))
		return t, t.Month() == first.Month()
	}
	for next := t.AddDate(0, 0, 7); next.Month() == first.Month(); next = next.AddDate(0, 0, 7) {
		t = next
	}
	return t, true
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// entriesFirstOf does so for results of several indexes that were ranked together:
// it puts the entries that each index has found first in one order.
func entriesFirstOf(query string, results []SearchResult) ([]SearchResult, bool) {
	var entries []SearchResult
	best := 0.0
	for _, r := range results {
		if r.entry != nil {
			entries, best = append(entries, r), max(best, r.entry.head)
		}
	}
	order, next, _, ok := asksForEntry(query, time.Now())
	if !ok || len(entries) == 0 {
		return results, false
	}
	if words := askedWords(query); !mailEntries.namedIn(query) {
		// The minutes of the meeting can be in another index than the calendar.
		held := 0.0
		for _, e := range entries {
			held = max(held, words.heldBy(e))
		}
		more := func(r SearchResult) bool {
			share := words.heldBy(r)
			return !isEntry(r) && (share > held+nearShare || share > held-nearShare && share > 0 && hasWord(query, toldInEntry))
		}
		if slices.ContainsFunc(results, more) {
			out := slices.Clone(results)
			slices.SortStableFunc(out, func(a, b SearchResult) int { return b2i(more(b)) - b2i(more(a)) })
			return withScoresOf(out, results), true
		}
	}
	// The weight of a word is not the same in every index.
	const near = 0.1
	entries = slices.DeleteFunc(entries, func(r SearchResult) bool { return r.entry.head < best-near })
	slices.SortStableFunc(entries, func(a, b SearchResult) int {
		if next || order.oldest {
			return a.entry.at.Compare(b.entry.at)
		}
		return b.entry.at.Compare(a.entry.at)
	})
	var others []SearchResult
	for _, r := range results {
		if r.entry == nil || !slices.ContainsFunc(entries, func(e SearchResult) bool { return e.entry == r.entry }) {
			others = append(others, r)
		}
	}
	entries[0].asked = true
	return withScoresOf(append(entries, others...), results), true
}

// withScoresOf gives results the scores that others have in their places.
func withScoresOf(results, others []SearchResult) []SearchResult {
	for i := range results {
		results[i].Score, results[i].Reranked = others[i].Score, others[i].Reranked
	}
	return results
}

// placeEntries puts entries on the places that results of their kind have, and on the
// first ones when the first result is of another kind.
func placeEntries(results, entries []SearchResult, kind entryKind, onePerFile bool) []SearchResult {
	var first, others []SearchResult
	have, files := map[int64]bool{}, map[string]bool{}
	add := func(r SearchResult) {
		file := resultFile(r)
		if !have[r.ID] && !(onePerFile && files[file]) {
			have[r.ID], files[file] = true, true
			first = append(first, r)
		}
	}
	for _, e := range entries {
		add(e)
	}
	first[0].asked = true
	places, few := 0, min(3, len(results))
	for _, r := range results {
		if kind.holds(r) {
			places++
			add(r)
		} else {
			others = append(others, r)
		}
	}
	out := append(first[:min(max(places, few), len(first))], others...)
	return withScoresOf(out[:min(len(out), len(results))], results)
}

// today is the time that dates are compared with.
func (s *LeannSearcher) today() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}
