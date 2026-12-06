package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/tevfik/gleann/internal/a2a"
	"github.com/tevfik/gleann/pkg/gleann"
)

// rerankRecorder is a /v1/rerank server that records the longest document it
// was sent and can refuse documents containing a marker.
type rerankRecorder struct {
	*httptest.Server
	mu      sync.Mutex
	calls   int
	longest int
	auth    string // Authorization header of the last request
	status  int    // answer this status with a body naming secret-internal-detail
}

func newRerankRecorder(t *testing.T, refuse string) *rerankRecorder {
	t.Helper()
	rr := &rerankRecorder{}
	rr.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/rerank" && r.URL.Path != "/v2/rerank" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		rr.mu.Lock()
		rr.calls++
		rr.auth = r.Header.Get("Authorization")
		if rr.status != 0 {
			rr.mu.Unlock()
			http.Error(w, "secret-internal-detail", rr.status)
			return
		}
		for _, d := range req.Documents {
			if len(d) > rr.longest {
				rr.longest = len(d)
			}
		}
		rr.mu.Unlock()
		type res struct {
			Index int     `json:"index"`
			Score float64 `json:"relevance_score"`
		}
		var out []res
		for i, d := range req.Documents {
			if refuse != "" && strings.Contains(d, refuse) {
				http.Error(w, `{"error":"input is larger than the context"}`, http.StatusBadRequest)
				return
			}
			out = append(out, res{i, float64(i)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
	}))
	t.Cleanup(rr.Close)
	return rr
}

// asScope posts body to path with the caller's token scope set, as the
// security middleware does.
func asScope(h http.Handler, path string, body any, scope string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	h.ServeHTTP(w, req.WithContext(a2a.WithScope(req.Context(), scope)))
	return w
}

func (rr *rerankRecorder) seen() (calls, longest int) {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	return rr.calls, rr.longest
}

// reranker_config in a search body (base_url, max_doc_chars) reaches the
// reranker of that request.
func TestSearchRerankerConfigInBody(t *testing.T) {
	s, h, _ := newIndexedServer(t)
	rr := newRerankRecorder(t, "")

	body := map[string]any{
		"query": "alpha beta gamma", "top_k": 3, "hybrid_alpha": 0, "rerank": true, "rerank_pool": 20,
		"reranker_config": map[string]any{"base_url": rr.URL + "/", "max_doc_chars": 20},
	}
	w := asScope(h, "/api/indexes/idx/search", body, "admin")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	calls, longest := rr.seen()
	if calls == 0 {
		t.Fatalf("the reranker at reranker_config.base_url was not called: %s", w.Body.String())
	}
	if longest != 20 {
		t.Errorf("longest document sent = %d, want the max_doc_chars cut of 20", longest)
	}

	// -1 sends the whole passage (up to 17*20 characters).
	body["reranker_config"] = map[string]any{"base_url": rr.URL, "max_doc_chars": -1}
	if w := asScope(h, "/api/indexes/idx/search", body, "admin"); w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	if _, longest := rr.seen(); longest <= 20 {
		t.Errorf("max_doc_chars -1 still cut the documents (longest %d)", longest)
	}

	// Not set in the body: the saved config applies.
	s.cfgMu.Lock()
	s.config.SearchConfig.RerankerConfig.BaseURL = rr.URL
	s.config.SearchConfig.RerankerConfig.MaxDocChars = 7
	s.cfgMu.Unlock()
	rr2 := newRerankRecorder(t, "")
	s.cfgMu.Lock()
	s.config.SearchConfig.RerankerConfig.BaseURL = rr2.URL
	s.cfgMu.Unlock()
	delete(body, "reranker_config")
	if w := postObj(h, "/api/indexes/idx/search", body); w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	if calls, longest := rr2.seen(); calls == 0 || longest != 7 {
		t.Errorf("saved config: calls %d, longest %d, want a call with the cut of 7", calls, longest)
	}
}

// The multi-index endpoint takes the same object and now reranks.
func TestMultiSearchRerankerConfigInBody(t *testing.T) {
	_, h, _ := newIndexedServer(t)
	rr := newRerankRecorder(t, "")
	body := map[string]any{
		"query": "alpha beta gamma", "indexes": []string{"idx"}, "top_k": 3, "hybrid_alpha": 0, "rerank": true,
		"reranker_config": map[string]any{"base_url": rr.URL, "max_doc_chars": 12},
	}
	w := asScope(h, "/api/search", body, "admin")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	if calls, longest := rr.seen(); calls == 0 || longest != 12 {
		t.Errorf("calls %d, longest %d, want a call with the cut of 12", calls, longest)
	}
}

func TestSearchRerankerConfigRejectsBadValues(t *testing.T) {
	_, h, _ := newIndexedServer(t)
	for name, rc := range map[string]map[string]any{
		"scheme":   {"base_url": "file:///etc/passwd"},
		"no host":  {"base_url": "http://"},
		"negative": {"max_doc_chars": -5},
	} {
		w := postObj(h, "/api/indexes/idx/search", map[string]any{"query": "alpha beta gamma", "rerank": true, "reranker_config": rc})
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400: %s", name, w.Code, w.Body.String())
		}
	}
}

// A candidate the reranker server refuses is reported in the response's
// warnings with its count; the other candidates are still reranked.
func TestSearchRerankWarningInResponse(t *testing.T) {
	_, h, _ := newIndexedServer(t)
	// The 20-character cut keeps the passages apart only by length; refuse the
	// longest ones by content: "alpha beta gamma alpha beta gamma alpha" appears from passage 3 on.
	rr := newRerankRecorder(t, "gamma alpha beta gamma alpha")
	body := map[string]any{
		"query": "alpha beta gamma", "top_k": 5, "hybrid_alpha": 0, "rerank": true, "rerank_pool": 20,
		"reranker_config": map[string]any{"base_url": rr.URL, "max_doc_chars": -1},
	}
	w := asScope(h, "/api/indexes/idx/search", body, "admin")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Warnings []string `json:"warnings"`
		Results  []struct {
			Reranked bool `json:"reranked"`
		} `json:"results"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Warnings) != 1 || !strings.Contains(resp.Warnings[0], "could not score") || !strings.Contains(resp.Warnings[0], " of 20 ") {
		t.Errorf("warnings = %q, want one line with the count of unscored candidates out of 20", resp.Warnings)
	}
}

// A reranker model the built-in engine cannot load (a bare file name with no
// file in the models directory) is reported in the warnings of every search,
// not only once in the log.
func TestSearchRerankMissingModelWarnsEverySearch(t *testing.T) {
	gleann.RegisterEIFRanker(func(context.Context, string, string, []string) ([]float32, error) {
		return nil, errors.New(`reranker model "nothere.gguf" not found`)
	})
	t.Cleanup(func() { gleann.RegisterEIFRanker(nil) })
	_, h, _ := newIndexedServer(t)
	for i := 0; i < 2; i++ {
		w := postObj(h, "/api/indexes/idx/search", map[string]any{
			"query": "alpha beta gamma", "top_k": 3, "hybrid_alpha": 0, "rerank": true,
			"rerank_model": "nothere.gguf",
		})
		if w.Code != http.StatusOK {
			t.Fatalf("status %d %s", w.Code, w.Body.String())
		}
		var resp struct {
			Warnings []string `json:"warnings"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if len(resp.Warnings) != 1 || !strings.Contains(resp.Warnings[0], "nothere.gguf") || !strings.Contains(resp.Warnings[0], "first-stage order") {
			t.Fatalf("search %d: warnings = %q", i+1, resp.Warnings)
		}
	}
}

// A query-scope token may name a reranker server only when it is the
// configured one; any other URL needs the admin scope. A foreign URL never
// receives a key saved or taken from the environment, and the answer of the
// server is not echoed to the client.
func TestSearchRerankerBaseURLNeedsAdmin(t *testing.T) {
	t.Setenv("COHERE_API_KEY", "sk-cohere-secret")
	s, h, _ := newIndexedServer(t)
	rr := newRerankRecorder(t, "")
	foreign := map[string]any{
		"query": "alpha beta gamma", "top_k": 3, "hybrid_alpha": 0, "rerank": true,
		"reranker_config": map[string]any{"base_url": rr.URL},
	}

	// Query scope, another URL: refused, and nothing is sent there.
	for _, path := range []string{"/api/indexes/idx/search", "/api/search"} {
		body := foreign
		if path == "/api/search" {
			body = map[string]any{"query": "alpha beta gamma", "indexes": []string{"idx"}, "rerank": true,
				"reranker_config": map[string]any{"base_url": rr.URL}}
		}
		if w := asScope(h, path, body, "query"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "admin") {
			t.Errorf("%s with a query token: status %d %s, want 400 naming admin", path, w.Code, w.Body.String())
		}
		if w := asScope(h, path, body, ""); w.Code != http.StatusBadRequest {
			t.Errorf("%s with no scope: status %d, want 400", path, w.Code)
		}
	}
	if calls, _ := rr.seen(); calls != 0 {
		t.Fatalf("the refused request still reached the server (%d calls)", calls)
	}

	// Query scope, the configured URL (spelling differences aside): allowed.
	s.cfgMu.Lock()
	s.config.SearchConfig.RerankerConfig.BaseURL = rr.URL
	s.cfgMu.Unlock()
	foreign["reranker_config"] = map[string]any{"base_url": strings.ToUpper(rr.URL[:4]) + rr.URL[4:] + "/"}
	if w := asScope(h, "/api/indexes/idx/search", foreign, "query"); w.Code != http.StatusOK {
		t.Fatalf("the configured URL with a query token: status %d %s", w.Code, w.Body.String())
	}
	if calls, _ := rr.seen(); calls == 0 {
		t.Error("the configured reranker server was not called")
	}

	// Admin, another URL, with a cohere provider and key configured: the
	// request goes to llamacpp and carries no Authorization header.
	other := newRerankRecorder(t, "")
	s.cfgMu.Lock()
	s.config.SearchConfig.RerankerConfig.Provider = gleann.RerankerCohere
	s.config.SearchConfig.RerankerConfig.APIKey = "sk-saved-secret"
	s.config.SearchConfig.RerankerConfig.BaseURL = rr.URL
	s.cfgMu.Unlock()
	foreign["reranker_config"] = map[string]any{"base_url": other.URL}
	if w := asScope(h, "/api/indexes/idx/search", foreign, "admin"); w.Code != http.StatusOK {
		t.Fatalf("admin override: status %d %s", w.Code, w.Body.String())
	}
	other.mu.Lock()
	calls, auth := other.calls, other.auth
	other.mu.Unlock()
	if calls == 0 || auth != "" {
		t.Errorf("override server: %d calls, Authorization %q, want a call with no key", calls, auth)
	}

	// The configured cohere server still gets its key.
	s.cfgMu.Lock()
	s.config.SearchConfig.RerankerConfig.BaseURL = other.URL
	s.cfgMu.Unlock()
	delete(foreign, "reranker_config")
	_ = asScope(h, "/api/indexes/idx/search", foreign, "query")
	other.mu.Lock()
	auth = other.auth
	other.mu.Unlock()
	if auth != "Bearer sk-saved-secret" {
		t.Errorf("configured server got Authorization %q, want its key", auth)
	}
}

// The server's own error text does not reach the client in the warnings.
func TestSearchRerankWarningHidesServerText(t *testing.T) {
	_, h, _ := newIndexedServer(t)
	rr := newRerankRecorder(t, "")
	rr.status = http.StatusUnauthorized
	w := asScope(h, "/api/indexes/idx/search", map[string]any{
		"query": "alpha beta gamma", "top_k": 3, "hybrid_alpha": 0, "rerank": true,
		"reranker_config": map[string]any{"base_url": rr.URL},
	}, "admin")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret-internal-detail") {
		t.Errorf("the server's text reached the client: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "HTTP 401") || !strings.Contains(w.Body.String(), "first-stage order") {
		t.Errorf("warnings = %s", w.Body.String())
	}
}

// POST /api/search reranks with the saved rerank_enabled setting too, like
// the single-index route.
func TestMultiSearchHonoursSavedRerankSetting(t *testing.T) {
	s, h, _ := newIndexedServer(t)
	rr := newRerankRecorder(t, "")
	s.cfgMu.Lock()
	s.config.SearchConfig.UseReranker = true
	s.config.SearchConfig.RerankerConfig.BaseURL = rr.URL
	s.cfgMu.Unlock()
	w := asScope(h, "/api/search", map[string]any{"query": "alpha beta gamma", "indexes": []string{"idx"}, "hybrid_alpha": 0}, "query")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	if calls, _ := rr.seen(); calls == 0 {
		t.Error("the saved rerank_enabled did not rerank")
	}
}
