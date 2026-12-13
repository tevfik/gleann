package server

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// TestFakeUploadPluginProcess is not a test: the tests below start the test
// binary as a document plugin that only becomes healthy on its second start.
func TestFakeUploadPluginProcess(t *testing.T) {
	addr := os.Getenv("GLEANN_FAKE_PLUGIN_ADDR")
	counter := os.Getenv("GLEANN_FAKE_PLUGIN_COUNTER")
	if addr == "" || counter == "" {
		t.Skip("helper process")
	}
	f, err := os.OpenFile(counter, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		os.Exit(2)
	}
	_, _ = f.WriteString("x")
	f.Close()
	data, _ := os.ReadFile(counter)
	if len(data) < 2 {
		time.Sleep(time.Minute) // first start: never becomes healthy
		os.Exit(0)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("/convert", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":"# Scanned report\n\nThe plugin read the whole page."}`))
	})
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		os.Exit(3)
	}
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

func freeURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr
}

func skipWithoutUnix(t *testing.T, tools ...string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires unix tools")
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
}

// registerUploadPlugin writes the plugin registry of the test HOME with one
// document plugin for .pdf.
func registerUploadPlugin(t *testing.T, url string, command []string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	reg := map[string]any{"plugins": []map[string]any{{
		"name": "gleann-plugin-docs", "url": url, "priority": 10, "command": command, "timeout": 2,
		"capabilities": []string{"document-extraction"}, "extensions": []string{".pdf"},
	}}}
	data, _ := json.Marshal(reg)
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "plugins.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func convertServer(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func doUpload(t *testing.T, h http.Handler, index, file, content string) *httptest.ResponseRecorder {
	t.Helper()
	body, ct := multipartUpload(t, "file", file, content)
	req := httptest.NewRequest(http.MethodPost, "/api/indexes/"+index+"/upload", body)
	req.Header.Set("Content-Type", ct)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// assertNoIndex checks that a failed upload left nothing: no metadata, no
// directory, nothing in GET /api/indexes.
func assertNoIndex(t *testing.T, h http.Handler, indexDir, name string) {
	t.Helper()
	if _, err := gleann.GetIndexMeta(indexDir, name); err == nil {
		t.Fatalf("index %q has metadata after a failed upload", name)
	}
	if _, err := os.Stat(filepath.Join(indexDir, name)); err == nil {
		entries, _ := os.ReadDir(filepath.Join(indexDir, name))
		for _, e := range entries {
			t.Errorf("failed upload left %s in the index directory", e.Name())
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/indexes", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list indexes: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), `"`+name+`"`) {
		t.Fatalf("GET /api/indexes lists %q after a failed upload: %s", name, w.Body)
	}
}

func uploadError(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var resp map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("not JSON: %s", w.Body)
	}
	return resp["error"]
}

const fakePDF = "%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"

func TestUploadHealthyPluginIs200(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":"# Scanned report\n\nThe plugin read the whole page."}`))
	}), nil)
	w := doUpload(t, h, "ok", "scan.pdf", fakePDF)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"indexed"`) {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	meta, err := gleann.GetIndexMeta(cfg.IndexDir, "ok")
	if err != nil || meta.NumPassages < 1 {
		t.Fatalf("meta = %+v, %v", meta, err)
	}
	// The plugin's text is searchable, not just the title.
	s := httptest.NewRecorder()
	h.ServeHTTP(s, httptest.NewRequest(http.MethodPost, "/api/indexes/ok/search", strings.NewReader(`{"query":"whole page","top_k":3}`)))
	if s.Code != http.StatusOK || !strings.Contains(s.Body.String(), "whole page") {
		t.Fatalf("search: %d %s", s.Code, s.Body)
	}
}

func TestUploadPluginErrorIs422AndLeavesNoIndex(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"page 3 cannot be rendered"}`))
	}), nil)
	w := doUpload(t, h, "bad", "scan.pdf", fakePDF)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("upload: %d %s, want 422", w.Code, w.Body)
	}
	msg := uploadError(t, w)
	if !strings.Contains(msg, "page 3 cannot be rendered") || !strings.Contains(msg, "gleann-plugin-docs") {
		t.Fatalf("message %q lacks the plugin or its message", msg)
	}
	if w.Header().Get("Retry-After") != "" {
		t.Fatal("a 422 must not carry Retry-After")
	}
	assertNoIndex(t, h, cfg.IndexDir, "bad")
}

func TestUploadPlugin503IsPassedOnWithRetryAfter(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"detail":"inference server is down"}`))
	}), nil)
	w := doUpload(t, h, "down", "scan.pdf", fakePDF)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "7" {
		t.Fatalf("upload: %d Retry-After=%q %s", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	if msg := uploadError(t, w); !strings.Contains(msg, "inference server is down") {
		t.Fatalf("message %q", msg)
	}
	assertNoIndex(t, h, cfg.IndexDir, "down")
}

func TestUploadPlugin503WithoutRetryAfterGetsDefault(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}), nil)
	w := doUpload(t, h, "down2", "scan.pdf", fakePDF)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" {
		t.Fatalf("upload: %d Retry-After=%q %s", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	assertNoIndex(t, h, cfg.IndexDir, "down2")
}

func TestUploadPluginCallTimeoutIs503(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	release := make(chan struct{})
	url := convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	// Registered after the server's Close, so it runs first (LIFO): the
	// handler never reads the body, so only this releases it.
	t.Cleanup(func() { close(release) })
	registerUploadPlugin(t, url, nil)
	home, _ := os.UserHomeDir()
	// A 1 second call timeout for the plugin.
	data, _ := os.ReadFile(filepath.Join(home, ".gleann", "plugins.json"))
	data = []byte(strings.Replace(string(data), `"timeout":2`, `"timeout":1`, 1))
	if err := os.WriteFile(filepath.Join(home, ".gleann", "plugins.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	w := doUpload(t, h, "slow", "scan.pdf", fakePDF)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("upload: %d Retry-After=%q %s", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	assertNoIndex(t, h, cfg.IndexDir, "slow")
}

func TestUploadPluginNeverHealthyIs503AndNextUploadWorks(t *testing.T) {
	skipWithoutUnix(t, "sleep")
	_, h, cfg := newBuildServer(t)
	t.Setenv(gleann.PluginStartTimeoutEnv, "400ms")
	registerUploadPlugin(t, freeURL(t), []string{"sleep", "30"})

	start := time.Now()
	w := doUpload(t, h, "never", "scan.pdf", fakePDF)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "5" {
		t.Fatalf("upload: %d Retry-After=%q %s", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	msg := uploadError(t, w)
	if !strings.Contains(msg, "plugin gleann-plugin-docs did not become healthy after 400ms") {
		t.Fatalf("message %q", msg)
	}
	if home, _ := os.UserHomeDir(); strings.Contains(msg, home) {
		t.Fatalf("message names a local path: %q", msg)
	}
	// Two start attempts, each bounded by the (shortened) timeout.
	if el := time.Since(start); el < 700*time.Millisecond {
		t.Fatalf("answered after %v: the retry did not wait for a second start", el)
	}
	assertNoIndex(t, h, cfg.IndexDir, "never")

	// A following upload to the same name is not blocked by a 409 and works
	// once the plugin is healthy.
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":"# Scanned report\n\nThe plugin read the whole page."}`))
	}), nil)
	if w := doUpload(t, h, "never", "scan.pdf", fakePDF); w.Code != http.StatusOK {
		t.Fatalf("second upload: %d %s", w.Code, w.Body)
	}
}

func TestUploadPluginHealthyOnSecondStartIs200(t *testing.T) {
	skipWithoutUnix(t)
	_, h, cfg := newBuildServer(t)
	home, _ := os.UserHomeDir()
	counter := filepath.Join(home, "starts")
	url := freeURL(t)
	t.Setenv("GLEANN_FAKE_PLUGIN_ADDR", strings.TrimPrefix(url, "http://"))
	t.Setenv("GLEANN_FAKE_PLUGIN_COUNTER", counter)
	t.Setenv(gleann.PluginStartTimeoutEnv, "5s")
	registerUploadPlugin(t, url, []string{os.Args[0], "-test.run=^TestFakeUploadPluginProcess$"})

	w := doUpload(t, h, "retry", "scan.pdf", fakePDF)
	if w.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	if data, _ := os.ReadFile(counter); len(data) != 2 {
		t.Fatalf("plugin started %d times, want 2", len(data))
	}
	if meta, err := gleann.GetIndexMeta(cfg.IndexDir, "retry"); err != nil || meta.NumPassages < 1 {
		t.Fatalf("meta = %+v, %v", meta, err)
	}
}

func TestUploadTextAndMarkdownWithoutPlugin(t *testing.T) {
	_, h, cfg := newBuildServer(t) // empty plugin registry
	for _, c := range []struct{ index, file, content string }{
		{"md", "notes.md", "# Notes\n\nPlain markdown without any plugin.\n"},
		{"txt", "notes.txt", "Plain text without any plugin, long enough to index.\n"},
	} {
		w := doUpload(t, h, c.index, c.file, c.content)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.file, w.Code, w.Body)
		}
		if meta, err := gleann.GetIndexMeta(cfg.IndexDir, c.index); err != nil || meta.NumPassages < 1 {
			t.Fatalf("%s: meta = %+v, %v", c.file, meta, err)
		}
	}
}

// A registered plugin only handles its own extensions: a Markdown upload is
// unaffected by a plugin that is down.
func TestUploadMarkdownIgnoresDownPlugin(t *testing.T) {
	_, h, _ := newBuildServer(t)
	registerUploadPlugin(t, freeURL(t), nil)
	if w := doUpload(t, h, "mdok", "notes.md", "# Notes\n\nStill indexed.\n"); w.Code != http.StatusOK {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
}

// An empty upload has nothing to index: 422 client error without Retry-After.
func TestUploadOwnFailureStaysInternalError(t *testing.T) {
	_, h, _ := newBuildServer(t)
	w := doUpload(t, h, "empty", "empty.txt", "")
	if w.Code != http.StatusUnprocessableEntity || w.Header().Get("Retry-After") != "" {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
}

// An embedding failure is gleann's own: 500, and the passages that were
// already stored are not left behind as a half-built index.
func TestUploadEmbeddingFailureIs500AndLeavesNoIndex(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "embedding backend down", http.StatusInternalServerError)
	}))
	t.Cleanup(bad.Close)
	cfg.OllamaHost = bad.URL
	s.ApplyConfig(cfg)

	w := doUpload(t, h, "emb", "notes.md", "# Notes\n\nSome text that needs an embedding.\n")
	if w.Code != http.StatusInternalServerError || w.Header().Get("Retry-After") != "" {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	assertNoIndex(t, h, cfg.IndexDir, "emb")

	cfg.OllamaHost = newFakeOllama(t).URL
	s.ApplyConfig(cfg)
	if w := doUpload(t, h, "emb", "notes.md", "# Notes\n\nSome text that needs an embedding.\n"); w.Code != http.StatusOK {
		t.Fatalf("second upload: %d %s", w.Code, w.Body)
	}
}

// The plugin binary is missing (uninstalled, wrong path): the error wraps
// fs.ErrNotExist, but it is still a plugin that did not start. 503, not a 200
// with the native reader's text of a real PDF.
func TestUploadMissingPluginBinaryIs503(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	pdf, err := os.ReadFile("../../tests/e2e/fixtures/binary/benchmark_report.pdf")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	registerUploadPlugin(t, freeURL(t), []string{filepath.Join(home, "no", "such", "gleann-plugin-docs")})
	w := doUpload(t, h, "nobin", "report.pdf", string(pdf))
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("upload: %d Retry-After=%q %.300s", w.Code, w.Header().Get("Retry-After"), w.Body)
	}
	if msg := uploadError(t, w); !strings.Contains(msg, "gleann-plugin-docs") {
		t.Fatalf("message %q does not name the plugin", msg)
	}
	assertNoIndex(t, h, cfg.IndexDir, "nobin")
}

// Another request builds the index while this upload waits for the index
// lock; this upload then fails. It must neither replace nor delete the other
// index: it answers 409 and the first index is intact.
func TestUploadFailureNeverDeletesAnIndexBuiltMeanwhile(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	url := convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		_, _ = w.Write([]byte(`{"markdown":"# Report\n\nThe first upload's full text."}`))
	})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	registerUploadPlugin(t, url, nil)

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- doUpload(t, h, "shared", "a.pdf", fakePDF) }()
	<-entered // the first upload holds the index lock and waits for its plugin

	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- doUpload(t, h, "shared", "b.txt", "") }() // would fail: nothing to index
	close(release)

	a, b := <-first, <-second
	if a.Code != http.StatusOK {
		t.Fatalf("first upload: %d %s", a.Code, a.Body)
	}
	if b.Code != http.StatusConflict {
		t.Fatalf("second upload: %d %s, want 409", b.Code, b.Body)
	}
	meta, err := gleann.GetIndexMeta(cfg.IndexDir, "shared")
	if err != nil || meta.NumPassages < 1 {
		t.Fatalf("the first upload's index did not survive: %+v %v", meta, err)
	}
}

func TestUploadRetryAfterValues(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct{ in, want string }{
		{"7", "7"},
		{"0", "1"},
		{"-3", "1"},
		{"99999999", "300"},
		{" 12 ", "12"},
		{"", "5"},
		{"abc", "5"},
		{"1.5", "5"},
		{"+9", "5"},
		{strings.Repeat("9", 80), "5"},
		{now.Add(90 * time.Second).UTC().Format(http.TimeFormat), "90"},
		{now.Add(-time.Hour).UTC().Format(http.TimeFormat), "1"},
		{now.Add(48 * time.Hour).UTC().Format(http.TimeFormat), "300"},
	} {
		if got := uploadRetryAfterValue(c.in, now); got != c.want {
			t.Errorf("Retry-After %q -> %q, want %q", c.in, got, c.want)
		}
	}
}

// 429, 502 and 504 from the plugin are transient: 503 with Retry-After. Other
// error statuses stay 422.
func TestUploadTransientPluginStatusesAre503(t *testing.T) {
	for _, c := range []struct {
		status int
		want   int
	}{
		{429, 503}, {502, 503}, {504, 503}, {503, 503}, {400, 422}, {500, 422}, {501, 422},
	} {
		_, h, cfg := newBuildServer(t)
		status := c.status
		registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		}), nil)
		w := doUpload(t, h, "ts", "scan.pdf", fakePDF)
		if w.Code != c.want {
			t.Errorf("plugin %d -> %d, want %d: %s", c.status, w.Code, c.want, w.Body)
		}
		if (c.want == 503) != (w.Header().Get("Retry-After") != "") {
			t.Errorf("plugin %d: Retry-After=%q", c.status, w.Header().Get("Retry-After"))
		}
		assertNoIndex(t, h, cfg.IndexDir, "ts")
	}
}

func TestUploadPluginMidBodyDropIs503(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "500")
		_, _ = w.Write([]byte(`{"markdown":"# half`))
		w.(http.Flusher).Flush()
		hj, _ := w.(http.Hijacker)
		conn, _, _ := hj.Hijack()
		conn.Close()
	}), nil)
	w := doUpload(t, h, "drop", "scan.pdf", fakePDF)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	assertNoIndex(t, h, cfg.IndexDir, "drop")
}

func TestUploadMalformedPluginAnswerIs422(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{not json`))
	}), nil)
	w := doUpload(t, h, "mal", "scan.pdf", fakePDF)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	assertNoIndex(t, h, cfg.IndexDir, "mal")
}
