package gleann

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A context that ends while the plugin is being started stops the wait at
// once, stops the process the wait started, and is not remembered as a failed
// start (the next caller may start the plugin again).
func TestEnsurePluginRunningContextStopsTheStartWait(t *testing.T) {
	requireUnixTools(t, "sleep")
	// Starting a plugin writes its log and token under HOME.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(PluginStartTimeoutEnv, "20s")
	m := &PluginManager{Registry: &PluginRegistry{}}
	defer m.Close()
	p := &Plugin{Name: "gleann-plugin-docs", URL: unusedURL(t), Command: []string{"sleep", "30"}}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := m.EnsurePluginRunningContext(ctx, p)
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("the wait lasted %v after the context ended", el)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the context's deadline", err)
	}
	if errors.Is(err, ErrPluginUnavailable) {
		t.Fatalf("a cancelled wait must not look like an unavailable plugin: %v", err)
	}
	m.mu.Lock()
	failed, running := len(m.startFailed), len(m.activeCmds)
	m.mu.Unlock()
	if failed != 0 {
		t.Fatalf("a cancelled start was remembered as a failure")
	}
	if running != 0 {
		t.Fatalf("the process the cancelled wait started is still tracked")
	}
}

// A request to the plugin that is in flight ends with the context, too: the
// plugin sees its connection go away.
func TestProcessStructuredStopsWhenContextEnds(t *testing.T) {
	sawCancel := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		// The server notices a dropped connection only after the body is read.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
			close(sawCancel)
		case <-time.After(30 * time.Second):
			_, _ = w.Write([]byte(`{"markdown":"# Late\n\nToo late."}`))
		}
	}))
	defer srv.Close()
	m := &PluginManager{Registry: &PluginRegistry{}}
	defer m.Close()
	p := &Plugin{Name: "gleann-plugin-docs", URL: srv.URL, Timeout: 60}

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := m.ProcessStructuredOpts(p, errTestFile(t), ProcessOptions{Context: ctx, RetryStart: true})
	if err == nil || ctx.Err() == nil {
		t.Fatalf("err = %v, ctx = %v: want a failure once the context ended", err, ctx.Err())
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("the call lasted %v after the context ended", el)
	}
	waitClosed(t, sawCancel, "the plugin to see the cancelled request")
}

// A start failure is forgotten on request: the settings screen starts the
// plugin at once instead of being refused for the cool-down.
func TestForgetStartFailureLetsTheNextStartRun(t *testing.T) {
	m := &PluginManager{Registry: &PluginRegistry{}}
	p := &Plugin{Name: "gleann-plugin-docs", URL: unusedURL(t)}
	m.mu.Lock()
	m.noteStartFailureLocked(p, errors.New("boom"))
	m.mu.Unlock()
	if err := m.EnsurePluginRunning(p); err == nil || !errors.Is(err, ErrPluginUnavailable) {
		t.Fatalf("within the cool-down: %v", err)
	}
	if err := m.EnsurePluginRunning(p); err == nil || !strings.Contains(err.Error(), "not trying again for now") {
		t.Fatalf("within the cool-down: %v", err)
	}
	m.ForgetStartFailure(p.Name)
	err := m.EnsurePluginRunning(p)
	if err == nil || strings.Contains(err.Error(), "not trying again for now") {
		t.Fatalf("after ForgetStartFailure the start must be tried again (no command here, so it fails differently): %v", err)
	}
}

func countStarts(counter string) int { d, _ := os.ReadFile(counter); return len(d) }

// A caller whose context is already done never starts a process, including one
// that queued on the manager while another start ran and gave up meanwhile.
func TestEnsurePluginRunningContextDoesNotSpawnForACancelledCaller(t *testing.T) {
	requireUnixTools(t, "sh", "sleep")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(PluginStartTimeoutEnv, "1500ms")
	counter := filepath.Join(home, "starts")
	// Spawns are counted where the manager starts the process, not by what the
	// process manages to write before it is stopped.
	var spawns atomic.Int32
	pluginStartedHook = func(*exec.Cmd, <-chan struct{}) { spawns.Add(1) }
	t.Cleanup(func() { pluginStartedHook = nil })
	m := &PluginManager{Registry: &PluginRegistry{}}
	defer m.Close()
	p := &Plugin{Name: "gleann-plugin-docs", URL: unusedURL(t),
		Command: []string{"sh", "-c", "printf x >> " + counter + "; exec sleep 30"}}

	// Already cancelled: no spawn.
	done, cancel := context.WithCancel(context.Background())
	cancel()
	if err := m.EnsurePluginRunningContext(done, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if n := spawns.Load(); n != 0 {
		t.Fatalf("%d spawns for a cancelled caller", n)
	}

	// Queued behind a start that hangs: the first spawns once; the queued ones
	// give up while they wait and must not spawn after it.
	first := make(chan error, 1)
	go func() { first <- m.EnsurePluginRunningContext(context.Background(), p) }()
	for countStarts(counter) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, c := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer c()
			_ = m.EnsurePluginRunningContext(ctx, p)
		}()
	}
	wg.Wait()
	if err := <-first; err == nil {
		t.Fatal("the hanging plugin became healthy")
	}
	if n := spawns.Load(); n != 1 {
		t.Fatalf("%d spawns, want 1 (the queued callers had given up)", n)
	}
}

func TestForgetStartFailureOlderThanKeepsAFreshFailure(t *testing.T) {
	m := &PluginManager{Registry: &PluginRegistry{}}
	p := &Plugin{Name: "gleann-plugin-docs", URL: unusedURL(t)}
	m.mu.Lock()
	m.noteStartFailureLocked(p, errors.New("boom"))
	m.mu.Unlock()
	if m.ForgetStartFailureOlderThan(p.Name, time.Hour) {
		t.Fatal("a fresh failure was forgotten")
	}
	time.Sleep(20 * time.Millisecond)
	if !m.ForgetStartFailureOlderThan(p.Name, 10*time.Millisecond) {
		t.Fatal("an old failure was kept")
	}
	if !m.ForgetStartFailureOlderThan("never-failed", time.Hour) {
		t.Fatal("a plugin without a failure reported one")
	}
}
