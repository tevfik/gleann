package gleann

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/xml"
	"io"
	"iter"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// A document can say in its own properties when it was made: a PDF when it was
// created, an Office file when it was last saved, a photo when it was taken, a
// recording when it was started. Copying, downloading or syncing a
// folder gives every file a new time, and these stay. A file is never older than its
// last save, so of the two the time in the properties is the nearer one.

const (
	maxDatedPDF   = 256 << 20 // a larger PDF keeps the time of its file
	maxObjStreams = 64 << 20  // unpacked bytes of object streams looked through for one PDF
	maxObjTries   = 10_000    // object streams tried for one PDF
	maxObjHead    = 4 << 10   // bytes of the dictionary of an object stream
	maxProperties = 1 << 20   // bytes of the properties of a document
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
	case ".jpg", ".jpeg":
		t = photoDate(file)
	case ".m4a", ".mp4", ".m4v", ".mov", ".3gp":
		t = recordingDate(file)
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
	var saved, packed time.Time
	for _, f := range z.File {
		if f.Name == "docProps/core.xml" || f.Name == "meta.xml" {
			if t := savedTime(f); t.After(saved) {
				saved = t
			}
		}
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		// Without a time zone in the file the clock is that of the writer.
		m := f.Modified
		if m.Location() == time.UTC {
			m = time.Date(m.Year(), m.Month(), m.Day(), m.Hour(), m.Minute(), 0, 0, time.Local)
		}
		if m.After(packed) {
			packed = m
		}
	}
	// The clock of the parts can be that of another time zone.
	if packed.Sub(saved) > 24*time.Hour {
		return packed.Local()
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
	pdfInfoRef   = regexp.MustCompile(`^/Info[\x00\t\n\f\r ]+(\d{1,10})[\x00\t\n\f\r ]+(\d{1,5})[\x00\t\n\f\r ]+R`)
	pdfDateKey   = regexp.MustCompile(`/(CreationDate|ModDate)[\x00\t\n\f\r ]*(\((?:[^()\\]|\\.)*\)|<[0-9A-Fa-f\s]*>)`)
	pdfDateText  = regexp.MustCompile(`^(?:D:)?(\d{4})(?:(\d\d)(?:(\d\d)(?:(\d\d)(?:(\d\d)(\d\d)?)?(?:([Zz+-])(?:(\d\d)[':]?(\d\d)?)?)?)?)?)?`)
	pdfDateISO   = regexp.MustCompile(`^(?:D:)?(\d{4})[-/.](\d\d)[-/.](\d\d)(?:[T ](\d\d):(\d\d)(?::(\d\d))?(?:\.\d+)?)?`)
	pdfEncrypted = regexp.MustCompile(`/Encrypt[\x00\t\n\f\r ]*(?:\d|<<)`)
	popplerLine  = regexp.MustCompile(`(?m)^(CreationDate|ModDate):[ \t]*(.+)$`)
	pdfNumber    = regexp.MustCompile(`/(N|First)[\x00\t\n\f\r ]+(\d{1,9})`)
)

// pdfDate is when a PDF was created, else when it was changed, by its document
// information. It looks for that one object and reads nothing else of the file, so a
// damaged or a hostile file costs no more than one pass over its bytes. An encrypted
// file, whose dates are encrypted too, is left to Poppler where it is installed.
func pdfDate(file string) time.Time {
	fi, err := os.Stat(file)
	if err != nil || fi.Size() > maxDatedPDF {
		return time.Time{}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return time.Time{}
	}
	// The trailer that counts is the last one, but in a file made for the web it is
	// the first; they name the same object unless a program has rewritten it.
	var last [][]byte
	for i := range backwards(data, "/Info") {
		if last = pdfInfoRef.FindSubmatch(data[i:min(i+64, len(data))]); last != nil {
			break
		}
	}
	if last == nil {
		return time.Time{}
	}
	if pdfEncrypted.Match(data) {
		return popplerDate(file)
	}
	id, gen := string(last[1]), string(last[2])
	info := pdfObject(data, id, gen)
	if info == nil {
		info = pdfPackedObject(data, id)
	}
	return createdOrChanged(pdfDateKey.FindAllSubmatch(info, -1))
}

// createdOrChanged picks out of matches of a key and its date.
func createdOrChanged(dates [][][]byte) time.Time {
	var created, changed time.Time
	for _, m := range dates {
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

// popplerDate is the date pdfinfo finds, which also opens the files that need no
// password to be read.
func popplerDate(file string) time.Time {
	bin, err := exec.LookPath("pdfinfo")
	if err != nil {
		return time.Time{}
	}
	if file, err = filepath.Abs(file); err != nil { // a name that starts with "-" is no option
		return time.Time{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "-rawdates", file).Output()
	if err != nil {
		return time.Time{}
	}
	return createdOrChanged(popplerLine.FindAllSubmatch(out, -1))
}

// backwards yields the places of key in data, the last one first.
func backwards(data []byte, key string) iter.Seq[int] {
	return func(yield func(int) bool) {
		for i := bytes.LastIndex(data, []byte(key)); i >= 0; i = bytes.LastIndex(data[:i], []byte(key)) {
			if !yield(i) {
				return
			}
		}
	}
}

// pdfObject is the last version of the plain object id in data, or nil.
func pdfObject(data []byte, id, gen string) []byte {
	head := id + " " + gen + " obj"
	for i := range backwards(data, head) {
		if i == 0 || data[i-1] < '0' || data[i-1] > '9' { // not the end of "112 0 obj"
			body := data[i+len(head):]
			body = body[:min(len(body), maxProperties)]
			if n := bytes.Index(body, []byte("endobj")); n >= 0 {
				body = body[:n]
			}
			return body
		}
	}
	return nil
}

// pdfPackedObject is the object id out of the object streams of data, or nil.
func pdfPackedObject(data []byte, id string) []byte {
	left, tries := int64(maxObjStreams), maxObjTries
	for at := range backwards(data, "/ObjStm") { // the last version is at the end
		if left <= 0 || tries == 0 {
			break
		}
		tries--
		low := max(0, at-maxObjHead)
		start := low + bytes.LastIndex(data[low:at], []byte(" obj"))
		body := at + bytes.Index(data[at:min(at+maxObjHead, len(data))], []byte("stream"))
		if start < low || body < at {
			continue
		}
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
		if first <= 0 || first > min(len(plain), maxProperties) {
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
			return plain[first+from : first+min(to, from+maxProperties)]
		}
	}
	return nil
}

// pdfTime reads the string of a PDF date, "(D:20001026163400+02'00')", without the
// brackets, or its bytes in hexadecimal in "<>". Without a time zone the clock is that of the writer.
func pdfTime(s []byte) time.Time {
	text := bytes.Trim(s, "()")
	if len(s) > 1 && s[0] == '<' {
		text = s[1 : len(s)-1]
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
	// Some programs write 2010-05-03 10:00 instead.
	date := pdfDateISO.ReplaceAllString(strings.TrimSpace(string(text)), "$1$2$3$4$5$6")
	m := pdfDateText.FindStringSubmatch(date)
	if m == nil || m[3] == "" && len(m[0]) < len(date) {
		return time.Time{} // or in a form of their own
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

// ── Photos and recordings ──────────────────────────────────────

// photoDate is when a JPEG was taken, or changed when that is not there, by its Exif
// block. The clock is that of the camera.
func photoDate(file string) time.Time {
	f, err := os.Open(file)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, 256<<10)) // the block is one of the first and has at most 64 KB
	if err != nil || !bytes.HasPrefix(head, []byte{0xFF, 0xD8}) {
		return time.Time{}
	}
	_, tiff, ok := bytes.Cut(head, []byte("Exif\x00\x00"))
	if !ok || len(tiff) < 8 {
		return time.Time{}
	}
	var order binary.ByteOrder = binary.BigEndian
	if tiff[0] == 'I' {
		order = binary.LittleEndian
	}
	// tag returns the value (or its place) of a tag in the directory at off.
	tag := func(off uint32, id uint16) (uint32, bool) {
		if uint64(off)+2 > uint64(len(tiff)) {
			return 0, false
		}
		rows := tiff[off+2:]
		for i := 0; i < int(order.Uint16(tiff[off:])) && len(rows) >= 12*(i+1); i++ {
			if row := rows[12*i:]; order.Uint16(row) == id {
				return order.Uint32(row[8:]), true
			}
		}
		return 0, false
	}
	first := order.Uint32(tiff[4:])
	at, ok := uint32(0), false
	if exif, has := tag(first, 0x8769); has {
		at, ok = tag(exif, 0x9003) // DateTimeOriginal
	}
	if !ok {
		at, ok = tag(first, 0x0132) // DateTime
	}
	if !ok || uint64(at)+19 > uint64(len(tiff)) {
		return time.Time{}
	}
	t, err := time.ParseInLocation("2006:01:02 15:04:05", string(tiff[at:at+19]), time.Local)
	if err != nil {
		return time.Time{}
	}
	return t
}

// recordingDate is the time in the movie header of an MP4 file, which phones and
// recorders set and many converters leave at 0.
func recordingDate(file string) time.Time {
	f, err := os.Open(file)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return time.Time{}
	}
	// box finds a box between from and to and returns where its content is.
	box := func(from, to int64, kind string) (int64, int64, bool) {
		for n := 0; n < 1000 && from+8 <= to; n++ {
			var h [16]byte
			if _, err := f.ReadAt(h[:8], from); err != nil {
				return 0, 0, false
			}
			size, head := int64(binary.BigEndian.Uint32(h[:4])), int64(8)
			switch size {
			case 0: // up to the end
				size = to - from
			case 1:
				if _, err := f.ReadAt(h[8:], from+8); err != nil {
					return 0, 0, false
				}
				size, head = int64(binary.BigEndian.Uint64(h[8:])), 16
			}
			if size < head || size > to-from {
				return 0, 0, false
			}
			if string(h[4:8]) == kind {
				return from + head, from + size, true
			}
			from += size
		}
		return 0, 0, false
	}
	from, to, ok := box(0, fi.Size(), "moov")
	if ok {
		from, to, ok = box(from, to, "mvhd")
	}
	var h [12]byte
	if !ok || to-from < 12 {
		return time.Time{}
	}
	if _, err := f.ReadAt(h[:], from); err != nil {
		return time.Time{}
	}
	seconds := int64(binary.BigEndian.Uint32(h[4:]))
	if h[0] == 1 {
		seconds = int64(binary.BigEndian.Uint64(h[4:]))
	}
	if seconds <= 0 || seconds > 1<<33 {
		return time.Time{}
	}
	return time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(seconds) * time.Second).Local()
}
