package server

import (
	"bytes"
	"context"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// deadlineServer serves h behind the real deadline middleware with a short
// build limit, so a test reads the 504 off the wire like a client does.
func deadlineServer(t *testing.T, h http.Handler, build time.Duration) *httptest.Server {
	t.Helper()
	old := globalTimeouts.build
	globalTimeouts.build = build
	t.Cleanup(func() { globalTimeouts.build = old }) // after srv.Close: LIFO
	// The upload route has a start budget as extra time, like the real server.
	srv := httptest.NewServer(timeoutMiddlewareFor(func(p string) time.Duration {
		if strings.HasSuffix(p, "/upload") {
			return time.Millisecond
		}
		return 0
	})(h))
	t.Cleanup(srv.Close)
	return srv
}

type wireUpload struct {
	code   int
	header http.Header
	body   string
	took   time.Duration
}

func postUpload(t *testing.T, ctx context.Context, base, index, file, content string) wireUpload {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", file)
	_, _ = io.WriteString(fw, content)
	_ = mw.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/indexes/"+index+"/upload", &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	start := time.Now()
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("upload request: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return wireUpload{code: resp.StatusCode, header: resp.Header, body: string(b), took: time.Since(start)}
}

// setPluginCallTimeout sets the registered plugin's call timeout (seconds):
// registerUploadPlugin's 2 would end a blocked call on its own and hide a
// missing cancellation.
func setPluginCallTimeout(t *testing.T, seconds string) {
	t.Helper()
	home, _ := os.UserHomeDir()
	f := filepath.Join(home, ".gleann", "plugins.json")
	data, _ := os.ReadFile(f)
	data = []byte(strings.Replace(string(data), `"timeout":2`, `"timeout":`+seconds, 1))
	if err := os.WriteFile(f, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertNoLockFile(t *testing.T, indexDir, name string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(indexDir, name+".lock")); err == nil {
		t.Fatalf("%s.lock is left behind", name)
	}
}

// waitForCancel waits until a stand-in that was called saw its call cancelled.
// On a slow machine the deadline can pass before the build gets that far; there
// is no call to cancel then, and only the state left behind is checked.
func waitForCancel(t *testing.T, called *atomic.Bool, ch <-chan struct{}, what string) {
	t.Helper()
	if !called.Load() {
		t.Logf("the deadline passed before the call: not waiting for %s", what)
		return
	}
	waitFor(t, ch, what)
}

func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// The request deadline passes while the document plugin is converting: the
// call to the plugin is cancelled, the client gets its 504 (not a closed
// connection), no index exists afterwards, and the same upload then works
// (no 409).
func TestUploadDeadlineCancelsThePluginCallAndLeavesNoIndex(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	sawCancel := make(chan struct{})
	var once sync.Once
	var called atomic.Bool
	url := convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		_, _ = io.Copy(io.Discard, r.Body) // a dropped connection shows only once the body is read
		select {
		case <-r.Context().Done():
			once.Do(func() { close(sawCancel) })
		case <-time.After(15 * time.Second):
			// Not cancelled: it would answer fine, and an index would appear.
			_, _ = w.Write([]byte(`{"markdown":"# Report\n\nThe plugin finished after the deadline."}`))
		}
	})
	registerUploadPlugin(t, url, nil)
	setPluginCallTimeout(t, "120")
	srv := deadlineServer(t, h, time.Second)

	got := postUpload(t, context.Background(), srv.URL, "slow", "scan.pdf", fakePDF)
	if got.code != http.StatusGatewayTimeout || !strings.Contains(got.body, "no index was created") {
		t.Fatalf("upload: %d %s, want 504 saying no index was created", got.code, got.body)
	}
	if got.took > 8*time.Second {
		t.Fatalf("the 504 took %v for a 1s deadline", got.took)
	}
	waitForCancel(t, &called, sawCancel, "the plugin to see the cancelled call")
	assertNoIndex(t, h, cfg.IndexDir, "slow")
	assertNoLockFile(t, cfg.IndexDir, "slow")

	// The retry is not answered 409, and works. Use a generous deadline so the
	// real index build does not flake at the 1 s timeout meant for the first call.
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":"# Report\n\nThe plugin read the page."}`))
	}), nil)
	retrySrv := deadlineServer(t, h, 30*time.Second)
	if again := postUpload(t, context.Background(), retrySrv.URL, "slow", "scan.pdf", fakePDF); again.code != http.StatusOK {
		t.Fatalf("second upload: %d %s", again.code, again.body)
	}
}

// The deadline passes while the embedder is computing: the passages are
// already stored, and the cancelled build removes them with the index.
func TestUploadDeadlineCancelsTheEmbeddingAndLeavesNoIndex(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	fast := newFakeOllama(t)
	sawCancel := make(chan struct{})
	var once sync.Once
	var called atomic.Bool
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		body, _ := io.ReadAll(r.Body) // a dropped connection shows only once the body is read
		r.Body = io.NopCloser(bytes.NewReader(body))
		select {
		case <-r.Context().Done():
			once.Do(func() { close(sawCancel) })
		case <-time.After(15 * time.Second):
			fast.Config.Handler.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(slow.Close)
	cfg.OllamaHost = slow.URL
	s.ApplyConfig(cfg)
	srv := deadlineServer(t, h, time.Second)

	const text = "# Notes\n\nSome text that needs an embedding.\n"
	got := postUpload(t, context.Background(), srv.URL, "emb", "notes.md", text)
	if got.code != http.StatusGatewayTimeout || !strings.Contains(got.body, "no index was created") {
		t.Fatalf("upload: %d %s, want 504 saying no index was created", got.code, got.body)
	}
	if got.took > 8*time.Second {
		t.Fatalf("the 504 took %v for a 1s deadline", got.took)
	}
	waitForCancel(t, &called, sawCancel, "the embedder to see the cancelled call")
	assertNoIndex(t, h, cfg.IndexDir, "emb")
	assertNoLockFile(t, cfg.IndexDir, "emb")

	cfg.OllamaHost = fast.URL
	s.ApplyConfig(cfg)
	retrySrv := deadlineServer(t, h, 30*time.Second)
	if again := postUpload(t, context.Background(), retrySrv.URL, "emb", "notes.md", text); again.code != http.StatusOK {
		t.Fatalf("second upload: %d %s", again.code, again.body)
	}
}

// A client that goes away ends the build the same way.
func TestUploadClientDisconnectCancelsTheBuildAndLeavesNoIndex(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	entered := make(chan struct{})
	sawCancel := make(chan struct{})
	var once sync.Once
	url := convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		once.Do(func() { close(entered) })
		select {
		case <-r.Context().Done():
			close(sawCancel)
		case <-time.After(15 * time.Second):
			_, _ = w.Write([]byte(`{"markdown":"# Report\n\nThe plugin finished anyway."}`))
		}
	})
	registerUploadPlugin(t, url, nil)
	setPluginCallTimeout(t, "120")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", "scan.pdf")
		_, _ = io.WriteString(fw, fakePDF)
		_ = mw.Close()
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api/indexes/gone/upload", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	waitFor(t, entered, "the plugin call")
	cancel()
	waitFor(t, sawCancel, "the plugin to see the cancelled call")

	// The cleanup runs after the plugin returns: wait for the lock file to go,
	// the last thing a discarded build does.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(cfg.IndexDir, "gone.lock")); err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the cancelled upload never cleaned up")
		}
		time.Sleep(20 * time.Millisecond)
	}
	assertNoIndex(t, h, cfg.IndexDir, "gone")

	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":"# Report\n\nThe plugin read the page."}`))
	}), nil)
	if again := postUpload(t, context.Background(), srv.URL, "gone", "scan.pdf", fakePDF); again.code != http.StatusOK {
		t.Fatalf("second upload: %d %s", again.code, again.body)
	}
}

// Once a build has committed (claimed the response), the deadline middleware
// does not answer 504 over it; before that, a request whose deadline already
// answered cannot be claimed.
func TestTimeoutWriterClaim(t *testing.T) {
	tw := &timeoutWriter{w: httptest.NewRecorder(), h: make(http.Header)}
	if !tw.claim() {
		t.Fatal("a fresh response could not be claimed")
	}
	if tw.timeout() {
		t.Fatal("the middleware may answer 504 over a claimed response")
	}
	late := &timeoutWriter{w: httptest.NewRecorder(), h: make(http.Header)}
	if !late.timeout() {
		t.Fatal("the middleware could not answer for an unclaimed response")
	}
	if late.claim() {
		t.Fatal("a response the deadline already answered was claimed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if claimResponse(ctx, httptest.NewRecorder()) {
		t.Fatal("claimed with an ended request context")
	}
	if !claimResponse(context.Background(), &timeoutWriter{w: httptest.NewRecorder(), h: make(http.Header)}) {
		t.Fatal("a live request could not be claimed")
	}
}

// The 500 body of an upload carries a short message and an id, never the
// build log, local paths or the plugin command; the detail is in the log under
// the same id.
func TestUploadInternalErrorBodyHasNoBuildLogOrPaths(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "embedding backend down", http.StatusInternalServerError)
	}))
	t.Cleanup(bad.Close)
	cfg.OllamaHost = bad.URL
	s.ApplyConfig(cfg)

	w := doUpload(t, h, "leak", "notes.md", "# Notes\n\nSome text that needs an embedding.\n")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	msg := uploadError(t, w)
	m := regexp.MustCompile(`error id ([0-9a-f]{8})\b`).FindStringSubmatch(msg)
	if m == nil {
		t.Fatalf("500 body has no error id: %q", msg)
	}
	home, _ := os.UserHomeDir()
	for _, bad := range []string{uploadTempPrefix, cfg.IndexDir, os.TempDir(), home, "embedding backend down", "Phase", "Reading documents", "initializing embedder", "building"} {
		if strings.Contains(msg, bad) {
			t.Fatalf("500 body contains %q: %q", bad, msg)
		}
	}
	if len(msg) > 120 {
		t.Fatalf("500 body is not short (%d bytes): %q", len(msg), msg)
	}
	logged := logBuf.String()
	if !strings.Contains(logged, "error "+m[1]) || !strings.Contains(logged, "embedding backend down") {
		t.Fatalf("the detail is not in the server log under the id %s:\n%s", m[1], logged)
	}
	assertNoLockFile(t, cfg.IndexDir, "leak")

	// Nothing to index is a client error (422), not a 500 server fault.
	e := doUpload(t, h, "empty", "empty.txt", "")
	if emsg := uploadError(t, e); e.Code != http.StatusUnprocessableEntity || !strings.Contains(emsg, "no text to index") {
		t.Fatalf("empty upload: %d %q", e.Code, emsg)
	}
	assertNoLockFile(t, cfg.IndexDir, "empty")
}

// A failed upload (plugin 422) removes its lock file with its index.
func TestFailedUploadLeavesNoLockFile(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "cannot read this scan", http.StatusUnprocessableEntity)
	}), nil)
	w := doUpload(t, h, "lockless", "scan.pdf", fakePDF)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	assertNoIndex(t, h, cfg.IndexDir, "lockless")
	assertNoLockFile(t, cfg.IndexDir, "lockless")
}

// slowEmbedderServer returns an Ollama stand-in that holds embedding requests
// until they are cancelled (closing sawCancel; called is set when one arrives) or 15 seconds pass.
func slowEmbedderServer(t *testing.T, called *atomic.Bool, sawCancel chan struct{}) *httptest.Server {
	t.Helper()
	fast := newFakeOllama(t)
	var once sync.Once
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		select {
		case <-r.Context().Done():
			once.Do(func() { close(sawCancel) })
		case <-time.After(15 * time.Second):
			fast.Config.Handler.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(slow.Close)
	return slow
}

// An empty index directory already exists: the 504 is still true (no index),
// the directory is back to empty and the retry works, not 409.
func TestUploadDeadlineWithAnEmptyExistingDirectoryLeavesNoIndex(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	sawCancel := make(chan struct{})
	var called atomic.Bool
	cfg.OllamaHost = slowEmbedderServer(t, &called, sawCancel).URL
	s.ApplyConfig(cfg)
	srv := deadlineServer(t, h, time.Second)
	dir := filepath.Join(cfg.IndexDir, "emb")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	const text = "# Notes\n\nSome text that needs an embedding.\n"
	got := postUpload(t, context.Background(), srv.URL, "emb", "notes.md", text)
	if got.code != http.StatusGatewayTimeout || !strings.Contains(got.body, "no index was created") {
		t.Fatalf("upload: %d %s, want 504 with no index", got.code, got.body)
	}
	waitForCancel(t, &called, sawCancel, "the embedder to see the cancelled call")
	if _, err := gleann.GetIndexMeta(cfg.IndexDir, "emb"); err == nil {
		t.Fatal("an index exists after the 504")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("the directory is not back to empty: %v", entries)
	}
	cfg.OllamaHost = newFakeOllama(t).URL
	s.ApplyConfig(cfg)
	retrySrv := deadlineServer(t, h, 30*time.Second)
	if again := postUpload(t, context.Background(), retrySrv.URL, "emb", "notes.md", text); again.code != http.StatusOK {
		t.Fatalf("second upload: %d %s", again.code, again.body)
	}
}

// A directory that holds files cannot be taken back: the 504 must not say that
// no index was created.
func TestUploadDeadlineDoesNotClaimNoIndexWhenItCannotTakeItBack(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	sawCancel := make(chan struct{})
	var called atomic.Bool
	cfg.OllamaHost = slowEmbedderServer(t, &called, sawCancel).URL
	s.ApplyConfig(cfg)
	srv := deadlineServer(t, h, time.Second)
	dir := filepath.Join(cfg.IndexDir, "emb")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := postUpload(t, context.Background(), srv.URL, "emb", "notes.md", "# Notes\n\nText.\n")
	if got.code != http.StatusGatewayTimeout {
		t.Fatalf("upload: %d %s", got.code, got.body)
	}
	if strings.Contains(got.body, "no index was created") || !strings.Contains(got.body, "partly built index") {
		t.Fatalf("504 body claims too much: %s", got.body)
	}
	if home, _ := os.UserHomeDir(); strings.Contains(got.body, home) || strings.Contains(got.body, cfg.IndexDir) {
		t.Fatalf("504 body names a local path: %s", got.body)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "notes.txt")); err != nil || string(data) != "mine" {
		t.Fatalf("a foreign file was touched: %q %v", data, err)
	}
}

// A 422 passes the plugin's message on, with absolute paths cut to file names.
func TestUpload422BodyHasNoAbsolutePaths(t *testing.T) {
	_, h, _ := newBuildServer(t)
	registerUploadPlugin(t, convertServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "cannot parse /tmp/gleann_upload_123/scan.pdf (see /var/log/plugin/x.log) page 3", http.StatusUnprocessableEntity)
	}), nil)
	w := doUpload(t, h, "paths", "scan.pdf", fakePDF)
	msg := uploadError(t, w)
	if w.Code != http.StatusUnprocessableEntity || strings.Contains(msg, "/tmp") || strings.Contains(msg, "/var") || strings.Contains(msg, uploadTempPrefix) {
		t.Fatalf("upload: %d %q", w.Code, msg)
	}
	if !strings.Contains(msg, "scan.pdf") || !strings.Contains(msg, "page 3") {
		t.Fatalf("the message lost its content: %q", msg)
	}
}

func TestStripAbsPaths(t *testing.T) {
	for in, want := range map[string]string{
		"cannot open /tmp/a/b/file.pdf now":  "cannot open file.pdf now",
		`failed "/home/u/.gleann/x.log"`:     `failed "x.log"`,
		`C:\Users\u\AppData\file.pdf is bad`: "file.pdf is bad",
		"use and/or then http://host/path/x": "use and/or then http://host/path/x",
		"relative/dir/file.txt stays":        "relative/dir/file.txt stays",
		"no paths here":                      "no paths here",
	} {
		if got := stripAbsPaths(in); got != want {
			t.Errorf("stripAbsPaths(%q) = %q, want %q", in, got, want)
		}
	}
}

// The build route's 500 carries a short message and an id, not the builder's
// error with the index directory.
func TestBuildRoute500HasNoPaths(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	// A file where the index directory should be: the builder cannot create it.
	blocker := filepath.Join(cfg.IndexDir, "x")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/indexes/x/build", strings.NewReader(`{"items":[{"text":"hello"}]}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("build: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), cfg.IndexDir) {
		t.Fatalf("500 body names the index directory: %s", w.Body)
	}
	m := regexp.MustCompile(`error id ([0-9a-f]{8})`).FindStringSubmatch(w.Body.String())
	if m == nil || !strings.Contains(logBuf.String(), "error "+m[1]) || !strings.Contains(logBuf.String(), cfg.IndexDir) {
		t.Fatalf("no id in the body, or the detail is not in the log under it: %s\n%s", w.Body, logBuf.String())
	}
}
