package server

// Package server provides a REST API server for gleann.
// This mirrors Python LEANN's FastAPI server with stdlib net/http.

import (
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/tevfik/gleann/internal/auth"

	"github.com/tevfik/gleann/internal/background"
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/internal/indexing"
	mcpbackend "github.com/tevfik/gleann/internal/mcp"
	"github.com/tevfik/gleann/internal/modelcatalog"

	"github.com/tevfik/gleann/internal/eventbus"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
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
	if _, env := background.EvictionAgeFromEnv(); !env && config.TaskEvictionAgeHours > 0 {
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
		// A file the web UI ships (/favicon.svg). One that does not exist, or an
		// unknown well-known document, is a 404: a client must not take the page
		// below for it.
		if strings.HasPrefix(r.URL.Path, "/.well-known/") {
			http.NotFound(w, r)
			return
		}
		if path.Ext(r.URL.Path) != "" && r.URL.Path != "/index.html" {
			name := "dist" + path.Clean(r.URL.Path)
			if fi, err := fs.Stat(webFS, name); err != nil || fi.IsDir() {
				http.NotFound(w, r)
				return
			}
			http.ServeFileFS(w, r, webFS, name)
			return
		}

		// Otherwise serve the embedded index.html
		content, err := webFS.ReadFile("dist/index.html")
		if err != nil {
			http.Error(w, "Web UI not available", http.StatusNotFound)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", webUIPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		w.Write(content)
	})

	return mux
}

// webUIPolicy lets the web UI load from this server only. Its answers come from
// a model that reads documents: an image address in one would otherwise carry
// what is in the answer to any server. Styles are set by scripts of the page.
const webUIPolicy = "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; " +
	"font-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// authOff reports whether API authentication is disabled. GLEANN_AUTH (env) wins over the config value in both
// directions; a value other than on or off is reported and ignored, so it never disables authentication.
func authOff(env, config string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "on":
		return false
	case "off":
		return true
	case "":
	default:
		log.Printf("WARNING: GLEANN_AUTH=%q ignored (want on or off)", env)
	}
	return strings.EqualFold(config, "off")
}

// PrepareAuth resolves the auth/transport policy and, when auth is on,
// provisions the admin token. It returns the admin token ("" when auth is off).
// It refuses auth:"off" on a non-loopback bind. Safe to call more than once.
func (s *Server) PrepareAuth() (string, error) {
	cfg := s.cfg()
	off := authOff(os.Getenv("GLEANN_AUTH"), cfg.Auth)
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

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, gleann.BuildHealthInfo(s.version))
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

// SetSettingsHandler mounts the settings registry at GET/PUT /api/settings.
// cmd/gleann builds it (internal/tui.Settings), which the server does not
// import. Call it before Start.
func (s *Server) SetSettingsHandler(h http.Handler) { s.settingsHandler = h }
