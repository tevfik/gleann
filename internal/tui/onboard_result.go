package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/tevfik/gleann/internal/autosetup"
	"github.com/tevfik/gleann/pkg/gleann"
)

// ── Build result ───────────────────────────────────────────────

func (m *OnboardModel) buildResult() {
	m.collectResult()
	if !m.menuMode || m.initial == nil {
		return
	}
	// The menu shows a part of the settings: its result is the saved
	// configuration with the ones changed here applied.
	was, now := *m.initial, m.result
	m.result = *m.existingCfg
	m.result.menuEdits = func(c *OnboardResult) {
		dst, src := reflect.ValueOf(c).Elem(), reflect.ValueOf(&now).Elem()
		for _, i := range changedFields(&was, &now) {
			dst.Field(i).Set(src.Field(i))
		}
	}
	m.result.menuEdits(&m.result)
	m.result.Completed = true
	m.result.InstallPath, m.result.InstallCompletions = now.InstallPath, now.InstallCompletions
	m.result.Uninstall, m.result.UninstallData = now.Uninstall, now.UninstallData
}

// SaveSetup saves the result of the setup. The wizard's values are laid over a
// configuration that `gleann config set` may have started; the settings menu
// writes exactly what was changed in it, so a value that was cleared is gone
// and everything the menu does not show stays as it is on disk.
func SaveSetup(r OnboardResult) error {
	if r.menuEdits == nil {
		return SaveConfig(r)
	}
	cfg, err := LoadSavedConfigChecked()
	if err != nil {
		return err
	}
	if cfg == nil {
		cfg = &OnboardResult{}
	}
	r.menuEdits(cfg)
	cfg.Completed = true
	err = saveExactAdjusted(configPath(), *cfg, nil, false, func(cur map[string]json.RawMessage, set map[string]any, remove *[]string) {
		dropEmbeddingKeyOfMovedEndpoint(cur, cfg, set, remove)
	})
	for _, n := range cfg.notices {
		fmt.Fprintln(os.Stderr, "Note: "+n.Message)
	}
	return err
}

// collectResult reads the values of all steps into m.result.
func (m *OnboardModel) collectResult() {
	rerankModel := ""
	if m.rerankEnabled && len(m.rerankModels) > 0 && m.rerankModelIdx < len(m.rerankModels) {
		rerankModel = localModelValue(m.rerankModels[m.rerankModelIdx])
	} else if m.existingCfg != nil && m.rerankEnabled && m.existingCfg.RerankModel != "" {
		rerankModel = m.existingCfg.RerankModel
	} else if m.menuMode && m.existingCfg != nil {
		rerankModel = m.existingCfg.RerankModel // turned off: still there when it is turned on again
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

	ollamaHost = gleann.NormalizeOllamaHost(ollamaHost)
	if m.menuMode && !embIsOllama && !llmIsOllama && m.existingCfg != nil {
		ollamaHost = m.existingCfg.OllamaHost // not in use, not changed here
	}

	m.result = OnboardResult{
		EmbeddingProvider:  m.embProviders[m.embProviderIdx],
		EmbeddingModel:     m.primaryEmbModel(),
		OllamaHost:         ollamaHost,
		OllamaAPIKey:       strings.TrimSpace(m.ollamaKeyInput.Value()),
		OpenAIKey:          m.embKeyInput.Value(),
		OpenAIBaseURL:      m.openAIBaseURL(),
		AnthropicKey:       m.llmKeyInput.Value(),
		LLMProvider:        m.llmProviders[m.llmProviderIdx],
		LLMModel:           m.primaryLLMModel(),
		RerankEnabled:      m.rerankEnabled,
		RerankModel:        rerankModel,
		IndexDir:           m.indexDirInput.Value(),
		Backend:            m.selectedBackend(),
		InstallPath:        m.installChosen.path,
		InstallCompletions: m.installChosen.path != "",
		A2AEnabled:         new(m.a2aEnabled),
		MCPEnabled:         m.mcpEnabled,
		ServerEnabled:      m.serverEnabled,
		ServerAddr:         m.serverAddrInput.Value(),
		Uninstall:          m.installChosen.uninstall,
		UninstallData:      m.installChosen.uninstallData,
		Completed:          true,
		LlamaCPPConfig:     llamaCfg,
	}

	roleIsOllama := m.codeEmbeddingProvider == "ollama" || m.docEmbeddingProvider == "ollama"
	roleIsOpenAI := m.codeEmbeddingProvider == "openai" || m.docEmbeddingProvider == "openai"

	// Clean up fields if neither embedding nor LLM uses Ollama. The menu keeps
	// what is saved for a provider that is not in use at the moment.
	if !m.menuMode && !embIsOllama && !llmIsOllama && !roleIsOllama {
		m.result.OllamaHost = ""
		m.result.OllamaAPIKey = ""
	}

	// Clean up fields if neither embedding nor LLM uses OpenAI
	if !m.menuMode && !embIsOpenAI && !llmIsOpenAI && !roleIsOpenAI {
		m.result.OpenAIKey = ""
		m.result.OpenAIBaseURL = ""
	}

	// Clean up fields if LLM does not use Anthropic
	if !m.menuMode && !llmIsAnthropic {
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
		if !m.menuMode && llmIsAnthropic && m.result.AnthropicKey == "" {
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

// changed reports whether the menu holds settings that are not saved.
func (m OnboardModel) changed() bool {
	if !m.menuMode || m.initial == nil {
		return false
	}
	m.collectResult()
	return len(changedFields(m.initial, &m.result)) > 0
}

// changedFields lists the saved fields (their index in OnboardResult) that
// differ between was and now.
func changedFields(was, now *OnboardResult) []int {
	var out []int
	a, b := reflect.ValueOf(was).Elem(), reflect.ValueOf(now).Elem()
	t := a.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() || f.Tag.Get("json") == "-" {
			continue
		}
		if !reflect.DeepEqual(a.Field(i).Interface(), b.Field(i).Interface()) {
			out = append(out, i)
		}
	}
	return out
}

// primaryLLMModel is the chosen LLM: the entry highlighted in the fetched list,
// else the saved one, else the default.
func (m OnboardModel) primaryLLMModel() string {
	if len(m.llmModels) > 0 && m.llmModelIdx < len(m.llmModels) {
		if mdl := m.llmModels[m.llmModelIdx]; m.llmIsLocal() && mdl.Tag != "" {
			return mdl.Tag
		} else {
			return mdl.Name
		}
	}
	if m.existingCfg != nil && m.existingCfg.LLMModel != "" {
		return m.existingCfg.LLMModel
	}
	return autosetup.DefaultLLMModel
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
	if names := onboardBackends(); m.backendOptionIdx < len(names) {
		return names[m.backendOptionIdx]
	}
	return gleann.DefaultConfig().Backend
}

// onboardBackends are the backends in the order of OnboardModel.backendOptions.
func onboardBackends() []string {
	return []string{"auto", "hnsw", "flat", "diskann", "faiss", "faiss-hybrid"}
}
