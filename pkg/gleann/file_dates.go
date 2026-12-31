package gleann

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/xml"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// A document can say in its own properties when it was made: a PDF when it was
// created, an Office file when it was last saved. Copying, downloading or syncing a
// folder gives every file a new time, and these stay. A file is never older than its
// last save, so of the two the time in the properties is the nearer one.

const (
	maxDatedPDF   = 256 << 20 // a larger PDF keeps the time of its file
	maxObjStreams = 64 << 20  // unpacked bytes of object streams looked through for one PDF
	maxProperties = 1 << 20   // bytes of the properties of an Office file
)

// propertiesDate is the time at which the document in file was made, by its own
// properties. It is the zero time when they do not say, or say one after written:
// a clock was wrong.
func propertiesDate(file string, written time.Time) time.Time {
	var t time.Time
	switch strings.ToLower(filepath.Ext(file)) {
	case ".pdf":
		t = pdfDate(file)
	case ".docx", ".docm", ".dotx", ".xlsx", ".xlsm", ".xltx", ".pptx", ".pptm", ".ppsx", ".odt", ".ods", ".odp":
		t = officeDate(file)
	}
	// Before 1990 are the starts of the calendars of programs (1601, 1904, 1970, 1980).
	if t.Year() < 1990 || t.After(written.Add(24*time.Hour)) {
		return time.Time{}
	}
	return t
}

// sourceMade is propertiesDate for a source of an index of the folder dir; writtenNS is
// 0 when there is no such file.
func sourceMade(source, dir string, writtenNS int64) time.Time {
	if writtenNS == 0 {
		return time.Time{}
	}
	if dir != "" && !filepath.IsAbs(source) {
		source = filepath.Join(dir, source)
	}
	return propertiesDate(source, time.Unix(0, writtenNS))
}

// ── Office ─────────────────────────────────────────────────────

// officeDate is when an OOXML or OpenDocument file was last saved: the time in its
// properties, or the time of its newest part when that is later. A library that
// writes such files from a template often leaves the time of the template there.
func officeDate(file string) time.Time {
	z, err := zip.OpenReader(file)
	if err != nil {
		return time.Time{}
	}
	defer z.Close()
	var saved time.Time
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		// Without a time zone in the file the clock is that of the writer.
		m := f.Modified
		if t := time.Date(m.Year(), m.Month(), m.Day(), m.Hour(), m.Minute(), 0, 0, time.Local); t.After(saved) {
			saved = t
		}
	}
	for _, f := range z.File {
		if f.Name == "docProps/core.xml" || f.Name == "meta.xml" {
			if t := savedTime(f); t.After(saved) {
				saved = t
			}
		}
	}
	return saved
}

// savedTime reads dcterms:modified (OOXML) or dc:date (OpenDocument).
func savedTime(f *zip.File) time.Time {
	r, err := f.Open()
	if err != nil {
		return time.Time{}
	}
	defer r.Close()
	d := xml.NewDecoder(io.LimitReader(r, maxProperties))
	for {
		tok, err := d.Token()
		if err != nil {
			return time.Time{}
		}
		e, ok := tok.(xml.StartElement)
		if !ok || !(e.Name.Local == "modified" || e.Name.Local == "date" && path.Base(f.Name) == "meta.xml") {
			continue
		}
		var text string
		if d.DecodeElement(&text, &e) != nil {
			return time.Time{}
		}
		text = strings.TrimSpace(text)
		if t, err := time.Parse(time.RFC3339, text); err == nil {
			return t.Local()
		}
		for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", time.DateOnly} {
			if t, err := time.ParseInLocation(layout, text, time.Local); err == nil {
				return t
			}
		}
		return time.Time{}
	}
}

// ── PDF ────────────────────────────────────────────────────────

var (
	pdfInfoRef  = regexp.MustCompile(`/Info[\x00\t\n\f\r ]+(\d{1,10})[\x00\t\n\f\r ]+(\d{1,5})[\x00\t\n\f\r ]+R`)
	pdfDateKey  = regexp.MustCompile(`/(CreationDate|ModDate)[\x00\t\n\f\r ]*(\((?:[^()\\]|\\.)*\)|<[0-9A-Fa-f\s]*>)`)
	pdfDateText = regexp.MustCompile(`^(?:D:)?(\d{4})(\d\d)?(\d\d)?(\d\d)?(\d\d)?(\d\d)?(?:([Zz+-])(?:(\d\d)'?(\d\d)?)?)?`)
	pdfObjStm   = regexp.MustCompile(`/Type[\x00\t\n\f\r ]*/ObjStm\b`)
	pdfNumber   = regexp.MustCompile(`/(N|First)[\x00\t\n\f\r ]+(\d{1,9})`)
)

// pdfDate is when a PDF was created, else when it was changed, by its document
// information. It looks for that one object and reads nothing else of the file, so a
// damaged or a hostile file costs no more than one pass over its bytes. The dates of
// an encrypted file are not readable.
func pdfDate(file string) time.Time {
	fi, err := os.Stat(file)
	if err != nil || fi.Size() > maxDatedPDF {
		return time.Time{}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return time.Time{}
	}
	refs := pdfInfoRef.FindAllSubmatch(data, -1)
	if refs == nil {
		return time.Time{}
	}
	// The trailer that counts is the last one, but in a file made for the web it is
	// the first; they name the same object unless a program has rewritten it.
	last := refs[len(refs)-1]
	id, gen := string(last[1]), string(last[2])
	info := pdfObject(data, id, gen)
	if info == nil {
		info = pdfPackedObject(data, id)
	}
	var created, changed time.Time
	for _, m := range pdfDateKey.FindAllSubmatch(info, -1) {
		if t := pdfTime(m[2]); string(m[1]) == "CreationDate" {
			created = t
		} else {
			changed = t
		}
	}
	if created.IsZero() {
		return changed
	}
	return created
}

// pdfObject is the last version of the plain object id in data, or nil.
func pdfObject(data []byte, id, gen string) []byte {
	head := []byte(id + " " + gen + " obj")
	for end := len(data); ; {
		i := bytes.LastIndex(data[:end], head)
		if i < 0 {
			return nil
		}
		if i == 0 || data[i-1] < '0' || data[i-1] > '9' { // not the end of "112 0 obj"
			body := data[i+len(head):]
			if n := bytes.Index(body, []byte("endobj")); n >= 0 {
				body = body[:n]
			}
			return body[:min(len(body), maxProperties)]
		}
		end = i
	}
}

// pdfPackedObject is the object id out of the object streams of data, or nil.
func pdfPackedObject(data []byte, id string) []byte {
	left := int64(maxObjStreams)
	all := pdfObjStm.FindAllIndex(data, -1)
	for k := len(all) - 1; k >= 0 && left > 0; k-- { // the last version is at the end
		at := all[k][0]
		start := bytes.LastIndex(data[:at], []byte(" obj"))
		body := bytes.Index(data[at:], []byte("stream"))
		if start < 0 || body < 0 {
			continue
		}
		body += at
		var n, first int
		for _, m := range pdfNumber.FindAllSubmatch(data[start:body], -1) {
			v, _ := strconv.Atoi(string(m[2]))
			if string(m[1]) == "N" {
				n = v
			} else {
				first = v
			}
		}
		packed := bytes.TrimLeft(data[body+len("stream"):], "\r\n")
		z, err := zlib.NewReader(bytes.NewReader(packed))
		if err != nil {
			continue
		}
		plain, _ := io.ReadAll(io.LimitReader(z, left)) // what was read of a damaged stream still counts
		left -= int64(len(plain))
		if first <= 0 || first > len(plain) {
			continue
		}
		heads := strings.Fields(string(plain[:first])) // number and offset of each object
		for i := 0; i+1 < len(heads) && i < 2*n; i += 2 {
			if heads[i] != id {
				continue
			}
			from, err := strconv.Atoi(heads[i+1])
			to := len(plain) - first
			if i+3 < len(heads) {
				if next, err := strconv.Atoi(heads[i+3]); err == nil && next <= to {
					to = next
				}
			}
			if err != nil || from < 0 || from > to {
				break
			}
			return plain[first+from : first+to]
		}
	}
	return nil
}

// pdfTime reads the string of a PDF date, "(D:20001026163400+02'00')" or its digits in
// hexadecimal. Without a time zone the clock is that of the writer.
func pdfTime(s []byte) time.Time {
	text := s[1 : len(s)-1]
	if s[0] == '<' {
		digits := strings.Join(strings.Fields(string(text)), "")
		text = nil
		for i := 0; i+1 < len(digits); i += 2 {
			b, err := strconv.ParseUint(digits[i:i+2], 16, 8)
			if err != nil {
				return time.Time{}
			}
			text = append(text, byte(b))
		}
	}
	if len(text) > 2 && text[0] == 0xFE && text[1] == 0xFF {
		var u []uint16
		for i := 2; i+1 < len(text); i += 2 {
			u = append(u, uint16(text[i])<<8|uint16(text[i+1]))
		}
		text = []byte(string(utf16.Decode(u)))
	}
	m := pdfDateText.FindStringSubmatch(strings.TrimSpace(string(text)))
	if m == nil {
		return time.Time{}
	}
	v := func(i, missing int) int {
		if m[i] == "" {
			return missing
		}
		n, _ := strconv.Atoi(m[i])
		return n
	}
	zone := time.Local
	if m[7] != "" {
		off := v(8, 0)*3600 + v(9, 0)*60
		if m[7] == "-" {
			off = -off
		}
		zone = time.FixedZone("", off)
	}
	month, day := v(2, 1), v(3, 1)
	t := time.Date(v(1, 0), time.Month(month), day, v(4, 0), v(5, 0), v(6, 0), 0, zone)
	if int(t.Month()) != month || t.Day() != day {
		return time.Time{} // no such day
	}
	return t.Local()
}
