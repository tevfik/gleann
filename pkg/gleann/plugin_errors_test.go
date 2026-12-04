package gleann

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParsePluginStartTimeout(t *testing.T) {
	for _, c := range []struct {
		in   string
		want time.Duration
		ok   bool
	}{
		{"30s", 30 * time.Second, true},
		{"4m", 4 * time.Minute, true},
		{" 1m30s ", 90 * time.Second, true},
		{"500ms", 500 * time.Millisecond, true},
		{"", 0, false},
		{"abc", 0, false},
		{"30", 0, false},
		{"0", 0, false},
		{"0s", 0, false},
		{"-5s", 0, false},
		{"30m", 30 * time.Minute, true},
		{"31m", 31 * time.Minute, true}, // parses; clamped where used
		{"2h", 2 * time.Hour, true},
	} {
		got, err := ParsePluginStartTimeout(c.in)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("ParsePluginStartTimeout(%q) = %v, %v; want %v ok=%v", c.in, got, err, c.want, c.ok)
		}
	}
}

func TestResolvePluginStartTimeout(t *testing.T) {
	for _, c := range []struct {
		name, env, cfg string
		want           time.Duration
	}{
		{"default", "", "", DefaultPluginStartTimeout},
		{"config", "", "4m", 4 * time.Minute},
		{"env", "2m", "", 2 * time.Minute},
		{"env beats config", "2m", "4m", 2 * time.Minute},
		{"invalid env falls to config", "soon", "4m", 4 * time.Minute},
		{"invalid env and config", "soon", "later", DefaultPluginStartTimeout},
		{"zero env", "0", "", DefaultPluginStartTimeout},
		{"negative env", "-1m", "", DefaultPluginStartTimeout},
		{"zero config", "", "0s", DefaultPluginStartTimeout},
		{"negative config", "", "-10s", DefaultPluginStartTimeout},
		{"env above the cap is clamped", "2h", "", 30 * time.Minute},
		{"config above the cap is clamped", "", "45m", 30 * time.Minute},
		{"env above the cap beats config", "31m", "1m", 30 * time.Minute},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(PluginStartTimeoutEnv, c.env)
			if got := ResolvePluginStartTimeout(c.cfg); got != c.want {
				t.Fatalf("env=%q cfg=%q: %v, want %v", c.env, c.cfg, got, c.want)
			}
			m := &PluginManager{}
			m.SetStartTimeout(c.cfg)
			if got := m.StartTimeout(); got != c.want {
				t.Fatalf("manager: env=%q cfg=%q: %v, want %v", c.env, c.cfg, got, c.want)
			}
		})
	}
	if DefaultPluginStartTimeout != 30*time.Second {
		t.Fatalf("default start timeout = %v, want 30s", DefaultPluginStartTimeout)
	}
}

func TestStartTimeoutPackageVariableIsTheFallback(t *testing.T) {
	t.Setenv(PluginStartTimeoutEnv, "")
	old := pluginStartTimeout
	pluginStartTimeout = 123 * time.Millisecond
	defer func() { pluginStartTimeout = old }()
	m := &PluginManager{}
	if got := m.StartTimeout(); got != 123*time.Millisecond {
		t.Fatalf("StartTimeout = %v", got)
	}
}

func errTestFile(t *testing.T) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "doc.pdf")
	if err := os.WriteFile(f, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestProcessStructuredTypedStatusErrors(t *testing.T) {
	for _, c := range []struct {
		name       string
		status     int
		retryAfter string
		body       string
		wantMsg    string
	}{
		{"500 json", 500, "", `{"error":"conversion crashed"}`, "conversion crashed"},
		{"500 text", 500, "", "plain failure\n", "plain failure"},
		{"503 with retry-after", 503, "7", `{"detail":"inference server down"}`, "inference server down"},
		{"422", 422, "", `{"message":"unsupported layout"}`, "unsupported layout"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/health" {
					return
				}
				if c.retryAfter != "" {
					w.Header().Set("Retry-After", c.retryAfter)
				}
				w.WriteHeader(c.status)
				_, _ = w.Write([]byte(c.body))
			}))
			defer srv.Close()
			m := &PluginManager{Registry: &PluginRegistry{}}
			_, err := m.ProcessStructured(&Plugin{Name: "docs", URL: srv.URL}, errTestFile(t))
			var se *PluginStatusError
			if !errors.As(err, &se) {
				t.Fatalf("err = %v (%T), want *PluginStatusError", err, err)
			}
			if errors.Is(err, ErrPluginUnavailable) {
				t.Fatal("an answered error status is not unavailability")
			}
			if se.StatusCode != c.status || se.RetryAfter != c.retryAfter || se.Message != c.wantMsg || se.Plugin != "docs" {
				t.Fatalf("got %+v, want status %d retry %q msg %q", se, c.status, c.retryAfter, c.wantMsg)
			}
			if want := "plugin returned status " + strconv.Itoa(c.status); !strings.Contains(err.Error(), want) {
				t.Fatalf("message %q lost the existing text %q", err, want)
			}
		})
	}
}

func TestProcessStructuredLogicErrorIsStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			_, _ = w.Write([]byte(`{"error":"unsupported layout"}`))
		}
	}))
	defer srv.Close()
	m := &PluginManager{Registry: &PluginRegistry{}}
	_, err := m.ProcessStructured(&Plugin{Name: "docs", URL: srv.URL}, errTestFile(t))
	var se *PluginStatusError
	if !errors.As(err, &se) || se.Message != "unsupported layout" || err.Error() != "plugin logic error: unsupported layout" {
		t.Fatalf("err = %v", err)
	}
}

func TestProcessStructuredUnreachableIsUnavailable(t *testing.T) {
	// Connection refused and no command to start: unavailable.
	m := &PluginManager{Registry: &PluginRegistry{}}
	_, err := m.ProcessStructured(&Plugin{Name: "docs", URL: unusedURL(t)}, errTestFile(t))
	var ue *PluginUnavailableError
	if !errors.Is(err, ErrPluginUnavailable) || !errors.As(err, &ue) || ue.Plugin != "docs" {
		t.Fatalf("err = %v, want a PluginUnavailableError for docs", err)
	}
	var se *PluginStatusError
	if errors.As(err, &se) {
		t.Fatal("unreachable plugin must not be a status error")
	}
}

func TestProcessStructuredCallTimeoutIsUnavailable(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	m := &PluginManager{Registry: &PluginRegistry{}}
	_, err := m.ProcessStructured(&Plugin{Name: "docs", URL: srv.URL, Timeout: 1}, errTestFile(t))
	var ue *PluginUnavailableError
	if !errors.Is(err, ErrPluginUnavailable) || !errors.As(err, &ue) {
		t.Fatalf("err = %v, want unavailable on a timed-out call", err)
	}
	if !strings.Contains(err.Error(), "plugin request failed") {
		t.Fatalf("message lost its prefix: %v", err)
	}
}

func TestStartFailureIsUnavailableAndNamesPluginAndTimeout(t *testing.T) {
	requireUnixTools(t, "sleep")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv(PluginStartTimeoutEnv, "700ms")
	m := &PluginManager{Registry: &PluginRegistry{}}
	err := m.EnsurePluginRunning(&Plugin{Name: "gleann-plugin-docs", URL: unusedURL(t), Command: []string{"sleep", "30"}})
	var ue *PluginUnavailableError
	if !errors.As(err, &ue) || !errors.Is(err, ErrPluginUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if got := ue.Describe(); got != "plugin gleann-plugin-docs did not become healthy after 700ms" {
		t.Fatalf("Describe = %q", got)
	}
	if strings.Contains(ue.Describe(), home) {
		t.Fatal("the client-facing text must not name a local path")
	}
}

// A connection lost while the 200 body streams is unavailability; a body that
// does not parse is the plugin answering wrongly.
func TestProcessStructuredDecodeFailures(t *testing.T) {
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		w.Header().Set("Content-Length", "500")
		_, _ = w.Write([]byte(`{"markdown":"# half`))
		w.(http.Flusher).Flush()
		hj, _ := w.(http.Hijacker)
		conn, _, _ := hj.Hijack()
		conn.Close()
	}))
	defer cut.Close()
	m := &PluginManager{Registry: &PluginRegistry{}}
	if _, err := m.ProcessStructured(&Plugin{Name: "docs", URL: cut.URL}, errTestFile(t)); !errors.Is(err, ErrPluginUnavailable) {
		t.Fatalf("cut body: err = %v, want unavailable", err)
	}
	// A well-delimited but truncated JSON document over a healthy connection
	// is the plugin answering wrongly, not the connection failing.
	trunc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			_, _ = w.Write([]byte(`{"markdown":"# half`))
		}
	}))
	defer trunc.Close()
	_, err := m.ProcessStructured(&Plugin{Name: "docs", URL: trunc.URL}, errTestFile(t))
	var tse *PluginStatusError
	if errors.Is(err, ErrPluginUnavailable) || !errors.As(err, &tse) || tse.StatusCode != http.StatusOK {
		t.Fatalf("truncated body over a healthy connection: err = %v, want a status error (422)", err)
	}
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer empty.Close()
	if _, err := m.ProcessStructured(&Plugin{Name: "docs", URL: empty.URL}, errTestFile(t)); errors.Is(err, ErrPluginUnavailable) || err == nil {
		t.Fatalf("empty body: err = %v, want a status error", err)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			_, _ = w.Write([]byte(`{not json`))
		}
	}))
	defer bad.Close()
	_, err = m.ProcessStructured(&Plugin{Name: "docs", URL: bad.URL}, errTestFile(t))
	var se *PluginStatusError
	if errors.Is(err, ErrPluginUnavailable) || !errors.As(err, &se) || se.StatusCode != http.StatusOK {
		t.Fatalf("malformed body: err = %v, want a status error", err)
	}
}

func TestPluginErrorBodyIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		w.WriteHeader(500)
		_, _ = w.Write([]byte(strings.Repeat("x", 1<<20)))
	}))
	defer srv.Close()
	m := &PluginManager{Registry: &PluginRegistry{}}
	_, err := m.ProcessStructured(&Plugin{Name: "docs", URL: srv.URL}, errTestFile(t))
	if err == nil || len(err.Error()) > maxPluginErrorBody+100 {
		t.Fatalf("error text of %d bytes", len(err.Error()))
	}
}
