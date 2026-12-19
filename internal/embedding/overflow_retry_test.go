package embedding

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCompute_AdaptiveOverflowRetry(t *testing.T) {
	const serverMaxBytes = 300
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		for _, s := range req.Input {
			if len(s) > serverMaxBytes {
				http.Error(w, `{"error":{"message":"input (1220 tokens) exceeds the available context size (512)"}}`, http.StatusBadRequest)
				return
			}
		}
		data := make([]map[string]any, len(req.Input))
		for i := range req.Input {
			data[i] = map[string]any{"index": i, "embedding": []float32{0.5, 0.5}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	noCut := 0 // simulate embedding_max_chars=0 or large default cap
	comp := NewComputer(Options{
		Provider: ProviderOpenAI,
		Model:    "e5-small",
		BaseURL:  srv.URL,
		MaxChars: &noCut,
	})

	// 1. Single oversized text (len=1600 > 300) should adaptively halve until <= 300 and succeed.
	longText := strings.Repeat("Türkçe teknik metin parçası ", 50)
	vecs, err := comp.Compute(context.Background(), []string{longText})
	if err != nil {
		t.Fatalf("single oversized text failed: %v", err)
	}
	if len(vecs) != 1 || len(vecs[0]) != 2 {
		t.Fatalf("unexpected vectors: %+v", vecs)
	}

	// 2. Mixed batch (1 normal + 1 oversized) should retry one-by-one and succeed.
	vecs2, err := comp.Compute(context.Background(), []string{"kısa metin", longText})
	if err != nil {
		t.Fatalf("mixed batch failed: %v", err)
	}
	if len(vecs2) != 2 {
		t.Fatalf("expected 2 vectors, got %d", len(vecs2))
	}
}

func TestCompute_HTTP500HalvingRetryOnlyForOversizedText(t *testing.T) {
	const serverMaxBytes = 1000
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		for _, s := range req.Input {
			if len(s) > serverMaxBytes {
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			if s == "short-boom" {
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
		}
		data := make([]map[string]any, len(req.Input))
		for i := range req.Input {
			data[i] = map[string]any{"index": i, "embedding": []float32{0.25, 0.75}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	noCut := 0
	comp := NewComputer(Options{
		Provider: ProviderOpenAI,
		Model:    "e5-small",
		BaseURL:  srv.URL,
		MaxChars: &noCut,
	})

	// Oversized input (> 512 bytes) returning bare HTTP 500 should halve and recover.
	longText := strings.Repeat("a", 1600)
	vecs, err := comp.ComputeInteractive(context.Background(), []string{longText})
	if err != nil {
		t.Fatalf("oversized HTTP 500 did not recover: %v", err)
	}
	if len(vecs) != 1 || len(vecs[0]) != 2 {
		t.Fatalf("unexpected vectors: %+v", vecs)
	}

	// Short input returning HTTP 500 should NOT be halved.
	if shouldHalveForRetry(errString("embedding API error (status 500): internal error"), "short-boom") {
		t.Fatal("shouldHalveForRetry must return false for short HTTP 500 inputs")
	}
}

type errString string

func (e errString) Error() string { return string(e) }
