package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"github.com/tevfik/gleann/internal/clientpin"
	"github.com/tevfik/gleann/internal/embedding"
	"github.com/tevfik/gleann/pkg/gleann"
)

// Config holds MCP server configuration.
type Config struct {
	IndexDir          string
	EmbeddingProvider string
	EmbeddingModel    string
	OllamaHost        string
	OllamaAPIKey      string // optional Bearer key for Ollama (auth proxy / hosted)
	OpenAIAPIKey      string
	OpenAIBaseURL     string
	// Embedding* mirror the gleann.Config keys of the same name: a separate
	// embedding server, batch size, concurrency and character cut.
	EmbeddingBaseURL     string
	EmbeddingAPIKey      string
	EmbeddingBatchSize   int
	EmbeddingConcurrency int
	EmbeddingMaxChars    *int
	// EmbeddingQueryTimeout is the embedding_query_timeout config value (a Go duration).
	EmbeddingQueryTimeout string
	// BuildPromptTemplate and QueryPromptTemplate are the build_prompt_template / query_prompt_template config values.
	BuildPromptTemplate, QueryPromptTemplate string
	LLMProvider                              string
	LLMModel                                 string
	Version                                  string
	CleanToolNames                           bool
	ToolsProfile                             string // "core" (default), "full", or comma-separated list of tool names
	// BuildConfig optionally supplies the full gleann configuration used
	// when gleann_sync builds or syncs an index in-process (backend,
	// chunking, multimodal model, ...). IndexDir is always taken from
	// IndexDir above. When nil, a config derived from the fields above is
	// used.
	BuildConfig *gleann.Config
	// SearcherCacheBudget is the memory budget in bytes for cached searchers (0 = disabled).
	SearcherCacheBudget int64
	// DisableDocIngest refuses gleann_sync calls that ask for the conversion of
	// individual document files (PDF, office, audio, ...). Reading and
	// describing already indexed documents is not affected. The environment
	// variable GLEANN_MCP_DOC_INGEST=off has the same effect.
	DisableDocIngest bool
	// MaxUploadBytes caps content_base64/path uploads through
	// gleann_index_file. Zero uses the built-in 64 MiB default.
	MaxUploadBytes int64
	// UploadInboxDir is the optional directory from which gleann_index_file
	// accepts a path instead of content_base64. Empty disables path uploads.
	UploadInboxDir string
	// Runtime optionally supplies a shared searcher cache/invalidation path
	// (used when mounted inside gleann serve over Streamable HTTP).
	Runtime Runtime
}

// Server wraps the mark3labs MCP server.
type Server struct {
	mcpServer       *server.MCPServer
	embedder        gleann.EmbeddingComputer
	config          gleann.Config
	version         string
	cleanToolNames  bool
	toolsProfile    string
	searcherMu      sync.Mutex
	searchers       map[string]*gleann.LeannSearcher
	searcherLRU     []string                               // tracks access order: most recent at end
	searcherRefs    map[*gleann.LeannSearcher]*searcherRef // borrowers of each searcher, guarded by searcherMu
	memPool         *mcpMemoryPool                         // Memory Engine: generic Entity/RELATES_TO graph
	blockMem        *blockMemPool                          // SQLite hierarchical memory blocks (pkg/memory)
	gPool           *graphPool                             // Community detection graph pool
	syncRunner      syncRunnerFunc
	syncMu          sync.Mutex
	syncTasks       map[string]*syncTask
	syncWaitTimeout time.Duration
	// buildConfig is the full configuration used for in-process builds
	// (backend, chunking, multimodal, ...); nil falls back to config.
	buildConfig *gleann.Config
	lifeOnce    sync.Once
	lifeCtx     context.Context
	lifeCancel  context.CancelFunc
	// expander is the shared HyDE query expander (rebuilt if chat/expand config changes).
	expandMu  sync.Mutex
	expandKey string
	expander  *gleann.LLMQueryExpander
	// gain tracks cumulative token savings from gleann_shell and gleann_read
	// calls in this server process (reported by gleann_gain); guarded by gainMu.
	gainMu sync.Mutex
	gain   gleann.TokenGain
	// docIngestOff refuses gleann_sync calls that convert document files
	// (Config.DisableDocIngest, GLEANN_MCP_DOC_INGEST=off).
	docIngestOff bool
	// maxIngestBytes overrides maxIngestFileBytes (tests); 0 = the default.
	maxIngestBytes int64
	// maxUploadBytes caps gleann_index_file inputs (0 = 64 MiB default).
	maxUploadBytes int64
	// uploadInboxDir optionally enables the path form of gleann_index_file.
	uploadInboxDir string
	// runtime, when set, delegates searcher cache/invalidation to the host.
	runtime Runtime

	// rootMu guards workspaceRoot updated by MCP roots/list_changed.
	// IndexDir is never overwritten by client roots.
	rootMu        sync.RWMutex
	workspaceRoot string

	// session tracks the per-server active work session (never process-global).
	session activeSession
}

// chatConfig returns the LLM settings of the current server configuration.
func (s *Server) chatConfig() gleann.ChatConfig {
	cfg := s.currentConfig()
	chatConfig := gleann.DefaultChatConfig()
	if cfg.LLMModel != "" {
		chatConfig.Model = cfg.LLMModel
	}
	if cfg.LLMProvider != "" {
		chatConfig.Provider = gleann.LLMProvider(cfg.LLMProvider)
	}
	cfg.ApplyChatEndpoint(&chatConfig)
	return chatConfig
}

// queryExpander returns the shared HyDE expander (expand_model or the chat
// model), rebuilding it if the live config endpoint or model changes.
func (s *Server) queryExpander() *gleann.LLMQueryExpander {
	cc := s.chatConfig()
	if m := s.currentConfig().SearchConfig.ExpandModel; m != "" {
		cc.Model = m
	}
	cc.MaxTokens = 120
	key := fmt.Sprintf("%s|%s|%s|%s", cc.Provider, cc.BaseURL, cc.Model, cc.APIKey)
	s.expandMu.Lock()
	defer s.expandMu.Unlock()
	if s.expander == nil || s.expandKey != key {
		s.expander = gleann.NewLLMQueryExpander(gleann.NullSearcher{}, cc)
		s.expandKey = key
	}
	return s.expander
}

// NewServer initializes a new MCP server that exposes Gleann capabilities using the SDK.
func NewServer(cfg Config) *Server {
	version := cfg.Version
	if version == "" {
		version = "dev"
	}

	glCfg := gleann.DefaultConfig()
	if cfg.BuildConfig != nil {
		glCfg = *cfg.BuildConfig
	}
	if cfg.IndexDir != "" {
		glCfg.IndexDir = cfg.IndexDir
	}
	if cfg.EmbeddingModel != "" {
		glCfg.EmbeddingModel = cfg.EmbeddingModel
	}
	if cfg.EmbeddingProvider != "" {
		glCfg.EmbeddingProvider = cfg.EmbeddingProvider
	}
	if cfg.OllamaHost != "" {
		glCfg.OllamaHost = cfg.OllamaHost
	}
	if cfg.OllamaAPIKey != "" {
		glCfg.OllamaAPIKey = cfg.OllamaAPIKey
	}
	if cfg.OpenAIAPIKey != "" {
		glCfg.OpenAIAPIKey = cfg.OpenAIAPIKey
	}
	if cfg.OpenAIBaseURL != "" {
		glCfg.OpenAIBaseURL = cfg.OpenAIBaseURL
	}
	if cfg.EmbeddingBaseURL != "" {
		glCfg.EmbeddingBaseURL = cfg.EmbeddingBaseURL
	}
	if cfg.EmbeddingAPIKey != "" {
		glCfg.EmbeddingAPIKey = cfg.EmbeddingAPIKey
	}
	if cfg.EmbeddingBatchSize > 0 {
		glCfg.EmbeddingBatchSize = cfg.EmbeddingBatchSize
	}
	if cfg.EmbeddingConcurrency > 0 {
		glCfg.EmbeddingConcurrency = cfg.EmbeddingConcurrency
	}
	if cfg.EmbeddingMaxChars != nil {
		glCfg.EmbeddingMaxChars = cfg.EmbeddingMaxChars
	}
	if cfg.EmbeddingQueryTimeout != "" {
		glCfg.EmbeddingQueryTimeout = cfg.EmbeddingQueryTimeout
	}
	if cfg.BuildPromptTemplate != "" {
		glCfg.BuildPromptTemplate = cfg.BuildPromptTemplate
	}
	if cfg.QueryPromptTemplate != "" {
		glCfg.QueryPromptTemplate = cfg.QueryPromptTemplate
	}
	if cfg.LLMProvider != "" {
		glCfg.LLMProvider = cfg.LLMProvider
	}
	if cfg.LLMModel != "" {
		glCfg.LLMModel = cfg.LLMModel
	}
	if cfg.SearcherCacheBudget > 0 {
		glCfg.SearcherCacheBudget = cfg.SearcherCacheBudget
	}

	embedder := embedding.NewComputer(embedding.OptionsFromConfig(glCfg, cfg.EmbeddingModel))

	if cfg.MaxUploadBytes <= 0 {
		if v := strings.TrimSpace(os.Getenv("GLEANN_MCP_MAX_UPLOAD_BYTES")); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
				cfg.MaxUploadBytes = n
			}
		}
	}
	if cfg.UploadInboxDir == "" {
		cfg.UploadInboxDir = strings.TrimSpace(os.Getenv("GLEANN_MCP_UPLOAD_INBOX"))
	}

	// Resolve the effective profile before the SDK server is built: the
	// initialize instructions must describe the tools this server actually
	// registers, including when the profile comes from GLEANN_TOOLS.
	toolsProfile := effectiveToolsProfile(cfg.ToolsProfile)
	if unknown := unknownProfileTools(toolsProfile); len(unknown) > 0 {
		log.Printf("warning: unknown tools in the tool list: %s (use core, full or tool names such as gleann_search)", strings.Join(unknown, ", "))
	}

	// The document counts name the indexes, so a client that is pinned to one
	// gets the instructions without them.
	pinnedInstructions := serverInstructionsWithDocsClean(toolsProfile, "", cfg.CleanToolNames)
	hooks := &server.Hooks{}
	hooks.AddAfterInitialize(func(ctx context.Context, _ any, _ *mcp.InitializeRequest, res *mcp.InitializeResult) {
		if res != nil && !clientpin.FromContext(ctx).Empty() {
			res.Instructions = pinnedInstructions
		}
	})
	hooks.AddAfterDiscover(func(ctx context.Context, _ any, _ *mcp.DiscoverRequest, res *mcp.DiscoverResult) {
		if res != nil && !clientpin.FromContext(ctx).Empty() {
			res.Instructions = pinnedInstructions
		}
	})

	s := server.NewMCPServer("gleann-mcp", version,
		server.WithHooks(hooks),
		server.WithRoots(),
		server.WithInstructions(serverInstructionsWithCatalogClean(toolsProfile, documentSummary(cfg.IndexDir), indexCatalogSummary(cfg.IndexDir), cfg.CleanToolNames)),
	)

	srv := &Server{
		mcpServer:      s,
		config:         glCfg,
		version:        version,
		cleanToolNames: cfg.CleanToolNames,
		toolsProfile:   toolsProfile,
		embedder:       embedder,
		searchers:      make(map[string]*gleann.LeannSearcher),
		memPool:        newMCPMemoryPool(cfg.IndexDir),
		blockMem:       &blockMemPool{},
		syncTasks:      make(map[string]*syncTask),
		buildConfig:    cfg.BuildConfig,
		docIngestOff:   cfg.DisableDocIngest || strings.EqualFold(strings.TrimSpace(os.Getenv("GLEANN_MCP_DOC_INGEST")), "off"),
		maxUploadBytes: cfg.MaxUploadBytes,
		uploadInboxDir: cfg.UploadInboxDir,
		runtime:        cfg.Runtime,
	}

	// Wire the VectorSyncer factory (every build).
	srv.wireMemorySyncer(cfg, glCfg, embedder)

	// Register tools natively with the SDK (respecting cleanToolNames)
	srv.addTool(srv.buildSearchTool(), srv.handleSearch)
	srv.addTool(srv.buildSearchMultiTool(), srv.handleSearchMulti)
	srv.addTool(srv.buildDefTool(), srv.handleDef)
	srv.addTool(srv.buildListTool(), srv.handleList)
	srv.addTool(srv.buildHealthTool(), srv.handleHealth)
	srv.addTool(srv.buildStorageTool(), srv.handleStorage)
	srv.addTool(srv.buildPassagesTool(), srv.handlePassages)
	srv.addTool(srv.buildSectionsTool(), srv.handleSections)
	srv.addTool(srv.buildRetrieveTool(), srv.handleRetrieve)
	srv.addTool(srv.buildIndexDeleteTool(), srv.handleIndexDelete)
	srv.addTool(srv.buildIndexFileTool(), srv.handleIndexFile)
	srv.addTool(srv.buildAskTool(), srv.handleAsk)
	srv.addTool(srv.buildGraphNeighborsTool(), srv.handleGraphNeighbors)
	srv.addTool(srv.buildDocumentLinksTool(), srv.handleDocumentLinks)
	srv.addTool(srv.buildReadFullDocumentTool(), srv.handleReadFullDocument)
	srv.addTool(srv.buildDocumentTOCTool(), srv.handleDocumentTOC)
	srv.addTool(srv.buildImpactTool(), srv.handleImpact)

	// Progressive disclosure — compact search + batch fetch + citation lookup.
	srv.addTool(srv.buildSearchIDsTool(), srv.handleSearchIDs)
	srv.addTool(srv.buildFetchTool(), srv.handleFetch)
	srv.addTool(srv.buildGetTool(), srv.handleGet)

	// Session tracking — log searches/asks to SQLite for cross-session context.
	srv.addTool(srv.buildSessionStartTool(), srv.handleSessionStart)
	srv.addTool(srv.buildSessionEndTool(), srv.handleSessionEnd)
	srv.addTool(srv.buildSessionStatusTool(), srv.handleSessionStatus)

	// Memory Block tools — persistent hierarchical memory (SQLite, no CGo).
	srv.addTool(srv.buildMemoryRememberTool(), srv.handleMemoryRemember)
	srv.addTool(srv.buildMemoryForgetTool(), srv.handleMemoryForget)
	srv.addTool(srv.buildMemorySearchTool(), srv.handleMemorySearch)
	srv.addTool(srv.buildMemoryListTool(), srv.handleMemoryList)
	srv.addTool(srv.buildMemoryContextTool(), srv.handleMemoryContext)
	srv.addTool(srv.buildMemoryFailureAddTool(), srv.handleMemoryFailureAdd)
	srv.addTool(srv.buildMemoryFailureListTool(), srv.handleMemoryFailureList)

	// Batch query — run multiple questions concurrently.
	srv.addTool(srv.buildBatchAskTool(), srv.handleBatchAsk)

	// Memory Engine tools — external agents can manipulate the knowledge graph directly.
	srv.addTool(srv.buildInjectKGTool(), srv.handleInjectKG)
	srv.addTool(srv.buildDeleteEntityTool(), srv.handleDeleteEntity)
	srv.addTool(srv.buildTraverseKGTool(), srv.handleTraverseKG)

	// Graph stats + symbols_in_file.
	srv.addTool(srv.buildGraphStatsTool(), srv.handleGraphStats)
	srv.addTool(srv.buildSymbolsInFileTool(), srv.handleSymbolsInFile)

	// Shell compression + mode-aware file read + token gain tracking.
	srv.addTool(srv.buildShellTool(), srv.handleShell)
	srv.addTool(srv.buildReadTool(), srv.handleRead)
	srv.addTool(srv.buildDocInfoTool(), srv.handleDocInfo)
	srv.addTool(srv.buildGainTool(), srv.handleGain)

	// On-demand index synchronization tool
	srv.addTool(srv.buildSyncTool(), srv.handleSync)

	// Community detection tools (SQLite code graph, every build).
	srv.initGraphPool()
	srv.registerGraphTools()

	// Register Prompts API templates
	srv.registerPrompts()

	// Register Roots API handler
	srv.registerRootsHandler()

	// Register generic index list resource
	s.AddResource(mcp.Resource{
		URI:         "gleann://indexes",
		Name:        "Gleann Indexes List",
		Description: "List of all initialized Gleann indexes in the system",
		MIMEType:    "text/plain",
	}, srv.handleIndexListResource)

	// Register specific file read template
	s.AddResourceTemplate(mcp.NewResourceTemplate(
		"gleann://{index}/{file_path}",
		"Read File Content",
		mcp.WithTemplateDescription("Read the full extracted content of a source code file or document in a specific Gleann index"),
		mcp.WithTemplateMIMEType("text/plain"),
	), srv.handleReadResource)

	return srv
}

// addTool registers a tool with the MCP server if enabled by the active tools profile.
// Strips the "gleann_" prefix if cleanToolNames is enabled.
// toolDisplayName returns the registered name of a canonical tool (stripping
// "gleann_" when --clean-names is active).
func (s *Server) toolDisplayName(canonical string) string {
	if s.cleanToolNames {
		return strings.TrimPrefix(canonical, "gleann_")
	}
	return canonical
}

// listIndexHint returns a profile-aware hint for finding available indexes.
func (s *Server) listIndexHint() string {
	if s.isToolEnabled("gleann_list") {
		return fmt.Sprintf("use %s to see available indexes", s.toolDisplayName("gleann_list"))
	}
	return "read the gleann://indexes resource or pass index explicitly"
}

func (s *Server) cleanToolText(text string) string {
	if !s.cleanToolNames {
		return text
	}
	return cleanGleannToolRefRe.ReplaceAllString(text, "$1")
}

func (s *Server) addTool(tool mcp.Tool, handler server.ToolHandlerFunc) {
	if !s.isToolEnabled(tool.Name) {
		return
	}
	// Annotations are keyed by the canonical name, so attach them before
	// --clean-names strips a prefix.
	canonical := tool.Name
	annotateTool(&tool)
	if s.cleanToolNames {
		tool.Name = strings.TrimPrefix(tool.Name, "gleann_")
		tool.Description = s.cleanToolText(tool.Description)
		for k, rawProp := range tool.InputSchema.Properties {
			if propMap, ok := rawProp.(map[string]any); ok {
				if desc, ok := propMap["description"].(string); ok && desc != "" {
					propMap["description"] = s.cleanToolText(desc)
					tool.InputSchema.Properties[k] = propMap
				}
			}
		}
		orig := handler
		handler = func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			res, err := orig(ctx, req)
			if res != nil {
				for i, c := range res.Content {
					if tc, ok := c.(mcp.TextContent); ok {
						tc.Text = s.cleanToolText(tc.Text)
						res.Content[i] = tc
					}
				}
			}
			return res, err
		}
	}
	s.mcpServer.AddTool(tool, s.authorizeTool(canonical, s.limitTool(canonical, handler)))
}

func (s *Server) Run() {
	log.Println("gleann MCP server starting with SDK (stdio)...")
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	// Stdout belongs to the protocol: one stray line of a library ends the
	// session in some clients, so everything else goes to stderr.
	out := os.Stdout
	os.Stdout = os.Stderr
	defer func() { os.Stdout = out }()
	if err := server.NewStdioServer(s.mcpServer).Listen(ctx, os.Stdin, out); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
			log.Println("gleann MCP server stopped cleanly")
			return
		}
		log.Fatalf("Server error: %v", err)
	}
}

// lifetime returns a context cancelled by Close; background index builds
// started by gleann_sync are bound to it.
func (s *Server) lifetime() context.Context {
	s.lifeOnce.Do(func() {
		s.lifeCtx, s.lifeCancel = context.WithCancel(context.Background())
	})
	return s.lifeCtx
}

// Close releases all resources held by the MCP server (graph and memory handles, etc.)
// and cancels in-flight background index builds.
func (s *Server) Close() {
	s.lifetime()
	s.lifeCancel()
	if s.memPool != nil {
		s.memPool.closeAll()
	}
	if s.blockMem != nil {
		s.blockMem.close()
	}
	s.searcherMu.Lock()
	var toClose []*gleann.LeannSearcher
	for _, searcher := range s.searchers {
		if sr := s.retireSearcherLocked(searcher); sr != nil {
			toClose = append(toClose, sr)
		}
	}
	s.searchers = make(map[string]*gleann.LeannSearcher)
	s.searcherLRU = nil
	s.searcherMu.Unlock()
	for _, sr := range toClose {
		sr.Close()
	}
	s.closeGraphPool()
}

// currentConfig returns the effective config for operations that build or
// search outside the cached searcher path. Embedded hosts supply a live
// snapshot of the REST server config; standalone keeps its own.
func (s *Server) currentConfig() gleann.Config {
	if s.runtime != nil {
		return s.runtime.Config()
	}
	return s.config
}

// currentEmbedder returns the embedding computer matching currentConfig.
func (s *Server) currentEmbedder() gleann.EmbeddingComputer {
	if s.runtime != nil {
		if e := s.runtime.Embedder(); e != nil {
			return e
		}
	}
	return s.embedder
}
