package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// GET /api/config never shows the embedding key, and a client that posts the
// redacted answer back keeps the stored key only while its endpoint is the same.
func TestConfigAPIRedactsEmbeddingAPIKey(t *testing.T) {
	isolateHome(t)
	cfg := gleann.DefaultConfig()
	cfg.EmbeddingProvider = "openai"
	cfg.EmbeddingBaseURL = "http://emb.example"
	cfg.EmbeddingAPIKey = "s3cret-key"
	s := &Server{config: cfg, searchers: map[string]*gleann.LeannSearcher{}}

	w := httptest.NewRecorder()
	s.handleGetConfig(w, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if strings.Contains(w.Body.String(), "s3cret-key") {
		t.Fatalf("GET /api/config leaks the embedding key: %s", w.Body.String())
	}
	var got map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got["embedding_api_key"] != gleann.RedactedSecret {
		t.Fatalf("embedding_api_key = %v, want the redaction marker", got["embedding_api_key"])
	}
	if !isSecretKey("embedding_api_key") {
		t.Fatal("embedding_api_key must be treated as a secret in runtime_overrides")
	}

	// Pointing the key at another server drops it instead of sending it there.
	body := `{"embedding_provider":"openai","embedding_base_url":"http://other.example","embedding_api_key":"` + gleann.RedactedSecret + `"}`
	if w := postConfig(s, body); w.Code != http.StatusOK {
		t.Fatalf("POST /api/config: %d %s", w.Code, w.Body.String())
	}
	if k := s.cfg().EmbeddingAPIKey; k != "" {
		t.Fatalf("the stored key followed the endpoint to another server: %q", k)
	}
}

// A change to the embedding server (PUT /api/settings and POST /api/config end
// in ApplyConfig) applies to the very next embedding call: no restart. Like
// openai_base_url, the embedding settings are not protected keys: they do not
// widen what the server may read, and the key is bound to its endpoint above.
func TestApplyConfigRoutesNextEmbeddingToNewServer(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv(gleann.EmbeddingBaseURLEnv, "")
	t.Setenv(gleann.EmbeddingAPIKeyEnv, "")
	var oldHits, newHits atomic.Int32
	mk := func(n *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[1,2]}]}`))
		}))
	}
	oldSrv, newSrv := mk(&oldHits), mk(&newHits)
	defer oldSrv.Close()
	defer newSrv.Close()

	cfg := gleann.DefaultConfig()
	cfg.IndexDir = t.TempDir()
	cfg.EmbeddingProvider = "openai"
	cfg.EmbeddingModel = "m"
	cfg.EmbeddingBaseURL = oldSrv.URL
	s := &Server{config: cfg, searchers: map[string]*gleann.LeannSearcher{}}
	s.ApplyConfig(cfg)
	if _, err := s.getEmbedder().Compute(context.Background(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	next := cfg
	next.EmbeddingBaseURL = newSrv.URL
	s.ApplyConfig(next)
	if _, err := s.getEmbedder().Compute(context.Background(), []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if oldHits.Load() != 1 || newHits.Load() != 1 {
		t.Fatalf("old server %d calls, new server %d calls; want 1 and 1", oldHits.Load(), newHits.Load())
	}
	for _, k := range httpProtectedKeys {
		if strings.HasPrefix(k, "embedding_") {
			t.Fatalf("%s is protected; openai_base_url is not", k)
		}
	}
}

// POST /api/config keeps the embedded llama-server pin.
func TestPostConfigKeepsEmbeddedServerPin(t *testing.T) {
	isolateHome(t)
	t.Setenv(gleann.EmbeddingBaseURLEnv, "http://env-emb.invalid")
	cfg := gleann.DefaultConfig()
	cfg.UseEmbeddedEmbeddingServer("http://127.0.0.1:5555")
	s := &Server{config: cfg, searchers: map[string]*gleann.LeannSearcher{}}
	if w := postConfig(s, `{"top_k":3}`); w.Code != http.StatusOK {
		t.Fatalf("POST: %d %s", w.Code, w.Body.String())
	}
	got := s.cfg()
	if u, _ := got.EmbeddingEndpoint(); !got.EmbeddedEmbedding || u != "http://127.0.0.1:5555" {
		t.Fatalf("pin lost: flag=%v endpoint=%q", got.EmbeddedEmbedding, u)
	}
}
