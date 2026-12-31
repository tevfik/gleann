package gleann

import (
	"iter"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// entryRepeats reads how a calendar entry repeats, as the reader of calendars writes
// it: "- Repeats: every 2 weeks on Monday, Friday until 2026-06-30". Weeks are counted
// from Monday, or as "every 2 weeks from Sunday on Sunday, Tuesday" says.
var entryRepeats = regexp.MustCompile(`(?m)^- Repeats: (?:every (\d+) )?(da|week|month|year)\pL*(?: from (\pL+day))?(?: on (the \w+ \pL+|[\pL, ]+?))?(?: until (\d{4}-\d\d-\d\d))?$`)

// repeats yields the times of an event that starts at start. rule is a match of
// entryRepeats.
func repeats(start time.Time, rule []string) iter.Seq[time.Time] {
	step := min(max(1, atoi(rule[1])), 10_000) // a longer one does not repeat before the end
	end := time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)
	if until, err := time.Parse(time.DateOnly, rule[5]); err == nil {
		end = until.AddDate(0, 0, 1)
	}
	var days []int // after the day of start, in its week
	if rule[2] == "week" {
		from := 1
		for d := range 7 {
			if time.Weekday(d).String() == rule[3] {
				from = d
			}
		}
		for d := range 7 {
			if strings.Contains(rule[4], time.Weekday((from+d)%7).String()) {
				days = append(days, d-(int(start.Weekday())-from+7)%7)
			}
		}
	}
	if days == nil {
		days = []int{0}
	}
	ordinal, weekday, inMonth := strings.Cut(strings.TrimPrefix(rule[4], "the "), " ")
	inMonth = inMonth && strings.HasPrefix(rule[4], "the ")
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
				fits := t.Day() == start.Day() // not in a month without a 31st
				if inMonth {
					months := n
					if rule[2] == "year" {
						months = 12 * n
					}
					t, fits = weekdayInMonth(start, months, ordinal, weekday)
				}
				if !t.Before(end) {
					return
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

// withStart yields start and then the times after it: an event takes place when it
// starts, whether that is a day of its rule or not.
func withStart(start time.Time, times iter.Seq[time.Time]) iter.Seq[time.Time] {
	return func(yield func(time.Time) bool) {
		if !yield(start) {
			return
		}
		for t := range times {
			if t.After(start) && !yield(t) {
				return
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
