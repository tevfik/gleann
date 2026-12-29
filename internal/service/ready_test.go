package service

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// writePID records pid and addr the way Start does.
func writePID(t *testing.T, pid int, addr string) {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"pid": pid, "addr": addr, "started": time.Now().Format(time.RFC3339)})
	if err := os.MkdirAll(filepath.Dir(pidFile()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pidFile(), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// freeAddr returns a loopback address nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func TestWaitReady(t *testing.T) {
	testHome(t)

	// Not answering at first (503), then healthy.
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("probed %s", r.URL.Path)
		}
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	}))
	defer srv.Close()
	writePID(t, os.Getpid(), strings.TrimPrefix(srv.URL, "http://"))
	if ready, err := WaitReady(10 * time.Second); !ready || err != nil {
		t.Errorf("healthy server: ready=%v err=%v", ready, err)
	}
	if calls.Load() != 3 {
		t.Errorf("probed %d times, want 3", calls.Load())
	}

	// Alive but never healthy: not ready, not an error. The server keeps its
	// port: a freed one can be taken by a test that answers 200.
	sick := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer sick.Close()
	writePID(t, os.Getpid(), strings.TrimPrefix(sick.URL, "http://"))
	if ready, err := WaitReady(250 * time.Millisecond); ready || err != nil {
		t.Errorf("unhealthy server: ready=%v err=%v", ready, err)
	}

	// Dead.
	writePID(t, 99999999, freeAddr(t))
	if ready, err := WaitReady(10 * time.Second); ready || !errors.Is(err, ErrExited) {
		t.Errorf("dead server: ready=%v err=%v", ready, err)
	}
}

func TestStart_AddressInUse(t *testing.T) {
	testHome(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	err = Start("gleann-must-not-run", l.Addr().String())
	if err == nil || !strings.Contains(err.Error(), "already listening on") {
		t.Fatalf("want an address-in-use error, got %v", err)
	}
	if _, serr := os.Stat(pidFile()); !os.IsNotExist(serr) {
		t.Error("PID file written although nothing was started")
	}
}

func TestDialAddr(t *testing.T) {
	for in, want := range map[string]string{
		"0.0.0.0:80":   "127.0.0.1:80",
		":80":          "127.0.0.1:80",
		"[::]:80":      "[::1]:80",
		"192.0.2.5:80": "192.0.2.5:80",
		"localhost:80": "localhost:80",
		"nonsense":     "nonsense",
	} {
		if got := dialAddr(in); got != want {
			t.Errorf("dialAddr(%q) = %q, want %q", in, got, want)
		}
	}
}
