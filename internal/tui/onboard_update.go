package tui

import (
	"strings"

	"github.com/tevfik/gleann/internal/autosetup"
	"github.com/tevfik/gleann/internal/modelcatalog"
	"github.com/tevfik/gleann/pkg/gleann"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

func (m OnboardModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case modelsFetchedMsg:
		if msg.fetchID != m.fetchID {
			return m, nil
		}
		if msg.err != nil {
			m.fetchErr = msg.err.Error()
			// Allow retry or manual entry, advance with fallback defaults.
			if msg.forReranker {
				m.rerankEnabled = false
				if gleann.EIFRerankAvailable() {
					// The built-in reranker needs no server: offer its models.
					m.fetchErr = "Could not list the provider's reranker models; the built-in ones below need no server"
					m.rerankAllModels = withRerankCatalog(nil)
					m.rerankModels = m.rerankAllModels
					m.rerankModels, m.rerankModelIdx = selectModel(m.rerankModels, m.currentRerankModel(), false)
					m.rerankEnabled = true
					m.phase = phaseRerankModel
				} else if m.embProviders[m.embProviderIdx] == "llamacpp" {
					m.fetchErr = "No local .gguf models found. Select one to download to ~/.gleann/models"
					m.rerankAllModels = catalogOptions(modelcatalog.Reranker, false, nil)
					m.rerankModels = m.rerankAllModels
					m.rerankEnabled = true
					m.phase = phaseRerankModel
				} else {
					// Let the user name one rather than silently turning reranking off.
					m.fetchErr = "Could not list reranker models"
					m.rerankAllModels = []ModelInfo{{Name: "bge-reranker-v2-m3"}, {Name: "jina-reranker-v2-base-multilingual"}}
					m.rerankModels = m.rerankAllModels
					m.rerankModels, m.rerankModelIdx = selectModel(m.rerankModels, m.currentRerankModel(), false)
					m.rerankEnabled = true
					m.phase = phaseRerankModel
				}
			} else if msg.forLLM {
				if m.llmProviders[m.llmProviderIdx] == "llamacpp" || m.llmProviders[m.llmProviderIdx] == "eif" {
					m.fetchErr = "No local .gguf models found. Select one to download to ~/.gleann/models"
					m.llmModels = append(catalogOptions(modelcatalog.LLM, m.llmProviders[m.llmProviderIdx] == "eif", nil),
						ModelInfo{Name: "(Custom) Enter HF Repo...", Tag: "custom"})
				} else {
					m.llmModels = []ModelInfo{{Name: autosetup.DefaultLLMModel}, {Name: "phi-4:14b"}, {Name: "qwen2.5:32b"}}
				}
				m.llmAllModels = m.llmModels
				m.llmModels, m.llmModelIdx = selectModel(m.llmModels, m.currentLLMModel(), m.llmIsLocal())
				m.llmAllModels = m.llmModels
				m.phase = phaseLLMModel
			} else {
				if m.embProviders[m.embProviderIdx] == "llamacpp" {
					m.fetchErr = "No local .gguf models found. Select one to download to ~/.gleann/models"
					m.embModels = append(catalogOptions(modelcatalog.Embedding, false, nil),
						ModelInfo{Name: "(Custom) Enter HF Repo...", Tag: "custom"})
				} else if m.embProviders[m.embProviderIdx] == "eif" {
					m.fetchErr = "No local models found. Add a BERT model (.gguf / .eifm) to ~/.gleann/models"
					m.embModels = append(catalogOptions(modelcatalog.Embedding, true, nil),
						ModelInfo{Name: "(Custom) Enter model path...", Tag: "custom"})
				} else {
					m.embModels = []ModelInfo{{Name: "bge-m3"}, {Name: "nomic-embed-text"}, {Name: "text-embedding-3-small"}}
				}
				m.embModels, m.embModelIdx = selectModel(m.embModels, m.currentEmbModel(), m.embIsLocal())
				m.embAllModels = m.embModels
				m.showEmbModels()
			}
			return m, nil
		}
		m.fetchErr = ""
		if msg.forReranker {
			m.rerankAllModels = withRerankCatalog(msg.models)
			m.rerankModels = withRerankCatalog(filterRerankerModels(msg.models))
			if len(m.rerankModels) == 0 {
				m.rerankOptionIdx = 0
				if m.embProviders[m.embProviderIdx] == "llamacpp" {
					m.fetchErr = "No local .gguf models found. Select one to download to ~/.gleann/models"
					m.rerankAllModels = catalogOptions(modelcatalog.Reranker, false, nil)
					m.rerankModels = m.rerankAllModels
					m.rerankModelIdx = 0
					m.phase = phaseRerankModel
				} else {
					// None looks like a reranker: show everything and let the
					// user pick or type one (e.g. ollama pull bge-reranker-v2-m3).
					m.rerankModels = m.rerankAllModels
					m.rerankShowAll = true
					m.rerankModels, m.rerankModelIdx = selectModel(m.rerankModels, m.currentRerankModel(), false)
					m.phase = phaseRerankModel
				}
			} else {
				m.rerankModels, m.rerankModelIdx = selectModel(m.rerankModels, m.currentRerankModel(), false)
				m.phase = phaseRerankModel
			}
		} else if msg.forLLM {
			m.llmAllModels = msg.models
			if m.llmProviders[m.llmProviderIdx] == "eif" || m.llmProviders[m.llmProviderIdx] == "llamacpp" {
				m.llmModels = withCatalog(msg.models, modelcatalog.LLM, m.llmProviders[m.llmProviderIdx] == "eif")
				m.llmAllModels = m.llmModels
				m.llmShowAll = true
			} else {
				m.llmModels = filterLLMModels(msg.models)
			}
			m.llmModels, m.llmModelIdx = selectModel(m.llmModels, m.currentLLMModel(), m.llmIsLocal())
			m.phase = phaseLLMModel
		} else {
			m.embAllModels = msg.models
			if m.embProviders[m.embProviderIdx] == "eif" || m.embProviders[m.embProviderIdx] == "llamacpp" {
				m.embModels = withCatalog(msg.models, modelcatalog.Embedding, m.embProviders[m.embProviderIdx] == "eif")
				m.embAllModels = m.embModels
				m.embShowAll = true
			} else {
				m.embModels = filterEmbeddingModels(msg.models)
			}
			m.embModels, m.embModelIdx = selectModel(m.embModels, m.currentEmbModel(), m.embIsLocal())
			m.showEmbModels()
		}
		return m, nil

	case tea.KeyPressMsg:
		next, cmd := m.handleKey(msg)
		// The custom-model input belongs to the model list that opened it.
		// The steps after a change of the provider belong to that change: esc
		// in any of them brings the old provider back.
		if nm, ok := next.(OnboardModel); ok && nm.menuMode && nm.phase != m.phase && nm.phase != phaseCustomHFInput {
			if nm.newProvider && nm.phase != phaseMenu {
				return nm, cmd
			}
			nm.newProvider = false
			nm.confirmed = nm.snapshot()
			return nm, cmd
		}
		return next, cmd
	}

	// Pass through to active text input.
	return m.updateActiveInput(msg)
}

// showEmbModels opens the step that asked for the embedding models: the code
// or docs model when returnPhase names it, the embedding model otherwise.
func (m *OnboardModel) showEmbModels() {
	m.phase = phaseEmbModel
	switch m.returnPhase {
	case phaseCodeEmbModel:
		m.phase = phaseCodeEmbModel
		m.syncCodeEmbModelIdx()
	case phaseDocEmbModel:
		m.phase = phaseDocEmbModel
		m.syncDocEmbModelIdx()
	}
	m.returnPhase = phaseMenu
}

// snapshot copies the model for discardStep. Text inputs edit their value in
// place, so the copy gets values of its own.
func (m OnboardModel) snapshot() *OnboardModel {
	m.confirmed = nil
	for _, in := range []*textinput.Model{
		&m.embHostInput, &m.embKeyInput, &m.llmHostInput, &m.llmKeyInput, &m.ollamaKeyInput, &m.openAIURLInput,
		&m.indexDirInput, &m.serverAddrInput, &m.customHFInput, &m.modelInput,
	} {
		in.SetValue(in.Value())
	}
	return &m
}

// discardStep undoes what the open menu step changed without enter: the
// cursors and inputs are what "Save & Exit" stores.
func (m OnboardModel) discardStep() OnboardModel {
	if m.confirmed == nil {
		return m
	}
	back := *m.confirmed
	back.width, back.height, back.spinner = m.width, m.height, m.spinner
	back.fetchID = m.fetchID
	return back
}

func (m OnboardModel) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	// Global.
	if key == "ctrl+c" {
		m.cancelled = true
		return m, tea.Quit
	}
	if m.askUninstall {
		return m.handleInstallKeys(key) // esc answers the question
	}
	if m.askLeave {
		return m.handleMenuKeys(key)
	}
	if key == "esc" {
		m.fetchID++
		// In menu mode, esc from a sub-phase returns to menu.
		if m.menuMode && m.phase != phaseMenu {
			m = m.discardStep()
			m.phase = phaseMenu
			m.fetchErr = ""
			m.focusActiveInput()
			return m, nil
		}
		// In menu mode at the menu, esc cancels.
		if m.menuMode && m.phase == phaseMenu {
			if m.changed() {
				m.askLeave = true
				return m, nil
			}
			m.cancelled = true
			return m, tea.Quit
		}
		// Go back one phase or cancel.
		prev := m.prevPhase()
		if prev < 0 {
			m.cancelled = true
			return m, tea.Quit
		}
		m.phase = wizardPhase(prev)
		m.fetchErr = ""
		m.focusActiveInput()
		return m, nil
	}

	if isModelSelectPhase(m.phase) {
		mm, cmd, handled := m.handleModelInputKey(msg)
		if handled {
			return mm, cmd
		}
		m = mm // a typed name may now be the selected entry
	}

	switch m.phase {

	// ── Settings Menu ──
	case phaseMenu:
		return m.handleMenuKeys(key)

	// ── Quick vs Advanced Setup ──
	case phaseQuickOrAdv:
		return m.handleQuickAdvKeys(key)

	// ── Embedding provider select ──
	case phaseEmbProvider:
		return m.handleEmbProviderKeys(key)

	// ── LLM provider select ──
	case phaseLLMProvider:
		return m.handleLLMProviderKeys(key)

	// ── Text inputs ──
	case phaseEmbHost:
		if key == "enter" {
			val := m.embHostInput.Value()
			if val != "" && m.embProviders[m.embProviderIdx] == "ollama" {
				val = gleann.NormalizeOllamaHost(val)
				m.embHostInput.SetValue(val)
				if m.llmProviders[m.llmProviderIdx] == "ollama" {
					m.llmHostInput.SetValue(val)
				}
			}
			if m.embProviders[m.embProviderIdx] == "ollama" {
				// Next: optional API key for Ollama behind an auth proxy.
				m.phase = phaseEmbOllamaKey
				m.focusActiveInput()
				return m, textinput.Blink
			}
			return m.leaveConnection(phaseEmbFetching)
		}
	case phaseEmbOpenAIURL, phaseLLMOpenAIURL:
		if key == "enter" {
			if m.fetchErr = m.openAIURLProblem(); m.fetchErr != "" {
				return m, nil
			}
			m.openAIURLInput.SetValue(strings.TrimSpace(m.openAIURLInput.Value()))
			if m.phase == phaseEmbOpenAIURL {
				m.phase = phaseEmbAPIKey
			} else {
				m.phase = phaseLLMAPIKey
			}
			m.focusActiveInput()
			return m, textinput.Blink
		}
	case phaseEmbOllamaKey:
		if key == "enter" {
			// Empty is fine — the key is optional.
			m.ollamaKeyInput.SetValue(strings.TrimSpace(m.ollamaKeyInput.Value()))
			return m.leaveConnection(phaseEmbFetching)
		}
	case phaseEmbAPIKey:
		if key == "enter" {
			return m.leaveConnection(phaseEmbFetching)
		}
	case phaseLLMHost:
		if key == "enter" {
			val := m.llmHostInput.Value()
			if val != "" && m.llmProviders[m.llmProviderIdx] == "ollama" {
				val = gleann.NormalizeOllamaHost(val)
				m.llmHostInput.SetValue(val)
				if m.embProviders[m.embProviderIdx] == "ollama" {
					m.embHostInput.SetValue(val)
				}
			}
			if m.llmProviders[m.llmProviderIdx] == "ollama" {
				// Next: optional API key (shared with the embedding Ollama step,
				// so it is prefilled when already entered there).
				m.phase = phaseLLMOllamaKey
				m.focusActiveInput()
				return m, textinput.Blink
			}
			return m.leaveConnection(phaseLLMFetching)
		}
	case phaseLLMOllamaKey:
		if key == "enter" {
			m.ollamaKeyInput.SetValue(strings.TrimSpace(m.ollamaKeyInput.Value()))
			return m.leaveConnection(phaseLLMFetching)
		}
	case phaseLLMAPIKey:
		if key == "enter" {
			return m.leaveConnection(phaseLLMFetching)
		}

	// ── Embedding model select ──
	case phaseEmbModel:
		return m.handleEmbModelKeys(key)

	// ── Code embedding model select ──
	case phaseCodeEmbModel:
		return m.handleCodeEmbModelKeys(key)

	// ── Docs embedding model select ──
	case phaseDocEmbModel:
		return m.handleDocEmbModelKeys(key)

	// ── LLM model select ──
	case phaseLLMModel:
		return m.handleLLMModelKeys(key)

	// ── Reranker toggle ──
	case phaseReranker:
		return m.handleRerankerKeys(key)

	// ── Reranker model select ──
	case phaseRerankModel:
		return m.handleRerankModelKeys(key)

	// ── Index dir ──
	case phaseIndexDir:
		if key == "enter" {
			if m.menuMode {
				m.phase = phaseMenu
				return m, nil
			}
			m.phase = phaseBackend
			return m, nil
		}

	// ── Backend selector ──
	case phaseBackend:
		return m.handleBackendKeys(key)

	case phaseA2A:
		return m.handleA2AKeys(key)

	case phaseCustomHFInput:
		if key == "enter" {
			repo := strings.TrimSpace(m.customHFInput.Value())
			if repo == "" {
				return m, nil // nothing to use yet
			}
			if m.customHFForWhat == "emb" {
				m.embModels[m.embModelIdx] = ModelInfo{Name: repo, Tag: repo}
				if m.menuMode {
					m.phase = phaseMenu
				} else {
					m.phase = phaseLLMProvider
				}
			} else if m.customHFForWhat == "llm" {
				m.llmModels[m.llmModelIdx] = ModelInfo{Name: repo, Tag: repo}
				if m.menuMode {
					m.phase = phaseMenu
				} else {
					m.phase = phaseReranker
				}
			} else if m.customHFForWhat == "reranker" {
				m.rerankModels[m.rerankModelIdx] = ModelInfo{Name: repo, Tag: repo}
				if m.menuMode {
					m.phase = phaseMenu
				} else {
					m.phase = phaseIndexDir
				}
			}
			return m, nil
		}

	// ── MCP server toggle ──
	case phaseMCP:
		return m.handleMCPKeys(key)

	// ── REST API server toggle ──
	case phaseServer:
		return m.handleServerKeys(key)
	case phaseServerAddr:
		if key == "enter" {
			return m.handleServerAddrKeys(key)
		}
		// Anything else is typed into the address input (falls to the end).

	// ── Summary ──
	case phaseSummary:
		if key == "enter" {
			if m.menuMode {
				m.buildResult()
				m.done = true
				return m, tea.Quit
			}
			m.phase = phaseInstall
			return m, nil
		}

	// ── Install ──
	case phaseInstall:
		return m.handleInstallKeys(key)
	}

	// Fallback: update active input.
	return m.updateActiveInput(msg)
}

// leaveConnection ends the address and key steps of a provider. The wizard, and
// the menu after a change of the provider, go on to the model list.
func (m OnboardModel) leaveConnection(next wizardPhase) (tea.Model, tea.Cmd) {
	m.phase = next
	if m.menuMode && !m.newProvider {
		m.phase = phaseMenu
	}
	m.focusActiveInput()
	switch m.phase {
	case phaseEmbFetching:
		return m, m.fetchEmbModels()
	case phaseLLMFetching:
		return m, m.fetchLLMModels()
	}
	return m, nil
}

// openAIURLProblem says why the typed server address cannot be used, "" when it
// can.
func (m OnboardModel) openAIURLProblem() string {
	v := strings.TrimSpace(m.openAIURLInput.Value())
	if gleann.ResolveOpenAIBaseURL(v) == "" {
		if m.phase == phaseEmbOpenAIURL && m.existingCfg != nil && m.existingCfg.EmbeddingBaseURL != "" {
			return "" // embeddings have a server of their own
		}
		return "Enter the address of your server. " + gleann.OpenAICloudURL + " sends your texts to OpenAI's cloud."
	}
	if _, err := CheckHTTPURL(v); err != nil {
		return err.Error()
	}
	return ""
}

func (m *OnboardModel) updateActiveInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	if m.onCustom && m.modelInputPhase == m.phase && isModelSelectPhase(m.phase) {
		m.modelInput, cmd = m.modelInput.Update(msg) // a pasted model name
		return *m, cmd
	}
	switch m.phase {
	case phaseEmbOpenAIURL, phaseLLMOpenAIURL:
		m.openAIURLInput, cmd = m.openAIURLInput.Update(msg)
	case phaseEmbHost:
		m.embHostInput, cmd = m.embHostInput.Update(msg)
	case phaseEmbAPIKey:
		m.embKeyInput, cmd = m.embKeyInput.Update(msg)
	case phaseLLMHost:
		m.llmHostInput, cmd = m.llmHostInput.Update(msg)
	case phaseLLMAPIKey:
		in := m.llmKeyField()
		*in, cmd = in.Update(msg)
	case phaseEmbOllamaKey, phaseLLMOllamaKey:
		m.ollamaKeyInput, cmd = m.ollamaKeyInput.Update(msg)
	case phaseServer, phaseServerAddr:
		m.serverAddrInput, cmd = m.serverAddrInput.Update(msg)
	case phaseCustomHFInput:
		m.customHFInput, cmd = m.customHFInput.Update(msg)
	case phaseIndexDir:
		m.indexDirInput, cmd = m.indexDirInput.Update(msg)
	}
	return *m, cmd // a value: tui.go asserts the final model is an OnboardModel
}

func (m *OnboardModel) focusActiveInput() {
	m.embHostInput.Blur()
	m.embKeyInput.Blur()
	m.llmHostInput.Blur()
	m.llmKeyInput.Blur()
	m.ollamaKeyInput.Blur()
	m.openAIURLInput.Blur()
	m.indexDirInput.Blur()
	m.serverAddrInput.Blur()

	switch m.phase {
	case phaseEmbOllamaKey, phaseLLMOllamaKey:
		m.ollamaKeyInput.Focus()
	case phaseEmbOpenAIURL, phaseLLMOpenAIURL:
		m.openAIURLInput.Focus()
	case phaseEmbHost:
		m.embHostInput.Focus()
	case phaseEmbAPIKey:
		m.embKeyInput.Focus()
	case phaseLLMHost:
		m.llmHostInput.Focus()
	case phaseLLMAPIKey:
		m.llmKeyField().Focus()
	case phaseIndexDir:
		m.indexDirInput.Focus()
	case phaseServerAddr:
		m.serverAddrInput.Focus()
	}
}

func (m OnboardModel) prevPhase() int {
	prev := map[wizardPhase]wizardPhase{
		phaseEmbProvider:    phaseQuickOrAdv,
		phaseEmbHost:        phaseEmbProvider,
		phaseEmbFetching:    phaseEmbProvider,
		phaseEmbOllamaKey:   phaseEmbHost,
		phaseEmbOpenAIURL:   phaseEmbProvider,
		phaseEmbAPIKey:      phaseEmbOpenAIURL,
		phaseEmbModel:       phaseEmbHost,
		phaseCodeEmbModel:   phaseEmbModel,
		phaseDocEmbModel:    phaseCodeEmbModel,
		phaseLLMProvider:    phaseDocEmbModel,
		phaseLLMHost:        phaseLLMProvider,
		phaseLLMFetching:    phaseLLMProvider,
		phaseLLMOllamaKey:   phaseLLMHost,
		phaseLLMOpenAIURL:   phaseLLMProvider,
		phaseLLMAPIKey:      phaseLLMProvider,
		phaseLLMModel:       phaseLLMProvider,
		phaseReranker:       phaseLLMModel,
		phaseRerankFetching: phaseReranker,
		phaseRerankModel:    phaseReranker,
		phaseCustomHFInput:  phaseEmbModel,
		phaseIndexDir:       phaseReranker,
		phaseBackend:        phaseIndexDir,
		phaseA2A:            phaseBackend,
		phaseMCP:            phaseA2A,
		phaseServer:         phaseMCP,
		phaseServerAddr:     phaseServer,
		phaseSummary:        phaseServer,
		phaseInstall:        phaseSummary,
	}
	if m.phase == phaseCustomHFInput {
		switch m.customHFForWhat {
		case "llm":
			return int(phaseLLMModel)
		case "reranker":
			return int(phaseRerankModel)
		default:
			return int(phaseEmbModel)
		}
	}
	switch {
	case m.phase == phaseEmbModel && m.embProviders[m.embProviderIdx] == "openai":
		return int(phaseEmbAPIKey)
	case m.phase == phaseEmbModel && m.embIsLocal():
		return int(phaseEmbProvider)
	case m.phase == phaseLLMAPIKey && m.llmProviders[m.llmProviderIdx] == "openai":
		return int(phaseLLMOpenAIURL)
	}
	if p, ok := prev[m.phase]; ok {
		return int(p)
	}
	return -1
}
