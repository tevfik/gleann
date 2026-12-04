package gleann

import (
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestFakePluginProcess is not a test: the tests below start the test binary
// as a plugin that only becomes healthy on its second start.
func TestFakePluginProcess(t *testing.T) {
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
	if len(data) < 2 || os.Getenv("GLEANN_FAKE_PLUGIN_NEVER") != "" {
		time.Sleep(time.Minute) // first start: never becomes healthy
		os.Exit(0)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {})
	mux.HandleFunc("/convert", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":"# Second start\n\nIt worked."}`))
	})
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		os.Exit(3)
	}
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

func fakeSecondStartPlugin(t *testing.T) (*Plugin, string) {
	t.Helper()
	if _, err := os.Executable(); err != nil {
		t.Skip("no test binary")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	counter := home + "/starts"
	url := unusedURL(t)
	t.Setenv("GLEANN_FAKE_PLUGIN_ADDR", strings.TrimPrefix(url, "http://"))
	t.Setenv("GLEANN_FAKE_PLUGIN_COUNTER", counter)
	t.Setenv(PluginStartTimeoutEnv, "1500ms")
	return &Plugin{Name: "gleann-plugin-docs", URL: url,
		Command: []string{os.Args[0], "-test.run=^TestFakePluginProcess$"}}, counter
}

// A plugin that is not healthy within the start timeout gets one more start
// when the caller asks for it (an upload); a bulk read does not wait twice.
func TestProcessStructuredRetryStartHealthyOnSecondStart(t *testing.T) {
	requireUnixTools(t)
	p, counter := fakeSecondStartPlugin(t)
	m := &PluginManager{Registry: &PluginRegistry{}}
	defer m.Close()
	res, err := m.ProcessStructuredOpts(p, errTestFile(t), ProcessOptions{RetryStart: true})
	if err != nil {
		t.Fatalf("retry start: %v", err)
	}
	if !strings.Contains(res.Markdown, "Second start") {
		t.Fatalf("markdown = %q", res.Markdown)
	}
	if data, _ := os.ReadFile(counter); len(data) != 2 {
		t.Fatalf("plugin started %d times, want 2", len(data))
	}
}

func TestProcessStructuredWithoutRetryStartFailsOnFirstTimeout(t *testing.T) {
	requireUnixTools(t)
	p, counter := fakeSecondStartPlugin(t)
	m := &PluginManager{Registry: &PluginRegistry{}}
	defer m.Close()
	_, err := m.ProcessStructured(p, errTestFile(t))
	if err == nil || !strings.Contains(err.Error(), "did not become healthy") {
		t.Fatalf("err = %v, want a start timeout", err)
	}
	if data, _ := os.ReadFile(counter); len(data) != 1 {
		t.Fatalf("plugin started %d times, want 1 (no retry)", len(data))
	}
}

// A start that failed is remembered: the next files of the same operation fall
// back at once instead of each waiting the start timeout, and an explicit retry
// (an upload) still starts the plugin again.
func TestFailedStartIsRememberedAndExplicitRetryBypassesIt(t *testing.T) {
	requireUnixTools(t)
	p, counter := fakeSecondStartPlugin(t)
	t.Setenv("GLEANN_FAKE_PLUGIN_NEVER", "1")
	t.Setenv(PluginStartTimeoutEnv, "300ms")
	m := &PluginManager{Registry: &PluginRegistry{}}
	defer m.Close()
	file := errTestFile(t)

	start := time.Now()
	for i := 0; i < 3; i++ {
		_, err := m.ProcessStructured(p, file)
		if !errors.Is(err, ErrPluginUnavailable) {
			t.Fatalf("file %d: err = %v, want unavailable", i, err)
		}
	}
	if el := time.Since(start); el > 1500*time.Millisecond {
		t.Fatalf("3 files took %v: every file waited for the start timeout", el)
	}
	if data, _ := os.ReadFile(counter); len(data) != 1 {
		t.Fatalf("plugin spawned %d times for 3 files, want 1", len(data))
	}

	// The deliberate retry bypasses the memory: one more spawn.
	if _, err := m.ProcessStructuredOpts(p, file, ProcessOptions{RetryStart: true}); !errors.Is(err, ErrPluginUnavailable) {
		t.Fatalf("retry err = %v", err)
	}
	if data, _ := os.ReadFile(counter); len(data) != 2 {
		t.Fatalf("plugin spawned %d times after the retry, want 2", len(data))
	}
}

func TestFailedStartMemoryExpires(t *testing.T) {
	requireUnixTools(t)
	p, counter := fakeSecondStartPlugin(t)
	t.Setenv("GLEANN_FAKE_PLUGIN_NEVER", "1")
	t.Setenv(PluginStartTimeoutEnv, "300ms")
	old := startFailCooldown
	startFailCooldown = time.Millisecond
	defer func() { startFailCooldown = old }()
	m := &PluginManager{Registry: &PluginRegistry{}}
	defer m.Close()
	file := errTestFile(t)
	for i := 0; i < 2; i++ {
		if _, err := m.ProcessStructured(p, file); err == nil {
			t.Fatal("expected a start failure")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if data, _ := os.ReadFile(counter); len(data) != 2 {
		t.Fatalf("plugin spawned %d times, want 2 once the memory expired", len(data))
	}
}
