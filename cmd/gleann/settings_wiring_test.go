package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

// A start-up override (the embedded llama-server URL) survives a settings
// save that did not touch it, and yields to one that did.
func TestKeepRuntimeOverrides(t *testing.T) {
	asLoaded := gleann.DefaultConfig()
	asLoaded.EmbeddingModel = "e5.gguf"
	running := asLoaded
	running.OpenAIBaseURL = "http://127.0.0.1:39001/v1" // set by initLlamaCPP
	overrides := gleann.ChangedKeys(asLoaded, running)

	fresh := asLoaded
	fresh.EmbeddingModel = "bge-m3.gguf" // the save changed the model only
	got := keepRuntimeOverrides(fresh, running, asLoaded, overrides)
	if got.OpenAIBaseURL != running.OpenAIBaseURL {
		t.Errorf("runtime URL lost: %q", got.OpenAIBaseURL)
	}
	if got.EmbeddingModel != "bge-m3.gguf" {
		t.Errorf("saved model not applied: %q", got.EmbeddingModel)
	}

	fresh.OpenAIBaseURL = "http://gpu-box:8000/v1" // the save set it on purpose
	if got := keepRuntimeOverrides(fresh, running, asLoaded, overrides); got.OpenAIBaseURL != "http://gpu-box:8000/v1" {
		t.Errorf("an explicit change must win over the runtime value, got %q", got.OpenAIBaseURL)
	}
}

func TestSavedRerankerReachesSearchConfig(t *testing.T) {
	cfg := gleann.DefaultConfig()
	applySavedReranker(&cfg, &tui.OnboardResult{RerankEnabled: true, RerankModel: "m.gguf", RerankProvider: "eif"})
	if !cfg.SearchConfig.UseReranker || cfg.SearchConfig.RerankerConfig.Model != "m.gguf" ||
		cfg.SearchConfig.RerankerConfig.Provider != gleann.RerankerEIF {
		t.Fatalf("saved reranker not applied: %+v", cfg.SearchConfig)
	}
	if !wantRerank(cfg, nil) || wantRerank(cfg, []string{"--no-rerank"}) {
		t.Error("the saved setting turns reranking on; --no-rerank turns it off")
	}
}

func TestSavedProxyModeReachesConfig(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := tui.SaveConfig(tui.OnboardResult{ProxyMode: "passthrough", Completed: true}); err != nil {
		t.Fatal(err)
	}
	cfg := gleann.DefaultConfig()
	applySavedConfig(&cfg, nil)
	if cfg.ProxyMode != "passthrough" {
		t.Fatalf("ProxyMode = %q, want passthrough from config.json", cfg.ProxyMode)
	}
}

// writeSavedConfig puts text into a temporary HOME's config.json.
func writeSavedConfig(t *testing.T, text string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if err := os.MkdirAll(filepath.Join(home, ".gleann"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".gleann", "config.json"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The flat keys, and the same values under their gleann.Config names
// (search_config.reranker_config), reach the reranker a command builds; a
// flag wins over both. (The nested keys used to be ignored.)
func TestSavedRerankerCutAndURLReachReranker(t *testing.T) {
	for name, text := range map[string]string{
		"flat":   `{"completed":true,"rerank_enabled":true,"rerank_provider":"eif","rerank_max_chars":100000,"rerank_url":"http://127.0.0.1:9/"}`,
		"nested": `{"completed":true,"rerank_enabled":true,"rerank_provider":"eif","search_config":{"reranker_config":{"max_doc_chars":100000,"base_url":"http://127.0.0.1:9"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			writeSavedConfig(t, text)
			cfg := gleann.DefaultConfig()
			applySavedConfig(&cfg, nil)
			rc := rerankerConfigFromFlags(cfg, nil)
			if rc.MaxDocChars != 100000 {
				t.Errorf("MaxDocChars = %d, want the saved 100000", rc.MaxDocChars)
			}
			if rc.BaseURL != "http://127.0.0.1:9" || rc.Provider != gleann.RerankerEIF {
				t.Errorf("saved url/provider: %+v", rc) // an explicit engine stays; the URL is kept for it
			}

			rc = rerankerConfigFromFlags(cfg, []string{"--rerank-chars", "-1", "--rerank-url", "http://127.0.0.1:7/"})
			if rc.MaxDocChars != -1 || rc.BaseURL != "http://127.0.0.1:7" || rc.Provider != gleann.RerankerLlamacpp {
				t.Errorf("flags must win: %+v", rc)
			}
			rc = rerankerConfigFromFlags(cfg, []string{"--rerank-chars", "300"})
			if rc.MaxDocChars != 300 {
				t.Errorf("--rerank-chars 300: %+v", rc)
			}
		})
	}

	// With the auto engine a saved URL selects the llamacpp engine.
	writeSavedConfig(t, `{"completed":true,"rerank_enabled":true,"rerank_url":"http://127.0.0.1:9"}`)
	cfg := gleann.DefaultConfig()
	applySavedConfig(&cfg, nil)
	if rc := rerankerConfigFromFlags(cfg, nil); rc.Provider != gleann.RerankerLlamacpp || rc.BaseURL != "http://127.0.0.1:9" {
		t.Errorf("saved rerank_url with the auto engine: %+v", rc)
	}
}

func TestConfigSetRerankKeys(t *testing.T) {
	var c tui.OnboardResult
	if _, err := applyConfigSet(&c, "rerank_max_chars", "-1"); err != nil || c.RerankMaxChars != -1 {
		t.Errorf("rerank_max_chars -1: %v, %d", err, c.RerankMaxChars)
	}
	if _, err := applyConfigSet(&c, "rerank_max_chars", "-2"); err == nil {
		t.Error("rerank_max_chars -2 must be refused")
	}
	if _, err := applyConfigSet(&c, "rerank_url", "http://127.0.0.1:8791/"); err != nil || c.RerankURL != "http://127.0.0.1:8791" {
		t.Errorf("rerank_url: %v, %q", err, c.RerankURL)
	}
	if _, err := applyConfigSet(&c, "rerank_url", "ftp://x"); err == nil {
		t.Error("a non-http rerank_url must be refused")
	}
}
