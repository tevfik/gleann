package tui

import (
	"fmt"
	"math"
	"strings"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tevfik/gleann/internal/textcut"
	"github.com/tevfik/gleann/pkg/gleann"
	"github.com/tevfik/gleann/pkg/roles"
)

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

// ── Settings Update ────────────────────────────────────────────

func (m ChatModel) updateSettings(msg tea.Msg) (tea.Model, tea.Cmd) {
	// If editing the system prompt, route to prompt textarea.
	if m.editingPrompt {
		return m.updatePromptEdit(msg)
	}

	switch msg := msg.(type) {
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
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit

		case "ctrl+s":
			// Save prompt and go back to settings.
			if prompt := m.promptInput.Value(); prompt != m.systemPrompt {
				m.systemPrompt = prompt
				m.roleIdx = 0 // an edited prompt wins over the previously selected role
			}
			m.editingPrompt = false
			m.promptInput.Blur()
			return m, nil
		}
	}

	var cmd tea.Cmd
	m.promptInput, cmd = m.promptInput.Update(msg)
	return m, cmd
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

// rolePrompt returns the system prompt of a role, "" when it has none. A role
// in config.json wins over the built-in one of the same name, as with --role.
func rolePrompt(name string) string {
	if cfg := LoadSavedConfig(); cfg != nil {
		if lines := cfg.Roles[name]; len(lines) > 0 {
			return strings.Join(lines, "\n")
		}
	}
	prompt, err := roles.DefaultRegistry().SystemPrompt(name)
	if err != nil {
		return ""
	}
	return prompt
}

// pushSettings hands the panel's values to the chat engine.
func (m *ChatModel) pushSettings() {
	m.settingsPending = false
	m.chat.SetTemperature(m.temperature)
	m.chat.SetRepeatPenalty(m.repeatPenalty)
	m.chat.SetMaxTokens(m.maxTokens)
	m.chat.SetSystemPrompt(m.systemPrompt)
	if m.llmModelIdx >= 0 && m.llmModelIdx < len(m.llmModels) {
		m.chat.SetModel(m.llmModels[m.llmModelIdx])
	}
	m.applyReranker()
}

// requestEnded marks the running request as finished. The engine is not in use
// any more, so settings changed meanwhile can reach it.
func (m *ChatModel) requestEnded() {
	m.waiting = false
	if m.settingsPending {
		m.pushSettings()
	}
}

// chatSettings are the values of the settings panel.
type chatSettings struct {
	model, systemPrompt        string
	temperature, repeatPenalty float64
	maxTokens, topK            int
	rerankEnabled              bool
	rerankModel                string
}

// currentSettings returns the values the panel holds now.
func (m *ChatModel) currentSettings() chatSettings {
	s := chatSettings{
		model: m.modelName, systemPrompt: m.systemPrompt,
		temperature: m.temperature, repeatPenalty: m.repeatPenalty,
		maxTokens: m.maxTokens, topK: m.topK,
		rerankEnabled: m.rerankEnabled,
	}
	if m.rerankModelIdx >= 0 && m.rerankModelIdx < len(m.rerankModels) {
		s.rerankModel = m.rerankModels[m.rerankModelIdx]
	}
	return s
}

// openSettings shows the panel and remembers the values it starts from.
func (m *ChatModel) openSettings() {
	m.showSettings = true
	m.settingsBase = m.currentSettings()
}

func (m *ChatModel) applySettings() {
	// Apply LLM model change.
	if m.llmModelIdx >= 0 && m.llmModelIdx < len(m.llmModels) {
		m.modelName = m.llmModels[m.llmModelIdx]
	}

	// Apply role.
	selectedRole := "(none)"
	if len(m.roleNames) > 0 && m.roleIdx > 0 && m.roleIdx < len(m.roleNames) {
		selectedRole = m.roleNames[m.roleIdx]
		if prompt := rolePrompt(selectedRole); prompt != "" {
			if m.appliedRole == 0 {
				m.promptBeforeRole = m.settingsBase.systemPrompt
			}
			m.systemPrompt, m.appliedRole = prompt, m.roleIdx
		}
	} else if m.appliedRole > 0 {
		// Back to "(none)": the prompt from before the role returns, unless
		// the user wrote another one now.
		if m.systemPrompt == m.settingsBase.systemPrompt {
			m.systemPrompt = m.promptBeforeRole
		}
		m.appliedRole = 0
	}
	now := m.currentSettings()

	// The engine is not safe for changes while a request reads it.
	if m.waiting {
		m.settingsPending = true
	} else {
		m.pushSettings()
	}

	// Build notification.
	rerankStatus := "off"
	if m.rerankEnabled && now.rerankModel != "" {
		rerankStatus = now.rerankModel
	}
	roleInfo := ""
	if selectedRole != "(none)" {
		roleInfo = fmt.Sprintf(" • role: %s", selectedRole)
	}
	content := fmt.Sprintf("Settings updated — model: %s • temp: %.1f • repeat penalty: %.2f • max tokens: %d • top-k: %d • reranker: %s%s",
		m.modelName, m.temperature, m.repeatPenalty, m.maxTokens, m.topK, rerankStatus, roleInfo)
	if err := saveChatSettings(m.settingsBase, now); err != nil {
		content += "\n⚠ Not saved for the next chat: " + err.Error()
	}
	m.settingsBase = now
	m.messages = append(m.messages, chatMsg{role: "system", content: content})
	if m.ready {
		m.viewport.SetContent(m.renderMessages())
		m.viewport.GotoBottom()
	}
}

// saveChatSettings writes the values that differ between was and now to
// config.json. The others are left alone: they can come from a flag or be
// gleann's own defaults, and a saved default would never change again.
func saveChatSettings(was, now chatSettings) error {
	if was == now {
		return nil
	}
	return UpdateConfig(func(cfg *OnboardResult) {
		if now.model != was.model {
			cfg.LLMModel = now.model
		}
		if now.systemPrompt != was.systemPrompt {
			cfg.SystemPrompt = now.systemPrompt
			if now.systemPrompt == gleann.DefaultChatConfig().SystemPrompt {
				cfg.SystemPrompt = "" // the built-in prompt is the default
			}
		}
		if now.temperature != was.temperature {
			cfg.Temperature = new(now.temperature)
		}
		if now.repeatPenalty != was.repeatPenalty {
			cfg.RepeatPenalty = now.repeatPenalty
		}
		if now.maxTokens != was.maxTokens {
			cfg.MaxTokens = now.maxTokens
		}
		if now.topK != was.topK {
			cfg.TopK = now.topK
		}
		if now.rerankEnabled != was.rerankEnabled {
			cfg.RerankEnabled = now.rerankEnabled
		}
		turnedOn := now.rerankEnabled && !was.rerankEnabled
		if now.rerankModel != "" && (now.rerankModel != was.rerankModel || turnedOn) {
			cfg.RerankModel = now.rerankModel
		}
	})
}

// ── Settings View ──────────────────────────────────────────────

func (m ChatModel) viewSettings() string {
	var b strings.Builder

	// Title.
	header := "\n" + TitleStyle.Render(" ⚙  LLM Settings ") + "\n\n"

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
		b.WriteString(lipgloss.NewStyle().PaddingLeft(2).Render(inputBox(m.promptInput.View(), ColorAccent)) + "\n")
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
		preview = textcut.Fit(preview, 80)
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
	b.WriteString(infoStyle.Render(info))

	// Help.
	footer := "\n\n" + HelpStyle.Render("  ↑/↓ navigate • ←/→ adjust • enter edit prompt • esc/ctrl+s close")

	// Show the part around the selected setting that fits.
	lines, cur := strings.Split(b.String(), "\n"), 0
	for i, l := range lines {
		if strings.Contains(l, "▸ ") || strings.Contains(l, "(editing — ") {
			cur = i + 2
		}
	}
	return header + fitLines(lines, min(cur, len(lines)-1), m.height, header, footer) + footer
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
