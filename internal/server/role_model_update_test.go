package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/pkg/gleann"
)

// modelLogOllama is a fake Ollama that records the models it embeds with; dim
// is the vector size it returns.
type modelLogOllama struct {
	mu     sync.Mutex
	models []string
	dim    int
}

func (m *modelLogOllama) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string `json:"model"`
		Input any    `json:"input"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	n := 1
	if l, ok := req.Input.([]any); ok {
		n = len(l)
	}
	m.mu.Lock()
	m.models = append(m.models, req.Model)
	dim := m.dim
	m.mu.Unlock()
	embs := make([][]float32, n)
	for i := range embs {
		embs[i] = make([]float32, dim)
		embs[i][i%dim] = 1
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": embs})
}

func (m *modelLogOllama) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.models = nil
}

func (m *modelLogOllama) used() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.models)
	slices.Sort(out)
	return slices.Compact(out)
}

// newRoleModelServer has the general model of newBuildServer, the configured
// code model "code-m", the resolver `gleann serve` installs, and the index
// "src" built by index-path with the code model.
func newRoleModelServer(t *testing.T) (*Server, http.Handler, *modelLogOllama) {
	t.Helper()
	s, h, _ := newBuildServer(t)
	log := &modelLogOllama{dim: 8}
	srv := httptest.NewServer(log)
	t.Cleanup(srv.Close)
	s.config.OllamaHost = srv.URL
	s.config.CodeEmbeddingModel = "code-m"
	s.config.EmbedderResolver = gleann.EmbedderResolverFunc(func(_ context.Context, model string, _ int) (gleann.EmbeddingComputer, error) {
		return embedding.NewComputer(embedding.OptionsFromConfig(s.cfg(), model)), nil
	})
	docs := docsUnderRoot(t)
	w := postJSON(h, "/api/indexes/src/index-path", fmt.Sprintf(`{"path":%q,"code_model":"code-m","doc_model":"code-m"}`, docs))
	s.bgWG.Wait()
	if w.Code != http.StatusOK {
		t.Fatalf("index-path: %d %s", w.Code, w.Body.String())
	}
	log.reset()
	return s, h, log
}

const roleUpdateBody = `{"items":[{"text":"a new passage","metadata":{"source":"new.go"}}],"sources":["new.go"]}`

// An index built with the configured code (or doc) model is updated with that
// model, not refused because the general model is another one.
func TestUpdateAndBuildUseTheConfiguredRoleModel(t *testing.T) {
	s, h, log := newRoleModelServer(t)
	for _, tc := range []struct{ path, body string }{
		{"/api/indexes/src-code/update", roleUpdateBody},
		{"/api/indexes/src-code/build", `{"texts":["replaced"]}`},
	} {
		log.reset()
		if w := postJSON(h, tc.path, tc.body); w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
		if got := log.used(); !slices.Equal(got, []string{"code-m"}) {
			t.Errorf("%s embedded with %v, want code-m alone", tc.path, got)
		}
		m, err := gleann.GetIndexMeta(s.cfg().IndexDir, "src-code")
		must(t, err)
		if m.EmbeddingModel != "code-m" {
			t.Errorf("%s: recorded model = %q, want code-m", tc.path, m.EmbeddingModel)
		}
	}
}

type otherEngine struct{ gleann.EmbeddingComputer }

func (otherEngine) EngineName() string { return "eif" }

// What cannot be shown to be the same model stays refused, with the index
// untouched.
func TestUpdateStillRefusesARealModelMismatch(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(s *Server, log *modelLogOllama)
	}{
		{"model that is no longer configured", func(s *Server, _ *modelLogOllama) { s.config.CodeEmbeddingModel = "code-m2" }},
		{"no way to embed with the recorded model", func(s *Server, _ *modelLogOllama) { s.config.EmbedderResolver = nil }},
		{"same model on an engine of another family", func(s *Server, _ *modelLogOllama) {
			inner := s.config.EmbedderResolver
			s.config.EmbedderResolver = gleann.EmbedderResolverFunc(func(ctx context.Context, model string, d int) (gleann.EmbeddingComputer, error) {
				e, err := inner.ResolveEmbedder(ctx, model, d)
				return otherEngine{e}, err
			})
		}},
		{"vectors of another size", func(_ *Server, log *modelLogOllama) { log.dim = 16 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, h, log := newRoleModelServer(t)
			before := treeDigest(t, s.cfg().IndexDir+"/src-code")
			tc.setup(s, log)
			w := postJSON(h, "/api/indexes/src-code/update", roleUpdateBody)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "model mismatch") {
				t.Errorf("status %d %s, want 400 model mismatch", w.Code, w.Body.String())
			}
			if treeDigest(t, s.cfg().IndexDir+"/src-code") != before {
				t.Error("the refused update changed the index")
			}
		})
	}
}
