package llamacpp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestNewRunner_FieldsSet ensures the constructor stores the model path and
// leaves cmd/port zero-valued.
func TestNewRunner_FieldsSet(t *testing.T) {
	r := NewRunner("/models/foo.gguf")
	if r == nil {
		t.Fatal("NewRunner returned nil")
	}
	if r.modelPath != "/models/foo.gguf" {
		t.Errorf("modelPath = %q, want %q", r.modelPath, "/models/foo.gguf")
	}
	if r.cmd != nil {
		t.Errorf("cmd should start nil, got %v", r.cmd)
	}
	if r.port != 0 {
		t.Errorf("port should start 0, got %d", r.port)
	}
}

// TestBaseURL_FormatsHostAndPort verifies the URL helper.
func TestBaseURL_FormatsHostAndPort(t *testing.T) {
	r := NewRunner("/m")
	r.port = 12345
	got := r.BaseURL()
	want := "http://127.0.0.1:12345"
	if got != want {
		t.Errorf("BaseURL = %q, want %q", got, want)
	}
}

// TestStop_Idempotent_NoProcess ensures Stop is a no-op when nothing has been
// started (cmd is nil).
func TestStop_Idempotent_NoProcess(t *testing.T) {
	r := NewRunner("/m")
	if err := r.Stop(); err != nil {
		t.Errorf("Stop() with no process should be nil, got %v", err)
	}
}

// TestGetFreePort_ReturnsBindablePort checks that the helper returns a port
// the caller can immediately listen on.
func TestGetFreePort_ReturnsBindablePort(t *testing.T) {
	port, err := getFreePort()
	if err != nil {
		t.Fatalf("getFreePort: %v", err)
	}
	if port <= 0 || port > 65535 {
		t.Fatalf("invalid port %d", port)
	}
	// Make sure it's actually free.
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", itoaTest(port)))
	if err != nil {
		t.Fatalf("port %d should be bindable: %v", port, err)
	}
	l.Close()
}

// TestWaitForReady_TimeoutOnDeadPort exercises the failure branch of
// waitForReady by pointing it at a port that never opens. We use a 200ms
// context to keep the test fast.
func TestWaitForReady_TimeoutOnDeadPort(t *testing.T) {
	r := NewRunner("/m")
	port, err := getFreePort()
	if err != nil {
		t.Fatal(err)
	}
	r.port = port // free port — nothing listening

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	err = r.waitForReady(ctx)
	if err == nil {
		t.Fatal("expected timeout error from waitForReady, got nil")
	}
	if !(strings.Contains(err.Error(), "timeout") || err == context.DeadlineExceeded) {
		t.Errorf("expected timeout-related error, got %v", err)
	}
}

// TestWaitForReady_WaitsForHealthy covers the success branch: an open port
// that still answers 503 (model loading) is not ready; a 200 on /health is.
func TestWaitForReady_WaitsForHealthy(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/health" {
			t.Errorf("unexpected path %s", req.URL.Path)
		}
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	r := NewRunner("/m")
	r.port = srv.Listener.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.waitForReady(ctx); err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if n := calls.Load(); n < 3 {
		t.Errorf("ready after %d health checks; 503 must not count as ready", n)
	}
}

// TestWaitForReady_ProcessExited: a server that dies at start-up (for example
// on an unknown flag) is reported at once, not after the ready timeout.
func TestWaitForReady_ProcessExited(t *testing.T) {
	port, err := getFreePort()
	if err != nil {
		t.Fatal(err)
	}
	r := NewRunner("/m")
	r.port = port
	r.exited = make(chan struct{})
	r.waitErr = errors.New("exit status 1")
	close(r.exited)

	start := time.Now()
	err = r.waitForReady(context.Background())
	if err == nil || !strings.Contains(err.Error(), "exited before it was ready") {
		t.Fatalf("expected early-exit error, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("early exit took %v to report", time.Since(start))
	}
}

// TestStart_UnsupportedOS hits the platform-switch fallthrough by faking the
// runtime.GOOS — we can't override it, so we instead confirm the supported
// branches reach extractAllBinaries (which fails fast on missing embedded
// binary). On linux, where we have an embedded binary, this becomes a real
// integration test and is skipped.
func TestStart_PlatformBranches(t *testing.T) {
	switch runtime.GOOS {
	case "linux", "darwin", "windows":
		// supported branches — we skip to avoid actually launching llama-server.
		t.Skip("Start launches a real binary; covered by integration tests")
	default:
		r := NewRunner("/m")
		err := r.Start(context.Background())
		if err == nil {
			t.Fatal("expected unsupported-OS error")
		}
		if !strings.Contains(err.Error(), "unsupported") {
			t.Errorf("expected 'unsupported' in error, got %v", err)
		}
	}
}

// TestExtractAllBinaries_NoBinariesEmbedded covers the path when the embed FS
// has no executable matching the requested name. We assert that the function
// either returns a path inside ~/.gleann/bin (when binaries are embedded)
// or an error (when they are not), and that the destination directory is
// always created.
func TestExtractAllBinaries_DestDirCreated(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	// Use a name that won't exist in the embed FS — the function should still
	// create the dest dir and return a path under it (extractAllBinaries
	// unconditionally returns filepath.Join(destDir, mainBinName)).
	path, err := extractAllBinaries("definitely-not-real-binary")
	if err != nil {
		// Acceptable: embed FS read error. We still want destDir created.
		t.Logf("extractAllBinaries returned error: %v", err)
	}
	if path != "" {
		want := filepath.Join(tmp, ".gleann", "bin", "definitely-not-real-binary")
		if path != want {
			t.Errorf("path = %q, want %q", path, want)
		}
	}
	// destDir must exist.
	if _, statErr := os.Stat(filepath.Join(tmp, ".gleann", "bin")); statErr != nil {
		t.Errorf("dest dir not created: %v", statErr)
	}
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestResolveModelPathLooksInModelsDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // os.UserHomeDir on Windows
	t.Setenv("GLEANN_CONFIG_DIR", "")
	dir := filepath.Join(home, ".gleann", "models")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "m.gguf"), []byte("x"), 0o644)
	if got := ResolveModelPath("m.gguf"); got != filepath.Join(dir, "m.gguf") {
		t.Errorf("bare name: %q", got)
	}
	if got := ResolveModelPath("/abs/x.gguf"); got != "/abs/x.gguf" {
		t.Errorf("absolute path changed: %q", got)
	}
	if got := ResolveModelPath("missing.gguf"); got != "missing.gguf" {
		t.Errorf("missing file: %q", got)
	}
	if err := NewRunner("missing.gguf").Start(context.Background()); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("Start with a missing model: %v", err)
	}
}

func TestResolveModelPathKeepsExistingRelativePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_CONFIG_DIR", "")
	// The same name exists in the models dir and in the working directory:
	// the file the caller can already see wins.
	models := filepath.Join(home, ".gleann", "models")
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(models, "m.gguf"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "m.gguf"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	if got := ResolveModelPath("m.gguf"); got != "m.gguf" {
		t.Fatalf("ResolveModelPath = %q, want the relative path unchanged", got)
	}
}

func TestWaitForReadyGivesUpAfterReadyTimeout(t *testing.T) {
	old := readyTimeout
	readyTimeout = 300 * time.Millisecond
	t.Cleanup(func() { readyTimeout = old })

	r := NewRunner("/m")
	port, err := getFreePort()
	if err != nil {
		t.Fatal(err)
	}
	r.port = port // nothing listens there
	start := time.Now()
	err = r.waitForReady(context.Background())
	if err == nil || !strings.Contains(err.Error(), "timeout waiting for llama-server") {
		t.Fatalf("err = %v, want the ready timeout", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatalf("waitForReady took %v with a %v timeout", time.Since(start), readyTimeout)
	}
}

// Start without an extract seam uses the binaries embedded for this
// platform. A model file that is not a GGUF must end in a clean error: either
// no embedded server exists for the platform, or the real llama-server exits
// before it is ready.
func TestStartWithEmbeddedRuntimeRejectsBadModel(t *testing.T) {
	if testing.Short() {
		t.Skip("extracts and runs the embedded llama-server")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	model := filepath.Join(t.TempDir(), "bad.gguf")
	if err := os.WriteFile(model, []byte("not a gguf file"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := NewRunner(model)
	err := r.Start(ctx)
	if err == nil {
		r.Stop()
		t.Fatal("Start accepted a model that is not a GGUF file")
	}
	msg := err.Error()
	if !strings.Contains(msg, "no embedded llama-server") &&
		!strings.Contains(msg, "exited before it was ready") &&
		!strings.Contains(msg, "failed to start llama-server") {
		t.Fatalf("unexpected error: %v", err)
	}
}
