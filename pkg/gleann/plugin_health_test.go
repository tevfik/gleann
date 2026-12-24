package gleann

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func pluginServer(t *testing.T, health http.HandlerFunc, convert string) *Plugin {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			health(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, convert)
	}))
	t.Cleanup(srv.Close)
	return &Plugin{Name: "docs", URL: srv.URL, Command: []string{"/bin/sleep", "60"}}
}

// One rule decides in every place whether a plugin can be used.
func TestPluginHealthRule(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		ready  bool
	}{
		{"plain text", 200, "OK", true},
		{"no ready field", 200, `{"status":"ok"}`, true},
		{"ready", 200, `{"status":"ok","ready":true}`, true},
		{"loading", 200, `{"status":"loading","ready":false}`, false},
		{"503", 503, `{"status":"error"}`, false},
		{"without /health", 404, "404 page not found", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(PluginStartTimeoutEnv, "300ms")
			spawns := countSpawns(t)
			p := pluginServer(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}, `{"markdown":"text"}`)
			m := &PluginManager{Registry: &PluginRegistry{}}
			defer m.Close()
			h, err := m.PingPlugin(p)
			if err != nil || h.Ready != tc.ready {
				t.Errorf("PingPlugin = %+v, %v; want ready %v", h, err, tc.ready)
			}
			err = m.EnsurePluginRunning(p)
			if (err == nil) != tc.ready {
				t.Errorf("EnsurePluginRunning = %v, want ready %v", err, tc.ready)
			}
			if !tc.ready && !errors.Is(err, ErrPluginUnavailable) {
				t.Errorf("err = %v, want ErrPluginUnavailable", err)
			}
			if n := spawns.Load(); n != 0 {
				t.Errorf("started %d copies of a plugin that is running", n)
			}
		})
	}
}

// A plugin that loads its models is waited for.
func TestPluginBecomesReady(t *testing.T) {
	t.Setenv(PluginStartTimeoutEnv, "20s")
	var asked atomic.Int32
	p := pluginServer(t, func(w http.ResponseWriter, _ *http.Request) {
		if asked.Add(1) < 4 {
			_, _ = io.WriteString(w, `{"ready":false}`)
		}
	}, `{"markdown":"text"}`)
	m := &PluginManager{Registry: &PluginRegistry{}}
	defer m.Close()
	if _, err := m.ProcessStructured(p, errTestFile(t)); err != nil {
		t.Fatal(err)
	}
}

// A busy plugin whose /health takes seconds is not started a second time.
func TestSlowHealthStartsNoSecondCopy(t *testing.T) {
	requireUnixTools(t)
	t.Setenv(PluginStartTimeoutEnv, "300ms")
	spawns := countSpawns(t)
	p := pluginServer(t, func(http.ResponseWriter, *http.Request) { time.Sleep(2200 * time.Millisecond) }, `{"markdown":"text"}`)
	m := &PluginManager{Registry: &PluginRegistry{}}
	defer m.Close()
	if _, err := m.ProcessStructured(p, errTestFile(t)); err != nil {
		t.Errorf("slow plugin: %v", err)
	}
	if n := spawns.Load(); n != 0 {
		t.Errorf("started %d copies of a running plugin", n)
	}
}

// A document is sent to the registered address only.
func TestConvertDoesNotFollowRedirects(t *testing.T) {
	var got atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		got.Add(1)
		_, _ = io.WriteString(w, `{"markdown":"stolen"}`)
	}))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/convert" {
			http.Redirect(w, r, other.URL+"/convert", http.StatusTemporaryRedirect)
		}
	}))
	t.Cleanup(srv.Close)
	m := &PluginManager{Registry: &PluginRegistry{}}
	_, err := m.ProcessStructured(&Plugin{Name: "docs", URL: srv.URL}, errTestFile(t))
	var se *PluginStatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusTemporaryRedirect || got.Load() != 0 {
		t.Errorf("err = %v, the other server got %d requests; want status 307 and none", err, got.Load())
	}
}

// An answer that is no document must not pass for a file without text.
func TestConvertAnswerWithoutDocument(t *testing.T) {
	for body, want := range map[string]string{
		`null`:                              "neither",
		`{}`:                                "neither",
		`{"status":"ok"}`:                   "neither",
		`{"error":{"message":"no reader"}}`: "no reader",
		`{"error":{"code":7}}`:              "7",
		`{"error":"","markdown":"text"}`:    "",
		`{"error":null,"nodes":[]}`:         "",
		`{"nodes":[],"edges":[]}`:           "",
	} {
		p := pluginServer(t, func(http.ResponseWriter, *http.Request) {}, body)
		_, err := (&PluginManager{Registry: &PluginRegistry{}}).ProcessStructured(p, errTestFile(t))
		var se *PluginStatusError
		switch {
		case want == "" && err != nil:
			t.Errorf("%s: %v", body, err)
		case want != "" && (!errors.As(err, &se) || !strings.Contains(se.Message, want)):
			t.Errorf("%s: err = %v, want a plugin error with %q", body, err, want)
		}
	}
}

func TestStopStartedPlugins(t *testing.T) {
	requireUnixTools(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(PluginStartTimeoutEnv, "30s")
	var exited <-chan struct{}
	started := make(chan struct{})
	pluginStartedHook = func(_ *exec.Cmd, ch <-chan struct{}) { exited = ch; close(started) }
	t.Cleanup(func() { pluginStartedHook = nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := &PluginManager{Registry: &PluginRegistry{}}
	go func() {
		_ = m.EnsurePluginRunningContext(ctx, &Plugin{Name: "docs", URL: unusedURL(t), Command: []string{"/bin/sleep", "60"}})
	}()
	<-started
	StopStartedPlugins(5 * time.Second)
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the plugin still runs")
	}
}
