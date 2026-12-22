package server

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/indexing"
)

// An index may be called "app_graph", and older versions could create one
// called "app.sync-bak": the names of the old graph directory and of the
// rollback copy of an index "app". Deleting "app" must not take them with it.
func TestDeleteIndexKeepsIndexesNamedAfterIt(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	docs := docsUnderRoot(t)
	buildTagged(t, h, "app", "team")
	others := []string{"app_graph", "app.sync-bak"}
	before := map[string]string{}
	for _, n := range others {
		opts := s.buildOptions(n, docs)
		opts.Tags = []string{"other"}
		opts.ReplacesIndex = true // the name is no longer given to new indexes
		if _, err := indexing.Build(context.Background(), opts); err != nil {
			t.Fatalf("build %s: %v", n, err)
		}
		before[n] = treeDigest(t, filepath.Join(cfg.IndexDir, n))
	}
	t.Setenv("GLEANN_TAGS", "team")
	if w := doJSON(h, http.MethodDelete, "/api/indexes/app", "", nil); w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	for _, n := range others {
		if after := treeDigest(t, filepath.Join(cfg.IndexDir, n)); after != before[n] {
			t.Errorf("deleting app changed the index %s", n)
		}
	}
}
