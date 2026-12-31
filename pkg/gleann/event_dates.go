package gleann

import (
	"slices"
	"strings"
	"time"

	"github.com/tevfik/gleann/modules/chunking"
)

// An event of a calendar can last for days (MetaDateEnd) and repeat (MetaDateRepeats).
// Its passage has the date of the first time. A search by date finds it at every time it
// takes place, and the result has the date of the time that was found.
const (
	// MetaDateEnd is the key of the last day of an event of several days.
	MetaDateEnd = chunking.DateEndKey
	// MetaDateRepeats is the key of how an event repeats: "weekly on Monday until
	// 2026-06-30 except 2026-04-06, 2026-05-04".
	MetaDateRepeats = chunking.DateRepeatsKey

	except    = " except "
	maxExcept = 150 // days without a repeating event that are kept, the last ones
)

// timeRange is the time a search is limited to, as in SearchConfig.
type timeRange struct{ from, to string }

// opInTime is the operator of the condition for the dates of a search. Its value is a
// timeRange; it is no operator of a caller.
const opInTime FilterOperator = "in time"

// dateIn is the date of a passage in the time r, or "" when it is of another time: its
// own date, or for an event the first time in r that it takes place or, for the order
// OrderNewest, the last one. An event without an end takes place for ever: without an
// end of r the newest time is the last one before now, or else the next.
//
// Dates of one form are ordered like their text, and "~" comes after every character
// of a date, so that "2026-11~" is after every minute of November.
func dateIn(md map[string]any, r timeRange, order string, now time.Time) string {
	date, _ := md[MetaDate].(string)
	lasts, _ := md[MetaDateEnd].(string)
	rule, _ := md[MetaDateRepeats].(string)
	if !dateBound.MatchString(date) {
		return ""
	}
	first, err := time.Parse(dateWithClock[:len(date)], date) // or a month, or a year, of another writer
	if err != nil {
		return ""
	}
	days := 0
	if end, err := time.Parse(time.DateOnly, lasts); err == nil {
		days = max(0, daysBetween(first, end.Add(24*time.Hour-1)))
	}
	in := func(t time.Time) bool {
		at := t.Format(dateWithClock[:len(date)])
		if days > 0 {
			at = t.AddDate(0, 0, days).Format(time.DateOnly) + "~"
		}
		return at >= r.from
	}
	rule, not, _ := strings.Cut(rule, except)
	every := entryRepeats.FindStringSubmatch("- Repeats: " + rule)
	if every == nil || !isDate.MatchString(date) {
		if (r.to == "" || date <= r.to+"~") && in(first) {
			return date
		}
		return ""
	}
	last := r.to
	if last == "" && order == OrderNewest {
		last = max(now.Format(dateWithClock), date, r.from)
	}
	skip, start := strings.Split(not, ", "), first
	if period := map[string]int{"da": 1, "week": 7}[every[2]] * max(1, atoi(every[1])); period > 0 {
		// Days and weeks are counted from shortly before the time asked for.
		low := r.from
		back := days + 2*period
		if low == "" && order == OrderNewest {
			low, back = last, days+(len(skip)+2)*period
		}
		if until := every[5]; until != "" && low > until {
			low, back = until, days+(len(skip)+2)*period
		}
		if low, err := time.Parse(time.DateOnly, low[:min(len(low), 10)]+"0001-01-01"[min(len(low), 10):]); err == nil {
			if n := (daysBetween(first, low) - back) / period; n > 0 {
				first = first.AddDate(0, 0, n*period)
			}
		}
	}
	found := ""
	for t := range withStart(start, repeats(first, every)) {
		at := t.Format(dateWithClock[:len(date)])
		if last != "" && at > last+"~" && (r.to != "" || found != "") {
			break // or there is none up to now, and it is the next one
		}
		if !in(t) || slices.Contains(skip, at[:len(time.DateOnly)]) {
			continue
		}
		if found = at; order != OrderNewest {
			break
		}
	}
	return found
}

// daysBetween is how many whole days t is after start. (A time.Duration holds only 292
// years.)
func daysBetween(start, t time.Time) int { return int((t.Unix() - start.Unix()) / (24 * 60 * 60)) }

// inTime reports whether a passage is of a time (opInTime).
func inTime(md map[string]any, value any) bool {
	r, ok := value.(timeRange)
	return ok && dateIn(md, r, "", time.Time{}) != ""
}

// onDates gives the results of a search by date the dates that they were found with.
func onDates(results []SearchResult, opts SearchConfig) []SearchResult {
	if !opts.byDate() {
		return results
	}
	for i, r := range results {
		if r.Metadata[MetaDateRepeats] == nil || passageDate(r.Metadata) == "" {
			continue
		}
		at := dateIn(r.Metadata, timeRange{opts.DateFrom, opts.DateTo}, opts.Order, time.Now())
		if at == "" || at == passageDate(r.Metadata) {
			continue
		}
		md := make(map[string]any, len(r.Metadata))
		for k, v := range r.Metadata {
			md[k] = v
		}
		md[MetaDate] = at
		if lasts, ok := md[MetaDateEnd].(string); ok { // the last day of that time
			first, _ := time.Parse(time.DateOnly, passageDate(r.Metadata)[:len(time.DateOnly)])
			end, err := time.Parse(time.DateOnly, lasts)
			start, _ := time.Parse(time.DateOnly, at[:len(time.DateOnly)])
			if err == nil {
				md[MetaDateEnd] = start.Add(end.Sub(first)).Format(time.DateOnly)
			}
		}
		results[i].Metadata = md
	}
	return results
}
