package indexing

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// Files in Windows-1254, UTF-16 and UTF-8 with a byte order mark are indexed as
// the text they hold.
func TestBuildReadsOtherEncodings(t *testing.T) {
	docs := t.TempDir()
	files := map[string]string{
		"a.txt":  "\xddstanbul \xe7ar\xfe\xfds\xfd",                                    // İstanbul çarşısı
		"b.txt":  "\xff\xfeI\x00z\x00m\x00i\x00r\x00 \x00\x5f\x01e\x00h\x00r\x00i\x00", // İzmir şehri, with a plain I
		"c.md":   "\xef\xbb\xbfAnkara kalesi",
		"d.html": "<html><head><meta charset=\"iso-8859-9\"></head><body><p>Eski\xfeehir raporu</p></body></html>",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(docs, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := gleann.DefaultConfig()
	cfg.IndexDir = t.TempDir()
	if _, err := Build(context.Background(), BuildOptions{
		Options:     Options{Config: cfg, NoPlugins: true, NoTracker: true, Stdout: io.Discard, Stderr: io.Discard},
		Name:        "enc",
		DocsDir:     docs,
		InstantOnly: true,
	}); err != nil {
		t.Fatal(err)
	}
	for source, want := range map[string]string{
		"a.txt": "İstanbul çarşısı", "b.txt": "Izmir şehri", "c.md": "Ankara kalesi", "d.html": "Eskişehir raporu",
	} {
		text, _, found, err := gleann.StoredDocumentText(context.Background(), cfg.IndexDir, "enc", source)
		if err != nil || !found || !strings.Contains(text, want) || strings.HasPrefix(text, "\ufeff") {
			t.Errorf("%s: %q (found %v, %v), want %q", source, text, found, err, want)
		}
	}
}
