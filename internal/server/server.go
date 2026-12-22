package server

// Package server provides a REST API server for gleann.
// This mirrors Python LEANN's FastAPI server with stdlib net/http.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tevfik/gleann/internal/auth"

	"github.com/tevfik/gleann/internal/background"
	"github.com/tevfik/gleann/internal/cfgfile"
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/internal/fsretry"
	"github.com/tevfik/gleann/internal/indexadmin"
	"github.com/tevfik/gleann/internal/indexing"
	mcpbackend "github.com/tevfik/gleann/internal/mcp"
	"github.com/tevfik/gleann/internal/modelcatalog"
	"github.com/tevfik/gleann/internal/multimodal"
	"github.com/tevfik/gleann/internal/pathpolicy"
	"github.com/tevfik/gleann/internal/store"

	"github.com/tevfik/gleann/internal/eventbus"
	"github.com/tevfik/gleann/pkg/configpath"
	"github.com/tevfik/gleann/pkg/conversations"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
	"github.com/tevfik/gleann/pkg/roles"
	"golang.org/x/sync/singleflight"

	// Register HNSW backend.
	_ "github.com/tevfik/gleann/pkg/backends"
)

//go:embed dist/*
var webFS embed.FS

// Server is the REST API server for gleann.
type Server struct {
	// config and embedder are replaced by handleUpdateConfig while requests
	// are in flight. Always read them through s.cfg() / s.getEmbedder(),
	// which take cfgMu; only write them while holding cfgMu.
	config   gleann.Config
	embedder *embedding.Computer
	cfgMu    sync.RWMutex

	// settingsHandler serves GET/PUT /api/settings (see SetSettingsHandler).
	settingsHandler http.Handler
	// Optional Streamable HTTP MCP endpoint mounted at /mcp.
	mcpMu           sync.Mutex
	mcpToolsProfile string
	mcpBackend      *mcpbackend.Server
	// storageSwitcher converts an index's vector storage (SetStorageSwitcher).
	storageSwitcher StorageSwitcher
	// dataUsage caches the measurement of the gleann data folder (GET /api/storage).
	dataUsage dataUsageCache

	logBuffer *LogBuffer

	// searchers caches loaded index searchers. mu guards searchers,
	// searcherRefs and searcherGen. Use acquireSearcher/invalidateSearcher
	// (searcher_cache.go) rather than touching the map directly.
	searchers    map[string]*gleann.LeannSearcher
	searcherRefs map[*gleann.LeannSearcher]*searcherRef
	searcherLRU  []string
	searcherGen  uint64
	loadGroup    singleflight.Group
	mu           sync.RWMutex

	addr       string
	version    string
	server     *http.Server
	graphPool  *graphDBPool
	memoryPool *memoryPool         // Memory Engine: generic Entity/RELATES_TO graph
	blockMem   *memory.Manager     // BBolt hierarchical memory blocks (pkg/memory)
	bgManager  *background.Manager // Background task manager

	// expanders caches HyDE query expanders by LLM endpoint and model.
	expanderMu sync.Mutex
	expanders  map[string]*gleann.LLMQueryExpander

	pluginMu sync.Mutex // guards pluginMgr
	// pluginRetryMinAge overrides pluginRetryMinAge (tests).
	pluginRetryMinAge time.Duration
	startsMu          sync.Mutex
	starts            map[string]*pluginStart // plugin starts that requests share
	startsCtx         context.Context         // ends them (closePluginManager, Stop)
	startsCancel      context.CancelFunc
	startsWG          sync.WaitGroup
	pluginMgr         *gleann.PluginManager // started lazily for plugin settings proxying

	autoIndexer *background.AutoIndexer
	aiMu        sync.Mutex // guards autoIndexer

	// Pass-through requests in flight by X-Request-Id (see proxy_requests.go), and the seams tests use: how often
	// and how a stop the upstream does not know yet is retried (zero values: the defaults), and a call made before
	// the proxy searches for a request.
	inflight                  inflightRequests
	stopRetryAttempts         int
	stopRetryWait             func(context.Context) bool
	beforePassthroughRetrieve func(context.Context)
	runStopLater              func(func()) // nil: run in a goroutine

	// Alternate upstreams (see proxy_upstreams.go): their transport and the warnings already logged.
	altTransport   upstreamTransport
	upstreamWarnMu sync.Mutex
	upstreamWarned map[string]bool

	bus      *eventbus.Bus // In-process pub/sub for lifecycle events
	stopCh   chan struct{} // closed on Stop() to signal background goroutines
	stopOnce sync.Once

	// startMu orders Start's set-up (s.server, s.stopCh, background tasks)
	// against Stop, which a signal handler may call while Start is running.
	startMu sync.Mutex
	stopped bool // Stop has run (guarded by startMu); Start then refuses to listen

	sec *securityConfig // resolved by PrepareAuth

	// runtimeOverrides are config keys whose in-memory value differs from the
	// persisted file because of start-up resolution (embedded llama-server,
	// provider fallback). Saving the config must not write those values.
	overridesMu      sync.RWMutex
	runtimeOverrides map[string]bool

	// Server-lifetime context: cancelled by Stop so that background work
	// (self-exec'd index builds, model downloads, searcher loads) does not
	// outlive the server. bgWG tracks goroutines Stop must wait for.
	lifeOnce   sync.Once
	lifeCtx    context.Context
	lifeCancel context.CancelFunc
	bgWG       sync.WaitGroup

	// autoSyncHook, when set (tests only), replaces autoSyncIndex as the
	// watcher's sync callback.
	autoSyncHook func(ctx context.Context, indexName string, files []string) error
	// deleting counts the DELETEs in progress per index (guarded by mu); a
	// search of such an index answers 404. deleteHook (tests only) runs while
	// a delete holds the index lock and the mark is set.
	deleting   map[string]int
	deleteHook func(name string)
	// loadHook (tests only) runs at the start of a searcher load; a non-nil
	// error fails the load.
	loadHook func(name string) error
}

// cfg returns a snapshot of the current server configuration.
// queryExpander returns the HyDE expander for cfg's LLM settings
// (expand_model or the chat model), shared so its cache is reused.
func (s *Server) queryExpander(cfg gleann.Config) *gleann.LLMQueryExpander {
	cc := gleann.DefaultChatConfig()
	if cfg.LLMModel != "" {
		cc.Model = cfg.LLMModel
	}
	if cfg.SearchConfig.ExpandModel != "" {
		cc.Model = cfg.SearchConfig.ExpandModel
	}
	if cfg.LLMProvider != "" {
		cc.Provider = gleann.LLMProvider(cfg.LLMProvider)
	}
	cfg.ApplyChatEndpoint(&cc)
	cc.MaxTokens = 120
	// The key includes a digest of the API key (never the key itself) so a
	// rotated key gets a fresh expander instead of the old credential.
	keySum := sha256.Sum256([]byte(cc.APIKey))
	key := string(cc.Provider) + "|" + cc.BaseURL + "|" + cc.Model + "|" + hex.EncodeToString(keySum[:8])
	s.expanderMu.Lock()
	defer s.expanderMu.Unlock()
	if e, ok := s.expanders[key]; ok {
		return e
	}
	if s.expanders == nil {
		s.expanders = map[string]*gleann.LLMQueryExpander{}
	}
	e := gleann.NewLLMQueryExpander(gleann.NullSearcher{}, cc)
	s.expanders[key] = e
	return e
}

func (s *Server) cfg() gleann.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.config
}

// getEmbedder returns the current embedding computer (may be nil).
func (s *Server) getEmbedder() *embedding.Computer {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.embedder
}

// cfgAndEmbedder returns a consistent snapshot of config and embedder.
func (s *Server) cfgAndEmbedder() (gleann.Config, *embedding.Computer) {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.config, s.embedder
}

// lifetime returns the server-lifetime context (cancelled by Stop).
func (s *Server) lifetime() context.Context {
	s.lifeOnce.Do(func() {
		s.lifeCtx, s.lifeCancel = context.WithCancel(context.Background())
	})
	return s.lifeCtx
}

// goBackground runs fn in a goroutine tracked by Stop.
func (s *Server) goBackground(fn func()) {
	s.bgWG.Add(1)
	go func() {
		defer s.bgWG.Done()
		fn()
	}()
}

// getAutoIndexer returns the auto-indexer (may be nil).
func (s *Server) getAutoIndexer() *background.AutoIndexer {
	s.aiMu.Lock()
	defer s.aiMu.Unlock()
	return s.autoIndexer
}

// publish is a nil-safe helper that emits an event on the bus.
// Errors are silently ignored — eventbus is best-effort instrumentation,
// not a control-flow primitive.
func (s *Server) publish(topic string, payload map[string]any) {
	if s == nil || s.bus == nil {
		return
	}
	_ = s.bus.Publish(topic, payload)
}

// NewServer creates a new REST API server.
// version is the build-time version string (injected via -ldflags).
func NewServer(config gleann.Config, addr, version string) *Server {
	_ = config.ApplyStorageMode()
	embedder := embedding.NewComputer(embedding.OptionsFromConfig(config, config.EmbeddingModel))

	if version == "" {
		version = "dev"
	}

	memPool := newMemoryPool(config.IndexDir)

	bgMgr := background.NewManager(2)
	if config.TaskEvictionAgeHours > 0 {
		bgMgr.SetEvictionAge(time.Duration(config.TaskEvictionAgeHours) * time.Hour)
	}

	s := &Server{
		config:     config,
		embedder:   embedder,
		searchers:  make(map[string]*gleann.LeannSearcher),
		addr:       addr,
		version:    version,
		graphPool:  newGraphDBPool(config.IndexDir),
		memoryPool: memPool,
		bgManager:  bgMgr,
		bus:        eventbus.New(64, nil),
	}

	// Wire the VectorSyncer factory so that Memory Engine entities are
	// automatically reflected in the HNSW+BM25 vector index.
	s.initMemorySyncer(config, embedder)

	s.logBuffer = NewLogBuffer(100)
	log.SetOutput(io.MultiWriter(os.Stderr, s.logBuffer))

	return s
}

// buildMux registers all routes on a new ServeMux.
func (s *Server) buildMux() *http.ServeMux {
	mux := http.NewServeMux()

	// Routes matching Python LEANN's FastAPI endpoints.
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("GET /api/indexes", s.handleListIndexes)
	mux.HandleFunc("GET /api/storage", s.handleStorage)
	mux.HandleFunc("GET /api/indexes/{name}", s.handleGetIndex)
	mux.HandleFunc("GET /api/indexes/{name}/passages", s.handleListPassages)
	mux.HandleFunc("GET /api/indexes/{name}/sections", s.handleListSections)
	mux.HandleFunc("POST /api/indexes/{name}/search", s.handleSearch)
	mux.HandleFunc("POST /api/indexes/{name}/ask", s.handleAsk)
	mux.HandleFunc("POST /api/indexes/{name}/build", s.handleBuild)
	mux.HandleFunc("POST /api/indexes/{name}/update", s.handleUpdateIndex)
	mux.HandleFunc("POST /api/indexes/{name}/index-path", s.handleIndexPath)
	mux.HandleFunc("POST /api/indexes/{name}/watch", s.handleWatch)
	mux.HandleFunc("POST /api/indexes/{name}/upload", s.handleUpload)
	mux.HandleFunc("PATCH /api/indexes/{name}", s.handlePatchIndex)
	mux.HandleFunc("DELETE /api/indexes/{name}", s.handleDeleteIndex)

	// Multi-index search.
	mux.HandleFunc("POST /api/search", s.handleMultiSearch)

	// Webhook configuration.
	mux.HandleFunc("GET /api/webhooks", s.handleListWebhooks)
	mux.HandleFunc("POST /api/webhooks", s.handleRegisterWebhook)
	mux.HandleFunc("DELETE /api/webhooks", s.handleDeleteWebhook)

	// Metrics (Prometheus/OpenTelemetry).
	mux.HandleFunc("GET /metrics", s.handleMetrics)

	// Conversation management.
	mux.HandleFunc("GET /api/conversations", s.handleListConversations)
	mux.HandleFunc("GET /api/conversations/{id}", s.handleGetConversation)
	mux.HandleFunc("DELETE /api/conversations/{id}", s.handleDeleteConversation)
	mux.HandleFunc("DELETE /api/conversations", s.handleClearConversations)
	mux.HandleFunc("PUT /api/conversations/{id}", s.handleUpdateConversation)

	// Graph API endpoints (SQLite code graph).
	mux.HandleFunc("GET /api/graph/{name}", s.handleGraphStats)
	mux.HandleFunc("GET /api/graph/{name}/toc", s.handleDocumentTOC)
	mux.HandleFunc("GET /api/graph/{name}/documents", s.handleListDocuments)
	mux.HandleFunc("POST /api/graph/{name}/query", s.handleGraphQuery)
	mux.HandleFunc("POST /api/graph/{name}/index", s.handleGraphIndex)

	// Memory Engine endpoints (generic Entity/RELATES_TO knowledge graph).
	mux.HandleFunc("POST /api/memory/{name}/inject", s.handleMemoryInject)
	mux.HandleFunc("DELETE /api/memory/{name}/nodes/{id}", s.handleMemoryDeleteNode)
	mux.HandleFunc("DELETE /api/memory/{name}/edges", s.handleMemoryDeleteEdge)
	mux.HandleFunc("POST /api/memory/{name}/traverse", s.handleMemoryTraverse)

	// Memory Block endpoints (BBolt hierarchical memory — pkg/memory).
	// Note: /api/blocks/search and /api/blocks/context must be registered before
	// /api/blocks/{id} so the router matches them as literals first.
	mux.HandleFunc("GET /api/blocks/search", s.handleSearchBlocks)
	mux.HandleFunc("GET /api/blocks/context", s.handleBlockContext)
	mux.HandleFunc("GET /api/blocks/stats", s.handleBlockStats)
	mux.HandleFunc("GET /api/blocks", s.handleListBlocks)
	mux.HandleFunc("POST /api/blocks", s.handleAddBlock)
	mux.HandleFunc("POST /api/blocks/failures", s.handleAddFailure)
	mux.HandleFunc("GET /api/blocks/failures", s.handleListFailures)
	mux.HandleFunc("POST /api/blocks/compact", s.handleCompactBlocks)
	mux.HandleFunc("DELETE /api/blocks/{id}", s.handleDeleteBlock)
	mux.HandleFunc("DELETE /api/blocks", s.handleClearBlocks)

	// OpenAI-compatible proxy endpoints.
	mux.HandleFunc("GET /v1/models", s.handleListModels)
	mux.HandleFunc("POST /v1/chat/completions", s.handleChatCompletions)
	mux.HandleFunc("POST /stop", s.handleProxyStop) // proxy_mode passthrough: stops one request by id, or is forwarded to the LLM server

	// OpenAPI / Swagger documentation.
	mux.HandleFunc("GET /api/openapi.json", s.handleOpenAPISpec)
	mux.HandleFunc("GET /api/docs", s.handleSwaggerUI)

	// A2A Protocol endpoints (Agent-to-Agent discovery and communication).
	s.mountA2A(mux)

	// Background task management endpoints.
	s.mountBackgroundTasks(mux)

	// System & Config.
	mux.HandleFunc("GET /api/config", s.handleGetConfig)
	mux.HandleFunc("POST /api/config", s.handleUpdateConfig)
	mux.HandleFunc("POST /api/indexes/{name}/storage", s.handleSetStorage)
	if s.settingsHandler != nil {
		// gleann's own settings form (modules/settings contract), the same
		// fields the TUI settings screen edits.
		mux.Handle("GET /api/settings", s.settingsHandler)
		mux.Handle("PUT /api/settings", guardSettingsPut(s.settingsHandler))
	}
	mux.HandleFunc("GET /api/logs", s.handleGetLogs)
	mux.HandleFunc("GET /api/proxy/models", s.handleProxyModels)

	// Plugins.
	mux.HandleFunc("GET /api/plugins", s.handleListPlugins)
	mux.HandleFunc("POST /api/plugins/{name}/install", s.handleInstallPlugin)
	mux.HandleFunc("DELETE /api/plugins/{name}", s.handleUninstallPlugin)
	mux.HandleFunc("GET /api/plugins/{name}/settings", s.handlePluginSettings)
	mux.HandleFunc("PUT /api/plugins/{name}/settings", s.handlePluginSettings)
	mux.HandleFunc("GET /api/plugins/{name}/models", s.handlePluginModels)
	mux.HandleFunc("POST /api/plugins/{name}/models", s.handlePluginModels)

	// Models
	mux.HandleFunc("POST /api/models/download", s.handleDownloadModel)
	mux.HandleFunc("GET /api/models/local", s.handleListLocalModels)
	// The local GGUF catalog (internal/modelcatalog/models.json): list and download.
	catalog := modelcatalog.Catalog().Handler(s.lifetime(), nil)
	mux.Handle("GET /api/models/catalog", catalog)
	mux.Handle("POST /api/models/catalog", catalog)

	// Unified memory API (orchestrates blocks + graph + vector).
	s.mountUnifiedMemory(mux)

	// Knowledge Packs (curated reference data: crops, pests, regional facts...).
	s.mountPacks(mux)

	// Optional Streamable HTTP MCP endpoint (RFC 012).
	if s.mcpToolsProfileEnabled() {
		s.mountMCP(mux)
	}

	// Serve /assets from embedded "dist/assets"
	if sub, err := fs.Sub(webFS, "dist/assets"); err == nil {
		mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServer(http.FS(sub))))
	}

	// Root Handler (SPA Fallback)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// If it's an API/MCP request that wasn't found, return 404
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/v1/") ||
			strings.HasPrefix(r.URL.Path, "/a2a/") || r.URL.Path == "/mcp" || strings.HasPrefix(r.URL.Path, "/mcp/") {
			http.NotFound(w, r)
			return
		}

		// Otherwise serve the embedded index.html
		content, err := webFS.ReadFile("dist/index.html")
		if err != nil {
			http.Error(w, "Web UI not available", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(content)
	})

	return mux
}

// PrepareAuth resolves the auth/transport policy and, when auth is on,
// provisions the admin token. It returns the admin token ("" when auth is off).
// It refuses auth:"off" on a non-loopback bind. Safe to call more than once.
func (s *Server) PrepareAuth() (string, error) {
	cfg := s.cfg()
	off := strings.EqualFold(cfg.Auth, "off") || os.Getenv("GLEANN_AUTH") == "off"
	if off {
		if !bindIsLoopback(s.addr) {
			return "", fmt.Errorf("auth is disabled but %q is not a loopback address: refusing to expose an unauthenticated API (bind 127.0.0.1 or enable auth)", s.addr)
		}
		log.Printf("WARNING: API authentication is disabled (auth=off)")
		s.sec = newSecurityConfig(s.addr, nil, cfg.CORSOrigins)
		return "", nil
	}
	store, err := auth.Open(auth.DefaultDir())
	if err != nil {
		return "", fmt.Errorf("auth: %w", err)
	}
	admin, _, err := store.EnsureAdmin()
	if err != nil {
		return "", fmt.Errorf("auth: %w", err)
	}
	s.sec = newSecurityConfig(s.addr, store, cfg.CORSOrigins)
	return admin, nil
}

// Start starts the server.
func (s *Server) Start() error {
	if s.sec == nil {
		if _, err := s.PrepareAuth(); err != nil {
			return err
		}
	}
	cfg := s.cfg()
	globalRateLimiter.applyConfigRates(cfg.RateLimit, cfg.RateBurst)
	mux := s.buildMux()

	s.startMu.Lock()
	if s.stopped {
		s.startMu.Unlock()
		return http.ErrServerClosed
	}
	s.server = &http.Server{
		Addr:         s.addr,
		Handler:      securityMiddleware(s.sec, withMiddlewareFor(s.uploadExtraTime, mux)),
		ReadTimeout:  30 * time.Minute,
		WriteTimeout: globalTimeouts.httpWriteTimeout(uploadStartBudget(gleann.ResolvePluginStartTimeout(cfg.PluginStartTimeout))),
		IdleTimeout:  60 * time.Second,
	}

	// Start background maintenance scheduler for BBolt memory.
	s.stopCh = make(chan struct{})
	if mgr, err := s.blockManager(); err == nil {
		startMaintenanceScheduler(mgr, s.stopCh, s.goBackground)
		startSleepTimeEngine(mgr, s.stopCh, s.goBackground)
	}

	// Start auto-indexer for watched directories (env: GLEANN_AUTO_INDEX_DIRS).
	s.startAutoIndexer()

	// Older versions recorded the temporary folder of each upload in the vault
	// (the folder is deleted right after the build); drop those records.
	// Tracked so Stop waits until the vault is released again.
	s.goBackground(func() {
		prefix := filepath.Join(os.TempDir(), uploadTempPrefix)
		if n, err := indexing.PruneTrackedPaths(s.lifetime(), prefix); err != nil {
			log.Printf("vault: pruning upload records: %v", err)
		} else if n > 0 {
			log.Printf("vault: removed %d records of past upload folders", n)
		}
	})

	srv := s.server
	s.startMu.Unlock()

	for _, w := range s.proxyHeaderWarnings() {
		log.Printf("WARNING: %s", w)
	}
	for _, w := range s.proxyUpstreamWarnings() {
		s.warnUpstreamOnce(w)
	}
	log.Printf("gleann server starting on %s", s.addr)
	// A Stop that ran during set-up has already shut srv down: ListenAndServe
	// then returns http.ErrServerClosed at once.
	return srv.ListenAndServe()
}

// Stop gracefully shuts down the server.
//
// Order matters: the HTTP server is shut down first so no new requests
// arrive and in-flight handlers drain; then background workers and pools
// are stopped, cached searchers closed, and finally the auto-indexer.
func (s *Server) Stop(ctx context.Context) error {
	var shutdownErr error
	s.startMu.Lock()
	srv, stopCh := s.server, s.stopCh
	s.stopped = true
	s.startMu.Unlock()
	s.mcpMu.Lock()
	mcpBackend := s.mcpBackend
	s.mcpBackend = nil
	s.mcpMu.Unlock()
	if mcpBackend != nil {
		// Cancel in-flight MCP builds before draining HTTP requests so a
		// blocked upload or sync returns promptly; close the pools only after
		// the HTTP server has drained.
		mcpBackend.CancelInFlight()
	}
	if srv != nil {
		shutdownErr = srv.Shutdown(ctx)
	}
	if mcpBackend != nil {
		mcpBackend.Close()
	}
	s.altTransport.closeIdle()

	// Signal background goroutines to stop and cancel lifetime-bound work
	// (self-exec'd builds, downloads, searcher loads).
	s.stopOnce.Do(func() {
		if stopCh != nil {
			close(stopCh)
		}
	})
	s.lifetime()
	s.lifeCancel()

	// Stop the watcher first and wait (bounded by ctx) for a sync it is
	// running: that sync writes the index and the graph database, which the
	// steps below close, and the process must not exit under it.
	if ai := s.getAutoIndexer(); ai != nil {
		ai.Stop()
		if err := ai.Wait(ctx); err != nil {
			log.Printf("server stop: %v", err)
		}
	}

	if s.bgManager != nil {
		s.bgManager.Stop()
	}
	s.closePluginManager()
	if s.graphPool != nil {
		s.graphPool.closeAll()
	}
	s.stopMemoryPool(ctx)

	// Wait (bounded by ctx) for tracked background goroutines (including the
	// maintenance scheduler) BEFORE closing blockMem BBolt/SQLite handles.
	waitDone := make(chan struct{})
	go func() {
		s.bgWG.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-ctx.Done():
		log.Printf("server stop: background tasks did not finish: %v", ctx.Err())
	}
	s.closeBlockMem()

	// Drop cached searchers and clear memoryPool entity handles so they pick
	// up the new embedder/config lazily.
	s.invalidateAllSearchers()
	if s.memoryPool != nil {
		s.memoryPool.mu.Lock()
		s.memoryPool.handles = make(map[string]gleann.MemoryService)
		s.memoryPool.mu.Unlock()
	}

	if ai := s.getAutoIndexer(); ai != nil {
		ai.Stop()
	}
	if s.bus != nil {
		_ = s.bus.Close()
	}
	return shutdownErr
}

// startAutoIndexer initializes the background auto-indexer.
// It reads GLEANN_AUTO_INDEX_DIRS (format: "name1:dir1,name2:dir2") to
// determine which indexes to watch for file changes.
func (s *Server) startAutoIndexer() {
	ai, err := s.newAutoIndexer()
	if err != nil {
		log.Printf("auto-indexer: init failed: %v", err)
		return
	}

	dirsEnv := os.Getenv("GLEANN_AUTO_INDEX_DIRS")
	if dirsEnv != "" {
		for _, pair := range strings.Split(dirsEnv, ",") {
			parts := strings.SplitN(strings.TrimSpace(pair), ":", 2)
			if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
				continue
			}
			if err := ai.Watch(parts[0], parts[1]); err != nil {
				log.Printf("auto-indexer: watch env %q→%q failed: %v", parts[0], parts[1], err)
			} else {
				log.Printf("auto-indexer: watching env %q → %s", parts[0], parts[1])
			}
		}
	}

	// Also watch indexes that have AutoWatch = true in their metadata
	indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
	if err == nil {
		for _, idx := range indexes {
			if idx.AutoWatch && idx.SourceDir != "" {
				if err := ai.Watch(idx.Name, idx.SourceDir); err != nil {
					log.Printf("auto-indexer: persistent watch %q→%q failed: %v", idx.Name, idx.SourceDir, err)
				} else {
					log.Printf("auto-indexer: watching persistent %q → %s", idx.Name, idx.SourceDir)
				}
			}
		}
	}

	// Start even with no watches yet: handleWatch adds watches to this same
	// indexer later, and its loops must already be running. The lifetime
	// context makes Stop cancel any sync the watcher started.
	ai.Start(s.lifetime())
	// Keep the autoIndexer around (even with no watches) so we can add
	// watches dynamically later.
	s.aiMu.Lock()
	s.autoIndexer = ai
	s.aiMu.Unlock()
}

// newAutoIndexer creates the server's auto-indexer with the real sync
// callback wired (watch changes are synced into the index, not just counted).
func (s *Server) newAutoIndexer() (*background.AutoIndexer, error) {
	return background.NewAutoIndexer(s.bgManager, background.AutoIndexConfig{
		IndexDir:    s.cfg().IndexDir,
		ExcludeDirs: gleannDataDirs(),
		OnChange:    s.autoSyncOnChange,
		IsBusy: func(err error) bool {
			return errors.Is(err, indexing.ErrIndexLocked) || errors.Is(err, store.ErrLockTimeout)
		},
	})
}

// gleannDataDirs lists the directories gleann itself writes to besides the
// index directory (config and models, memory, conversations, caches, packs).
// A watched source tree that contains one of them must not sync on gleann's
// own writes.
func gleannDataDirs() []string {
	var dirs []string
	if d, err := configpath.GetConfigDir(); err == nil {
		dirs = append(dirs, d)
	}
	dirs = append(dirs, filepath.Dir(memory.DefaultStorePath()))
	for _, k := range []string{"GLEANN_CONVERSATIONS_DIR", "GLEANN_MULTIMODAL_CACHE_DIR", "GLEANN_PACKS_DIR"} {
		if v := os.Getenv(k); v != "" {
			dirs = append(dirs, v)
		}
	}
	return dirs
}

// autoSyncOnChange is the AutoIndexer's OnChange: autoSyncIndex, or the test
// hook that replaces it.
func (s *Server) autoSyncOnChange(ctx context.Context, indexName string, files []string) error {
	if s.autoSyncHook != nil {
		return s.autoSyncHook(ctx, indexName, files)
	}
	return s.autoSyncIndex(ctx, indexName, files)
}

// autoSyncIndex applies one batch of watched file changes to an existing
// index (the AutoIndexer's OnChange). It runs the same incremental sync as
// `gleann index sync`, limited to the changed paths, under the server
// lifetime context; on success the cached searcher is dropped so the next
// query sees the new passages. A busy index lock is returned as
// indexing.ErrIndexLocked so the watcher re-queues the batch and retries.
func (s *Server) autoSyncIndex(ctx context.Context, indexName string, files []string) error {
	cfg := s.cfg()
	// The watched directory wins (an env watch may differ from the recorded
	// source); fall back to the index's recorded SourceDir.
	docsDir := ""
	if ai := s.getAutoIndexer(); ai != nil {
		docsDir = ai.WatchedDir(indexName)
	}
	if docsDir == "" {
		meta, err := gleann.GetIndexMeta(cfg.IndexDir, indexName)
		if err != nil {
			if s.dropIfGone(indexName, err) {
				return nil
			}
			return fmt.Errorf("looking up index %q: %w", indexName, err)
		}
		docsDir = meta.SourceDir
	}
	if docsDir == "" {
		return fmt.Errorf("%w: %q", indexing.ErrNoSourceDir, indexName)
	}

	// The graph database admits one writer; release the pooled handles so
	// the sync can write the graph (they reopen on the next query).
	if s.graphPool != nil {
		s.graphPool.close(indexName)
	}
	var out bytes.Buffer
	opts := indexing.SyncOptions{
		Options: indexing.Options{Config: cfg, Stdout: &out, Stderr: &out},
		Name:    indexName,
		DocsDir: docsDir,
	}
	res, err := indexing.SyncChanged(ctx, opts, files)
	if res != nil || errors.Is(err, indexing.ErrGraphUpdate) {
		// A sync that failed after updating the passages (graph write) still
		// changed what a search returns: drop the cached searcher either way.
		s.invalidateSearcher(indexName)
	}
	if err != nil {
		if s.dropIfGone(indexName, err) {
			return nil
		}
		if tail := strings.TrimSpace(lastLines(out.String(), 20)); tail != "" {
			return fmt.Errorf("%w: %s", err, tail)
		}
		return err
	}
	if !res.UpToDate {
		log.Printf("auto-index: synced %q (%d changed, %d deleted)", indexName, len(res.Changed), len(res.Deleted))
	}
	return nil
}

// dropIfGone stops watching an index that no longer exists (deleted by
// another process) and reports true, so its changes stop producing failing
// tasks.
func (s *Server) dropIfGone(indexName string, err error) bool {
	if !errors.Is(err, gleann.ErrIndexNotFound) && !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if _, serr := os.Lstat(filepath.Join(s.cfg().IndexDir, indexName)); !indexMissing(serr) {
		return false
	}
	if ai := s.getAutoIndexer(); ai != nil {
		ai.Unwatch(indexName)
	}
	log.Printf("auto-index: %q no longer exists, watch dropped", indexName)
	return true
}

// --- Handlers ---

// handleWatch toggles watch state for an index

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, gleann.BuildHealthInfo(s.version))
}

func (s *Server) handleListIndexes(w http.ResponseWriter, r *http.Request) {
	indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	clientTarget := r.Header.Get("X-Gleann-Target")
	if clientTarget == "" {
		clientTarget = r.Header.Get("X-Gleann-Index")
	}
	if clientTarget == "" {
		clientTarget = r.URL.Query().Get("target")
	}
	if clientTarget == "" {
		clientTarget = r.URL.Query().Get("index")
	}
	if clientTarget != "" {
		if err := gleann.ValidateName(clientTarget); err != nil {
			writeError(w, http.StatusBadRequest, "invalid client target: "+err.Error())
			return
		}
	}

	tagFilter := r.URL.Query().Get("tag")
	exposedOnly := r.URL.Query().Get("exposed_only") == "true"
	tagEnv := os.Getenv("GLEANN_TAGS")

	var filtered []gleann.IndexMeta
	for _, idx := range indexes {
		if clientTarget != "" && !strings.EqualFold(idx.Name, clientTarget) {
			continue
		}
		if tagFilter != "" && !idx.HasTag(tagFilter) {
			continue
		}
		if exposedOnly && !idx.IsMCPExposed() {
			continue
		}
		// GLEANN_TAGS is an operator-set isolation boundary, not a client
		// filter: it always applies, so no query parameter (the old
		// ?all=true "admin" bypass) can widen the list. This matches
		// isIndexAccessibleMeta and checkIndexAccess on the other paths.
		if tagEnv != "" {
			matched := false
			for _, t := range strings.Split(tagEnv, ",") {
				t = strings.TrimSpace(t)
				if t != "" && idx.HasTag(t) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		filtered = append(filtered, idx)
	}

	cfg, emb := s.cfgAndEmbedder()
	var embedderName string
	if emb != nil {
		embedderName = emb.ModelName()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"indexes":                  filtered,
		"storage":                  indexStorage(cfg.IndexDir, filtered),
		"count":                    len(filtered),
		"current_embedding_model":  embedderName,
		"current_embedding_models": activeEmbeddingModels(embedderName, cfg),
	})
}

// activeEmbeddingModels lists every embedding model the server can search with:
// the general embedder plus the dedicated code/doc models, which are resolved
// per index. Clients use it to decide whether an index needs a rebuild.
func activeEmbeddingModels(general string, cfg gleann.Config) []string {
	var models []string
	seen := make(map[string]bool)
	for _, m := range []string{general, cfg.CodeEmbeddingModel, cfg.DocEmbeddingModel} {
		if m != "" && !seen[m] {
			seen[m] = true
			models = append(models, m)
		}
	}
	return models
}

func (s *Server) handleGetIndex(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	searcher, release, err := s.acquireSearcher(r.Context(), name)
	if err != nil {
		writeSearcherError(w, r, name, err)
		return
	}
	defer release()

	writeJSON(w, http.StatusOK, searcher.Meta())
}

type patchIndexRequest struct {
	Tags        *[]string `json:"tags,omitempty"`
	Description *string   `json:"description,omitempty"`
	MCPExposed  *bool     `json:"mcp_exposed,omitempty"`
}

// indexMissing reports whether err from reading an index's metadata means the
// index does not exist: no metadata file, or a plain file where the index
// directory should be (GET answers 404 for both).
func indexMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func (s *Server) handlePatchIndex(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	var req patchIndexRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	if req.Tags != nil {
		norm := gleann.NormalizeTags(*req.Tags)
		req.Tags = &norm
		if err := checkRequestedTags(*req.Tags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}

	// One read-modify-write under the per-index lock: the metadata is read,
	// changed and written without another update (or a second read of ours)
	// interleaving. A not-exist error from the read is a missing index (404); one
	// from the write (ErrIndexMetaWrite) is a server fault.
	meta, err := gleann.UpdateIndexMetaResult(s.cfg().IndexDir, name, func(meta *gleann.IndexMeta) {
		if req.Tags != nil {
			meta.Tags = *req.Tags
		}
		if req.Description != nil {
			meta.Description = *req.Description
		}
		if req.MCPExposed != nil {
			meta.MCPExposed = req.MCPExposed
		}
	})
	if err != nil {
		if indexMissing(err) && !errors.Is(err, gleann.ErrIndexMetaWrite) {
			writeError(w, http.StatusNotFound, fmt.Sprintf("index %q not found", name))
		} else {
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to update index metadata: %v", err))
		}
		return
	}

	// Drop the cached searcher so the next request reloads it with the new
	// metadata (mutating the shared searcher in place would race with
	// concurrent readers).
	s.invalidateSearcher(name)

	writeJSON(w, http.StatusOK, meta)
}

type searchRequest struct {
	Query string `json:"query"`
	TopK  int    `json:"top_k,omitempty"`
	// HybridAlpha is a pointer so that 0 (lexical only) differs from absent
	// (the configured weight).
	HybridAlpha         *float32 `json:"hybrid_alpha,omitempty"`
	MinScore            float32  `json:"min_score,omitempty"`
	EfSearch            int      `json:"ef_search,omitempty"`
	RecomputeEmbeddings bool     `json:"recompute_embeddings,omitempty"`
	Rerank              *bool    `json:"rerank,omitempty"`
	RerankModel         string   `json:"rerank_model,omitempty"`
	RerankPool          int      `json:"rerank_pool,omitempty"` // candidates sent to the reranker (default 20 built-in, max(4*top_k, 50) for a server)
	// RerankerConfig overrides the saved reranker settings (base_url, max_doc_chars) for this request.
	RerankerConfig  *rerankerRequest        `json:"reranker_config,omitempty"`
	MetadataFilters []gleann.MetadataFilter `json:"metadata_filters,omitempty"`
	FilterLogic     string                  `json:"filter_logic,omitempty"`
	GraphContext    bool                    `json:"graph_context,omitempty"`
	IncludeTests    bool                    `json:"include_tests,omitempty"`
	Kind            string                  `json:"kind,omitempty"`
	// OnePerFile keeps at most one result per source file, widening retrieval
	// first so the surviving hits stay relevant (parity with the CLI's
	// --one-per-file).
	OnePerFile bool `json:"one_per_file,omitempty"`
	// DocPrior enables opt-in document-level prior fusion and title/source/year boost.
	DocPrior bool `json:"doc_prior,omitempty"`
	// DocPriorWeight sets the blend weight in [0, 0.5] when DocPrior is enabled.
	DocPriorWeight *float32 `json:"doc_prior_weight,omitempty"`
	// Fusion selects the hybrid fusion algorithm: "rrf" (default) or "convex" ("cc").
	Fusion string `json:"fusion,omitempty"`
	// AdaptiveAlpha enables query-adaptive lowering of hybrid_alpha.
	AdaptiveAlpha bool `json:"adaptive_alpha,omitempty"`
	// Expand enables HyDE query expansion: the LLM sketches code for the
	// question and the search uses it too (+1-3 s; ignored for identifiers).
	Expand bool `json:"expand,omitempty"`
}

// validHybridAlpha refuses a request weight outside [0, 1].
func validHybridAlpha(a *float32) error {
	if a != nil && (math.IsNaN(float64(*a)) || *a < 0 || *a > 1) {
		return fmt.Errorf("hybrid_alpha must be between 0 and 1, got %v", *a)
	}
	return nil
}

// validDocPriorWeight refuses a doc_prior_weight outside [0, 0.5].
func validDocPriorWeight(w *float32) error {
	if w != nil && (math.IsNaN(float64(*w)) || *w < 0 || *w > 0.5) {
		return fmt.Errorf("doc_prior_weight must be between 0 and 0.5, got %v", *w)
	}
	return nil
}

// validFusion refuses an unknown hybrid fusion mode.
func validFusion(mode string) error {
	if mode != "" && !gleann.IsValidFusionMode(mode) {
		return fmt.Errorf("fusion must be rrf or convex, got %q", mode)
	}
	return nil
}

// hybridAlphaRequest is the search option for a request's hybrid_alpha:
// none when it is absent (the configured weight applies), else the weight,
// including 0 (lexical only), which used to be ignored.
func hybridAlphaRequest(a *float32) (gleann.SearchOption, bool) {
	if a == nil {
		return nil, false
	}
	return gleann.WithHybridAlpha(*a), true
}

type searchResponse struct {
	Results []gleann.SearchResult `json:"results"`
	Count   int                   `json:"count"`
	QueryMs int64                 `json:"query_ms"`
	// Warnings lists problems with the index that make the results unreliable
	// (for example passage IDs damaged by an older version); see
	// `gleann index repair`.
	Warnings []string `json:"warnings,omitempty"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	var req searchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	if req.Query == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	if err := validHybridAlpha(req.HybridAlpha); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validDocPriorWeight(req.DocPriorWeight); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validFusion(req.Fusion); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := gleann.ValidateMetadataFilters(req.MetadataFilters); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	searcher, release, err := s.acquireSearcher(r.Context(), name)
	if err != nil {
		writeSearcherError(w, r, name, err)
		return
	}
	defer release()

	start := time.Now()

	var opts []gleann.SearchOption
	if req.TopK > 0 {
		opts = append(opts, gleann.WithTopK(req.TopK))
	}
	if o, ok := hybridAlphaRequest(req.HybridAlpha); ok {
		opts = append(opts, o)
	}
	if req.MinScore > 0 {
		opts = append(opts, gleann.WithMinScore(req.MinScore))
	}
	if len(req.MetadataFilters) > 0 {
		opts = append(opts, gleann.WithMetadataFilter(req.MetadataFilters...))
	}
	if req.FilterLogic != "" {
		opts = append(opts, gleann.WithFilterLogic(req.FilterLogic))
	}
	if req.GraphContext {
		opts = append(opts, gleann.WithGraphContext(true))
	}
	if req.IncludeTests {
		opts = append(opts, gleann.WithIncludeTests(true))
	}
	if req.Kind != "" {
		opts = append(opts, gleann.WithKind(req.Kind))
	}
	if req.OnePerFile {
		opts = append(opts, gleann.WithOnePerFile(true))
	}
	if req.DocPrior {
		opts = append(opts, gleann.WithDocPrior(true))
	}
	if req.DocPriorWeight != nil {
		opts = append(opts, gleann.WithDocPriorWeight(*req.DocPriorWeight))
	}
	if req.Fusion != "" {
		opts = append(opts, gleann.WithFusion(gleann.NormalizeFusionMode(req.Fusion)))
	}
	if req.AdaptiveAlpha {
		opts = append(opts, gleann.WithAdaptiveAlpha(true))
	}

	// Set up per-request reranker if requested.
	notes := &rerankNotes{}
	cfg := s.cfg()
	useRerank := cfg.SearchConfig.UseReranker
	if req.Rerank != nil {
		useRerank = *req.Rerank
	}
	if useRerank {
		if err := req.RerankerConfig.apply(&cfg, callerIsAdmin(r)); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		rerankerCfg := gleann.ResolveRerankerConfig(cfg, req.RerankModel)
		opts = append(opts, gleann.WithCustomReranker(gleann.NewReranker(rerankerCfg)), gleann.WithRerankWarnings(notes.add))
		if req.RerankPool > 0 {
			opts = append(opts, gleann.WithRerankPool(req.RerankPool))
		}
	}

	if cfg := s.cfg(); req.Expand || cfg.SearchConfig.Expand {
		opts = append(opts, gleann.WithQueryExpander(s.queryExpander(cfg)))
	}

	var status gleann.SearchStatus // whether this search fell back to BM25
	opts = append(opts, gleann.WithSearchStatus(&status))
	results, err := searcher.Search(r.Context(), req.Query, opts...)
	if errors.Is(err, gleann.ErrIndexChanged) {
		status.Reset()
		// Another process published the index while this query ran: the
		// searcher is stale now, so take a fresh one and run the query once more.
		release()
		if searcher, release, err = s.acquireSearcher(r.Context(), name); err != nil {
			serverMetrics.RecordSearch(time.Since(start), true)
			writeSearcherError(w, r, name, err)
			return
		}
		defer release()
		results, err = searcher.Search(r.Context(), req.Query, opts...)
	}
	if err != nil {
		serverMetrics.RecordSearch(time.Since(start), true)
		writeError(w, http.StatusInternalServerError, "search failed: "+err.Error())
		return
	}

	serverMetrics.RecordSearch(time.Since(start), false)
	s.publish(eventbus.TopicSearchCompleted, map[string]any{
		"index":    name,
		"query":    req.Query,
		"top_k":    req.TopK,
		"results":  len(results),
		"query_ms": time.Since(start).Milliseconds(),
	})

	warnings := searcher.Warnings()
	if lw := status.LexicalWarning(); lw != "" {
		warnings = append(warnings, lw)
	}
	warnings = append(warnings, notes.all()...)
	writeJSON(w, http.StatusOK, searchResponse{
		Results:  results,
		Count:    len(results),
		QueryMs:  time.Since(start).Milliseconds(),
		Warnings: warnings,
	})
}

type askRequest struct {
	Question       string   `json:"question"`
	TopK           int      `json:"top_k,omitempty"`
	LLMModel       string   `json:"llm_model,omitempty"`
	LLMProvider    string   `json:"llm_provider,omitempty"`
	SystemPrompt   string   `json:"system_prompt,omitempty"`
	Role           string   `json:"role,omitempty"`
	ConversationID string   `json:"conversation_id,omitempty"`
	Stream         bool     `json:"stream,omitempty"`
	VisionRAG      bool     `json:"vision_rag,omitempty"`
	Images         []string `json:"images,omitempty"`
	Format         any      `json:"format,omitempty"`
	// Cite links each answer sentence to the context passage it is closest
	// to (gleann.Attribute) and returns the result in "citations".
	Cite bool `json:"cite,omitempty"`
	// Expand enables HyDE query expansion for the retrieval step (see
	// searchRequest.Expand); the expand setting turns it on by default.
	Expand bool `json:"expand,omitempty"`
	// TreeSearch enables two-stage hybrid + LLM TOC tree navigation for long
	// structured documents. nil inherits rag.context.tree_search.enabled from
	// config; an explicit true/false overrides it for this request.
	TreeSearch *bool `json:"tree_search,omitempty"`
	// Rerank overrides the saved reranker setting for this request: true enables
	// reranking, false disables it, nil inherits config.SearchConfig.UseReranker.
	Rerank         *bool            `json:"rerank,omitempty"`
	RerankModel    string           `json:"rerank_model,omitempty"`
	RerankPool     int              `json:"rerank_pool,omitempty"`
	RerankerConfig *rerankerRequest `json:"reranker_config,omitempty"`
	// StrictRerank fails the request if reranking fails instead of falling back
	// to first-stage ranking.
	StrictRerank bool `json:"strict_rerank,omitempty"`
	// ContextBudget enables strictly submodular CELF-knapsack budgeted context
	// selection with the given token budget (> 0).
	ContextBudget int `json:"context_budget,omitempty"`
	// ContextMode overrides rag.context.mode for this request:
	// auto|expand|budget|none.
	ContextMode string `json:"context_mode,omitempty"`
	// Temperature optionally overrides the chat temperature for this request.
	Temperature *float64 `json:"temperature,omitempty"`
	// Pipeline ablation overrides for this request.
	DisableParentMerge *bool `json:"disable_parent_merge,omitempty"`
	DisableCrossRef    *bool `json:"disable_crossref,omitempty"`
	PreserveTopM       *int  `json:"preserve_top_m,omitempty"`
}

type askResponse struct {
	Answer string `json:"answer"`
	// Sources are exactly the passages given to the LLM as context, in the
	// [1]..[n] order of the prompt.
	Sources            []gleann.SearchResult        `json:"sources"`
	Citations          *gleann.Citations            `json:"citations,omitempty"`
	RetrievalPath      string                       `json:"retrieval_path,omitempty"`
	TreeFallbackReason string                       `json:"tree_fallback_reason,omitempty"`
	BudgetReport       *gleann.BudgetedSelectReport `json:"budget_report,omitempty"`
	Trace              *gleann.RAGTrace             `json:"trace,omitempty"`
	Warnings           []string                     `json:"warnings,omitempty"`
	QueryMs            int64                        `json:"query_ms"`
}

func (s *Server) handleAsk(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	var req askRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	if req.Question == "" {
		writeError(w, http.StatusBadRequest, "question is required")
		return
	}

	// Also support ?stream=true query param.
	if r.URL.Query().Get("stream") == "true" {
		req.Stream = true
	}

	searcher, release, err := s.acquireSearcher(r.Context(), name)
	if err != nil {
		writeSearcherError(w, r, name, err)
		return
	}
	defer release()

	chatConfig := gleann.DefaultChatConfig()
	// Apply server config defaults.
	cfg := s.cfg()
	if cfg.LLMModel != "" {
		chatConfig.Model = cfg.LLMModel
	}
	if cfg.LLMProvider != "" {
		chatConfig.Provider = gleann.LLMProvider(cfg.LLMProvider)
	}

	if req.LLMModel != "" {
		chatConfig.Model = req.LLMModel
	}
	if req.LLMProvider != "" {
		chatConfig.Provider = gleann.LLMProvider(req.LLMProvider)
	}

	// Remove default max tokens limit for server endpoints unless configured.
	chatConfig.MaxTokens = -1
	if cfg.MaxTokens > 0 {
		chatConfig.MaxTokens = cfg.MaxTokens
	}
	if cfg.SystemPrompt != "" {
		chatConfig.SystemPrompt = cfg.SystemPrompt
	}
	if cfg.Temperature != nil {
		chatConfig.Temperature = *cfg.Temperature
	}
	if cfg.RepeatPenalty > 0 {
		chatConfig.RepeatPenalty = cfg.RepeatPenalty
	}

	if req.SystemPrompt != "" {
		chatConfig.SystemPrompt = req.SystemPrompt
	}
	if req.Temperature != nil {
		chatConfig.Temperature = *req.Temperature
	}
	if req.Format != nil {
		chatConfig.Format = req.Format
	}
	// RAG pipeline defaults from saved config, then per-request ablation overrides.
	rag := gleann.DefaultRAGConfig()
	if cfg.RAG != nil {
		rag = *cfg.RAG
	}
	chatConfig.DisableParentMerge = !rag.Graph.ParentMerge
	chatConfig.DisableCrossRef = !rag.Graph.CrossRef
	chatConfig.ContextMode = rag.Context.Mode
	chatConfig.PreserveTopM = rag.Context.PreserveTopM
	chatConfig.Trace = rag.Context.Trace
	chatConfig.PromptOverheadTokens = rag.Context.PromptOverheadTokens
	chatConfig.CELFAlpha = rag.Context.CELF.Alpha
	chatConfig.CELFGamma = rag.Context.CELF.Gamma
	chatConfig.CELFCrossRefLambda = rag.Context.CELF.CrossRefLambda
	chatConfig.CELFCrossRefDecay = rag.Graph.CrossRefDecay
	chatConfig.CELFMaxCrossRefHops = rag.Graph.CrossRefMaxHops
	chatConfig.DisableVectorSimilarity = !rag.Context.CELF.VectorSimilarity
	chatConfig.MaxSectionChars = rag.Graph.MaxSectionChars
	chatConfig.MaxTotalChars = rag.Graph.MaxTotalChars
	chatConfig.CrossRefMaxRefs = rag.Graph.CrossRefMaxRefs
	chatConfig.CrossRefScanTopK = rag.Graph.CrossRefScanTopK
	if rag.Context.TokenBudget > 0 {
		chatConfig.ContextBudget = rag.Context.TokenBudget
	}
	// Legacy Pipeline projection (kept for older config files that used it).
	if cfg.Pipeline.DisableParentMerge {
		chatConfig.DisableParentMerge = true
	}
	if cfg.Pipeline.DisableCrossRef {
		chatConfig.DisableCrossRef = true
	}
	if cfg.Pipeline.PreserveTopM != nil {
		chatConfig.PreserveTopM = *cfg.Pipeline.PreserveTopM
	}
	if req.ContextBudget > 0 {
		chatConfig.ContextBudget = req.ContextBudget
	}
	if req.ContextMode != "" {
		chatConfig.ContextMode = req.ContextMode
	}
	if req.DisableParentMerge != nil {
		chatConfig.DisableParentMerge = *req.DisableParentMerge
	}
	if req.DisableCrossRef != nil {
		chatConfig.DisableCrossRef = *req.DisableCrossRef
	}
	if req.PreserveTopM != nil {
		chatConfig.PreserveTopM = *req.PreserveTopM
	}

	// Resolve named role to system prompt.
	if req.Role != "" && req.SystemPrompt == "" {
		reg := roles.DefaultRegistry()
		if prompt, err := reg.SystemPrompt(req.Role); err == nil {
			chatConfig.SystemPrompt = prompt
		}
	}

	// Endpoint and key follow the final provider: a request that switches
	// to openai gets openai_base_url and the OpenAI key (or fails when no
	// endpoint is set), never the Ollama host.
	cfg.ApplyChatEndpoint(&chatConfig)
	chat := gleann.NewChat(searcher, chatConfig)

	// Restore conversation history if continuing.
	if req.ConversationID != "" {
		convStore := conversations.DefaultStore()
		conv, err := convStore.Load(req.ConversationID)
		if err == nil {
			for _, m := range conv.Messages {
				chat.AppendHistory(gleann.ChatMessage{Role: m.Role, Content: m.Content})
			}
		}
	}

	var opts []gleann.SearchOption
	if req.TopK > 0 {
		opts = append(opts, gleann.WithTopK(req.TopK))
	}
	notes := &rerankNotes{}
	useRerank := cfg.SearchConfig.UseReranker
	if req.Rerank != nil {
		useRerank = *req.Rerank
	}
	if useRerank {
		rcfg := cfg
		if err := req.RerankerConfig.apply(&rcfg, callerIsAdmin(r)); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		rerankerCfg := gleann.ResolveRerankerConfig(rcfg, req.RerankModel)
		opts = append(opts, gleann.WithCustomReranker(gleann.NewReranker(rerankerCfg)), gleann.WithRerankWarnings(notes.add))
		if req.RerankPool > 0 {
			opts = append(opts, gleann.WithRerankPool(req.RerankPool))
		}
		if req.StrictRerank {
			opts = append(opts, gleann.WithStrictRerank(true))
		}
	}
	if req.Expand || cfg.SearchConfig.Expand {
		opts = append(opts, gleann.WithQueryExpander(s.queryExpander(cfg)))
	}
	var searchStatus gleann.SearchStatus
	opts = append(opts, gleann.WithSearchStatus(&searchStatus))

	serverMetrics.RecordAsk()

	if req.Stream {
		s.handleAskStream(w, r, chat, req, name, opts, &searchStatus, notes)
		return
	}

	visionImages := req.Images
	if visionImages == nil {
		visionImages = []string{}
	}
	if req.VisionRAG {
		meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, name)
		if err == nil && meta.SourceDir != "" {
			sources, _ := searcher.Search(r.Context(), req.Question, opts...)
			renderedPages := make(map[string]bool)

			for _, src := range sources {
				hasImg, _ := src.Metadata["has_image"].(bool)
				if !hasImg {
					continue
				}
				page, ok := src.Metadata["page"].(float64)
				if !ok {
					continue
				}
				relPath, _ := src.Metadata["source"].(string)
				if relPath != "" && strings.HasSuffix(strings.ToLower(relPath), ".pdf") &&
					!filepath.IsAbs(relPath) && filepath.IsLocal(relPath) {
					pageKey := fmt.Sprintf("%s:%d", relPath, int(page))
					if !renderedPages[pageKey] {
						absPath := filepath.Join(meta.SourceDir, relPath)
						if _, cerr := pathpolicy.Contain(absPath, []string{meta.SourceDir}); cerr != nil {
							fmt.Fprintf(os.Stderr, "VisionRAG: rejected out-of-root path %q: %v\n", relPath, cerr)
							continue
						}
						b64, err := multimodal.RenderPDFPageToBase64(absPath, int(page), 150)
						if err == nil && b64 != "" {
							visionImages = append(visionImages, b64)
							renderedPages[pageKey] = true
						} else {
							fmt.Fprintf(os.Stderr, "VisionRAG: failed to render %s page %d: %v\n", relPath, int(page), err)
						}
					}
				}
			}
		}
	}

	start := time.Now()

	// Capture the passages the LLM actually saw instead of searching again
	// (a second search could return different passages than the context).
	var sources []gleann.SearchResult
	chat.SetResultsHandler(func(rs []gleann.SearchResult) { sources = rs })

	var answer string
	var errAsk error
	treeSearch := effectiveTreeSearch(req, s.cfg())
	if len(visionImages) > 0 {
		answer, errAsk = chat.AskWithImages(r.Context(), req.Question, visionImages, opts...)
	} else if treeSearch {
		tsCfg := treeSearchConfigFor(s.cfg(), name)
		answer, _, _, errAsk = chat.AskWithTreeSearch(r.Context(), req.Question, tsCfg, opts...)
	} else {
		answer, errAsk = chat.Ask(r.Context(), req.Question, opts...)
	}

	if errAsk != nil {
		writeError(w, http.StatusInternalServerError, "ask failed: "+errAsk.Error())
		return
	}

	resp := askResponse{Answer: answer, Sources: sources, BudgetReport: chat.LastBudgetReport(), Trace: chat.LastTrace()}
	if treeSearch && len(sources) > 0 && sources[0].Metadata != nil {
		if rp, ok := sources[0].Metadata["retrieval_path"].(string); ok {
			resp.RetrievalPath = rp
		}
		if fr, ok := sources[0].Metadata["tree_fallback_reason"].(string); ok {
			resp.TreeFallbackReason = fr
		}
	}
	var warnings []string
	if lw := searchStatus.LexicalWarning(); lw != "" {
		warnings = append(warnings, lw)
	}
	warnings = append(warnings, notes.all()...)
	if len(warnings) > 0 {
		resp.Warnings = warnings
	}
	if req.Cite {
		pp, qp := searcher.EmbeddingPrefixes()
		if c, err := gleann.AttributeWithPrefixes(r.Context(), searcher.Embedder(), qp, pp, answer, sources, 0); err == nil {
			resp.Citations = &c
		}
	}
	resp.QueryMs = time.Since(start).Milliseconds()
	writeJSON(w, http.StatusOK, resp)
}

// handleAskStream streams LLM tokens via Server-Sent Events (SSE).
// Event format:
//
//	data: {"token": "partial text"}\n\n     (for each token)
//	data: [DONE]\n\n                         (final event)
func (s *Server) handleAskStream(w http.ResponseWriter, r *http.Request, chat *gleann.LeannChat, req askRequest, indexName string, opts []gleann.SearchOption, searchStatus *gleann.SearchStatus, notes *rerankNotes) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // Disable nginx buffering.
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	var answerBuf strings.Builder
	callback := func(token string) {
		if req.Cite {
			answerBuf.WriteString(token)
		}
		data, _ := json.Marshal(map[string]string{"token": token})
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	sendStatus := func(status string) {
		data, _ := json.Marshal(map[string]string{"status": status})
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	visionImages := req.Images
	if visionImages == nil {
		visionImages = []string{}
	}
	if req.VisionRAG {
		sendStatus("Analysing documents for visual context...")

		meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, indexName)
		if err == nil && meta.SourceDir != "" {
			sources, _ := chat.GetSearcher().Search(r.Context(), req.Question, opts...)
			renderedPages := make(map[string]bool)
			for _, src := range sources {
				hasImg, _ := src.Metadata["has_image"].(bool)
				if !hasImg {
					continue
				}
				page, ok := src.Metadata["page"].(float64)
				if !ok {
					continue
				}
				relPath, _ := src.Metadata["source"].(string)
				if relPath != "" && strings.HasSuffix(strings.ToLower(relPath), ".pdf") &&
					!filepath.IsAbs(relPath) && filepath.IsLocal(relPath) {
					pageKey := fmt.Sprintf("%s:%d", relPath, int(page))
					if !renderedPages[pageKey] {
						absPath := filepath.Join(meta.SourceDir, relPath)
						if _, cerr := pathpolicy.Contain(absPath, []string{meta.SourceDir}); cerr != nil {
							fmt.Fprintf(os.Stderr, "VisionRAG: rejected out-of-root path %q: %v\n", relPath, cerr)
							continue
						}
						sendStatus(fmt.Sprintf("Extracting image from %s (Page %d)...", filepath.Base(relPath), int(page)))
						b64, err := multimodal.RenderPDFPageToBase64(absPath, int(page), 150)
						if err == nil && b64 != "" {
							visionImages = append(visionImages, b64)
							renderedPages[pageKey] = true
						}
					}
				}
			}
		}

		if len(visionImages) > 0 {
			sendStatus(fmt.Sprintf("Sending %d image(s) to multimodal model...", len(visionImages)))
		} else {
			sendStatus("No relevant images found, falling back to text search.")
		}
	}

	var sources []gleann.SearchResult
	var err error
	treeSearch := effectiveTreeSearch(req, s.cfg())
	if len(visionImages) > 0 {
		sources, err = chat.AskStreamWithImages(r.Context(), req.Question, visionImages, callback, opts...)
	} else if treeSearch {
		sendStatus("Navigating document table of contents...")
		tsCfg := treeSearchConfigFor(s.cfg(), indexName)
		sources, _, err = chat.AskStreamWithTreeSearch(r.Context(), req.Question, tsCfg, callback, opts...)
	} else {
		sources, err = chat.AskStream(r.Context(), req.Question, callback, opts...)
	}

	if err != nil {
		errData, _ := json.Marshal(map[string]string{"error": err.Error()})
		fmt.Fprintf(w, "data: %s\n\n", errData)
		flusher.Flush()
	} else {
		payload := map[string]any{}
		if len(sources) > 0 {
			payload["sources"] = sources
		}
		if br := chat.LastBudgetReport(); br != nil {
			payload["budget_report"] = br
		}
		if tr := chat.LastTrace(); tr != nil {
			payload["trace"] = tr
		}
		var warnings []string
		if searchStatus != nil {
			if lw := searchStatus.LexicalWarning(); lw != "" {
				warnings = append(warnings, lw)
			}
		}
		if notes != nil {
			warnings = append(warnings, notes.all()...)
		}
		if len(warnings) > 0 {
			payload["warnings"] = warnings
		}
		if req.Cite && len(sources) > 0 && answerBuf.Len() > 0 {
			if ls, ok := chat.GetSearcher().(*gleann.LeannSearcher); ok && ls != nil {
				pp, qp := ls.EmbeddingPrefixes()
				if c, cerr := gleann.AttributeWithPrefixes(r.Context(), ls.Embedder(), qp, pp, answerBuf.String(), sources, 0); cerr == nil {
					payload["citations"] = &c
				}
			}
		}
		if len(payload) > 0 {
			srcData, _ := json.Marshal(payload)
			fmt.Fprintf(w, "data: %s\n\n", srcData)
			flusher.Flush()
		}
	}

	// Save the conversation history only when the stream completed without error,
	// preserving CreatedAt when continuing an existing conversation.
	if err == nil {
		convStore := conversations.DefaultStore()
		var convID string
		var title string
		createdAt := time.Now()
		if req.ConversationID != "" {
			convID = req.ConversationID
			if existing, lerr := convStore.Load(convID); lerr == nil {
				title = existing.Title
				if !existing.CreatedAt.IsZero() {
					createdAt = existing.CreatedAt
				}
			}
		} else {
			title = req.Question
			if len(title) > 50 {
				title = title[:47] + "..."
			}
		}

		chatHistory := chat.History()
		var msgs []conversations.Message
		for _, m := range chatHistory {
			msgs = append(msgs, conversations.Message{
				Role:    m.Role,
				Content: m.Content,
			})
		}

		conv := &conversations.Conversation{
			ID:        convID,
			Title:     title,
			Indexes:   []string{indexName},
			Model:     chat.Config().Model,
			Messages:  msgs,
			CreatedAt: createdAt,
			UpdatedAt: time.Now(),
		}

		if serr := convStore.Save(conv); serr == nil {
			convData, _ := json.Marshal(map[string]string{"conversation_id": conv.ID})
			fmt.Fprintf(w, "data: %s\n\n", convData)
			flusher.Flush()
		} else {
			log.Printf("Failed to save conversation: %v", serr)
		}
	}

	fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
}

type buildRequest struct {
	Texts       []string       `json:"texts"`
	Items       []gleann.Item  `json:"items,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
	Description string         `json:"description,omitempty"`
	MCPExposed  *bool          `json:"mcp_exposed,omitempty"`
	Backend     string         `json:"backend,omitempty"`
}

func (s *Server) handleBuild(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	var req buildRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}
	req.Tags = gleann.NormalizeTags(req.Tags)
	// Under GLEANN_TAGS a refused request is answered before any lock file is
	// created; the check is repeated under the lock below.
	if len(allowedTags()) > 0 {
		if err := s.checkIndexCreateAccess(r, name, req.Tags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	// One build per index at a time, in this process and across processes (the
	// same lock as the CLI's build and sync, <name>.lock). Two requests for one
	// name used to overlap and fail with "assigning slots"; a CLI build running
	// at the same time answers 409. The access and existence check of a create
	// and the create itself happen while holding it, so two creates cannot both
	// pass the check; the second one sees the first one's index.
	unlock, err := indexing.LockIndexRemovable(r.Context(), s.cfg().IndexDir, name)
	if err != nil {
		if errors.Is(err, indexing.ErrIndexLocked) {
			writeError(w, http.StatusConflict, fmt.Sprintf("index %q is being built or synced by another gleann process; retry when it finishes", name))
			return
		}
		writeError(w, http.StatusServiceUnavailable, "waiting for a concurrent build of this index: "+err.Error())
		return
	}
	// A failed create removes the partial index while holding the lock; the
	// lock file goes with it, removed under the lock (never after the release:
	// a process that locked the file meanwhile would then hold a file that is
	// no longer at the path).
	var removeLockFile bool
	defer func() { unlock(removeLockFile) }()
	// A build may create the index: under GLEANN_TAGS that needs an allowed tag
	// in the request (it is stored with the index).
	if err := s.checkIndexCreateAccess(r, name, req.Tags); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	// ...and may not move the index to another tenant.
	if len(req.Tags) > 0 {
		if err := checkRequestedTags(req.Tags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}

	if req.Backend != "" {
		if _, err := gleann.GetBackend(req.Backend); err != nil {
			writeError(w, http.StatusBadRequest, "unknown backend: "+req.Backend)
			return
		}
	}

	// Build items from texts or use provided items.
	var items []gleann.Item
	if len(req.Items) > 0 {
		items = req.Items
	} else if len(req.Texts) > 0 {
		items = make([]gleann.Item, len(req.Texts))
		for i, text := range req.Texts {
			items[i] = gleann.Item{Text: text, Metadata: req.Metadata}
		}
	} else {
		writeError(w, http.StatusBadRequest, "texts or items required")
		return
	}

	cfg, emb := s.cfgAndEmbedder()
	if req.Backend != "" {
		cfg.Backend = req.Backend
	}
	if meta, err := gleann.GetIndexMeta(cfg.IndexDir, name); err == nil {
		if meta.EmbeddingModel != "" && meta.EmbeddingModel != emb.ModelName() {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("model mismatch: index uses '%s', current is '%s'. please delete index first", meta.EmbeddingModel, emb.ModelName()))
			return
		}
	}

	builder, err := gleann.NewBuilder(cfg, emb)
	if err != nil {
		writeInternalError(w, http.StatusInternalServerError, "create builder failed", err)
		return
	}

	// Governance fields travel with the build: the metadata write that creates
	// the index carries them, so there is no window (or failed second write)
	// that leaves an index without its tags.
	if len(req.Tags) > 0 || req.Description != "" || req.MCPExposed != nil {
		builder.SetMetaHook(func(meta *gleann.IndexMeta) {
			if len(req.Tags) > 0 {
				meta.Tags = req.Tags
			}
			if req.Description != "" {
				meta.Description = req.Description
			}
			if req.MCPExposed != nil {
				meta.MCPExposed = req.MCPExposed
			}
		})
	}

	// A restricted client's failed create must not leave a half-built index it
	// can neither see nor delete: remove what this request created.
	_, statErr := os.Lstat(filepath.Join(s.cfg().IndexDir, name))
	createdHere := len(allowedTags()) > 0 && indexMissing(statErr)

	start := time.Now()
	s.publish(eventbus.TopicIndexStarted, map[string]any{
		"index": name,
		"count": len(items),
	})
	if err := builder.Build(r.Context(), name, items); err != nil {
		if createdHere {
			removeLockFile = s.removePartialCreate(name, req.Tags)
		}
		serverMetrics.RecordBuild(time.Since(start), true)
		s.publish(eventbus.TopicIndexFailed, map[string]any{
			"index": name,
			"error": err.Error(),
		})
		writeInternalError(w, http.StatusInternalServerError, "build failed", err)
		return
	}
	buildDuration := time.Since(start)
	serverMetrics.RecordBuild(buildDuration, false)
	s.publish(eventbus.TopicIndexCompleted, map[string]any{
		"index":    name,
		"count":    len(items),
		"build_ms": buildDuration.Milliseconds(),
	})

	// Clear cached searcher (closed once in-flight requests release it).
	s.invalidateSearcher(name)

	// Notify webhooks.
	notifyWebhooks("build_complete", map[string]any{
		"index":   name,
		"count":   len(items),
		"buildMs": buildDuration.Milliseconds(),
	})

	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"name":    name,
		"count":   len(items),
		"buildMs": buildDuration.Milliseconds(),
	})
}

type updateIndexRequest struct {
	Sources  []string      `json:"sources"`
	DocsRoot string        `json:"docs_root,omitempty"`
	Items    []gleann.Item `json:"items,omitempty"`
}

func (s *Server) handleUpdateIndex(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}
	if s.denyIndexAccess(w, r, name) {
		return
	}

	var req updateIndexRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return
	}

	if len(req.Sources) == 0 && len(req.Items) == 0 {
		writeError(w, http.StatusBadRequest, "sources or items required for update")
		return
	}

	items := req.Items

	// If no explicit items were provided, read sources from disk under DocsRoot
	if len(items) == 0 && req.DocsRoot != "" {
		docsRoot, ok := s.containClientPath(w, req.DocsRoot)
		if !ok {
			return
		}
		for _, src := range req.Sources {
			// Sources are relative to docs_root and must not escape it
			// (absolute paths and ".." are rejected).
			if filepath.IsAbs(src) || !filepath.IsLocal(src) {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid source path %q: must be relative to docs_root and stay inside it", src))
				return
			}
			fullPath := filepath.Join(docsRoot, src)
			// A symlink below docs_root must not lead out of the allowed roots.
			if _, cerr := pathpolicy.Contain(fullPath, s.allowedRoots()); cerr != nil {
				writeError(w, http.StatusForbidden, fmt.Sprintf("source %q resolves outside the directories this server may read (allowed_roots)", src))
				return
			}
			content, err := os.ReadFile(fullPath)
			if err != nil {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("read source file %s: %s", src, stripAbsPaths(err.Error())))
				return
			}
			meta := map[string]any{"source": src}
			items = append(items, gleann.Item{
				Text:     string(content),
				Metadata: meta,
			})
		}
	}

	cfg, emb := s.cfgAndEmbedder()
	meta, metaErr := gleann.GetIndexMeta(cfg.IndexDir, name)
	if metaErr == nil {
		if meta.EmbeddingModel != "" && meta.EmbeddingModel != emb.ModelName() {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("model mismatch: index uses '%s', current is '%s'. please delete index first", meta.EmbeddingModel, emb.ModelName()))
			return
		}
	} else if errors.Is(metaErr, fs.ErrNotExist) {
		// Updating an index that was never built is a client error, not a
		// server fault: say so instead of a 500 from deep inside the builder.
		writeError(w, http.StatusNotFound, fmt.Sprintf("index %q not found; build it before updating", name))
		return
	}

	// Acquire the per-index lock and release any pooled graph handle so
	// concurrent /update, /build, /delete, or watch syncs cannot collide.
	unlock, lerr := indexing.LockIndex(r.Context(), cfg.IndexDir, name)
	if lerr != nil {
		writeError(w, http.StatusConflict, fmt.Sprintf("index %q is busy: %v", name, lerr))
		return
	}
	defer unlock()
	if s.graphPool != nil {
		s.graphPool.close(name)
	}

	builder, err := gleann.NewBuilder(cfg, emb)
	if err != nil {
		writeInternalError(w, http.StatusInternalServerError, "create builder failed", err)
		return
	}

	start := time.Now()
	stats, err := builder.UpdateIndexWithStats(r.Context(), name, items, req.Sources)
	serverMetrics.RecordUpdate(stats, err != nil)
	if err != nil {
		writeInternalError(w, http.StatusInternalServerError, "update index failed", err)
		return
	}

	// Invalidate searcher cache for this index (closed once in-flight
	// requests release it).
	s.invalidateSearcher(name)

	resp := map[string]any{
		"status":          "ok",
		"index":           name,
		"updated_sources": req.Sources,
		"items_count":     len(items),
		"duration_ms":     time.Since(start).Milliseconds(),
		// How the update was applied and what it cost: "compact" means the index
		// was rebuilt from its remaining passages (every one re-embedded).
		"mode":           string(stats.Mode),
		"passages":       stats.Passages,
		"removed":        stats.Removed,
		"embedded_texts": stats.Embedded,
	}
	// This endpoint updates passages and the lexical index only. An existing
	// code graph is not touched, so say so instead of silently drifting (N-02).
	if gleann.HasCodeGraph(cfg.IndexDir, name) {
		resp["graph_stale"] = true
		resp["warning"] = "the code graph was not updated; run `gleann index sync " + name + " --graph` or rebuild the graph"
	}
	writeJSON(w, http.StatusOK, resp)
}

// deleteLockTimeout bounds how long a delete waits for a running auto-sync to
// stop and for the index lock.
const deleteLockTimeout = 30 * time.Second

func (s *Server) deleteIndex(ctx context.Context, name string) (bool, error) {
	existed, err := indexadmin.DeleteIndex(ctx, s.cfg().IndexDir, name, indexadmin.DeleteHooks{
		StopWatch: func(wctx context.Context) (func(), error) {
			ai := s.getAutoIndexer()
			if ai == nil {
				return nil, nil
			}
			watchedDir := ai.WatchedDir(name)
			stopCtx, wcancel := context.WithTimeout(wctx, deleteLockTimeout)
			werr := ai.UnwatchAndWait(stopCtx, name)
			wcancel()
			if werr != nil {
				if watchedDir != "" {
					if err := ai.Watch(name, watchedDir); err != nil {
						log.Printf("delete %q: could not restore the watch on %s: %v", name, watchedDir, err)
					}
				}
				return nil, fmt.Errorf("index is being synced, retry shortly: %w", werr)
			}
			return func() {
				if watchedDir == "" {
					return
				}
				if err := ai.Watch(name, watchedDir); err != nil {
					log.Printf("delete %q: could not restore the watch on %s: %v", name, watchedDir, err)
				}
			}, nil
		},
		MarkDeleting: func() func() { return s.markDeleting(name) },
		BeforeRemove: func() {
			if s.deleteHook != nil {
				s.deleteHook(name)
			}
		},
		Invalidate: func() {
			s.invalidateSearcher(name)
			if s.graphPool != nil {
				s.graphPool.close(name)
			}
		},
	})
	if !existed || err != nil {
		return existed, err
	}
	serverMetrics.RecordDelete()
	notifyWebhooks("index_deleted", map[string]any{
		"index": name,
	})
	return true, nil
}

func (s *Server) handleDeleteIndex(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}
	if s.denyIndexAccess(w, r, name) {
		return
	}

	existed, err := s.deleteIndex(r.Context(), name)
	if !existed {
		writeError(w, http.StatusNotFound, fmt.Sprintf("index %q not found", name))
		return
	}
	if err != nil {
		if errors.Is(err, indexadmin.ErrBusy) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		what := "delete failed"
		if errors.Is(err, gleann.ErrNotAnIndex) {
			what = "delete failed: the directory is not a gleann index (it holds files gleann did not write); remove it by hand"
		}
		writeInternalError(w, http.StatusInternalServerError, what, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": "deleted",
		"name":   name,
	})
}

// --- Conversation Handlers ---

func (s *Server) handleListConversations(w http.ResponseWriter, r *http.Request) {
	store := conversations.DefaultStore()
	convs, err := store.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list conversations: "+err.Error())
		return
	}

	type convSummary struct {
		ID        string `json:"id"`
		ShortID   string `json:"short_id"`
		Title     string `json:"title"`
		Model     string `json:"model"`
		Indexes   string `json:"indexes"`
		Messages  int    `json:"message_count"`
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}

	var items []convSummary
	for _, c := range convs {
		items = append(items, convSummary{
			ID:        c.ID,
			ShortID:   conversations.ShortID(c.ID),
			Title:     c.Title,
			Model:     c.Model,
			Indexes:   c.IndexLabel(),
			Messages:  c.MessageCount(),
			CreatedAt: c.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
			UpdatedAt: c.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"conversations": items,
		"count":         len(items),
	})
}

func (s *Server) handleGetConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "conversation ID required")
		return
	}

	store := conversations.DefaultStore()
	conv, err := store.Load(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "conversation not found: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, conv)
}

func (s *Server) handleDeleteConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "conversation ID required")
		return
	}

	store := conversations.DefaultStore()
	if err := store.Delete(id); err != nil {
		writeError(w, http.StatusNotFound, "conversation not found: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"status": "deleted",
		"id":     id,
	})
}

// --- Helpers ---

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("writeJSON encode error: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// checkClientTarget validates whether a request with a client target constraint
// (via X-Gleann-Target / X-Gleann-Index header or ?target= / ?index= query parameter)
// is permitted to access the requested index.
func (s *Server) checkClientTarget(r *http.Request, indexName string) error {
	clientTarget := r.Header.Get("X-Gleann-Target")
	if clientTarget == "" {
		clientTarget = r.Header.Get("X-Gleann-Index")
	}
	if clientTarget == "" {
		clientTarget = r.URL.Query().Get("target")
	}
	if clientTarget == "" {
		clientTarget = r.URL.Query().Get("index")
	}
	if clientTarget != "" && !strings.EqualFold(clientTarget, indexName) {
		return fmt.Errorf("access denied: client target is restricted to %q, cannot access index %q", clientTarget, indexName)
	}
	return nil
}

// isIndexAccessibleMeta returns true if an index is public (MCP exposed) and matches GLEANN_TAGS if configured.
func (s *Server) isIndexAccessibleMeta(meta *gleann.IndexMeta) bool {
	if meta == nil {
		return false
	}
	if !meta.IsMCPExposed() {
		return false
	}
	tagEnv := os.Getenv("GLEANN_TAGS")
	if tagEnv != "" {
		matched := false
		for _, t := range strings.Split(tagEnv, ",") {
			t = strings.TrimSpace(t)
			if t != "" && meta.HasTag(t) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// isIndexAccessible checks if the named index exists and satisfies accessibility/governance rules.
func (s *Server) isIndexAccessible(name string) bool {
	if gleann.ValidateName(name) != nil {
		return false
	}
	meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, name)
	if err != nil {
		if len(allowedTags()) > 0 {
			// Fail closed: the tag rule cannot be evaluated without readable metadata.
			return false
		}
		// Fallback for mock or test indexes where directory exists or graphPool has it
		if s.graphPool != nil && s.graphPool.has(name) {
			return true
		}
		indexPath := filepath.Join(s.cfg().IndexDir, name)
		if fi, serr := os.Stat(indexPath); serr == nil && fi.IsDir() {
			return true
		}
		return false
	}
	return s.isIndexAccessibleMeta(meta)
}

// firstAccessibleIndexName returns the first index that is public and satisfies GLEANN_TAGS.
func (s *Server) firstAccessibleIndexName() string {
	indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
	if err != nil {
		return ""
	}
	for _, idx := range indexes {
		if s.isIndexAccessibleMeta(&idx) {
			return idx.Name
		}
	}
	return ""
}

// allowedTags returns the tags GLEANN_TAGS restricts the server to (nil when
// no restriction is configured).
func allowedTags() []string {
	var allowed []string
	for _, t := range strings.Split(os.Getenv("GLEANN_TAGS"), ",") {
		if t = strings.TrimSpace(t); t != "" {
			allowed = append(allowed, t)
		}
	}
	return allowed
}

// errIndexForbidden is the one refusal a tag-restricted client gets for an
// index it may not use, whatever the reason: other tags, no such index, or
// metadata that cannot be read. The reasons must not be distinguishable.
func errIndexForbidden(indexName string) error {
	return fmt.Errorf("access denied: index %q does not match required tags (%s)", indexName, os.Getenv("GLEANN_TAGS"))
}

// checkIndexAccess verifies both client target constraints and server-side tag isolation rules.
// With GLEANN_TAGS set it fails closed: an index that does not exist, or whose
// metadata cannot be read, is refused exactly like one whose tags do not
// match (same message); the real cause is only logged. This applies to every
// index-scoped route, reads and writes.
func (s *Server) checkIndexAccess(r *http.Request, indexName string) error {
	if err := s.checkClientTarget(r, indexName); err != nil {
		return err
	}
	return s.checkIndexTags(indexName)
}

// checkIndexTags is the GLEANN_TAGS half of checkIndexAccess.
func (s *Server) checkIndexTags(indexName string) error {
	allowed := allowedTags()
	if len(allowed) == 0 {
		return nil
	}
	meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, indexName)
	if err != nil {
		if !indexMissing(err) {
			log.Printf("access check for index %q: %v", indexName, err)
		}
		return errIndexForbidden(indexName)
	}
	if !meta.HasAnyTag(allowed) {
		return errIndexForbidden(indexName)
	}
	return nil
}

// removePartialCreate removes the index a failed restricted create left
// behind, but only when it is still ours: its metadata is missing or carries
// exactly the tags this request wrote. An index that carries other tags was
// created by someone else in the meantime and is left alone. The caller holds
// <name>.lock, so that file is kept; the result tells it to remove the file
// after releasing the lock.
func (s *Server) removePartialCreate(name string, wrote []string) (removed bool) {
	meta, err := gleann.GetIndexMeta(s.cfg().IndexDir, name)
	switch {
	case err == nil && !sameTags(meta.Tags, wrote):
		log.Printf("build %q failed; leaving the index: it carries other tags (%v), so it is not ours", name, meta.Tags)
		return false
	case err != nil && !indexMissing(err):
		log.Printf("build %q failed; leaving the index: its metadata is unreadable: %v", name, err)
		return false
	}
	s.invalidateSearcher(name)
	if rerr := gleann.RemoveIndexKeepingLock(s.cfg().IndexDir, name); rerr != nil {
		log.Printf("build %q failed; removing the partial index: %v", name, rerr)
	}
	return true
}

func sameTags(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if gleann.NormalizeTag(a[i]) != gleann.NormalizeTag(b[i]) {
			return false
		}
	}
	return true
}

// checkRequestedTags limits the tags a restricted client may set (build,
// PATCH): every one must be in the GLEANN_TAGS set, and at least one must
// remain, so the client can neither move an index into another tenant nor
// make it vanish from its own view. Unrestricted servers accept any tags.
func checkRequestedTags(tags []string) error {
	allowed := allowedTags()
	if len(allowed) == 0 {
		return nil
	}
	set := gleann.IndexMeta{Tags: allowed}
	n := 0
	for _, t := range tags {
		if strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "@")) == "" {
			continue
		}
		if !set.HasTag(t) {
			return fmt.Errorf("access denied: tags must stay within the allowed set (%s)", os.Getenv("GLEANN_TAGS"))
		}
		n++
	}
	if n == 0 {
		return fmt.Errorf("access denied: at least one of the allowed tags (%s) must stay on the index", os.Getenv("GLEANN_TAGS"))
	}
	return nil
}

// checkIndexCreateAccess is checkIndexAccess for a request that may create
// the index (build). Under GLEANN_TAGS, an index that does not exist may be
// created when the request assigns at least one allowed tag; without one it is
// refused like any forbidden index. An existing index follows the normal rule.
// An unreadable one is refused (fail closed).
func (s *Server) checkIndexCreateAccess(r *http.Request, indexName string, reqTags []string) error {
	if err := s.checkClientTarget(r, indexName); err != nil {
		return err
	}
	allowed := allowedTags()
	if len(allowed) == 0 {
		return nil
	}
	_, err := gleann.GetIndexMeta(s.cfg().IndexDir, indexName)
	if indexMissing(err) {
		if (gleann.IndexMeta{Tags: reqTags}).HasAnyTag(allowed) {
			return nil
		}
		return errIndexForbidden(indexName)
	}
	return s.checkIndexTags(indexName)
}

// denyIndexAccess answers 403 and reports true when the request may not use
// the index (see checkIndexAccess).
func (s *Server) denyIndexAccess(w http.ResponseWriter, r *http.Request, name string) bool {
	if err := s.checkIndexAccess(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return true
	}
	return false
}

func withMiddleware(next http.Handler) http.Handler {
	return withMiddlewareFor(nil, next)
}

// withMiddlewareFor is withMiddleware with extra request time per path (see
// timeoutMiddlewareFor).
func withMiddlewareFor(extra func(path string) time.Duration, next http.Handler) http.Handler {
	// Chain: body-limit → rate limiter → timeout → CORS/logging.
	return bodyLimitMiddleware(rateLimitMiddleware(timeoutMiddlewareFor(extra)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// CORS headers are handled by securityMiddleware (allow-list only).
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusOK)
			return
		}

		// Logging.
		start := time.Now()
		next.ServeHTTP(w, r)

		// Logging: skip noisy high-frequency read-only polling requests in general logs.
		isPolling := r.Method == http.MethodGet && (r.URL.Path == "/health" ||
			r.URL.Path == "/api/tasks" ||
			r.URL.Path == "/api/blocks/stats" ||
			r.URL.Path == "/api/logs" ||
			r.URL.Path == "/api/config" ||
			r.URL.Path == "/api/plugins" ||
			r.URL.Path == "/api/models/local" ||
			r.URL.Path == "/api/models/catalog" ||
			(strings.HasPrefix(r.URL.Path, "/api/plugins/") && strings.HasSuffix(r.URL.Path, "/models")))
		if !isPolling {
			log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start))
		}
	}))))
}

// ── LogBuffer ────────────────────────────────────────────────────────────────

type LogBuffer struct {
	mu    sync.Mutex
	lines []string
	max   int
}

func NewLogBuffer(max int) *LogBuffer {
	return &LogBuffer{max: max, lines: make([]string, 0, max)}
}

func (b *LogBuffer) Write(p []byte) (n int, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, string(p))
	if len(b.lines) > b.max {
		b.lines = b.lines[len(b.lines)-b.max:]
	}
	return len(p), nil
}

func (b *LogBuffer) GetLogs() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	res := make([]string, len(b.lines))
	copy(res, b.lines)
	return res
}

// handleGetConfig returns the server configuration with secrets redacted
// (see gleann.Config.Redacted).
// SetRuntimeOverrides records config keys that were rewritten at start-up and
// must not be persisted unless the user changes them explicitly.
func (s *Server) SetRuntimeOverrides(keys []string) {
	m := make(map[string]bool, len(keys))
	for _, k := range keys {
		m[k] = true
	}
	s.overridesMu.Lock()
	s.runtimeOverrides = m
	s.overridesMu.Unlock()
}

// handleGetConfig returns the effective config plus, under
// "runtime_overrides", the persisted value of every key that differs because
// of start-up resolution (so a UI can show "effective X, saved Y").
func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	raw, err := json.Marshal(s.cfg().Redacted())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	s.overridesMu.RLock()
	n := len(s.runtimeOverrides)
	s.overridesMu.RUnlock()
	if n > 0 {
		disk := readPersistedConfigMap()
		ov := map[string]any{}
		s.overridesMu.RLock()
		for k := range s.runtimeOverrides {
			ov[k] = disk[k]
		}
		s.overridesMu.RUnlock()
		for k := range ov {
			if isSecretKey(k) {
				ov[k] = gleann.RedactedSecret
			}
		}
		out["runtime_overrides"] = ov
	}
	writeJSON(w, http.StatusOK, out)
}

func isSecretKey(k string) bool {
	return k == "openai_api_key" || k == "ollama_api_key" || k == "embedding_api_key"
}

// readPersistedConfigMap returns ~/.gleann/config.json as a raw map (empty on
// any error).
func readPersistedConfigMap() map[string]any {
	m := map[string]any{}
	if p, err := serverConfigPath(); err == nil {
		if data, err := fsretry.ReadFile(p); err == nil {
			_ = json.Unmarshal(data, &m)
		}
	}
	return m
}

// withoutRuntimeOverrides returns cfg with every overridden key that the
// client left at its runtime value reset to the persisted value, so a UI Save
// cannot write the embedded-server URL or a fallback model to disk.
// Keys the client actually changed are kept (and returned in changed).
func (s *Server) withoutRuntimeOverrides(cfg, runtime gleann.Config) (out gleann.Config, changed []string) {
	s.overridesMu.RLock()
	defer s.overridesMu.RUnlock()
	if len(s.runtimeOverrides) == 0 {
		return cfg, nil
	}
	cm, rm, disk := configToMap(cfg), configToMap(runtime), readPersistedConfigMap()
	for k := range s.runtimeOverrides {
		if reflect.DeepEqual(cm[k], rm[k]) {
			if v, ok := disk[k]; ok {
				cm[k] = v
			} else {
				delete(cm, k)
			}
		} else {
			changed = append(changed, k)
		}
	}
	raw, _ := json.Marshal(cm)
	var res gleann.Config
	if err := json.Unmarshal(raw, &res); err != nil {
		return cfg, nil
	}
	res.EmbedderResolver = cfg.EmbedderResolver
	res.EmbeddedEmbedding = cfg.EmbeddedEmbedding
	return res, changed
}

func configToMap(c gleann.Config) map[string]any {
	raw, _ := json.Marshal(c)
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	return m
}

func (s *Server) handleUpdateConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || !json.Valid(body) {
		writeError(w, http.StatusBadRequest, "invalid config JSON")
		return
	}

	// Serialise concurrent updates so the merge below always sees the config
	// it is replacing.
	configUpdateMu.Lock()
	defer configUpdateMu.Unlock()

	// The body is applied on top of the running config: a field it leaves
	// out keeps its value. It used to be decoded into a zero Config, so a
	// partial update reset everything else, the HNSW settings included (a
	// zero HNSWConfig builds without the neighbour heuristic). The running
	// config is copied through JSON so that decoding never writes into maps
	// or slices it shares.
	prev := s.cfg()
	base, err := json.Marshal(prev)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encoding the current config: "+err.Error())
		return
	}
	var newConfig gleann.Config
	if err := json.Unmarshal(base, &newConfig); err != nil {
		writeError(w, http.StatusInternalServerError, "copying the current config: "+err.Error())
		return
	}
	if err := json.Unmarshal(body, &newConfig); err != nil {
		writeError(w, http.StatusBadRequest, "invalid config JSON")
		return
	}
	if changed := changedHTTPProtected(prev, newConfig); len(changed) > 0 {
		writeError(w, http.StatusForbidden, httpProtectedMessage(changed))
		return
	}
	// proxy_upstreams is checked like a settings save, and stored in canonical form, when this update changes it.
	if !slices.Equal(prev.ProxyUpstreams, newConfig.ProxyUpstreams) {
		norm, err := gleann.NormalizeProxyUpstreams(newConfig.ProxyUpstreams)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		newConfig.ProxyUpstreams = norm
	}
	if v := newConfig.PluginStartTimeout; v != "" && v != prev.PluginStartTimeout {
		if _, err := gleann.ParsePluginStartTimeout(v); err != nil {
			writeError(w, http.StatusBadRequest, "plugin_start_timeout: "+err.Error())
			return
		}
	}
	if v := newConfig.AudioLanguage; v != "" && v != prev.AudioLanguage {
		norm, err := gleann.ParseAudioLanguage(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "audio_language: "+err.Error())
			return
		}
		newConfig.AudioLanguage = norm
	}
	if v := newConfig.EmbeddingQueryTimeout; v != "" && v != prev.EmbeddingQueryTimeout {
		if _, err := gleann.ParseEmbeddingQueryTimeout(v); err != nil {
			writeError(w, http.StatusBadRequest, "embedding_query_timeout: "+err.Error())
			return
		}
	}
	if newConfig.MultimodalModel != "" && newConfig.MultimodalModel != prev.MultimodalModel {
		caps := multimodal.DetectCapabilities(newConfig.OllamaHost, newConfig.MultimodalModel)
		if !caps.Vision {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("Model '%s' does not support vision capabilities. Please select a valid multimodal model (e.g., minicpm-v, llava).", newConfig.MultimodalModel))
			return
		}
	}

	// The web UI round-trips redacted secrets: the sentinel means "keep the
	// current value", an empty string means "clear".
	newConfig.RestoreRedactedSecrets(prev)
	// Never send stored redacted API keys to a different endpoint when the
	// client moved a base URL/host without explicitly supplying a new key.
	var rawBody map[string]json.RawMessage
	_ = json.Unmarshal(body, &rawBody)
	sentKey := func(field string) bool {
		if raw, ok := rawBody[field]; ok {
			var s string
			return json.Unmarshal(raw, &s) == nil && s != "" && s != gleann.RedactedSecret
		}
		return false
	}
	normURL := func(u string) string {
		u = gleann.NormalizeOpenAIBaseURL(u)
		if p, err := url.Parse(u); err == nil && p.Host != "" {
			p.Scheme, p.Host = strings.ToLower(p.Scheme), strings.ToLower(p.Host)
			return p.String()
		}
		return strings.ToLower(strings.TrimRight(strings.TrimSpace(u), "/"))
	}
	if prev.EmbeddingAPIKey != "" && newConfig.EmbeddingAPIKey == prev.EmbeddingAPIKey && !sentKey("embedding_api_key") {
		eff := func(c gleann.Config) string {
			if c.EmbeddingBaseURL != "" {
				return c.EmbeddingBaseURL
			}
			return c.OpenAIBaseURL
		}
		if normURL(eff(prev)) != normURL(eff(newConfig)) {
			newConfig.EmbeddingAPIKey = ""
		}
	}
	if prev.OpenAIAPIKey != "" && newConfig.OpenAIAPIKey == prev.OpenAIAPIKey && !sentKey("openai_api_key") {
		if normURL(prev.OpenAIBaseURL) != normURL(newConfig.OpenAIBaseURL) {
			newConfig.OpenAIAPIKey = ""
		}
	}
	if prev.OllamaAPIKey != "" && newConfig.OllamaAPIKey == prev.OllamaAPIKey && !sentKey("ollama_api_key") {
		if normURL(prev.OllamaHost) != normURL(newConfig.OllamaHost) {
			newConfig.OllamaAPIKey = ""
		}
	}
	if err := newConfig.ApplyStorageMode(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Non-serialisable fields cannot come from the client; keep them.
	newConfig.EmbedderResolver = prev.EmbedderResolver
	newConfig.EmbeddedEmbedding = prev.EmbeddedEmbedding

	// Persist first so the in-memory config never diverges from what a
	// restart would load. Start-up-only overrides (embedded llama-server URL,
	// provider fallback) are not written unless the user changed them.
	toSave, changedOverrides := s.withoutRuntimeOverrides(newConfig, prev)
	if err := saveServerConfig(prev, toSave); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}

	s.ApplyConfig(newConfig)
	if len(changedOverrides) > 0 {
		s.overridesMu.Lock()
		for _, k := range changedOverrides {
			delete(s.runtimeOverrides, k) // now an explicit user choice
		}
		s.overridesMu.Unlock()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ApplyConfig makes cfg the running config: it builds a new embedder and
// drops the cached searchers (each is closed once in-flight requests release
// it). POST /api/config and the settings registry (PUT /api/settings) call it
// after saving.
func (s *Server) ApplyConfig(cfg gleann.Config) {
	_ = cfg.ApplyStorageMode()
	embedder := embedding.NewComputer(embedding.OptionsFromConfig(cfg, cfg.EmbeddingModel))
	s.cfgMu.Lock()
	s.config = cfg
	s.embedder = embedder
	s.cfgMu.Unlock()
	// Drop cached searchers and clear memoryPool entity handles so they pick
	// up the new embedder/config lazily.
	s.invalidateAllSearchers()
	if s.memoryPool != nil {
		s.memoryPool.mu.Lock()
		s.memoryPool.handles = make(map[string]gleann.MemoryService)
		s.memoryPool.mu.Unlock()
	}
}

// CurrentConfig returns the running config.
func (s *Server) CurrentConfig() gleann.Config { return s.cfg() }

// SetSettingsHandler mounts the settings registry at GET/PUT /api/settings.
// cmd/gleann builds it (internal/tui.Settings), which the server does not
// import. Call it before Start.
func (s *Server) SetSettingsHandler(h http.Handler) { s.settingsHandler = h }

// configUpdateMu serialises handleUpdateConfig (read-merge-write of the
// config file and the in-memory config).
var configUpdateMu sync.Mutex

// WithConfigUpdateLock runs fn while holding the server config update lock so
// PUT /api/settings and PUT /api/config do not interleave disk writes.
func WithConfigUpdateLock(fn func() error) error {
	configUpdateMu.Lock()
	defer configUpdateMu.Unlock()
	return fn()
}

// serverConfigPath returns <configDir>/config.json, honouring GLEANN_CONFIG_DIR.
func serverConfigPath() (string, error) {
	dir, err := configpath.GetConfigDir()
	if err != nil {
		return "", fmt.Errorf("config dir: %w", err)
	}
	return filepath.Join(dir, "config.json"), nil
}

// serverConfigMap is cfg as the keys config.json holds: gleann.Config's own keys plus the flat reranker keys every
// command reads (rerank_enabled / rerank_model / rerank_provider, see cmd/gleann applySavedReranker), so a save from
// here reaches the CLI, the MCP server and the TUI as well.
func serverConfigMap(cfg gleann.Config) (map[string]any, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("re-decode config: %w", err)
	}
	m["rerank_enabled"] = cfg.SearchConfig.UseReranker
	if v := cfg.SearchConfig.RerankerConfig.Model; v != "" {
		m["rerank_model"] = v
	}
	if v := cfg.SearchConfig.RerankerConfig.Provider; v != "" {
		m["rerank_provider"] = string(v)
	}
	if v := cfg.SearchConfig.RerankerConfig.BaseURL; v != "" {
		m["rerank_url"] = v
	}
	if v := cfg.SearchConfig.RerankerConfig.MaxDocChars; v != 0 {
		m["rerank_max_chars"] = v
	}
	return m, nil
}

// saveServerConfig writes the difference between prev (the config that was running) and cfg to
// ~/.gleann/config.json through internal/cfgfile, the one writer of that file: a key whose value did not change
// keeps its value on disk (a setting edited elsewhere since start-up is not overwritten with the running one, and
// keys gleann.Config does not know are kept), a key that became empty is removed, and "completed" is set so
// auto-setup (EnsureConfig) won't overwrite user-saved settings on restart.
func saveServerConfig(prev, cfg gleann.Config) error {
	cfgPath, err := serverConfigPath()
	if err != nil {
		return err
	}
	next, err := serverConfigMap(cfg)
	if err != nil {
		return err
	}
	before, err := serverConfigMap(prev)
	if err != nil {
		return err
	}
	set := map[string]any{"completed": true}
	for k, v := range next {
		if ov, ok := before[k]; !ok || !reflect.DeepEqual(ov, v) {
			set[k] = v
		}
	}
	var remove []string
	for k := range before {
		if _, ok := next[k]; !ok {
			remove = append(remove, k)
		}
	}
	return cfgfile.Edit(cfgPath, set, remove)
}

func (s *Server) handleGetLogs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"logs": s.logBuffer.GetLogs()})
}

// handleClearConversations clears all chat history.
func (s *Server) handleClearConversations(w http.ResponseWriter, r *http.Request) {
	store := conversations.DefaultStore()
	convs, err := store.List()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	count := 0
	for _, c := range convs {
		if store.Delete(c.ID) == nil {
			count++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "count": count})
}

type updateConversationRequest struct {
	Title string `json:"title"`
}

// handleUpdateConversation updates a conversation's title.
func (s *Server) handleUpdateConversation(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeError(w, http.StatusBadRequest, "conversation ID required")
		return
	}

	var req updateConversationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	store := conversations.DefaultStore()
	conv, err := store.Load(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "conversation not found")
		return
	}

	conv.Title = req.Title
	if err := store.Save(conv); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save conversation: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, conv)
}

// indexPathRequest is the body for POST /api/indexes/{name}/index-path
type indexPathRequest struct {
	Path        string   `json:"path"`
	Tags        []string `json:"tags,omitempty"`
	Description string   `json:"description,omitempty"`
	MCPExposed  *bool    `json:"mcp_exposed,omitempty"`
	CodeModel   string   `json:"code_model,omitempty"`
	DocModel    string   `json:"doc_model,omitempty"`
	AutoWatch   bool     `json:"auto_watch,omitempty"`
}

// handleIndexPath triggers indexing of a local directory or file path on the server.
func (s *Server) handleIndexPath(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}

	var req indexPathRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "path required")
		return
	}
	req.Tags = gleann.NormalizeTags(req.Tags)
	if len(req.Tags) > 0 {
		if err := checkRequestedTags(req.Tags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	if err := s.checkIndexCreateAccess(r, name, req.Tags); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	// A client may only have the server index what is inside allowed_roots.
	docsDir, ok := s.containClientPath(w, req.Path)
	if !ok {
		return
	}

	opts := s.buildOptions(name, docsDir)
	opts.Tags = req.Tags
	opts.Description = req.Description
	opts.MCPExposed = req.MCPExposed
	opts.CodeModel = req.CodeModel
	opts.DocModel = req.DocModel

	startWatch := func() {
		if !req.AutoWatch {
			return
		}
		s.aiMu.Lock()
		ai := s.autoIndexer
		if ai == nil {
			var err error
			ai, err = s.newAutoIndexer()
			if err != nil {
				s.aiMu.Unlock()
				log.Printf("index-path %q: failed to start auto-indexer: %v", name, err)
				return
			}
			s.autoIndexer = ai
			ai.Start(s.lifetime())
		}
		s.aiMu.Unlock()
		if err := ai.Watch(name, docsDir); err != nil {
			log.Printf("index-path %q: failed to watch %q: %v", name, docsDir, err)
			return
		}
		if err := gleann.UpdateIndexMeta(s.cfg().IndexDir, name, func(meta *gleann.IndexMeta) {
			meta.AutoWatch = true
			meta.SourceDir = docsDir
		}); err != nil {
			log.Printf("index-path %q: failed to persist auto_watch metadata: %v", name, err)
		}
	}

	// The build runs in-process and is bound to the server lifetime: Stop
	// cancels it instead of leaving it running behind.
	ctx := s.lifetime()
	if s.bgManager != nil {
		s.bgManager.Submit(background.TaskTypeAutoIndex, func(progress func(pct float64, msg string)) error {
			progress(0.1, fmt.Sprintf("Building index '%s' from '%s'", name, req.Path))
			if err := s.runBuild(ctx, opts); err != nil {
				// The task result is shown to clients: no build log or paths.
				id := newErrorID()
				log.Printf("index-path build of %q failed (error %s): %v", name, id, err)
				return fmt.Errorf("indexing failed (error id %s): see the server log", id)
			}
			startWatch()
			progress(1.0, fmt.Sprintf("Index '%s' built successfully from '%s'", name, req.Path))
			return nil
		})
	} else {
		s.goBackground(func() {
			if err := s.runBuild(ctx, opts); err != nil {
				log.Printf("Background index build failed for %s: %v", req.Path, err)
				return
			}
			startWatch()
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status": "indexing_started",
		"path":   req.Path,
		"index":  name,
	})
}

// buildOptions returns in-process build options for an index using the
// server's current configuration.
func (s *Server) buildOptions(name, docsDir string) indexing.BuildOptions {
	return indexing.BuildOptions{
		Options: indexing.Options{Config: s.cfg()},
		Name:    name,
		DocsDir: docsDir,
	}
}

// runBuild builds an index in-process and, on success, drops any cached
// searcher(s) for it so the next query sees the new data. For dual-model
// builds both "<name>-code" and "<name>-docs" are invalidated.
func (s *Server) runBuild(ctx context.Context, opts indexing.BuildOptions) error {
	// The graph database admits one writer; release the pooled handles so the
	// build can write the graph (they reopen on the next query).
	if s.graphPool != nil {
		for _, n := range []string{opts.Name, opts.Name + "-code", opts.Name + "-docs"} {
			s.graphPool.close(n)
		}
	}
	var out bytes.Buffer
	opts.Stdout = &out
	opts.Stderr = &out
	res, err := indexing.Build(ctx, opts)
	if err != nil {
		if tail := strings.TrimSpace(lastLines(out.String(), 20)); tail != "" {
			return fmt.Errorf("%w: %s", err, tail)
		}
		return err
	}
	s.invalidateSearcher(opts.Name)
	for _, part := range res.Parts {
		s.invalidateSearcher(part.Name)
	}
	return nil
}

// lastLines returns at most n trailing lines of s.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// uploadTempPrefix names the temporary folder of each upload build.
const uploadTempPrefix = "gleann_upload_"

// uploadExtraTime is how much longer than the build limit an upload may run:
// it can wait for its document plugin to start (see uploadStartBudget). The
// start timeout is read per request, so a change applies to the next upload.
func (s *Server) uploadExtraTime(path string) time.Duration {
	if !strings.HasSuffix(path, "/upload") && path != "/mcp" {
		return 0
	}
	return uploadStartBudget(gleann.ResolvePluginStartTimeout(s.cfg().PluginStartTimeout))
}

// uploadWriteWindow is how long the response of an upload may take to be
// written: the listener's rule (at least 30 minutes, else the build limit plus
// the start budget plus 5 minutes) with the live start timeout.
func (s *Server) uploadWriteWindow(path string) time.Duration {
	return globalTimeouts.httpWriteTimeout(s.uploadExtraTime(path))
}

// uploadRetryAfter is the Retry-After (seconds) of a 503 that gleann itself
// answers for an unavailable document plugin.
const uploadRetryAfter = "5"

// writeInternalError answers status with a short message and a random error
// id, and logs the full error under that id: the error text (builder, SQLite
// and file system errors, build logs) carries local paths and must not reach a
// client.
func writeInternalError(w http.ResponseWriter, status int, what string, err error) {
	id := newErrorID()
	log.Printf("%s (error %s): %v", what, id, err)
	writeError(w, status, fmt.Sprintf("%s (error id %s): see the server log", what, id))
}

// newErrorID returns a short random id that ties a 500 response to its server
// log line (the server has no request id of its own outside pass-through).
func newErrorID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano()&0xffffffff, 16)
	}
	return hex.EncodeToString(b[:])
}

// claimResponse reports whether the response of this request may still be
// written by the handler: it takes the response away from the deadline
// middleware, which then does not answer 504 for it. A writer that cannot be
// claimed (no middleware) is claimable while ctx lives.
func claimResponse(ctx context.Context, w http.ResponseWriter) bool {
	if ctx.Err() != nil {
		return false
	}
	for {
		if c, ok := w.(interface{ claim() bool }); ok {
			return c.claim()
		}
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return true
		}
		w = u.Unwrap()
	}
}

// absPathRE matches absolute paths (unix, and Windows with a drive letter) in a
// message; a plugin that echoes the temporary path of the upload would leak it.
var absPathRE = regexp.MustCompile(`(^|[\s"'(=])(?:[A-Za-z]:\\|/)(?:[^\s"'<>:;,()\[\]{}]+[/\\])+([^\s"'<>:;,()\[\]{}/\\]*)`)

// stripAbsPaths reduces every absolute path in s to its file name.
func stripAbsPaths(s string) string {
	return absPathRE.ReplaceAllString(s, "$1$2")
}

// uploadRetryAfterValue returns the Retry-After to send for a plugin's own
// value: delta-seconds clamped to 1..300, or an HTTP-date turned into
// delta-seconds the same way; anything else (and a missing value) is the
// default.
func uploadRetryAfterValue(v string, now time.Time) string {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 64 {
		return uploadRetryAfter
	}
	if n, err := strconv.Atoi(v); err == nil && !strings.HasPrefix(v, "+") {
		return strconv.Itoa(min(max(n, 1), 300))
	}
	if t, err := http.ParseTime(v); err == nil {
		secs := int(t.Sub(now).Round(time.Second) / time.Second)
		return strconv.Itoa(min(max(secs, 1), 300))
	}
	return uploadRetryAfter
}

// handleUpload handles binary and text file uploads via multipart form data.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	// The write deadline follows the live plugin_start_timeout: the listener's
	// fixed WriteTimeout (computed at start) must not cut the response of an
	// upload that is allowed to wait for its plugin. Not every writer can
	// (tests): then the listener's deadline stays.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.uploadWriteWindow(r.URL.Path)))

	errID := newErrorID()
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}
	if err := s.checkClientTarget(r, name); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	// If the index already exists (or its metadata is unreadable), enforce
	// access control before touching the multipart body so forbidden probes
	// always receive the same 403 response.
	if _, metaErr := gleann.GetIndexMeta(s.cfg().IndexDir, name); !indexMissing(metaErr) {
		if s.denyIndexAccess(w, r, name) {
			return
		}
	}

	uploadLimit := maxUploadBytes()
	if uploadLimit > 0 && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, uploadLimit+uploadFramingOverhead)
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "uploaded file exceeds size limit")
			return
		}
		if len(allowedTags()) > 0 {
			writeError(w, http.StatusForbidden, errIndexForbidden(name).Error())
			return
		}
		writeError(w, http.StatusBadRequest, "invalid file upload")
		return
	}
	defer file.Close()

	var uploadTags []string
	if r.MultipartForm != nil {
		for _, raw := range r.MultipartForm.Value["tags"] {
			for _, part := range strings.Split(raw, ",") {
				if t := strings.TrimSpace(part); t != "" {
					uploadTags = append(uploadTags, t)
				}
			}
		}
	}
	uploadTags = gleann.NormalizeTags(uploadTags)
	if len(uploadTags) > 0 {
		if err := checkRequestedTags(uploadTags); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	if err := s.checkIndexCreateAccess(r, name, uploadTags); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	buildCtx, cancelBuild := context.WithCancel(s.lifetime())
	defer cancelBuild()
	stopWatch := context.AfterFunc(r.Context(), cancelBuild)
	defer stopWatch()

	res, errUpload := indexadmin.UploadFile(buildCtx, indexadmin.UploadRequest{
		IndexDir:   s.cfg().IndexDir,
		Index:      name,
		SourceName: header.Filename,
		Content:    file,
		Config:     s.cfg(),
		Tags:       uploadTags,
		MaxBytes:   uploadLimit,
		Hooks: indexadmin.UploadHooks{
			BeforeBuild: func() {
				if s.graphPool != nil {
					for _, n := range []string{name, name + "-code", name + "-docs"} {
						s.graphPool.close(n)
					}
				}
			},
			BeforeDiscard: func() {
				s.invalidateSearcher(name)
				if s.graphPool != nil {
					s.graphPool.close(name)
				}
			},
			BeforeCommit: func() error {
				if !claimResponse(r.Context(), w) {
					return fmt.Errorf("the request ended before the upload was committed: %w", context.Cause(r.Context()))
				}
				return nil
			},
			Invalidate: func() { s.invalidateSearcher(name) },
		},
	})
	if errUpload != nil {
		var ue *indexadmin.UploadError
		if !errors.As(errUpload, &ue) {
			writeInternalError(w, http.StatusInternalServerError, "failed to index file", errUpload)
			return
		}
		log.Printf("handleUpload error %s: index build for %q failed: %v", errID, name, ue.Err)
		switch ue.Kind {
		case indexadmin.UploadErrInvalidName, indexadmin.UploadErrInvalidFilename:
			writeError(w, http.StatusBadRequest, ue.Message)
		case indexadmin.UploadErrAlreadyExists:
			writeError(w, http.StatusConflict, ue.Message)
		case indexadmin.UploadErrNoText:
			writeError(w, http.StatusUnprocessableEntity, ue.Message)
		case indexadmin.UploadErrUnsupportedFormat:
			writeError(w, http.StatusUnsupportedMediaType, ue.Message)
		case indexadmin.UploadErrPluginBusy:
			w.Header().Set("Retry-After", strconv.Itoa(ue.RetryAfterS))
			writeError(w, http.StatusServiceUnavailable, ue.Message)
		case indexadmin.UploadErrExtractFailed:
			writeError(w, http.StatusUnprocessableEntity, ue.Message)
		case indexadmin.UploadErrBusy:
			w.Header().Set("Retry-After", strconv.Itoa(ue.RetryAfterS))
			writeError(w, http.StatusServiceUnavailable, ue.Message)
		case indexadmin.UploadErrTooLarge:
			writeError(w, http.StatusRequestEntityTooLarge, ue.Message)
		case indexadmin.UploadErrCanceled:
			if errors.Is(ue.Err, indexing.ErrIndexLeftBehind) {
				writeError(w, http.StatusGatewayTimeout, "the upload did not finish in time and was cancelled, but a partly built index could not be removed (error id "+errID+", see the server log). If the index directory holds files gleann did not write, remove them by hand; otherwise delete the index. Then upload again")
				return
			}
			writeError(w, http.StatusGatewayTimeout, "the upload did not finish in time and was cancelled; no index was created, you can upload again")
		default:
			writeInternalError(w, http.StatusInternalServerError, ue.Stage, ue.Err)
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "indexed", "file": res.Source})
}

func (s *Server) handleWatch(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := gleann.ValidateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid index name: "+err.Error())
		return
	}
	if s.denyIndexAccess(w, r, name) {
		return
	}

	var req struct {
		Enable *bool  `json:"enable"`
		Dir    string `json:"dir"` // Required if enable=true and not already set
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// A body without "enable" (for example only {"dir": ...}) used to mean
	// false: it silently turned the watch off and answered 200 watch:false.
	if req.Enable == nil {
		writeError(w, http.StatusBadRequest, `"enable" is required: send {"enable": true} to start watching or {"enable": false} to stop`)
		return
	}
	enable := *req.Enable

	indexes, err := gleann.ListIndexes(s.cfg().IndexDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list indexes")
		return
	}
	var targetMeta *gleann.IndexMeta
	for i := range indexes {
		if indexes[i].Name == name {
			targetMeta = &indexes[i]
			break
		}
	}
	if targetMeta == nil {
		writeError(w, http.StatusNotFound, "index not found")
		return
	}

	if enable {
		dirToWatch := req.Dir
		if dirToWatch == "" {
			dirToWatch = targetMeta.SourceDir
		}
		if dirToWatch == "" {
			writeError(w, http.StatusBadRequest, "no directory provided or configured to watch")
			return
		}
		// A client-supplied directory is indexed on every change, so it is
		// held to allowed_roots. The index's own recorded SourceDir is not.
		if req.Dir != "" {
			if _, ok := s.containClientPath(w, req.Dir); !ok {
				return
			}
		}

		s.aiMu.Lock()
		ai := s.autoIndexer
		if ai == nil {
			var err error
			ai, err = s.newAutoIndexer()
			if err != nil {
				s.aiMu.Unlock()
				writeError(w, http.StatusInternalServerError, "failed to start auto-indexer")
				return
			}
			s.autoIndexer = ai
			ai.Start(s.lifetime())
		}
		s.aiMu.Unlock()

		if err := ai.Watch(name, dirToWatch); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to watch dir: "+err.Error())
			return
		}

		if err := gleann.UpdateIndexMeta(s.cfg().IndexDir, name, func(meta *gleann.IndexMeta) {
			meta.AutoWatch = true
			meta.SourceDir = dirToWatch
		}); err != nil {
			log.Printf("watch %q: metadata not written: %v", name, err)
			writeError(w, http.StatusServiceUnavailable, "watching started but the index metadata could not be updated; retry")
			return
		}
	} else {
		if ai := s.getAutoIndexer(); ai != nil {
			ai.Unwatch(name)
		}
		if err := gleann.UpdateIndexMeta(s.cfg().IndexDir, name, func(meta *gleann.IndexMeta) {
			meta.AutoWatch = false
		}); err != nil {
			log.Printf("unwatch %q: metadata not written: %v", name, err)
			writeError(w, http.StatusServiceUnavailable, "watching stopped but the index metadata could not be updated; retry")
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "watch": enable})
}
