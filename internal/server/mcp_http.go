package server

import (
	"context"
	"log"
	"net/http"
	"strings"

	mcpbackend "github.com/tevfik/gleann/internal/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
)

// mcpRuntimeAdapter lets the embedded MCP server borrow the REST server's
// searcher cache and invalidation path.
type mcpRuntimeAdapter struct{ s *Server }

func (a mcpRuntimeAdapter) AcquireSearcher(ctx context.Context, name string) (*gleann.LeannSearcher, func(), error) {
	return a.s.acquireSearcher(ctx, name)
}

func (a mcpRuntimeAdapter) InvalidateIndex(name string) {
	a.s.invalidateSearcher(name)
	if a.s.graphPool != nil {
		a.s.graphPool.close(name)
	}
}

func (a mcpRuntimeAdapter) Config() gleann.Config {
	return a.s.cfg()
}

func (a mcpRuntimeAdapter) Embedder() gleann.EmbeddingComputer {
	if e := a.s.getEmbedder(); e != nil {
		return e
	}
	return nil
}

// SetMCPTools enables the Streamable HTTP MCP endpoint at /mcp with the given
// tools profile (core, full, or comma-separated list). An empty profile leaves
// the endpoint disabled.
func (s *Server) SetMCPTools(profile string) {
	s.mcpMu.Lock()
	s.mcpToolsProfile = strings.TrimSpace(profile)
	s.mcpMu.Unlock()
}

func (s *Server) mcpToolsProfileEnabled() bool {
	s.mcpMu.Lock()
	defer s.mcpMu.Unlock()
	return s.mcpToolsProfile != ""
}

func (s *Server) ensureMCPBackend() *mcpbackend.Server {
	s.mcpMu.Lock()
	defer s.mcpMu.Unlock()
	if s.mcpBackend != nil || s.mcpToolsProfile == "" {
		return s.mcpBackend
	}
	cfg := s.cfg()
	buildCfg := cfg
	s.mcpBackend = mcpbackend.NewServer(mcpbackend.Config{
		IndexDir:              cfg.IndexDir,
		EmbeddingProvider:     cfg.EmbeddingProvider,
		EmbeddingModel:        cfg.EmbeddingModel,
		OllamaHost:            cfg.OllamaHost,
		OllamaAPIKey:          cfg.OllamaAPIKey,
		OpenAIAPIKey:          cfg.OpenAIAPIKey,
		OpenAIBaseURL:         cfg.OpenAIBaseURL,
		EmbeddingBaseURL:      cfg.EmbeddingBaseURL,
		EmbeddingAPIKey:       cfg.EmbeddingAPIKey,
		EmbeddingBatchSize:    cfg.EmbeddingBatchSize,
		EmbeddingConcurrency:  cfg.EmbeddingConcurrency,
		EmbeddingMaxChars:     cfg.EmbeddingMaxChars,
		EmbeddingQueryTimeout: cfg.EmbeddingQueryTimeout,
		BuildPromptTemplate:   cfg.BuildPromptTemplate,
		QueryPromptTemplate:   cfg.QueryPromptTemplate,
		LLMProvider:           cfg.LLMProvider,
		LLMModel:              cfg.LLMModel,
		Version:               s.version,
		ToolsProfile:          s.mcpToolsProfile,
		BuildConfig:           &buildCfg,
		SearcherCacheBudget:   cfg.SearcherCacheBudget,
		Runtime:               mcpRuntimeAdapter{s: s},
	})
	return s.mcpBackend
}

func (s *Server) mountMCP(mux *http.ServeMux) {
	backend := s.ensureMCPBackend()
	if backend == nil {
		return
	}
	mux.Handle("/mcp", backend.HTTPHandler())
	s.mcpMu.Lock()
	profile := s.mcpToolsProfile
	s.mcpMu.Unlock()
	log.Printf("mcp: Streamable HTTP endpoint enabled at /mcp (tools=%s)", profile)
}
