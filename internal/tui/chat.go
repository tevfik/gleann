package tui

import (
	"context"
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tevfik/gleann/pkg/conversations"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/memory"
	"github.com/tevfik/gleann/pkg/roles"
)

// ── Messages ───────────────────────────────────────────────────

// chatMsg wraps messages displayed in the chat viewport.
type chatMsg struct {
	role    string // "user" | "assistant" | "system"
	content string
}

// answerMsg is sent when the LLM responds (non-streaming fallback).
type answerMsg struct {
	content string
	err     error
}

// streamStartMsg signals the start of streaming with the token channel.
type streamStartMsg struct {
	tokenChan <-chan string
	// notice is a non-fatal problem found while preparing the question (shown
	// as a system line); it travels in the message because the command runs off
	// the UI goroutine and must not touch the model.
	notice string
}

// streamTokenMsg is sent for each token during streaming.
type streamTokenMsg struct {
	token string
}

// streamDoneMsg is sent when streaming completes.
type streamDoneMsg struct{}

// streamErrorMsg is sent when streaming fails.
type streamErrorMsg struct {
	err error
}

// scriptDoneMsg carries the outcome of /script.
type scriptDoneMsg struct {
	result string
}

// ── ChatModel ──────────────────────────────────────────────────

// ChatModel is the Bubble Tea model for interactive chat.
type ChatModel struct {
	chat      *gleann.LeannChat
	indexName string
	modelName string

	messages        []chatMsg
	viewport        viewport.Model
	textarea        textarea.Model
	spinner         spinner.Model
	waiting         bool
	streamingAnswer *strings.Builder // accumulates streaming tokens (pointer to avoid copy panic)
	streamChan      <-chan string    // channel for streaming tokens
	err             error
	width           int
	height          int
	ready           bool
	quitting        bool

	// Settings panel.
	showSettings   bool
	settingsCursor settingsField
	temperature    float64
	repeatPenalty  float64
	maxTokens      int
	topK           int
	systemPrompt   string

	// LLM model selection in settings.
	llmModels   []string
	llmModelIdx int

	// Reranker settings.
	rerankEnabled  bool
	rerankModels   []string
	rerankModelIdx int

	// Role selector.
	roleNames []string // available role names (includes "(none)")
	roleIdx   int      // currently selected role index

	// Embedding info (read-only display).
	embeddingModel    string
	embeddingProvider string

	// cancelScript stops the running /script request; nil when there is none.
	cancelScript context.CancelFunc

	// Settings changed during a request: the engine gets them when it ends.
	settingsPending bool

	// settingsBase are the values when the panel was opened: only what differs
	// from them is written to config.json.
	settingsBase chatSettings
	// promptBeforeRole is the system prompt that role appliedRole replaced;
	// "(none)" brings it back.
	promptBeforeRole string
	appliedRole      int

	// Settings edit mode for system prompt.
	editingPrompt bool
	promptInput   textarea.Model

	// History browser.
	showHistory   bool
	historyItems  []conversations.Conversation
	historyCursor int
	historyAsk    bool // the y/N question before a conversation is deleted is open

	// Memory system.
	memoryMgr *memory.Manager
	// memNotice limits the memory-failure notice to state changes; shared by
	// value copies of the model.
	memNotice *memoryNoticeGate

	// transcript keeps the chat in the conversation store; shared by value
	// copies of the model.
	transcript *transcript

	// Mouse capture toggle (Ctrl+M).
	mouseEnabled bool

	// Pending images for multimodal — queued by /image, consumed on next send.
	pendingImages []string // base64-encoded

	// Context budget tracking.
	tokensSent     int // approximate tokens sent to LLM
	tokensReceived int // approximate tokens received from LLM
	contextLimit   int // model context window size (tokens, 0=unknown)

	// Attached files for session context.
	attachedFiles []string // paths of attached files/dirs

	// Multi-index: additional active indexes for concurrent search.
	activeIndexes []string // names of additional active indexes (besides primary)
}

// NewChatModel creates a new chat TUI model.
func NewChatModel(chat *gleann.LeannChat, indexName, modelName string) ChatModel {
	ta := textarea.New()
	ta.Placeholder = "Ask a question..."
	ta.Focus()
	ta.CharLimit = 4096
	ta.SetHeight(3)
	ta.SetWidth(80)
	ta.ShowLineNumbers = false
	taStyles := textarea.DefaultDarkStyles()
	taStyles.Focused.CursorLine = lipgloss.NewStyle()
	taStyles.Focused.Base = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorPrimary).
		Padding(0, 1)
	taStyles.Blurred.Base = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorMuted).
		Padding(0, 1)
	ta.SetStyles(taStyles)

	// Disable Enter in textarea — we handle it ourselves for send.
	ta.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter"),
		key.WithHelp("alt+enter", "newline"))

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = SpinnerStyle

	// Prompt editor for settings.
	pi := textarea.New()
	pi.Placeholder = "System prompt..."
	pi.CharLimit = 2048
	pi.SetHeight(5)
	pi.SetWidth(60)
	pi.ShowLineNumbers = false
	piStyles := textarea.DefaultDarkStyles()
	piStyles.Focused.CursorLine = lipgloss.NewStyle()
	piStyles.Focused.Base = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorAccent).
		Padding(0, 1)
	pi.SetStyles(piStyles)

	cfg := chat.Config()

	// Build LLM model list from the current model name.
	llmModels := []string{modelName}

	// Load saved settings.
	savedCfg := LoadSavedConfig()

	// Fetch dynamic models based on provider (skip if testing).
	var allModels []ModelInfo
	var err error
	if os.Getenv("GLEANN_TEST_MODE") == "true" {
		err = fmt.Errorf("skipping model fetch in test mode")
	} else if savedCfg != nil && savedCfg.LLMProvider != "" {
		c := *savedCfg
		c.OllamaHost = gleann.ResolveOllamaHost("", savedCfg.OllamaHost)
		allModels, err = listModels(&c, savedCfg.LLMProvider, false, "")
	} else {
		// Fallback to local ollama default.
		allModels, err = fetchModels("ollama", gleann.ResolveOllamaHost("", ""), "")
	}

	if err == nil {
		filteredLLMs := filterLLMModels(allModels)
		for _, m := range filteredLLMs {
			// Add if not already the current model
			if m.Name != modelName {
				llmModels = append(llmModels, m.Name)
			}
		}
	} else {
		// Fallback to minimal defaults if unreachable
		for _, common := range []string{"nemotron-3-nano:4b", "phi-4:14b", "qwen2.5:32b"} {
			if common != modelName {
				llmModels = append(llmModels, common)
			}
		}
	}
	rerankEnabled := false
	embModel := ""
	embProvider := ""

	// Start with defaults from the chat config provided by caller.
	temperature := cfg.Temperature
	repeatPenalty := cfg.RepeatPenalty
	if repeatPenalty <= 0 {
		repeatPenalty = 1.1
	}
	maxTokens := cfg.MaxTokens
	topK := 10
	systemPrompt := cfg.SystemPrompt

	if savedCfg != nil {
		rerankEnabled = savedCfg.RerankEnabled
		embModel = savedCfg.EmbeddingModel
		embProvider = savedCfg.EmbeddingProvider
		// Restore persisted chat settings (override defaults only if set).
		if savedCfg.SystemPrompt != "" {
			systemPrompt = savedCfg.SystemPrompt
		}
		if savedCfg.Temperature != nil {
			temperature = *savedCfg.Temperature
		}
		if savedCfg.RepeatPenalty > 0 && (cfg.RepeatPenalty <= 0 || cfg.RepeatPenalty == 1.1) {
			repeatPenalty = savedCfg.RepeatPenalty
		}
		if savedCfg.MaxTokens > 0 {
			maxTokens = savedCfg.MaxTokens
		}
		if savedCfg.TopK > 0 {
			topK = savedCfg.TopK
		}
	}

	// Apply loaded settings to the chat engine immediately.
	chat.SetTemperature(temperature)
	chat.SetRepeatPenalty(repeatPenalty)
	chat.SetMaxTokens(maxTokens)
	chat.SetSystemPrompt(systemPrompt)

	// Initialize memory manager (skip if testing).
	var memMgr *memory.Manager
	if os.Getenv("GLEANN_TEST_MODE") != "true" {
		if mgr, err := memory.DefaultManager(); err == nil {
			memMgr = mgr
		}
	}

	// Fetch available reranker models using the embedding provider from `savedCfg`.
	rerankModels, rerankModelIdx := fetchRerankModelList(savedCfg)

	// Build role list from built-in registry + config roles.
	roleNames := []string{"(none)"}
	reg := roles.DefaultRegistry()
	roleNames = append(roleNames, reg.List()...)
	if savedCfg != nil && savedCfg.Roles != nil {
		for name := range savedCfg.Roles {
			// Avoid duplicates.
			found := false
			for _, existing := range roleNames {
				if existing == name {
					found = true
					break
				}
			}
			if !found {
				roleNames = append(roleNames, name)
			}
		}
	}

	var initialMessages []chatMsg
	for _, m := range chat.History() {
		initialMessages = append(initialMessages, chatMsg{role: m.Role, content: m.Content})
	}
	initialMessages = append(initialMessages, chatMsg{
		role:    "system",
		content: fmt.Sprintf("Connected to index %q — model: %s", indexName, modelName),
	})

	m := ChatModel{
		chat:              chat,
		indexName:         indexName,
		modelName:         modelName,
		streamingAnswer:   &strings.Builder{},
		textarea:          ta,
		spinner:           sp,
		messages:          initialMessages,
		temperature:       temperature,
		repeatPenalty:     repeatPenalty,
		maxTokens:         maxTokens,
		topK:              topK,
		systemPrompt:      systemPrompt,
		llmModels:         llmModels,
		llmModelIdx:       0,
		rerankEnabled:     rerankEnabled,
		rerankModels:      rerankModels,
		rerankModelIdx:    rerankModelIdx,
		roleNames:         roleNames,
		roleIdx:           0, // "(none)" by default
		embeddingModel:    embModel,
		embeddingProvider: embProvider,
		promptInput:       pi,
		width:             80,
		height:            24,
		memoryMgr:         memMgr,
		memNotice:         &memoryNoticeGate{},
		transcript:        &transcript{},
		mouseEnabled:      true,
		contextLimit:      lookupContextLimit(chat.Config()),
	}
	// Initialize layout with defaults so View renders immediately.
	if m.rerankEnabled {
		m.applyReranker()
	}
	m = m.relayout()
	return m
}

func (m ChatModel) Init() tea.Cmd {
	return tea.Batch(m.textarea.Focus(), m.spinner.Tick)
}

// lookupContextLimit asks the provider for the model's context window (0 = unknown).
func lookupContextLimit(cfg gleann.ChatConfig) int {
	return lookupContextLimitCtx(context.Background(), cfg)
}

// lookupContextLimitCtx is lookupContextLimit that gives up when ctx is cancelled.
func lookupContextLimitCtx(ctx context.Context, cfg gleann.ChatConfig) int {
	n, _ := gleann.ChatContextWindow(ctx, cfg)
	return n
}
