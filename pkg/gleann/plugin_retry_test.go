package gleann

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func retryTestFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "doc.pdf")
	if err := os.WriteFile(file, []byte("%PDF-retry"), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

// droppingPlugin serves /health and /convert; the first drops convertDrops
// /convert connections without answering. It records the order of events.
func droppingPlugin(t *testing.T, convertDrops int, healthFailures int) (*Plugin, *[]string, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var events []string
	var drops, healthFails atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			if drops.Load() > 0 && int(healthFails.Add(1)) <= healthFailures {
				http.Error(w, "starting", http.StatusServiceUnavailable)
				return
			}
			mu.Lock()
			events = append(events, "health")
			mu.Unlock()
			_, _ = io.WriteString(w, `{"status":"ok"}`)
		case "/convert":
			f, _, err := r.FormFile("file")
			data := ""
			if err == nil {
				b, _ := io.ReadAll(f)
				data = string(b)
			}
			if int(drops.Add(1)) <= convertDrops {
				mu.Lock()
				events = append(events, "drop")
				mu.Unlock()
				conn, _, _ := w.(http.Hijacker).Hijack()
				conn.Close()
				return
			}
			mu.Lock()
			events = append(events, "convert:"+data)
			mu.Unlock()
			_, _ = io.WriteString(w, `{"markdown":"ok"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return &Plugin{Name: "retry", URL: srv.URL}, &events, &mu
}

func TestProcessStructuredRetriesOnceAfterDroppedConnection(t *testing.T) {
	p, events, mu := droppingPlugin(t, 1, 0)
	m := &PluginManager{Registry: &PluginRegistry{}}
	res, err := m.ProcessStructured(p, retryTestFile(t))
	if err != nil {
		t.Fatalf("ProcessStructured: %v", err)
	}
	if res.Markdown != "ok" {
		t.Errorf("markdown = %q", res.Markdown)
	}
	mu.Lock()
	defer mu.Unlock()
	// The retry replays the whole body and probes /health after the drop.
	var drop, after []string
	seenDrop := false
	for _, e := range *events {
		if e == "drop" {
			seenDrop = true
			drop = append(drop, e)
			continue
		}
		if seenDrop {
			after = append(after, e)
		}
	}
	if len(drop) != 1 || len(after) < 2 || after[0] != "health" || after[len(after)-1] != "convert:%PDF-retry" {
		t.Errorf("events = %v, want drop, health..., convert with the full body", *events)
	}
}

func TestProcessStructuredWaitsForHealthBeforeRetry(t *testing.T) {
	old := pluginRetryPollInterval
	pluginRetryPollInterval = time.Millisecond
	t.Cleanup(func() { pluginRetryPollInterval = old })
	p, events, mu := droppingPlugin(t, 1, 3)
	m := &PluginManager{Registry: &PluginRegistry{}}
	if _, err := m.ProcessStructured(p, retryTestFile(t)); err != nil {
		t.Fatalf("ProcessStructured: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if last := (*events)[len(*events)-1]; !strings.HasPrefix(last, "convert:") {
		t.Errorf("events = %v, want the retried convert last", *events)
	}
}

func TestProcessStructuredSecondFailureIsReturned(t *testing.T) {
	p, events, mu := droppingPlugin(t, 2, 0)
	m := &PluginManager{Registry: &PluginRegistry{}}
	if _, err := m.ProcessStructured(p, retryTestFile(t)); err == nil || !strings.Contains(err.Error(), "plugin request failed") {
		t.Fatalf("err = %v, want plugin request failed", err)
	}
	mu.Lock()
	defer mu.Unlock()
	drops := 0
	for _, e := range *events {
		if e == "drop" {
			drops++
		}
	}
	if drops != 2 {
		t.Errorf("convert attempts = %d, want exactly 2 (one retry)", drops)
	}
}

func TestProcessStructuredNoRetryOnHTTPStatus(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/convert" {
			calls.Add(1)
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer srv.Close()
	m := &PluginManager{Registry: &PluginRegistry{}}
	if _, err := m.ProcessStructured(&Plugin{Name: "s", URL: srv.URL}, retryTestFile(t)); err == nil {
		t.Fatal("want an error for status 500")
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("convert calls = %d, want 1", n)
	}
}

func TestDoRestartRetrySkipsUnreplayableBody(t *testing.T) {
	p, events, mu := droppingPlugin(t, 1, 0)
	m := &PluginManager{Registry: &PluginRegistry{}}
	req, err := http.NewRequest("POST", p.URL+"/convert", io.NopCloser(strings.NewReader("x")))
	if err != nil {
		t.Fatal(err)
	}
	if req.GetBody != nil {
		t.Fatal("test needs a request without GetBody")
	}
	if _, err := m.doRestartRetry(&http.Client{}, req, p); err == nil {
		t.Fatal("want the first failure returned")
	}
	mu.Lock()
	defer mu.Unlock()
	for _, e := range *events {
		if e == "health" {
			t.Errorf("events = %v: an unreplayable request must not be retried", *events)
		}
	}
}

func TestPluginWentAway(t *testing.T) {
	op := func(err error) error { return &net.OpError{Op: "dial", Net: "tcp", Err: err} }
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"canceled", context.Canceled, false},
		{"deadline", context.DeadlineExceeded, false},
		{"other", errors.New("plugin returned status 500"), false},
		{"dns", op(&net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}), false},
		{"unreachable", op(os.NewSyscallError("connect", syscall.ENETUNREACH)), false},
		{"timeout", op(&timeoutErr{}), false},
		{"eof", io.EOF, true},
		{"unexpected eof", io.ErrUnexpectedEOF, true},
		{"refused", op(os.NewSyscallError("connect", syscall.ECONNREFUSED)), true},
		{"reset", op(os.NewSyscallError("read", syscall.ECONNRESET)), true},
		{"wrapped eof", &url.Error{Op: "Post", URL: "http://x", Err: io.EOF}, true},
	}
	if runtime.GOOS == "windows" {
		tests = append(tests,
			struct {
				name string
				err  error
				want bool
			}{"wsa refused", op(os.NewSyscallError("connectex", syscall.Errno(10061))), true},
			struct {
				name string
				err  error
				want bool
			}{"wsa reset", op(os.NewSyscallError("wsarecv", syscall.Errno(10054))), true})
	}
	for _, tc := range tests {
		if got := pluginWentAway(tc.err); got != tc.want {
			t.Errorf("%s: pluginWentAway = %v, want %v", tc.name, got, tc.want)
		}
	}
}

type timeoutErr struct{}

func (*timeoutErr) Error() string   { return "i/o timeout" }
func (*timeoutErr) Timeout() bool   { return true }
func (*timeoutErr) Temporary() bool { return true }

// A plugin that never comes back: the error carries the transport failure and
// the restart error.
func TestDoRestartRetryWrapsRestartError(t *testing.T) {
	p, _, _ := droppingPlugin(t, 1, 0)
	// A dead URL for the health wait: nothing listens there and there is no
	// start command, so the restart fails at once.
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	m := &PluginManager{Registry: &PluginRegistry{}}
	req, _ := http.NewRequest("POST", p.URL+"/convert", strings.NewReader("x"))
	_, err := m.doRestartRetry(&http.Client{}, req, &Plugin{Name: "gone", URL: deadURL})
	if err == nil || !errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "no auto-start command") {
		t.Fatalf("err = %v, want the EOF and the restart error", err)
	}
}

// After Close a retry must not restart the plugin.
func TestDoRestartRetryNotAfterClose(t *testing.T) {
	p, events, mu := droppingPlugin(t, 1, 0)
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	m := &PluginManager{Registry: &PluginRegistry{}}
	m.Close()
	req, _ := http.NewRequest("POST", p.URL+"/convert", strings.NewReader("x"))
	// The plugin is down (nothing answers /health on deadURL).
	_, err := m.doRestartRetry(&http.Client{}, req, &Plugin{Name: "gone", URL: deadURL, Command: []string{"true"}})
	if err == nil || !strings.Contains(err.Error(), "manager is closed") {
		t.Fatalf("err = %v, want a closed-manager error", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, e := range *events {
		if strings.HasPrefix(e, "convert:") {
			t.Errorf("events = %v: no retry after Close", *events)
		}
	}
}

// A process that exited but is not reaped yet still answers Signal(0); the
// restart must not treat it as alive.
func TestEnsurePluginRunningIgnoresExitedProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sleep")
	}
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	done := make(chan struct{})
	close(done) // the reaper reports the process as exited
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	m := &PluginManager{
		Registry:   &PluginRegistry{},
		activeCmds: map[string]*exec.Cmd{"z": cmd},
		exited:     map[*exec.Cmd]chan struct{}{cmd: done},
	}
	err := m.EnsurePluginRunning(&Plugin{Name: "z", URL: deadURL})
	if err == nil || !strings.Contains(err.Error(), "no auto-start command") {
		t.Fatalf("err = %v, want a restart attempt for the exited process", err)
	}
}

func TestDoRestartRetryNoRetryOnClientCancel(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/convert" {
			_, _ = io.Copy(io.Discard, r.Body) // lets the server notice the closed connection
			calls.Add(1)
			close(started)
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/convert", strings.NewReader("x"))
	go func() { <-started; cancel() }()
	m := &PluginManager{Registry: &PluginRegistry{}}
	if _, err := m.doRestartRetry(&http.Client{}, req, &Plugin{Name: "c", URL: srv.URL}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("convert calls = %d, want 1", n)
	}
}

// busyPlugin converts at most slots files at a time and answers 429 to others.
func busyPlugin(t *testing.T, slots int) (p *Plugin, refused *atomic.Int32) {
	t.Helper()
	refused = new(atomic.Int32)
	running := make(chan struct{}, slots)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/convert" {
			_, _ = io.WriteString(w, `{"status":"ok"}`)
			return
		}
		select {
		case running <- struct{}{}:
			defer func() { <-running }()
		default:
			refused.Add(1)
			w.Header().Set("Retry-After", "1")
			http.Error(w, `{"error":"too many conversions"}`, http.StatusTooManyRequests)
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		b, _ := io.ReadAll(f)
		time.Sleep(5 * time.Millisecond)
		_, _ = fmt.Fprintf(w, `{"markdown":%q,"nodes":[]}`, b)
	}))
	t.Cleanup(srv.Close)
	return &Plugin{Name: "busy", URL: srv.URL}, refused
}

func TestProcessStructuredWaitsForBusyPlugin(t *testing.T) {
	p, refused := busyPlugin(t, 2)
	m, file := &PluginManager{Registry: &PluginRegistry{}}, retryTestFile(t)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			r, err := m.ProcessStructuredOpts(p, file, ProcessOptions{WaitBusy: true})
			if err != nil || r.Markdown != "%PDF-retry" {
				t.Errorf("result %+v, %v", r, err)
			}
		})
	}
	wg.Wait()
	if refused.Load() == 0 {
		t.Error("the plugin refused nothing: the test shows nothing")
	}
}

func TestProcessStructuredBusyPlugin(t *testing.T) {
	p, refused := busyPlugin(t, 0) // never free
	m, file := &PluginManager{Registry: &PluginRegistry{}}, retryTestFile(t)
	// An upload is told at once.
	var se *PluginStatusError
	if _, err := m.ProcessStructured(p, file); !errors.As(err, &se) || se.StatusCode != http.StatusTooManyRequests || se.RetryAfter != "1" {
		t.Errorf("err = %v, want the 429", err)
	}
	if refused.Load() != 1 {
		t.Errorf("asked %d times, want once", refused.Load())
	}
	// A cancelled read stops waiting, and nobody waits longer than the plugin's timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := m.ProcessStructuredOpts(p, file, ProcessOptions{Context: ctx, WaitBusy: true}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the deadline", err)
	}
	p.Timeout = 1
	se = nil
	if _, err := m.ProcessStructuredOpts(p, file, ProcessOptions{WaitBusy: true}); !errors.As(err, &se) || se.StatusCode != http.StatusTooManyRequests {
		t.Errorf("err = %v, want the 429 in the end", err)
	}
}
