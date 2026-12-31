package gleann

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"fmt"
	"os"
	"path/filepath"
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
		{"no document information", writeFile(t, "a.pdf", plain("<</CreationDate(D:20200304)>>", "")), time.Time{}},
		{"no such object", writeFile(t, "a.pdf", plain("<</CreationDate(D:20200304)>>", "/Info 99 0 R")), time.Time{}},
		{"no such day", writeFile(t, "a.pdf", plain("<</CreationDate(D:20200231)>>", "/Info 12 0 R")), time.Time{}},
		{"start of a calendar", writeFile(t, "a.pdf", plain("<</CreationDate(D:19700101)>>", "/Info 12 0 R")), time.Time{}},
		{"after the file", writeFile(t, "a.pdf", plain("<</CreationDate(D:20300101)>>", "/Info 12 0 R")), time.Time{}},
		{"not a PDF", writeFile(t, "a.pdf", []byte("hello")), time.Time{}},
		{"Word", office(t, "a.docx", "docProps/core.xml", core("2020-03-04T05:06:07Z"), time.Time{}), utc.Add(7 * time.Second)},
		{"template time left by a library", office(t, "a.docx", "docProps/core.xml", core("2013-12-23T23:15:00Z"), time.Date(2022, 2, 3, 4, 5, 0, 0, time.UTC)), day(2022, 2, 3, 4, 5)},
		{"OpenDocument", office(t, "a.odt", "meta.xml", `<m xmlns:dc="d"><dc:date>2020-03-04T05:06:07.123</dc:date></m>`, time.Time{}), day(2020, 3, 4, 5, 6).Add(7*time.Second + 123*time.Millisecond)},
		{"no properties", office(t, "a.xlsx", "x.xml", "<x/>", time.Time{}), time.Time{}},
		{"broken properties", office(t, "a.pptx", "docProps/core.xml", "<a><modified>yesterday</modified>", time.Time{}), time.Time{}},
		{"not a zip", writeFile(t, "a.docx", []byte("hello")), time.Time{}},
		{"another kind of file", writeFile(t, "a.txt", []byte("/Info 1 0 R")), time.Time{}},
		{"no file", filepath.Join(t.TempDir(), "a.pdf"), time.Time{}},
	}
	for _, c := range cases {
		if got := propertiesDate(c.file, written); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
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

// FuzzPDFDate: whatever is in a file, looking for its date ends and does not panic.
func FuzzPDFDate(f *testing.F) {
	f.Add(packedPDF("<</CreationDate(D:20200304)>>"))
	f.Add([]byte("%PDF-1.4\n12 0 obj<</CreationDate(D:20200304050600+02'00')>>endobj trailer<</Info 12 0 R>>"))
	f.Fuzz(func(t *testing.T, data []byte) {
		p := filepath.Join(t.TempDir(), "a.pdf")
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		pdfDate(p)
	})
}
