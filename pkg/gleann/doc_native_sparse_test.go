package gleann

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// extractFile is the text of a file with the content, for files too large to print.
func extractFile(t *testing.T, name string, content []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	text, err := NewNativeExtractor().Extract(path)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func zipped(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, content := range parts {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// workbook is an Excel file of one sheet.
func workbook(t *testing.T, sheet string) []byte {
	t.Helper()
	return zipped(t, map[string]string{
		"[Content_Types].xml":        `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`,
		"_rels/.rels":                `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"xl/workbook.xml":            `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Sheet1" sheetId="1" r:id="r1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml":   sheet,
	})
}

// A table with a few cells far apart is written without its empty cells: filled up to
// its width, a file of a megabyte would take hundreds of gigabytes.
func TestSparseTables(t *testing.T) {
	const rows = 5_000
	sheet := func(column func(row int) int) []byte {
		var b strings.Builder
		b.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
		for r := 1; r <= rows; r++ {
			cell, err := excelize.CoordinatesToCellName(column(r), r)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, `<row r="%d"><c r="%s"><v>%d</v></c></row>`, r, cell, 100_000+r)
		}
		b.WriteString(`</sheetData></worksheet>`)
		return workbook(t, b.String())
	}
	for name, content := range map[string][]byte{
		"far.xlsx":  sheet(func(int) int { return 16_384 }),
		"diag.xlsx": sheet(func(r int) int { return 1 + r%16_384 }),
		"wide.csv":  []byte(strings.Repeat("h,", 500_000) + "\n" + strings.Repeat("105000,b\n", rows)),
	} {
		text := extractFile(t, name, content)
		if len(text) > 20_000_000 || !strings.Contains(text, "| 105000 |") {
			t.Errorf("%s of %d bytes gives %d bytes of text", name, len(content), len(text))
		}
	}

	// A sheet that is damaged costs its own rows, not the workbook.
	damaged := `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1"><v>42</v></c></row><row r="4000000"><c r="A4000000"><v>1</v></c></row></sheetData></worksheet>`
	if text := extractFile(t, "damaged.xlsx", workbook(t, damaged)); !strings.Contains(text, "| 42 |") {
		t.Errorf("%q", text)
	}

	// An ordinary table with empty cells keeps its columns.
	if text := extractFile(t, "a.csv", []byte("a,b,c\n1\n,,3\n")); text != "# a.csv\n\n| a | b | c |\n| --- | --- | --- |\n| 1 |  |  |\n|  |  | 3 |\n" {
		t.Errorf("%q", text)
	}
}
