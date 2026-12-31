package gleann

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// office is an Office file whose parts were written at stamp (zero: no time, as Word does).
func office(t *testing.T, name, part, xml string, stamp time.Time) string {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, f := range [][2]string{{"word/document.xml", "<w/>"}, {part, xml}} {
		w, err := z.CreateHeader(&zip.FileHeader{Name: f[0], Modified: stamp})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(f[1]))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return writeFile(t, name, b.Bytes())
}

// packedPDF keeps its document information in an object stream, as PDF 1.5 may.
func packedPDF(info string) []byte {
	other := "<</Producer(x)>>"
	head := fmt.Sprintf("4 0 7 %d ", len(other)+1)
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, _ = w.Write([]byte(head + other + "\n" + info))
	_ = w.Close()
	return []byte(fmt.Sprintf("%%PDF-1.5\n9 0 obj\n<</Type/ObjStm/N 2/First %d/Filter/FlateDecode/Length %d>>\nstream\r\n%s\nendstream\nendobj\n"+
		"10 0 obj\n<</Type/XRef/Info 7 0 R/Root 1 0 R>>\nstream\nendstream\nendobj\n%%%%EOF", len(head), z.Len(), z.String()))
}

// exifJPEG is the start of a photo with a time under tag: 0x0132 is in the first
// directory, 0x9003 in the Exif one behind it.
func exifJPEG(order interface {
	binary.ByteOrder
	binary.AppendByteOrder
}, tag uint16, at string) []byte {
	b := []byte("MM\x00\x2a")
	if order.String() == "LittleEndian" {
		b = []byte("II\x2a\x00")
	}
	dir := func(tag uint16, value uint32) {
		b = order.AppendUint16(b, 1)
		b = order.AppendUint16(b, tag)
		b = append(b, make([]byte, 6)...)
		b = order.AppendUint32(b, value)
	}
	b = order.AppendUint32(b, 8)
	if tag == 0x9003 {
		dir(0x8769, 22)
		dir(tag, 36)
	} else {
		dir(tag, 22)
	}
	return append([]byte("\xFF\xD8\xFF\xE1\x00\x40Exif\x00\x00"), append(b, at...)...)
}

const epoch1904 = -2082844800

func movie(version byte, seconds uint64) []byte {
	box := func(kind string, content []byte) []byte {
		return append(append(binary.BigEndian.AppendUint32(nil, uint32(len(content)+8)), kind...), content...)
	}
	h := []byte{version, 0, 0, 0}
	if version == 1 {
		h = binary.BigEndian.AppendUint64(h, seconds)
	} else {
		h = binary.BigEndian.AppendUint32(h, uint32(seconds))
	}
	return append(box("ftyp", []byte("M4A ")), box("moov", append(box("free", nil), box("mvhd", append(h, make([]byte, 90)...))...))...)
}

func TestPropertiesDate(t *testing.T) {
	written := time.Date(2024, 6, 1, 12, 0, 0, 0, time.Local)
	core := func(s string) string {
		return `<cp:coreProperties xmlns:cp="c" xmlns:dcterms="d"><dcterms:created>2001-01-01T00:00:00Z</dcterms:created><dcterms:modified>` + s + `</dcterms:modified></cp:coreProperties>`
	}
	plain := func(info, trailer string) []byte {
		return []byte("%PDF-1.4\n112 0 obj\n<</CreationDate(D:19990101)>>\nendobj\n12 0 obj\n" + info + "\nendobj\ntrailer\n<<" + trailer + ">>\n%%EOF")
	}
	day := func(y, m, d, h, min int) time.Time { return time.Date(y, time.Month(m), d, h, min, 0, 0, time.Local) }
	utc := time.Date(2020, 3, 4, 5, 6, 0, 0, time.UTC).Local()
	cases := []struct {
		name string
		file string
		want time.Time
	}{
		{"created before changed", writeFile(t, "a.pdf", plain("<</ModDate(D:20210101)/CreationDate (D:20200304050600Z)>>", "/Info 12 0 R")), utc},
		{"time zone", writeFile(t, "a.PDF", plain("<</CreationDate(D:20200304070600+02'00')>>", "/Info 12 0 R")), utc},
		{"no time zone", writeFile(t, "a.pdf", plain("<</CreationDate(D:202003040506)>>", "/Info 12 0 R")), day(2020, 3, 4, 5, 6)},
		{"only changed", writeFile(t, "a.pdf", plain("<</ModDate(D:20210102)>>", "/Info 12 0 R")), day(2021, 1, 2, 0, 0)},
		{"hexadecimal UTF-16", writeFile(t, "a.pdf", plain("<</CreationDate<FEFF0044003A00320030003200300030003300300034>>>", "/Info 12 0 R")), day(2020, 3, 4, 0, 0)},
		{"in an object stream", writeFile(t, "a.pdf", packedPDF("<</CreationDate(D:20200304)>>")), day(2020, 3, 4, 0, 0)},
		{"as ISO writes it", writeFile(t, "a.pdf", plain("<</CreationDate(2020-03-04T07:06:00+02:00)>>", "/Info 12 0 R")), utc},
		{"as ISO writes it, without a zone", writeFile(t, "a.pdf", plain("<</CreationDate(2020-03-04 05:06)>>", "/Info 12 0 R")), day(2020, 3, 4, 5, 6)},
		{"with slashes", writeFile(t, "a.pdf", plain("<</CreationDate(2020/03/04)>>", "/Info 12 0 R")), day(2020, 3, 4, 0, 0)},
		{"in another form", writeFile(t, "a.pdf", plain("<</CreationDate(2020-3-4)>>", "/Info 12 0 R")), time.Time{}},
		{"no document information", writeFile(t, "a.pdf", plain("<</CreationDate(D:20200304)>>", "")), time.Time{}},
		{"no such object", writeFile(t, "a.pdf", plain("<</CreationDate(D:20200304)>>", "/Info 99 0 R")), time.Time{}},
		{"no such day", writeFile(t, "a.pdf", plain("<</CreationDate(D:20200231)>>", "/Info 12 0 R")), time.Time{}},
		{"start of a calendar", writeFile(t, "a.pdf", plain("<</CreationDate(D:19700101)>>", "/Info 12 0 R")), time.Time{}},
		{"after the file", writeFile(t, "a.pdf", plain("<</CreationDate(D:20300101)>>", "/Info 12 0 R")), time.Time{}},
		{"not a PDF", writeFile(t, "a.pdf", []byte("hello")), time.Time{}},
		{"Word", office(t, "a.docx", "docProps/core.xml", core("2020-03-04T05:06:07Z"), time.Time{}), utc.Add(7 * time.Second)},
		{"template time left by a library", office(t, "a.docx", "docProps/core.xml", core("2013-12-23T23:15:00Z"), time.Date(2022, 2, 3, 4, 5, 0, 0, time.UTC)), time.Date(2022, 2, 3, 4, 5, 0, 0, time.UTC)},
		{"parts on the clock of another time zone", office(t, "a.docx", "docProps/core.xml", core("2020-03-04T05:06:00Z"), time.Date(2020, 3, 4, 13, 6, 0, 0, time.UTC)), utc},
		{"no properties, but a time of the parts", office(t, "a.docx", "x.xml", "<x/>", time.Date(2022, 2, 3, 4, 5, 0, 0, time.UTC)), time.Date(2022, 2, 3, 4, 5, 0, 0, time.UTC)},
		{"OpenDocument", office(t, "a.odt", "meta.xml", `<m xmlns:dc="d"><dc:date>2020-03-04T05:06:07.123</dc:date></m>`, time.Time{}), day(2020, 3, 4, 5, 6).Add(7*time.Second + 123*time.Millisecond)},
		{"no properties", office(t, "a.xlsx", "x.xml", "<x/>", time.Time{}), time.Time{}},
		{"broken properties", office(t, "a.pptx", "docProps/core.xml", "<a><modified>yesterday</modified>", time.Time{}), time.Time{}},
		{"not a zip", writeFile(t, "a.docx", []byte("hello")), time.Time{}},
		{"photo", writeFile(t, "a.jpg", exifJPEG(binary.LittleEndian, 0x9003, "2020:03:04 05:06:00")), day(2020, 3, 4, 5, 6)},
		{"photo, only changed", writeFile(t, "a.JPEG", exifJPEG(binary.BigEndian, 0x0132, "2020:03:04 05:06:00")), day(2020, 3, 4, 5, 6)},
		{"photo without a time", writeFile(t, "a.jpg", exifJPEG(binary.BigEndian, 0x9003, "    :  :     :  :  ")), time.Time{}},
		{"cut photo", writeFile(t, "a.jpg", exifJPEG(binary.BigEndian, 0x9003, "2020:03:04 05:06:00")[:60]), time.Time{}},
		{"recording", writeFile(t, "a.m4a", movie(0, uint64(utc.Unix()-epoch1904))), utc},
		{"recording, long form", writeFile(t, "a.mp4", movie(1, uint64(utc.Unix()-epoch1904))), utc},
		{"converted recording", writeFile(t, "a.m4a", movie(0, 0)), time.Time{}},
		{"cut recording", writeFile(t, "a.m4a", movie(0, 9)[:30]), time.Time{}},
		{"another kind of file", writeFile(t, "a.txt", []byte("/Info 1 0 R")), time.Time{}},
		{"no file", filepath.Join(t.TempDir(), "a.pdf"), time.Time{}},
	}
	for _, c := range cases {
		if got := propertiesDate(c.file, written); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// An encrypted PDF is read by pdfinfo, whose lines are read like those of the file.
func TestPopplerDate(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = -rawdates ] || exit 1\nprintf 'Title: x\\nCreationDate:   D:20200304050600Z\\nModDate:        D:20210101\\n'\n"
	if err := os.WriteFile(filepath.Join(bin, "pdfinfo"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	file := writeFile(t, "a.pdf", []byte("%PDF-1.4\n12 0 obj<</CreationDate(garbled)>>endobj trailer<</Info 12 0 R/Encrypt 3 0 R>>"))
	t.Setenv("PATH", bin)
	if got, want := pdfDate(file), time.Date(2020, 3, 4, 5, 6, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("%v, want %v", got, want)
	}
	t.Setenv("PATH", t.TempDir())
	if got := pdfDate(file); !got.IsZero() {
		t.Errorf("without pdfinfo: %v", got)
	}
}

func TestWithDate_Properties(t *testing.T) {
	made := func() time.Time { return time.Date(2020, 3, 4, 5, 6, 0, 0, time.Local) }
	written := time.Date(2024, 6, 1, 12, 0, 0, 0, time.Local).UnixNano()
	for _, c := range []struct{ source, stated, date, from string }{
		{"offer.pdf", "", "2020-03-04T05:06", DateFromProps},
		{"2020-03 rent.pdf", "", "2020-03-04T05:06", DateFromProps}, // the day of the month it names
		{"2020-02 rent.pdf", "", "2020-02-01", DateFromName},        // printed a month later
		{"02.03.2020 rent.pdf", "", "2020-03-02", DateFromName},
		{"offer.pdf", "2019-01-01", "2019-01-01", DateFromDocument},
	} {
		md := map[string]any{}
		if c.stated != "" {
			md[MetaDate] = c.stated
		}
		if got := withDate(md, c.source, written, made); got[MetaDate] != c.date || got[MetaDateSource] != c.from {
			t.Errorf("%s: %v from %v, want %s from %s", c.source, got[MetaDate], got[MetaDateSource], c.date, c.from)
		}
	}
}

// A file made to be slow costs about a pass over its bytes.
func TestPDFDateOfHostileFiles(t *testing.T) {
	for name, part := range map[string]string{"object streams": "/Type/ObjStm\n", "with a start": " obj/Type/ObjStm\n", "with both": " obj/Type/ObjStm/First 9 stream\n", "trailers": "/Info 1 0 R", "objects": "17 0 obj"} {
		data := []byte("%PDF-1.5\ntrailer<</Info 7 0 R>>" + strings.Repeat(part, 4_000_000/len(part)) + "/Info 7 0 R")
		start := time.Now()
		if got := pdfDate(writeFile(t, "a.pdf", data)); !got.IsZero() {
			t.Errorf("%s: %v", name, got)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s: %v", name, d)
		}
	}
}

// FuzzFileDate: whatever is in a file, looking for its date ends and does not panic.
func FuzzFileDate(f *testing.F) {
	f.Add(packedPDF("<</CreationDate(D:20200304)>>"))
	f.Add([]byte("%PDF-1.4\n12 0 obj<</CreationDate(D:20200304050600+02'00')>>endobj trailer<</Info 12 0 R>>"))
	f.Add(exifJPEG(binary.BigEndian, 0x9003, "2020:03:04 05:06:00"))
	f.Add(movie(1, 3e9))
	f.Fuzz(func(t *testing.T, data []byte) {
		p := filepath.Join(t.TempDir(), "a.pdf")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		pdfDate(p)
		photoDate(p)
		recordingDate(p)
	})
}
