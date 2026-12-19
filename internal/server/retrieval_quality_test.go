package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestSearchRetrievalQualityParamsValidation(t *testing.T) {
	_, h, _ := newIndexedServer(t)
	for _, path := range []string{"/api/indexes/idx/search", "/api/search"} {
		for _, wVal := range []float64{-0.1, 0.6} {
			w := postObj(h, path, map[string]any{"query": "q", "doc_prior": true, "doc_prior_weight": wVal})
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "doc_prior_weight must be between 0 and 0.5") {
				t.Errorf("%s doc_prior_weight=%v: status %d %s", path, wVal, w.Code, w.Body.String())
			}
		}
		w := postObj(h, path, map[string]any{"query": "q", "fusion": "bogus"})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "fusion must be rrf or convex") {
			t.Errorf("%s fusion=bogus: status %d %s", path, w.Code, w.Body.String())
		}
		for _, nw := range []int{-1, 4} {
			w := postObj(h, path, map[string]any{"query": "q", "neighbor_window": nw})
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "neighbor_window must be between 0 and 3") {
				t.Errorf("%s neighbor_window=%d: status %d %s", path, nw, w.Code, w.Body.String())
			}
		}

		body := map[string]any{
			"query":            "q",
			"doc_prior":        true,
			"doc_prior_weight": 0.2,
			"fusion":           "convex",
			"adaptive_alpha":   true,
			"neighbor_window":  1,
			"bm25f":            true,
		}
		if path == "/api/search" {
			body["indexes"] = []string{"idx"}
		}
		ok := postObj(h, path, body)
		if ok.Code != http.StatusOK {
			t.Errorf("%s valid retrieval params: status %d %s", path, ok.Code, ok.Body.String())
		}
	}
}

func TestAskRetrievalQualityParamsValidation(t *testing.T) {
	_, h, _ := newIndexedServer(t)
	path := "/api/indexes/idx/ask"

	for _, wVal := range []float64{-0.1, 0.6} {
		w := postObj(h, path, map[string]any{"question": "q", "doc_prior": true, "doc_prior_weight": wVal})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "doc_prior_weight must be between 0 and 0.5") {
			t.Errorf("%s doc_prior_weight=%v: status %d %s", path, wVal, w.Code, w.Body.String())
		}
	}
	for _, aVal := range []float64{-0.1, 1.2} {
		w := postObj(h, path, map[string]any{"question": "q", "hybrid_alpha": aVal})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "hybrid_alpha must be between 0 and 1") {
			t.Errorf("%s hybrid_alpha=%v: status %d %s", path, aVal, w.Code, w.Body.String())
		}
	}
	w := postObj(h, path, map[string]any{"question": "q", "fusion": "bogus"})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "fusion must be rrf or convex") {
		t.Errorf("%s fusion=bogus: status %d %s", path, w.Code, w.Body.String())
	}
	for _, nw := range []int{-1, 4} {
		w := postObj(h, path, map[string]any{"question": "q", "neighbor_window": nw})
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "neighbor_window must be between 0 and 3") {
			t.Errorf("%s neighbor_window=%d: status %d %s", path, nw, w.Code, w.Body.String())
		}
	}

	// Valid overrides must pass request validation (the mock server has no LLM
	// backend, so a downstream 500 is expected after validation succeeds).
	ok := postObj(h, path, map[string]any{
		"question":         "q",
		"hybrid_alpha":     0.5,
		"graph_context":    true,
		"doc_prior":        true,
		"doc_prior_weight": 0.2,
		"fusion":           "convex",
		"adaptive_alpha":   true,
		"bm25f":            true,
		"neighbor_window":  1,
	})
	if ok.Code == http.StatusBadRequest {
		t.Errorf("%s valid retrieval params rejected with 400: %s", path, ok.Body.String())
	}
}
