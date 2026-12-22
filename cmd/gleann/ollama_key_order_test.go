package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/tevfik/gleann/internal/tui"
	"github.com/tevfik/gleann/pkg/gleann"
)

// The documented order is flag > OLLAMA_API_KEY > saved ollama_api_key, in
// every command.
func TestOllamaAPIKeyOrder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"models":[]}`))
	}))
	defer srv.Close()
	t.Setenv("OLLAMA_HOST", "")
	saved := tui.OnboardResult{
		OllamaAPIKey: "saved-key", OllamaHost: srv.URL, Completed: true,
		EmbeddingProvider: "ollama", EmbeddingModel: "m", LLMProvider: "ollama", LLMModel: "m",
	}
	if err := tui.SaveConfig(saved); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ env, want string }{{"env-key", "env-key"}, {"", "saved-key"}} {
		t.Setenv(gleann.OllamaAPIKeyEnv, tc.env)
		if k := resolveOllamaAPIKey(gleann.Config{}); k != tc.want {
			t.Errorf("env %q: resolveOllamaAPIKey = %q, want %q", tc.env, k, tc.want)
		}
		if k := resolveOllamaAPIKey(gleann.Config{OllamaAPIKey: "flag-key"}); k != "flag-key" {
			t.Errorf("env %q: with a flag = %q, want flag-key", tc.env, k)
		}
		if k := defaultSummarizerConfig().APIKey; k != tc.want {
			t.Errorf("env %q: summarizer key = %q, want %q", tc.env, k, tc.want)
		}
		got = ""
		nop := func(string) {}
		checkModels(&saved, srv.URL, nop, nop, nop)
		if got != "Bearer "+tc.want {
			t.Errorf("env %q: doctor sent %q, want the key %q", tc.env, got, tc.want)
		}
	}
}
