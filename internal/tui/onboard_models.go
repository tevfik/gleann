package tui

import (
	"fmt"
)

func (m OnboardModel) primaryEmbModel() string {
	if len(m.embModels) > 0 && m.embModelIdx < len(m.embModels) {
		if m.embProviders[m.embProviderIdx] == "llamacpp" || m.embProviders[m.embProviderIdx] == "eif" {
			if m.embModels[m.embModelIdx].Tag != "" {
				return m.embModels[m.embModelIdx].Tag
			}
		}
		return m.embModels[m.embModelIdx].Name
	}
	if m.existingCfg != nil && m.existingCfg.EmbeddingModel != "" {
		return m.existingCfg.EmbeddingModel
	}
	return "bge-m3"
}

func (m OnboardModel) codeModelOptions() []ModelInfo {
	primary := m.primaryEmbModel()
	opts := []ModelInfo{
		{Name: fmt.Sprintf("✦ (Use Primary Default: %s)", primary), Tag: "", Size: "default"},
	}
	baseModels := m.embModels
	if len(baseModels) == 0 {
		baseModels = m.embAllModels
	}
	if len(baseModels) == 0 && m.existingCfg != nil && m.existingCfg.EmbeddingModel != "" {
		baseModels = []ModelInfo{{Name: m.existingCfg.EmbeddingModel}}
	}
	for _, mdl := range baseModels {
		if mdl.Tag == "custom" {
			continue
		}
		opts = append(opts, mdl)
	}
	if cur := m.codeEmbeddingModel; cur != "" && !hasModel(opts, cur) {
		opts = append(opts, ModelInfo{Name: cur, Tag: cur, Size: "current"})
	}
	return opts
}

func (m OnboardModel) docModelOptions() []ModelInfo {
	primary := m.primaryEmbModel()
	opts := []ModelInfo{
		{Name: fmt.Sprintf("✦ (Use Primary Default: %s)", primary), Tag: "", Size: "default"},
	}
	baseModels := m.embModels
	if len(baseModels) == 0 {
		baseModels = m.embAllModels
	}
	if len(baseModels) == 0 && m.existingCfg != nil && m.existingCfg.EmbeddingModel != "" {
		baseModels = []ModelInfo{{Name: m.existingCfg.EmbeddingModel}}
	}
	for _, mdl := range baseModels {
		if mdl.Tag == "custom" {
			continue
		}
		opts = append(opts, mdl)
	}
	if cur := m.docEmbeddingModel; cur != "" && !hasModel(opts, cur) {
		opts = append(opts, ModelInfo{Name: cur, Tag: cur, Size: "current"})
	}
	return opts
}

func (m *OnboardModel) syncCodeEmbModelIdx() {
	opts := m.codeModelOptions()
	m.codeEmbModelIdx = 0
	if m.codeEmbeddingModel != "" {
		for i, opt := range opts {
			if opt.Name == m.codeEmbeddingModel || opt.Tag == m.codeEmbeddingModel {
				m.codeEmbModelIdx = i
				break
			}
		}
	}
}

func (m *OnboardModel) syncDocEmbModelIdx() {
	opts := m.docModelOptions()
	m.docEmbModelIdx = 0
	if m.docEmbeddingModel != "" {
		for i, opt := range opts {
			if opt.Name == m.docEmbeddingModel || opt.Tag == m.docEmbeddingModel {
				m.docEmbModelIdx = i
				break
			}
		}
	}
}

// selectModel returns models with name selected: the matching entry, or a new
// first entry when the list does not have it (a model the service did not
// list, or the fallback defaults). local stores name in Tag too, which local
// providers (eif, llamacpp) save instead of Name.
func selectModel(models []ModelInfo, name string, local bool) ([]ModelInfo, int) {
	if name == "" {
		return models, 0
	}
	for i, mdl := range models {
		if mdl.Name == name || mdl.Tag == name {
			return models, i
		}
	}
	entry := ModelInfo{Name: name, Size: "current"}
	if local {
		entry.Tag = name
	}
	return append([]ModelInfo{entry}, models...), 0
}

func hasModel(models []ModelInfo, name string) bool {
	for _, mdl := range models {
		if mdl.Name == name || mdl.Tag == name {
			return true
		}
	}
	return false
}

func (m OnboardModel) embIsLocal() bool {
	p := m.embProviders[m.embProviderIdx]
	return p == "eif" || p == "llamacpp"
}

func (m OnboardModel) llmIsLocal() bool {
	p := m.llmProviders[m.llmProviderIdx]
	return p == "eif" || p == "llamacpp"
}

// currentEmbModel / currentLLMModel are the saved models when the provider is
// unchanged, so reopening a setting keeps them selected instead of silently
// switching to the first fetched or default entry.
func (m OnboardModel) currentEmbModel() string {
	if m.existingCfg == nil || canonicalProvider(m.existingCfg.EmbeddingProvider) != m.embProviders[m.embProviderIdx] {
		return ""
	}
	return m.existingCfg.EmbeddingModel
}

func (m OnboardModel) currentLLMModel() string {
	if m.existingCfg == nil || canonicalProvider(m.existingCfg.LLMProvider) != m.llmProviders[m.llmProviderIdx] {
		return ""
	}
	return m.existingCfg.LLMModel
}

func (m OnboardModel) currentRerankModel() string {
	if m.existingCfg == nil {
		return ""
	}
	return m.existingCfg.RerankModel
}
