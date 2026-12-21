package tui

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveConfig_FirstSavePreservesExplicitPointerZeros(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("GLEANN_CONFIG_DIR", cfgDir)

	disabled := false
	zero := 0
	if err := SaveConfig(OnboardResult{
		EmbeddingProvider: "ollama",
		A2AEnabled:        &disabled,
		EmbeddingMaxChars: &zero,
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded := LoadSavedConfig()
	if loaded == nil {
		t.Fatal("LoadSavedConfig returned nil")
	}
	if loaded.A2AEnabled == nil || *loaded.A2AEnabled {
		t.Errorf("A2AEnabled = %v, want explicit false", loaded.A2AEnabled)
	}
	if loaded.EmbeddingMaxChars == nil || *loaded.EmbeddingMaxChars != 0 {
		t.Errorf("EmbeddingMaxChars = %v, want explicit 0", loaded.EmbeddingMaxChars)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "config.json")); err != nil {
		t.Errorf("expected config.json under GLEANN_CONFIG_DIR: %v", err)
	}
}

func TestSettings_AcceptsBitLLMAlias(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("GLEANN_CONFIG_DIR", cfgDir)
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(`{"embedding_provider":"bitllm","llm_provider":"bitllm","rerank_provider":"bitllm"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Settings().Load()
	if err != nil {
		t.Fatalf("Settings().Load: %v", err)
	}
	if loaded.EmbeddingProvider != "eif" || loaded.LLMProvider != "eif" || loaded.RerankProvider != "eif" {
		t.Errorf("bitllm aliases not normalized: emb=%q llm=%q rerank=%q",
			loaded.EmbeddingProvider, loaded.LLMProvider, loaded.RerankProvider)
	}
}
