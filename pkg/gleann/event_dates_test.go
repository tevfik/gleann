package gleann

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/modules/chunking"
)

func TestDateIn(t *testing.T) {
	event := func(date, end, repeats string) map[string]any {
		md := map[string]any{MetaDate: date}
		if end != "" {
			md[MetaDateEnd] = end
		}
		if repeats != "" {
			md[MetaDateRepeats] = repeats
		}
		return md
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) // a Thursday
	weekly := event("2026-01-05T10:00", "", "weekly on Monday except 2026-12-28, 2027-01-11")
	for _, c := range []struct {
		name     string
		md       map[string]any
		from, to string
		order    string
		want     string
	}{
		{"a plain date", event("2026-03-04", "", ""), "2026-03", "2026-03", "", "2026-03-04"},
		{"of another month", event("2026-03-04", "", ""), "2026-04", "", "", ""},
		{"a month", event("2026-03", "", ""), "2026-03", "2026-03", "", "2026-03"},
		{"a month that repeats", event("2026-03", "2026-04-02", "weekly except 2026-03-08"), "2026-03", "", "", "2026-03"},
		{"no date", map[string]any{}, "2026", "", "", ""},
		{"not a date of ours", map[string]any{MetaDate: "soon", MetaDateRepeats: 3}, "2026", "", "", ""},
		{"in the middle of a holiday", event("2026-08-01", "2026-08-15", ""), "2026-08-10", "2026-08-10", "", "2026-08-01"},
		{"its last day", event("2026-08-01T09:00", "2026-08-15", ""), "2026-08-15T18:00", "", "", "2026-08-01T09:00"},
		{"the day after", event("2026-08-01", "2026-08-15", ""), "2026-08-16", "", "", ""},
		{"the day before", event("2026-08-01", "2026-08-15", ""), "", "2026-07-31", "", ""},
		{"next week", weekly, "2027-01-04", "2027-01-10", "", "2027-01-04T10:00"},
		{"a week it was cancelled", weekly, "2026-12-28", "2027-01-03", "", ""},
		{"another day", weekly, "2027-01-05", "2027-01-05", "", ""},
		{"the next one", weekly, "2026-12-31", "", OrderOldest, "2027-01-04T10:00"},
		{"the last one", weekly, "", "", OrderNewest, "2026-12-21T10:00"},
		{"the first one", weekly, "", "", OrderOldest, "2026-01-05T10:00"},
		{"the last of a month", weekly, "2026-11", "2026-11", OrderNewest, "2026-11-30T10:00"},
		{"before it began", weekly, "2025", "2025", "", ""},
		{"after it ended", event("2026-01-05", "", "weekly until 2026-06-30"), "2026-07", "", "", ""},
		{"a birthday", event("1980-05-14", "", "yearly"), "2027-05-10", "2027-05-16", "", "2027-05-14"},
		{"a camp every year", event("2024-07-01", "2024-07-07", "yearly"), "2026-07-05", "2026-07-05", "", "2026-07-01"},
		{"only in the future", event("2027-02-01", "", "monthly"), "", "", OrderNewest, "2027-02-01"},
		{"the last one of those that ended", event("2026-01-05T10:00", "", "weekly until 2026-06-30"), "", "", OrderNewest, "2026-06-29T10:00"},
		{"the last one from a day on that has none yet", weekly, "2027-01-01", "", OrderNewest, "2027-01-04T10:00"},
		{"a first day that is not in the rule", event("2026-01-07", "", "weekly on Monday"), "2026-01-07", "2026-01-07", "", "2026-01-07"},
		{"the day after such a day", event("2026-01-07", "", "weekly on Monday"), "2026-01-08", "", "", "2026-01-12"},
		{"the last of a weekday of the month", event("2026-01-13", "", "monthly on the 2nd Tuesday until 2026-06-09"), "2026-06", "", "", "2026-06-09"},
		{"none after the last of a weekday", event("2026-01-13", "", "monthly on the 2nd Tuesday until 2026-06-08"), "2026-06", "", "", ""},
		{"a rule that is none", event("2026-01-05", "", "now and then"), "2026-02", "", "", ""},
	} {
		if got := dateIn(c.md, timeRange{c.from, c.to}, c.order, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	for _, date := range []string{"", "2026", "2026-03", "2026-03-01", "2026-03-01T10:00", "soon"} {
		got := onDates([]SearchResult{{Metadata: event(date, "2026-03-04", "weekly")}}, SearchConfig{DateFrom: "2026-03-09"})
		if d := got[0].Metadata[MetaDate]; len(date) > 7 && !strings.HasPrefix(d.(string), "2026-03-08") || len(date) <= 7 && d != date {
			t.Errorf("a result dated %q gets %v", date, d)
		}
	}
	if inTime(map[string]any{MetaDate: "2026-01-01"}, "2026") {
		t.Error("a filter of a caller is taken for a time")
	}
}

const eventCalendar = `BEGIN:VCALENDAR
X-WR-TIMEZONE:Europe/Istanbul
BEGIN:VEVENT
UID:weekly
DTSTART;TZID=Europe/Istanbul:20260105T100000
DTEND;TZID=Europe/Istanbul:20260105T110000
RRULE:FREQ=WEEKLY;BYDAY=MO
EXDATE;TZID=Europe/Istanbul:20261228T100000,20270111T100000
SUMMARY:Team meeting
BEGIN:VALARM
UID:alarm
END:VALARM
END:VEVENT
BEGIN:VEVENT
UID:weekly
RECURRENCE-ID;TZID=Europe/Istanbul:20270104T100000
DTSTART;TZID=Europe/Istanbul:20270105T140000
DTEND;TZID=Europe/Istanbul:20270105T150000
SUMMARY:Team meeting moved
END:VEVENT
BEGIN:VEVENT
DTSTART;VALUE=DATE:20270801
DTEND;VALUE=DATE:20270816
SUMMARY:Holiday at the sea
END:VEVENT
BEGIN:VEVENT
DTSTART:20260131T100000
RRULE:FREQ=MONTHLY;BYMONTHDAY=-1
SUMMARY:Rent
END:VEVENT
BEGIN:VEVENT
DTSTART:20260107T220000
DTEND:20260108T010000
SUMMARY:Night train
END:VEVENT
END:VCALENDAR
`

func TestCalendarMarks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.ics")
	if err := os.WriteFile(path, []byte(eventCalendar), 0o600); err != nil {
		t.Fatal(err)
	}
	text, err := NewNativeExtractor().Extract(path)
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, text,
		"<!-- date: 2026-01-05T10:00 repeats: weekly except 2026-12-28, 2027-01-04, 2027-01-11 -->\n- Date: 2026-01-05 10:00 - 11:00\n- Repeats: weekly\n- Not on: 2026-12-28, 2027-01-04, 2027-01-11\n",
		"## Team meeting moved\n\n<!-- date: 2027-01-05T14:00 -->\n",
		"<!-- date: 2027-08-01 ends: 2027-08-15 -->\n",
		"<!-- date: 2026-01-31T10:00 -->\n", // on the last day of the month, which is not counted on
		"<!-- date: 2026-01-07T22:00 ends: 2026-01-08 -->\n")
	if plain := chunking.WithoutDateMarks(text); strings.Contains(plain, "<!--") {
		t.Errorf("a mark is left in:\n%s", plain)
	}
}

// The days of a rule, its end and the days without the event are those of its start,
// whatever clock the file has them on.
func TestCalendarClocks(t *testing.T) {
	event := func(lines ...string) string {
		return "BEGIN:VEVENT\n" + strings.Join(lines, "\n") + "\nEND:VEVENT\n"
	}
	const outlook = "BEGIN:VTIMEZONE\nTZID:Turkey Standard Time\nBEGIN:STANDARD\nDTSTART:16010101T000000\nTZOFFSETFROM:+0300\nTZOFFSETTO:+0300\nEND:STANDARD\nEND:VTIMEZONE\n"
	const california = "X-WR-TIMEZONE:America/Los_Angeles\n"
	for _, c := range []struct{ name, calendar, want string }{
		{"the end in UTC is on the day before", event("DTSTART;TZID=America/Los_Angeles:20260302T170000", "RRULE:FREQ=DAILY;UNTIL=20260311T065959Z"),
			"2026-03-02T17:00 repeats: daily until 2026-03-10 "},
		{"the end in UTC is on the day after", event("DTSTART;TZID=Europe/Istanbul:20260302T010000", "RRULE:FREQ=DAILY;UNTIL=20260330T220000Z"),
			"2026-03-02T01:00 repeats: daily until 2026-03-31 "},
		{"the end is before the time of its day", event("DTSTART:20260302T100000", "RRULE:FREQ=DAILY;UNTIL=20260310T090000"),
			"2026-03-02T10:00 repeats: daily until 2026-03-09 "},
		{"the end is before the start", event("DTSTART:20260302T100000", "RRULE:FREQ=DAILY;UNTIL=20260102T090000"),
			"2026-03-02T10:00 repeats: daily until 2026-03-02 "},
		{"the end is no day", event("DTSTART:20260302T100000", "RRULE:FREQ=DAILY;UNTIL=soon"), "2026-03-02T10:00 "},
		{"whole days have no clock", california + event("DTSTART;VALUE=DATE:20260302", "RRULE:FREQ=DAILY;UNTIL=20260310T000000Z", "EXDATE:20260304T000000Z"),
			"2026-03-02 repeats: daily until 2026-03-10 except 2026-03-04 "},
		{"a day left out in UTC", california + event("DTSTART:20260106T010000Z", "RRULE:FREQ=WEEKLY", "EXDATE:20260113T010000Z"),
			"2026-01-05T17:00 repeats: weekly except 2026-01-12 "},
		{"a day moved in UTC", event("UID:a", "DTSTART;TZID=America/Los_Angeles:20260105T170000", "RRULE:FREQ=WEEKLY") + event("UID:a", "RECURRENCE-ID:20260113T010000Z", "DTSTART:20260114T100000"),
			"2026-01-05T17:00 repeats: weekly except 2026-01-12 "},
		{"weekdays in UTC", california + event("DTSTART:20260106T010000Z", "RRULE:FREQ=WEEKLY;BYDAY=TU,TH"),
			"2026-01-05T17:00 repeats: weekly on Monday, Wednesday "},
		{"a weekday of the month in UTC", california + event("DTSTART:20260106T010000Z", "RRULE:FREQ=MONTHLY;BYDAY=1TU"), "2026-01-05T17:00 "},
		{"weeks from Sunday", event("DTSTART:20260104T100000", "RRULE:FREQ=WEEKLY;INTERVAL=2;WKST=SU;BYDAY=SU,TU"),
			"2026-01-04T10:00 repeats: every 2 weeks from Sunday on Tuesday, Sunday "},
		{"weeks from Sunday without one", event("DTSTART:20260105T100000", "RRULE:FREQ=WEEKLY;INTERVAL=2;WKST=SU;BYDAY=MO,WE"),
			"2026-01-05T10:00 repeats: every 2 weeks on Monday, Wednesday "},
		{"until midnight", event("DTSTART:20261130T180000", "DTEND:20261201T000000"), "2026-11-30T18:00 "},
		{"until after midnight", event("DTSTART:20261130T180000", "DTEND:20261201T000100"), "2026-11-30T18:00 ends: 2026-12-01 "},
		{"days long", event("DTSTART;VALUE=DATE:20261130", "DURATION:P3D"), "2026-11-30 ends: 2026-12-02 "},
		{"hours long", event("DTSTART:20261130T180000", "DURATION:P1DT7H30M"), "2026-11-30T18:00 ends: 2026-12-02 "},
		{"seconds long", event("DTSTART:20261130T233000", "DURATION:PT3600S"), "2026-11-30T23:30 ends: 2026-12-01 "},
		{"the end in UTC in summer", "X-WR-TIMEZONE:Europe/Berlin\n" + event("DTSTART:20260302T080000Z", "RRULE:FREQ=DAILY;UNTIL=20260401T080000Z"),
			"2026-03-02T09:00 repeats: daily until 2026-04-01 "},
		{"a day left out in UTC in summer", "X-WR-TIMEZONE:Europe/London\n" + event("DTSTART:20260105T233000Z", "RRULE:FREQ=WEEKLY", "EXDATE:20260706T233000Z"),
			"2026-01-05T23:30 repeats: weekly except 2026-07-06 "},
		{"a time zone of the calendar", outlook + event("DTSTART;TZID=Turkey Standard Time:20260302T010000", "RRULE:FREQ=DAILY;UNTIL=20260330T220000Z", "EXDATE:20260304T220000Z"),
			"2026-03-02T01:00 repeats: daily until 2026-03-31 except 2026-03-05 "},
		{"a time zone nobody knows", event("DTSTART;TZID=Nowhere:20260302T235900", "RRULE:FREQ=DAILY;UNTIL=20260331T120000Z"),
			"2026-03-02T23:59 repeats: daily until 2026-03-31 "},
		{"a start that is not in the rule counts", event("DTSTART:20260107T100000", "RRULE:FREQ=WEEKLY;BYDAY=MO;COUNT=3"),
			"2026-01-07T10:00 repeats: weekly on Monday until 2026-01-19 "},
		{"not that long", event("DTSTART:20261130T180000", "DURATION:PT45M"), "2026-11-30T18:00 "},
	} {
		text, err := NewNativeExtractor().Extract(writeFile(t, "a.ics", []byte("BEGIN:VCALENDAR\n"+c.calendar+"END:VCALENDAR\n")))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(text, "<!-- date: "+c.want+"-->") {
			t.Errorf("%s: no %q in\n%s", c.name, c.want, text)
		}
	}
	md := map[string]any{MetaDate: "2026-01-04T10:00", MetaDateRepeats: "every 2 weeks from Sunday on Tuesday, Sunday"}
	var days []string
	for day := 1; day <= 31; day++ {
		d := time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
		if dateIn(md, timeRange{d, d}, "", time.Now()) != "" {
			days = append(days, d[8:])
		}
	}
	if got := strings.Join(days, " "); got != "04 06 18 20" {
		t.Errorf("every 2 weeks from Sunday: %s", got)
	}
}

// A listing by date is read in pages; an event that repeats is not where its first time is.
func TestListingHasRepeatingEvents(t *testing.T) {
	items := []Item{datedItem("a.ics", "2020-01-06", "Weekly meeting")}
	items[0].Metadata[MetaDateRepeats] = "weekly"
	first := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range maxDated + 100 {
		items = append(items, datedItem("note"+strconv.Itoa(i)+".md", first.AddDate(0, 0, i%2000).Format(time.DateOnly), "note "+strconv.Itoa(i)))
	}
	s := builtSearcher(t, items)
	for _, opts := range [][]SearchOption{{WithOrder(OrderNewest)}, {WithOrder(OrderOldest), WithDates("2027-01", "")}, {WithOrder(OrderNewest), WithDates("2026-07", "2026-07")}} {
		got, err := s.Search(context.Background(), "", append(opts, WithTopK(3))...)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 || got[0].Metadata["source"] != "a.ics" {
			t.Errorf("%d results without the meeting first", len(got))
		}
	}
}

// A search by date finds an event at every time it takes place, in the fast ways to
// filter as well, and says which time it is.
func TestSearchFindsEventsWhenTheyTakePlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.ics")
	if err := os.WriteFile(path, []byte(eventCalendar), 0o600); err != nil {
		t.Fatal(err)
	}
	text, err := NewNativeExtractor().Extract(path)
	if err != nil {
		t.Fatal(err)
	}
	var items []Item
	for _, c := range chunking.NewMarkdownChunker(400, 0).ChunkMarkdown(text, "a.ics") {
		c.Metadata["source"] = "a.ics"
		items = append(items, Item{Text: c.Text, Metadata: c.Metadata})
	}
	for range 300 { // so that the events are not among the first candidates
		items = append(items, datedItem("notes.txt", "2020-01-01", "a team meeting about the team meeting"+strings.Repeat(" x", len(items)%7)))
	}
	s := builtSearcher(t, items)
	for _, c := range []struct {
		query, from, to, order string
		want                   []string // title and date, in any order without an order
	}{
		{"team meeting", "2026-12-14", "2026-12-20", "", []string{"Team meeting 2026-12-14T10:00"}},
		{"team meeting", "2026-12-28", "2027-01-03", "", nil},
		{"team meeting", "2027-01-04", "2027-01-10", "", []string{"Team meeting moved 2027-01-05T14:00"}},
		{"meeting", "2027-01-01", "", OrderOldest, []string{"Team meeting moved 2027-01-05T14:00", "Team meeting 2027-01-18T10:00"}},
		{"holiday", "2027-08-10", "2027-08-10", "", []string{"Holiday at the sea 2027-08-01"}},
		{"", "2027-01-01", "", OrderOldest, []string{"Team meeting moved 2027-01-05T14:00", "Team meeting 2027-01-18T10:00", "Holiday at the sea 2027-08-01"}},
	} {
		got, err := s.Search(context.Background(), c.query, WithDates(c.from, c.to), WithOrder(c.order), WithMetadataFilter(MetadataFilter{Field: "source", Operator: OpEqual, Value: "a.ics"}))
		if err != nil {
			t.Fatal(err)
		}
		var found []string
		for _, r := range got {
			title, _ := r.Metadata["section_title"].(string)
			found = append(found, title+" "+passageDate(r.Metadata))
		}
		if !reflect.DeepEqual(found, c.want) {
			t.Errorf("%q from %s to %s %s: %v, want %v", c.query, c.from, c.to, c.order, found, c.want)
		}
	}
}

// Whatever a mark says, reading it ends, and the date is in the time asked for.
func FuzzDateIn(f *testing.F) {
	f.Add("2026-01-05T10:00", "", "weekly on Monday until 2027-01-01 except 2026-02-02", "2026-02", "2026-03", true)
	f.Add("2026-01-31", "2026-02-02", "monthly on the last Friday", "2026-02", "", false)
	f.Add("2024-02-29", "", "every 99999999999999999999 years", "2026", "", true)
	f.Add("2026-03", "", "daily except 2026-03-02", "2026", "", false)
	f.Add("0001-01-01", "9999-12-31", "daily", "9999", "9999", true)
	f.Fuzz(func(t *testing.T, date, end, rule, from, to string, newest bool) {
		if _, err := ParseDateBound(from); err != nil || from > to+"~" && to != "" {
			return
		}
		if _, err := ParseDateBound(to); err != nil {
			return
		}
		order := ""
		if newest {
			order = OrderNewest
		}
		start := time.Now()
		got := dateIn(map[string]any{MetaDate: date, MetaDateEnd: end, MetaDateRepeats: rule}, timeRange{strings.TrimSpace(from), strings.TrimSpace(to)}, order, time.Now())
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%v for %q", d, rule)
		}
		if got != "" && (!dateBound.MatchString(got) || to != "" && got > strings.TrimSpace(to)+"~") {
			t.Errorf("%q in %q to %q", got, from, to)
		}
	})
}

// The start of the counting is moved for speed; it finds the same times.
func TestDateInOfOldEvents(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for _, rule := range []string{"daily", "every 3 days", "weekly", "weekly on Monday, Friday", "every 2 weeks on Tuesday, Sunday", "every 2 weeks from Sunday on Tuesday, Sunday", "every 3 weeks from Wednesday on Tuesday, Thursday", "every 5 weeks until 2026-10-01", "daily except 2026-12-31, 2026-12-30, 2026-11-02"} {
		first := time.Date(2020, 2, 13, 9, 0, 0, 0, time.UTC)
		every := entryRepeats.FindStringSubmatch("- Repeats: " + strings.Split(rule, except)[0])
		md := map[string]any{MetaDate: first.Format(dateWithClock), MetaDateRepeats: rule}
		for day := range 60 {
			from := time.Date(2026, 10, 1+3*day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
			to := time.Date(2026, 10, 12+3*day, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
			oldest, newest, last := "", "", ""
			for at := range repeats(first, every) {
				d := at.Format(dateWithClock)
				if d > to+"~" {
					break
				}
				if strings.Contains(rule, d[:10]) && strings.Contains(rule, except) {
					continue
				}
				if d <= now.Format(dateWithClock) {
					last = d
				}
				if d >= from {
					newest = d
					if oldest == "" {
						oldest = d
					}
				}
			}
			if got := dateIn(md, timeRange{from, to}, "", now); got != oldest {
				t.Errorf("%s from %s: %q, want %q", rule, from, got, oldest)
			}
			if got := dateIn(md, timeRange{from, to}, OrderNewest, now); got != newest {
				t.Errorf("%s the newest from %s: %q, want %q", rule, from, got, newest)
			}
			if got := dateIn(md, timeRange{"", to}, OrderNewest, now); to < "2026-12-31" && got != last {
				t.Errorf("%s the newest up to %s: %q, want %q", rule, to, got, last)
			}
		}
	}
	start := time.Now()
	dateIn(map[string]any{MetaDate: "0001-01-01", MetaDateRepeats: "daily"}, timeRange{from: "2026"}, "", now)
	dateIn(map[string]any{MetaDate: "0001-01-01", MetaDateRepeats: "daily"}, timeRange{}, OrderNewest, now)
	if d := time.Since(start); d > 50*time.Millisecond {
		t.Errorf("an event of the year one took %v", d)
	}
}
