package server

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// The files that gleann keeps beside the directory of an index "x" (locks,
// sync state, rollback copy, leftovers of old versions) have the names of
// possible indexes. An index called so would block builds or deletes of "x",
// so none is created, by any route, and nothing is left of the attempt.
func TestNewIndexMayNotTakeTheNameOfACompanionFile(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	docs := docsUnderRoot(t)
	for _, n := range []string{"x.lock", "x.meta.lock", "x.sync-bak", "x.sync.json", "x_graph.wal", "x_graph.shadow", "x_graph_file_hashes.db", "x.LOCK"} {
		for route, body := range map[string]string{
			"build":      `{"texts":["t"]}`,
			"index-path": fmt.Sprintf(`{"path":%q}`, docs),
		} {
			w := postJSON(h, "/api/indexes/"+n+"/"+route, body)
			s.bgWG.Wait()
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid") {
				t.Errorf("%s %s: %d %s, want 400", route, n, w.Code, w.Body.String())
			}
		}
	}
	if left, err := os.ReadDir(cfg.IndexDir); err != nil || len(left) != 0 {
		t.Errorf("refused builds left %v, %v", left, err)
	}
	// Names that only look similar are free.
	for _, n := range []string{"x", "x_graph", "x-code", "lock", "x.locks"} {
		if w := postJSON(h, "/api/indexes/"+n+"/build", `{"texts":["t"]}`); w.Code != http.StatusOK {
			t.Errorf("build %s: %d %s", n, w.Code, w.Body.String())
		}
	}
}

// An index that got such a name from an older version stays usable.
func TestExistingIndexWithACompanionNameStaysUsable(t *testing.T) {
	_, h, cfg := newBuildServer(t)
	buildTagged(t, h, "old")
	const name = "x.rewrite.lock"
	must(t, os.Rename(cfg.IndexDir+"/old", cfg.IndexDir+"/"+name))
	files, err := os.ReadDir(cfg.IndexDir + "/" + name)
	must(t, err)
	for _, f := range files {
		if rest, ok := strings.CutPrefix(f.Name(), "old"); ok {
			must(t, os.Rename(cfg.IndexDir+"/"+name+"/"+f.Name(), cfg.IndexDir+"/"+name+"/"+name+rest))
		}
	}
	must(t, gleann.UpdateIndexMeta(cfg.IndexDir, name, func(m *gleann.IndexMeta) { m.Name = name }))
	for _, tc := range []routeCase{
		{http.MethodPost, "/api/indexes/" + name + "/update", `{"items":[{"text":"more"}]}`},
		{http.MethodPost, "/api/indexes/" + name + "/build", `{"texts":["again"]}`},
		{http.MethodDelete, "/api/indexes/" + name, ""},
	} {
		if w := doJSON(h, tc.method, tc.path, tc.body, nil); w.Code != http.StatusOK {
			t.Errorf("%s %s: %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}
