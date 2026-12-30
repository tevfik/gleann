package tui

import (
	"errors"
	"io/fs"
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

func (m OnboardModel) handleMenuKeys(key string) (tea.Model, tea.Cmd) {
	if m.askLeave {
		m.askLeave = false
		switch key {
		case "y", "Y":
			m.buildResult()
			m.done = true
			return m, tea.Quit
		case "n", "N":
			m.cancelled = true
			return m, tea.Quit
		}
		return m, nil // stay in the menu
	}
	switch key {
	case "up", "k":
		for i := m.menuCursor - 1; i >= 0; i-- {
			if !m.menuItemUnused(m.menuItems[i]) {
				m.menuCursor = i
				break
			}
		}
	case "down", "j":
		for i := m.menuCursor + 1; i < len(m.menuItems); i++ {
			if !m.menuItemUnused(m.menuItems[i]) {
				m.menuCursor = i
				break
			}
		}
	case "enter":
		m.fetchErr = ""
		item := m.menuItems[m.menuCursor]
		if m.menuItemUnused(item) {
			return m, nil
		}
		if item.phase == phaseSummary {
			m.buildResult()
			m.done = true
			return m, tea.Quit
		}
		if item.phase == phasePlugins {
			m.buildResult()
			m.openPlugins = true
			m.done = true
			return m, tea.Quit
		}
		if item.phase == phaseSettingsScreen {
			// The settings screen loads the file and saves each change, so
			// what was changed here has to be in the file first.
			m.openSettings = true
			if m.changed() {
				m.buildResult()
			}
			m.done = true
			return m, tea.Quit
		}
		target := item.phase
		if target == phaseEmbHost && m.embProviders[m.embProviderIdx] == "openai" {
			target = phaseEmbOpenAIURL
		}
		if target == phaseLLMHost {
			switch m.llmProviders[m.llmProviderIdx] {
			case "openai":
				target = phaseLLMOpenAIURL
			case "anthropic":
				target = phaseLLMAPIKey
			}
		}
		if target == phaseEmbModel {
			m.returnPhase = phaseMenu // still set when a code or docs model fetch was left with esc
			m.phase = phaseEmbFetching
			return m, m.fetchEmbModels()
		}
		if target == phaseCodeEmbModel || target == phaseDocEmbModel {
			if len(m.embModels) == 0 {
				m.returnPhase = target
				m.phase = phaseEmbFetching
				return m, m.fetchEmbModels()
			}
			if target == phaseCodeEmbModel {
				m.syncCodeEmbModelIdx()
			} else {
				m.syncDocEmbModelIdx()
			}
			m.phase = target
			return m, nil
		}
		if target == phaseLLMModel {
			m.phase = phaseLLMFetching
			return m, m.fetchLLMModels()
		}
		if target == phaseRerankModel {
			if !m.rerankEnabled {
				target = phaseReranker
			} else {
				m.phase = phaseRerankFetching
				return m, m.fetchRerankModels()
			}
		}
		m.phase = target
		m.focusActiveInput()
		return m, nil
	}
	return m, nil
}

// knownOllamaHost is the saved Ollama address, else the default one.
func (m OnboardModel) knownOllamaHost() string {
	if m.existingCfg != nil && m.existingCfg.OllamaHost != "" {
		return m.existingCfg.OllamaHost
	}
	return gleann.DefaultOllamaHost
}

// menuItemUnused reports whether a row of the menu has nothing to set: a
// provider that runs inside gleann has neither an address nor a key.
func (m OnboardModel) menuItemUnused(item settingsItem) bool {
	switch item.phase {
	case phaseEmbHost:
		return m.embIsLocal()
	case phaseLLMHost:
		return m.llmIsLocal()
	}
	return false
}

func (m OnboardModel) handleQuickAdvKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.quickAdvOptionIdx > 0 {
			m.quickAdvOptionIdx--
		}
	case "down", "j":
		if m.quickAdvOptionIdx < len(m.quickAdvOptions)-1 {
			m.quickAdvOptionIdx++
		}
	case "enter":
		if m.quickAdvOptionIdx == 0 {
			m.buildResult()
			// The same server every other command would use: a typed address,
			// then OLLAMA_HOST, then the saved one.
			typed, saved := m.embHostInput.Value(), ""
			if gleann.NormalizeOllamaHost(typed) == gleann.DefaultOllamaHost {
				typed = ""
			}
			if cfg := LoadSavedConfig(); cfg != nil {
				saved = cfg.OllamaHost
			}
			host := gleann.ResolveOllamaHost(typed, saved)
			m.result.OllamaHost = host
			ollamaKey := m.ollamaKeyInput.Value()
			if ollamaReachable(host, ollamaKey) {
				models, err := fetchModels("ollama", host, ollamaKey)
				if err == nil && len(models) > 0 {
					pickBestModels(&m.result, models)
				}
			}
			m.result.Completed = true
			m.done = true
			return m, tea.Quit
		}
		m.phase = phaseEmbProvider
		m.focusActiveInput()
	}
	return m, nil
}

func (m OnboardModel) handleEmbProviderKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.embProviderIdx > 0 {
			m.embProviderIdx--
		}
	case "down", "j":
		if m.embProviderIdx < len(m.embProviders)-1 {
			m.embProviderIdx++
		}
	case "enter":
		if m.menuMode {
			if m.confirmed == nil || m.confirmed.embProviderIdx == m.embProviderIdx {
				m.phase = phaseMenu
				return m, nil
			}
			// Another provider needs its own address and model: the ones of
			// the old provider would be saved with it.
			m.newProvider, m.returnPhase = true, phaseMenu
			m.embModels, m.embAllModels, m.embModelIdx, m.embShowAll = nil, nil, 0, false
		}
		prov := m.embProviders[m.embProviderIdx]
		if prov == "ollama" {
			if m.embHostInput.Value() == "" {
				m.embHostInput.SetValue(m.knownOllamaHost())
			}
			m.phase = phaseEmbHost
			m.focusActiveInput()
			return m, textinput.Blink
		} else if prov == "llamacpp" || prov == "sentence-transformers" || prov == "eif" {
			if prov == "eif" {
				m.embHostInput.SetValue("")
			}
			m.phase = phaseEmbFetching
			return m, m.fetchEmbModels()
		}
		// openai needs the address of the server, then its key
		m.phase = phaseEmbOpenAIURL
		m.focusActiveInput()
		return m, textinput.Blink
	}
	return m, nil
}

func (m OnboardModel) handleLLMProviderKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.llmProviderIdx > 0 {
			m.llmProviderIdx--
		}
	case "down", "j":
		if m.llmProviderIdx < len(m.llmProviders)-1 {
			m.llmProviderIdx++
		}
	case "enter":
		if m.menuMode {
			if m.confirmed == nil || m.confirmed.llmProviderIdx == m.llmProviderIdx {
				m.phase = phaseMenu
				return m, nil
			}
			m.newProvider = true
			m.llmModels, m.llmAllModels, m.llmModelIdx, m.llmShowAll = nil, nil, 0, false
		}
		prov := m.llmProviders[m.llmProviderIdx]
		embProv := m.embProviders[m.embProviderIdx]
		if prov == embProv {
			m.phase = phaseLLMFetching
			return m, m.fetchLLMModels()
		}
		if prov == "ollama" {
			// The embedder is not Ollama (prov == embProv returned above), so
			// its host field has no Ollama address to reuse.
			if m.llmHostInput.Value() == "" {
				m.llmHostInput.SetValue(m.knownOllamaHost())
			}
			m.phase = phaseLLMHost
			m.focusActiveInput()
			return m, textinput.Blink
		} else if prov == "llamacpp" || prov == "eif" {
			if prov == "eif" {
				m.llmHostInput.SetValue("")
			}
			m.phase = phaseLLMFetching
			return m, m.fetchLLMModels()
		}
		m.phase = phaseLLMAPIKey
		if prov == "openai" {
			m.phase = phaseLLMOpenAIURL
		}
		m.focusActiveInput()
		return m, textinput.Blink
	}
	return m, nil
}

func (m OnboardModel) handleA2AKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k", "left", "h":
		if m.a2aOptionIdx > 0 {
			m.a2aOptionIdx--
		}
	case "down", "j", "right", "l":
		if m.a2aOptionIdx < len(m.a2aOptions)-1 {
			m.a2aOptionIdx++
		}
	case "enter":
		m.a2aEnabled = (m.a2aOptionIdx == 1)
		if m.menuMode {
			m.phase = phaseMenu
		} else {
			m.phase = phaseMCP
		}
	}
	return m, nil
}

func (m OnboardModel) handleEmbModelKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "tab":
		m.embShowAll = !m.embShowAll
		m.embModelIdx = 0
		if m.embShowAll {
			m.embModels = m.embAllModels
		} else {
			m.embModels = filterEmbeddingModels(m.embAllModels)
		}
	case "up", "k":
		if m.embModelIdx > 0 {
			m.embModelIdx--
		}
	case "down", "j":
		if m.embModelIdx < len(m.embModels)-1 {
			m.embModelIdx++
		}
	case "enter":
		if len(m.embModels) > 0 && m.embModels[m.embModelIdx].Tag == "custom" {
			m.customHFForWhat = "emb"
			m.phase = phaseCustomHFInput
			m.customHFInput.Focus()
			return m, textinput.Blink
		}
		if m.menuMode {
			m.phase = phaseMenu
		} else {
			m.syncCodeEmbModelIdx()
			m.phase = phaseCodeEmbModel
		}
	}
	return m, nil
}

func (m OnboardModel) handleCodeEmbModelKeys(key string) (tea.Model, tea.Cmd) {
	opts := m.codeModelOptions()
	switch key {
	case "up", "k":
		if m.codeEmbModelIdx > 0 {
			m.codeEmbModelIdx--
		}
	case "down", "j":
		if m.codeEmbModelIdx < len(opts)-1 {
			m.codeEmbModelIdx++
		}
	case "enter":
		if m.codeEmbModelIdx == 0 {
			m.codeEmbeddingModel = ""
		} else if m.codeEmbModelIdx < len(opts) {
			opt := opts[m.codeEmbModelIdx]
			if (m.embProviders[m.embProviderIdx] == "llamacpp" || m.embProviders[m.embProviderIdx] == "eif") && opt.Tag != "" {
				m.codeEmbeddingModel = opt.Tag
			} else {
				m.codeEmbeddingModel = opt.Name
			}
		}
		if m.menuMode {
			m.phase = phaseMenu
		} else {
			m.syncDocEmbModelIdx()
			m.phase = phaseDocEmbModel
		}
	}
	return m, nil
}

func (m OnboardModel) handleDocEmbModelKeys(key string) (tea.Model, tea.Cmd) {
	opts := m.docModelOptions()
	switch key {
	case "up", "k":
		if m.docEmbModelIdx > 0 {
			m.docEmbModelIdx--
		}
	case "down", "j":
		if m.docEmbModelIdx < len(opts)-1 {
			m.docEmbModelIdx++
		}
	case "enter":
		if m.docEmbModelIdx == 0 {
			m.docEmbeddingModel = ""
		} else if m.docEmbModelIdx < len(opts) {
			opt := opts[m.docEmbModelIdx]
			if (m.embProviders[m.embProviderIdx] == "llamacpp" || m.embProviders[m.embProviderIdx] == "eif") && opt.Tag != "" {
				m.docEmbeddingModel = opt.Tag
			} else {
				m.docEmbeddingModel = opt.Name
			}
		}
		if m.menuMode {
			m.phase = phaseMenu
		} else {
			m.phase = phaseLLMProvider
		}
	}
	return m, nil
}

func (m OnboardModel) handleLLMModelKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "tab":
		m.llmShowAll = !m.llmShowAll
		m.llmModelIdx = 0
		if m.llmShowAll {
			m.llmModels = m.llmAllModels
		} else {
			m.llmModels = filterLLMModels(m.llmAllModels)
		}
	case "up", "k":
		if m.llmModelIdx > 0 {
			m.llmModelIdx--
		}
	case "down", "j":
		if m.llmModelIdx < len(m.llmModels)-1 {
			m.llmModelIdx++
		}
	case "enter":
		if len(m.llmModels) > 0 && m.llmModels[m.llmModelIdx].Tag == "custom" {
			m.customHFForWhat = "llm"
			m.phase = phaseCustomHFInput
			m.customHFInput.Focus()
			return m, textinput.Blink
		}
		if m.menuMode {
			m.phase = phaseMenu
		} else {
			m.phase = phaseReranker
		}
	}
	return m, nil
}

func (m OnboardModel) handleRerankerKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.rerankOptionIdx > 0 {
			m.rerankOptionIdx--
		}
	case "down", "j":
		if m.rerankOptionIdx < len(m.rerankOptions)-1 {
			m.rerankOptionIdx++
		}
	case "enter":
		if m.rerankOptionIdx == 1 {
			m.rerankEnabled = true
			m.phase = phaseRerankFetching
			return m, m.fetchRerankModels()
		} else {
			m.rerankEnabled = false
			if m.menuMode {
				m.phase = phaseMenu
				return m, nil
			}
			m.indexDirInput.Focus()
			m.phase = phaseIndexDir
			return m, textinput.Blink
		}
	}
	return m, nil
}

func (m OnboardModel) handleRerankModelKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "tab":
		m.rerankShowAll = !m.rerankShowAll
		if m.rerankShowAll {
			m.rerankModels = m.rerankAllModels
		} else {
			m.rerankModels = filterRerankerModels(m.rerankAllModels)
		}
		m.rerankModelIdx = 0
	case "up", "k":
		if m.rerankModelIdx > 0 {
			m.rerankModelIdx--
		}
	case "down", "j":
		if m.rerankModelIdx < len(m.rerankModels)-1 {
			m.rerankModelIdx++
		}
	case "enter":
		if len(m.rerankModels) > 0 && m.rerankModels[m.rerankModelIdx].Tag == "custom" {
			m.customHFForWhat = "reranker"
			m.phase = phaseCustomHFInput
			m.customHFInput.Focus()
			return m, textinput.Blink
		}
		if m.menuMode {
			m.phase = phaseMenu
			return m, nil
		}
		m.indexDirInput.Focus()
		m.phase = phaseIndexDir
		return m, textinput.Blink
	}
	return m, nil
}

func (m OnboardModel) handleBackendKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.backendOptionIdx > 0 {
			m.backendOptionIdx--
		}
	case "down", "j":
		if m.backendOptionIdx < len(m.backendOptions)-1 {
			m.backendOptionIdx++
		}
	case "enter":
		// If FAISS is not available but selected, prevent advancing in both menu and wizard modes.
		selected := m.selectedBackend()
		if (selected == "faiss" || selected == "faiss-hybrid") && !gleann.IsFaissSupported() {
			m.fetchErr = "FAISS is not supported in this build. Use HNSW or DiskANN."
			return m, nil
		}
		m.fetchErr = ""
		if m.menuMode {
			m.phase = phaseMenu
			return m, nil
		}
		m.phase = phaseA2A
		return m, nil
	}
	return m, nil
}

func (m OnboardModel) handleMCPKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.mcpOptionIdx > 0 {
			m.mcpOptionIdx--
		}
	case "down", "j":
		if m.mcpOptionIdx < len(m.mcpOptions)-1 {
			m.mcpOptionIdx++
		}
	case "enter":
		m.mcpEnabled = m.mcpOptionIdx == 1
		if m.menuMode {
			m.phase = phaseMenu
			return m, nil
		}
		m.phase = phaseServer
		return m, nil
	}
	return m, nil
}

func (m OnboardModel) handleServerKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.serverOptionIdx > 0 {
			m.serverOptionIdx--
		}
	case "down", "j":
		if m.serverOptionIdx < len(m.serverOptions)-1 {
			m.serverOptionIdx++
		}
	case "enter":
		m.serverEnabled = m.serverOptionIdx == 1
		if m.serverEnabled {
			m.phase = phaseServerAddr
			m.focusActiveInput()
			return m, textinput.Blink
		}
		if m.menuMode {
			m.phase = phaseMenu
			return m, nil
		}
		m.phase = phaseSummary
		return m, nil
	}
	return m, nil
}

func (m OnboardModel) handleServerAddrKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "enter":
		addr := strings.TrimSpace(m.serverAddrInput.Value())
		if addr == "" {
			addr = gleann.DefaultServerAddr
		} else if !strings.Contains(addr, ":") {
			addr = ":" + addr
		}
		m.serverAddrInput.SetValue(addr)
		m.serverEnabled = true
		if m.menuMode {
			m.phase = phaseMenu
			return m, nil
		}
		m.phase = phaseSummary
		return m, nil
	}
	return m, nil
}

func (m OnboardModel) handleInstallKeys(key string) (tea.Model, tea.Cmd) {
	if m.askUninstall {
		m.askUninstall = false
		if !saysYes(key) {
			return m, nil // back to the list, nothing chosen
		}
		m.installChosen = m.installOptions[m.installOptionIdx]
		m.buildResult()
		m.done = true
		return m, tea.Quit
	}
	m.fetchErr = ""
	switch key {
	case "up", "k":
		if m.installOptionIdx > 0 {
			m.installOptionIdx--
		}
	case "down", "j":
		if m.installOptionIdx < len(m.installOptions)-1 {
			m.installOptionIdx++
		}
	case "enter":
		if opt := m.installOptions[m.installOptionIdx]; opt.uninstall {
			// A data directory gleann must not delete is reported before
			// anything is removed, as `gleann uninstall --all` does.
			if err := CheckDataDir(DataDir()); opt.uninstallData && err != nil && !errors.Is(err, fs.ErrNotExist) {
				m.fetchErr = "Nothing was removed: " + err.Error()
				return m, nil
			}
			m.askUninstall = true
			return m, nil
		}
		m.installChosen = m.installOptions[m.installOptionIdx]
		if m.menuMode && m.installChosen.path == "" && !m.installChosen.uninstall {
			m.phase = phaseMenu
			return m, nil
		}
		m.buildResult()
		m.done = true
		return m, tea.Quit
	}
	return m, nil
}
