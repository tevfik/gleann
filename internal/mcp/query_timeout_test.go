package mcp

import "testing"

// embedding_query_timeout from config.json reaches the searchers an MCP server builds.
func TestNewServerCarriesEmbeddingQueryTimeout(t *testing.T) {
	t.Setenv("GLEANN_REMOTE_ADDR", "off")
	s := NewServer(Config{IndexDir: t.TempDir(), EmbeddingProvider: "mock", EmbeddingQueryTimeout: "45s", LLMProvider: "ollama", OllamaHost: "http://127.0.0.1:0"})
	t.Cleanup(s.Close)
	if got := s.config.EmbeddingQueryTimeout; got != "45s" {
		t.Fatalf("searcher config EmbeddingQueryTimeout = %q, want 45s", got)
	}
}

// build_prompt_template and query_prompt_template reach the config the MCP memory vector builder uses.
func TestNewServerCarriesPromptTemplates(t *testing.T) {
	t.Setenv("GLEANN_REMOTE_ADDR", "off")
	s := NewServer(Config{IndexDir: t.TempDir(), EmbeddingProvider: "mock", BuildPromptTemplate: "p: ", QueryPromptTemplate: "q: ", LLMProvider: "ollama", OllamaHost: "http://127.0.0.1:0"})
	t.Cleanup(s.Close)
	if s.config.BuildPromptTemplate != "p: " || s.config.QueryPromptTemplate != "q: " {
		t.Fatalf("searcher config templates = %q %q", s.config.BuildPromptTemplate, s.config.QueryPromptTemplate)
	}
}
