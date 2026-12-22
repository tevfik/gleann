package server

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// indexSources lists the source files whose passages are in the index.
func indexSources(t *testing.T, indexDir, name string) []string {
	t.Helper()
	list, err := gleann.ListStoredPassages(context.Background(), indexDir, name, 100, 0)
	if err != nil {
		return nil // being written
	}
	var out []string
	for _, p := range list {
		if !slices.Contains(out, p.Source) {
			out = append(out, p.Source)
		}
	}
	return out
}

// index-path with auto_watch and both role models builds <name>-code and
// <name>-docs. Both must be watched (and stay so in their metadata), and a
// change must reach only the index whose kind of file it is.
func TestIndexPathDualModelAutoWatchSyncsBothIndexes(t *testing.T) {
	_, _, cfg := newBuildServer(t)
	s := NewServer(cfg, ":0", "test")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.Stop(ctx)
	})
	h := s.buildMux()
	docs := docsUnderRoot(t)

	w := postJSON(h, "/api/indexes/w/index-path", fmt.Sprintf(`{"path":%q,"code_model":"code-m","doc_model":"doc-m","auto_watch":true}`, docs))
	if w.Code != http.StatusOK {
		t.Fatalf("index-path: %d %s", w.Code, w.Body.String())
	}
	names := []string{"w-code", "w-docs"}
	waitUntil(t, "both indexes are watched", func() bool {
		for _, n := range names {
			if m, err := gleann.GetIndexMeta(cfg.IndexDir, n); err != nil || !m.AutoWatch || m.SourceDir == "" {
				return false
			}
		}
		return true
	})
	got := s.getAutoIndexer().WatchedIndexes()
	slices.Sort(got)
	if !slices.Equal(got, names) {
		t.Errorf("watched = %v, want %v", got, names)
	}

	must(t, os.WriteFile(filepath.Join(docs, "extra.go"), []byte("package main\n\nfunc extra() {}\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(docs, "table.csv"), []byte("name,value\nquokka,7\n"), 0o644))
	waitUntil(t, "the changes are synced", func() bool {
		return slices.Contains(indexSources(t, cfg.IndexDir, "w-code"), "extra.go") &&
			slices.Contains(indexSources(t, cfg.IndexDir, "w-docs"), "table.csv")
	})
	if src := indexSources(t, cfg.IndexDir, "w-code"); slices.Contains(src, "table.csv") {
		t.Errorf("w-code holds a document: %v", src)
	}
	if src := indexSources(t, cfg.IndexDir, "w-docs"); slices.Contains(src, "extra.go") {
		t.Errorf("w-docs holds source code: %v", src)
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
