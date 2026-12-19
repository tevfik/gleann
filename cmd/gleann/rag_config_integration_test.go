package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestRAGConfigFromConfigJSONToRuntime(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_INDEX_DIR", "")
	t.Setenv("OLLAMA_HOST", "")
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	raw := `{
  "rag": {
    "retrieval": {"top_k": 7, "hybrid_alpha": 0.6, "one_per_file": true},
    "graph": {"crossref": false, "parent_merge": false, "context": true},
    "rerank": {"enabled": true, "strict": true, "pool": 33},
    "context": {"mode": "budget", "preserve_top_m": 0, "token_budget": 6000}
  }
}`
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := getConfig(nil)
	applySavedConfig(&cfg, nil)
	if cfg.SearchConfig.TopK != 7 || cfg.SearchConfig.HybridAlpha != 0.6 {
		t.Fatalf("retrieval projection: top_k=%d alpha=%v", cfg.SearchConfig.TopK, cfg.SearchConfig.HybridAlpha)
	}
	if !cfg.SearchConfig.UseReranker || !cfg.SearchConfig.StrictRerank || cfg.SearchConfig.RerankPool != 33 {
		t.Fatalf("rerank projection: %+v", cfg.SearchConfig)
	}
	if !cfg.SearchConfig.OnePerFile || !cfg.SearchConfig.UseGraphContext {
		t.Fatalf("boolean retrieval projection: %+v", cfg.SearchConfig)
	}
	if !cfg.Pipeline.DisableCrossRef || !cfg.Pipeline.DisableParentMerge {
		t.Fatalf("pipeline disable flags: %+v", cfg.Pipeline)
	}
	if cfg.Pipeline.PreserveTopM == nil || *cfg.Pipeline.PreserveTopM != 0 {
		t.Fatalf("preserve_top_m projection: %+v", cfg.Pipeline)
	}
	chat := buildChatConfig(nil, cfg)
	if !chat.DisableCrossRef || !chat.DisableParentMerge || chat.PreserveTopM != 0 || chat.ContextBudget != 6000 || chat.ContextMode != "budget" {
		t.Fatalf("chat projection: %+v", chat)
	}
	if cfg.RAG == nil || cfg.RAG.Graph.CrossRef || cfg.RAG.Graph.ParentMerge {
		t.Fatalf("raw RAG config was not preserved: %+v", cfg.RAG)
	}
	_ = gleann.DefaultRAGConfig()
}

func TestRAGConfigSetDottedKeys(t *testing.T) {
	var saved tui.OnboardResult
	if _, err := applyConfigSet(&saved, "rag.context.token_budget", "6000"); err != nil {
		t.Fatal(err)
	}
	if _, err := applyConfigSet(&saved, "rag.graph.crossref", "false"); err != nil {
		t.Fatal(err)
	}
	if _, err := applyConfigSet(&saved, "rag.retrieval.top_k", "20"); err != nil {
		t.Fatal(err)
	}
	if saved.RAG == nil || saved.RAG.Context.TokenBudget != 6000 || saved.RAG.Graph.CrossRef || saved.RAG.Retrieval.TopK != 20 {
		t.Fatalf("dotted config set: %+v", saved.RAG)
	}
	if _, err := applyConfigSet(&saved, "rag.graph.unknown_key", "1"); err == nil {
		t.Fatal("unknown nested key must be rejected")
	}
	if _, err := applyConfigSet(&saved, "rag.ingestion.semantic_headings", "false"); err != nil {
		t.Fatalf("semantic_headings must be settable: %v", err)
	}
	if saved.RAG.Ingestion.SemanticHeadings {
		t.Fatal("semantic_headings=false was not persisted")
	}
	// Removed no-op keys (were accepted but never consumed) must be rejected.
	for _, key := range []string{
		"rag.retrieval.candidate_k",
		"rag.graph.expansion",
		"rag.graph.expansion_hops",
		"rag.graph.expansion_limit",
		"rag.context.celf.tokenizer",
		"rag.ingestion.page_markers",
		"rag.ingestion.table_aware",
		"rag.ingestion.extractive_summary",
	} {
		if _, err := applyConfigSet(&saved, key, "1"); err == nil {
			t.Errorf("removed no-op key %s must be rejected", key)
		}
	}
}
