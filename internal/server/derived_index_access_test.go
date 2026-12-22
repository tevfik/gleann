package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tevfik/gleann/internal/indexing"
	"github.com/tevfik/gleann/pkg/gleann"
)

// writeTaggedMeta puts an index directory that carries tags on disk.
func writeTaggedMeta(t *testing.T, dir, name string, tags ...string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Join(dir, name), 0o755))
	b, _ := json.Marshal(gleann.IndexMeta{Name: name, Tags: tags})
	must(t, os.WriteFile(filepath.Join(dir, name, name+".meta.json"), b, 0o644))
}

// buildTagged builds a real index that carries tags, before GLEANN_TAGS is set.
func buildTagged(t *testing.T, h http.Handler, name string, tags ...string) {
	t.Helper()
	w := postObj(h, "/api/indexes/"+name+"/build", map[string]any{"texts": []string{"theirs"}, "tags": tags})
	if w.Code != http.StatusOK {
		t.Fatalf("build %s: %d %s", name, w.Code, w.Body.String())
	}
}

// docsUnderRoot is a source directory with code and documentation inside
// allowed_roots.
func docsUnderRoot(t *testing.T) string {
	t.Helper()
	docs := t.TempDir()
	t.Setenv("GLEANN_ALLOWED_ROOTS", docs)
	must(t, os.WriteFile(filepath.Join(docs, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(docs, "README.md"), []byte("# Readme\n\nDocs.\n"), 0o644))
	return docs
}

// A dual-model index-path build of "x" writes "x-code" and "x-docs". Under
// GLEANN_TAGS each of them must be the client's to write: otherwise the build
// replaces another tenant's index and adds the client's tag to it.
func TestIndexPathDualModelChecksEveryIndexItWrites(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, h http.Handler, dir string)
		want  int
	}{
		{"code index of another tenant", func(t *testing.T, h http.Handler, dir string) { buildTagged(t, h, "x-code", "other") }, http.StatusForbidden},
		{"docs index of another tenant", func(t *testing.T, h http.Handler, dir string) { buildTagged(t, h, "x-docs", "other") }, http.StatusForbidden},
		{"untagged code index", func(t *testing.T, h http.Handler, dir string) { buildTagged(t, h, "x-code") }, http.StatusForbidden},
		{"unreadable docs index", func(t *testing.T, h http.Handler, dir string) {
			buildTagged(t, h, "x-docs")
			must(t, os.WriteFile(filepath.Join(dir, "x-docs", "x-docs.meta.json"), []byte("{"), 0o644))
		}, http.StatusForbidden},
		{"own indexes", func(t *testing.T, h http.Handler, dir string) {
			buildTagged(t, h, "x-code", "team")
			buildTagged(t, h, "x-docs", "team")
		}, http.StatusOK},
		{"new indexes", func(*testing.T, http.Handler, string) {}, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, h, cfg := newBuildServer(t)
			docs := docsUnderRoot(t)
			tc.setup(t, h, cfg.IndexDir)
			before := treeDigest(t, cfg.IndexDir)
			t.Setenv("GLEANN_TAGS", "team")

			w := postJSON(h, "/api/indexes/x/index-path", fmt.Sprintf(`{"path":%q,"tags":["team"],"code_model":"code-m","doc_model":"doc-m"}`, docs))
			s.bgWG.Wait()
			if w.Code != tc.want {
				t.Errorf("status %d %s, want %d", w.Code, w.Body.String(), tc.want)
			}
			if tc.want == http.StatusForbidden {
				if after := treeDigest(t, cfg.IndexDir); after != before {
					t.Errorf("a refused build changed the index directory:\n%s\nwant\n%s", after, before)
				}
				return
			}
			for _, n := range []string{"x-code", "x-docs"} {
				if m, err := gleann.GetIndexMeta(cfg.IndexDir, n); err != nil || m.SourceDir == "" || !m.HasTag("team") {
					t.Errorf("%s not built: %+v, %v", n, m, err)
				}
			}
		})
	}
}

// With one role model only, the build writes "x" alone: an index of another
// tenant that happens to be called "x-code" is not in the way.
func TestIndexPathSingleModelIgnoresDerivedNames(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	docs := docsUnderRoot(t)
	writeTaggedMeta(t, cfg.IndexDir, "x-code", "other")
	t.Setenv("GLEANN_TAGS", "team")
	w := postJSON(h, "/api/indexes/x/index-path", fmt.Sprintf(`{"path":%q,"tags":["team"],"code_model":"code-m"}`, docs))
	s.bgWG.Wait()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	if m, err := gleann.GetIndexMeta(cfg.IndexDir, "x"); err != nil || !m.HasTag("team") {
		t.Errorf("x not built: %+v, %v", m, err)
	}
}

// The build runs after the response: an index another tenant created in the
// meantime must be found by the check the build makes under the index lock.
func TestIndexPathRechecksAccessWhenTheBuildStarts(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	docs := docsUnderRoot(t)
	buildTagged(t, h, "late", "team")
	t.Setenv("GLEANN_TAGS", "team")
	unlock, err := indexing.LockIndex(context.Background(), cfg.IndexDir, "late")
	must(t, err)
	w := postJSON(h, "/api/indexes/late/index-path", fmt.Sprintf(`{"path":%q,"tags":["team"]}`, docs))
	must(t, gleann.UpdateIndexMeta(cfg.IndexDir, "late", func(m *gleann.IndexMeta) { m.Tags = []string{"other"} }))
	unlock()
	s.bgWG.Wait()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	m, err := gleann.GetIndexMeta(cfg.IndexDir, "late")
	must(t, err)
	if m.HasTag("team") || m.NumPassages != 1 || m.SourceDir != "" {
		t.Errorf("the build wrote into another tenant's index: %+v", m)
	}
}

// A client pinned to one index by X-Gleann-Target may not write others.
func TestIndexPathDualModelHonoursClientTarget(t *testing.T) {
	s, h, cfg := newBuildServer(t)
	docs := docsUnderRoot(t)
	w := doJSON(h, http.MethodPost, "/api/indexes/x/index-path",
		fmt.Sprintf(`{"path":%q,"code_model":"code-m","doc_model":"doc-m"}`, docs), map[string]string{"X-Gleann-Target": "x"})
	s.bgWG.Wait()
	if w.Code != http.StatusForbidden {
		t.Errorf("status %d %s, want 403", w.Code, w.Body.String())
	}
	if _, err := gleann.GetIndexMeta(cfg.IndexDir, "x-code"); err == nil {
		t.Error("x-code was built by a client pinned to x")
	}
}

// newMemoryVectorServer is a full server (memory pool and its vector mirror
// wired) with the index "mine" of the tenant "team".
func newMemoryVectorServer(t *testing.T) (http.Handler, gleann.Config) {
	t.Helper()
	_, _, cfg := newBuildServer(t)
	t.Setenv("GLEANN_MEMORY_DIR", t.TempDir())
	s := NewServer(cfg, ":0", "test")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.Stop(ctx)
	})
	writeTaggedMeta(t, cfg.IndexDir, "mine", "team")
	return s.buildMux(), cfg
}

// Entities injected into "mine" are mirrored into the index
// "mine_memory_vectors". When another tenant owns an index of that name, the
// write must be refused: it would change that index and hand it the content.
func TestMemoryWritesDoNotReachAnotherTenantsVectorIndex(t *testing.T) {
	h, cfg := newMemoryVectorServer(t)
	if w := postJSON(h, "/api/indexes/mine_memory_vectors/build", `{"items":[{"text":"theirs","metadata":{"source":"memory_engine:n1"}}],"tags":["other"]}`); w.Code != http.StatusOK {
		t.Fatalf("build: %d %s", w.Code, w.Body.String())
	}
	foreign := filepath.Join(cfg.IndexDir, "mine_memory_vectors")
	before := treeDigest(t, foreign)
	t.Setenv("GLEANN_TAGS", "team")

	node := `{"nodes":[{"id":"n1","type":"fact","content":"confidential plan"}]}`
	for _, tc := range []routeCase{
		{http.MethodPost, "/api/memory/mine/inject", node},
		{http.MethodDelete, "/api/memory/mine/nodes/n1", ""},
	} {
		if w := doJSON(h, tc.method, tc.path, tc.body, nil); w.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d %s, want 403", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
	w := postJSON(h, "/api/memory/ingest", `{"relationships":[{"from":"a","to":"b","relation":"knows","index":"mine"}]}`)
	if !strings.Contains(w.Body.String(), "access denied") {
		t.Errorf("ingest: %d %s, want the refusal", w.Code, w.Body.String())
	}
	if after := treeDigest(t, foreign); after != before {
		t.Error("a memory write changed another tenant's index")
	}
}

// The mirror index the server creates itself carries no tags and stays usable.
func TestMemoryInjectKeepsUsingItsOwnVectorIndex(t *testing.T) {
	h, cfg := newMemoryVectorServer(t)
	t.Setenv("GLEANN_TAGS", "team")
	for i := 1; i <= 2; i++ {
		body := fmt.Sprintf(`{"nodes":[{"id":"n%d","type":"fact","content":"fact number %d"}]}`, i, i)
		if w := postJSON(h, "/api/memory/mine/inject", body); w.Code != http.StatusOK {
			t.Fatalf("inject %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	m, err := gleann.GetIndexMeta(cfg.IndexDir, "mine_memory_vectors")
	if err != nil || m.NumPassages != 2 {
		t.Errorf("mirror index = %+v, %v, want 2 passages", m, err)
	}
}
