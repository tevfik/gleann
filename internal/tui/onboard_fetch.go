package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m OnboardModel) openAIBaseURL() string {
	// Never default to https://api.openai.com: preserve the saved endpoint so
	// private/local OpenAI-compatible servers are never silently redirected to
	// OpenAI's cloud.
	if m.existingCfg != nil {
		return m.existingCfg.OpenAIBaseURL
	}
	return ""
}

// ── Fetch commands ─────────────────────────────────────────────

func (m OnboardModel) fetchEmbModels() tea.Cmd {
	prov := m.embProviders[m.embProviderIdx]
	host := m.embHostInput.Value()
	if (prov == "eif" || prov == "llamacpp") && strings.HasPrefix(host, "http://") {
		host = ""
	}
	key := m.providerKey(prov, m.embKeyInput.Value())
	return func() tea.Msg {
		models, err := fetchModels(prov, host, key)
		return modelsFetchedMsg{models: models, err: err, forLLM: false}
	}
}

// providerKey returns the API key to use for model listing against prov:
// the shared Ollama key for "ollama", otherwise the given provider key.
func (m OnboardModel) providerKey(prov, otherKey string) string {
	if prov == "ollama" {
		return m.ollamaKeyInput.Value()
	}
	return otherKey
}

func (m OnboardModel) fetchLLMModels() tea.Cmd {
	prov := m.llmProviders[m.llmProviderIdx]
	embProv := m.embProviders[m.embProviderIdx]

	var host, key string
	if prov == embProv {
		// Reuse embedding service connection.
		host = m.embHostInput.Value()
		key = m.embKeyInput.Value()
	} else {
		host = m.llmHostInput.Value()
		key = m.llmKeyInput.Value()
	}
	if (prov == "eif" || prov == "llamacpp") && strings.HasPrefix(host, "http://") {
		host = ""
	}
	key = m.providerKey(prov, key)

	return func() tea.Msg {
		models, err := fetchModels(prov, host, key)
		return modelsFetchedMsg{models: models, err: err, forLLM: true}
	}
}

func (m OnboardModel) fetchRerankModels() tea.Cmd {
	prov := m.embProviders[m.embProviderIdx]
	host := m.embHostInput.Value()
	key := m.providerKey(prov, m.embKeyInput.Value())
	return func() tea.Msg {
		models, err := fetchModels(prov, host, key)
		return modelsFetchedMsg{models: models, err: err, forReranker: true}
	}
}
