package tui

import "testing"

// A typed Ollama host may be a bare port, a name, an address or a URL.
func TestOnboardOllamaHostForms(t *testing.T) {
	for in, want := range map[string]string{
		"11435":                "http://localhost:11435",
		"gpu-box":              "http://gpu-box:11434",
		"192.0.2.5":            "http://192.0.2.5:11434",
		"gpu-box:8080":         "http://gpu-box:8080",
		"http://gpu-box:8080":  "http://gpu-box:8080",
		"https://ollama.local": "https://ollama.local",
	} {
		m := testWizard(t, "ollama", "ollama")
		m.phase = phaseEmbHost
		m.embHostInput.SetValue(in)
		m, _ = step(t, m, "enter")
		if m.embHostInput.Value() != want || m.llmHostInput.Value() != want {
			t.Errorf("embedding host %q -> %q, LLM %q, want %q", in, m.embHostInput.Value(), m.llmHostInput.Value(), want)
		}

		m = testWizard(t, "openai", "ollama")
		m.phase = phaseLLMHost
		m.llmHostInput.SetValue(in)
		m, _ = step(t, m, "enter")
		if m.llmHostInput.Value() != want {
			t.Errorf("LLM host %q -> %q, want %q", in, m.llmHostInput.Value(), want)
		}

		m = testWizard(t, "ollama", "openai")
		m.embHostInput.SetValue(in) // never confirmed on its own step
		m.buildResult()
		if m.result.OllamaHost != want {
			t.Errorf("saved host %q -> %q, want %q", in, m.result.OllamaHost, want)
		}
	}
}
