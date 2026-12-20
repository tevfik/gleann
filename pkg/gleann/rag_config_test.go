package gleann

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestRAGConfigPartialUnmarshalKeepsDefaults(t *testing.T) {
	var c RAGConfig
	if err := json.Unmarshal([]byte(`{"graph":{"crossref":false},"context":{"token_budget":6000,"preserve_top_m":0}}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.Graph.CrossRef {
		t.Fatal("crossref=false did not override default true")
	}
	if !c.Graph.ParentMerge {
		t.Fatal("unspecified parent_merge lost default true")
	}
	if c.Retrieval.TopK != 10 || c.Context.PreserveTopM != 0 || c.Context.TokenBudget != 6000 {
		t.Fatalf("unexpected merged config: %+v", c)
	}
	if c.Context.TreeSearch.HybridAnchors != 3 {
		t.Fatalf("default tree_search.hybrid_anchors = %d, want 3", c.Context.TreeSearch.HybridAnchors)
	}
	var explicitZero RAGConfig
	if err := json.Unmarshal([]byte(`{"context":{"tree_search":{"hybrid_anchors":0}}}`), &explicitZero); err != nil {
		t.Fatal(err)
	}
	if explicitZero.Context.TreeSearch.HybridAnchors != 0 {
		t.Fatalf("explicit hybrid_anchors=0 got %d", explicitZero.Context.TreeSearch.HybridAnchors)
	}
	explicitZero.Context.TreeSearch.HybridAnchors = -2
	if got := explicitZero.Validate().Context.TreeSearch.HybridAnchors; got != 0 {
		t.Fatalf("negative hybrid_anchors clamped to %d, want 0", got)
	}
}

func TestRAGConfigApplyToProjectsRuntimeFields(t *testing.T) {
	c := DefaultRAGConfig()
	c.Graph.CrossRef = false
	c.Graph.ParentMerge = false
	c.Context.PreserveTopM = 0
	c.Rerank.Enabled = true
	cfg := DefaultConfig()
	c.ApplyTo(&cfg)
	if cfg.SearchConfig.UseReranker != true || cfg.SearchConfig.UseGraphContext != false {
		t.Fatalf("rerank/graph projection failed: %+v", cfg.SearchConfig)
	}
	if !cfg.Pipeline.DisableCrossRef || !cfg.Pipeline.DisableParentMerge || cfg.Pipeline.PreserveTopM == nil || *cfg.Pipeline.PreserveTopM != 0 {
		t.Fatalf("pipeline projection failed: %+v", cfg.Pipeline)
	}
}

func TestRAGContextModeNormalizationAndNone(t *testing.T) {
	c := DefaultRAGConfig()
	if c.Context.Mode != "auto" {
		t.Fatalf("default context mode = %q, want auto", c.Context.Mode)
	}
	c.Context.Mode = "bogus"
	if got := c.Validate().Context.Mode; got != "auto" {
		t.Fatalf("invalid mode normalized to %q, want auto", got)
	}

	chat := &LeannChat{config: ChatConfig{ContextMode: "none", Trace: true}}
	in := []SearchResult{{Text: "keep me as-is"}}
	out := chat.prepareContextResults(context.Background(), in)
	if len(out) != 1 || out[0].Text != "keep me as-is" {
		t.Fatalf("mode=none changed results: %+v", out)
	}
	if tr := chat.LastTrace(); tr == nil || tr.Strategy != "none" {
		t.Fatalf("mode=none trace = %+v", tr)
	}
}

func TestChatFinishTrace(t *testing.T) {
	c := &LeannChat{config: ChatConfig{Trace: true}}
	out := c.finishTrace(
		[]SearchResult{{Text: "query"}},
		[]SearchResult{{Text: "abcdefgh"}, {Text: "ijkl"}},
		"expand",
		time.Now(),
	)
	if len(out) != 2 {
		t.Fatalf("output len=%d", len(out))
	}
	tr := c.LastTrace()
	if tr == nil || tr.Strategy != "expand" || tr.InputResults != 1 || tr.OutputResults != 2 || tr.ContextChars != 12 || tr.ContextTokens != 3 {
		t.Fatalf("unexpected trace: %+v", tr)
	}
}

func TestDefaultRAGConfigOptInDefaultsUnchanged(t *testing.T) {
	c := DefaultRAGConfig()
	if c.Retrieval.Fusion != FusionRRF || c.Retrieval.AdaptiveAlpha || c.Retrieval.DocPrior || c.Retrieval.DocPriorWeight != defaultDocPriorWeight || c.Retrieval.NeighborWindow != 0 || c.Retrieval.BM25F {
		t.Fatalf("unexpected retrieval defaults: %+v", c.Retrieval)
	}
	if c.Rerank.Enabled || c.Rerank.QueryBiasedWindow {
		t.Fatalf("unexpected rerank defaults: %+v", c.Rerank)
	}
	if c.Ingestion.EnrichDocContext {
		t.Fatalf("unexpected ingestion defaults: %+v", c.Ingestion)
	}
	if c.Context.Mode != "auto" || c.Context.TreeSearch.Enabled || c.Context.TreeSearch.Mode != TreeSearchModeLLM || c.Context.TreeSearch.MaxSections != 5 || c.Context.TreeSearch.HybridAnchors != 3 {
		t.Fatalf("unexpected context/tree_search defaults: %+v", c.Context)
	}
	if c.Graph.Context || !c.Graph.ParentMerge || !c.Graph.CrossRef {
		t.Fatalf("unexpected graph defaults: %+v", c.Graph)
	}

	cfg := DefaultConfig()
	c.ApplyTo(&cfg)
	sc := cfg.SearchConfig
	if sc.Fusion != FusionRRF || sc.AdaptiveAlpha || sc.DocPrior || sc.NeighborWindow != 0 || sc.BM25F || sc.UseReranker || sc.RerankerConfig.QueryBiasedWindow || sc.UseGraphContext {
		t.Fatalf("unexpected projected SearchConfig defaults: %+v", sc)
	}
	if cfg.ChunkConfig.EnrichDocContext {
		t.Fatalf("unexpected projected ChunkConfig defaults: %+v", cfg.ChunkConfig)
	}
	if cfg.Pipeline.DisableParentMerge || cfg.Pipeline.DisableCrossRef {
		t.Fatalf("unexpected projected Pipeline defaults: %+v", cfg.Pipeline)
	}
}
