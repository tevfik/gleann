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

// A plugin whose binary does not exist fails with an error that wraps
// fs.ErrNotExist; a strict upload read must still fail on it, not treat it as
// a vanished file and read the PDF natively.
func TestStrictFatalReadFailsWhenPluginBinaryIsMissing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	reg := map[string]any{"plugins": []map[string]any{{
		"name": "gleann-plugin-docs", "url": "http://127.0.0.1:1", "priority": 10,
		"command":      []string{filepath.Join(home, "no", "such", "gleann-plugin-docs")},
		"capabilities": []string{"document-extraction"}, "extensions": []string{".html"},
	}}}
	data, _ := json.Marshal(reg)
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "plugins.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := readDocumentsStrict(context.Background(), htmlDocsDir(t), ReadOptions{Mode: ModeDocs, PluginErrorsFatal: true}, newPrinter(nil, nil))
	if !errors.Is(err, gleann.ErrPluginUnavailable) {
		t.Fatalf("err = %v, want ErrPluginUnavailable", err)
	}
}

// NewIndexOnly: the decision and the cleanup happen under the index lock.
func TestNewIndexOnlyRefusesAnIndexWithPassagesAndKeepsIt(t *testing.T) {
	env := newEnv(t)
	opts := func(dir string) BuildOptions {
		return BuildOptions{Options: Options{Config: env.cfg, NoTracker: true, NoPlugins: true, MultimodalModel: "none"},
			Name: "ni", DocsDir: dir, InstantOnly: true, NewIndexOnly: true}
	}
	first := t.TempDir()
	if err := os.WriteFile(filepath.Join(first, "a.md"), []byte("# A\n\nFirst index text.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(context.Background(), opts(first)); err != nil {
		t.Fatal(err)
	}
	second := t.TempDir() // empty: would fail with ErrNoDocuments
	_, err := Build(context.Background(), opts(second))
	if !errors.Is(err, ErrIndexExists) {
		t.Fatalf("err = %v, want ErrIndexExists", err)
	}
	if meta, merr := gleann.GetIndexMeta(env.cfg.IndexDir, "ni"); merr != nil || meta.NumPassages == 0 {
		t.Fatalf("the existing index did not survive: %+v %v", meta, merr)
	}
}

// failingEmbedder makes the vector phase fail after the passages were stored.
type failingEmbedder struct{}

func (failingEmbedder) Compute(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("embedding backend down")
}
func (failingEmbedder) ComputeSingle(context.Context, string) ([]float32, error) {
	return nil, errors.New("embedding backend down")
}
func (failingEmbedder) Dimensions() int   { return 8 }
func (failingEmbedder) ModelName() string { return "failing" }

// The build fails after its passages and metadata were written: the index it
// created is removed, and BeforeDiscard runs first, while the directory is
// still there (so the caller can release its handles).
func TestNewIndexOnlyRemovesWhatItCreatedOnFailure(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	if err := os.WriteFile(filepath.Join(docs, "a.md"), []byte("# A\n\nText that needs an embedding.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	indexPath := filepath.Join(env.cfg.IndexDir, "fresh")
	var hookRan, existedAtHook bool
	_, err := Build(context.Background(), BuildOptions{
		Options: Options{Config: env.cfg, NoTracker: true, NoPlugins: true, MultimodalModel: "none", Embedder: failingEmbedder{}},
		Name:    "fresh", DocsDir: docs, NewIndexOnly: true,
		BeforeDiscard: func() {
			hookRan = true
			_, serr := os.Stat(indexPath)
			existedAtHook = serr == nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "embedding backend down") {
		t.Fatalf("err = %v, want the embedding failure", err)
	}
	if !hookRan || !existedAtHook {
		t.Fatalf("BeforeDiscard ran=%v, index existed when it ran=%v; want both true (it runs before the removal)", hookRan, existedAtHook)
	}
	if _, serr := os.Stat(indexPath); serr == nil {
		t.Fatal("the index directory of a failed new-index build is still there")
	}
	if _, serr := os.Stat(indexPath + ".lock"); serr == nil {
		t.Fatal("the lock file of a failed new-index build is still there")
	}
	// An empty source directory fails before anything is written.
	if _, err := Build(context.Background(), BuildOptions{
		Options: Options{Config: env.cfg, NoTracker: true, NoPlugins: true, MultimodalModel: "none"},
		Name:    "empty", DocsDir: t.TempDir(), InstantOnly: true, NewIndexOnly: true,
	}); !errors.Is(err, ErrNoDocuments) {
		t.Fatalf("err = %v", err)
	}
	if _, serr := os.Stat(filepath.Join(env.cfg.IndexDir, "empty.lock")); serr == nil {
		t.Fatal("a build that failed before writing anything left its lock file")
	}
}

// BeforeCommit runs under the lock as the last step: an error from it takes
// the finished index back (a request that ended while the build ran), lock
// file included; no error leaves the index and, as always, its lock file.
func TestNewIndexOnlyBeforeCommitCanTakeTheIndexBack(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	if err := os.WriteFile(filepath.Join(docs, "a.md"), []byte("# A\n\nSome text.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	build := func(name string, commit func() error) error {
		_, err := Build(context.Background(), BuildOptions{
			Options: Options{Config: env.cfg, NoTracker: true, NoPlugins: true, MultimodalModel: "none"},
			Name:    name, DocsDir: docs, InstantOnly: true, NewIndexOnly: true, BeforeCommit: commit,
		})
		return err
	}
	errGone := errors.New("the request ended")
	if err := build("late", func() error { return errGone }); !errors.Is(err, errGone) {
		t.Fatalf("err = %v, want the BeforeCommit error", err)
	}
	if _, err := gleann.GetIndexMeta(env.cfg.IndexDir, "late"); err == nil {
		t.Fatal("the index of a vetoed build is still there")
	}
	for _, f := range []string{"late", "late.lock"} {
		if _, serr := os.Stat(filepath.Join(env.cfg.IndexDir, f)); serr == nil {
			t.Fatalf("%s of a vetoed build is still there", f)
		}
	}
	// The name is free: the same build works.
	if err := build("late", func() error { return nil }); err != nil {
		t.Fatalf("second build: %v", err)
	}
	if meta, err := gleann.GetIndexMeta(env.cfg.IndexDir, "late"); err != nil || meta.NumPassages < 1 {
		t.Fatalf("meta = %+v, %v", meta, err)
	}
}

// A failure after the index directory existed (another request created it)
// must not remove it: only the build that found no directory under the lock
// discards.
func TestNewIndexOnlyKeepsAnIndexThatExistedUnderTheLock(t *testing.T) {
	env := newEnv(t)
	dir := filepath.Join(env.cfg.IndexDir, "pre")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "marker")
	if err := os.WriteFile(marker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Build(context.Background(), BuildOptions{
		Options: Options{Config: env.cfg, NoTracker: true, NoPlugins: true, MultimodalModel: "none"},
		Name:    "pre", DocsDir: t.TempDir(), InstantOnly: true, NewIndexOnly: true,
	})
	if !errors.Is(err, ErrNoDocuments) {
		t.Fatalf("err = %v", err)
	}
	if _, serr := os.Stat(marker); serr != nil {
		t.Fatalf("a directory that existed before the build was removed: %v", serr)
	}
}

// An index directory that already exists but is empty (a person made it, a
// failed discard left it): a failed or vetoed upload puts it back as it found
// it, with no passages, so the retry is not met with "already has passages".
func TestNewIndexOnlyRestoresAnEmptyExistingDirectory(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	if err := os.WriteFile(filepath.Join(docs, "a.md"), []byte("# A\n\nText that needs an embedding.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(env.cfg.IndexDir, "pre")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	build := func(opts Options, commit func() error, instant bool) error {
		opts.Config, opts.NoTracker, opts.NoPlugins, opts.MultimodalModel = env.cfg, true, true, "none"
		_, err := Build(context.Background(), BuildOptions{Options: opts, Name: "pre", DocsDir: docs, InstantOnly: instant, NewIndexOnly: true, BeforeCommit: commit})
		return err
	}
	check := func(what string, err error) {
		t.Helper()
		if errors.Is(err, ErrIndexLeftBehind) {
			t.Fatalf("%s: reported a left-behind index: %v", what, err)
		}
		if _, merr := gleann.GetIndexMeta(env.cfg.IndexDir, "pre"); merr == nil {
			t.Fatalf("%s: the index is still there", what)
		}
		entries, rerr := os.ReadDir(dir)
		if rerr != nil || len(entries) != 0 {
			t.Fatalf("%s: the directory is not back to empty: %v %v", what, entries, rerr)
		}
	}
	// Fails after the passages are stored.
	err := build(Options{Embedder: failingEmbedder{}}, nil, false)
	if err == nil || !strings.Contains(err.Error(), "embedding backend down") {
		t.Fatalf("err = %v", err)
	}
	check("embedding failure", err)
	// Finishes, then the caller vetoes it.
	err = build(Options{}, func() error { return errors.New("the request ended") }, true)
	if err == nil {
		t.Fatal("vetoed build succeeded")
	}
	check("vetoed commit", err)
	// The same upload then works.
	if err := build(Options{}, nil, true); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if meta, merr := gleann.GetIndexMeta(env.cfg.IndexDir, "pre"); merr != nil || meta.NumPassages < 1 {
		t.Fatalf("meta = %+v, %v", meta, merr)
	}
}

// A directory that holds files is not the build's to remove: they stay, and
// the error says an index is left behind, so the caller does not claim that
// nothing is.
func TestNewIndexOnlyReportsWhatItCannotTakeBack(t *testing.T) {
	env := newEnv(t)
	docs := t.TempDir()
	if err := os.WriteFile(filepath.Join(docs, "a.md"), []byte("# A\n\nText that needs an embedding.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(env.cfg.IndexDir, "own")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(foreign, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Build(context.Background(), BuildOptions{
		Options: Options{Config: env.cfg, NoTracker: true, NoPlugins: true, MultimodalModel: "none", Embedder: failingEmbedder{}},
		Name:    "own", DocsDir: docs, NewIndexOnly: true,
	})
	if !errors.Is(err, ErrIndexLeftBehind) || !strings.Contains(err.Error(), "embedding backend down") {
		t.Fatalf("err = %v, want ErrIndexLeftBehind wrapping the embedding failure", err)
	}
	if data, rerr := os.ReadFile(foreign); rerr != nil || string(data) != "mine" {
		t.Fatalf("the foreign file was touched: %q %v", data, rerr)
	}
}
