package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestCLIDualMixedProvidersBuildAndResolve(t *testing.T) {
	e := newCLIEnv(t)
	e.sampleDocs()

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
				"embedding": []float32{0.2, 0.8, 0.1, 0.3},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
	}))
	defer openaiSrv.Close()

	// Build a dual index where code uses Ollama and docs uses OpenAI-compatible server.
	r := e.run(
		"index", "build", "hybridrepo",
		"--docs", e.Docs,
		"--code-provider", "ollama",
		"--code-model", "nomic-embed-text",
		"--doc-provider", "openai",
		"--doc-model", "bilge-embedding-1b",
		"--openai-base-url", openaiSrv.URL+"/v1",
		"--no-report", "--no-agents", "--yes",
	)
	wantExit(t, r, 0)

	codeMeta, err := gleann.GetIndexMeta(e.IndexDir, "hybridrepo-code")
	if err != nil {
		t.Fatalf("hybridrepo-code meta: %v", err)
	}
	if codeMeta.EmbeddingModel != "nomic-embed-text" {
		t.Errorf("hybridrepo-code model = %q, want nomic-embed-text", codeMeta.EmbeddingModel)
	}
	docsMeta, err := gleann.GetIndexMeta(e.IndexDir, "hybridrepo-docs")
	if err != nil {
		t.Fatalf("hybridrepo-docs meta: %v", err)
	}
	if docsMeta.EmbeddingModel != "bilge-embedding-1b" {
		t.Errorf("hybridrepo-docs model = %q, want bilge-embedding-1b", docsMeta.EmbeddingModel)
	}

	mu.Lock()
	gotOpenAI := append([]string(nil), openaiCalls...)
	mu.Unlock()
	if len(gotOpenAI) == 0 || gotOpenAI[0] != "bilge-embedding-1b" {
		t.Fatalf("expected OpenAI server to embed docs with bilge-embedding-1b, got %v", gotOpenAI)
	}

	// Verify defaultEmbedderResolver routes each model to its configured role provider.
	cfg := gleann.DefaultConfig()
	cfg.EmbeddingProvider = "ollama"
	cfg.OllamaHost = e.Ollama.URL
	cfg.OpenAIBaseURL = openaiSrv.URL + "/v1"
	cfg.CodeEmbeddingProvider = "ollama"
	cfg.CodeEmbeddingModel = "nomic-embed-text"
	cfg.DocEmbeddingProvider = "openai"
	cfg.DocEmbeddingModel = "bilge-embedding-1b"

	resolver := defaultEmbedderResolver(cfg)
	docEmb, err := resolver.ResolveEmbedder(context.Background(), "bilge-embedding-1b", 4)
	if err != nil {
		t.Fatalf("Resolve(bilge-embedding-1b): %v", err)
	}
	vec, err := docEmb.ComputeSingle(context.Background(), "test query")
	if err != nil {
		t.Fatalf("docEmb.ComputeSingle: %v", err)
	}
	if len(vec) != 4 {
		t.Fatalf("expected 4-dim vector from OpenAI server, got %d", len(vec))
	}

	// Verify `gleann config set` accepts code_embedding_provider and doc_embedding_provider.
	r = e.run("config", "set", "code_embedding_provider", "bitllm")
	wantExit(t, r, 0)
	r = e.run("config", "set", "doc_embedding_provider", "openai")
	wantExit(t, r, 0)
	saved := tui.LoadSavedConfig()
	if saved == nil || saved.CodeEmbeddingProvider != "bitllm" || saved.DocEmbeddingProvider != "openai" {
		t.Fatalf("saved role providers = %+v", saved)
	}
}
