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
	"strings"
	"time"

	"github.com/tevfik/gleann/internal/textenc"
)

// ── Calendars (.ics) and contacts (.vcf) ───────────────────────
// Both are lists of NAME;PARAMETER=VALUE:TEXT lines between BEGIN and END (RFC
// 5545, RFC 6350, vCard 2.1). An event or a person becomes a section of its own.

// fileStarts reports whether a file starts with one of the given texts. It tells
// files from others with the same extension: genetic variants are .vcf too.
func fileStarts(path string, starts ...string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 256)
	n, _ := io.ReadFull(f, head)
	text := strings.TrimSpace(textenc.Decode(head[:n]))
	for _, s := range starts {
		if len(text) >= len(s) && strings.EqualFold(text[:len(s)], s) {
			return true
		}
	}
	return false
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

func parseVProperty(line []byte) (vProperty, bool) {
	// A parameter in quotes can hold the colon that ends the parameters.
	end, quoted := -1, false
	for i, c := range line {
		if c == '"' {
			quoted = !quoted
		} else if c == ':' && !quoted {
			end = i
			break
		}
	}
	if end < 1 {
		return vProperty{}, false
	}
	head := strings.Split(string(line[:end]), ";")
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
func vSection(b *strings.Builder, title string, fields []string, text string) {
	b.WriteString("## " + cmp.Or(title, "-") + "\n\n")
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
	err := vProperties(filePath, func(p vProperty) {
		switch p.name {
		case "BEGIN":
			kind := strings.ToUpper(p.text())
			open = append(open, kind)
			if inside == "" && (kind == "VEVENT" || kind == "VTODO" || kind == "VJOURNAL") {
				inside = kind
				clear(found)
			}
		case "END":
			if len(open) > 0 {
				open = open[:len(open)-1]
			}
			if inside != "" && strings.EqualFold(p.text(), inside) {
				inside = ""
				writeEvent(&b, found, zone)
			}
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
	field("Repeats", strings.ToLower(eventRule.FindString(text("RRULE"))))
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
	vSection(b, strings.Join(strings.Fields(text("SUMMARY")), " "), fields, about)
}

var (
	eventRule = regexp.MustCompile(`(?i)(?:SECOND|MINUTE|HOUR|DAI|WEEK|MONTH|YEAR)LY`)
	eventHTML = regexp.MustCompile(`(?i)<(?:br|p|div|a|ul|b|span)\b[^>]*>`)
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
		vSection(b, name, fields, note)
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
