package gleann

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTreeSearchDeterministic_ZeroLLMCallsAndCrossRefSelection(t *testing.T) {
	var llmCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		llmCalls.Add(1)
		http.Error(w, "LLM must not be called in deterministic mode", http.StatusInternalServerError)
	}))
	defer srv.Close()

	doc := `# Annual Report

## Overview
General corporate overview and history.

## Item 7 Results of Operations
Revenue increased due to cloud adoption. For debt maturity details, see Note 16.

## Note 16 Debt Covenants
Senior notes mature in 2027 with a maximum leverage ratio of 3.5x EBITDA.
`
	stage1 := []SearchResult{
		{
			Text:  "Revenue increased due to cloud adoption. For debt maturity details, see Note 16.",
			Score: 0.90,
			Metadata: map[string]any{
				"source":        "acme_10k.md",
				"section_id":    "s0.1",
				"section_title": "Item 7 Results of Operations",
			},
		},
	}

	chat := NewChat(&stubTreeSearcher{results: stage1}, ChatConfig{
		Provider: LLMOpenAI,
		Model:    "test-model",
		BaseURL:  srv.URL,
	})
	cfg := TreeSearchConfig{
		Mode:                  TreeSearchModeDeterministic,
		MaxCandidateDocs:      2,
		MaxSelectedSections:   2,
		PreserveHybridAnchors: 1,
		LoadDocument: func(context.Context, string) (string, bool) {
			return doc, true
		},
	}

	results, choices, err := chat.TreeSearchSelect(context.Background(), "What are the Note 16 debt covenants for 2027?", cfg)
	if err != nil {
		t.Fatalf("TreeSearchSelect deterministic failed: %v", err)
	}
	if llmCalls.Load() != 0 {
		t.Fatalf("deterministic mode made %d LLM calls, want 0", llmCalls.Load())
	}
	if len(choices) == 0 {
		t.Fatal("expected deterministic section choices")
	}
	foundNote16 := false
	for _, ch := range choices {
		if strings.Contains(ch.Title, "Note 16") {
			foundNote16 = true
		}
	}
	if !foundNote16 {
		t.Fatalf("expected Note 16 selected deterministically, got %+v", choices)
	}
	if results[0].Metadata["retrieval_path"] != "tree_deterministic" {
		t.Errorf("retrieval_path = %v, want tree_deterministic", results[0].Metadata["retrieval_path"])
	}
}

func TestRAGConfigTreeSearchModeValidation(t *testing.T) {
	cfg := DefaultRAGConfig()
	if cfg.Context.TreeSearch.Mode != TreeSearchModeLLM {
		t.Fatalf("default TreeSearch.Mode = %q, want %q", cfg.Context.TreeSearch.Mode, TreeSearchModeLLM)
	}
	cfg.Context.TreeSearch.Mode = "deterministic"
	if got := cfg.Validate().Context.TreeSearch.Mode; got != "deterministic" {
		t.Fatalf("valid deterministic mode changed to %q", got)
	}
	cfg.Context.TreeSearch.Mode = "bogus"
	if got := cfg.Validate().Context.TreeSearch.Mode; got != TreeSearchModeLLM {
		t.Fatalf("invalid mode should fall back to llm, got %q", got)
	}
}
