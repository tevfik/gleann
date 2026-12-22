package tui

import (
	"strings"

	"github.com/tevfik/gleann/pkg/gleann"
)

// ── Build result ───────────────────────────────────────────────

func (m *OnboardModel) buildResult() {
	embModel := "bge-m3"
	if len(m.embModels) > 0 && m.embModelIdx < len(m.embModels) {
		if m.embProviders[m.embProviderIdx] == "llamacpp" || m.embProviders[m.embProviderIdx] == "eif" {
			embModel = m.embModels[m.embModelIdx].Tag
			if embModel == "" {
				embModel = m.embModels[m.embModelIdx].Name
			}
		} else {
			embModel = m.embModels[m.embModelIdx].Name
		}
	} else if m.existingCfg != nil && m.existingCfg.EmbeddingModel != "" {
		embModel = m.existingCfg.EmbeddingModel
	}
	if m.embProviders[m.embProviderIdx] == "native" {
		embModel = "all-MiniLM-L6-v2"
	}
	llmModel := "nemotron-3-nano:4b"
	if len(m.llmModels) > 0 && m.llmModelIdx < len(m.llmModels) {
		if m.llmProviders[m.llmProviderIdx] == "llamacpp" || m.llmProviders[m.llmProviderIdx] == "eif" {
			llmModel = m.llmModels[m.llmModelIdx].Tag
			if llmModel == "" {
				llmModel = m.llmModels[m.llmModelIdx].Name
			}
		} else {
			llmModel = m.llmModels[m.llmModelIdx].Name
		}
	} else if m.existingCfg != nil && m.existingCfg.LLMModel != "" {
		llmModel = m.existingCfg.LLMModel
	}
	rerankModel := ""
	if m.rerankEnabled && len(m.rerankModels) > 0 && m.rerankModelIdx < len(m.rerankModels) {
		rerankModel = localModelValue(m.rerankModels[m.rerankModelIdx])
	} else if m.existingCfg != nil && m.rerankEnabled && m.existingCfg.RerankModel != "" {
		rerankModel = m.existingCfg.RerankModel
	}

	var llamaCfg gleann.LlamaCPPConfig
	if m.existingCfg != nil {
		llamaCfg = m.existingCfg.LlamaCPPConfig
	}
	// If it's totally empty (first time), fill it with defaults
	if llamaCfg.ModelStorageDir == "" {
		llamaCfg = gleann.DefaultConfig().LlamaCPPConfig
	}

	ollamaHost := ""
	embIsOllama := m.embProviders[m.embProviderIdx] == "ollama"
	llmIsOllama := m.llmProviders[m.llmProviderIdx] == "ollama"
	embIsOpenAI := m.embProviders[m.embProviderIdx] == "openai"
	llmIsOpenAI := m.llmProviders[m.llmProviderIdx] == "openai"
	llmIsAnthropic := m.llmProviders[m.llmProviderIdx] == "anthropic"

	if embIsOllama && llmIsOllama {
		if m.llmHostInput.Value() != "" && m.llmHostInput.Value() != gleann.DefaultOllamaHost {
			ollamaHost = m.llmHostInput.Value()
		} else if m.embHostInput.Value() != "" {
			ollamaHost = m.embHostInput.Value()
		} else {
			ollamaHost = m.llmHostInput.Value()
		}
	} else if llmIsOllama {
		// The embedding host field is not consulted: the embedder is not
		// Ollama here, so it holds the OpenAI URL or a model directory.
		if m.llmHostInput.Value() != "" && m.llmHostInput.Value() != gleann.DefaultOllamaHost {
			ollamaHost = m.llmHostInput.Value()
		} else if m.existingCfg != nil && m.existingCfg.OllamaHost != "" {
			ollamaHost = m.existingCfg.OllamaHost
		} else if m.embProviders[m.embProviderIdx] == "llamacpp" {
			ollamaHost = ""
		} else if m.llmHostInput.Value() != "" {
			ollamaHost = m.llmHostInput.Value()
		} else {
			ollamaHost = gleann.DefaultOllamaHost
		}
	} else if embIsOllama {
		if m.embHostInput.Value() != "" {
			ollamaHost = m.embHostInput.Value()
		} else if m.existingCfg != nil && m.existingCfg.OllamaHost != "" {
			ollamaHost = m.existingCfg.OllamaHost
		} else {
			ollamaHost = gleann.DefaultOllamaHost
		}
	} else {
		// Neither embedding nor LLM is Ollama (e.g. EIF + OpenAI)
		if m.llmHostInput.Value() != "" && m.llmHostInput.Value() != gleann.DefaultOllamaHost && m.llmProviders[m.llmProviderIdx] != "eif" && m.llmProviders[m.llmProviderIdx] != "llamacpp" {
			ollamaHost = m.llmHostInput.Value()
		} else if m.embHostInput.Value() != "" && m.embHostInput.Value() != gleann.DefaultOllamaHost && m.embProviders[m.embProviderIdx] != "eif" && m.embProviders[m.embProviderIdx] != "llamacpp" {
			ollamaHost = m.embHostInput.Value()
		} else {
			ollamaHost = ""
		}
	}

	if ollamaHost != "" {
		if !strings.Contains(ollamaHost, "://") {
			if !strings.Contains(ollamaHost, ":") {
				ollamaHost = "http://localhost:" + ollamaHost
			} else {
				ollamaHost = "http://" + ollamaHost
			}
		}
	}

	openAIKey := m.embKeyInput.Value()
	if !embIsOpenAI && llmIsOpenAI {
		openAIKey = m.llmKeyInput.Value()
	}
	m.result = OnboardResult{
		EmbeddingProvider:  m.embProviders[m.embProviderIdx],
		EmbeddingModel:     embModel,
		OllamaHost:         ollamaHost,
		OllamaAPIKey:       strings.TrimSpace(m.ollamaKeyInput.Value()),
		OpenAIKey:          openAIKey,
		OpenAIBaseURL:      m.openAIBaseURL(),
		AnthropicKey:       m.llmKeyInput.Value(),
		LLMProvider:        m.llmProviders[m.llmProviderIdx],
		LLMModel:           llmModel,
		RerankEnabled:      m.rerankEnabled,
		RerankModel:        rerankModel,
		IndexDir:           m.indexDirInput.Value(),
		Backend:            m.selectedBackend(),
		InstallPath:        m.installPath(),
		InstallCompletions: m.installOptionIdx >= 1 && m.installOptionIdx <= 2,
		A2AEnabled:         &m.a2aEnabled,
		MCPEnabled:         m.mcpEnabled,
		ServerEnabled:      m.serverEnabled,
		ServerAddr:         m.serverAddrInput.Value(),
		Uninstall:          m.installOptionIdx == 3 || m.installOptionIdx == 4,
		UninstallData:      m.installOptionIdx == 4,
		Completed:          true,
		LlamaCPPConfig:     llamaCfg,
	}

	roleIsOllama := m.codeEmbeddingProvider == "ollama" || m.docEmbeddingProvider == "ollama"
	roleIsOpenAI := m.codeEmbeddingProvider == "openai" || m.docEmbeddingProvider == "openai"

	// Clean up fields if neither embedding nor LLM uses Ollama
	if !embIsOllama && !llmIsOllama && !roleIsOllama {
		m.result.OllamaHost = ""
		m.result.OllamaAPIKey = ""
	}

	// Clean up fields if neither embedding nor LLM uses OpenAI
	if !embIsOpenAI && !llmIsOpenAI && !roleIsOpenAI {
		m.result.OpenAIKey = ""
		m.result.OpenAIBaseURL = ""
	}

	// Clean up fields if LLM does not use Anthropic
	if !llmIsAnthropic {
		m.result.AnthropicKey = ""
	}

	// Set dual-model settings.
	m.result.CodeEmbeddingProvider = m.codeEmbeddingProvider
	m.result.CodeEmbeddingModel = m.codeEmbeddingModel
	m.result.DocEmbeddingProvider = m.docEmbeddingProvider
	m.result.DocEmbeddingModel = m.docEmbeddingModel

	// Preserve chat and extra settings from existing config.
	if m.existingCfg != nil {
		m.result.SystemPrompt = m.existingCfg.SystemPrompt
		m.result.Temperature = m.existingCfg.Temperature
		m.result.MaxTokens = m.existingCfg.MaxTokens
		m.result.TopK = m.existingCfg.TopK
		m.result.RepeatPenalty = m.existingCfg.RepeatPenalty
		if llmIsAnthropic && m.result.AnthropicKey == "" {
			m.result.AnthropicKey = m.existingCfg.AnthropicKey
		}
		// The wizard does not ask for the reranker engine: keep the saved one
		// while the model is the same, otherwise let "auto" pick it (a GGUF
		// file runs in process, a server model name on its server).
		if m.existingCfg.RerankModel == m.result.RerankModel {
			m.result.RerankProvider = m.existingCfg.RerankProvider
		}
		// Preserve MCP if not explicitly changed in menu mode.
		if !m.menuMode || m.mcpEnabled {
			// Already set above via m.mcpEnabled
		}
	}
}

// Result returns the onboarding result.
func (m OnboardModel) Result() OnboardResult {
	return m.result
}

// Cancelled returns whether the user cancelled.
func (m OnboardModel) Cancelled() bool {
	return m.cancelled
}

// OpenPlugins returns whether the user wants to open the plugin manager.
func (m OnboardModel) OpenPlugins() bool {
	return m.openPlugins
}

// OpenSettings returns whether the user wants the full settings screen.
func (m OnboardModel) OpenSettings() bool {
	return m.openSettings
}

func (m OnboardModel) selectedBackend() string {
	names := []string{"hnsw", "diskann", "faiss", "faiss-hybrid"}
	if m.backendOptionIdx < len(names) {
		return names[m.backendOptionIdx]
	}
	return "hnsw"
}

func (m OnboardModel) installPath() string {
	switch m.installOptionIdx {
	case 1:
		return "~/." + "local/bin"
	case 2:
		return "/usr/" + "local/bin"
	default:
		return ""
	}
}
