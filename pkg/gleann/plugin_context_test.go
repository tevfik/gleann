package gleann

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A context that ends while the plugin is being started stops the wait at
// once, stops the process the wait started, and is not remembered as a failed
// start (the next caller may start the plugin again).
func TestEnsurePluginRunningContextStopsTheStartWait(t *testing.T) {
	requireUnixTools(t, "sleep")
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
