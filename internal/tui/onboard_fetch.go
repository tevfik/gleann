package tui

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

func (m OnboardModel) openAIBaseURL() string {
	// Never default to https://api.openai.com: preserve the saved endpoint so
	// private/local OpenAI-compatible servers are never silently redirected to
	// OpenAI's cloud.
	if v := strings.TrimSpace(m.openAIURLInput.Value()); v != "" || m.menuMode {
		return v
	}
	if m.existingCfg != nil {
		return m.existingCfg.OpenAIBaseURL
	}
	return ""
}

// ── Fetch commands ─────────────────────────────────────────────

// modelList returns the request for prov's models. host is the input of the
// step that asks: the Ollama address, or a local provider's model directory.
// The OpenAI address has an input of its own, so host is never used for it.
func (m OnboardModel) modelList(prov, host string, embedding bool) func() ([]ModelInfo, error) {
	var c OnboardResult
	if m.existingCfg != nil {
		c = *m.existingCfg
	}
	c.OllamaHost, c.OllamaAPIKey = host, m.ollamaKeyInput.Value()
	c.OpenAIBaseURL, c.OpenAIKey = m.openAIBaseURL(), m.embKeyInput.Value()
	if strings.HasPrefix(host, "http://") {
		host = "" // an address, not a model directory
	}
	return func() ([]ModelInfo, error) { return listModels(&c, prov, embedding, host) }
}

func (m OnboardModel) fetchEmbModels() tea.Cmd {
	list := m.modelList(m.embProviders[m.embProviderIdx], m.embHostInput.Value(), true)
	return func() tea.Msg {
		models, err := list()
		return modelsFetchedMsg{models: models, err: err, forLLM: false, fetchID: m.fetchID}
	}
}

// llmKeyField is the input holding the API key of the selected LLM provider.
func (m *OnboardModel) llmKeyField() *textinput.Model {
	if m.llmProviders[m.llmProviderIdx] == "openai" {
		return &m.embKeyInput
	}
	return &m.llmKeyInput
}

func (m OnboardModel) fetchLLMModels() tea.Cmd {
	prov := m.llmProviders[m.llmProviderIdx]
	host := m.llmHostInput.Value()
	if prov == m.embProviders[m.embProviderIdx] {
		host = m.embHostInput.Value() // the same service as for the embeddings
	}
	list := m.modelList(prov, host, false)
	return func() tea.Msg {
		models, err := list()
		return modelsFetchedMsg{models: models, err: err, forLLM: true, fetchID: m.fetchID}
	}
}

func (m OnboardModel) fetchRerankModels() tea.Cmd {
	list := m.modelList(m.embProviders[m.embProviderIdx], m.embHostInput.Value(), true)
	return func() tea.Msg {
		models, err := list()
		return modelsFetchedMsg{models: models, err: err, forReranker: true, fetchID: m.fetchID}
	}
}
