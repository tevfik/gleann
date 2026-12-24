package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The health check of the Docker images: 0 only when a server answers.
func TestCLIServeCheck(t *testing.T) {
	e := newCLIEnv(t)
	code := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		w.WriteHeader(code)
	}))
	addr := strings.TrimPrefix(srv.URL, "http://")
	port := addr[strings.LastIndex(addr, ":")+1:]
	wantExit(t, e.run("serve", "--check", "--addr", addr), 0)
	wantExit(t, e.run("serve", "--check", "--addr", "0.0.0.0:"+port), 0)
	wantExit(t, e.run("serve", "--check", "--port", port), 0)
	code = http.StatusServiceUnavailable
	wantExit(t, e.run("serve", "--check", "--port", port), 1)
	srv.Close()
	wantExit(t, e.run("serve", "--check", "--port", port), 1)
}
