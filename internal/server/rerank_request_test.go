package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

// rerankRecorder is a /v1/rerank server that records the longest document it
// was sent and can refuse documents containing a marker.
type rerankRecorder struct {
	*httptest.Server
	mu      sync.Mutex
	calls   int
	longest int
}

func newRerankRecorder(t *testing.T, refuse string) *rerankRecorder {
	t.Helper()
	rr := &rerankRecorder{}
	rr.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/rerank" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Documents []string `json:"documents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		rr.mu.Lock()
		rr.calls++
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
	w := postObj(h, "/api/indexes/idx/search", body)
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
	if w := postObj(h, "/api/indexes/idx/search", body); w.Code != http.StatusOK {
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
	w := postObj(h, "/api/search", body)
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
	w := postObj(h, "/api/indexes/idx/search", body)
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
