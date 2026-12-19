package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/server"
	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestApplySavedConfigPreservesRAGQueryBiasedWindowAndBuildFlags(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o700); err != nil {
		t.Fatal(err)
	}

	rag := gleann.DefaultRAGConfig()
	rag.Rerank.QueryBiasedWindow = true
	rag.Ingestion.EnrichDocContext = false
	rag.Ingestion.ChunkSize = 900
	rag.Ingestion.ChunkOverlap = 120
	saved := tui.OnboardResult{
		Completed:     true,
		RerankEnabled: true,
		RAG:           &rag,
	}
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	args := []string{"--enrich-doc-context", "--chunk-size", "400", "--chunk-overlap", "25"}
	cfg := getConfig(args)
	applySavedConfig(&cfg, args)

	if !cfg.SearchConfig.UseReranker {
		t.Error("expected UseReranker=true from flat rerank_enabled")
	}
	if !cfg.SearchConfig.RerankerConfig.QueryBiasedWindow {
		t.Error("expected rag.rerank.query_biased_window=true to be preserved alongside flat rerank_enabled")
	}
	if !cfg.ChunkConfig.EnrichDocContext {
		t.Error("expected --enrich-doc-context CLI flag to win over saved rag.ingestion.enrich_doc_context=false")
	}
	if cfg.ChunkConfig.ChunkSize != 400 {
		t.Errorf("ChunkSize = %d, want 400 from --chunk-size", cfg.ChunkConfig.ChunkSize)
	}
	if cfg.ChunkConfig.ChunkOverlap != 25 {
		t.Errorf("ChunkOverlap = %d, want 25 from --chunk-overlap", cfg.ChunkConfig.ChunkOverlap)
	}
}

func TestSettingsPutLiveAppliesRAGConfigToServer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_INDEX_DIR", "")

	cfg := gleann.DefaultConfig()
	cfg.IndexDir = t.TempDir()
	asLoaded := cfg
	srv := server.NewServer(cfg, "127.0.0.1:0", "test")
	h := settingsRegistryFor(srv, nil, asLoaded, nil).Handler(nil)

	r := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"values":{"rag.retrieval.fusion":"convex","rag.graph.context":true}}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings: %d %s", w.Code, w.Body.String())
	}

	got := srv.CurrentConfig()
	if got.SearchConfig.Fusion != gleann.FusionConvex {
		t.Errorf("Fusion = %q, want %q", got.SearchConfig.Fusion, gleann.FusionConvex)
	}
	if !got.SearchConfig.UseGraphContext {
		t.Error("expected live server config UseGraphContext=true after PUT /api/settings")
	}
}
