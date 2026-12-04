package indexing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// registerHTMLPlugin registers a document plugin for .html under a temporary
// HOME. convert answers /convert with status and body; url "" starts a server.
func registerHTMLPlugin(t *testing.T, status int, body, url string) {
	t.Helper()
	if url == "" {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/health" {
				return
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)
		url = srv.URL
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	reg := map[string]any{"plugins": []map[string]any{{
		"name": "gleann-plugin-docs", "url": url, "priority": 10,
		"capabilities": []string{"document-extraction"}, "extensions": []string{".html"},
	}}}
	data, _ := json.Marshal(reg)
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "plugins.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func htmlDocsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte("<html><body><h1>Native Title</h1><p>Body text read natively.</p></body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

const fallbackNote = "file(s) were read by the native reader because the document plugin failed"

func TestBestEffortReadCountsNativeFallbacks(t *testing.T) {
	registerHTMLPlugin(t, 500, `{"error":"boom"}`, "")
	var out bytes.Buffer
	var stats ReadStats
	items, _, err := ReadDocuments(context.Background(), htmlDocsDir(t), ReadOptions{Mode: ModeDocs, Stdout: &out, Stderr: &out, Stats: &stats})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) == 0 {
		t.Fatal("the native reader should have read the page")
	}
	if stats.NativeFallbacks != 1 || !strings.Contains(out.String(), "1 "+fallbackNote) {
		t.Fatalf("fallbacks=%d, output:\n%s", stats.NativeFallbacks, out.String())
	}
}

func TestHealthyPluginReportsNoFallback(t *testing.T) {
	registerHTMLPlugin(t, 200, `{"markdown":"# From plugin\n\ntext"}`, "")
	var out bytes.Buffer
	var stats ReadStats
	if _, _, err := ReadDocuments(context.Background(), htmlDocsDir(t), ReadOptions{Mode: ModeDocs, Stdout: &out, Stderr: &out, Stats: &stats}); err != nil {
		t.Fatal(err)
	}
	if stats.NativeFallbacks != 0 || strings.Contains(out.String(), fallbackNote) {
		t.Fatalf("fallbacks=%d, output:\n%s", stats.NativeFallbacks, out.String())
	}
}

func TestStrictReadFailsOnPluginFailureEvenWhenNativeCouldRead(t *testing.T) {
	registerHTMLPlugin(t, 500, `{"error":"boom"}`, "")
	_, _, err := readDocumentsStrict(context.Background(), htmlDocsDir(t), ReadOptions{Mode: ModeDocs, PluginErrorsFatal: true}, newPrinter(nil, nil))
	var se *gleann.PluginStatusError
	if !errors.As(err, &se) || se.StatusCode != 500 || se.Message != "boom" {
		t.Fatalf("err = %v, want the plugin's 500", err)
	}
}

func TestStrictReadReportsUnavailablePlugin(t *testing.T) {
	registerHTMLPlugin(t, 0, "", "http://127.0.0.1:1")
	_, _, err := readDocumentsStrict(context.Background(), htmlDocsDir(t), ReadOptions{Mode: ModeDocs, PluginErrorsFatal: true}, newPrinter(nil, nil))
	if !errors.Is(err, gleann.ErrPluginUnavailable) {
		t.Fatalf("err = %v, want ErrPluginUnavailable", err)
	}
}

func TestReadForFilesCountsFallbacksAndStrictFails(t *testing.T) {
	registerHTMLPlugin(t, 500, `{"error":"boom"}`, "")
	dir := htmlDocsDir(t)
	files := []string{filepath.Join(dir, "page.html")}
	var out bytes.Buffer
	var stats ReadStats
	items, _, _, err := readDocumentsForFiles(context.Background(), dir, files, ReadOptions{Stats: &stats}, newPrinter(&out, &out))
	if err != nil || len(items) == 0 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
	if stats.NativeFallbacks != 1 || !strings.Contains(out.String(), "1 "+fallbackNote) {
		t.Fatalf("fallbacks=%d, output:\n%s", stats.NativeFallbacks, out.String())
	}
	_, _, _, err = readDocumentsForFilesStrict(context.Background(), dir, files, ReadOptions{}, newPrinter(nil, nil))
	var se *gleann.PluginStatusError
	if !errors.As(err, &se) {
		t.Fatalf("strict err = %v", err)
	}
}

func TestBuildSummaryCountsNativeFallbacks(t *testing.T) {
	registerHTMLPlugin(t, 500, `{"error":"boom"}`, "")
	env := newEnv(t)
	var out bytes.Buffer
	res, err := Build(context.Background(), BuildOptions{
		Options: Options{Config: env.cfg, NoTracker: true, MultimodalModel: "none", Stdout: &out, Stderr: &out},
		Name:    "fb", DocsDir: htmlDocsDir(t), InstantOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.NativeFallbacks != 1 || !strings.Contains(out.String(), "1 "+fallbackNote) {
		t.Fatalf("fallbacks=%d, output:\n%s", res.NativeFallbacks, out.String())
	}
}

// A strict build writes nothing when the plugin fails.
func TestStrictBuildLeavesNoIndex(t *testing.T) {
	registerHTMLPlugin(t, 500, `{"error":"boom"}`, "")
	env := newEnv(t)
	_, err := Build(context.Background(), BuildOptions{
		Options: Options{Config: env.cfg, NoTracker: true, MultimodalModel: "none"},
		Name:    "strict", DocsDir: htmlDocsDir(t), InstantOnly: true, StrictReads: true,
	})
	var se *gleann.PluginStatusError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want the plugin's status error", err)
	}
	if _, merr := gleann.GetIndexMeta(env.cfg.IndexDir, "strict"); merr == nil {
		t.Fatal("a failed strict build left index metadata behind")
	}
}

// Without PluginErrorsFatal a strict read (the repair rebuild) keeps the
// native fallback for a failed plugin.
func TestStrictReadWithoutFatalKeepsNativeFallback(t *testing.T) {
	registerHTMLPlugin(t, 500, `{"error":"boom"}`, "")
	items, _, err := readDocumentsStrict(context.Background(), htmlDocsDir(t), ReadOptions{Mode: ModeDocs}, newPrinter(nil, nil))
	if err != nil || len(items) == 0 {
		t.Fatalf("items=%d err=%v", len(items), err)
	}
}
