package indexing

import (
	"bytes"
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// A file without an extension is no plugin's: it is read as text, or left out
// when it is a binary, without a request to the plugin.
func TestFilesWithoutExtensionStayAwayFromPlugins(t *testing.T) {
	_, calls := startPlugin(t, "document-extraction", []string{".pdf"}, func(string) (int, map[string]any) {
		return http.StatusBadRequest, map[string]any{"error": "the file name has no extension"}
	})
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Makefile"), "build:\n\tgo build ./...\n")
	writeFile(t, filepath.Join(dir, "server-bin"), "\x7fELF\x00\x00\x00binary")

	var out bytes.Buffer
	var stats ReadStats
	items, _, err := ReadDocuments(context.Background(), dir, ReadOptions{Stdout: &out, Stderr: &out, Stats: &stats})
	if err != nil {
		t.Fatal(err)
	}
	if got := bySource(items); !strings.Contains(got["Makefile"], "go build") || len(got) != 1 {
		t.Errorf("items by source: %v", got)
	}
	if calls.Load() != 0 || stats.NativeFallbacks != 0 || strings.Contains(out.String(), "failed to extract") {
		t.Errorf("calls=%d fallbacks=%d output:\n%s", calls.Load(), stats.NativeFallbacks, out.String())
	}
}

// A refused file that nothing else can read is reported as skipped, not as
// read by the native reader.
func TestRefusedBinaryIsNotANativeFallback(t *testing.T) {
	startPlugin(t, "document-extraction", []string{".xls"}, func(string) (int, map[string]any) {
		return http.StatusUnprocessableEntity, map[string]any{"error": "damaged workbook"}
	})
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.xls")
	writeFile(t, bad, "\xd0\xcf\x11\xe0\x00\x00\x00")
	writeFile(t, filepath.Join(dir, "a.md"), "# A\n\ntext\n")

	check := func(t *testing.T, stats ReadStats, out string) {
		t.Helper()
		if stats.NativeFallbacks != 0 || strings.Contains(out, fallbackNote) || strings.Contains(out, "fallback to native") {
			t.Errorf("fallbacks=%d output:\n%s", stats.NativeFallbacks, out)
		}
		if !strings.Contains(out, "skipping bad.xls") || !strings.Contains(out, "damaged workbook") {
			t.Errorf("the skipped file is not reported:\n%s", out)
		}
	}
	t.Run("build", func(t *testing.T) {
		var out bytes.Buffer
		var stats ReadStats
		if _, _, err := ReadDocuments(context.Background(), dir, ReadOptions{Stdout: &out, Stderr: &out, Stats: &stats}); err != nil {
			t.Fatal(err)
		}
		check(t, stats, out.String())
	})
	t.Run("files", func(t *testing.T) {
		var out bytes.Buffer
		var stats ReadStats
		if _, _, _, err := readDocumentsForFiles(context.Background(), dir, []string{bad}, ReadOptions{Stats: &stats}, newPrinter(&out, &out)); err != nil {
			t.Fatal(err)
		}
		check(t, stats, out.String())
	})
}
