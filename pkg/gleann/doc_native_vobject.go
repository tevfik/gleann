package gleann

import (
	"bufio"
	"bytes"
	"cmp"
	"fmt"
	"io"
	"mime/quotedprintable"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/textenc"
	"github.com/tevfik/gleann/modules/chunking"
)

// ── Calendars (.ics) and contacts (.vcf) ───────────────────────
// Both are lists of NAME;PARAMETER=VALUE:TEXT lines between BEGIN and END (RFC
// 5545, RFC 6350, vCard 2.1). An event or a person becomes a section of its own.

// fileStarts reports whether a file starts with one of the given texts. It tells
// files from others with the same extension: genetic variants are .vcf too.
func fileStarts(path string, starts ...string) bool {
	text := fileHead(path)
	for _, s := range starts {
		if len(text) >= len(s) && strings.EqualFold(text[:len(s)], s) {
			return true
		}
	}
	return false
}

// fileHead is the start of a file as text, "" when it cannot be read.
func fileHead(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	head := make([]byte, 256)
	n, _ := io.ReadFull(f, head)
	return strings.TrimSpace(textenc.Decode(head[:n]))
}

// vProperty is one line of such a file.
type vProperty struct {
	name   string // in capitals, without its group: "TEL"
	params map[string]string
	value  string // as written, with its escapes
}

// vText undoes the escapes of a value.
var vText = strings.NewReplacer(`\\`, `\`, `\n`, "\n", `\N`, "\n", `\,`, ",", `\;`, ";", `\:`, ":")

func (p vProperty) text() string { return strings.TrimSpace(vText.Replace(p.value)) }

// parts are the parts of a value of several, as a name or an address, that say
// something.
func (p vProperty) parts() []string {
	var out []string
	for _, part := range strings.Split(strings.ReplaceAll(p.value, `\;`, "\x00"), ";") {
		part = vText.Replace(strings.ReplaceAll(part, "\x00", ";"))
		if part = strings.Join(strings.Fields(part), " "); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// vProperties calls f for each line of the file, with a long line put together.
func vProperties(filePath string, f func(vProperty)) error {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}
	var line []byte
	flush := func() {
		if p, ok := parseVProperty(line); ok {
			f(p)
		}
		line = line[:0]
	}
	if bytes.HasPrefix(data, []byte("\xff\xfe")) || bytes.HasPrefix(data, []byte("\xfe\xff")) {
		data = []byte(textenc.Decode(data)) // UTF-16
	}
	sc := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	sc.Buffer(nil, len(data)+1)
	for sc.Scan() {
		next := bytes.TrimRight(sc.Bytes(), "\r")
		switch {
		case len(next) > 0 && (next[0] == ' ' || next[0] == '\t'):
			line = append(line, next[1:]...)
		case bytes.HasSuffix(line, []byte("=")) && quotedPrintable.Match(line): // vCard 2.1 breaks a line so
			line = append(line[:len(line)-1], next...)
		default:
			flush()
			line = append(line, next...)
		}
	}
	flush()
	return sc.Err()
}

var quotedPrintable = regexp.MustCompile(`(?i)^[^:]*;(?:ENCODING=)?QUOTED-PRINTABLE[;:]`)

// maxVParams is how many parameters of a line are read; more are no calendar.
const maxVParams = 100

func parseVProperty(line []byte) (vProperty, bool) {
	// A parameter in quotes can hold the colon that ends the parameters.
	end, from, quoted := -1, 0, false
	var head []string
	for i, c := range line {
		if c == '"' {
			quoted = !quoted
		} else if (c == ':' || c == ';') && !quoted {
			if len(head) <= maxVParams {
				head = append(head, string(line[from:i]))
			}
			from = i + 1
			if c == ':' {
				end = i
				break
			}
		}
	}
	if end < 1 {
		return vProperty{}, false
	}
	name := head[0]
	if i := strings.LastIndexByte(name, '.'); i >= 0 { // item1.TEL
		name = name[i+1:]
	}
	p := vProperty{name: strings.ToUpper(name), params: map[string]string{}}
	for _, param := range head[1:] {
		key, value, found := strings.Cut(param, "=")
		if !found { // vCard 2.1: TEL;CELL
			key, value = "TYPE", param
			if strings.EqualFold(param, "QUOTED-PRINTABLE") || strings.EqualFold(param, "BASE64") {
				key = "ENCODING"
			}
		}
		key = strings.ToUpper(key)
		p.params[key] = ublJoin(",", p.params[key], strings.Trim(value, `"`))
	}
	value := line[end+1:]
	if strings.EqualFold(p.params["ENCODING"], "QUOTED-PRINTABLE") {
		value, _ = io.ReadAll(quotedprintable.NewReader(bytes.NewReader(value))) // what is there of a damaged one
	}
	p.value = textenc.DecodeAs(value, p.params["CHARSET"])
	return p, true
}

// vSection writes an event or a contact. mark is the date mark of an event, or "".
func vSection(b *strings.Builder, title, mark string, fields []string, text string) {
	b.WriteString("## " + cmp.Or(title, "-") + "\n\n")
	if mark != "" {
		b.WriteString(mark + "\n")
	}
	for _, f := range fields {
		b.WriteString("- " + f + "\n")
	}
	b.WriteString("\n")
	if text != "" {
		b.WriteString(text + "\n\n")
	}
}

func (n *NativeExtractor) extractCalendar(filePath string) (string, error) {
	var b strings.Builder
	b.WriteString("# " + filepath.Base(filePath) + "\n\n")
	var (
		open   []string // the components around the line
		zone   string
		found  = map[string][]vProperty{}
		inside string // the event or task being read
		facts  = factsOf(filePath)
	)
	// end closes the innermost component of a kind, with those in it that a damaged
	// file does not end.
	end := func(kind string) {
		for i := len(open) - 1; i >= 0; i-- {
			if open[i] != kind {
				continue
			}
			open = open[:i]
			if inside != "" && !slices.Contains(open, inside) {
				inside = ""
				writeEvent(&b, found, zone, facts)
				clear(found)
			}
			return
		}
	}
	err := vProperties(filePath, func(p vProperty) {
		switch p.name {
		case "BEGIN":
			kind := strings.ToUpper(p.text())
			if kind == "VEVENT" || kind == "VTODO" || kind == "VJOURNAL" {
				end(inside) // events are not in each other: the last one has no end
				inside = kind
			}
			open = append(open, kind)
		case "END":
			end(strings.ToUpper(p.text()))
		case "X-WR-CALNAME":
			if name := p.text(); name != "" {
				b.WriteString(name + "\n\n")
			}
		case "X-WR-TIMEZONE":
			zone = p.text()
		default:
			// A reminder inside an event has a description of its own.
			if inside != "" && open[len(open)-1] == inside {
				found[p.name] = append(found[p.name], p)
			}
		}
	})
	end(inside) // a file that was cut off
	return b.String(), err
}

// eventClock reads a time as eventTime writes it; clock is false for a whole day.
func eventClock(text string) (t time.Time, clock bool) {
	if t, err := time.Parse(eventMinutes, text[:min(len(text), len(eventMinutes))]); err == nil {
		return t, true
	}
	t, _ = time.Parse(time.DateOnly, text)
	return t, false
}

// calendarFacts is what the events of a calendar need to know from the rest of it.
type calendarFacts struct {
	// moved are the times of repeating events, by their UID, for which the calendar has
	// an event of its own: one that was moved or changed.
	moved map[string][]vProperty
	// zones are the offsets of the time zones that the calendar describes, by their
	// names, the one of winter first. Outlook has names of its own, "Turkey Standard Time".
	zones map[string][]*time.Location
}

func factsOf(filePath string) calendarFacts {
	moved, zones := map[string][]vProperty{}, map[string][]*time.Location{}
	uid, was := "", vProperty{}
	id, part := "", ""                            // the time zone and the part of it that is being read
	alarm := false                                // a reminder can have a UID too
	_ = vProperties(filePath, func(p vProperty) { // what cannot be read is reported by the reading of the events
		if alarm && p.name != "BEGIN" && p.name != "END" {
			return
		}
		switch p.name {
		case "BEGIN":
			part = strings.ToUpper(p.text())
			if alarm = part == "VALARM"; part == "VEVENT" {
				uid, was = "", vProperty{}
			}
		case "TZID":
			id = p.text()
		case "TZOFFSETTO":
			if t, err := time.Parse("-0700", p.text()[:min(len(p.text()), 5)]); err == nil && len(zones[id]) < 100 {
				_, offset := t.Zone()
				at := len(zones[id])
				if part == "STANDARD" {
					at = 0
				}
				zones[id] = slices.Insert(zones[id], at, time.FixedZone("", offset))
			}
		case "UID":
			uid = p.text()
		case "RECURRENCE-ID":
			was = p
		case "END":
			alarm = false
			if strings.EqualFold(p.text(), "VEVENT") && uid != "" && was.value != "" {
				moved[uid] = append(moved[uid], was)
			}
		}
	})
	return calendarFacts{moved, zones}
}

// writeEvent writes the section of an event. zone is the time zone of the calendar.
func writeEvent(b *strings.Builder, found map[string][]vProperty, zone string, facts calendarFacts) {
	text := func(name string) string {
		if len(found[name]) == 0 {
			return ""
		}
		return found[name][0].text()
	}
	var fields []string
	field := func(name, value string) {
		if value = strings.Join(strings.Fields(value), " "); value != "" {
			fields = append(fields, name+": "+value)
		}
	}
	// The times of an event that are in UTC, as the end of a rule always is, are put on
	// the clock of its start.
	local := inZone(zone)
	utcStart := time.Time{}
	unsure := time.Duration(0) // by how much local can be wrong
	if list := found["DTSTART"]; len(list) > 0 {
		id := list[0].params["TZID"]
		if t, err := time.Parse(eventUTC, list[0].text()); err == nil {
			utcStart = t
		} else if own := inZone(id); own != nil {
			local = own
		} else if offsets := facts.zones[id]; id != "" && len(offsets) > 0 {
			at, _ := time.Parse("20060102T150405", list[0].text())
			unsure = time.Hour
			local = func(t time.Time) time.Time {
				// A time of this event has its time of day, in winter as in summer.
				for _, offset := range offsets {
					if t := t.In(offset); t.Hour() == at.Hour() && t.Minute() == at.Minute() {
						return t
					}
				}
				return t.In(offsets[0])
			}
		} else if id != "" {
			unsure = 24 * time.Hour
		}
	}
	date := func(name string) (string, bool) {
		if len(found[name]) == 0 {
			return "", false
		}
		return eventTime(found[name][0], local)
	}
	start, day := date("DTSTART")
	starts, clock := eventClock(start)
	if day {
		local = time.Time.UTC // whole days are on no clock
	}
	end, _ := date("DTEND")
	if d := eventDuration.FindStringSubmatch(text("DURATION")); end == "" && d != nil && !starts.IsZero() {
		if t := starts.AddDate(0, 0, 7*atoi(d[1])+atoi(d[2])); day {
			end = t.Format(time.DateOnly)
		} else {
			t = t.Add(time.Duration(atoi(d[3]))*time.Hour + time.Duration(atoi(d[4]))*time.Minute + time.Duration(atoi(d[5]))*time.Second)
			end = t.Format(eventMinutes) + strings.TrimPrefix(start, starts.Format(eventMinutes))
		}
	}
	switch {
	case day && end != "":
		// The end of whole days is the day after the last.
		if t, err := time.Parse(time.DateOnly, end); err == nil {
			end = t.AddDate(0, 0, -1).Format(time.DateOnly)
		}
		if end <= start {
			end = ""
		}
	case len(end) > 10 && len(start) > 10 && end[:10] == start[:10]:
		end = end[11:]
	}
	var lastDay time.Time // of an event of several days
	if t, clock := eventClock(end); len(end) >= len(time.DateOnly) {
		if clock {
			t = t.Add(-time.Minute) // until midnight is not on the next day
		}
		if t.Format(time.DateOnly) > starts.Format(time.DateOnly) {
			lastDay = t
		}
	}
	if end != "" && end != start {
		start += " - " + end
	}
	field("Date", start)
	due, _ := date("DUE")
	field("Due", due)
	shift := 0 // the days of a rule in UTC are those of UTC
	if !utcStart.IsZero() {
		shift = daysBetween(utcStart.Truncate(24*time.Hour), starts.Truncate(24*time.Hour))
	}
	// dayOf is the day of a time of the event, which is the one in the time zone of its
	// start, also in a part of the year with another offset.
	dayOf := func(v vProperty) string {
		if t, err := time.Parse(eventUTC, v.text()); err == nil && !utcStart.IsZero() && !day {
			return t.AddDate(0, 0, shift).Format(time.DateOnly)
		}
		t, _ := eventTime(v, local)
		return t[:min(len(t), len(time.DateOnly))]
	}
	until := ""
	if m := eventUntil.FindStringSubmatch(text("RRULE")); m != nil {
		last := vProperty{value: strings.ToUpper(m[1])}
		until = dayOf(last)
		at, from := last.value, starts
		if utcStart.IsZero() {
			at, _ = eventTime(last, local)
		} else if t, err := time.Parse(eventUTC, at); err == nil {
			at, from = t.Format(eventMinutes), utcStart
		}
		if end, timed := eventClock(at); timed && clock {
			if t := time.Date(end.Year(), end.Month(), end.Day(), from.Hour(), from.Minute(), 0, 0, time.UTC); t.After(end.Add(unsure)) {
				before, _ := time.Parse(time.DateOnly, until) // it ends before the time of that day
				until = before.AddDate(0, 0, -1).Format(time.DateOnly)
			}
		}
	}
	every := eventRepeats(text("RRULE"), start, until, shift)
	field("Repeats", every)
	if entryRepeats.MatchString("- Repeats: " + every) {
		// A time that was cancelled, or moved: that is an event of its own.
		var not []string
		for _, p := range slices.Concat(found["EXDATE"], facts.moved[text("UID")]) {
			for v := range strings.SplitSeq(p.value, ",") {
				p.value = v
				if d := dayOf(p); isDate.MatchString(d) {
					not = append(not, d)
				}
			}
		}
		slices.Sort(not)
		not = slices.Compact(not)
		not = not[max(0, len(not)-maxExcept):]
		if len(not) > 0 {
			every += except + strings.Join(not, ", ")
			field("Not on", strings.Join(not[max(0, len(not)-10):], ", "))
		}
	} else {
		every = "" // not to be counted on
	}
	mark := chunking.EventMark(starts, clock, lastDay, every) // when the event is, as fields of the index
	field("Place", text("LOCATION"))
	field("Organizer", eventPeople(found["ORGANIZER"]))
	field("With", eventPeople(found["ATTENDEE"]))
	field("Categories", text("CATEGORIES"))
	if status := text("STATUS"); strings.EqualFold(status, "CANCELLED") || strings.EqualFold(status, "COMPLETED") {
		field("Status", strings.ToLower(status))
	}
	about := text("DESCRIPTION")
	if eventHTML.MatchString(about) {
		about = htmlBody(about)
	}
	vSection(b, strings.Join(strings.Fields(text("SUMMARY")), " "), mark, fields, about)
}

// eventRepeats is "weekly on Monday, Friday", "monthly on the 2nd Tuesday", "every 2
// weeks" or "yearly until 2027-06-30" for the rule of an event that starts at start.
// until is the last day of the rule, or "", and shift how many days the start is after the
// start in the time zone in which the rule names days.
func eventRepeats(rule, start, until string, shift int) string {
	rule = strings.ToUpper(rule)
	part := func(name string) string {
		for p := range strings.SplitSeq(rule, ";") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(p), name+"="); ok {
				return v
			}
		}
		return ""
	}
	every := strings.ToLower(eventRule.FindString(rule))
	if every == "" {
		return ""
	}
	first, err := time.Parse(time.DateOnly, start[:min(len(start), len(time.DateOnly))])
	interval := cmp.Or(part("INTERVAL"), "1")
	days, ordinal := eventDays(part("BYDAY"), part("BYSETPOS"), shift)
	if isDate.MatchString(until) {
		until = max(until, first.Format(time.DateOnly))
	}
	if every == "daily" && interval == "1" && len(days) > 0 && ordinal == "" {
		every = "weekly" // every working day
	}
	months, monthDay := part("BYMONTH"), part("BYMONTHDAY")
	// What is left out here is not to be counted on: the last day of the month, two
	// days of a month.
	other := err != nil && (len(days) > 1 || ordinal != "") ||
		months != "" && (every != "yearly" || err != nil || atoi(months) != int(first.Month()) || strings.Contains(months, ",")) ||
		monthDay != "" && (err != nil || monthDay != strconv.Itoa(first.Day())) ||
		part("BYSETPOS") != "" && ordinal == "" || part("BYDAY") != "" && days == nil ||
		until != "" && !isDate.MatchString(until) || shift != 0 && ordinal != "" ||
		part("BYWEEKNO") != "" || part("BYYEARDAY") != "" ||
		len(days) > 0 && every != "weekly" && (ordinal == "" || every == "daily" || every == "yearly" && months == "")
	if n, unit := atoi(interval), strings.Replace(strings.TrimSuffix(every, "ly"), "dai", "day", 1); n > 1 {
		every = "every " + strconv.Itoa(n) + " " + unit + "s"
	}
	switch {
	case other:
		return every + ", on other days too"
	case ordinal != "":
		every += " on the " + ordinal + " " + days[0]
	case len(days) > 1 || len(days) == 1 && (err != nil || days[0] != first.Weekday().String()):
		if from := weekStart(cmp.Or(part("WKST"), "MO"), shift); atoi(interval) > 1 && !sameWeeks(from, first.Weekday(), days) {
			every += " from " + from.String()
		}
		every += " on " + strings.Join(days, ", ")
	}
	if until != "" {
		return every + " until " + until
	}
	if m := eventCount.FindStringSubmatch(rule); m != nil && err == nil {
		if r := entryRepeats.FindStringSubmatch("- Repeats: " + every); r != nil {
			left, last := atoi(m[1]), first
			for t := range withStart(first, repeats(first, r)) {
				if left--; left < 0 {
					break
				}
				last = t
			}
			every += " until " + last.Format(time.DateOnly)
		}
	}
	return every
}

// weekStart is the first day of the week of a rule, "SU", shift days later.
func weekStart(short string, shift int) time.Weekday {
	at := max(0, slices.IndexFunc(weekdaysFromMonday, func(d string) bool { return strings.ToUpper(d[:2]) == short }))
	return time.Weekday((at + 1 + shift + 7) % 7)
}

// sameWeeks reports whether days are in the same week as start, or not, in weeks from
// the day from as in weeks from Monday.
func sameWeeks(from, start time.Weekday, days []string) bool {
	after := func(from time.Weekday, d int) int { return (d - int(from) + 7) % 7 }
	for _, day := range days {
		d := slices.Index(weekdaysFromMonday, day) + 1
		if after(from, d)-after(from, int(start)) != after(time.Monday, d)-after(time.Monday, int(start)) {
			return false
		}
	}
	return true
}

// eventDays reads "MO,WE" as weekdays, and "2TU" or "TU" with the position 2 as the
// second Tuesday of a month, each shift days later. days is nil for other lists.
func eventDays(list, position string, shift int) (days []string, ordinal string) {
	if list == "" {
		return nil, ""
	}
	for one := range strings.SplitSeq(list, ",") {
		if len(one) < 2 {
			return nil, ""
		}
		place, short := cmp.Or(one[:len(one)-2], position), one[len(one)-2:]
		at := slices.IndexFunc(weekdaysFromMonday, func(d string) bool { return strings.ToUpper(d[:2]) == short })
		if at < 0 {
			return nil, ""
		}
		days = append(days, weekdaysFromMonday[(at+shift+7)%7])
		if place != "" {
			n := atoi(strings.TrimPrefix(place, "+"))
			if n == -1 {
				n = len(weekdayOrdinals)
			}
			if n < 1 || n > len(weekdayOrdinals) || strings.Contains(list, ",") {
				return nil, ""
			}
			ordinal = weekdayOrdinals[n-1]
		}
	}
	slices.SortFunc(days, func(a, b string) int {
		return slices.Index(weekdaysFromMonday, a) - slices.Index(weekdaysFromMonday, b)
	})
	return days, ordinal
}

var weekdaysFromMonday = []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}

var (
	eventRule  = regexp.MustCompile(`(?i)(?:SECOND|MINUTE|HOUR|DAI|WEEK|MONTH|YEAR)LY`)
	eventCount = regexp.MustCompile(`(?i)COUNT=(\d{1,5})\b`)
	eventUntil = regexp.MustCompile(`(?i)\bUNTIL=([^;\s]+)`)
	// eventDuration is how long an event is, "P1DT2H30M", in weeks, days, hours, minutes and seconds.
	eventDuration = regexp.MustCompile(`^\+?P(?:(\d{1,3})W)?(?:(\d{1,4})D)?(?:T(?:(\d{1,4})H)?(?:(\d{1,5})M)?(?:(\d{1,7})S)?)?$`)
	eventHTML     = regexp.MustCompile(`(?i)<(?:br|p|div|a|ul|b|span)\b[^>]*>`)
)

const (
	eventMinutes = "2006-01-02 15:04"
	eventUTC     = "20060102T150405Z"
)

// inZone puts times on the clock of a time zone; nil without one of that name.
func inZone(name string) func(time.Time) time.Time {
	loc, err := time.LoadLocation(name)
	if err != nil || name == "" {
		return nil
	}
	return func(t time.Time) time.Time { return t.In(loc) }
}

// eventTime is a time as 2026-09-14 14:30, or a date for whole days. A time in UTC is
// put on the clock of local, or when that is nil on that of this machine, as the dates of
// messages.
func eventTime(p vProperty, local func(time.Time) time.Time) (text string, day bool) {
	v := p.text()
	if t, err := time.Parse("20060102", v); err == nil {
		return t.Format(time.DateOnly), true
	}
	if t, err := time.Parse(eventUTC, v); err == nil {
		if local != nil {
			return local(t).Format(eventMinutes), false
		}
		t = t.Local()
		if name, _ := t.Zone(); name == "UTC" {
			return t.Format(eventMinutes) + " UTC", false // the clock of a server, not of its user
		}
		return t.Format(eventMinutes), false
	}
	if t, err := time.Parse("20060102T150405", v); err == nil {
		return t.Format(eventMinutes), false
	}
	return v, false
}

// eventPeople are the names of the people, or their addresses.
func eventPeople(list []vProperty) string {
	var out []string
	for _, p := range list {
		address := p.text()
		if len(address) > 7 && strings.EqualFold(address[:7], "mailto:") {
			address = address[7:]
		}
		out = append(out, cmp.Or(p.params["CN"], address))
	}
	return ublJoin(", ", out...)
}

// contactFields are the fields of a person that are written, in their order.
var contactFields = []struct{ name, label string }{
	{"NICKNAME", "Nickname"}, {"ORG", "Company"}, {"TITLE", "Title"}, {"ROLE", "Role"},
	{"TEL", "Phone"}, {"EMAIL", "Email"}, {"ADR", "Address"}, {"BDAY", "Birthday"},
	{"ANNIVERSARY", "Anniversary"}, {"URL", "Web"}, {"CATEGORIES", "Groups"},
}

func (n *NativeExtractor) extractContacts(filePath string) (string, error) {
	var b strings.Builder
	b.WriteString("# " + filepath.Base(filePath) + "\n\n")
	found := map[string][]vProperty{}
	err := vProperties(filePath, func(p vProperty) {
		switch p.name {
		case "BEGIN":
			clear(found)
		case "END":
			writeContact(&b, found)
			clear(found)
		default:
			found[p.name] = append(found[p.name], p)
		}
	})
	return b.String(), err
}

func writeContact(b *strings.Builder, found map[string][]vProperty) {
	var fields []string
	for _, f := range contactFields {
		for _, p := range found[f.name] {
			value := strings.Join(p.parts(), ", ")
			switch f.name {
			case "TEL":
				value = strings.TrimPrefix(value, "tel:")
				if kind := phoneKind.FindString(p.params["TYPE"]); kind != "" {
					value += " (" + strings.ToLower(kind) + ")"
				}
			case "BDAY", "ANNIVERSARY":
				value = birthday(value)
			}
			if value = strings.TrimSpace(value); value != "" {
				fields = append(fields, f.label+": "+value)
			}
		}
	}
	name := ""
	if fn := found["FN"]; len(fn) > 0 {
		name = strings.Join(strings.Fields(fn[0].text()), " ")
	}
	if n := found["N"]; name == "" && len(n) > 0 { // family;first;middle;before;after
		parts := append(strings.Split(n[0].value, ";"), "", "", "", "", "")
		name = vText.Replace(ublJoin(" ", parts[3], parts[1], parts[2], parts[0], parts[4]))
	}
	if name == "" && len(fields) > 0 {
		_, name, _ = strings.Cut(fields[0], ": ")
	}
	note := ""
	if len(found["NOTE"]) > 0 {
		note = found["NOTE"][0].text()
	}
	if name != "" || note != "" {
		vSection(b, name, "", fields, note)
	}
}

var phoneKind = regexp.MustCompile(`(?i)CELL|HOME|WORK|FAX`)

// birthday writes 19800514 as 1980-05-14, and --0514, which has no year, with the
// name of the month in English and Turkish.
func birthday(v string) string {
	for _, layout := range []string{"20060102", time.DateOnly} {
		if t, err := time.Parse(layout, v[:min(len(v), len(layout))]); err == nil {
			return t.Format(time.DateOnly)
		}
	}
	for _, layout := range []string{"--0102", "--01-02"} {
		if t, err := time.Parse(layout, v); err == nil {
			tr := strings.Fields("Ocak Şubat Mart Nisan Mayıs Haziran Temmuz Ağustos Eylül Ekim Kasım Aralık")
			return fmt.Sprintf("%d %s (%d %s)", t.Day(), t.Month(), t.Day(), tr[t.Month()-1])
		}
	}
	return v
}
