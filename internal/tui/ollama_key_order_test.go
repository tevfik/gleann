package tui

import "testing"

// OLLAMA_HOST and OLLAMA_API_KEY beat the saved values, and together.
func TestLoadConfigOllamaEnvBeatsSaved(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := SaveConfig(OnboardResult{OllamaHost: "http://saved.test:11434", OllamaAPIKey: "saved-key", Completed: true}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OLLAMA_HOST", "http://env.test:11434")
	t.Setenv("OLLAMA_API_KEY", "env-key")
	if cfg := loadConfig(); cfg.OllamaHost != "http://env.test:11434" || cfg.OllamaAPIKey != "env-key" {
		t.Errorf("with env: host %q key %q", cfg.OllamaHost, cfg.OllamaAPIKey)
	}
	t.Setenv("OLLAMA_HOST", "")
	t.Setenv("OLLAMA_API_KEY", "")
	if cfg := loadConfig(); cfg.OllamaHost != "http://saved.test:11434" || cfg.OllamaAPIKey != "saved-key" {
		t.Errorf("without env: host %q key %q", cfg.OllamaHost, cfg.OllamaAPIKey)
	}
}
