package testenv

import (
	"net"
	"strconv"
	"testing"
	"time"
)

func TestUsesDefaultOllamaPort(t *testing.T) {
	for h, want := range map[string]bool{
		"http://localhost:11434": true, "localhost:11434": true, "localhost": true,
		"http://127.0.0.1:1": false, "http://127.0.0.1:33761": false, "[::1]": true, "[::1]:5": false,
	} {
		if got := UsesDefaultOllamaPort(h); got != want {
			t.Errorf("UsesDefaultOllamaPort(%q) = %v, want %v", h, got, want)
		}
	}
}

type recorder struct{ failed bool }

func (r *recorder) Helper()               {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }

func TestAssertPinnedDetectsDefaults(t *testing.T) {
	for host, wantFail := range map[string]bool{"": true, "http://localhost:11434": true, "localhost": true, DeadOllamaHost: false} {
		t.Setenv("OLLAMA_HOST", host)
		r := &recorder{}
		AssertPinned(r)
		if r.failed != wantFail {
			t.Errorf("AssertPinned with OLLAMA_HOST=%q failed=%v, want %v", host, r.failed, wantFail)
		}
	}
	t.Setenv("OLLAMA_HOST", "")
	PinOllamaHost()
	AssertPinned(t)
}

func TestFreeAddrStaysOutOfTheSystemsRange(t *testing.T) {
	for range 50 {
		addr := FreeAddr(t)
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1024 || n >= 32768 {
			t.Fatalf("%s: a server on port 0 could get this port", addr)
		}
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			c.Close()
			t.Fatalf("%s is in use", addr)
		}
	}
}
