package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/tevfik/gleann/internal/store"
	"github.com/tevfik/gleann/pkg/gleann"
)

func callSync(t *testing.T, srv *Server, args map[string]any) (map[string]any, string, bool) {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	res, err := srv.handleSync(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	text := res.Content[0].(mcp.TextContent).Text
	var m map[string]any
	_ = json.Unmarshal([]byte(text), &m)
	return m, text, res.IsError
}

// convertingRunner stands in for the indexer: it records the options and
// stores one passage of text for each requested file, as a conversion would.
func convertingRunner(t *testing.T, srv *Server, got *SyncOptions, text string) syncRunnerFunc {
	return func(ctx context.Context, opts SyncOptions) (string, error) {
		*got = opts
		seed := make([]docSeed, 0, len(opts.Files))
		for _, f := range opts.Files {
			st, _ := os.Stat(filepath.Join(opts.DocsDir, f))
			seed = append(seed, docSeed{source: filepath.ToSlash(f), size: st.Size(), passages: []store.NewPassage{
				{Text: text, Meta: `{"extractor":"plugin","plugin":"fake-docs"}`}}})
		}
		seedDocStore(t, srv, opts.IndexName, seed...)
		return "converted", nil
	}
}

func TestSyncFiles_DocumentDefaultsToAllModeWithPlugins(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "scans", "a.pdf"), "%PDF")
	var got SyncOptions
	srv.syncRunner = convertingRunner(t, srv, &got, "OCR text of the scan about quetta")

	m, text, isErr := callSync(t, srv, map[string]any{"index": "src", "files": []any{"scans/a.pdf"}})
	if isErr || m["status"] != "success" {
		t.Fatalf("sync: err=%v %s", isErr, text)
	}
	if got.Mode != "all" || got.NoPlugins || len(got.Files) != 1 {
		t.Errorf("document sync options = %+v, want mode all with plugins", got)
	}
	if r, _ := m["readable"].([]any); len(r) != 1 || r[0] != "scans/a.pdf" {
		t.Errorf("readable = %v", m["readable"])
	}
	// The converted file is now readable and listed.
	if txt, isErr := callRead(t, srv, map[string]any{"path": "scans/a.pdf"}); isErr || !strings.Contains(txt, "OCR text of the scan about quetta") {
		t.Errorf("read after sync: err=%v %q", isErr, txt)
	}
	if txt, _ := callDocInfo(t, srv, map[string]any{"index": "src"}); !strings.Contains(txt, "scans/a.pdf") || !strings.Contains(txt, "1 total") {
		t.Errorf("listing after sync:\n%s", txt)
	}

	// An explicit mode and an explicit no_plugins win over the default.
	if _, _, isErr := callSync(t, srv, map[string]any{"index": "src", "files": []any{"scans/a.pdf"}, "mode": "docs", "no_plugins": true}); isErr {
		t.Fatal("explicit sync failed")
	}
	if got.Mode != "docs" || !got.NoPlugins {
		t.Errorf("explicit options lost: %+v", got)
	}
	// A mixed list (code and a document) also converts the document.
	if err := os.WriteFile(filepath.Join(src, "mixed.go"), []byte("package m"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, isErr := callSync(t, srv, map[string]any{"index": "src", "files": []any{"mixed.go", "scans/a.pdf"}}); isErr {
		t.Fatal("mixed sync failed")
	}
	if got.Mode != "all" || got.NoPlugins {
		t.Errorf("mixed sync options = %+v, want mode all with plugins", got)
	}
	// A code file keeps the code default.
	if err := os.WriteFile(filepath.Join(src, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, isErr := callSync(t, srv, map[string]any{"index": "src", "files": []any{"main.go"}}); isErr {
		t.Fatal("code sync failed")
	}
	if got.Mode != "code" || !got.NoPlugins {
		t.Errorf("code sync options = %+v", got)
	}
}

func TestSyncFiles_DocumentRefusals(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "a.pdf"), "%PDF")
	writeBinary(t, filepath.Join(src, "big.flac"), "fLaC and some more bytes to pass the tiny limit")
	outside := filepath.Join(t.TempDir(), "secret.pdf")
	writeBinary(t, outside, "%PDF")
	called := false
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		called = true
		return "", nil
	}

	// Outside the index source directory: refused, nothing runs.
	for _, f := range []string{outside, "../secret.pdf"} {
		_, text, isErr := callSync(t, srv, map[string]any{"index": "src", "files": []any{f}})
		if !isErr || !strings.Contains(text, "not inside the index's source directory") {
			t.Errorf("file %q: err=%v %s", f, isErr, text)
		}
	}
	// A symlink to a file outside.
	if err := os.Symlink(outside, filepath.Join(src, "link.pdf")); err == nil {
		if _, _, isErr := callSync(t, srv, map[string]any{"index": "src", "files": []any{"link.pdf"}}); !isErr {
			t.Error("symlink out of the source dir accepted")
		}
	}
	// Over the size limit.
	srv.maxIngestBytes = 8
	_, text, isErr := callSync(t, srv, map[string]any{"index": "src", "files": []any{"big.flac"}})
	if !isErr || !strings.Contains(text, "limit") {
		t.Errorf("oversize: err=%v %s", isErr, text)
	}
	if called {
		t.Fatal("the runner ran for a refused request")
	}

	// Switched off: documents are refused, code files still sync.
	off := NewServer(Config{IndexDir: srv.config.IndexDir, DisableDocIngest: true})
	t.Cleanup(off.Close)
	off.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) { return "ok", nil }
	_, text, isErr = callSync(t, off, map[string]any{"index": "src", "files": []any{"a.pdf"}})
	if !isErr || !strings.Contains(text, "switched off") {
		t.Errorf("disabled: err=%v %s", isErr, text)
	}
	if err := os.WriteFile(filepath.Join(src, "m.go"), []byte("package m"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, isErr := callSync(t, off, map[string]any{"index": "src", "files": []any{"m.go"}}); isErr {
		t.Error("code sync must still work with document ingestion off")
	}
	// The unindexed-file hint does not offer a sync that would be refused.
	if txt, _ := callRead2(t, off, "a.pdf"); strings.Contains(txt, "call gleann_sync") {
		t.Errorf("hint offered while ingestion is off: %s", txt)
	}
	t.Setenv("GLEANN_MCP_DOC_INGEST", "off")
	envOff := NewServer(Config{IndexDir: srv.config.IndexDir})
	t.Cleanup(envOff.Close)
	if envOff.docIngestEnabled() {
		t.Error("GLEANN_MCP_DOC_INGEST=off ignored")
	}
}

func callRead2(t *testing.T, srv *Server, path string) (string, bool) {
	return callRead(t, srv, map[string]any{"path": path})
}

func TestSyncFiles_BusyAndFailureAreExplained(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "a.pdf"), "%PDF")
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		return "", errors.New("index \"src\" is being built or synced by another gleann process (lock held)")
	}
	_, text, isErr := callSync(t, srv, map[string]any{"index": "src", "files": []any{"a.pdf"}})
	if !isErr || !strings.Contains(text, "sync failed for index \"src\"") || !strings.Contains(text, "lock held") {
		t.Errorf("lock failure: err=%v %s", isErr, text)
	}
}

func TestSyncFiles_MissingPluginIsNotASilentSuccess(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "talk.flac"), "fLaC")
	// The sync "succeeds" but the converter produced nothing: only a manifest row.
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		seedDocStore(t, srv, opts.IndexName, docSeed{source: "talk.flac", size: 4})
		return "audio plugin is not running", nil
	}
	m, text, isErr := callSync(t, srv, map[string]any{"index": "src", "files": []any{"talk.flac"}})
	if isErr || m["status"] != "success" {
		t.Fatalf("err=%v %s", isErr, text)
	}
	note, _ := m["documents_note"].(string)
	if !strings.Contains(note, "No text was stored for: talk.flac") || !strings.Contains(note, "plugin") || m["readable"] != nil {
		t.Errorf("note = %q, result %s", note, text)
	}
	if txt, isErr := callRead(t, srv, map[string]any{"path": "talk.flac"}); !isErr || !strings.Contains(txt, "produced no text") {
		t.Errorf("read after empty conversion: err=%v %s", isErr, txt)
	}
}

func TestSyncFiles_LongConversionReportsInProgressThenResult(t *testing.T) {
	srv, src := serverWithSource(t)
	writeBinary(t, filepath.Join(src, "long.flac"), "fLaC")
	srv.syncWaitTimeout = 50 * time.Millisecond
	release := make(chan struct{})
	var got SyncOptions
	convert := convertingRunner(t, srv, &got, "the long transcript")
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		<-release
		return convert(ctx, opts)
	}
	args := map[string]any{"index": "src", "files": []any{"long.flac"}}

	m, text, isErr := callSync(t, srv, args)
	if isErr || m["status"] != "in_progress" || m["documents_note"] == nil {
		t.Fatalf("first call: err=%v %s", isErr, text)
	}
	// Nothing is readable while it runs, and a second call does not start another run.
	if txt, isErr := callRead(t, srv, map[string]any{"path": "long.flac"}); !isErr {
		t.Errorf("readable before the conversion finished: %s", txt)
	}
	if m, _, _ := callSync(t, srv, args); m["status"] != "in_progress" {
		t.Errorf("second call = %v", m["status"])
	}
	close(release)
	deadline := time.Now().Add(30 * time.Second)
	for {
		m, text, _ = callSync(t, srv, args)
		if m["status"] == "success" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("conversion never finished: %s", text)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if r, _ := m["readable"].([]any); len(r) != 1 || r[0] != "long.flac" {
		t.Errorf("readable = %v", m["readable"])
	}
	if txt, isErr := callRead(t, srv, map[string]any{"path": "long.flac"}); isErr || !strings.Contains(txt, "the long transcript") {
		t.Errorf("read after the poll: err=%v %q", isErr, txt)
	}
}

// The whole path, with the real indexer: build a code index, then ask for one
// PDF (converted by a stub document plugin) and read it back.
func TestSyncFiles_EndToEndWithStubPlugin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_MEMORY_DIR", t.TempDir())
	plug := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
		case "/convert":
			_ = json.NewEncoder(w).Encode(map[string]any{"markdown": "# Scan\n\nThe stub plugin read this sentence about quetta prefixes."})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(plug.Close)
	reg, _ := json.Marshal(map[string]any{"plugins": []map[string]any{{
		"name": "fake-docs", "url": plug.URL, "priority": 10, "version": "9.9.9",
		"capabilities": []string{"document-extraction"}, "extensions": []string{".pdf"},
	}}})
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "plugins.json"), reg, 0o644); err != nil {
		t.Fatal(err)
	}

	ollama := newFakeOllamaMCP(t)
	srv := NewServer(Config{
		IndexDir:          t.TempDir(),
		EmbeddingProvider: "ollama",
		EmbeddingModel:    fmt.Sprintf("fake-%d", time.Now().UnixNano()),
		OllamaHost:        ollama.URL,
		Version:           "test",
	})
	t.Cleanup(srv.Close)
	srv.syncWaitTimeout = 2 * time.Minute

	docs := t.TempDir()
	if err := os.WriteFile(filepath.Join(docs, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeBinary(t, filepath.Join(docs, "reports", "scan.pdf"), "%PDF-1.4 RAWBYTES")
	if out, err := srv.defaultSyncRunner(context.Background(), SyncOptions{
		IndexName: "e2e", DocsDir: docs, Mode: "code", NoPlugins: true, IsNew: true,
	}); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	// Not indexed yet: read says how, info says the same.
	if txt, isErr := callRead(t, srv, map[string]any{"path": filepath.Join(docs, "reports", "scan.pdf")}); !isErr || strings.Contains(txt, "RAWBYTES") || !strings.Contains(txt, `files=["reports/scan.pdf"]`) {
		t.Fatalf("read before sync: err=%v %s", isErr, txt)
	}
	m, text, isErr := callSync(t, srv, map[string]any{"index": "e2e", "files": []any{"reports/scan.pdf"}})
	if isErr || m["status"] != "success" {
		t.Fatalf("sync: err=%v %s", isErr, text)
	}
	if r, _ := m["readable"].([]any); len(r) != 1 {
		t.Fatalf("not readable after sync: %s", text)
	}
	txt, isErr := callRead(t, srv, map[string]any{"path": "reports/scan.pdf"})
	if isErr || !strings.Contains(txt, "stub plugin read this sentence about quetta") || strings.Contains(txt, "RAWBYTES") {
		t.Errorf("read after sync: err=%v %s", isErr, txt)
	}
	info, _ := callDocInfo(t, srv, map[string]any{"path": "reports/scan.pdf"})
	for _, want := range []string{"plugin: fake-docs 9.9.9", "document plugin conversion", "status: up to date"} {
		if !strings.Contains(info, want) {
			t.Errorf("info lacks %q:\n%s", want, info)
		}
	}
	// Another process holds the index lock: the call fails at once with a
	// plain message instead of waiting (the real runner, the real lock file).
	lock, err := store.AcquireLock(filepath.Join(srv.config.IndexDir, "e2e.lock"))
	if err != nil {
		t.Fatal(err)
	}
	_, text, isErr = callSync(t, srv, map[string]any{"index": "e2e", "files": []any{"reports/scan.pdf"}})
	_ = lock.Release()
	if !isErr || !strings.Contains(text, "locked") {
		t.Errorf("locked index: err=%v %s", isErr, text)
	}
	// The code of the index is untouched.
	if _, ok, err := gleann.StoredDocumentInfo(context.Background(), srv.config.IndexDir, "e2e", "main.go"); err != nil || !ok {
		t.Errorf("main.go lost from the index: ok=%v err=%v", ok, err)
	}
}

// Document files never create an index: a missing or mistyped name is refused
// instead of building (and converting) a whole directory.
func TestSyncFiles_DocumentNeverCreatesAnIndex(t *testing.T) {
	srv, src := serverWithSource(t)
	t.Setenv("GLEANN_ALLOWED_ROOTS", src)
	writeBinary(t, filepath.Join(src, "a.pdf"), "%PDF")
	called := false
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		called = true
		return "", nil
	}
	_, text, isErr := callSync(t, srv, map[string]any{"index": "typo", "docs_dir": src, "files": []any{"a.pdf"}})
	if !isErr || !strings.Contains(text, "does not exist") || called {
		t.Errorf("err=%v called=%v %s", isErr, called, text)
	}
}

func TestSyncFiles_DocumentIndexAndDirectoryRules(t *testing.T) {
	srv, src := serverWithSource(t)
	other := t.TempDir()
	t.Setenv("GLEANN_ALLOWED_ROOTS", src+string(os.PathListSeparator)+other)
	writeBinary(t, filepath.Join(src, "a.pdf"), "%PDF")
	writeBinary(t, filepath.Join(other, "tax.pdf"), "%PDF")
	called := false
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		called = true
		return "ok", nil
	}

	// docs_dir elsewhere would re-root the index: refused; the index's own
	// directory (any spelling) and no docs_dir are fine.
	_, text, isErr := callSync(t, srv, map[string]any{"index": "src", "docs_dir": other, "files": []any{"tax.pdf"}})
	if !isErr || !strings.Contains(text, "not the source directory") || called {
		t.Errorf("foreign docs_dir: err=%v called=%v %s", isErr, called, text)
	}
	if _, text, isErr := callSync(t, srv, map[string]any{"index": "src", "docs_dir": src + string(os.PathSeparator), "files": []any{"a.pdf"}}); isErr {
		t.Errorf("own docs_dir refused: %s", text)
	}
	// Code files keep the old docs_dir freedom.
	called = false
	if err := os.WriteFile(filepath.Join(other, "x.go"), []byte("package x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, text, isErr := callSync(t, srv, map[string]any{"index": "src", "docs_dir": other, "files": []any{"x.go"}}); isErr || !called {
		t.Errorf("code sync with docs_dir: err=%v %s", isErr, text)
	}

	// A private index is not touched by a document conversion.
	hidden := false
	meta, _ := json.Marshal(gleann.IndexMeta{Name: "src", SourceDir: src, MCPExposed: &hidden})
	if err := os.WriteFile(filepath.Join(srv.config.IndexDir, "src", "src.meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	called = false
	_, text, isErr = callSync(t, srv, map[string]any{"index": "src", "files": []any{"a.pdf"}})
	if !isErr || !strings.Contains(text, "access denied") || called {
		t.Errorf("private index: err=%v called=%v %s", isErr, called, text)
	}
}

func TestSyncFiles_IngestOffBlocksDocumentModes(t *testing.T) {
	srv, src := serverWithSource(t)
	srv.docIngestOff = true
	called := false
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		called = true
		return "ok", nil
	}
	if err := os.MkdirAll(filepath.Join(src, "reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range []map[string]any{
		{"index": "src", "mode": "docs"},
		{"index": "src", "mode": "all"},
		{"index": "src", "mode": "all", "no_plugins": true, "files": []any{"reports"}},
	} {
		_, text, isErr := callSync(t, srv, args)
		if !isErr || !strings.Contains(text, "switched off") || called {
			t.Errorf("args %v: err=%v called=%v %s", args, isErr, called, text)
		}
	}
	// The default code mode, with a directory too, is still allowed.
	for _, args := range []map[string]any{{"index": "src"}, {"index": "src", "files": []any{"reports"}}} {
		if _, text, isErr := callSync(t, srv, args); isErr {
			t.Errorf("code sync %v refused: %s", args, text)
		}
	}
}

// Any sync that can convert documents is held to exposure and the index's own
// source directory, not only a sync that names document files.
func TestSyncFiles_ConvertingModesGated(t *testing.T) {
	srv, src := serverWithSource(t)
	other := t.TempDir()
	t.Setenv("GLEANN_ALLOWED_ROOTS", src+string(os.PathListSeparator)+other)
	if err := os.MkdirAll(filepath.Join(src, "reports"), 0o755); err != nil {
		t.Fatal(err)
	}
	var got SyncOptions
	called := false
	srv.syncRunner = func(ctx context.Context, opts SyncOptions) (string, error) {
		called, got = true, opts
		return "ok", nil
	}
	// foreign docs_dir with mode all
	_, text, isErr := callSync(t, srv, map[string]any{"index": "src", "docs_dir": other, "mode": "all"})
	if !isErr || called || !strings.Contains(text, "not the source directory") {
		t.Errorf("foreign docs_dir: err=%v called=%v %s", isErr, called, text)
	}
	// a symlinked spelling of the source dir passes, and the real path is used
	link := filepath.Join(other, "lnk")
	if err := os.Symlink(src, link); err == nil {
		if _, text, isErr := callSync(t, srv, map[string]any{"index": "src", "docs_dir": link, "mode": "docs"}); isErr || got.DocsDir != src {
			t.Errorf("symlinked docs_dir: err=%v docsdir=%q %s", isErr, got.DocsDir, text)
		}
	}
	// private index
	hidden := false
	meta, _ := json.Marshal(gleann.IndexMeta{Name: "src", SourceDir: src, MCPExposed: &hidden})
	if err := os.WriteFile(filepath.Join(srv.config.IndexDir, "src", "src.meta.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range []map[string]any{
		{"index": "src", "mode": "all", "files": []any{"reports"}},
		{"index": "src", "mode": "docs"},
		{"index": "src", "docs_dir": other, "mode": "all"},
		{"index": "src", "no_plugins": false},
	} {
		called = false
		_, text, isErr := callSync(t, srv, args)
		if !isErr || called || !strings.Contains(text, "access denied") {
			t.Errorf("private %v: err=%v called=%v %s", args, isErr, called, text)
		}
	}
	// Any sync (including code mode) on a private index is now denied.
	called = false
	if _, text, isErr := callSync(t, srv, map[string]any{"index": "src"}); !isErr || called || !strings.Contains(text, "access denied") {
		t.Errorf("code sync on private index: err=%v called=%v %s", isErr, called, text)
	}
}
