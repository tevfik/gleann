package tui

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/glamour"

	"github.com/tevfik/gleann/internal/multimodal"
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

// ── Settings constants ─────────────────────────────────────────

type settingsField int

const (
	fieldTemperature settingsField = iota
	fieldRepeatPenalty
	fieldMaxTokens
	fieldTopK
	fieldLLMModel
	fieldRerankToggle
	fieldRerankModel
	fieldRole
	fieldSystemPrompt
	fieldCount // sentinel
)

var temperaturePresets = []float64{
	0.0, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 1.0,
	1.1, 1.2, 1.3, 1.4, 1.5, 1.6, 1.7, 1.8, 1.9, 2.0,
}

var repeatPenaltyPresets = []float64{
	1.0, 1.05, 1.1, 1.15, 1.2, 1.25, 1.3, 1.35, 1.4, 1.5, 1.6, 1.8, 2.0,
}

var maxTokensPresets = []int{
	256, 512, 1024, 2048, 4096, 8192,
}

var topKPresets = []int{3, 5, 10, 15, 20, 30}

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

	// Settings edit mode for system prompt.
	editingPrompt bool
	promptInput   textarea.Model

	// History browser.
	showHistory   bool
	historyItems  []conversations.Conversation
	historyCursor int

	// Memory system.
	memoryMgr *memory.Manager
	// memNotice limits the memory-failure notice to state changes; shared by
	// value copies of the model.
	memNotice *memoryNoticeGate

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
		host := savedCfg.OllamaHost
		key := savedCfg.OpenAIKey
		if savedCfg.LLMProvider == "openai" {
			host = savedCfg.OpenAIBaseURL
		} else if savedCfg.LLMProvider == "anthropic" {
			key = savedCfg.AnthropicKey
		} else if savedCfg.LLMProvider == "ollama" {
			key = savedCfg.OllamaAPIKey
			host = gleann.ResolveOllamaHost("", savedCfg.OllamaHost)
		}
		allModels, err = fetchModels(savedCfg.LLMProvider, host, key)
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
		if savedCfg.Temperature > 0 {
			temperature = savedCfg.Temperature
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

// ── Update ─────────────────────────────────────────────────────

func (m ChatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// ── Settings overlay routes ──
	if m.showSettings {
		return m.updateSettings(msg)
	}

	// ── History overlay routes ──
	if m.showHistory {
		return m.updateHistory(msg)
	}

	var (
		vpCmd tea.Cmd
		taCmd tea.Cmd
		spCmd tea.Cmd
	)

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m = m.relayout()
		return m, nil

	case tea.MouseWheelMsg:
		if !m.mouseEnabled {
			return m, nil
		}
		mouse := msg.Mouse()
		if mouse.Button == tea.MouseWheelUp {
			m.viewport.ScrollUp(3)
		} else if mouse.Button == tea.MouseWheelDown {
			m.viewport.ScrollDown(3)
		}
		return m, nil

	case tea.MouseClickMsg, tea.MouseReleaseMsg, tea.MouseMotionMsg:
		if !m.mouseEnabled {
			return m, nil
		}
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit

		case "esc":
			// If textarea has content, clear it first.
			// Only quit on ESC when input is already empty.
			if m.textarea.Value() != "" {
				m.textarea.Reset()
				return m, nil
			}
			m.quitting = true
			return m, tea.Quit

		case "ctrl+u":
			// Clear current line (standard terminal shortcut).
			m.textarea.Reset()
			return m, nil

		// ── Viewport scroll — intercepted before textarea eats them ──
		case "pgup", "ctrl+b":
			m.viewport.HalfPageUp()
			return m, nil

		case "pgdown", "ctrl+d":
			m.viewport.HalfPageDown()
			return m, nil

		case "ctrl+m":
			// Toggle mouse capture: ON = viewport scroll with wheel, OFF = native text selection.
			m.mouseEnabled = !m.mouseEnabled
			status := "Mouse OFF — select text with mouse, scroll with PgUp/PgDn"
			if m.mouseEnabled {
				status = "Mouse ON — scroll with mouse wheel, Shift+drag to select text"
			}
			m.messages = append(m.messages, chatMsg{role: "system", content: status})
			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()
			return m, nil

		case "ctrl+s":
			// Toggle settings panel.
			m.showSettings = true
			m.textarea.Blur()
			return m, nil

		case "enter":
			if m.waiting {
				return m, nil
			}
			input := strings.TrimSpace(m.textarea.Value())
			if input == "" {
				return m, nil
			}

			// Slash commands.
			m2, cmd2, handled := m.handleSlashCommand(input)
			if handled {
				return m2, cmd2
			}

			// Send message to LLM with streaming.
			// If we have pending images, use multimodal streaming.
			m.messages = append(m.messages, chatMsg{role: "user", content: input})
			m.textarea.Reset()
			m.textarea.Blur()
			m.waiting = true
			m.streamingAnswer.Reset()

			// Add placeholder assistant message for streaming tokens.
			m.messages = append(m.messages, chatMsg{role: "assistant", content: ""})

			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()

			// Track approximate token budget.
			m.tokensSent += len(input) / 4 // rough char-to-token ratio

			// Consume pending images if any.
			images := m.pendingImages
			m.pendingImages = nil

			return m, tea.Batch(m.spinner.Tick, m.askLLMStreamWithMedia(input, images))
		}

	case streamStartMsg:
		// Initialize streaming: store channel and wait for first token.
		m.streamChan = msg.tokenChan
		if msg.notice != "" {
			// Keep the streaming placeholder last: tokens fill the last assistant message.
			note := chatMsg{role: "system", content: msg.notice}
			if n := len(m.messages); n > 0 && m.messages[n-1].role == "assistant" {
				m.messages = append(m.messages[:n-1], note, m.messages[n-1])
			} else {
				m.messages = append(m.messages, note)
			}
			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()
		}
		return m, waitForToken(m.streamChan)

	case streamTokenMsg:
		if m.waiting {
			// Accumulate token and update last message (assistant).
			m.streamingAnswer.WriteString(msg.token)
			// A system line may land after the placeholder: fill the last assistant message.
			for i := len(m.messages) - 1; i >= 0; i-- {
				if m.messages[i].role == "assistant" {
					m.messages[i].content = m.streamingAnswer.String()
					break
				}
			}
			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()

			// Wait for next token from the same channel.
			return m, waitForToken(m.streamChan)
		}
		return m, nil

	case streamDoneMsg:
		m.waiting = false
		m.streamChan = nil
		// Track approximate received tokens.
		m.tokensReceived += m.streamingAnswer.Len() / 4
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		// Reset textarea to clear any ANSI escape codes that may have leaked.
		m.textarea.Reset()
		focusCmd := m.textarea.Focus()
		return m, focusCmd

	case streamErrorMsg:
		m.waiting = false
		m.streamChan = nil
		// Remove incomplete assistant message.
		if len(m.messages) > 0 && m.messages[len(m.messages)-1].role == "assistant" {
			m.messages = m.messages[:len(m.messages)-1]
		}
		m.messages = append(m.messages, chatMsg{
			role:    "system",
			content: "⚠ Error: " + msg.err.Error(),
		})
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		focusCmd := m.textarea.Focus()
		return m, focusCmd

	case answerMsg:
		// Fallback for non-streaming mode (shouldn't happen anymore).
		m.waiting = false
		if msg.err != nil {
			m.err = msg.err
			m.messages = append(m.messages, chatMsg{
				role:    "system",
				content: "⚠ Error: " + msg.err.Error(),
			})
		} else {
			m.messages = append(m.messages, chatMsg{
				role:    "assistant",
				content: msg.content,
			})
		}
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		focusCmd := m.textarea.Focus()
		return m, focusCmd

	case spinner.TickMsg:
		if m.waiting {
			m.spinner, spCmd = m.spinner.Update(msg)
			return m, spCmd
		}
		return m, nil
	}

	// Forward to sub-components.
	if !m.waiting {
		m.textarea, taCmd = m.textarea.Update(msg)
	}
	m.viewport, vpCmd = m.viewport.Update(msg)

	return m, tea.Batch(vpCmd, taCmd, spCmd)
}

// ── Settings Update ────────────────────────────────────────────

func (m ChatModel) updateSettings(msg tea.Msg) (tea.Model, tea.Cmd) {
	// If editing the system prompt, route to prompt textarea.
	if m.editingPrompt {
		return m.updatePromptEdit(msg)
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit

		case "esc", "ctrl+s":
			// Close settings, apply changes.
			m.applySettings()
			m.showSettings = false
			focusCmd := m.textarea.Focus()
			return m, focusCmd

		case "up", "k":
			if m.settingsCursor > 0 {
				m.settingsCursor--
			}

		case "down", "j":
			if m.settingsCursor < fieldCount-1 {
				m.settingsCursor++
			}

		case "left", "h":
			m.adjustSetting(-1)

		case "right", "l":
			m.adjustSetting(1)

		case "enter":
			if m.settingsCursor == fieldSystemPrompt {
				m.editingPrompt = true
				m.promptInput.SetValue(m.systemPrompt)
				m.promptInput.Focus()
				return m, textarea.Blink
			}
		}
	}
	return m, nil
}

func (m ChatModel) updatePromptEdit(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit

		case "ctrl+s":
			// Save prompt and go back to settings.
			m.systemPrompt = m.promptInput.Value()
			m.editingPrompt = false
			m.promptInput.Blur()
			return m, nil
		}
	}

	var cmd tea.Cmd
	m.promptInput, cmd = m.promptInput.Update(msg)
	return m, cmd
}

// ── History Browser ────────────────────────────────────────────

func (m ChatModel) updateHistory(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit

		case "esc", "q":
			m.showHistory = false
			focusCmd := m.textarea.Focus()
			return m, focusCmd

		case "up", "k":
			if m.historyCursor > 0 {
				m.historyCursor--
			}

		case "down", "j":
			if m.historyCursor < len(m.historyItems)-1 {
				m.historyCursor++
			}

		case "enter":
			// Load selected conversation into chat.
			if m.historyCursor < len(m.historyItems) {
				conv := m.historyItems[m.historyCursor]
				store := conversations.DefaultStore()
				full, err := store.Load(conv.ID)
				if err != nil {
					m.messages = append(m.messages, chatMsg{
						role:    "system",
						content: "⚠ Error loading conversation: " + err.Error(),
					})
				} else {
					m.memNotice.reset()
					m.messages = m.messages[:0]
					// Restore messages from conversation.
					for _, msg := range full.Messages {
						if msg.Role == "system" && msg.Content != "" {
							m.systemPrompt = msg.Content
							continue
						}
						m.messages = append(m.messages, chatMsg{
							role:    msg.Role,
							content: msg.Content,
						})
					}
					m.chat.ClearHistory()
					// Replay into LLM history.
					for _, msg := range full.Messages {
						m.chat.AppendHistory(gleann.ChatMessage{
							Role:    msg.Role,
							Content: msg.Content,
						})
					}
					m.messages = append(m.messages, chatMsg{
						role:    "system",
						content: fmt.Sprintf("Loaded conversation: %s (%d messages)", full.Title, len(full.Messages)),
					})
				}
				m.showHistory = false
				m.viewport.SetContent(m.renderMessages())
				m.viewport.GotoBottom()
				focusCmd := m.textarea.Focus()
				return m, focusCmd
			}

		case "d", "delete":
			// Delete selected conversation.
			if m.historyCursor < len(m.historyItems) {
				conv := m.historyItems[m.historyCursor]
				store := conversations.DefaultStore()
				_ = store.Delete(conv.ID)
				// Refresh list.
				items, _ := store.List()
				m.historyItems = items
				if m.historyCursor >= len(m.historyItems) && m.historyCursor > 0 {
					m.historyCursor--
				}
				if len(m.historyItems) == 0 {
					m.showHistory = false
					m.messages = append(m.messages, chatMsg{
						role:    "system",
						content: "All conversations deleted.",
					})
					m.viewport.SetContent(m.renderMessages())
					m.viewport.GotoBottom()
					focusCmd := m.textarea.Focus()
					return m, focusCmd
				}
			}
		}
	}
	return m, nil
}

func (m ChatModel) viewHistory() string {
	var b strings.Builder

	b.WriteString("\n")
	b.WriteString(TitleStyle.Render(" 📂 Conversation History "))
	b.WriteString("\n\n")

	if len(m.historyItems) == 0 {
		b.WriteString("  No saved conversations.\n")
	} else {
		for i, conv := range m.historyItems {
			active := i == m.historyCursor
			shortID := conv.ID
			if len(shortID) > 8 {
				shortID = shortID[:8]
			}
			title := conv.Title
			if len(title) > 40 {
				title = title[:37] + "..."
			}

			idStyle := lipgloss.NewStyle().Foreground(ColorMuted)
			titleStyle := lipgloss.NewStyle().Foreground(ColorPrimary)
			metaStyle := lipgloss.NewStyle().Foreground(ColorDimFg)
			if active {
				titleStyle = titleStyle.Bold(true).Foreground(ColorAccent)
			}

			prefix := "  "
			if active {
				prefix = "▸ "
			}

			msgCount := len(conv.Messages)
			age := conv.UpdatedAt.Format("Jan 02 15:04")
			indexLabel := conv.IndexLabel()
			if indexLabel == "" {
				indexLabel = "—"
			}

			line := fmt.Sprintf("%s%s %s  %s  %s  %d msgs",
				prefix,
				idStyle.Render(shortID),
				titleStyle.Render(title),
				metaStyle.Render(indexLabel),
				metaStyle.Render(age),
				msgCount,
			)
			b.WriteString(line + "\n")
		}
	}

	b.WriteString("\n")
	hintStyle := lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(2)
	b.WriteString(hintStyle.Render("↑↓ navigate • enter load • d delete • esc back") + "\n")
	return b.String()
}

func (m *ChatModel) adjustSetting(dir int) {
	switch m.settingsCursor {
	case fieldTemperature:
		idx := findClosestFloat(temperaturePresets, m.temperature)
		idx += dir
		if idx < 0 {
			idx = 0
		}
		if idx >= len(temperaturePresets) {
			idx = len(temperaturePresets) - 1
		}
		m.temperature = temperaturePresets[idx]

	case fieldMaxTokens:
		idx := findClosestInt(maxTokensPresets, m.maxTokens)
		idx += dir
		if idx < 0 {
			idx = 0
		}
		if idx >= len(maxTokensPresets) {
			idx = len(maxTokensPresets) - 1
		}
		m.maxTokens = maxTokensPresets[idx]

	case fieldTopK:
		idx := findClosestInt(topKPresets, m.topK)
		idx += dir
		if idx < 0 {
			idx = 0
		}
		if idx >= len(topKPresets) {
			idx = len(topKPresets) - 1
		}
		m.topK = topKPresets[idx]

	case fieldLLMModel:
		m.llmModelIdx += dir
		if m.llmModelIdx < 0 {
			m.llmModelIdx = 0
		}
		if m.llmModelIdx >= len(m.llmModels) {
			m.llmModelIdx = len(m.llmModels) - 1
		}

	case fieldRerankToggle:
		// Toggle on/off.
		m.rerankEnabled = !m.rerankEnabled

	case fieldRerankModel:
		if len(m.rerankModels) > 0 {
			m.rerankModelIdx += dir
			if m.rerankModelIdx < 0 {
				m.rerankModelIdx = 0
			}
			if m.rerankModelIdx >= len(m.rerankModels) {
				m.rerankModelIdx = len(m.rerankModels) - 1
			}
		}

	case fieldRole:
		if len(m.roleNames) > 0 {
			m.roleIdx += dir
			if m.roleIdx < 0 {
				m.roleIdx = 0
			}
			if m.roleIdx >= len(m.roleNames) {
				m.roleIdx = len(m.roleNames) - 1
			}
		}

	case fieldRepeatPenalty:
		idx := findClosestFloat(repeatPenaltyPresets, m.repeatPenalty)
		idx += dir
		if idx < 0 {
			idx = 0
		}
		if idx >= len(repeatPenaltyPresets) {
			idx = len(repeatPenaltyPresets) - 1
		}
		m.repeatPenalty = repeatPenaltyPresets[idx]
	}
}

func (m *ChatModel) applySettings() {
	m.chat.SetTemperature(m.temperature)
	m.chat.SetRepeatPenalty(m.repeatPenalty)
	m.chat.SetMaxTokens(m.maxTokens)
	m.chat.SetSystemPrompt(m.systemPrompt)

	// Apply LLM model change.
	if m.llmModelIdx >= 0 && m.llmModelIdx < len(m.llmModels) {
		m.chat.SetModel(m.llmModels[m.llmModelIdx])
		m.modelName = m.llmModels[m.llmModelIdx]
	}

	m.applyReranker()

	selectedRerankModel := ""
	if len(m.rerankModels) > 0 && m.rerankModelIdx < len(m.rerankModels) {
		selectedRerankModel = m.rerankModels[m.rerankModelIdx]
	}
	// Apply role.
	selectedRole := "(none)"
	if len(m.roleNames) > 0 && m.roleIdx > 0 && m.roleIdx < len(m.roleNames) {
		selectedRole = m.roleNames[m.roleIdx]
		// Resolve role to system prompt via registry.
		reg := roles.DefaultRegistry()
		if prompts, err := reg.Get(selectedRole); err == nil && len(prompts) > 0 {
			m.systemPrompt = prompts[0]
			m.chat.SetSystemPrompt(m.systemPrompt)
		}
	}

	// Build notification.
	rerankStatus := "off"
	if m.rerankEnabled && selectedRerankModel != "" {
		rerankStatus = selectedRerankModel
	}
	roleInfo := ""
	if selectedRole != "(none)" {
		roleInfo = fmt.Sprintf(" • role: %s", selectedRole)
	}
	m.messages = append(m.messages, chatMsg{
		role: "system",
		content: fmt.Sprintf("Settings updated — model: %s • temp: %.1f • repeat penalty: %.2f • max tokens: %d • top-k: %d • reranker: %s%s",
			m.modelName, m.temperature, m.repeatPenalty, m.maxTokens, m.topK, rerankStatus, roleInfo),
	})
	if m.ready {
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
	}

	// Persist settings to ~/.gleann/config.json.
	_ = UpdateConfig(func(cfg *OnboardResult) {
		cfg.LLMModel = m.modelName
		cfg.SystemPrompt = m.systemPrompt
		cfg.Temperature = m.temperature
		cfg.RepeatPenalty = m.repeatPenalty
		cfg.MaxTokens = m.maxTokens
		cfg.TopK = m.topK
		cfg.RerankEnabled = m.rerankEnabled
		if selectedRerankModel != "" {
			cfg.RerankModel = selectedRerankModel
		}
	})
}

// ── Commands ───────────────────────────────────────────────────

// waitForToken waits for the next token from the channel.
func waitForToken(ch <-chan string) tea.Cmd {
	return func() tea.Msg {
		token, ok := <-ch
		if !ok {
			// Channel closed, streaming done.
			return streamDoneMsg{}
		}
		if strings.HasPrefix(token, "\x00ERROR:") {
			return streamErrorMsg{err: fmt.Errorf("%s", token[7:])}
		}
		return streamTokenMsg{token: token}
	}
}

// ── Layout ─────────────────────────────────────────────────────

func (m ChatModel) relayout() ChatModel {
	headerH := 3
	inputH := 6
	helpH := 2
	vpHeight := m.height - headerH - inputH - helpH
	if vpHeight < 4 {
		vpHeight = 4
	}
	vpWidth := m.width - 4
	if vpWidth < 20 {
		vpWidth = 20
	}

	if !m.ready {
		m.viewport = viewport.New(viewport.WithWidth(vpWidth), viewport.WithHeight(vpHeight))
		// Restore viewport scroll keybindings so ↑/↓/PgUp/PgDn scroll chat history.
		// We use separate keys here to avoid stealing ↑/↓ from textarea.
		m.viewport.KeyMap = viewport.KeyMap{
			PageDown:     key.NewBinding(key.WithKeys("pgdown"), key.WithHelp("pgdown", "scroll down")),
			PageUp:       key.NewBinding(key.WithKeys("pgup"), key.WithHelp("pgup", "scroll up")),
			HalfPageUp:   key.NewBinding(key.WithKeys("ctrl+u"), key.WithHelp("ctrl+u", "½ page up")),
			HalfPageDown: key.NewBinding(key.WithKeys("ctrl+d"), key.WithHelp("ctrl+d", "½ page down")),
		}
		m.viewport.SetContent(m.renderMessages())
		m.ready = true
	} else {
		m.viewport.SetWidth(vpWidth)
		m.viewport.SetHeight(vpHeight)
	}
	m.textarea.SetWidth(vpWidth)
	return m
}

// ── Render ─────────────────────────────────────────────────────

func (m ChatModel) renderMessages() string {
	var b strings.Builder
	maxW := m.width - 12
	if maxW < 30 {
		maxW = 60
	}

	for i, msg := range m.messages {
		switch msg.role {
		case "system":
			sys := lipgloss.NewStyle().
				Foreground(ColorMuted).
				Italic(true).
				Width(maxW).
				Render("  ℹ  " + msg.content)
			b.WriteString(sys + "\n\n")

		case "user":
			label := lipgloss.NewStyle().
				Foreground(ColorPrimary).
				Bold(true).
				Render("  You")
			bubble := UserBubbleStyle.Width(maxW).Render(msg.content)
			b.WriteString(label + "\n" + bubble + "\n\n")

		case "assistant":
			label := lipgloss.NewStyle().
				Foreground(ColorSecondary).
				Bold(true).
				Render("  ⚡ gleann")
			// During streaming, skip expensive glamour rendering for the active message.
			isStreamingMsg := m.waiting && i == len(m.messages)-1
			var rendered string
			if isStreamingMsg {
				rendered = msg.content // plain text while streaming
			} else {
				rendered = renderMarkdownContent(msg.content, maxW)
			}
			bubble := AssistantBubbleStyle.Width(maxW).Render(rendered)
			b.WriteString(label + "\n" + bubble + "\n\n")
		}
	}

	if m.waiting {
		b.WriteString("  " + m.spinner.View() + " Thinking...\n")
	}

	return b.String()
}

func (m ChatModel) View() tea.View {
	if m.quitting {
		return tea.NewView("")
	}
	if !m.ready {
		return tea.NewView("\n  Initializing...\n")
	}

	// Settings overlay.
	if m.showSettings {
		return tea.NewView(m.viewSettings())
	}

	// History overlay.
	if m.showHistory {
		return tea.NewView(m.viewHistory())
	}

	var b strings.Builder

	// Header.
	header := lipgloss.NewStyle().
		Foreground(ColorPrimary).
		Bold(true).
		Render("⚡ gleann chat")
	indexBadge := lipgloss.NewStyle().
		Foreground(ColorSecondary).
		Render(fmt.Sprintf(" [%s]", m.indexName))
	modelBadge := lipgloss.NewStyle().
		Foreground(ColorMuted).
		Render(fmt.Sprintf(" • %s", m.modelName))
	tempBadge := lipgloss.NewStyle().
		Foreground(ColorAccent).
		Render(fmt.Sprintf(" • t=%.1f", m.temperature))
	repBadge := ""
	if m.repeatPenalty > 0 {
		repBadge = lipgloss.NewStyle().
			Foreground(ColorAccent).
			Render(fmt.Sprintf(" • rep=%.2f", m.repeatPenalty))
	}
	// Token budget badge.
	budgetBadge := ""
	if m.tokensSent > 0 || m.tokensReceived > 0 {
		total := m.tokensSent + m.tokensReceived
		if m.contextLimit > 0 {
			pct := total * 100 / m.contextLimit
			color := ColorMuted
			if pct >= 80 {
				color = ColorAccent // warn color
			}
			budgetBadge = lipgloss.NewStyle().
				Foreground(color).
				Render(fmt.Sprintf(" • ~%dk/%dk tok (%d%%)", total/1000, m.contextLimit/1000, pct))
		} else {
			budgetBadge = lipgloss.NewStyle().
				Foreground(ColorMuted).
				Render(fmt.Sprintf(" • ~%dk tok", total/1000))
		}
	}
	// Pending images indicator.
	imageBadge := ""
	if len(m.pendingImages) > 0 {
		imageBadge = lipgloss.NewStyle().
			Foreground(ColorAccent).
			Render(fmt.Sprintf(" • 📷×%d", len(m.pendingImages)))
	}
	// Attached files indicator.
	attachBadge := ""
	if len(m.attachedFiles) > 0 {
		attachBadge = lipgloss.NewStyle().
			Foreground(ColorSecondary).
			Render(fmt.Sprintf(" • 📎×%d", len(m.attachedFiles)))
	}

	b.WriteString(header + indexBadge + modelBadge + tempBadge + repBadge + budgetBadge + imageBadge + attachBadge + "\n")
	sep := lipgloss.NewStyle().Foreground(ColorMuted).Render(strings.Repeat("─", max(0, m.width-2)))
	b.WriteString(sep + "\n")

	// Viewport with scrollbar.
	vpContent := m.viewport.View()
	scrollbar := m.renderScrollbar()
	// Join viewport lines with scrollbar column.
	vpLines := strings.Split(vpContent, "\n")
	sbLines := strings.Split(scrollbar, "\n")
	// Ensure equal line count.
	for len(sbLines) < len(vpLines) {
		sbLines = append(sbLines, "│")
	}
	for i, line := range vpLines {
		sb := ""
		if i < len(sbLines) {
			sb = sbLines[i]
		}
		b.WriteString(line + " " + sb + "\n")
	}

	// Input area.
	b.WriteString(m.textarea.View())
	b.WriteString("\n")

	// Help.
	mouseLabel := "mouse:off"
	if m.mouseEnabled {
		mouseLabel = "mouse:on"
	}
	help := HelpStyle.Render(fmt.Sprintf("  enter send • pgup/pgdn scroll • ctrl+s settings • ctrl+m %s • esc clear/back", mouseLabel))
	b.WriteString(help)

	v := tea.NewView(b.String())
	// Always use alt-screen. Mouse capture toggled by Ctrl+M.
	v.AltScreen = true
	if m.mouseEnabled {
		v.MouseMode = tea.MouseModeCellMotion
	}
	return v
}

// renderScrollbar draws a minimal vertical scrollbar for the viewport.
func (m ChatModel) renderScrollbar() string {
	h := m.viewport.Height()
	if h <= 0 {
		return ""
	}

	totalLines := m.viewport.TotalLineCount()
	visibleLines := h

	thumbStyle := lipgloss.NewStyle().Foreground(ColorPrimary)
	trackStyle := lipgloss.NewStyle().Foreground(ColorMuted)

	// If all content fits, show a full-height thumb.
	if totalLines <= visibleLines {
		lines := make([]string, h)
		for i := range lines {
			lines[i] = trackStyle.Render("│")
		}
		return strings.Join(lines, "\n")
	}

	// Calculate thumb size and position.
	thumbSize := max(1, visibleLines*visibleLines/totalLines)
	scrollOffset := m.viewport.ScrollPercent()
	maxOffset := float64(totalLines - visibleLines)
	thumbTop := 0
	if maxOffset > 0 {
		thumbTop = int(scrollOffset * float64(h-thumbSize))
	}
	thumbBottom := thumbTop + thumbSize

	lines := make([]string, h)
	for i := range lines {
		if i >= thumbTop && i < thumbBottom {
			lines[i] = thumbStyle.Render("▓")
		} else {
			lines[i] = trackStyle.Render("│")
		}
	}
	return strings.Join(lines, "\n")
}

// ── Settings View ──────────────────────────────────────────────

func (m ChatModel) viewSettings() string {
	var b strings.Builder

	// Title.
	b.WriteString("\n")
	b.WriteString(TitleStyle.Render(" ⚙  LLM Settings "))
	b.WriteString("\n\n")

	panelW := 60
	if m.width > 10 && m.width-10 < panelW {
		panelW = m.width - 10
	}

	// Temperature.
	b.WriteString(m.renderSlider(fieldTemperature, "Temperature",
		fmt.Sprintf("%.1f", m.temperature),
		m.temperature/2.0, panelW))
	b.WriteString("\n")

	// Repeat Penalty.
	b.WriteString(m.renderSlider(fieldRepeatPenalty, "Repeat Penalty",
		fmt.Sprintf("%.2f", m.repeatPenalty),
		(m.repeatPenalty-1.0)/1.0, panelW))
	b.WriteString("\n")

	// Max Tokens.
	b.WriteString(m.renderSlider(fieldMaxTokens, "Max Tokens",
		fmt.Sprintf("%d", m.maxTokens),
		float64(findClosestInt(maxTokensPresets, m.maxTokens))/float64(len(maxTokensPresets)-1), panelW))
	b.WriteString("\n")

	// Top-K.
	b.WriteString(m.renderSlider(fieldTopK, "Search Top-K",
		fmt.Sprintf("%d", m.topK),
		float64(findClosestInt(topKPresets, m.topK))/float64(len(topKPresets)-1), panelW))
	b.WriteString("\n")

	// LLM Model selector.
	{
		active := m.settingsCursor == fieldLLMModel
		var labelStr string
		if active {
			labelStr = ActiveItemStyle.Render("▸ LLM Model")
		} else {
			labelStr = NormalItemStyle.Render("  LLM Model")
		}
		currentModel := m.modelName
		if m.llmModelIdx >= 0 && m.llmModelIdx < len(m.llmModels) {
			currentModel = m.llmModels[m.llmModelIdx]
		}
		valStyle := lipgloss.NewStyle().Foreground(ColorAccent).Bold(true)
		labelStr += "  " + valStyle.Render(currentModel)
		b.WriteString(labelStr + "\n")
		if active {
			hint := lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(6).
				Render(fmt.Sprintf("← → to switch (%d/%d)", m.llmModelIdx+1, len(m.llmModels)))
			b.WriteString(hint + "\n")
		}
		b.WriteString("\n")
	}

	// Reranker toggle.
	{
		active := m.settingsCursor == fieldRerankToggle
		var labelStr string
		if active {
			labelStr = ActiveItemStyle.Render("▸ Reranker")
		} else {
			labelStr = NormalItemStyle.Render("  Reranker")
		}
		toggle := "OFF"
		toggleColor := ColorMuted
		if m.rerankEnabled {
			toggle = "ON"
			toggleColor = ColorAccent
		}
		valStyle := lipgloss.NewStyle().Foreground(toggleColor).Bold(true)
		labelStr += "  " + valStyle.Render(toggle)
		b.WriteString(labelStr + "\n")
		if active {
			hint := lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(6).
				Render("← → to toggle on/off")
			b.WriteString(hint + "\n")
		}
		b.WriteString("\n")
	}

	// Reranker model selector.
	{
		active := m.settingsCursor == fieldRerankModel
		var labelStr string
		if active {
			labelStr = ActiveItemStyle.Render("▸ Rerank Model")
		} else {
			labelStr = NormalItemStyle.Render("  Rerank Model")
		}
		currentModel := "(none)"
		if len(m.rerankModels) > 0 && m.rerankModelIdx < len(m.rerankModels) {
			currentModel = m.rerankModels[m.rerankModelIdx]
		}
		modelColor := ColorDimFg
		if m.rerankEnabled {
			modelColor = ColorAccent
		}
		valStyle := lipgloss.NewStyle().Foreground(modelColor).Bold(true)
		labelStr += "  " + valStyle.Render(currentModel)
		b.WriteString(labelStr + "\n")
		if active {
			total := len(m.rerankModels)
			if total == 0 {
				hint := lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(6).
					Render("no reranker models found — ollama pull bge-reranker-v2-m3")
				b.WriteString(hint + "\n")
			} else {
				hint := lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(6).
					Render(fmt.Sprintf("← → to switch (%d/%d)", m.rerankModelIdx+1, total))
				b.WriteString(hint + "\n")
			}
		}
		b.WriteString("\n")
	}

	// Role selector.
	{
		active := m.settingsCursor == fieldRole
		var labelStr string
		if active {
			labelStr = ActiveItemStyle.Render("▸ Role")
		} else {
			labelStr = NormalItemStyle.Render("  Role")
		}
		currentRole := "(none)"
		if len(m.roleNames) > 0 && m.roleIdx < len(m.roleNames) {
			currentRole = m.roleNames[m.roleIdx]
		}
		valStyle := lipgloss.NewStyle().Foreground(ColorAccent).Bold(true)
		labelStr += "  " + valStyle.Render(currentRole)
		b.WriteString(labelStr + "\n")
		if active {
			total := len(m.roleNames)
			if total == 0 {
				hint := lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(6).
					Render("no roles configured")
				b.WriteString(hint + "\n")
			} else {
				hint := lipgloss.NewStyle().Foreground(ColorDimFg).PaddingLeft(6).
					Render(fmt.Sprintf("← → to switch (%d/%d)", m.roleIdx+1, total))
				b.WriteString(hint + "\n")
			}
		}
		b.WriteString("\n")
	}

	// System Prompt.
	if m.editingPrompt {
		label := LabelStyle.Render("  System Prompt")
		b.WriteString(label + " (editing — ctrl+s to save)\n")
		b.WriteString("  " + m.promptInput.View() + "\n")
	} else {
		active := m.settingsCursor == fieldSystemPrompt
		var label string
		if active {
			label = ActiveItemStyle.Render("▸ System Prompt")
		} else {
			label = NormalItemStyle.Render("  System Prompt")
		}
		b.WriteString(label)
		if active {
			b.WriteString(lipgloss.NewStyle().Foreground(ColorDimFg).Render("  (enter to edit)"))
		}
		b.WriteString("\n")
		preview := m.systemPrompt
		if len(preview) > 80 {
			preview = preview[:77] + "..."
		}
		promptStyle := lipgloss.NewStyle().
			Foreground(ColorDimFg).
			Italic(true).
			PaddingLeft(6).
			Width(panelW)
		b.WriteString(promptStyle.Render(preview) + "\n")
	}

	b.WriteString("\n")

	// Info box with embedding info.
	infoStyle := lipgloss.NewStyle().
		Foreground(ColorDimFg).
		Border(lipgloss.RoundedBorder()).
		BorderForeground(ColorMuted).
		Padding(0, 2).
		MarginLeft(4).
		Width(panelW)
	embInfo := m.embeddingModel
	if embInfo == "" {
		embInfo = "(default)"
	}
	if m.embeddingProvider != "" {
		embInfo += " via " + m.embeddingProvider
	}
	info := fmt.Sprintf("📊 Index: %s\n🤖 Model: %s\n🔤 Embedding: %s\n⚠  Changing embedding model requires index rebuild",
		m.indexName, m.modelName, embInfo)
	b.WriteString(infoStyle.Render(info) + "\n\n")

	// Help.
	help := HelpStyle.Render("  ↑/↓ navigate • ←/→ adjust • enter edit prompt • esc/ctrl+s close")
	b.WriteString(help)

	return b.String()
}

func (m ChatModel) renderSlider(field settingsField, label, value string, ratio float64, panelW int) string {
	active := m.settingsCursor == field

	// Label line.
	var labelStr string
	if active {
		labelStr = ActiveItemStyle.Render(fmt.Sprintf("▸ %s", label))
	} else {
		labelStr = NormalItemStyle.Render(fmt.Sprintf("  %s", label))
	}

	valStyle := lipgloss.NewStyle().Foreground(ColorAccent).Bold(true)
	labelStr += "  " + valStyle.Render(value)

	// Slider bar.
	barW := panelW - 10
	if barW < 10 {
		barW = 10
	}
	filled := int(math.Round(ratio * float64(barW)))
	if filled < 0 {
		filled = 0
	}
	if filled > barW {
		filled = barW
	}
	empty := barW - filled

	filledColor := ColorPrimary
	emptyColor := ColorMuted
	if active {
		filledColor = ColorAccent
	}

	bar := lipgloss.NewStyle().Foreground(filledColor).Render(strings.Repeat("━", filled)) +
		lipgloss.NewStyle().Foreground(emptyColor).Render(strings.Repeat("─", empty))

	arrowL := " "
	arrowR := " "
	if active {
		arrowL = lipgloss.NewStyle().Foreground(ColorPrimary).Render("◂")
		arrowR = lipgloss.NewStyle().Foreground(ColorPrimary).Render("▸")
	}

	sliderLine := fmt.Sprintf("      %s %s %s", arrowL, bar, arrowR)

	return labelStr + "\n" + sliderLine + "\n"
}

// ── Helpers ────────────────────────────────────────────────────

func findClosestFloat(presets []float64, value float64) int {
	best := 0
	bestDist := math.Abs(presets[0] - value)
	for i, p := range presets {
		d := math.Abs(p - value)
		if d < bestDist {
			bestDist = d
			best = i
		}
	}
	return best
}

func findClosestInt(presets []int, value int) int {
	best := 0
	bestDist := intAbs(presets[0] - value)
	for i, p := range presets {
		d := intAbs(p - value)
		if d < bestDist {
			bestDist = d
			best = i
		}
	}
	return best
}

func intAbs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// fetchRerankModelList lists the reranker models the settings offer for the
// configured engine (rerankModelOptions: the built-in catalog models, or the
// provider's reranker models), so the chat settings panel shows the same list
// as the settings screen and the web UI. It returns the names and the index
// of the saved model (added to the list when it is not in it).
func fetchRerankModelList(savedCfg *OnboardResult) ([]string, int) {
	cfg := savedCfg
	if cfg == nil {
		cfg = &OnboardResult{}
	}
	opts, _ := rerankModelOptions(cfg)
	names := make([]string, 0, len(opts)+1)
	for _, o := range opts {
		names = append(names, o.Value)
	}
	saved := cfg.RerankModel
	if saved == "" {
		saved = resolvedReranker(cfg).Model
	}
	for i, n := range names {
		if n == saved {
			return names, i
		}
	}
	if saved != "" {
		names = append([]string{saved}, names...)
	}
	return names, 0
}

// renderMarkdownContent renders markdown text using glamour for rich terminal display.
// Falls back to plain text if rendering fails.
func renderMarkdownContent(content string, width int) string {
	if width < 20 {
		width = 80
	}
	r, err := glamour.NewTermRenderer(
		glamour.WithStylePath("dark"), // Use fixed style instead of auto to avoid OSC codes
		glamour.WithWordWrap(width-4), // leave some padding
	)
	if err != nil {
		return content
	}
	rendered, err := r.Render(content)
	if err != nil {
		return content
	}
	return strings.TrimSpace(rendered)
}

// ── Slash Command Handlers ─────────────────────────────────────

// handleImageCommand loads an image file and queues it for multimodal LLM input.
func (m *ChatModel) handleImageCommand(path string) string {
	if path == "" {
		return "**Usage:** `/image <filepath>`\n\n" +
			"Queues an image for your **next** message. Supports: PNG, JPG, JPEG, GIF, WEBP\n\n" +
			"**Example:**\n```\n/image docs/diagram.png\nExplain this architecture diagram\n```"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Image not found: %s", err)
	}
	if info.IsDir() {
		return "⚠ Path is a directory, not an image file."
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	validExts := map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}
	if !validExts[ext] {
		return fmt.Sprintf("⚠ Unsupported format `%s`. Use PNG, JPG, GIF, or WEBP.", ext)
	}

	// Check file size (max 20MB).
	if info.Size() > 20*1024*1024 {
		return "⚠ Image too large (max 20 MB)."
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Read error: %s", err)
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	m.pendingImages = append(m.pendingImages, encoded)

	return fmt.Sprintf("📷 Queued `%s` (%s, %d KB). Send your next message to analyze it.",
		filepath.Base(absPath), ext[1:], info.Size()/1024)
}

// handleScreenshotCommand captures a screenshot from screen or clipboard,
// saves it to ~/.gleann/screenshots/screenshot_<timestamp>.png, and queues it for the next message.
func (m *ChatModel) handleScreenshotCommand(path string) string {
	if path != "" {
		return m.handleImageCommand(path)
	}

	shotsDir := filepath.Join(gleannConfigDir(), "screenshots")
	_ = os.MkdirAll(shotsDir, 0o755)
	target := filepath.Join(shotsDir, fmt.Sprintf("screenshot_%s.png", time.Now().Format("20060102_150405")))

	captured := false
	if runtime.GOOS == "linux" {
		// 1. Try clipboard image via wl-paste (Wayland)
		if data, err := exec.Command("wl-paste", "-t", "image/png").Output(); err == nil && len(data) > 0 {
			if err := os.WriteFile(target, data, 0o644); err == nil {
				captured = true
			}
		}
		// 2. Try clipboard image via xclip (X11)
		if !captured {
			if data, err := exec.Command("xclip", "-selection", "clipboard", "-t", "image/png", "-o").Output(); err == nil && len(data) > 0 {
				if err := os.WriteFile(target, data, 0o644); err == nil {
					captured = true
				}
			}
		}
		// 3. Try interactive / screen capture tools: scrot, maim, gnome-screenshot
		if !captured {
			if err := exec.Command("scrot", "-s", target).Run(); err == nil {
				captured = true
			}
		}
		if !captured {
			if err := exec.Command("maim", "-s", target).Run(); err == nil {
				captured = true
			}
		}
		if !captured {
			if err := exec.Command("gnome-screenshot", "-f", target).Run(); err == nil {
				captured = true
			}
		}
		// 4. Fallback: Python PIL ImageGrab (zero external Linux binary dependencies)
		if !captured {
			pyCmd := fmt.Sprintf("from PIL import ImageGrab; im = ImageGrab.grab(); im.save(%q)", target)
			if err := exec.Command("python3", "-c", pyCmd).Run(); err == nil {
				if info, err := os.Stat(target); err == nil && info.Size() > 0 {
					captured = true
				}
			}
		}
	} else if runtime.GOOS == "darwin" {
		// macOS: pngpaste or screencapture
		if err := exec.Command("pngpaste", target).Run(); err == nil {
			captured = true
		}
		if !captured {
			if err := exec.Command("screencapture", "-i", target).Run(); err == nil {
				captured = true
			}
		}
	} else if runtime.GOOS == "windows" {
		// Windows PowerShell clipboard
		psCmd := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; $img = [System.Windows.Forms.Clipboard]::GetImage(); if ($img) { $img.Save(%q, [System.Drawing.Imaging.ImageFormat]::Png) }`, target)
		if err := exec.Command("powershell", "-NoProfile", "-Command", psCmd).Run(); err == nil {
			if info, err := os.Stat(target); err == nil && info.Size() > 0 {
				captured = true
			}
		}
	}

	if !captured {
		return "⚠ Could not capture screenshot or clipboard image automatically.\n\n" +
			"💡 **Tip:** Take a screenshot and queue the image file using:\n" +
			"  `/image <filepath>` (e.g. `/image screenshot.png`)\n\n" +
			"To enable automatic capture on Linux, install `xclip` (`sudo apt install xclip`) or `wl-clipboard`."
	}

	return m.handleImageCommand(target)
}

// handleAudioCommand loads an audio file and queues it for multimodal LLM input.
// Ollama uses the same "images" field for both images and audio (native multimodal).
func (m *ChatModel) handleAudioCommand(path string) string {
	if path == "" {
		return "**Usage:** `/audio <filepath>`\n\n" +
			"Queues an audio file for your **next** message. Supports: MP3, WAV, FLAC, OGG, M4A, AAC, OPUS\n\n" +
			"**Requires** a multimodal model with audio support (e.g., Gemma4).\n\n" +
			"**Example:**\n```\n/audio recordings/meeting.mp3\nSummarize this meeting\n```"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Audio file not found: %s", err)
	}
	if info.IsDir() {
		return "⚠ Path is a directory, not an audio file."
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	validExts := map[string]bool{
		".mp3": true, ".wav": true, ".flac": true, ".ogg": true,
		".m4a": true, ".aac": true, ".opus": true, ".wma": true,
	}
	if !validExts[ext] {
		return fmt.Sprintf("⚠ Unsupported audio format `%s`. Use MP3, WAV, FLAC, OGG, M4A, AAC, or OPUS.", ext)
	}

	// Check file size (max 50MB for audio).
	if info.Size() > 50*1024*1024 {
		return "⚠ Audio file too large (max 50 MB)."
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Read error: %s", err)
	}

	// Ollama uses the same "images" field for audio (native multimodal format).
	encoded := base64.StdEncoding.EncodeToString(data)
	m.pendingImages = append(m.pendingImages, encoded)

	return fmt.Sprintf("🎵 Queued `%s` (%s, %d KB). Send your next message to analyze it.\n⚠ Requires Gemma4 or another audio-capable model.",
		filepath.Base(absPath), ext[1:], info.Size()/1024)
}

// handleAttachCommand adds a file or directory to the session context.
func (m *ChatModel) handleAttachCommand(args string) string {
	if args == "" || args == "--list" {
		if len(m.attachedFiles) == 0 {
			return "No files attached.\n\n" +
				"**Usage:** `/attach <file-or-dir>` — add to session context\n" +
				"`/attach --list` — list attached files\n" +
				"`/attach --clear` — remove all\n" +
				"`/detach <path>` — remove one"
		}
		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("📎 Attached files (%d):\n", len(m.attachedFiles)))
		for _, f := range m.attachedFiles {
			sb.WriteString(fmt.Sprintf("  • %s\n", f))
		}
		return sb.String()
	}

	if args == "--clear" {
		count := len(m.attachedFiles)
		m.attachedFiles = nil
		return fmt.Sprintf("🗑 Cleared %d attached file(s).", count)
	}

	absPath := args
	if !filepath.IsAbs(args) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, args)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Path not found: %s", err)
	}

	// Check for duplicates.
	for _, f := range m.attachedFiles {
		if f == absPath {
			return fmt.Sprintf("⚠ Already attached: %s", absPath)
		}
	}

	m.attachedFiles = append(m.attachedFiles, absPath)

	if info.IsDir() {
		// Count files in directory.
		count := 0
		_ = filepath.Walk(absPath, func(_ string, fi os.FileInfo, _ error) error {
			if fi != nil && !fi.IsDir() {
				count++
			}
			return nil
		})
		return fmt.Sprintf("📎 Attached directory `%s` (%d files). Content will be included as context.", filepath.Base(absPath), count)
	}

	return fmt.Sprintf("📎 Attached `%s` (%d KB). Content will be included as context.",
		filepath.Base(absPath), info.Size()/1024)
}

// handleDetachCommand removes a file from the session context.
func (m *ChatModel) handleDetachCommand(path string) string {
	if path == "" {
		return "Usage: /detach <path>"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	for i, f := range m.attachedFiles {
		if f == absPath || filepath.Base(f) == path {
			m.attachedFiles = append(m.attachedFiles[:i], m.attachedFiles[i+1:]...)
			return fmt.Sprintf("🗑 Detached: %s", filepath.Base(f))
		}
	}
	return fmt.Sprintf("⚠ Not found in attached files: %s", path)
}

// handleIndexCommand handles /index subcommands.
// applyReranker installs (or removes) the reranker on the chat's searcher(s)
// according to the current settings.
func (m *ChatModel) applyReranker() {
	selectedRerankModel := ""
	if len(m.rerankModels) > 0 && m.rerankModelIdx < len(m.rerankModels) {
		selectedRerankModel = m.rerankModels[m.rerankModelIdx]
	}
	if m.rerankEnabled && selectedRerankModel != "" {
		// The same engine the CLI, REST and MCP use for these settings.
		saved := LoadSavedConfig()
		if saved == nil {
			saved = &OnboardResult{}
		}
		rc := *saved
		rc.RerankModel = selectedRerankModel
		m.chat.SetReranker(gleann.NewReranker(resolvedReranker(&rc)))
	} else {
		m.chat.SetReranker(nil)
	}
}

func (m *ChatModel) handleIndexCommand(args string) string {
	// Handle "add" and "remove" subcommands for multi-index.
	if strings.HasPrefix(args, "add ") {
		return m.handleIndexAdd(strings.TrimPrefix(args, "add "))
	}
	if strings.HasPrefix(args, "remove ") {
		return m.handleIndexRemove(strings.TrimPrefix(args, "remove "))
	}

	if args == "" || args == "info" {
		info := fmt.Sprintf("📊 **Index:** %s\n🤖 **Model:** %s\n🔤 **Embedding:** %s/%s",
			m.indexName, m.modelName, m.embeddingProvider, m.embeddingModel)

		if args == "info" {
			// Try to get more details from the index metadata.
			idxDir := ""
			if cfg := LoadSavedConfig(); cfg != nil {
				idxDir = cfg.IndexDir
			}
			if idxDir != "" {
				indexes, err := gleann.ListIndexes(idxDir)
				if err == nil {
					for _, idx := range indexes {
						if idx.Name == m.indexName {
							info += fmt.Sprintf("\n📦 **Vectors:** %d\n📐 **Dimensions:** %d\n🏗 **Backend:** %s\n📅 **Created:** %s",
								idx.NumPassages, idx.Dimensions, idx.Backend, idx.CreatedAt.Format("2006-01-02"))
							break
						}
					}
				}
			}
		} else {
			// List available indexes.
			if cfg := LoadSavedConfig(); cfg != nil && cfg.IndexDir != "" {
				indexes, err := gleann.ListIndexes(cfg.IndexDir)
				if err == nil && len(indexes) > 0 {
					info += "\n\n**Available indexes:**"
					for _, idx := range indexes {
						marker := "  "
						if idx.Name == m.indexName {
							marker = "▸ "
						}
						info += fmt.Sprintf("\n%s%s (%d vectors)", marker, idx.Name, idx.NumPassages)
					}
				}
			}
			info += "\n\n**Switch:** `/index <name>` • **Details:** `/index info`"
			info += "\n**Multi-index:** `/index add <name>` • `/index remove <name>`"
			if len(m.activeIndexes) > 0 {
				info += fmt.Sprintf("\n**Active indexes:** %s + %s", m.indexName, strings.Join(m.activeIndexes, ", "))
			}
		}
		return info
	}

	// Switch to a different index.
	newIndex := args
	cfg := LoadSavedConfig()
	if cfg == nil || cfg.IndexDir == "" {
		return "⚠ No index directory configured."
	}
	indexes, err := gleann.ListIndexes(cfg.IndexDir)
	if err != nil {
		return fmt.Sprintf("⚠ Error listing indexes: %s", err)
	}
	found := false
	for _, idx := range indexes {
		if idx.Name == newIndex {
			found = true
			break
		}
	}
	if !found {
		return fmt.Sprintf("⚠ Index %q not found. Use `/index` to list available indexes.", newIndex)
	}

	if err := m.applyScope([]string{newIndex}); err != nil {
		return fmt.Sprintf("⚠ Failed to switch to index %q: %s", newIndex, err)
	}
	return fmt.Sprintf("✅ Switched to index %q", newIndex)
}

// applyScope switches the active searcher when SearcherLoader is wired.
// If SearcherLoader is nil (e.g. unit tests without a live store), it updates
// only the name/activeIndexes fields so existing command tests stay valid.
func (m *ChatModel) applyScope(names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("at least one index is required")
	}
	if SearcherLoader != nil && m.chat != nil {
		s, err := SearcherLoader(context.Background(), names)
		if err != nil {
			return err
		}
		old := m.chat.GetSearcher()
		m.chat.SetSearcher(s)
		m.indexName = names[0]
		m.activeIndexes = append([]string(nil), names[1:]...)
		m.applyReranker()
		if old != nil {
			_ = old.Close()
		}
		return nil
	}
	m.indexName = names[0]
	m.activeIndexes = append([]string(nil), names[1:]...)
	return nil
}

// handleIndexAdd adds an additional index for concurrent multi-index search.
func (m *ChatModel) handleIndexAdd(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Usage: /index add <name>"
	}
	if name == m.indexName {
		return fmt.Sprintf("⚠ %q is already the primary index.", name)
	}
	for _, n := range m.activeIndexes {
		if n == name {
			return fmt.Sprintf("⚠ %q is already active.", name)
		}
	}
	cfg := LoadSavedConfig()
	if cfg == nil || cfg.IndexDir == "" {
		return "⚠ No index directory configured."
	}
	indexes, err := gleann.ListIndexes(cfg.IndexDir)
	if err != nil {
		return fmt.Sprintf("⚠ Error listing indexes: %s", err)
	}
	found := false
	for _, idx := range indexes {
		if idx.Name == name {
			found = true
			break
		}
	}
	if !found {
		return fmt.Sprintf("⚠ Index %q not found.", name)
	}
	next := append([]string{m.indexName}, m.activeIndexes...)
	next = append(next, name)
	if err := m.applyScope(next); err != nil {
		return fmt.Sprintf("⚠ Failed to add index %q: %s", name, err)
	}
	return fmt.Sprintf("➕ Added index %q. Queries now search: %s, %s",
		name, m.indexName, strings.Join(m.activeIndexes, ", "))
}

// handleIndexRemove removes an index from the multi-index set.
func (m *ChatModel) handleIndexRemove(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "Usage: /index remove <name>"
	}
	for i, n := range m.activeIndexes {
		if n == name {
			nextActive := append([]string(nil), m.activeIndexes[:i]...)
			nextActive = append(nextActive, m.activeIndexes[i+1:]...)
			next := append([]string{m.indexName}, nextActive...)
			if err := m.applyScope(next); err != nil {
				return fmt.Sprintf("⚠ Failed to remove index %q: %s", name, err)
			}
			msg := fmt.Sprintf("➖ Removed index %q.", name)
			if len(m.activeIndexes) > 0 {
				msg += fmt.Sprintf(" Active: %s, %s", m.indexName, strings.Join(m.activeIndexes, ", "))
			} else {
				msg += fmt.Sprintf(" Querying only: %s", m.indexName)
			}
			return msg
		}
	}
	return fmt.Sprintf("⚠ Index %q is not in the active set.", name)
}

// handleBudgetCommand shows token budget information.
func (m *ChatModel) handleBudgetCommand() string {
	total := m.tokensSent + m.tokensReceived
	histLen := len(m.chat.History())

	utilization := "unknown (no context limit set)"
	if m.contextLimit > 0 {
		pct := total * 100 / m.contextLimit
		utilization = fmt.Sprintf("%d%% (%dk / %dk)", pct, total/1000, m.contextLimit/1000)
	}

	savings := ""
	if m.tokensSent > 0 {
		// Estimate savings from RAG vs raw context.
		// Average file ~200 tokens, attached files represent raw context.
		rawEstimate := len(m.attachedFiles) * 200 * histLen
		if rawEstimate > 0 && rawEstimate > m.tokensSent {
			savingsPct := (rawEstimate - m.tokensSent) * 100 / rawEstimate
			savings = fmt.Sprintf("\n  RAG savings: ~%d%% (vs raw context)", savingsPct)
		}
	}

	return fmt.Sprintf("📊 **Token Budget**\n"+
		"  Sent: ~%d tokens\n"+
		"  Received: ~%d tokens\n"+
		"  Total: ~%d tokens\n"+
		"  Window: %s\n"+
		"  History: %d messages (%d turns, trimmed at 20)\n"+
		"  Session summary: %s\n"+
		"  Pending images: %d\n"+
		"  Attached files: %d%s",
		m.tokensSent, m.tokensReceived, total,
		utilization, histLen, histLen/2,
		truncStr(m.chat.SessionSummary(), 80),
		len(m.pendingImages), len(m.attachedFiles), savings)
}

// attachedFilesContext renders attached files/dirs (≤512KB each) as prompt context.
func attachedFilesContext(attachedFiles []string) string {
	if len(attachedFiles) == 0 {
		return ""
	}
	var extraCtx strings.Builder
	extraCtx.WriteString("\n\n--- Attached Files Context ---\n")
	for _, f := range attachedFiles {
		info, err := os.Stat(f)
		if err != nil {
			continue
		}
		if info.IsDir() {
			_ = filepath.Walk(f, func(path string, fi os.FileInfo, _ error) error {
				if fi == nil || fi.IsDir() || fi.Size() > 512*1024 {
					return nil
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return nil
				}
				rel, _ := filepath.Rel(f, path)
				extraCtx.WriteString(fmt.Sprintf("\n=== %s ===\n%s\n", rel, string(data)))
				return nil
			})
		} else if info.Size() <= 512*1024 {
			data, err := os.ReadFile(f)
			if err == nil {
				extraCtx.WriteString(fmt.Sprintf("\n=== %s ===\n%s\n", filepath.Base(f), string(data)))
			}
		}
	}
	return extraCtx.String()
}

// askLLMStreamWithMedia performs streaming RAG, optionally with attached media.
func (m ChatModel) askLLMStreamWithMedia(question string, images []string) tea.Cmd {
	chat := m.chat
	topK := m.topK
	rerank := m.rerankEnabled
	memMgr := m.memoryMgr
	gate := m.memNotice
	attachedFiles := m.attachedFiles

	return func() tea.Msg {
		// Refresh the current repository's memory context before each query.
		var notice string
		if err := memory.InjectRepoContextErr(chat, memMgr); gate.report(err) {
			notice = "⚠ Memory not injected: " + err.Error()
		}

		// Build context from attached files.
		question += attachedFilesContext(attachedFiles)

		tokenChan := make(chan string, 100)

		go func() {
			defer close(tokenChan)
			var err error
			if len(images) > 0 {
				_, err = chat.AskStreamWithImages(context.Background(), question, images,
					func(token string) {
						tokenChan <- token
					},
					gleann.WithTopK(topK),
					gleann.WithReranker(rerank))
			} else {
				_, err = chat.AskStream(context.Background(), question,
					func(token string) {
						tokenChan <- token
					},
					gleann.WithTopK(topK),
					gleann.WithReranker(rerank))
			}
			if err != nil {
				tokenChan <- "\x00ERROR:" + err.Error()
			}
		}()

		return streamStartMsg{tokenChan: tokenChan, notice: notice}
	}
}

// handleScriptCommand implements script-first mode: ask the LLM to generate
// an analysis script instead of answering directly. The script is saved to a
// temp file for user review and optional execution.
func (m *ChatModel) handleScriptCommand(task string) string {
	if task == "" {
		return "**Script-first mode** `/script <task>`\n\n" +
			"Asks the LLM to generate a runnable script for your task.\n\n" +
			"**Examples:**\n" +
			"```\n" +
			"/script analyze all Go files for unused exports\n" +
			"/script find duplicate functions across packages\n" +
			"/script count lines of code by language\n" +
			"```\n\n" +
			"The script is saved to a temp file. Review before running."
	}

	// Build a script-generation prompt.
	prompt := fmt.Sprintf(
		"Generate a self-contained bash script that performs this task:\n\n%s\n\n"+
			"Requirements:\n"+
			"- Use standard Unix tools (grep, awk, find, sort, etc.)\n"+
			"- Include error handling (set -euo pipefail)\n"+
			"- Add comments explaining each step\n"+
			"- Print results to stdout in a readable format\n"+
			"- Working directory: current directory\n"+
			"- Output ONLY the script, no explanation before or after\n"+
			"- Start with #!/bin/bash",
		task,
	)

	answer, err := m.chat.Ask(context.Background(), prompt)
	if err != nil {
		return fmt.Sprintf("⚠ Script generation failed: %s", err)
	}

	// Extract the script from the response (strip markdown fences if present).
	script := extractScript(answer)
	if script == "" {
		return "⚠ Could not extract a valid script from the response."
	}

	// Save to temp file.
	tmpDir := os.TempDir()
	scriptPath := filepath.Join(tmpDir, fmt.Sprintf("gleann-script-%d.sh", os.Getpid()))
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		return fmt.Sprintf("⚠ Failed to save script: %s", err)
	}

	return fmt.Sprintf("📝 **Generated script** → `%s`\n\n```bash\n%s\n```\n\n"+
		"**Review the script**, then run:\n```\nbash %s\n```",
		scriptPath, script, scriptPath)
}

// extractScript pulls a bash script from LLM output, stripping markdown fences.
func extractScript(text string) string {
	// Try to find fenced code block.
	if idx := strings.Index(text, "```bash"); idx >= 0 {
		start := idx + len("```bash")
		if end := strings.Index(text[start:], "```"); end >= 0 {
			return strings.TrimSpace(text[start : start+end])
		}
	}
	if idx := strings.Index(text, "```sh"); idx >= 0 {
		start := idx + len("```sh")
		if end := strings.Index(text[start:], "```"); end >= 0 {
			return strings.TrimSpace(text[start : start+end])
		}
	}
	if idx := strings.Index(text, "```"); idx >= 0 {
		start := idx + len("```")
		if end := strings.Index(text[start:], "```"); end >= 0 {
			candidate := strings.TrimSpace(text[start : start+end])
			if strings.HasPrefix(candidate, "#!/") || strings.HasPrefix(candidate, "set ") {
				return candidate
			}
		}
	}
	// No fences — if it looks like a script, use it directly.
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "#!/") {
		return trimmed
	}
	return ""
}

// handleVideoCommand loads a video file and queues it for multimodal LLM input.
// For models that support video natively (e.g., Gemma4), the file is sent as-is.
// The video is base64 encoded and sent via the same images field Ollama uses.
func (m *ChatModel) handleVideoCommand(path string) string {
	if path == "" {
		return "**Usage:** `/video <filepath>`\n\n" +
			"Queues a video file for your **next** message.\n" +
			"Supports: MP4, AVI, MKV, MOV, WEBM\n\n" +
			"**Requires** a multimodal model with video support.\n\n" +
			"**Example:**\n```\n/video demo.mp4\nWhat happens in this video?\n```"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Video file not found: %s", err)
	}
	if info.IsDir() {
		return "⚠ Path is a directory, not a video file."
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	validExts := map[string]bool{
		".mp4": true, ".avi": true, ".mkv": true,
		".mov": true, ".webm": true, ".flv": true, ".wmv": true,
	}
	if !validExts[ext] {
		return fmt.Sprintf("⚠ Unsupported video format `%s`. Use MP4, AVI, MKV, MOV, or WEBM.", ext)
	}

	// Check file size (max 100MB for video).
	if info.Size() > 100*1024*1024 {
		return "⚠ Video file too large (max 100 MB)."
	}

	data, err := os.ReadFile(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ Read error: %s", err)
	}

	encoded := base64.StdEncoding.EncodeToString(data)
	m.pendingImages = append(m.pendingImages, encoded)

	return fmt.Sprintf("🎬 Queued `%s` (%s, %d MB). Send your next message to analyze it.\n"+
		"⚠ Requires Gemma4 or another video-capable model.",
		filepath.Base(absPath), ext[1:], info.Size()/(1024*1024))
}

// handlePDFCommand queues a PDF for vision-based analysis on the next message.
func (m *ChatModel) handlePDFCommand(path string) string {
	if path == "" {
		return "**Usage:** `/pdf <filepath>`\n\n" +
			"Queues a PDF document for your **next** message.\n" +
			"Each page is rendered and sent to the multimodal LLM.\n\n" +
			"**Requires** a vision-capable model (e.g. Gemma4).\n\n" +
			"**Example:**\n```\n/pdf docs/architecture.pdf\nSummarize this document\n```"
	}

	absPath := path
	if !filepath.IsAbs(path) {
		if wd, err := os.Getwd(); err == nil {
			absPath = filepath.Join(wd, path)
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		return fmt.Sprintf("⚠ PDF not found: %s", err)
	}
	if info.IsDir() {
		return "⚠ Path is a directory, not a PDF file."
	}

	ext := strings.ToLower(filepath.Ext(absPath))
	if ext != ".pdf" {
		return fmt.Sprintf("⚠ Not a PDF file: `%s`. Use /pdf with .pdf files only.", ext)
	}

	// Check file size (max 50MB for PDF).
	if info.Size() > 50*1024*1024 {
		return "⚠ PDF too large (max 50 MB)."
	}

	encoded, err := multimodal.RenderPDFPageToBase64(absPath, 1, 150)
	if err != nil {
		return fmt.Sprintf("⚠ PDF render error: %s", err)
	}

	m.pendingImages = append(m.pendingImages, encoded)

	return fmt.Sprintf("📄 Queued `%s` (Page 1) (%d KB). Send your next message to analyze it.\n"+
		"⚠ Requires a vision-capable model (e.g. Gemma4).",
		filepath.Base(absPath), len(encoded)/1024)
}

// handleGraphCommand performs a quick symbol lookup showing callers and callees.
func (m *ChatModel) handleGraphCommand(symbol string) string {
	if symbol == "" {
		return "**Usage:** `/graph <symbol>`\n\n" +
			"Look up a symbol in the code graph.\n" +
			"Shows callers, callees, and file location.\n\n" +
			"**Examples:**\n```\n/graph handleSearch\n/graph pkg.MyStruct.Method\n```"
	}

	// Get GraphDB from the searcher.
	searcher := m.chat.GetSearcher()
	ls, ok := searcher.(*gleann.LeannSearcher)
	if !ok {
		return "⚠ Graph lookup requires a single index (not multi-index mode)."
	}

	db := ls.GraphDB()
	if db == nil {
		return "⚠ No graph database available. Build index with `--graph` flag."
	}

	callees, ceErr := db.Callees(symbol)
	callers, crErr := db.Callers(symbol)

	if ceErr != nil && crErr != nil {
		return fmt.Sprintf("⚠ Symbol `%s` not found in graph.", symbol)
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("**Graph: %s**\n\n", symbol))

	if len(callers) > 0 {
		sb.WriteString(fmt.Sprintf("**Callers** (%d):\n", len(callers)))
		for _, c := range callers {
			sb.WriteString(fmt.Sprintf("  ← `%s` (%s)\n", c.FQN, c.Kind))
		}
	} else {
		sb.WriteString("**Callers:** none\n")
	}

	sb.WriteString("\n")

	if len(callees) > 0 {
		sb.WriteString(fmt.Sprintf("**Callees** (%d):\n", len(callees)))
		for _, c := range callees {
			sb.WriteString(fmt.Sprintf("  → `%s` (%s)\n", c.FQN, c.Kind))
		}
	} else {
		sb.WriteString("**Callees:** none\n")
	}

	return sb.String()
}

// truncStr truncates a string to maxLen characters, appending "..." if truncated.
func truncStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return "..."
	}
	return s[:maxLen-3] + "..."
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

func (m ChatModel) handleSlashCommand(input string) (tea.Model, tea.Cmd, bool) {
	switch {
	case input == "/quit" || input == "/exit":
		m.quitting = true
		return m, tea.Quit, true

	case input == "/clear":
		m.memNotice.reset()
		m.messages = m.messages[:1]
		m.chat.ClearHistory()
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/settings":
		m.showSettings = true
		m.textarea.Reset()
		m.textarea.Blur()
		return m, nil, true

	case input == "/help":
		m.messages = append(m.messages, chatMsg{
			role: "system",
			content: "Commands: /clear • /settings • /history • /help • /quit\n" +
				"Sampling: /repeat <val> — set repetition penalty (e.g. 1.1, 1.2)\n" +
				"Memory:   /remember <text> • /forget <query> • /memories • /new\n" +
				"Media:    /image <path> — queue image for next message\n" +
				"          /screenshot — capture screen/clipboard to analyze\n" +
				"Files:    /attach <path> — add file/dir to session context • /detach <path>\n" +
				"Index:    /index <name> — switch index • /index info — show stats\n" +
				"Budget:   /budget — show token usage\n" +
				"Shortcuts: ctrl+s settings • ctrl+m mouse toggle • pgup/pgdn scroll • esc clear/back",
		})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/history":
		store := conversations.DefaultStore()
		items, err := store.List()
		if err != nil || len(items) == 0 {
			m.messages = append(m.messages, chatMsg{
				role:    "system",
				content: "No saved conversations found.",
			})
			m.textarea.Reset()
			m.viewport.SetContent(m.renderMessages())
			m.viewport.GotoBottom()
			return m, nil, true
		}
		m.historyItems = items
		m.historyCursor = 0
		m.showHistory = true
		m.textarea.Reset()
		m.textarea.Blur()
		return m, nil, true

	case strings.HasPrefix(input, "/repeat ") || strings.HasPrefix(input, "/repeat-penalty ") || strings.HasPrefix(input, "/penalty "):
		var valStr string
		if strings.HasPrefix(input, "/repeat ") {
			valStr = strings.TrimPrefix(input, "/repeat ")
		} else if strings.HasPrefix(input, "/repeat-penalty ") {
			valStr = strings.TrimPrefix(input, "/repeat-penalty ")
		} else {
			valStr = strings.TrimPrefix(input, "/penalty ")
		}
		valStr = strings.TrimSpace(valStr)
		val, err := strconv.ParseFloat(valStr, 64)
		if err != nil || val < 0.5 || val > 3.0 {
			m.messages = append(m.messages, chatMsg{
				role:    "system",
				content: "Usage: /repeat <value> (e.g. 1.0, 1.1, 1.2 — typical range 1.0 - 2.0)",
			})
		} else {
			m.repeatPenalty = val
			m.chat.SetRepeatPenalty(val)
			_ = UpdateConfig(func(cfg *OnboardResult) {
				cfg.RepeatPenalty = val
			})
			m.messages = append(m.messages, chatMsg{
				role:    "system",
				content: fmt.Sprintf("✅ Repetition penalty set to %.2f", val),
			})
		}
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/remember "):
		text := strings.TrimPrefix(input, "/remember ")
		text = strings.TrimSpace(text)
		if text == "" || m.memoryMgr == nil {
			msg := "Usage: /remember <important information>"
			if m.memoryMgr == nil {
				msg = "⚠ Memory system unavailable"
			}
			m.messages = append(m.messages, chatMsg{role: "system", content: msg})
		} else {
			block, err := m.memoryMgr.Remember(text)
			if err != nil {
				m.messages = append(m.messages, chatMsg{role: "system", content: "⚠ Error: " + err.Error()})
			} else {
				m.messages = append(m.messages, chatMsg{
					role:    "system",
					content: fmt.Sprintf("✅ Remembered [%s]: %s", block.ID[:8], text),
				})
			}
		}
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/forget "):
		query := strings.TrimPrefix(input, "/forget ")
		query = strings.TrimSpace(query)
		if query == "" || m.memoryMgr == nil {
			msg := "Usage: /forget <query or ID>"
			if m.memoryMgr == nil {
				msg = "⚠ Memory system unavailable"
			}
			m.messages = append(m.messages, chatMsg{role: "system", content: msg})
		} else {
			var count int
			var err error
			if rest, ok := strings.CutPrefix(query, "--all "); ok && strings.TrimSpace(rest) != "" {
				query = strings.TrimSpace(rest)
				count, err = m.memoryMgr.ForgetAll(query)
			} else {
				count, err = m.memoryMgr.Forget(query)
			}
			if err != nil {
				m.messages = append(m.messages, chatMsg{role: "system", content: "⚠ " + err.Error()})
			} else {
				m.messages = append(m.messages, chatMsg{
					role:    "system",
					content: fmt.Sprintf("🗑 Forgot %d memory block(s) matching %q", count, query),
				})
			}
		}
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/memories":
		if m.memoryMgr == nil {
			m.messages = append(m.messages, chatMsg{role: "system", content: "⚠ Memory system unavailable"})
		} else {
			blocks, err := m.memoryMgr.List("")
			if err != nil || len(blocks) == 0 {
				m.messages = append(m.messages, chatMsg{role: "system", content: "No memories stored."})
			} else {
				var sb strings.Builder
				sb.WriteString(fmt.Sprintf("🧠 Memories (%d):\n", len(blocks)))
				for _, b := range blocks {
					label := b.Label
					if len(label) > 12 {
						label = label[:12]
					}
					content := b.Content
					if len(content) > 60 {
						content = content[:57] + "..."
					}
					sb.WriteString(fmt.Sprintf("  [%s] %-8s %-12s %s\n", b.ID[:8], b.Tier, label, content))
				}
				m.messages = append(m.messages, chatMsg{role: "system", content: sb.String()})
			}
		}
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/new":
		m.memNotice.reset()
		m.messages = m.messages[:0]
		m.chat.ClearHistory()
		m.pendingImages = nil
		m.attachedFiles = nil
		m.tokensSent = 0
		m.tokensReceived = 0
		m.messages = append(m.messages, chatMsg{
			role:    "system",
			content: fmt.Sprintf("🆕 New conversation started — index %q, model: %s", m.indexName, m.modelName),
		})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/image":
		result := m.handleImageCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/screenshot" || input == "/shot" || input == "/paste-image":
		result := m.handleScreenshotCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/screenshot "):
		arg := strings.TrimSpace(strings.TrimPrefix(input, "/screenshot "))
		result := m.handleScreenshotCommand(arg)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/image "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/image "))
		result := m.handleImageCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/audio "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/audio "))
		result := m.handleAudioCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/attach "):
		args := strings.TrimSpace(strings.TrimPrefix(input, "/attach "))
		result := m.handleAttachCommand(args)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/attach":
		result := m.handleAttachCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/detach "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/detach "))
		result := m.handleDetachCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/index "):
		args := strings.TrimSpace(strings.TrimPrefix(input, "/index "))
		result := m.handleIndexCommand(args)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/index":
		result := m.handleIndexCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/budget":
		result := m.handleBudgetCommand()
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/script "):
		task := strings.TrimSpace(strings.TrimPrefix(input, "/script "))
		result := m.handleScriptCommand(task)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/script":
		result := m.handleScriptCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/video "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/video "))
		result := m.handleVideoCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/pdf "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/pdf "))
		result := m.handlePDFCommand(path)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/pdf":
		result := m.handlePDFCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case strings.HasPrefix(input, "/graph "):
		symbol := strings.TrimSpace(strings.TrimPrefix(input, "/graph "))
		result := m.handleGraphCommand(symbol)
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true

	case input == "/graph":
		result := m.handleGraphCommand("")
		m.messages = append(m.messages, chatMsg{role: "system", content: result})
		m.textarea.Reset()
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
		return m, nil, true
	}
	return m, nil, false
}
