package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// The web UI page answers its own routes, not files that do not exist.
func TestWebUIFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_A2A_ENABLED", "false")
	mux := NewServer(gleann.Config{IndexDir: t.TempDir()}, "127.0.0.1:0", "test").buildMux()
	for _, c := range []struct {
		path, contentType string
		status            int
	}{
		{"/", "text/html", http.StatusOK},
		{"/memory", "text/html", http.StatusOK},
		{"/index.html", "text/html", http.StatusOK},
		{"/favicon.svg", "image/svg+xml", http.StatusOK},
		{"/robots.txt", "text/plain", http.StatusNotFound},
		{"/config.json", "text/plain", http.StatusNotFound},
		{"/.well-known/agent-card.json", "text/plain", http.StatusNotFound}, // A2A is off
		{"/.well-known/openid-configuration", "text/plain", http.StatusNotFound},
	} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, c.path, nil))
		if ct := w.Header().Get("Content-Type"); w.Code != c.status || !strings.HasPrefix(ct, c.contentType) {
			t.Errorf("GET %s = %d %q, want %d %q", c.path, w.Code, ct, c.status, c.contentType)
		}
	}

	// An image address in an answer must not reach another server.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if p := w.Header().Get("Content-Security-Policy"); !strings.Contains(p, "default-src 'self'") || !strings.Contains(p, "img-src 'self' data: blob:;") {
		t.Errorf("page policy: %q", p)
	}
}
