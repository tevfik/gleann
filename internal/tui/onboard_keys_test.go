package tui

import (
	"testing"
)

func twoKeysCfg() OnboardResult {
	return OnboardResult{EmbeddingProvider: "openai", LLMProvider: "openai", OpenAIKey: "sk-openai", AnthropicKey: "sk-ant",
		OpenAIBaseURL: "http://127.0.0.1:1/v1", Completed: true}
}

// Switching the LLM from OpenAI to Anthropic uses the stored Anthropic key.
func TestOnboardProviderSwitchKeepsKeysApart(t *testing.T) {
	for _, stored := range []string{"sk-ant", ""} {
		cfg := twoKeysCfg()
		cfg.AnthropicKey = stored
		m := menuAt(t, testMenu(t, cfg), phaseLLMProvider)
		m, _ = step(t, m, "down", "enter") // asks for the key of the new provider
		if m.phase != phaseLLMAPIKey {
			t.Fatalf("phase %d after the provider was changed", m.phase)
		}
		m, _ = step(t, m, "enter")
		m = feed(t, m, modelsFetchedMsg{forLLM: true, fetchID: m.fetchID, models: models("claude-x")})
		m, _ = step(t, m, "enter")
		if got := m.llmProviders[m.llmProviderIdx]; got != "anthropic" {
			t.Fatalf("provider = %q", got)
		}
		r := menuSave(t, m)
		if r.LLMModel != "claude-x" || r.AnthropicKey != stored || r.OpenAIKey != "sk-openai" {
			t.Errorf("stored %q: anthropic=%q openai=%q", stored, r.AnthropicKey, r.OpenAIKey)
		}
	}
}

// The OpenAI key can be edited from both the embedding and the LLM entry.
func TestOnboardOpenAIKeyEditIsSaved(t *testing.T) {
	for _, entry := range []wizardPhase{phaseEmbHost, phaseLLMHost} {
		m := menuAt(t, testMenu(t, twoKeysCfg()), entry)
		m, _ = step(t, m, "enter", "X", "enter") // the address, then the key
		if r := menuSave(t, m); r.OpenAIKey != "sk-openaiX" {
			t.Errorf("entry %d: saved %q", entry, r.OpenAIKey)
		}
	}
	// With another embedder the LLM step is the only place that asks for it.
	m := testWizard(t, "ollama", "openai")
	m.phase = phaseLLMProvider
	m.openAIURLInput.SetValue("http://llm.local:8080")
	m, _ = step(t, m, "enter", "enter", "k", "e", "y")
	m.buildResult()
	if m.phase != phaseLLMAPIKey || m.result.OpenAIKey != "key" || m.result.AnthropicKey != "" {
		t.Errorf("phase=%d openai=%q anthropic=%q", m.phase, m.result.OpenAIKey, m.result.AnthropicKey)
	}
	// The Anthropic key is still typed into its own field.
	cfg := twoKeysCfg()
	cfg.LLMProvider = "anthropic"
	m = menuAt(t, testMenu(t, cfg), phaseLLMHost)
	m, _ = step(t, m, "X", "enter")
	if r := menuSave(t, m); r.AnthropicKey != "sk-antX" || r.OpenAIKey != "sk-openai" {
		t.Errorf("anthropic=%q openai=%q", r.AnthropicKey, r.OpenAIKey)
	}
}
