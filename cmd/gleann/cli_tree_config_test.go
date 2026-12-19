package main

import (
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestUseTreeSearchConfigAndFlags(t *testing.T) {
	base := gleann.Config{}

	if useTreeSearch(nil, base) {
		t.Fatal("default (no flag, no config) must stay off")
	}
	if !useTreeSearch([]string{"--tree-search"}, base) {
		t.Fatal("--tree-search must enable tree search")
	}

	rag := gleann.DefaultRAGConfig()
	rag.Context.TreeSearch.Enabled = true
	rag.Context.TreeSearch.MaxSections = 4
	cfg := gleann.Config{RAG: &rag, IndexDir: "/tmp/idx"}

	if !useTreeSearch(nil, cfg) {
		t.Fatal("rag.context.tree_search.enabled=true must enable tree search")
	}
	if useTreeSearch([]string{"--no-tree-search"}, cfg) {
		t.Fatal("--no-tree-search must override enabled config")
	}
	if useTreeSearch([]string{"--no-tree-search", "--tree-search"}, cfg) {
		t.Fatal("--no-tree-search must win over --tree-search")
	}

	rag.Context.TreeSearch.Enabled = false
	cfg.RAG = &rag
	if useTreeSearch(nil, cfg) {
		t.Fatal("rag.context.tree_search.enabled=false must keep tree search off")
	}
	if !useTreeSearch([]string{"--tree-search"}, cfg) {
		t.Fatal("--tree-search must still enable tree search when config is off")
	}

	ts := treeSearchConfigFor(cfg, []string{"idx-a", "idx-b"})
	if ts.IndexDir != "/tmp/idx" || len(ts.IndexNames) != 2 || ts.MaxSelectedSections != 4 || ts.PreserveHybridAnchors != 3 {
		t.Fatalf("treeSearchConfigFor projection = %+v", ts)
	}
	rag.Context.TreeSearch.HybridAnchors = 0
	cfg.RAG = &rag
	if ts0 := treeSearchConfigFor(cfg, []string{"idx-a"}); ts0.PreserveHybridAnchors != 0 {
		t.Fatalf("explicit HybridAnchors=0 got %d", ts0.PreserveHybridAnchors)
	}
	if def := treeSearchConfigFor(gleann.Config{}, []string{"idx-a"}); def.PreserveHybridAnchors != 3 {
		t.Fatalf("default PreserveHybridAnchors with nil RAG = %d, want 3", def.PreserveHybridAnchors)
	}
}

func TestBuildChatConfigContextMode(t *testing.T) {
	rag := gleann.DefaultRAGConfig()
	rag.Context.Mode = "budget"
	chat := buildChatConfig(nil, gleann.Config{RAG: &rag})
	if chat.ContextMode != "budget" {
		t.Fatalf("config mode = %q, want budget", chat.ContextMode)
	}
	chat = buildChatConfig([]string{"--context-mode", "none"}, gleann.Config{RAG: &rag})
	if chat.ContextMode != "none" {
		t.Fatalf("--context-mode flag = %q, want none", chat.ContextMode)
	}
	rag.Context.Trace = false
	chat = buildChatConfig([]string{"--trace"}, gleann.Config{RAG: &rag})
	if !chat.Trace {
		t.Fatal("--trace must enable ChatConfig.Trace")
	}
}
