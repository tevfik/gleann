package main

import (
	"github.com/tevfik/gleann/internal/server"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

func TestConfigSetEmbeddingKeys(t *testing.T) {
	cfg := &tui.OnboardResult{}
	steps := []struct{ key, val string }{
		{"embedding_base_url", "http://emb.example:9000/v1"},
		{"embedding_api_key", "s3cret-key"},
		{"embedding_batch_size", "16"},
		{"embedding_concurrency", "4"},
		{"embedding_max_chars", "0"},
	}
	for _, st := range steps {
		display, err := applyConfigSet(cfg, st.key, st.val)
		if err != nil {
			t.Fatalf("%s: %v", st.key, err)
		}
		if st.key == "embedding_api_key" && strings.Contains(display, "s3cret-key") {
			t.Fatalf("set echoed the key: %q", display)
		}
	}
	if cfg.EmbeddingBaseURL != "http://emb.example:9000/v1" || cfg.EmbeddingAPIKey != "s3cret-key" ||
		cfg.EmbeddingBatchSize != 16 || cfg.EmbeddingConcurrency != 4 ||
		cfg.EmbeddingMaxChars == nil || *cfg.EmbeddingMaxChars != 0 {
		t.Fatalf("not stored: %+v", cfg)
	}
	for _, bad := range []struct{ key, val string }{
		{"embedding_batch_size", "-1"}, {"embedding_batch_size", "x"},
		{"embedding_concurrency", "-2"}, {"embedding_max_chars", "-5"}, {"embedding_max_chars", "many"},
	} {
		if _, err := applyConfigSet(&tui.OnboardResult{}, bad.key, bad.val); err == nil {
			t.Errorf("%s=%s accepted", bad.key, bad.val)
		}
	}
}

// config set writes through SaveConfig, config show reads it back masked, and
// applySavedConfig puts every key into gleann.Config; max chars 0 survives.
func TestConfigSetEmbeddingKeysPersistAndReachConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_INDEX_DIR", "")
	t.Setenv("OLLAMA_HOST", "")
	cfg := &tui.OnboardResult{}
	for _, kv := range [][2]string{
		{"embedding_provider", "openai"}, {"embedding_base_url", "http://emb.example/v1/"}, {"embedding_api_key", "s3cret-key"},
		{"embedding_batch_size", "8"}, {"embedding_concurrency", "3"}, {"embedding_max_chars", "0"},
	} {
		if _, err := applyConfigSet(cfg, kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
		if err := tui.SaveConfig(*cfg); err != nil {
			t.Fatal(err)
		}
		cfg = tui.LoadSavedConfig()
	}
	if masked := maskConfigSecrets(*cfg); strings.Contains(masked.EmbeddingAPIKey, "s3cret-key") || masked.EmbeddingAPIKey == "" {
		t.Fatalf("config show would print %q", masked.EmbeddingAPIKey)
	}
	var gc gleann.Config
	applySavedConfig(&gc, nil)
	if gc.EmbeddingBaseURL != "http://emb.example/v1" || gc.EmbeddingAPIKey != "s3cret-key" ||
		gc.EmbeddingBatchSize != 8 || gc.EmbeddingConcurrency != 3 || gc.EmbeddingMaxChars == nil || *gc.EmbeddingMaxChars != 0 {
		t.Fatalf("applySavedConfig: %+v", gc)
	}
}

func TestDoctorReportsEmbeddingEndpoint(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv(gleann.EmbeddingBaseURLEnv, "")
	t.Setenv(gleann.EmbeddingAPIKeyEnv, "")
	saved := &tui.OnboardResult{EmbeddingProvider: "openai", OpenAIBaseURL: "http://chat.example/v1", OpenAIKey: "chat-key",
		EmbeddingBaseURL: "http://emb.example:9000/v1", EmbeddingAPIKey: "emb-secret"}
	msg, good := describeEmbeddingEndpoint(saved)
	if !good || !strings.Contains(msg, "http://emb.example:9000") || strings.Contains(msg, "chat.example") {
		t.Fatalf("doctor line: %q", msg)
	}
	if strings.Contains(msg, "emb-secret") || strings.Contains(msg, "chat-key") {
		t.Fatalf("doctor printed a key: %q", msg)
	}
	saved.EmbeddingBaseURL = ""
	if msg, _ := describeEmbeddingEndpoint(saved); !strings.Contains(msg, "chat.example") {
		t.Fatalf("unset embedding_base_url must fall back to openai_base_url: %q", msg)
	}
	t.Setenv(gleann.EmbeddingBaseURLEnv, "http://env.example")
	if msg, _ := describeEmbeddingEndpoint(saved); !strings.Contains(msg, "env.example") || !strings.Contains(msg, gleann.EmbeddingBaseURLEnv) {
		t.Fatalf("the environment must show: %q", msg)
	}
	t.Setenv(gleann.EmbeddingBaseURLEnv, "")
	saved.OpenAIBaseURL = ""
	if _, good := describeEmbeddingEndpoint(saved); good {
		t.Fatal("openai without any endpoint must fail")
	}
}

func TestConfigSetEmbeddingKeysBounds(t *testing.T) {
	for _, bad := range []struct{ key, val string }{
		{"embedding_batch_size", "4097"}, {"embedding_concurrency", "257"}, {"embedding_max_chars", "1000001"},
	} {
		if _, err := applyConfigSet(&tui.OnboardResult{}, bad.key, bad.val); err == nil {
			t.Errorf("%s=%s accepted; the settings registry refuses it", bad.key, bad.val)
		}
	}
	for _, good := range []struct{ key, val string }{
		{"embedding_batch_size", "4096"}, {"embedding_concurrency", "256"}, {"embedding_max_chars", "1000000"},
	} {
		if _, err := applyConfigSet(&tui.OnboardResult{}, good.key, good.val); err != nil {
			t.Errorf("%s=%s: %v", good.key, good.val, err)
		}
	}
}

func TestConfigSetCanResetEmbeddingKeys(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, kv := range [][2]string{
		{"embedding_base_url", "http://emb.example"}, {"embedding_api_key", "k"},
		{"embedding_batch_size", "8"}, {"embedding_concurrency", "3"},
	} {
		cmdConfigSet([]string{kv[0], kv[1]})
	}
	if c := tui.LoadSavedConfig(); c.EmbeddingBaseURL == "" || c.EmbeddingBatchSize != 8 {
		t.Fatalf("setup: %+v", c)
	}
	cmdConfigSet([]string{"embedding_base_url", ""})
	cmdConfigSet([]string{"embedding_api_key", ""})
	cmdConfigSet([]string{"embedding_batch_size", "0"})
	cmdConfigSet([]string{"embedding_concurrency", "0"})
	c := tui.LoadSavedConfig()
	if c.EmbeddingBaseURL != "" || c.EmbeddingAPIKey != "" || c.EmbeddingBatchSize != 0 || c.EmbeddingConcurrency != 0 {
		t.Fatalf("config set did not reset: %+v", c)
	}
}

// The embedded llama-server pin survives saves: PUT /api/settings (through
// the real registry wiring) and the config merge keep it, so a separate
// embedding server named in the environment never takes the corpus over.
func TestEmbeddedServerPinSurvivesSettingsSave(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GLEANN_INDEX_DIR", "")
	t.Setenv("OLLAMA_HOST", "")
	t.Setenv("OPENAI_BASE_URL", "")
	t.Setenv(gleann.EmbeddingBaseURLEnv, "http://env-emb.invalid")

	cfg := gleann.DefaultConfig()
	cfg.IndexDir = t.TempDir()
	cfg.EmbeddingModel = "m"
	cfg.UseEmbeddedEmbeddingServer("http://127.0.0.1:5555")
	asLoaded := gleann.DefaultConfig()
	asLoaded.IndexDir = cfg.IndexDir
	overrides := gleann.ChangedKeys(asLoaded, cfg)
	srv := server.NewServer(cfg, "127.0.0.1:0", "test")
	srv.SetRuntimeOverrides(overrides)
	h := settingsRegistryFor(srv, nil, asLoaded, overrides).Handler(nil)

	r := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"values":{"top_k":4}}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	got := srv.CurrentConfig()
	if !got.EmbeddedEmbedding {
		t.Fatal("PUT /api/settings dropped the embedded llama-server pin")
	}
	if u, _ := got.EmbeddingEndpoint(); u != "http://127.0.0.1:5555" {
		t.Fatalf("embeddings now go to %q", u)
	}
}
