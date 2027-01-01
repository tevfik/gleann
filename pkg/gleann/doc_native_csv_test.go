package gleann

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractCSVDialects(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"comma", "a,b\n1,2\n", "| a | b |\n| --- | --- |\n| 1 | 2 |\n"},
		{"semicolon with decimal commas", "\xfcr\xfcn;fiyat;kur\n\xc7ay;1,5;32,10\n",
			"| ürün | fiyat | kur |\n| --- | --- | --- |\n| Çay | 1,5 | 32,10 |\n"},
		{"tab", "a\tb\n1,5\t2\n", "| a | b |\n| --- | --- |\n| 1,5 | 2 |\n"},
		{"named separator", "sep=;\r\na\r\n1;2\r\n", "| a |  |\n| --- | --- |\n| 1 | 2 |\n"},
		{"quoted header", "\"a;b;c\",d\n1,2\n", "| a;b;c | d |\n| --- | --- |\n| 1 | 2 |\n"},
		{"row wider than the header", "a\n1,2,3\n", "| a |  |  |\n| --- | --- | --- |\n| 1 | 2 | 3 |\n"},
		{"cell with a bar and a line break", "a,b\n\"x|y\",\"1\n2\"\n", "| a | b |\n| --- | --- |\n| x\\|y | 1 2 |\n"},
	} {
		path := filepath.Join(t.TempDir(), "t.csv")
		if err := os.WriteFile(path, []byte(tc.in), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := NewNativeExtractor().Extract(path)
		if want := "# t.csv\n\n" + tc.want; err != nil || got != want {
			t.Errorf("%s: %v\n%q\nwant\n%q", tc.name, err, got, want)
		}
	}
}

// An Excel file or a PDF called .csv, .txt or .md was a table of rubbish.
func TestABinaryFileIsNoText(t *testing.T) {
	for name, in := range map[string]string{"liste.csv": "PK\x03\x04\x14\x00\x00\x00\x08\x00xl/worksheets", "liste.txt": "PK\x03\x04\x14\x00", "not.md": "%PDF-1.7\n1 0 obj", "alt.csv": "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1\x00"} {
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(in), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := NewNativeExtractor().Extract(path); err == nil {
			t.Errorf("%s was read as %q", name, got)
		}
	}
	log := filepath.Join(t.TempDir(), "log.txt")
	if err := os.WriteFile(log, []byte("started\x00stopped, PK\x03\x04"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := NewNativeExtractor().Extract(log); err != nil || !strings.Contains(got, "stopped") {
		t.Errorf("a text with a zero byte: %v %q", err, got)
	}
	path := filepath.Join(t.TempDir(), "utf16.csv")
	if err := os.WriteFile(path, []byte("\xff\xfea\x00;\x00b\x00\n\x001\x00;\x002\x00\n\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := NewNativeExtractor().Extract(path); err != nil || got != "# utf16.csv\n\n| a | b |\n| --- | --- |\n| 1 | 2 |\n" {
		t.Errorf("UTF-16: %v %q", err, got)
	}
}
