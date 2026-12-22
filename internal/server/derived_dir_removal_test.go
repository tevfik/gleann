package server

import (
	"net/http"
	"path/filepath"
	"testing"
)

// "app_graph" and "app.sync-bak" are valid index names, and also the names of
// the old graph directory and of the rollback copy of an index "app". Deleting
// "app" must not take another index with it.
func TestDeleteIndexKeepsIndexesNamedAfterIt(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	buildTagged(t, h, "app", "team")
	others := []string{"app_graph", "app.sync-bak"}
	before := map[string]string{}
	for _, n := range others {
		buildTagged(t, h, n, "other")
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
