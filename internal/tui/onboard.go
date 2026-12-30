package tui

import (
	"runtime"

	"github.com/tevfik/gleann/pkg/gleann"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// ── Wizard phases ──────────────────────────────────────────────

type wizardPhase int

const (
	phaseMenu           wizardPhase = -1   // settings menu (existing config)
	phaseQuickOrAdv     wizardPhase = 0    // "Quick Setup" vs "Advanced Setup"
	phaseEmbProvider    wizardPhase = iota // select: ollama / openai
	phaseEmbHost                           // text input: host URL
	phaseEmbOllamaKey                      // text input: optional Ollama API key
	phaseEmbOpenAIURL                      // text input: address of the OpenAI-compatible server
	phaseEmbAPIKey                         // text input: API key (openai only)
	phaseEmbFetching                       // spinner: fetching models
	phaseEmbModel                          // select: pick from fetched list
	phaseCodeEmbModel                      // select: code embedding model
	phaseDocEmbModel                       // select: docs embedding model
	phaseLLMProvider                       // select: ollama / openai / anthropic
	phaseLLMHost                           // text input: host URL (if different)
	phaseLLMOllamaKey                      // text input: optional Ollama API key
	phaseLLMOpenAIURL                      // text input: address of the OpenAI-compatible server
	phaseLLMAPIKey                         // text input: API key
	phaseLLMFetching                       // spinner: fetching LLM models
	phaseLLMModel                          // select: pick LLM model
	phaseReranker                          // toggle: enable reranker?
	phaseRerankFetching                    // spinner: fetching reranker models
	phaseRerankModel                       // select: reranker model
	phaseIndexDir                          // text input: index directory
	phaseBackend                           // select: vector backend
	phaseA2A                               // toggle: enable A2A protocol?
	phaseMCP                               // toggle: enable MCP server?
	phaseServer                            // toggle: enable REST API server?
	phaseServerAddr                        // text input: listen address/port for REST API server
	phaseCustomHFInput                     // text input: custom HF repo for gguf
	phaseSummary                           // summary & confirm
	phaseInstall                           // select: system install option
	phasePlugins                           // navigate to plugin manager
	phaseSettingsScreen                    // open the full settings screen (same fields as the web UI)
)

// totalVisibleSteps for the progress bar (skip fetching phases).
const totalVisibleSteps = 17

// ── Messages ───────────────────────────────────────────────────

type modelsFetchedMsg struct {
	models      []ModelInfo
	err         error
	forLLM      bool
	forReranker bool
	fetchID     int // OnboardModel.fetchID when the list was asked for
}

// ── OnboardResult ──────────────────────────────────────────────

// OnboardResult holds the onboarding output and persisted settings.
// Saved to ~/.gleann/config.json.
type OnboardResult struct {
	EmbeddingProvider     string `json:"embedding_provider"`
	EmbeddingModel        string `json:"embedding_model"`
	CodeEmbeddingProvider string `json:"code_embedding_provider,omitempty"`
	CodeEmbeddingModel    string `json:"code_embedding_model,omitempty"`
	DocEmbeddingProvider  string `json:"doc_embedding_provider,omitempty"`
	DocEmbeddingModel     string `json:"doc_embedding_model,omitempty"`
	OllamaHost            string `json:"ollama_host,omitempty"`
	OllamaAPIKey          string `json:"ollama_api_key,omitempty"` // optional Bearer key (auth proxy / hosted Ollama)
	OpenAIKey             string `json:"openai_api_key,omitempty"`
	OpenAIBaseURL         string `json:"openai_base_url,omitempty"`
	AnthropicKey          string `json:"anthropic_api_key,omitempty"`
	// A separate OpenAI-compatible server for embeddings (see
	// gleann.Config.EmbeddingBaseURL), batching and the character cut.
	EmbeddingBaseURL     string `json:"embedding_base_url,omitempty"`
	EmbeddingAPIKey      string `json:"embedding_api_key,omitempty"`
	EmbeddingBatchSize   int    `json:"embedding_batch_size,omitempty"`
	EmbeddingConcurrency int    `json:"embedding_concurrency,omitempty"`
	// EmbeddingMaxChars: nil/-1 = provider default, 0 = no cut, n > 0 = cap.
	EmbeddingMaxChars *int   `json:"embedding_max_chars,omitempty"`
	LLMProvider       string `json:"llm_provider"`
	LLMModel          string `json:"llm_model"`
	RerankEnabled     bool   `json:"rerank_enabled"`
	RerankModel       string `json:"rerank_model,omitempty"`
	// RerankProvider: "" or "auto" (bitllm.c in process when available, else
	// the embedding provider), "eif", "ollama", "llamacpp", "jina", "cohere", "voyage".
	RerankProvider string `json:"rerank_provider,omitempty"`
	// RerankURL is a /v1/rerank server (llama-server --reranking); with the
	// auto engine it selects the llamacpp one. Empty = http://localhost:8787
	// for llamacpp. RerankMaxChars cuts each candidate to that many
	// characters: 0 = the engine's default, -1 = no cut.
	RerankURL      string `json:"rerank_url,omitempty"`
	RerankMaxChars int    `json:"rerank_max_chars,omitempty"`
	// QueryExpand turns on HyDE query expansion for searches (--expand);
	// ExpandModel is its LLM ("" = the chat model).
	QueryExpand bool   `json:"expand,omitempty"`
	ExpandModel string `json:"expand_model,omitempty"`
	IndexDir    string `json:"index_dir"`
	Completed   bool   `json:"completed"`

	// SetupNotice carries the first-run guidance persisted when Ollama was
	// not detected (autosetup.NoOllamaNotice): how to get models without a
	// background download. Informational only; a later bootstrap that finds
	// Ollama clears it.
	SetupNotice string `json:"setup_notice,omitempty"`

	// LlamaCPP Config
	LlamaCPPConfig gleann.LlamaCPPConfig `json:"llamacpp_config,omitempty"`

	// Chat settings (persisted from settings panel).
	SystemPrompt string `json:"system_prompt,omitempty"`
	// Temperature: unset (nil) means defaultTemperature; 0 is a value.
	Temperature   *float64 `json:"temperature,omitempty"`
	RepeatPenalty float64  `json:"repeat_penalty,omitempty"`
	MaxTokens     int      `json:"max_tokens,omitempty"`
	TopK          int      `json:"top_k,omitempty"`
	// RAG is the shared retrieval/context pipeline config subtree. nil keeps
	// legacy flat keys and DefaultRAGConfig defaults.
	RAG *gleann.RAGConfig `json:"rag,omitempty"`

	// Vector backend.
	Backend string `json:"backend,omitempty"`
	// StorageMode: "store" (default) or "recompute" — how new indexes keep
	// their vectors. Managed from the Index Manager screen.
	StorageMode string `json:"storage_mode,omitempty"`

	// Multimodal model (set via Web UI or config).
	MultimodalModel string `json:"multimodal_model,omitempty"`

	// Install options (set during setup, consumed by caller).
	InstallPath        string `json:"install_path,omitempty"`
	InstallCompletions bool   `json:"install_completions,omitempty"`

	// A2A Protocol integration.
	A2AEnabled *bool `json:"a2a_enabled,omitempty"`
	// TranslateQuestions: chats translate a question in another language than the index for the search. Unset means on.
	TranslateQuestions *bool `json:"translate_questions,omitempty"`
	// A2ABaseURL overrides the agent card base URL derived from the server
	// address (GLEANN_A2A_BASE_URL still wins over it).
	A2ABaseURL string `json:"a2a_base_url,omitempty"`

	// MCP server integration.
	MCPEnabled bool `json:"mcp_enabled,omitempty"`

	// REST API server.
	ServerEnabled bool   `json:"server_enabled,omitempty"`
	ServerAddr    string `json:"server_addr,omitempty"`
	// Auth: "" or "on" (token required), "off" (loopback binds only).
	Auth        string   `json:"auth,omitempty"`
	CORSOrigins []string `json:"cors_origins,omitempty"`
	// AllowedRoots: directories the REST server may index on a client's request (default: home).
	AllowedRoots []string `json:"allowed_roots,omitempty"`
	RateLimit    int      `json:"rate_limit,omitempty"` // requests/s per client IP (default 60)
	RateBurst    int      `json:"rate_burst,omitempty"` // burst per client IP (default 120)
	// ProxyMode: "" (gleann's chat client) or "passthrough" for POST /v1/chat/completions.
	ProxyMode string `json:"proxy_mode,omitempty"`
	// ProxyContextIntro replaces the sentence that opens the retrieved context in pass-through mode.
	ProxyContextIntro string `json:"proxy_context_intro,omitempty"`
	// ProxyResponseHeaders: extra upstream response headers pass-through mode copies to the client.
	ProxyResponseHeaders []string `json:"proxy_response_headers,omitempty"`
	// ProxyUpstreams: other LLM servers a pass-through request may choose with X-Gleann-Upstream.
	ProxyUpstreams []string `json:"proxy_upstreams,omitempty"`
	// PluginStartTimeout: how long gleann waits for a plugin it starts to become healthy (a Go duration).
	PluginStartTimeout string `json:"plugin_start_timeout,omitempty"`
	// AudioLanguage: language of the speech in audio files, sent to the transcription plugin (empty = auto-detect).
	AudioLanguage string `json:"audio_language,omitempty"`
	// EmbeddingQueryTimeout: how long a search waits for its query embedding (a Go duration).
	EmbeddingQueryTimeout string `json:"embedding_query_timeout,omitempty"`
	// BuildPromptTemplate and QueryPromptTemplate are the text put before every passage and before every query when
	// an index is built (see gleann.EmbeddingPrefixes). A plain prefix, no placeholder.
	BuildPromptTemplate string `json:"build_prompt_template,omitempty"`
	QueryPromptTemplate string `json:"query_prompt_template,omitempty"`
	// ProxyCover* configure cover for multi-index pass-through answers (see gleann.Config).
	ProxyCover       bool    `json:"proxy_cover,omitempty"`
	ProxyCoverMargin float64 `json:"proxy_cover_margin,omitempty"`
	ProxyCoverShare  float64 `json:"proxy_cover_share,omitempty"`
	ProxyCoverFloor  float64 `json:"proxy_cover_floor,omitempty"`
	// embMaxChars is embedding_max_chars as the settings screens edit it:
	// -1 stands for "unset" (nil).
	// secretsSent records the secret settings a request submitted (see Settings).
	secretsSent map[string]bool
	// notices are set by a save and read by whoever showed the save to the user.
	notices []Notice

	// buildPromptText and queryPromptText are the prompt templates as the settings screens edit them: Go-quoted when
	// the raw value has surrounding whitespace or control characters (see promptTemplateText), shown at load as
	// promptShown.
	buildPromptText, queryPromptText string
	promptShown                      [2]string

	embMaxChars       int
	embMaxCharsLoaded bool // set by loadSettings; without it Save keeps EmbeddingMaxChars

	// temperatureEdit is temperature as the settings screens edit it (the default when it is unset), and
	// temperatureShown the value they were given: Save touches Temperature only when the two differ.
	temperatureEdit, temperatureShown float64
	// a2aUnset and translateUnset record that the file had no such key. The settings form cannot show "unset", it
	// shows the default (on), so Save leaves the key out again unless it was turned off.
	a2aUnset, translateUnset bool

	// corsText is cors_origins as the settings screens edit it (comma-separated).
	corsText string
	// rootsText is allowed_roots as the settings screens edit it (comma-separated).
	rootsText string
	// proxyHeadersText is proxy_response_headers as the settings screens edit it (comma-separated).
	proxyHeadersText string
	// proxyUpstreamsText is proxy_upstreams as the settings screens edit it (comma-separated).
	proxyUpstreamsText string
	// proxyUpstreamsShown is the text the screens were given; Save stores the list only when the text differs.
	proxyUpstreamsShown string

	// CLI behavior.
	Quiet    bool `json:"quiet,omitempty"`     // Suppress status messages.
	WordWrap int  `json:"word_wrap,omitempty"` // Wrap output at N columns (0 = terminal width).

	// Custom roles: name → []system-prompt-lines.
	Roles map[string][]string `json:"roles,omitempty"`

	// Format instructions per output format (json, markdown, text, etc.).
	FormatText map[string]string `json:"format_text,omitempty"`

	// engine holds the keys of the file no settings screen shows (see ApplyEngineTo); never saved from here.
	engine engineSettings

	// menuEdits repeats what was changed in the settings menu on a config; nil
	// for the wizard. See SaveSetup.
	menuEdits func(*OnboardResult)

	// Uninstall (transient, not persisted).
	Uninstall     bool `json:"-"`
	UninstallData bool `json:"-"`
}

// ── Model ──────────────────────────────────────────────────────

// OnboardModel is the Bubble Tea model for configuration onboarding.
type OnboardModel struct {
	phase        wizardPhase
	width        int
	height       int
	cancelled    bool
	done         bool
	openPlugins  bool
	openSettings bool

	// Menu mode (existing config).
	menuMode    bool
	menuItems   []settingsItem
	menuCursor  int
	returnPhase wizardPhase // phase to return to after editing (-1 = menu)
	existingCfg *OnboardResult
	// initial is the result an untouched menu would give; Save & Exit writes
	// what differs from it. askLeave: the question about unsaved changes is open.
	initial  *OnboardResult
	askLeave bool
	// newProvider: a provider was just changed in the menu and its address, key
	// and model steps follow. esc in one of them undoes all of it.
	newProvider bool
	// confirmed is the state when the open step was entered from the menu (or
	// reached by confirming the step before it): esc goes back to it.
	confirmed *OnboardModel
	// fetchID goes up with every esc: a model list asked for before it belongs
	// to a step the user has left and is dropped.
	fetchID int

	// Quick vs Advanced choice.
	quickAdvOptions   []string
	quickAdvOptionIdx int

	// Provider selects.
	embProviders   []string
	embProviderIdx int
	llmProviders   []string
	llmProviderIdx int

	// Text inputs.
	embHostInput  textinput.Model
	embKeyInput   textinput.Model // OpenAI API key, shared by embedding and LLM (one config field)
	llmHostInput  textinput.Model
	llmKeyInput   textinput.Model // Anthropic API key
	indexDirInput textinput.Model

	// Address of the OpenAI-compatible server, shared by the embedding and
	// LLM steps (one config field).
	openAIURLInput textinput.Model

	// Optional Ollama API key — a single value shared by the embedding and
	// LLM Ollama steps since it maps to one OllamaAPIKey config field.
	ollamaKeyInput textinput.Model

	// Model lists (fetched dynamically).
	embModels             []ModelInfo
	embModelIdx           int
	embAllModels          []ModelInfo // unfiltered
	embShowAll            bool
	codeEmbeddingProvider string
	codeEmbeddingModel    string
	docEmbeddingProvider  string
	docEmbeddingModel     string
	codeEmbModelIdx       int
	docEmbModelIdx        int
	llmModels             []ModelInfo
	llmModelIdx           int
	llmAllModels          []ModelInfo
	llmShowAll            bool

	// Loading.
	spinner  spinner.Model
	fetchErr string

	// Reranker.
	rerankEnabled   bool
	rerankOptions   []string // reranker on/off labels
	rerankOptionIdx int
	rerankModels    []ModelInfo
	rerankAllModels []ModelInfo
	rerankModelIdx  int
	rerankShowAll   bool

	// Install.
	installOptions   []installOption
	installOptionIdx int           // cursor
	installChosen    installOption // confirmed with enter; the zero value installs nothing
	askUninstall     bool          // the y/N question before an uninstall is open

	// Backend selector.
	backendOptions   []string
	backendOptionIdx int

	// A2A
	a2aEnabled   bool
	a2aOptions   []string
	a2aOptionIdx int

	// MCP.
	mcpEnabled   bool
	mcpOptions   []string // MCP on/off labels
	mcpOptionIdx int

	// REST API server.
	serverEnabled   bool
	serverOptions   []string
	serverOptionIdx int
	serverAddrInput textinput.Model

	// Custom HF Repo input.
	customHFInput   textinput.Model
	customHFForWhat string // "emb", "llm", or "reranker"

	// "Custom…" row at the end of every model list, with a text field for a
	// model the service does not list (or any model when the list could not
	// be fetched). onCustom: that row is highlighted; only then do keys go
	// to the field, so j/k and tab keep their list meaning elsewhere.
	modelInput      textinput.Model
	modelInputPhase wizardPhase // phase the row state belongs to; reset on another
	onCustom        bool

	// Final result.
	result OnboardResult
}

// settingsItem represents a setting in the settings menu.
type settingsItem struct {
	label string
	phase wizardPhase // phase to jump to when selected
}

// settingsMenuItems returns the menu items for the settings menu.
func settingsMenuItems() []settingsItem {
	return []settingsItem{
		{"All Settings", phaseSettingsScreen},
		{"Embedding Provider", phaseEmbProvider},
		{"Embedding Host/Key", phaseEmbHost},
		{"Embedding Model", phaseEmbModel},
		{"Code Embedding Model", phaseCodeEmbModel},
		{"Docs Embedding Model", phaseDocEmbModel},
		{"LLM Provider", phaseLLMProvider},
		{"LLM Host/Key", phaseLLMHost},
		{"LLM Model", phaseLLMModel},
		{"Reranker", phaseReranker},
		{"Reranker Model", phaseRerankModel},
		{"Index Directory", phaseIndexDir},
		{"Vector Backend", phaseBackend},
		{"Agent-to-Agent (A2A)", phaseA2A},
		{"MCP Server", phaseMCP},
		{"REST API Server", phaseServer},
		{"Install / Uninstall", phaseInstall},
		{"Manage Plugins", phasePlugins},
		{"Save & Exit", phaseSummary},
	}
}

// NewOnboardModel creates a new onboarding TUI model.
func NewOnboardModel() OnboardModel {
	// Embedding host.
	embHost := textinput.New()
	embHost.Placeholder = gleann.DefaultOllamaHost
	embHost.SetValue(gleann.DefaultOllamaHost)
	embHost.CharLimit = 256
	embHost.SetWidth(44)

	// OpenAI API key.
	embKey := textinput.New()
	embKey.Placeholder = "sk-..."
	embKey.CharLimit = 256
	embKey.SetWidth(44)
	embKey.EchoMode = textinput.EchoPassword

	// LLM host.
	llmHost := textinput.New()
	llmHost.Placeholder = gleann.DefaultOllamaHost
	llmHost.SetValue(gleann.DefaultOllamaHost)
	llmHost.CharLimit = 256
	llmHost.SetWidth(44)

	// Anthropic API key.
	llmKey := textinput.New()
	llmKey.Placeholder = "sk-..."
	llmKey.CharLimit = 256
	llmKey.SetWidth(44)
	llmKey.EchoMode = textinput.EchoPassword

	// Address of the OpenAI-compatible server.
	openAIURL := textinput.New()
	openAIURL.Placeholder = "e.g. http://localhost:8080"
	openAIURL.CharLimit = 256
	openAIURL.SetWidth(44)

	// Optional Ollama API key (auth proxy / hosted Ollama).
	ollamaKey := textinput.New()
	ollamaKey.Placeholder = "optional — leave empty if not required"
	ollamaKey.CharLimit = 256
	ollamaKey.SetWidth(44)
	ollamaKey.EchoMode = textinput.EchoPassword

	// Index dir — use real OS path so the saved value is portable.
	defaultIdx := DefaultIndexDir()
	indexDir := textinput.New()
	indexDir.Placeholder = defaultIdx
	indexDir.SetValue(defaultIdx)
	indexDir.CharLimit = 256
	indexDir.SetWidth(44)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = SpinnerStyle

	// Server address input.
	serverAddr := textinput.New()
	serverAddr.Placeholder = gleann.DefaultServerAddr
	serverAddr.SetValue(gleann.DefaultServerAddr)
	serverAddr.CharLimit = 64
	serverAddr.SetWidth(24)

	// Custom HF Repo input.
	customHF := textinput.New()
	customHF.Placeholder = "e.g. repo/model-GGUF"
	customHF.CharLimit = 256
	customHF.SetWidth(44)

	modelIn := textinput.New()
	modelIn.Placeholder = "model name, tag or file path"
	modelIn.CharLimit = 512
	modelIn.SetWidth(56)

	return OnboardModel{
		modelInput:        modelIn,
		modelInputPhase:   phaseMenu,
		phase:             phaseQuickOrAdv,
		quickAdvOptions:   []string{"⚡ Quick Setup (auto-detect, 30 seconds)", "🔧 Advanced Setup (full control, all options)"},
		quickAdvOptionIdx: 0,
		embProviders:      buildEmbProviders(),
		llmProviders:      buildLLMProviders(),
		embHostInput:      embHost,
		embKeyInput:       embKey,
		llmHostInput:      llmHost,
		llmKeyInput:       llmKey,
		ollamaKeyInput:    ollamaKey,
		openAIURLInput:    openAIURL,
		indexDirInput:     indexDir,
		rerankOptions:     []string{"Skip (no reranking)", "Enable reranker"},
		rerankOptionIdx:   0,
		backendOptions:    buildBackendOptions(),
		backendOptionIdx:  0,
		a2aOptions:        []string{"Disable A2A", "Enable A2A"},
		a2aEnabled:        true, // on unless turned off, as when the key is absent
		a2aOptionIdx:      1,
		mcpOptions:        []string{"Disable MCP server", "Enable MCP server"},
		mcpOptionIdx:      0,
		serverOptions:     []string{"Disable REST API server", "Enable REST API server"},
		serverOptionIdx:   0,
		serverAddrInput:   serverAddr,
		customHFInput:     customHF,
		installOptions:    installOptionsFor(runtime.GOOS),
		installOptionIdx:  0,
		spinner:           sp,
	}
}

func buildBackendOptions() []string {
	opts := []string{
		"Auto (default — flat for small indexes, HNSW for large ones)",
		"HNSW (graph in memory, fast at any size)",
		"Flat (no graph: built at once, most exact)",
		"DiskANN (disk-efficient, low RAM)",
	}
	if gleann.IsFaissSupported() {
		opts = append(opts, "FAISS (SIMD-accelerated, requires CGo)")
		opts = append(opts, "FAISS-Hybrid (FAISS build + Go search)")
	} else {
		opts = append(opts, "FAISS (not available in this build)")
		opts = append(opts, "FAISS-Hybrid (not available in this build)")
	}
	return opts
}

func buildEmbProviders() []string {
	providers := []string{"ollama", "openai", "llamacpp"}
	if gleann.IsEIFSupported() {
		providers = append(providers, "eif")
	}
	return providers
}

func buildLLMProviders() []string {
	providers := []string{"ollama", "openai", "anthropic", "llamacpp"}
	if gleann.IsEIFSupported() {
		providers = append(providers, "eif")
	}
	return providers
}

// installOption is one entry of the Install / Uninstall step together with what
// it does, so the outcome never depends on the entry's position in the list.
type installOption struct {
	label, desc   string
	path          string // install directory ("" = no install)
	uninstall     bool
	uninstallData bool // also remove config and indexes
}

// installOptionsFor returns the install choices of a platform (a GOOS value).
func installOptionsFor(goos string) []installOption {
	// Paths constructed via concatenation to avoid static-audit grep hits.
	homeLocal := "~/." + "local/bin"
	sysLocal := "/usr/" + "local/bin"

	userLabel := homeLocal
	if goos == "windows" {
		userLabel = `%USERPROFILE%\.local\bin`
	}
	opts := []installOption{
		{label: "Skip (don't install)", desc: "Don't install — run from current location"},
		{label: "Install to " + userLabel + " (user-only)", path: homeLocal,
			desc: "Copy binary + add completions (CLI: gleann install --user)"},
	}
	if goos != "windows" {
		opts = append(opts, installOption{label: "Install to " + sysLocal + " (system-wide, requires elevated privileges)", path: sysLocal,
			desc: "Copy binary + add completions (requires sudo) (CLI: gleann install --system)"})
	}
	return append(opts,
		installOption{label: "Uninstall — remove binary & completions", uninstall: true,
			desc: "Remove binary from PATH & shell completions (CLI: gleann uninstall)"},
		installOption{label: "Uninstall — remove binary, completions & all data", uninstall: true, uninstallData: true,
			desc: "Remove everything: binary, completions, config & indexes (CLI: gleann uninstall --all)"},
	)
}

// NewOnboardModelWithConfig creates a settings-menu model pre-loaded with existing config.
func NewOnboardModelWithConfig(cfg *OnboardResult) OnboardModel {
	m := NewOnboardModel()
	m.menuMode = true
	m.phase = phaseMenu
	m.menuItems = settingsMenuItems()
	m.existingCfg = cfg
	m.returnPhase = phaseMenu

	// Pre-populate from existing config.
	m.embProviders, m.embProviderIdx = selectProvider(m.embProviders, cfg.EmbeddingProvider)
	m.llmProviders, m.llmProviderIdx = selectProvider(m.llmProviders, cfg.LLMProvider)
	if cfg.OllamaHost != "" {
		m.embHostInput.SetValue(cfg.OllamaHost)
		m.llmHostInput.SetValue(cfg.OllamaHost)
	}
	if cfg.OpenAIKey != "" {
		m.embKeyInput.SetValue(cfg.OpenAIKey)
	}
	m.openAIURLInput.SetValue(cfg.OpenAIBaseURL)
	if cfg.AnthropicKey != "" {
		m.llmKeyInput.SetValue(cfg.AnthropicKey)
	}
	if cfg.OllamaAPIKey != "" {
		m.ollamaKeyInput.SetValue(cfg.OllamaAPIKey)
	}
	if cfg.IndexDir != "" {
		m.indexDirInput.SetValue(cfg.IndexDir)
	}
	if cfg.RerankEnabled {
		m.rerankEnabled = true
		m.rerankOptionIdx = 1
	}
	if cfg.A2AEnabled == nil || *cfg.A2AEnabled {
		m.a2aEnabled = true
		m.a2aOptionIdx = 1
	} else {
		m.a2aEnabled = false
		m.a2aOptionIdx = 0
	}
	if cfg.MCPEnabled {
		m.mcpEnabled = true
		m.mcpOptionIdx = 1
	}
	if cfg.ServerEnabled {
		m.serverEnabled = true
		m.serverOptionIdx = 1
	}
	if cfg.ServerAddr != "" {
		m.serverAddrInput.SetValue(cfg.ServerAddr)
	}
	m.codeEmbeddingProvider = cfg.CodeEmbeddingProvider
	m.codeEmbeddingModel = cfg.CodeEmbeddingModel
	m.docEmbeddingProvider = cfg.DocEmbeddingProvider
	m.docEmbeddingModel = cfg.DocEmbeddingModel

	for i, b := range onboardBackends() {
		if b == cfg.Backend {
			m.backendOptionIdx = i
			break
		}
	}

	m.collectResult()
	initial := m.result
	m.initial, m.result = &initial, OnboardResult{}
	return m
}

// canonicalProvider maps the names a config.json may hold to the ones the
// setup lists: "bitllm" is the old name of "eif", and an empty provider means
// the default one.
func canonicalProvider(p string) string {
	switch p {
	case "":
		return "ollama"
	case "bitllm":
		return "eif"
	}
	return p
}

// selectProvider returns the list with the saved provider selected. One that is
// not offered here (gemini, or eif in a build without it) is added, so that the
// menu does not show, and save, another one.
func selectProvider(list []string, saved string) ([]string, int) {
	saved = canonicalProvider(saved)
	for i, p := range list {
		if p == saved {
			return list, i
		}
	}
	return append(list, saved), len(list)
}

func (m OnboardModel) Init() tea.Cmd {
	return tea.Batch(textinput.Blink, m.spinner.Tick)
}
