package modelcatalog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A server that keeps the connection open without sending anything must not
// block a download forever.
func TestDownloadEndsWhenServerStalls(t *testing.T) {
	isolate(t)
	defer func(d time.Duration) { stallTimeout = d }(stallTimeout)
	stallTimeout = 200 * time.Millisecond
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		// Slower than the timeout in total, but never silent for that long.
		for range 5 {
			_, _ = w.Write([]byte("0123456789"))
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
		}
		<-release
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var got int64
	err := Download(ctx, Entry{Name: "m", File: "m.gguf", URL: srv.URL, Bytes: 100}, func(done, _ int64) { got = done })
	if err == nil || !strings.Contains(err.Error(), "stopped sending data") {
		t.Errorf("err = %v", err)
	}
	if got == 0 {
		t.Error("no data arrived before the stall")
	}
	if left, _ := filepath.Glob(filepath.Join(Dir(), "*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

// The partial files of a killed gleann are deleted by the next download; those
// another process is writing are not.
func TestDownloadRemovesStaleParts(t *testing.T) {
	isolate(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("model")) }))
	defer srv.Close()
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * stalePartAge)
	stale := []string{"a.gguf.123.part", "a.gguf.123.part.pooler", "a.gguf.77.1.part"}
	keep := []string{"b.gguf.456.part", "own.gguf"}
	for _, f := range append(append([]string{}, stale...), keep...) {
		if err := os.WriteFile(filepath.Join(Dir(), f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if f != "b.gguf.456.part" {
			if err := os.Chtimes(filepath.Join(Dir(), f), old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := Download(context.Background(), Entry{Name: "m", File: "m.gguf", URL: srv.URL}, nil); err != nil {
		t.Fatal(err)
	}
	for _, f := range stale {
		if _, err := os.Stat(filepath.Join(Dir(), f)); !os.IsNotExist(err) {
			t.Errorf("%s was not removed", f)
		}
	}
	for _, f := range keep {
		if _, err := os.Stat(filepath.Join(Dir(), f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
