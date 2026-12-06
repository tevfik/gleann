package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tevfik/gleann/pkg/gleann"
)

// downEmbedder passes everything to the real embedder until down is set, then
// fails every query like a stopped embedding server.
type downEmbedder struct {
	gleann.EmbeddingComputer
	down atomic.Bool
}

func (e *downEmbedder) ComputeSingle(ctx context.Context, text string) ([]float32, error) {
	if e.down.Load() {
		return nil, errors.New("dial tcp 127.0.0.1:1: connect: connection refused")
	}
	return e.EmbeddingComputer.ComputeSingle(ctx, text)
}

func searchResp(t *testing.T, h http.Handler, query string) searchResponse {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"query": query, "top_k": 3, "hybrid_alpha": 0.5})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/indexes/idx/search", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("search: %d %s", w.Code, w.Body.String())
	}
	var resp searchResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func hasLexicalWarning(r searchResponse) bool {
	for _, w := range r.Warnings {
		if strings.Contains(w, "lexical (BM25) only") {
			return true
		}
	}
	return false
}

// The REST search response carries a warning when this search fell back to
// BM25 because the query embedder is down, in the response of the query that
// trips the breaker and of those during the cool-down, and not after recovery.
func TestSearch_EmbedderDownWarning(t *testing.T) {
	s, h, cfg, emb := newFreshServer(t)
	de := &downEmbedder{EmbeddingComputer: emb}
	// A cached searcher over the switchable embedder and a short cool-down.
	sr := gleann.NewSearcher(cfg, de)
	sr.SetEmbedderCooldown(60 * time.Millisecond)
	if err := sr.Load(context.Background(), "idx"); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.searchers["idx"] = sr
	s.mu.Unlock()

	if r := searchResp(t, h, "cherry tart dessert"); hasLexicalWarning(r) {
		t.Fatalf("a healthy search carries the warning: %v", r.Warnings)
	}

	de.down.Store(true)
	for i, label := range []string{"the query that trips the breaker", "a query during the cool-down"} {
		r := searchResp(t, h, "cherry tart dessert")
		if !hasLexicalWarning(r) || len(r.Results) == 0 {
			t.Fatalf("%s (call %d): want lexical results and the warning, got %+v", label, i, r)
		}
	}

	de.down.Store(false)
	time.Sleep(120 * time.Millisecond) // past the 60 ms cool-down
	if r := searchResp(t, h, "cherry tart dessert"); hasLexicalWarning(r) {
		t.Fatalf("the response after recovery still carries the warning: %v", r.Warnings)
	}
}
