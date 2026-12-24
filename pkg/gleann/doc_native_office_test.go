package gleann

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func TestXLSXSparseAndEscapedCells(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.xlsx")
	f := excelize.NewFile()
	for cell, v := range map[string]string{"A1": "Name", "ZZ1": "Note", "A20000": "pump|valve", "ZZ20000": "two\nlines"} {
		if err := f.SetCellValue("Sheet1", cell, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.SaveAs(path); err != nil {
		t.Fatal(err)
	}
	md, err := NewNativeExtractor().Extract(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "| Name | Note |\n| --- | --- |\n| pump\\|valve | two lines |\n"
	if !strings.Contains(md, want) {
		t.Errorf("markdown (%d bytes) = %.300q, want the table %q", len(md), md, want)
	}
}

// A small file whose document unpacks to more than the limit is refused.
func TestDOCXUnpackedSizeLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.docx")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	w, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	block := make([]byte, 1<<20)
	for i := range block {
		block[i] = ' '
	}
	for n := 0; n <= 256; n++ {
		if _, err := w.Write(block); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	out.Close()
	if _, err := NewNativeExtractor().Extract(path); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("err = %v, want too large", err)
	}
}
