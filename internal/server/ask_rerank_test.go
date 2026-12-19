package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestHandleAskRerankParityAndStrictMode(t *testing.T) {
	s, h, _ := newIndexedServer(t)

	// Mock OpenAI chat endpoint.
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": "grounded answer"}}},
		})
	}))
	defer llmSrv.Close()

	// Mock llama.cpp /v1/rerank endpoint that reverses order and counts calls.
	var rerankCalls atomic.Int32
	rerankSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/rerank" {
			rerankCalls.Add(1)
			var req struct {
				Documents []string `json:"documents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			results := make([]map[string]any, len(req.Documents))
			for i := range req.Documents {
				results[i] = map[string]any{
					"index":           len(req.Documents) - 1 - i,
					"relevance_score": float64(len(req.Documents)-i) * 0.1,
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
			return
		}
		http.NotFound(w, r)
	}))
	defer rerankSrv.Close()

	// Configure the server's reranker URL to point to our mock reranker.
	s.config.SearchConfig.RerankerConfig.Provider = gleann.RerankerLlamacpp
	s.config.SearchConfig.RerankerConfig.BaseURL = rerankSrv.URL

	// Test /ask with rerank=true pointing to rerankSrv.
	body := `{"question":"explain the indexed topic","top_k":2,"rerank":true,"rerank_model":"bge-reranker"}`
	w := doJSON(h, "POST", "/api/indexes/idx/ask", body, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /ask with rerank=true: %d %s", w.Code, w.Body.String())
	}
	if rerankCalls.Load() == 0 {
		t.Fatalf("expected /ask with rerank=true to call reranker server, got 0 calls")
	}
	var resp askResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal askResponse: %v", err)
	}
	if len(resp.Sources) > 0 && !resp.Sources[0].Reranked {
		t.Errorf("expected ask sources[0].Reranked == true, got false")
	}

	// Now test strict_rerank=true against a failing reranker server -> must return 500 instead of silently falling back.
	failRerank := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "reranker unavailable", http.StatusServiceUnavailable)
	}))
	defer failRerank.Close()
	s.config.SearchConfig.RerankerConfig.BaseURL = failRerank.URL

	strictBody := `{"question":"explain the indexed topic","top_k":2,"rerank":true,"strict_rerank":true,"rerank_model":"bge-reranker"}`
	wStrict := doJSON(h, "POST", "/api/indexes/idx/ask", strictBody, nil)
	if wStrict.Code != http.StatusInternalServerError || !strings.Contains(wStrict.Body.String(), "strict mode") {
		t.Fatalf("POST /ask with strict_rerank=true and broken reranker: %d %s, want 500 with strict mode", wStrict.Code, wStrict.Body.String())
	}

	// Test /ask with context_budget > 0 returns budget_report from CELF selector.
	budgetBody := `{"question":"explain the indexed topic","top_k":4,"rerank":false,"context_budget":500}`
	wBudget := doJSON(h, "POST", "/api/indexes/idx/ask", budgetBody, nil)
	if wBudget.Code != http.StatusOK {
		t.Fatalf("POST /ask with context_budget=500: %d %s", wBudget.Code, wBudget.Body.String())
	}
	var bResp askResponse
	if err := json.Unmarshal(wBudget.Body.Bytes(), &bResp); err != nil {
		t.Fatalf("unmarshal budget askResponse: %v", err)
	}
	if bResp.BudgetReport == nil || bResp.BudgetReport.TokenBudget != 500 || bResp.BudgetReport.TokensUsed > 500 {
		t.Fatalf("unexpected budget_report: %+v", bResp.BudgetReport)
	}

	// 4. Per-request context_budget must override saved rag.context.token_budget.
	rag := gleann.DefaultRAGConfig()
	rag.Context.TokenBudget = 400
	s.config.RAG = &rag

	wOverride := doJSON(h, "POST", "/api/indexes/idx/ask", `{"question":"explain the indexed topic","top_k":4,"rerank":false,"context_budget":750}`, nil)
	if wOverride.Code != http.StatusOK {
		t.Fatalf("POST /ask override context_budget: %d %s", wOverride.Code, wOverride.Body.String())
	}
	var oResp askResponse
	if err := json.Unmarshal(wOverride.Body.Bytes(), &oResp); err != nil {
		t.Fatalf("unmarshal override askResponse: %v", err)
	}
	if oResp.BudgetReport == nil || oResp.BudgetReport.TokenBudget != 750 {
		t.Fatalf("per-request context_budget should override saved rag.context.token_budget=400, got %+v", oResp.BudgetReport)
	}
}
