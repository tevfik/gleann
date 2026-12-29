package embedding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestNewComputerDefaults(t *testing.T) {
	c := NewComputer(Options{})
	if c.provider != ProviderOllama {
		t.Errorf("expected ollama provider, got %s", c.provider)
	}
	if c.model != "bge-m3" {
		t.Errorf("expected bge-m3 model, got %s", c.model)
	}
	// When Options{} is passed, Provider is empty when BatchSize is evaluated,
	// so the non-Ollama default (100) is used. Provider is set to Ollama after.
	if c.batchSize != 100 {
		t.Errorf("expected batch size 100, got %d", c.batchSize)
	}
}

func TestNewComputerCustom(t *testing.T) {
	c := NewComputer(Options{
		Provider:  ProviderOpenAI,
		Model:     "text-embedding-3-small",
		BaseURL:   "https://custom.api.com",
		APIKey:    "test-key",
		BatchSize: 16,
	})
	if c.provider != ProviderOpenAI {
		t.Errorf("expected openai provider, got %s", c.provider)
	}
	if c.model != "text-embedding-3-small" {
		t.Errorf("expected text-embedding-3-small, got %s", c.model)
	}
	if c.batchSize != 16 {
		t.Errorf("expected batch size 16, got %d", c.batchSize)
	}
}

func TestComputeEmpty(t *testing.T) {
	c := NewComputer(Options{})
	result, err := c.Compute(context.Background(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != nil {
		t.Error("expected nil result for empty input")
	}
}

func TestComputeOllama(t *testing.T) {
	// Mock Ollama server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/embed" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}

		var req ollamaEmbedRequest
		json.NewDecoder(r.Body).Decode(&req)

		// Return fake embeddings.
		var texts []string
		switch v := req.Input.(type) {
		case []interface{}:
			for _, s := range v {
				texts = append(texts, s.(string))
			}
		case string:
			texts = []string{v}
		}

		embeddings := make([][]float32, len(texts))
		for i := range texts {
			embeddings[i] = []float32{0.1, 0.2, 0.3, 0.4}
		}

		json.NewEncoder(w).Encode(ollamaEmbedResponse{
			Embeddings: embeddings,
		})
	}))
	defer srv.Close()

	c := NewComputer(Options{
		Provider: ProviderOllama,
		BaseURL:  srv.URL,
		Model:    "test-model",
	})

	results, err := c.Compute(context.Background(), []string{"hello", "world"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 embeddings, got %d", len(results))
	}
	if len(results[0]) != 4 {
		t.Errorf("expected 4 dimensions, got %d", len(results[0]))
	}
	if c.Dimensions() != 4 {
		t.Errorf("expected dimensions=4, got %d", c.Dimensions())
	}
}

func TestComputeOpenAI(t *testing.T) {
	// Mock OpenAI server.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		auth := r.Header.Get("Authorization")
		if auth != "Bearer test-api-key" {
			t.Errorf("unexpected auth header: %s", auth)
		}

		var req openAIEmbedRequest
		json.NewDecoder(r.Body).Decode(&req)

		resp := openAIEmbedResponse{}
		for i := range req.Input {
			resp.Data = append(resp.Data, struct {
				Embedding []float32 `json:"embedding"`
				Index     int       `json:"index"`
			}{
				Embedding: []float32{0.5, 0.6, 0.7},
				Index:     i,
			})
		}
		resp.Usage.PromptTokens = 10
		resp.Usage.TotalTokens = 10

		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := NewComputer(Options{
		Provider: ProviderOpenAI,
		BaseURL:  srv.URL,
		Model:    "text-embedding-3-small",
		APIKey:   "test-api-key",
	})

	results, err := c.Compute(context.Background(), []string{"hello", "world"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 embeddings, got %d", len(results))
	}
	if len(results[0]) != 3 {
		t.Errorf("expected 3 dimensions, got %d", len(results[0]))
	}
}

func TestComputeSingle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(ollamaEmbedResponse{
			Embeddings: [][]float32{{0.1, 0.2, 0.3}},
		})
	}))
	defer srv.Close()

	c := NewComputer(Options{
		Provider: ProviderOllama,
		BaseURL:  srv.URL,
	})

	emb, err := c.ComputeSingle(context.Background(), "hello")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(emb) != 3 {
		t.Errorf("expected 3 dimensions, got %d", len(emb))
	}
}

func TestComputeBatching(t *testing.T) {
	var mu sync.Mutex
	callCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		callCount++
		mu.Unlock()
		var req ollamaEmbedRequest
		json.NewDecoder(r.Body).Decode(&req)

		var count int
		switch v := req.Input.(type) {
		case []interface{}:
			count = len(v)
		default:
			count = 1
		}

		embeddings := make([][]float32, count)
		for i := range embeddings {
			embeddings[i] = []float32{0.1, 0.2}
		}
		json.NewEncoder(w).Encode(ollamaEmbedResponse{Embeddings: embeddings})
	}))
	defer srv.Close()

	c := NewComputer(Options{
		Provider:  ProviderOllama,
		BaseURL:   srv.URL,
		BatchSize: 2,
	})

	// 5 texts with batch size 2 should make 3 calls.
	texts := []string{"a", "b", "c", "d", "e"}
	results, err := c.Compute(context.Background(), texts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 5 {
		t.Fatalf("expected 5 embeddings, got %d", len(results))
	}
	mu.Lock()
	got := callCount
	mu.Unlock()
	if got != 3 {
		t.Errorf("expected 3 API calls, got %d", got)
	}
}

func TestComputeServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("internal error"))
	}))
	defer srv.Close()

	c := NewComputer(Options{
		Provider: ProviderOllama,
		BaseURL:  srv.URL,
	})

	_, err := c.Compute(context.Background(), []string{"hello"})
	if err == nil {
		t.Fatal("expected error on server error")
	}
}

func TestComputeUnsupportedProvider(t *testing.T) {
	c := NewComputer(Options{
		Provider: "invalid",
		BaseURL:  "http://localhost:1234",
	})

	_, err := c.Compute(context.Background(), []string{"hello"})
	if err == nil {
		t.Fatal("expected error for unsupported provider")
	}
}

func TestModelName(t *testing.T) {
	c := NewComputer(Options{Model: "custom-model"})
	if c.ModelName() != "custom-model" {
		t.Errorf("expected custom-model, got %s", c.ModelName())
	}
}

func TestResolveOllamaHost(t *testing.T) {
	// Default (the pure function only: t.Setenv restores the pinned value).
	t.Setenv("OLLAMA_HOST", "")
	host := resolveOllamaHost()
	if host != "http://localhost:11434" {
		t.Errorf("expected default host, got %s", host)
	}

	// From env.
	t.Setenv("OLLAMA_HOST", "http://custom:1234")
	host = resolveOllamaHost()
	if host != "http://custom:1234" {
		t.Errorf("expected custom host, got %s", host)
	}
}

func TestResolveOpenAIBaseURL(t *testing.T) {
	// No default: OpenAI's cloud is never chosen implicitly.
	t.Setenv("OPENAI_BASE_URL", "")
	url := resolveOpenAIBaseURL()
	if url != "" {
		t.Errorf("expected no default URL, got %s", url)
	}

	// From env.
	os.Setenv("OPENAI_BASE_URL", "https://custom.openai.com")
	defer os.Unsetenv("OPENAI_BASE_URL")
	url = resolveOpenAIBaseURL()
	if url != "https://custom.openai.com" {
		t.Errorf("expected custom URL, got %s", url)
	}
}

// ── SetPromptTemplate ───────────────────────────────────────────

// ── isConnectionRefused ─────────────────────────────────────────

func TestIsConnectionRefused_StringMatch(t *testing.T) {
	err := fmt.Errorf("dial tcp: connection refused")
	if !isConnectionRefused(err) {
		t.Error("expected true for string containing 'connection refused'")
	}
}

func TestIsConnectionRefused_NoMatch(t *testing.T) {
	err := fmt.Errorf("timeout error")
	if isConnectionRefused(err) {
		t.Error("expected false for non-connection-refused error")
	}
}

func TestIsConnectionRefused_NetOpError(t *testing.T) {
	err := &net.OpError{
		Err: &os.SyscallError{
			Syscall: "connect",
			Err:     errors.New("connection refused"),
		},
	}
	if !isConnectionRefused(err) {
		t.Error("expected true for net.OpError with connection refused")
	}
}

func TestIsConnectionRefused_NetOpErrorOther(t *testing.T) {
	err := &net.OpError{
		Err: &os.SyscallError{
			Syscall: "connect",
			Err:     errors.New("network unreachable"),
		},
	}
	if isConnectionRefused(err) {
		t.Error("expected false for network unreachable")
	}
}

// ── Computer provider dispatch ──────────────────────────────────

func TestCompute_UnsupportedProvider(t *testing.T) {
	c := NewComputer(Options{
		Provider: Provider("unsupported"),
		Model:    "test",
	})
	_, err := c.Compute(context.Background(), []string{"hello"})
	if err == nil {
		t.Error("expected error for unsupported provider")
	}
}

func TestCompute_Empty(t *testing.T) {
	c := NewComputer(Options{
		Provider: ProviderOllama,
		Model:    "nomic-embed-text",
		BaseURL:  "http://localhost:11434",
	})
	result, err := c.Compute(context.Background(), nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result != nil {
		t.Error("expected nil result for nil input")
	}
}

func TestCompute_EmptyStrings(t *testing.T) {
	c := NewComputer(Options{
		Provider: ProviderOllama,
		Model:    "nomic-embed-text",
		BaseURL:  "http://localhost:11434",
	})
	result, err := c.Compute(context.Background(), []string{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(result) != 0 {
		t.Error("expected empty result for empty input")
	}
}

func TestComputeSingle_UnsupportedProvider(t *testing.T) {
	c := NewComputer(Options{
		Provider: Provider("bad"),
		Model:    "test",
	})
	_, err := c.ComputeSingle(context.Background(), "hello")
	if err == nil {
		t.Error("expected error for unsupported provider")
	}
}

// ── Batcher RecomputerAdapter ───────────────────────────────────

// Batcher RecomputerAdapter test removed — requires Server which needs real embedding backend

// ── TruncateToTokenLimit additional ─────────────────────────────

func TestTruncateToTokenLimit_LongText(t *testing.T) {
	// Long text that exceeds typical model limit.
	longText := strings.Repeat("hello world ", 10000)
	truncated := TruncateToTokenLimit(longText, 2048)
	if len(truncated) >= len(longText) {
		t.Error("expected truncation for very long text")
	}
}

func TestTruncateToTokenLimit_ShortText(t *testing.T) {
	text := "short text"
	truncated := TruncateToTokenLimit(text, 2048)
	if truncated != text {
		t.Error("short text should not be truncated")
	}
}

func TestTruncateToTokenLimit_EmptyText(t *testing.T) {
	truncated := TruncateToTokenLimit("", 2048)
	if truncated != "" {
		t.Error("empty text should remain empty")
	}
}

func TestGetModelTokenLimit_Known(t *testing.T) {
	limit := GetModelTokenLimit("nomic-embed-text")
	if limit <= 0 {
		t.Error("expected positive limit for known model")
	}
}

func TestGetModelTokenLimit_Unknown(t *testing.T) {
	limit := GetModelTokenLimit("unknown-model-xyz")
	if limit <= 0 {
		t.Error("expected positive default limit for unknown model")
	}
}

// ── NewComputer defaults ────────────────────────────────────────

func TestNewComputer_GeminiProvider(t *testing.T) {
	c := NewComputer(Options{
		Provider: ProviderGemini,
		Model:    "text-embedding-004",
		APIKey:   "test-key",
	})
	if c.ModelName() != "text-embedding-004" {
		t.Errorf("expected model name, got %s", c.ModelName())
	}
}

func TestNewComputer_OpenAIProvider(t *testing.T) {
	c := NewComputer(Options{
		Provider: ProviderOpenAI,
		Model:    "text-embedding-3-small",
		APIKey:   "test-key",
	})
	if c.provider != ProviderOpenAI {
		t.Errorf("expected openai provider, got %s", c.provider)
	}
}

func TestNewComputer_LlamaCPPProvider(t *testing.T) {
	c := NewComputer(Options{
		Provider: ProviderLlamaCPP,
		Model:    "test",
		BaseURL:  "http://localhost:8080",
	})
	if c.provider != ProviderLlamaCPP {
		t.Errorf("expected llamacpp provider, got %s", c.provider)
	}
}

// ── Gemini/OpenAI provider branch coverage ────────────────────

func TestNewComputer_GeminiDefaults(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "test-gemini-key")
	t.Setenv("GOOGLE_API_KEY", "")
	c := NewComputer(Options{
		Provider: ProviderGemini,
		Model:    "text-embedding-004",
	})
	if c.provider != ProviderGemini {
		t.Errorf("expected Gemini provider, got: %s", c.provider)
	}
	if c.baseURL != "https://generativelanguage.googleapis.com" {
		t.Errorf("expected Gemini URL, got: %s", c.baseURL)
	}
	if c.apiKey != "test-gemini-key" {
		t.Errorf("expected test-gemini-key, got: %s", c.apiKey)
	}
	if c.batchSize != 100 {
		t.Errorf("expected batchSize=100 for external API, got: %d", c.batchSize)
	}
	if c.concurrency != 20 {
		t.Errorf("expected concurrency=20, got: %d", c.concurrency)
	}
}

func TestNewComputer_GeminiGoogleKeyFallback(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("GOOGLE_API_KEY", "google-fallback")
	c := NewComputer(Options{
		Provider: ProviderGemini,
		Model:    "text-embedding-004",
	})
	if c.apiKey != "google-fallback" {
		t.Errorf("expected GOOGLE_API_KEY fallback, got: %s", c.apiKey)
	}
}

func TestNewComputer_LlamaCPPCrossContamination(t *testing.T) {
	c := NewComputer(Options{
		Provider: ProviderLlamaCPP,
		Model:    "bge-m3",
		BaseURL:  "http://localhost:11434",
	})
	if c.baseURL == "http://localhost:11434" {
		t.Error("expected LlamaCPP to override Ollama host")
	}
}

func TestNewComputer_OpenAIKeyFromEnv(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-test-key")
	c := NewComputer(Options{
		Provider: ProviderOpenAI,
		Model:    "text-embedding-3-small",
	})
	if c.apiKey != "sk-test-key" {
		t.Errorf("expected OpenAI key from env, got: %s", c.apiKey)
	}
	if c.batchSize != 100 {
		t.Errorf("expected batchSize=100, got: %d", c.batchSize)
	}
}
