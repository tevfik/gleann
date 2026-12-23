package gleann

import (
	"os"
	"path/filepath"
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
