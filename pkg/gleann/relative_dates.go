package gleann

import (
	"context"
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/store"
)

// A document holds dates, a question says "last month's invoice", "yarınki randevu" or
// "geçen salı". No passage has these words, so the date they mean is searched.

// relativeDate is a part of a query that means a date.
type relativeDate struct {
	start, end int // in the query
	// from is the first day meant; to the last. A month and a year are whole.
	from, to time.Time
	unit     dateUnit
	turkish  bool
}

type dateUnit int

const (
	unitDay dateUnit = iota
	unitWeek
	unitMonth
	unitYear
)

var dateUnits = map[string]dateUnit{
	"day": unitDay, "days": unitDay, "week": unitWeek, "weeks": unitWeek, "month": unitMonth, "months": unitMonth, "year": unitYear, "years": unitYear,
	"gun": unitDay, "hafta": unitWeek, "ay": unitMonth, "yil": unitYear, "sene": unitYear,
}

// dateCases are the endings that a Turkish unit, month or day can have here.
var dateCases = regexp.MustCompile(`^(?:k[iu]|[iu]n|[iu]n[iu]n|n[iu]n|[dt][ae](?:ki|n)?|[ae]|y[ae]|[iu]|s[iu]|s?[iu]nd[ae](?:ki|n)?|s[iu]n[iu]n)?$`)

var weekdays = [7][2]string{
	{"sunday", "pazar"}, {"monday", "pazartesi"}, {"tuesday", "sali"}, {"wednesday", "carsamba"},
	{"thursday", "persembe"}, {"friday", "cuma"}, {"saturday", "cumartesi"},
}

var smallNumbers = map[string]int{
	"bir": 1, "iki": 2, "uc": 3, "dort": 4, "bes": 5, "alti": 6, "yedi": 7, "sekiz": 8, "dokuz": 9, "on": 10,
	"a": 1, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
}

// foldLetters writes a word in small letters and without those that only Turkish has.
var foldLetters = strings.NewReplacer("ç", "c", "ğ", "g", "ı", "i", "i̇", "i", "ö", "o", "ş", "s", "ü", "u")

// afterEvent is a word before "3 ay önce" or "önceki ay" that makes it a time before
// something else: "bitiminden 3 ay önce", "en az 3 ay önce", "fesihten önceki ay".
var afterEvent = regexp.MustCompile(`[dt][ae]n$|^(?:az|gec|fazla)$`)

var queryToken = regexp.MustCompile(`[\pL\pM\d]+`)

// findRelativeDates finds the parts of a query that mean a date, for a day today.
func findRelativeDates(query string, today time.Time) []relativeDate {
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	at := queryToken.FindAllStringIndex(query, -1)
	words := make([]string, len(at)+4) // an empty one before the first and three after the last
	for i, p := range at {
		words[i+1] = foldLetters.Replace(strings.ToLower(query[p[0]:p[1]]))
	}
	var found []relativeDate
	for i := 0; i < len(at); {
		d, n := relativeDateAt(words[i+1:], words[i], today)
		if n == 0 {
			i++
			continue
		}
		last := i + n - 1
		if last+1 < len(at) && words[last+2] == "s" && at[last+1][0]-at[last][1] <= len("’") { // month's
			last++
		}
		d.start, d.end = at[i][0], at[last][1]
		found = append(found, d)
		i = last + 1
	}
	return found
}

// relativeDateAt reads the date that words start with. n is how many words it takes,
// 0 for none. Three empty words follow the last one of the query. before is the word
// in front of them.
func relativeDateAt(words []string, before string, today time.Time) (d relativeDate, n int) {
	day := func(offset int, turkish bool, n int) (relativeDate, int) {
		return dateSpan(today, unitDay, offset, turkish), n
	}
	switch words[0] {
	case "dun", "dunku":
		return day(-1, true, 1)
	case "bugun", "bugunku", "bugunun":
		return day(0, true, 1)
	case "yarin", "yarinki":
		return day(1, true, 1)
	case "yesterday":
		return day(-1, false, 1)
	case "today":
		return day(0, false, 1)
	case "tomorrow":
		return day(1, false, 1)
	case "evvelsi", "onceki":
		if (words[1] == "gun" || words[1] == "gunku") && !afterEvent.MatchString(before) {
			return day(-2, true, 2)
		}
	case "day":
		switch {
		case words[1] == "before" && words[2] == "yesterday":
			return day(-2, false, 3)
		case words[1] == "after" && words[2] == "tomorrow":
			return day(2, false, 3)
		}
	}

	// 3 gün önce, two months ago; but not "the contract ends, tell them in 3 months".
	count, err := strconv.Atoi(words[0])
	if err != nil {
		count = smallNumbers[words[0]]
	}
	if unit, ok := dateUnits[words[1]]; ok && count > 0 && count < 1000 {
		switch {
		case words[2] == "ago":
			return dateSpan(today, unit, -count, false), 3
		case afterEvent.MatchString(before):
		case words[2] == "once" || words[2] == "onceki":
			return dateSpan(today, unit, -count, true), 3
		case words[2] == "sonraki":
			return dateSpan(today, unit, count, true), 3
		}
	}

	offset, turkish := 0, false
	switch words[0] {
	case "onceki":
		if afterEvent.MatchString(before) {
			return d, 0
		}
		offset, turkish = -1, true
	case "gecen", "gectigimiz":
		offset, turkish = -1, true
	case "bu":
		turkish = true
	case "gelecek", "onumuzdeki":
		offset, turkish = 1, true
	case "last", "previous":
		offset = -1
	case "this":
	case "next":
		offset = 1
	default:
		return d, 0
	}
	name := words[1]
	if !turkish && (words[2] == "of" || words[2] == "before" || words[2] == "after") {
		return d, 0 // the last month of the lease, the last week before the launch
	}
	named := turkish && strings.HasPrefix(words[2], "gun") || strings.HasPrefix(words[2], "ay") // pazar günü, ocak ayında
	switch {
	case named || !turkish:
	case strings.HasPrefix(name, "pazar") && !strings.HasPrefix(name, "pazartesi") && name != "pazar" && name != "pazarki":
		return d, 0 // bu pazarda: in this market
	case offset == 0 && (strings.HasPrefix(name, "ocak") || strings.HasPrefix(name, "ekim")):
		return d, 0 // bu ocak: this stove
	}
	for unit, u := range dateUnits {
		if u == unitDay || turkish != (unit == "ay" || unit == "yil" || unit == "sene" || unit == "hafta") {
			continue
		}
		if rest, ok := strings.CutPrefix(name, unit); ok && (rest == "" || turkish && dateCases.MatchString(rest)) {
			return dateSpan(today, u, offset, turkish), 2
		}
	}
	for i, w := range weekdays {
		if rest, ok := strings.CutPrefix(name, w[b2i(turkish)]); ok && (rest == "" || turkish && dateCases.MatchString(rest)) {
			away := (i - int(today.Weekday()) + 7) % 7
			switch {
			case offset < 0:
				away -= 7
			case offset > 0 && away == 0:
				away = 7
			}
			n := 2
			if turkish && strings.HasPrefix(words[2], "gun") && dateCases.MatchString(words[2][3:]) {
				n = 3
			}
			return day(away, turkish, n)
		}
	}
	if month := monthInCase(name, turkish); month > 0 && (turkish || offset != 0 || name != "may") { // "this may fail"
		year := today.Year()
		switch {
		case offset < 0 && month >= int(today.Month()):
			year--
		case offset > 0 && month <= int(today.Month()):
			year++
		}
		first := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, time.UTC)
		n := 2
		if rest, ok := strings.CutPrefix(words[2], "ay"); turkish && ok && dateCases.MatchString(rest) {
			n = 3
		}
		return relativeDate{from: first, to: first.AddDate(0, 1, -1), unit: unitMonth, turkish: turkish}, n
	}
	return d, 0
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// monthInCase is the month that a word names, in Turkish with an ending: "martta".
func monthInCase(word string, turkish bool) int {
	if m := store.MonthOf(word); m > 0 {
		return m
	}
	if !turkish {
		return 0
	}
	for m := time.January; m <= time.December; m++ {
		if rest, ok := strings.CutPrefix(word, foldLetters.Replace(strings.ToLower(store.MonthName(int(m), true)))); ok && dateCases.MatchString(rest) {
			return int(m)
		}
	}
	return 0
}

// dateSpan is the day, week, month or year that is offset of them away from today.
func dateSpan(today time.Time, unit dateUnit, offset int, turkish bool) relativeDate {
	d := relativeDate{unit: unit, turkish: turkish}
	switch unit {
	case unitDay:
		d.from = today.AddDate(0, 0, offset)
		d.to = d.from
	case unitWeek: // from Monday
		d.from = today.AddDate(0, 0, 7*offset-(int(today.Weekday())+6)%7)
		d.to = d.from.AddDate(0, 0, 6)
	case unitMonth:
		d.from = time.Date(today.Year(), today.Month()+time.Month(offset), 1, 0, 0, 0, 0, time.UTC)
		d.to = d.from.AddDate(0, 1, -1)
	case unitYear:
		d.from = time.Date(today.Year()+offset, 1, 1, 0, 0, 0, 0, time.UTC)
		d.to = d.from.AddDate(1, 0, -1)
	}
	return d
}

// writtenDate is a date to look for. The day is 0 for a month, the month for a year.
type writtenDate struct {
	day, month, year int
	turkish          bool
}

func (w writtenDate) String() string {
	out := strconv.Itoa(w.year)
	if w.month > 0 {
		out = store.MonthName(w.month, w.turkish) + " " + out
	}
	if w.day > 0 {
		out = strconv.Itoa(w.day) + " " + out
	}
	return out
}

// written are the dates to look for: the days of a week one by one.
func (d relativeDate) written(turkish bool) (dates []writtenDate) {
	for day := d.from; !day.After(d.to); day = day.AddDate(0, 0, 1) {
		w := writtenDate{day.Day(), int(day.Month()), day.Year(), turkish}
		if d.unit == unitYear {
			w.month = 0
		}
		if d.unit >= unitMonth {
			w.day = 0
			return []writtenDate{w}
		}
		dates = append(dates, w)
	}
	return dates
}

// withDates puts dates for the words of a query that mean one: "Kasım 2026 faturası"
// for "geçen ayki fatura". A date that no document of the index holds is not put:
// "how is today formatted" asks for source code.
func (s *LeannSearcher) withDates(ctx context.Context, query string, opts SearchConfig) string {
	f, ok := s.scorer.(*FTSScorer)
	if !ok {
		return query
	}
	var out strings.Builder
	var changes []string
	at := 0
	for _, d := range findRelativeDates(query, s.today()) {
		var held []string
		for _, turkish := range []bool{d.turkish, !d.turkish} {
			for _, w := range d.written(turkish) {
				date := w.String()
				var ok bool
				var err error
				if w.day > 0 {
					ok, err = f.store.HoldsDay(ctx, w.year, w.month, w.day)
				} else {
					ok, err = f.store.HoldsMonth(ctx, f.lexQuery(date), w.year, w.month)
				}
				if err != nil {
					log.Printf("dates of %q not looked up: %v", query, err)
					return query
				}
				if ok {
					held = append(held, date)
				}
			}
			if len(held) > 0 || d.unit == unitYear {
				break
			}
		}
		if len(held) == 0 {
			continue
		}
		date := strings.Join(held, ", ")
		changes = append(changes, strconv.Quote(date)+" for "+strconv.Quote(query[d.start:d.end]))
		out.WriteString(query[at:d.start] + date)
		at = d.end
	}
	if len(changes) == 0 {
		return query
	}
	opts.Status.markDated(slices.Clip(changes))
	return out.String() + query[at:]
}

// dateNote says for a prompt which dates the words of a question mean:
// "\n(geçen ay: Kasım 2026)", and that the first of the results is the last or next
// one when it was put there for that. It is empty for a question without
// such words.
func dateNote(question string, results []SearchResult, now time.Time) string {
	if len(results) > 0 && (results[0].asked) {
		if order, next, _, ok := asksForEntry(question, now); ok {
			which := "last"
			if next {
				which = "next"
			} else if order.oldest {
				which = "oldest"
			}
			return "\n(today: " + now.Format(noteTime) + "; the passages are sorted by date: passage [1] is the " + which + " one and answers the question, the others are for comparison)"
		}
	}
	var notes []string
	for _, d := range findRelativeDates(question, now) {
		dates := d.written(d.turkish)
		note := question[d.start:d.end] + ": " + dates[0].String()
		if len(dates) > 1 {
			note += " - " + dates[len(dates)-1].String()
		}
		if held := d.heldBy(results); len(held) > 0 && len(held) < len(results) {
			note += ", the date in passage " + strings.Join(held, ", ")
		}
		notes = append(notes, note)
	}
	if len(notes) == 0 {
		if nextWords.MatchString(question) && eventEntries.namedIn(question) {
			return "\n(today: " + now.Format(noteTime) + ")"
		}
		return ""
	}
	return "\n(" + strings.Join(notes, "; ") + ")"
}

// heldBy are the numbers in a prompt of the passages with a date in d. A small language
// model does not see that a bill of 24.09.2026 is one of September 2026.
func (d relativeDate) heldBy(results []SearchResult) (numbers []string) {
	for i, r := range results {
		if slices.ContainsFunc(resultDays(r), func(day store.Day) bool {
			from := time.Date(day.Year, time.Month(day.Month), max(day.Day, 1), 0, 0, 0, 0, time.UTC)
			if day.Day == 0 && d.unit < unitMonth {
				return false // a month is no day
			}
			return !from.Before(d.from) && !from.After(d.to)
		}) {
			numbers = append(numbers, "["+strconv.Itoa(i+1)+"]")
		}
	}
	return numbers
}

const noteTime = "2 January 2006 15:04"
