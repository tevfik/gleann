package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// The first build of an index stores its passages before it computes vectors.
// When the embedder then fails, what is left must already carry the tags of
// the request: under GLEANN_TAGS an untagged index could be neither seen,
// deleted nor built again by the client that made it.
func TestIndexPathFailedFirstBuildStaysWithItsTenant(t *testing.T) {
	for _, tc := range []struct {
		name, models string
		indexes      []string
	}{
		{"one model", "", []string{"x"}},
		{"code and doc model", `,"code_model":"code-m","doc_model":"doc-m"`, []string{"x-code"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, h, cfg := newBuildServer(t)
			docs := docsUnderRoot(t)
			down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "model not loaded", http.StatusBadRequest)
			}))
			t.Cleanup(down.Close)
			s.config.OllamaHost = down.URL
			t.Setenv("GLEANN_TAGS", "team")

			w := postJSON(h, "/api/indexes/x/index-path", fmt.Sprintf(`{"path":%q,"tags":["team"],"description":"ours","mcp_exposed":false%s}`, docs, tc.models))
			s.bgWG.Wait()
			if w.Code != http.StatusOK {
				t.Fatalf("status %d %s", w.Code, w.Body.String())
			}
			for _, n := range tc.indexes {
				m, err := gleann.GetIndexMeta(cfg.IndexDir, n)
				must(t, err)
				if m.VectorReady {
					t.Fatalf("%s: the build did not fail", n)
				}
				if !slices.Equal(m.Tags, []string{"team"}) || m.Description != "ours" || m.IsMCPExposed() {
					t.Errorf("%s: tags %v, description %q, exposed %v", n, m.Tags, m.Description, m.IsMCPExposed())
				}
				if w := doJSON(h, http.MethodDelete, "/api/indexes/"+n, "", nil); w.Code != http.StatusOK {
					t.Errorf("delete %s: %d %s", n, w.Code, w.Body.String())
				}
			}
		})
	}
}
