package indexing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/tevfik/gleann/pkg/gleann"
)

func TestBuildDualMixedProviders(t *testing.T) {
	var (
		mu          sync.Mutex
		ollamaCalls []string
		openaiCalls []string
	)

	// Fake Ollama server: handles /api/embed and /api/embeddings.
	ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
			Input any    `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		ollamaCalls = append(ollamaCalls, req.Model)
		mu.Unlock()

		n := 1
		if list, ok := req.Input.([]any); ok && len(list) > 0 {
			n = len(list)
		}
		embs := make([][]float32, n)
		for i := range embs {
			embs[i] = []float32{0.8, 0.2, 0.1, 0.0}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": embs})
	}))
	defer ollamaSrv.Close()

	// Fake OpenAI-compatible server: handles /v1/embeddings.
	openaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
			Input any    `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		openaiCalls = append(openaiCalls, req.Model)
		mu.Unlock()

		n := 1
		if list, ok := req.Input.([]any); ok && len(list) > 0 {
			n = len(list)
		}
		data := make([]map[string]any, n)
		for i := range data {
			data[i] = map[string]any{
				"object":    "embedding",
				"index":     i,
				"embedding": []float32{0.1, 0.9, 0.0, 0.2},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	}))
	defer openaiSrv.Close()

	docsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(docsDir, "main.go"), []byte("package main\n\nfunc Hello() string { return \"world\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docsDir, "guide.md"), []byte("# Guide\n\nThis document explains mixed embedding providers.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	indexDir := t.TempDir()
	cfg := gleann.DefaultConfig()
	cfg.IndexDir = indexDir
	cfg.Backend = "hnsw"
	cfg.EmbeddingProvider = "ollama"
	cfg.EmbeddingModel = "default-model"
	cfg.OllamaHost = ollamaSrv.URL
	cfg.OpenAIBaseURL = openaiSrv.URL + "/v1"

	res, err := Build(context.Background(), BuildOptions{
		Options: Options{
			Config:               cfg,
			Mode:                 ModeAll,
			NoPlugins:            true,
			NoTracker:            true,
			NoEmbeddingDiskCache: true,
		},
		Name:         "mixed",
		DocsDir:      docsDir,
		CodeProvider: "ollama",
		CodeModel:    "code-ollama-model",
		DocProvider:  "openai",
		DocModel:     "docs-openai-model",
	})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if len(res.Parts) != 2 {
		t.Fatalf("expected 2 build parts, got %d", len(res.Parts))
	}

	codeMeta, err := gleann.GetIndexMeta(indexDir, "mixed-code")
	if err != nil {
		t.Fatalf("GetIndexMeta(mixed-code): %v", err)
	}
	if codeMeta.EmbeddingModel != "code-ollama-model" {
		t.Errorf("mixed-code EmbeddingModel = %q, want code-ollama-model", codeMeta.EmbeddingModel)
	}
	if codeMeta.NumPassages == 0 {
		t.Errorf("mixed-code has 0 passages")
	}

	docsMeta, err := gleann.GetIndexMeta(indexDir, "mixed-docs")
	if err != nil {
		t.Fatalf("GetIndexMeta(mixed-docs): %v", err)
	}
	if docsMeta.EmbeddingModel != "docs-openai-model" {
		t.Errorf("mixed-docs EmbeddingModel = %q, want docs-openai-model", docsMeta.EmbeddingModel)
	}
	if docsMeta.NumPassages == 0 {
		t.Errorf("mixed-docs has 0 passages")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(ollamaCalls) == 0 {
		t.Fatalf("expected Ollama server to be called for code index, got 0 calls")
	}
	for _, m := range ollamaCalls {
		if m != "code-ollama-model" {
			t.Errorf("Ollama server received unexpected model %q", m)
		}
	}
	if len(openaiCalls) == 0 {
		t.Fatalf("expected OpenAI server to be called for docs index, got 0 calls")
	}
	for _, m := range openaiCalls {
		if m != "docs-openai-model" {
			t.Errorf("OpenAI server received unexpected model %q", m)
		}
	}
}

func TestBuildSingleModeRoleProviderOverride(t *testing.T) {
	var (
		mu          sync.Mutex
		openaiCalls []string
	)
	openaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
			Input any    `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		openaiCalls = append(openaiCalls, req.Model)
		mu.Unlock()

		n := 1
		if list, ok := req.Input.([]any); ok && len(list) > 0 {
			n = len(list)
		}
		data := make([]map[string]any, n)
		for i := range data {
			data[i] = map[string]any{
				"object":    "embedding",
				"index":     i,
				"embedding": []float32{0.3, 0.7, 0.1, 0.2},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	}))
	defer openaiSrv.Close()

	docsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(docsDir, "notes.md"), []byte("# Notes\n\nSingle-mode docs override test.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	indexDir := t.TempDir()
	cfg := gleann.DefaultConfig()
	cfg.IndexDir = indexDir
	cfg.Backend = "hnsw"
	// Default provider points to an unreachable Ollama host; DocProvider must override it to openai.
	cfg.EmbeddingProvider = "ollama"
	cfg.OllamaHost = "http://127.0.0.1:1"
	cfg.OpenAIBaseURL = openaiSrv.URL + "/v1"

	_, err := Build(context.Background(), BuildOptions{
		Options: Options{
			Config:               cfg,
			Mode:                 ModeDocs,
			NoPlugins:            true,
			NoTracker:            true,
			NoEmbeddingDiskCache: true,
		},
		Name:        "docs-override",
		DocsDir:     docsDir,
		DocProvider: "openai",
		DocModel:    "bilge-embedding-1b",
	})
	if err != nil {
		t.Fatalf("Build(ModeDocs) failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(openaiCalls) == 0 || openaiCalls[0] != "bilge-embedding-1b" {
		t.Fatalf("expected OpenAI server to be called with bilge-embedding-1b, got %v", openaiCalls)
	}
}
