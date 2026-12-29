package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// A delete stops the watch of its index first and puts it back when it fails,
// over REST and MCP alike.
func TestStopWatchCanBeUndone(t *testing.T) {
	root := resolvedTempDir(t)
	s, h, indexDir := newWatchServer(t)
	t.Setenv("GLEANN_ALLOWED_ROOTS", root)
	writeMeta(t, indexDir, gleann.IndexMeta{Name: "docs"}, 0)
	if w := postJSON(h, "/api/indexes/docs/watch", `{"enable":true,"dir":`+jsonStr(root)+`}`); w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body.String())
	}
	watched := func() string { return s.getAutoIndexer().WatchedDir("docs") }

	restore, err := mcpRuntimeAdapter{s}.StopWatch(context.Background(), "docs")
	if err != nil || watched() != "" {
		t.Fatalf("after StopWatch: %v, still watching %q", err, watched())
	}
	restore()
	if watched() != root {
		t.Errorf("restored watch on %q, want %q", watched(), root)
	}

	// An index nobody watches: nothing to stop and nothing to put back.
	restore, err = s.stopWatch(context.Background(), "other")
	if err != nil {
		t.Fatal(err)
	}
	restore()
	if dir := s.getAutoIndexer().WatchedDir("other"); dir != "" {
		t.Errorf("a watch on %q appeared", dir)
	}
}
