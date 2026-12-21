package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestRetrievalQueryStripsDocumentCard(t *testing.T) {
	msg := `<document name="report.pdf">
Quarterly revenue overview introduction section opening summary words alpha beta gamma.
</document>
[attached]
What is the lease renewal notice period?`
	got := retrievalQuery(msg)
	if strings.Contains(got, "Quarterly revenue") || strings.Contains(got, "<document") || strings.Contains(got, "[attached]") {
		t.Fatalf("retrievalQuery kept attachment content: %q", got)
	}
	if got != "What is the lease renewal notice period?" {
		t.Fatalf("retrievalQuery = %q, want question only", got)
	}

	cardOnly := `<document name="note.txt">just card text</document>`
	if got := retrievalQuery(cardOnly); got != cardOnly {
		t.Fatalf("card-only message should fall back to raw text, got %q", got)
	}
}

func TestPassthroughSearchesTheQuestionWithoutTheCard(t *testing.T) {
	up := &fakeLLM{status: http.StatusOK, body: `{"choices":[{"message":{"content":"ok"}}]}`}
	s := newPassthroughServer(t, up)
	t.Cleanup(s.invalidateAllSearchers)

	ollama := newFakeOllama(t)
	s.config.EmbeddingProvider = "ollama"
	s.config.EmbeddingModel = "test-card-model"
	s.config.OllamaHost = ollama.URL
	s.config.Backend = "hnsw"
	emb := embedding.NewComputer(embedding.Options{
		Provider: embedding.ProviderOllama,
		Model:    s.config.EmbeddingModel,
		BaseURL:  ollama.URL,
	})
	s.embedder = emb

	b, err := gleann.NewBuilder(s.config, emb)
	if err != nil {
		t.Fatal(err)
	}
	items := []gleann.Item{
		{
			Text:     "Opening overview introduction summary alpha beta gamma delta report heading",
			Metadata: map[string]any{"source": "opening.md", "chunk_index": 0},
		},
		{
			Text:     "The lease renewal notice period is ninety days prior to expiration.",
			Metadata: map[string]any{"source": "leases.md", "chunk_index": 0},
		},
	}
	if err := b.Build(context.Background(), "docs", items); err != nil {
		t.Fatalf("Build: %v", err)
	}

	cardMsg := "<document name=\"report.pdf\">\n" +
		"Opening overview introduction summary alpha beta gamma delta report heading\n" +
		"Opening overview introduction summary alpha beta gamma delta report heading\n" +
		"</document>\n" +
		"What is the lease renewal notice period?"

	body, _ := json.Marshal(map[string]any{
		"model": "gleann/docs",
		"messages": []map[string]string{
			{"role": "user", "content": cardMsg},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(body)))
	req.Header.Set("X-Gleann-Top-K", "1")
	req.Header.Set("X-Gleann-Hybrid-Alpha", "0")
	w := httptest.NewRecorder()
	s.handleChatCompletions(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	sources := w.Header().Get("X-Gleann-Sources")
	if !strings.Contains(sources, "leases.md") {
		t.Fatalf("expected leases.md as top source when card is stripped, got %q", sources)
	}
}
