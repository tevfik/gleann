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

// vSection writes a section with its fields.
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
				writeEvent(&b, found, zone)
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

func writeEvent(b *strings.Builder, found map[string][]vProperty, zone string) {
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
	date := func(name string) (string, bool) {
		if len(found[name]) == 0 {
			return "", false
		}
		return eventTime(found[name][0], zone)
	}
	start, day := date("DTSTART")
	mark := "" // when the event starts, as a field of the index
	if t, err := time.Parse("2006-01-02 15:04", start[:min(len(start), 16)]); err == nil {
		if strings.HasSuffix(start, " UTC") {
			t = t.Local() // like the dates of messages, on the clock of this machine
		}
		mark = chunking.DateMark(t, true)
	} else if t, err := time.Parse(time.DateOnly, start); err == nil {
		mark = chunking.DateMark(t, false)
	}
	end, _ := date("DTEND")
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
	if end != "" && end != start {
		start += " - " + end
	}
	field("Date", start)
	due, _ := date("DUE")
	field("Due", due)
	field("Repeats", eventRepeats(text("RRULE"), start))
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
func eventRepeats(rule, start string) string {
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
	days, ordinal := eventDays(part("BYDAY"), part("BYSETPOS"))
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
		every += " on " + strings.Join(days, ", ")
	}
	if m := eventUntil.FindStringSubmatch(rule); m != nil {
		return every + " until " + m[1] + "-" + m[2] + "-" + m[3]
	}
	if m := eventCount.FindStringSubmatch(rule); m != nil && err == nil {
		if r := entryRepeats.FindStringSubmatch("- Repeats: " + every); r != nil {
			left, last := atoi(m[1]), first
			for t := range repeats(first, r) {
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

// eventDays reads "MO,WE" as weekdays, and "2TU" or "TU" with the position 2 as the
// second Tuesday of a month. days is nil for other lists.
func eventDays(list, position string) (days []string, ordinal string) {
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
		days = append(days, weekdaysFromMonday[at])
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
	eventUntil = regexp.MustCompile(`(?i)UNTIL=(\d{4})(\d\d)(\d\d)`)
	eventHTML  = regexp.MustCompile(`(?i)<(?:br|p|div|a|ul|b|span)\b[^>]*>`)
)

// eventTime is a time as 2026-09-14 14:30, or a date for whole days. A time in UTC is
// put in the time zone of the calendar.
func eventTime(p vProperty, zone string) (text string, day bool) {
	v := p.text()
	if t, err := time.Parse("20060102", v); err == nil {
		return t.Format(time.DateOnly), true
	}
	const minutes = "2006-01-02 15:04"
	if t, err := time.Parse("20060102T150405Z", v); err == nil {
		if loc, err := time.LoadLocation(zone); err == nil && zone != "" {
			return t.In(loc).Format(minutes), false
		}
		return t.Format(minutes) + " UTC", false
	}
	if t, err := time.Parse("20060102T150405", v); err == nil {
		return t.Format(minutes), false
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
