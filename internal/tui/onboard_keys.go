package tui

import (
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

func (m OnboardModel) handleMenuKeys(key string) (tea.Model, tea.Cmd) {
	switch key {
	case "up", "k":
		if m.menuCursor > 0 {
			m.menuCursor--
		}
	case "down", "j":
		if m.menuCursor < len(m.menuItems)-1 {
			m.menuCursor++
		}
	case "enter":
		item := m.menuItems[m.menuCursor]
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
			m.openSettings = true // nothing to save: the settings screen saves each change
			m.done = true
			return m, tea.Quit
		}
		target := item.phase
		if target == phaseEmbHost {
			if m.embProviders[m.embProviderIdx] == "native" {
				return m, nil
			} else if m.embProviders[m.embProviderIdx] == "openai" {
				target = phaseEmbAPIKey
			}
		}
		if target == phaseLLMHost {
			prov := m.llmProviders[m.llmProviderIdx]
			if prov == "llamacpp" || prov == "eif" {
				return m, nil
			}
			if prov == "openai" || prov == "anthropic" {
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
			host := m.embHostInput.Value()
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
			m.phase = phaseMenu
			return m, nil
		}
		prov := m.embProviders[m.embProviderIdx]
		if prov == "ollama" {
			if m.embHostInput.Value() == "" {
				m.embHostInput.SetValue(gleann.DefaultOllamaHost)
			}
			m.embHostInput.Focus()
			m.phase = phaseEmbHost
			return m, textinput.Blink
		} else if prov == "llamacpp" || prov == "native" || prov == "sentence-transformers" || prov == "eif" {
			if prov == "eif" || prov == "native" {
				m.embHostInput.SetValue("")
			}
			m.phase = phaseEmbFetching
			return m, m.fetchEmbModels()
		}
		// openai and other providers need API key
		m.embKeyInput.Focus()
		m.phase = phaseEmbAPIKey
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
			m.phase = phaseMenu
			return m, nil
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
				m.llmHostInput.SetValue(gleann.DefaultOllamaHost)
			}
			m.llmHostInput.Focus()
			m.phase = phaseLLMHost
			return m, textinput.Blink
		} else if prov == "llamacpp" || prov == "eif" {
			if prov == "eif" {
				m.llmHostInput.SetValue("")
			}
			m.phase = phaseLLMFetching
			return m, m.fetchLLMModels()
		}
		m.llmKeyField().Focus()
		m.phase = phaseLLMAPIKey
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
