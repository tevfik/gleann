package gleann

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A plugin kept running by a service manager (e.g. a document reader under systemd) is found running, so this
// manager did not start it. When its connection drops under a /convert (the reader crashed on another document),
// the retry waits for the service manager to bring it back instead of starting a copy of its own: the copy would
// take the reader's port and run without the service's environment. Here the plugin's start command could never
// run, so the retry succeeds only by waiting.
func TestProcessRawWaitsForAPluginStartedElsewhere(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldWait, oldPoll := pluginRecoverWait, pluginRetryPollInterval
	pluginRecoverWait, pluginRetryPollInterval = 5*time.Second, 20*time.Millisecond
	t.Cleanup(func() { pluginRecoverWait, pluginRetryPollInterval = oldWait, oldPoll })

	var converts atomic.Int32
	var downUntil atomic.Int64 // unix nanoseconds: /health fails until then (the service manager restarts it)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			if time.Now().UnixNano() < downUntil.Load() {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					conn.Close()
				}
				return
			}
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		case "/convert":
			if converts.Add(1) == 1 {
				downUntil.Store(time.Now().Add(700 * time.Millisecond).UnixNano())
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					conn.Close() // the reader died mid-request
				}
				return
			}
			_, _ = io.WriteString(w, `{"markdown":"# ok","nodes":[{"_type":"Document","path":"a.pdf"}]}`)
		}
	}))
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "a.pdf")
	_ = os.WriteFile(file, []byte("%PDF-fake"), 0o644)
	m := &PluginManager{Registry: &PluginRegistry{}}
	p := &Plugin{Name: "docs", URL: srv.URL, Command: []string{filepath.Join(t.TempDir(), "no-such-plugin")}}
	res, err := m.ProcessStructured(p, file)
	if err != nil || res.Markdown != "# ok" {
		t.Fatalf("after the retry: %+v, %v", res, err)
	}
	if n := converts.Load(); n != 2 {
		t.Fatalf("convert calls %d, want 2", n)
	}
	m.mu.Lock()
	started := m.activeCmds["docs"]
	m.mu.Unlock()
	if started != nil {
		t.Fatal("the retry started a plugin of its own instead of waiting for the running one")
	}
}

// A plugin started elsewhere that does not come back within pluginRecoverWait is then started by the manager, as
// for a plugin it runs itself (here its command cannot run, so the restart error is returned).
func TestProcessRawStartsAPluginStartedElsewhereThatStaysDown(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	oldWait, oldPoll := pluginRecoverWait, pluginRetryPollInterval
	pluginRecoverWait, pluginRetryPollInterval = 300*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { pluginRecoverWait, pluginRetryPollInterval = oldWait, oldPoll })

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/convert" {
			go srv.Close() // the plugin goes away for good
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "a.pdf")
	_ = os.WriteFile(file, []byte("%PDF-fake"), 0o644)
	m := &PluginManager{Registry: &PluginRegistry{}}
	p := &Plugin{Name: "docs", URL: srv.URL, Command: []string{filepath.Join(t.TempDir(), "no-such-plugin")}}
	start := time.Now()
	_, err := m.ProcessStructured(p, file)
	if err == nil {
		t.Fatal("no error for a plugin that never came back")
	}
	if d := time.Since(start); d < pluginRecoverWait {
		t.Fatalf("gave up after %v, before the %v wait for the running plugin", d, pluginRecoverWait)
	}
}

// A conversion that times out is not sent again.
func TestProcessRawDoesNotRetryATimeout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	var converts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		case "/convert":
			converts.Add(1)
			time.Sleep(1500 * time.Millisecond)
		}
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "a.pdf")
	_ = os.WriteFile(file, []byte("%PDF-fake"), 0o644)
	m := &PluginManager{Registry: &PluginRegistry{}}
	if _, err := m.ProcessStructured(&Plugin{Name: "docs", URL: srv.URL, Timeout: 1}, file); err == nil {
		t.Fatal("no error after the timeout")
	}
	if n := converts.Load(); n != 1 {
		t.Fatalf("convert calls %d, want 1", n)
	}
}

// A deadline is a timeout, not a plugin that went away.
func TestPluginWentAwayIsNotATimeout(t *testing.T) {
	if pluginWentAway(os.ErrDeadlineExceeded) {
		t.Fatal("a deadline is a timeout, not a lost connection")
	}
	var ne net.Error = &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}
	if pluginWentAway(ne) {
		t.Fatal("a timed-out read is not a lost connection")
	}
}
