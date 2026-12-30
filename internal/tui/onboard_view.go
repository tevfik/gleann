package tui

import (
	"fmt"
	"strings"

	"github.com/tevfik/gleann/internal/textcut"
	"github.com/tevfik/gleann/pkg/gleann"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// ── View ───────────────────────────────────────────────────────

func (m OnboardModel) View() tea.View {
	if m.cancelled {
		return tea.NewView("\n  " + ErrorBadge.Render("✗ Setup cancelled.") + "\n")
	}

	var b strings.Builder

	b.WriteString(Logo())
	b.WriteString("\n")
	if m.menuMode {
		b.WriteString(TitleStyle.Render(" ⚙  Settings "))
	} else {
		b.WriteString(TitleStyle.Render(" ⚙  Configuration Wizard "))
	}
	b.WriteString("\n")

	// Progress bar (only in wizard mode, not on quick/advanced choice screen).
	if !m.menuMode && m.phase != phaseQuickOrAdv {
		step := m.visibleStep()
		progress := float64(step) / float64(totalVisibleSteps)
		if m.phase == phaseSummary || m.phase == phaseInstall {
			progress = 1.0
		}
		barWidth := 40
		filled := int(progress * float64(barWidth))
		if filled > barWidth {
			filled = barWidth
		}
		bar := lipgloss.NewStyle().Foreground(ColorPrimary).Render(strings.Repeat("█", filled)) +
			lipgloss.NewStyle().Foreground(ColorMuted).Render(strings.Repeat("░", barWidth-filled))
		b.WriteString(fmt.Sprintf("  %s %d/%d\n\n", bar, step, totalVisibleSteps))
	} else {
		b.WriteString("\n")
	}

	switch m.phase {
	case phaseMenu:
		b.WriteString(m.renderSettingsMenu())
		b.WriteString("\n")
		return tea.NewView(b.String())

	case phaseQuickOrAdv:
		b.WriteString(m.renderSelect("Setup Mode",
			"Choose how you'd like to configure gleann.\nQuick Setup finds Ollama and picks models it has — done in seconds.\nAdvanced Setup lets you configure every option manually.",
			m.quickAdvOptions, m.quickAdvOptionIdx,
			[]string{
				"Auto-detect Ollama, pick best models, save & go (recommended)",
				"Full wizard: embedding, LLM, reranker, index, MCP, server, install",
			}))

	case phaseEmbProvider:
		options := m.embProviders
		descriptions := []string{
			"Local models via Ollama (free, private)",
			"An OpenAI-compatible server: your own (llama.cpp, vLLM, ...) or a cloud one",
			"Embedded llama.cpp server (local, isolated)",
		}
		if gleann.IsEIFSupported() {
			descriptions = append(descriptions, "EIF-Runtime (In-process CPU SIMD — zero daemon, GGUF/EIFM)")
		}

		b.WriteString(m.renderSelect("Embedding Provider",
			"Where should gleann compute embeddings?",
			options, m.embProviderIdx,
			descriptions))

	case phaseEmbHost:
		if m.embProviders[m.embProviderIdx] == "llamacpp" || m.embProviders[m.embProviderIdx] == "eif" {
			b.WriteString(m.renderInput("Embed Model Search Path",
				"Optional: Provide an absolute folder to scan for .gguf / .eifm files, or leave blank to search default dirs.",
				&m.embHostInput))
		} else {
			b.WriteString(m.renderInput("Ollama URL",
				"Enter the Ollama server address — models will be fetched automatically",
				&m.embHostInput))
		}

	case phaseEmbOllamaKey:
		b.WriteString(m.renderInput("Ollama API Key (optional)",
			"Only needed if Ollama is behind an auth proxy or hosted — press enter to skip",
			&m.ollamaKeyInput))

	case phaseEmbOpenAIURL, phaseLLMOpenAIURL:
		b.WriteString(m.renderInput("OpenAI-compatible Server URL",
			"The address of your server, for example http://localhost:8080. For OpenAI's cloud enter https://api.openai.com: gleann sends nothing there on its own.",
			&m.openAIURLInput))

	case phaseEmbAPIKey:
		b.WriteString(m.renderInput("OpenAI API Key",
			"The key of that server; leave it empty when it needs none — models will be fetched automatically",
			&m.embKeyInput))

	case phaseEmbFetching:
		b.WriteString(m.renderFetching("Embedding"))

	case phaseEmbModel:
		b.WriteString(m.renderModelSelect("Primary Embedding Model",
			m.embModels, m.embModelIdx, m.embShowAll,
			len(m.embAllModels) != len(m.embModels)))

	case phaseCodeEmbModel:
		b.WriteString(m.renderModelSelect("Code Embedding Model (Optional)",
			m.codeModelOptions(), m.codeEmbModelIdx, false, false))

	case phaseDocEmbModel:
		b.WriteString(m.renderModelSelect("Docs Embedding Model (Optional)",
			m.docModelOptions(), m.docEmbModelIdx, false, false))

	case phaseLLMProvider:
		descs := []string{
			"Local models via Ollama (free, private)",
			"An OpenAI-compatible server: your own (llama.cpp, vLLM, ...) or a cloud one",
			"Anthropic Claude models (cloud)",
			"Embedded llama.cpp server (local, isolated)",
		}
		if gleann.IsEIFSupported() {
			descs = append(descs, "EIF high-performance in-process runtime (local CPU/GPU)")
		}
		b.WriteString(m.renderSelect("LLM Provider",
			"Which LLM for chat / ask?",
			m.llmProviders, m.llmProviderIdx,
			descs))

	case phaseLLMHost:
		prov := m.llmProviders[m.llmProviderIdx]
		if prov == "llamacpp" || prov == "eif" {
			b.WriteString(m.renderInput("LLM Model Search Path",
				"Optional: Provide an absolute folder to scan for .gguf files, or leave blank to search default dirs.",
				&m.llmHostInput))
		} else {
			b.WriteString(m.renderInput(capitalize(prov)+" URL",
				"Enter the service address — models will be fetched automatically",
				&m.llmHostInput))
		}

	case phaseLLMOllamaKey:
		b.WriteString(m.renderInput("Ollama API Key (optional)",
			"Only needed if Ollama is behind an auth proxy or hosted — press enter to skip",
			&m.ollamaKeyInput))

	case phaseLLMAPIKey:
		prov := m.llmProviders[m.llmProviderIdx]
		b.WriteString(m.renderInput(capitalize(prov)+" API Key",
			"Enter your API key — models will be fetched automatically",
			m.llmKeyField()))

	case phaseLLMFetching:
		b.WriteString(m.renderFetching("LLM"))

	case phaseLLMModel:
		b.WriteString(m.renderModelSelect("LLM Model",
			m.llmModels, m.llmModelIdx, m.llmShowAll,
			len(m.llmAllModels) != len(m.llmModels)))

	case phaseReranker:
		b.WriteString(m.renderSelect("Reranker",
			"A cross-encoder re-scores the best candidates before answering. Clearly better on hard and "+
				"multilingual questions (+6 to +9 nDCG@10 on Turkish); ~0.4 s per query with the recommended model.",
			m.rerankOptions, m.rerankOptionIdx,
			[]string{
				"No reranking — faster, uses only embedding + keyword similarity",
				rerankEnableHint(),
			}))

	case phaseRerankFetching:
		b.WriteString(m.renderFetching("Reranker"))

	case phaseRerankModel:
		b.WriteString(m.renderModelSelect("Reranker Model",
			m.rerankModels, m.rerankModelIdx, m.rerankShowAll,
			len(m.rerankAllModels) != len(m.rerankModels)))

	case phaseIndexDir:
		b.WriteString(m.renderInput("Index Directory", "Absolute path to store vector/graph data", &m.indexDirInput))
	case phaseBackend:
		b.WriteString(m.renderSelect("Vector Backend", "Select the vector indexing engine", m.backendOptions, m.backendOptionIdx, nil))
	case phaseA2A:
		b.WriteString(m.renderSelect("Agent-to-Agent (A2A)", "Enable collaborative multi-agent protocol?", m.a2aOptions, m.a2aOptionIdx, nil))
	case phaseMCP:
		b.WriteString(m.renderSelect("MCP Integration", "Enable Model Context Protocol server?", m.mcpOptions, m.mcpOptionIdx, nil))
	case phaseServer:
		b.WriteString(m.renderServerPhase())
	case phaseServerAddr:
		b.WriteString(m.renderInput("REST API Server Address", "Listen address or port (e.g. :8080, :9090, 127.0.0.1:8080)", &m.serverAddrInput))
	case phaseCustomHFInput:
		b.WriteString(m.renderInput("Custom HF Model", "Enter HuggingFace ID (e.g. Qwen/Qwen2.5-Coder-1.5B-Instruct-GGUF)", &m.customHFInput))
	case phaseSummary:
		b.WriteString(m.renderSummary())

	case phaseInstall:
		if m.askUninstall {
			b.WriteString(m.renderUninstallQuestion())
			break
		}
		var labels, descs []string
		for _, o := range m.installOptions {
			labels = append(labels, o.label)
			descs = append(descs, o.desc)
		}
		b.WriteString(m.renderSelect("Install / Uninstall",
			"Install gleann to your PATH, or uninstall a previous installation.\nCLI: gleann install --user | gleann install --system | gleann uninstall [--all]",
			labels, m.installOptionIdx, descs))
	}

	b.WriteString("\n")
	return tea.NewView(b.String())
}

// renderUninstallQuestion says what an uninstall removes and asks first.
func (m OnboardModel) renderUninstallQuestion() string {
	dir := DataDir()
	text := "The gleann binary and the shell completions are removed.\nConfiguration, indexes and memory in " + dir + " are kept."
	if m.installOptions[m.installOptionIdx].uninstallData {
		text = "The gleann binary and the shell completions are removed, and ALL configuration, indexes and memory in " + dir + ".\nThis cannot be undone."
	}
	return ErrorBadge.Render("  Uninstall gleann?") + "\n\n" +
		wrapText(text, m.width, "  ") + "\n\n" +
		LabelStyle.Render("  Uninstall? [y/N]") + "\n" +
		HelpStyle.Render("  y uninstall • any other key goes back")
}

func (m OnboardModel) renderSettingsMenu() string {
	var b strings.Builder

	b.WriteString(SubtitleStyle.Render("  Select a setting to modify, or save & exit."))
	b.WriteString("\n\n")

	// Compute current values for display.
	values := m.settingsMenuValues()

	labelW := 22
	maxValW := 30
	for i, item := range m.menuItems {
		val := ""
		if i < len(values) {
			val = values[i]
		}
		// Sanitize: no newlines, truncate long values.
		val = strings.ReplaceAll(val, "\n", " ")
		val = textcut.Fit(val, maxValW)

		label := lipgloss.NewStyle().Width(labelW).Render(item.label)
		valStyle := lipgloss.NewStyle().Foreground(ColorMuted)

		if i == m.menuCursor {
			b.WriteString("  " + SelectedDot.String())
			b.WriteString(ActiveItemStyle.Render(label))
			if val != "" {
				b.WriteString(valStyle.Foreground(ColorSecondary).Render(val))
			}
		} else {
			b.WriteString("  " + UnselectedDot.String())
			b.WriteString(NormalItemStyle.Render(label))
			if val != "" {
				b.WriteString(valStyle.Render(val))
			}
		}
		b.WriteString("\n")
	}

	b.WriteString("\n")
	if m.askLeave {
		b.WriteString(LabelStyle.Render("  Your changes are not saved. Save them? [y/n]"))
		b.WriteString("\n")
		b.WriteString(HelpStyle.Render("  y save and leave • n leave without saving • any other key stays here"))
		return b.String()
	}
	b.WriteString(HelpStyle.Render("  ↑/↓ select • enter edit • esc quit"))
	return b.String()
}

// connectionLabel is the Host/Key value of a provider: its address, with a mark
// when a key is set, or the masked key of a provider that has no address.
func (m OnboardModel) connectionLabel(prov, ollamaHost string) string {
	address, key := ollamaHost, m.ollamaKeyInput.Value()
	switch prov {
	case "llamacpp", "eif":
		return "(none needed)"
	case "openai":
		address, key = m.openAIEndpointLabel(), m.embKeyInput.Value()
	case "anthropic":
		if m.llmKeyInput.Value() == "" {
			return "(no key)"
		}
		return gleann.MaskSecret(m.llmKeyInput.Value())
	}
	if key != "" {
		return "(key) " + address
	}
	return address
}

// openAIEndpointLabel is the address of the OpenAI-compatible server in use.
func (m OnboardModel) openAIEndpointLabel() string {
	if u := m.openAIBaseURL(); u != "" {
		return u
	}
	if u := gleann.ResolveOpenAIBaseURL(""); u != "" { // OPENAI_BASE_URL
		return u
	}
	return "(no address)"
}

// chosenModelNames are the names to show for the models that would be saved.
func (m OnboardModel) chosenModelNames() (emb, llm string) {
	emb, llm = m.primaryEmbModel(), m.primaryLLMModel()
	if m.embModelIdx < len(m.embModels) {
		emb = m.embModels[m.embModelIdx].Name // a list entry's name reads better than its path
	}
	if m.llmModelIdx < len(m.llmModels) {
		llm = m.llmModels[m.llmModelIdx].Name
	}
	return emb, llm
}

func (m OnboardModel) settingsMenuValues() []string {
	cfg := m.existingCfg
	if cfg == nil {
		cfg = &OnboardResult{}
	}

	embProv := m.embProviders[m.embProviderIdx]
	llmProv := m.llmProviders[m.llmProviderIdx]

	embModel, llmModel := m.chosenModelNames()

	embHostOrKey := m.connectionLabel(embProv, m.embHostInput.Value())
	llmHostOrKey := m.connectionLabel(llmProv, m.llmHostInput.Value())

	reranker := "disabled"
	if m.rerankEnabled {
		reranker = "enabled"
	}

	rerankModel := ""
	if m.rerankEnabled {
		if len(m.rerankModels) > 0 && m.rerankModelIdx < len(m.rerankModels) {
			rerankModel = m.rerankModels[m.rerankModelIdx].Name
		} else if cfg.RerankModel != "" {
			rerankModel = cfg.RerankModel
		} else {
			rerankModel = "(select model)"
		}
	} else {
		rerankModel = "—"
	}

	indexDir := m.indexDirInput.Value()

	mcpStatus := "disabled"
	if m.mcpEnabled {
		mcpStatus = "enabled"
	}

	backend := m.selectedBackend()

	a2aStatus := "disabled"
	if m.a2aEnabled {
		a2aStatus = "enabled"
	}

	serverStatus := "disabled"
	if m.serverEnabled {
		serverStatus = m.serverAddrInput.Value()
	}

	codeModel := m.codeEmbeddingModel
	if codeModel == "" {
		codeModel = "(use primary)"
	}
	docModel := m.docEmbeddingModel
	if docModel == "" {
		docModel = "(use primary)"
	}

	return []string{
		"",           // All Settings
		embProv,      // Embedding Provider
		embHostOrKey, // Embedding Host / API Key
		embModel,     // Embedding Model
		codeModel,    // Code Embedding Model
		docModel,     // Docs Embedding Model
		llmProv,      // LLM Provider
		llmHostOrKey, // LLM Host / API Key
		llmModel,     // LLM Model
		reranker,     // Reranker
		rerankModel,  // Reranker Model
		indexDir,     // Index Directory
		backend,      // Vector Backend
		a2aStatus,    // Agent-to-Agent (A2A)
		mcpStatus,    // MCP Server
		serverStatus, // REST API Server
		"",           // Install / Uninstall (no current value)
		"🔌",          // Manage Plugins
		"",           // Save & Exit
	}
}

// visibleStep returns the current "user-visible" step number.
func (m OnboardModel) visibleStep() int {
	switch m.phase {
	case phaseEmbProvider:
		return 1
	case phaseEmbHost, phaseEmbOllamaKey, phaseEmbOpenAIURL, phaseEmbAPIKey:
		return 2
	case phaseEmbFetching:
		return 2
	case phaseEmbModel:
		return 3
	case phaseCodeEmbModel:
		return 4
	case phaseDocEmbModel:
		return 5
	case phaseLLMProvider:
		return 6
	case phaseLLMHost, phaseLLMOllamaKey, phaseLLMOpenAIURL, phaseLLMAPIKey:
		return 7
	case phaseLLMFetching:
		return 7
	case phaseLLMModel:
		return 8
	case phaseReranker:
		return 9
	case phaseRerankFetching:
		return 9
	case phaseRerankModel:
		return 10
	case phaseIndexDir:
		return 11
	case phaseBackend:
		return 12
	case phaseA2A:
		return 13
	case phaseMCP:
		return 14
	case phaseServer, phaseServerAddr:
		return 15
	case phaseCustomHFInput:
		return m.customHFStepNum()
	case phaseSummary:
		return 16
	case phaseInstall:
		return 17
	}
	return 1
}

// ── Render helpers ─────────────────────────────────────────────

// stepTitle is the heading of a step: in the wizard with the number the
// progress bar shows, in the settings menu without one.
func (m OnboardModel) stepTitle(title string) string {
	if m.menuMode || m.phase == phaseQuickOrAdv {
		return "  " + title
	}
	return fmt.Sprintf("  %d. %s", m.visibleStep(), title)
}

func (m OnboardModel) renderSelect(title, desc string, options []string, cursor int, descriptions []string) string {
	var b strings.Builder
	b.WriteString(LabelStyle.Render(m.stepTitle(title)))
	b.WriteString("\n")
	b.WriteString(SubtitleStyle.Render(wrapText(desc, m.width, "     ")))
	b.WriteString("\n\n")

	for i, opt := range options {
		if i == cursor {
			b.WriteString("  " + SelectedDot.String())
			b.WriteString(ActiveItemStyle.Render(opt))
			if i < len(descriptions) {
				b.WriteString("\n")
				b.WriteString(ActiveDescStyle.Render(wrapText(descriptions[i], m.width-2, "    ")))
			}
		} else {
			b.WriteString("  " + UnselectedDot.String())
			b.WriteString(NormalItemStyle.Render(opt))
		}
		b.WriteString("\n")
	}
	if m.fetchErr != "" {
		b.WriteString("\n")
		b.WriteString(ErrorBadge.Render(wrapText("⚠ "+m.fetchErr, m.width, "  ")))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	b.WriteString(HelpStyle.Render("  ↑/↓ select • enter confirm • esc back"))
	return b.String()
}

func (m OnboardModel) renderInput(title, desc string, input *textinput.Model) string {
	var b strings.Builder
	b.WriteString(LabelStyle.Render(m.stepTitle(title)))
	b.WriteString("\n")
	b.WriteString(SubtitleStyle.Render(wrapText(desc, m.width, "     ")))
	b.WriteString("\n\n")
	b.WriteString(FocusedInputStyle.MarginLeft(2).Render(input.View()))
	b.WriteString("\n\n")
	if m.fetchErr != "" {
		b.WriteString(ErrorBadge.Render(wrapText("⚠ "+m.fetchErr, m.width, "  ")))
		b.WriteString("\n")
	}
	b.WriteString(HelpStyle.Render("  enter confirm • esc back"))
	return b.String()
}

func (m OnboardModel) renderFetching(kind string) string {
	var b strings.Builder
	b.WriteString(LabelStyle.Render(fmt.Sprintf("  %s Models", kind)))
	b.WriteString("\n\n")
	b.WriteString("  " + m.spinner.View())
	b.WriteString(lipgloss.NewStyle().Foreground(ColorSecondary).Render(
		fmt.Sprintf(" Connecting & fetching available %s models...", strings.ToLower(kind))))
	b.WriteString("\n")
	if m.fetchErr != "" {
		b.WriteString("\n")
		b.WriteString(ErrorBadge.Render("  ✗ " + m.fetchErr))
		b.WriteString("\n")
		b.WriteString(HelpStyle.Render("  Showing fallback defaults"))
	}
	return b.String()
}

func (m OnboardModel) renderModelSelect(title string, models []ModelInfo, cursor int, showAll, hasFiltered bool) string {
	var b strings.Builder
	b.WriteString(LabelStyle.Render(m.stepTitle(title)))
	b.WriteString("\n")

	if m.fetchErr != "" {
		errorMsg := "     ⚠ Could not list the service's models — pick a suggestion or enter the name under Custom…"
		if strings.Contains(m.fetchErr, ".gguf") {
			errorMsg = "     ⚠ No local .gguf models found — please download one to ~/.gleann/models"
		}
		b.WriteString(lipgloss.NewStyle().Foreground(ColorError).Italic(true).Render(errorMsg))
		b.WriteString("\n")
	} else {
		count := fmt.Sprintf("     %d models found", len(models))
		if hasFiltered && !showAll {
			count += " (filtered, tab to show all)"
		} else if hasFiltered && showAll {
			count += " (all, tab to filter)"
		}
		b.WriteString(SubtitleStyle.Render(count))
		b.WriteString("\n")
	}
	b.WriteString("\n")

	// Show max ~15 models at a time with scrolling.
	maxVisible := 15
	if m.height > 0 {
		maxVisible = m.height - 16
		if maxVisible < 5 {
			maxVisible = 5
		}
	}

	start := 0
	if cursor >= maxVisible {
		start = cursor - maxVisible + 1
	}
	end := start + maxVisible
	if end > len(models) {
		end = len(models)
	}

	if start > 0 {
		b.WriteString(lipgloss.NewStyle().Foreground(ColorMuted).Render("     ↑ more"))
		b.WriteString("\n")
	}

	for i := start; i < end; i++ {
		mdl := models[i]
		name := mdl.Name
		detail := ""
		if mdl.Size != "" {
			detail += " " + lipgloss.NewStyle().Foreground(ColorMuted).Render(mdl.Size)
		}
		if mdl.Tag != "" {
			detail += " " + lipgloss.NewStyle().Foreground(ColorDimFg).Render(mdl.Tag)
		}

		if i == cursor && !(m.onCustom && m.modelInputPhase == m.phase) {
			b.WriteString("  " + SelectedDot.String())
			b.WriteString(ActiveItemStyle.Render(name))
			b.WriteString(detail)
		} else {
			b.WriteString("  " + UnselectedDot.String())
			b.WriteString(NormalItemStyle.Render(name))
			b.WriteString(detail)
		}
		b.WriteString("\n")
	}

	if end < len(models) {
		b.WriteString(lipgloss.NewStyle().Foreground(ColorMuted).Render("     ↓ more"))
		b.WriteString("\n")
	}

	b.WriteString("\n")
	onCustom := m.onCustom && m.modelInputPhase == m.phase
	if onCustom {
		b.WriteString("  " + SelectedDot.String() + ActiveItemStyle.Render("Custom…") + "  " + m.modelInput.View() + "\n")
	} else {
		b.WriteString("  " + UnselectedDot.String() + NormalItemStyle.Render("Custom…") + "\n")
	}
	b.WriteString("\n")
	help := "  ↑/↓ select • enter confirm • esc back"
	if onCustom {
		help = "  type the model name • enter use it • ↑ back to the list • esc back"
	}
	if hasFiltered {
		help += " • tab toggle filter"
	}
	b.WriteString(HelpStyle.Render(help))
	return b.String()
}

func (m OnboardModel) renderSummary() string {
	var b strings.Builder

	// Build the result temporarily to display.
	embModel, llmModel := m.chosenModelNames()

	b.WriteString(SuccessBadge.Render("  ✓ Configuration Summary"))
	b.WriteString("\n\n")

	type row struct{ label, value string }
	rows := []row{
		{"Embedding Provider", m.embProviders[m.embProviderIdx]},
		{"Embedding Model", embModel},
	}
	if m.codeEmbeddingModel != "" {
		rows = append(rows, row{"Code Embedding", m.codeEmbeddingModel})
	}
	if m.docEmbeddingModel != "" {
		rows = append(rows, row{"Docs Embedding", m.docEmbeddingModel})
	}
	if m.embProviders[m.embProviderIdx] == "ollama" {
		rows = append(rows, row{"Ollama Host", m.embHostInput.Value()})
	} else if m.embProviders[m.embProviderIdx] == "eif" {
		rows = append(rows, row{"EIF Engine", "In-Process (C99 SIMD / GGUF)"})
	} else if m.embProviders[m.embProviderIdx] == "llamacpp" {
		rows = append(rows, row{"Llama Engine", "Embedded llama-server"})
	} else {
		key := "(none)"
		if k := m.embKeyInput.Value(); k != "" {
			key = gleann.MaskSecret(k)
		}
		rows = append(rows, row{"API Key", key})
	}
	if m.embProviders[m.embProviderIdx] == "openai" || m.llmProviders[m.llmProviderIdx] == "openai" {
		rows = append(rows, row{"OpenAI-compatible URL", m.openAIEndpointLabel()})
	}
	rows = append(rows,
		row{"LLM Provider", m.llmProviders[m.llmProviderIdx]},
		row{"LLM Model", llmModel},
	)
	if m.embProviders[m.embProviderIdx] == "ollama" || m.llmProviders[m.llmProviderIdx] == "ollama" {
		ollamaKey := "(none)"
		if k := m.ollamaKeyInput.Value(); k != "" {
			ollamaKey = gleann.MaskSecret(k)
		}
		rows = append(rows, row{"Ollama API Key", ollamaKey})
	}
	if m.rerankEnabled {
		rerankModel := "(no model selected)"
		if len(m.rerankModels) > 0 && m.rerankModelIdx < len(m.rerankModels) {
			rerankModel = m.rerankModels[m.rerankModelIdx].Name
		}
		rows = append(rows, row{"Reranker", rerankModel})
	} else {
		rows = append(rows, row{"Reranker", "disabled"})
	}
	rows = append(rows,
		row{"Index Directory", m.indexDirInput.Value()},
		row{"Vector Backend", m.selectedBackend()},
	)
	if m.a2aEnabled {
		rows = append(rows, row{"Agent-to-Agent (A2A)", "enabled"})
	} else {
		rows = append(rows, row{"Agent-to-Agent (A2A)", "disabled"})
	}
	if m.mcpEnabled {
		rows = append(rows, row{"MCP Server", "enabled"})
	} else {
		rows = append(rows, row{"MCP Server", "disabled"})
	}
	if m.serverEnabled {
		rows = append(rows, row{"REST API Server", m.serverAddrInput.Value()})
	} else {
		rows = append(rows, row{"REST API Server", "disabled"})
	}

	width := defaultWidth
	if m.width > 0 {
		width = min(m.width, defaultWidth)
	}
	box := BoxStyle.Width(width - 2)
	var lines []string
	for _, r := range rows {
		label := lipgloss.NewStyle().Foreground(ColorAccent).Width(24).Render(r.label)
		value := lipgloss.NewStyle().Foreground(ColorFg).Width(max(width-34, 10)).Render(r.value) // wraps under itself
		lines = append(lines, lipgloss.JoinHorizontal(lipgloss.Top, "  "+label, value))
	}

	b.WriteString(box.Render(strings.Join(lines, "\n")))
	b.WriteString("\n\n")
	b.WriteString(HelpStyle.Render("  enter save & continue • esc back"))
	return b.String()
}

// ── Utilities ──────────────────────────────────────────────────

func (m OnboardModel) customHFStepNum() int {
	if m.customHFForWhat == "emb" {
		return 3
	} else if m.customHFForWhat == "llm" {
		return 8
	}
	return 10
}

func (m OnboardModel) renderServerPhase() string {
	return m.renderSelect("REST API Server",
		"Enable the REST API server for programmatic access.\nRun with: gleann serve --addr "+m.serverAddrInput.Value(),
		m.serverOptions, m.serverOptionIdx,
		[]string{
			"Don't enable — you can start manually with 'gleann serve'",
			"Save server preference and default listen address",
		})
}

// capitalize returns s with the first letter upper-cased.
func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
