package server

import (
	"encoding/json"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestEffectiveTreeSearchFromConfigAndRequest(t *testing.T) {
	rag := gleann.DefaultRAGConfig()
	rag.Context.TreeSearch.Enabled = true
	rag.Context.TreeSearch.MaxSections = 4
	cfg := gleann.Config{RAG: &rag, IndexDir: "/tmp/idx"}

	var absent askRequest
	if err := json.Unmarshal([]byte(`{"question":"q"}`), &absent); err != nil {
		t.Fatal(err)
	}
	if !effectiveTreeSearch(absent, cfg) {
		t.Fatal("absent tree_search must inherit rag.context.tree_search.enabled=true")
	}
	if effectiveTreeSearch(absent, gleann.Config{}) {
		t.Fatal("absent tree_search with no config must default off")
	}

	var explicitFalse askRequest
	if err := json.Unmarshal([]byte(`{"question":"q","tree_search":false}`), &explicitFalse); err != nil {
		t.Fatal(err)
	}
	if effectiveTreeSearch(explicitFalse, cfg) {
		t.Fatal("explicit tree_search=false must override enabled config")
	}

	var explicitTrue askRequest
	if err := json.Unmarshal([]byte(`{"question":"q","tree_search":true}`), &explicitTrue); err != nil {
		t.Fatal(err)
	}
	rag.Context.TreeSearch.Enabled = false
	cfg.RAG = &rag
	if !effectiveTreeSearch(explicitTrue, cfg) {
		t.Fatal("explicit tree_search=true must override disabled config")
	}

	ts := treeSearchConfigFor(cfg, "idx")
	if ts.IndexDir != "/tmp/idx" || len(ts.IndexNames) != 1 || ts.IndexNames[0] != "idx" || ts.MaxSelectedSections != 4 || ts.PreserveHybridAnchors != 3 {
		t.Fatalf("treeSearchConfigFor projection = %+v", ts)
	}
	rag.Context.TreeSearch.HybridAnchors = 0
	cfg.RAG = &rag
	if ts0 := treeSearchConfigFor(cfg, "idx"); ts0.PreserveHybridAnchors != 0 {
		t.Fatalf("explicit HybridAnchors=0 got %d", ts0.PreserveHybridAnchors)
	}
	if def := treeSearchConfigFor(gleann.Config{}, "idx"); def.MaxSelectedSections != 0 || def.PreserveHybridAnchors != 3 {
		t.Fatalf("no rag config must leave MaxSelectedSections=0 and PreserveHybridAnchors=3, got %+v", def)
	}
	rag.Context.TreeSearch.Mode = gleann.TreeSearchModeDeterministic
	cfg.RAG = &rag
	if ts := treeSearchConfigFor(cfg, "idx"); ts.Mode != gleann.TreeSearchModeDeterministic {
		t.Fatalf("expected deterministic mode projected, got %q", ts.Mode)
	}
}
