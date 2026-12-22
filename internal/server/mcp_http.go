package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	mcpbackend "github.com/tevfik/gleann/internal/mcp"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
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

func (a mcpRuntimeAdapter) StopWatch(ctx context.Context, name string) (func(), error) {
	ai := a.s.getAutoIndexer()
	if ai == nil {
		return nil, nil
	}
	watchedDir := ai.WatchedDir(name)
	wctx, wcancel := context.WithTimeout(ctx, deleteLockTimeout)
	werr := ai.UnwatchAndWait(wctx, name)
	wcancel()
	if werr != nil {
		if watchedDir != "" {
			if err := ai.Watch(name, watchedDir); err != nil {
				log.Printf("mcp delete %q: could not restore watch on %s: %v", name, watchedDir, err)
			}
		}
		return nil, werr
	}
	return func() {
		if watchedDir != "" {
			if err := ai.Watch(name, watchedDir); err != nil {
				log.Printf("mcp delete %q: could not restore watch on %s: %v", name, watchedDir, err)
			}
		}
	}, nil
}

func (a mcpRuntimeAdapter) MarkDeleting(name string) func() {
	return a.s.markDeleting(name)
}

func (a mcpRuntimeAdapter) ToolTimeout(toolName string) time.Duration {
	return globalTimeouts.mcpTool(toolName, a.s.uploadExtraTime("/mcp"))
}

func (a mcpRuntimeAdapter) DeleteIndex(ctx context.Context, name string) (bool, error) {
	return a.s.deleteIndex(ctx, name)
}

func (a mcpRuntimeAdapter) StorageReport() (gleann.StorageReport, error) {
	return a.s.storageReport()
}

func (a mcpRuntimeAdapter) BlockManager() (*memory.Manager, error) {
	return a.s.blockManager()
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
	cleanNames := strings.TrimSpace(os.Getenv("GLEANN_MCP_CLEAN_NAMES")) == "1" ||
		strings.TrimSpace(os.Getenv("GLEANN_MCP_STRIP_PREFIX")) == "1"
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
		CleanToolNames:        cleanNames,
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
	h := backend.HTTPHandler()
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			// Match /upload write deadline so long synchronous builds/uploads
			// via POST /mcp are not severed by http.Server.WriteTimeout.
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.uploadWriteWindow("/mcp")))
		}
		h.ServeHTTP(w, r)
	}))
	s.mcpMu.Lock()
	profile := s.mcpToolsProfile
	s.mcpMu.Unlock()
	log.Printf("mcp: Streamable HTTP endpoint enabled at /mcp (tools=%s)", profile)
}
